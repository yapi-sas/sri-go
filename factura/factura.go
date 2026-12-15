// Package factura builds the XML of an SRI Factura (codDoc "01", schema
// v2.1.0), ready to be signed with package firma.
package factura

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/yapi-sas/sri-go/comprobante"
	"github.com/yapi-sas/sri-go/internal/xmlsri"
)

// Version is the schema version of the generated documents.
const Version = "2.1.0"

// Factura is the content of an invoice. The JSON tags let it be received
// as-is from an API.
type Factura struct {
	FechaEmision  string                       `json:"fecha_emision"` // YYYY-MM-DD
	Receptor      comprobante.Receptor         `json:"receptor"`
	Items         []Item                       `json:"items"`
	Totales       Totales                      `json:"totales"`
	FormasPago    []FormaPago                  `json:"formas_pago"`
	InfoAdicional []comprobante.CampoAdicional `json:"info_adicional,omitempty"`
}

// Item is one detail line.
type Item struct {
	CodigoPrincipal        string                 `json:"codigo_principal"`
	CodigoAuxiliar         *string                `json:"codigo_auxiliar,omitempty"`
	Descripcion            string                 `json:"descripcion"`
	Cantidad               float64                `json:"cantidad"`
	PrecioUnitario         float64                `json:"precio_unitario"`
	Descuento              float64                `json:"descuento"`
	PrecioTotalSinImpuesto float64                `json:"precio_total_sin_impuesto"`
	Impuestos              []comprobante.Impuesto `json:"impuestos"`
}

// Totales is the invoice-level summary. The library writes the values it is
// given; it does not recompute them.
type Totales struct {
	TotalSinImpuestos float64 `json:"total_sin_impuestos"`
	TotalDescuento    float64 `json:"total_descuento"`
	Propina           float64 `json:"propina"`
	ImporteTotal      float64 `json:"importe_total"`
	// TotalConImpuestos has one row per (codigo, codigoPorcentaje).
	TotalConImpuestos []TotalImpuesto `json:"total_con_impuestos"`
}

// TotalImpuesto is one row of the invoice-level tax summary.
type TotalImpuesto struct {
	Codigo             string  `json:"codigo"`
	CodigoPorcentaje   string  `json:"codigo_porcentaje"`
	DescuentoAdicional float64 `json:"descuento_adicional"`
	BaseImponible      float64 `json:"base_imponible"`
	Valor              float64 `json:"valor"`
}

// FormaPago is one payment method (tabla 24 of the Ficha Técnica: "01" sin
// utilización del sistema financiero, "19" tarjeta de crédito, "20" otros
// con utilización del sistema financiero...).
type FormaPago struct {
	Codigo       string  `json:"codigo"`
	Total        float64 `json:"total"`
	Plazo        int     `json:"plazo,omitempty"`
	UnidadTiempo string  `json:"unidad_tiempo,omitempty"` // "dias", "meses"...
}

// Generar builds the clave de acceso and the unsigned XML of f, issued by e
// with numbering n.
func Generar(e comprobante.Emisor, f Factura, n comprobante.Numeracion) (comprobante.Generado, error) {
	if len(f.Items) == 0 {
		return comprobante.Generado{}, errors.New("factura: at least one item is required")
	}
	if len(f.FormasPago) == 0 {
		return comprobante.Generado{}, errors.New("factura: at least one forma de pago is required")
	}
	p, err := xmlsri.Prepare(e, comprobante.CodFactura, f.FechaEmision, n)
	if err != nil {
		return comprobante.Generado{}, fmt.Errorf("factura: %w", err)
	}
	b, err := xmlsri.Marshal(build(e, f, p))
	if err != nil {
		return comprobante.Generado{}, fmt.Errorf("factura: marshal: %w", err)
	}
	return comprobante.Generado{ClaveAcceso: p.ClaveAcceso, Secuencial: p.Secuencial, XML: b}, nil
}

func build(e comprobante.Emisor, f Factura, p xmlsri.Prepared) xmlsri.Factura {
	totales := make([]xmlsri.TotalImpuesto, len(f.Totales.TotalConImpuestos))
	for i, ti := range f.Totales.TotalConImpuestos {
		totales[i] = xmlsri.TotalImpuesto{
			Codigo:             ti.Codigo,
			CodigoPorcentaje:   ti.CodigoPorcentaje,
			DescuentoAdicional: xmlsri.Money(ti.DescuentoAdicional),
			BaseImponible:      xmlsri.Money(ti.BaseImponible),
			Valor:              xmlsri.Money(ti.Valor),
		}
	}

	pagos := make([]xmlsri.Pago, len(f.FormasPago))
	for i, fp := range f.FormasPago {
		pg := xmlsri.Pago{FormaPago: fp.Codigo, Total: xmlsri.Money(fp.Total)}
		if fp.Plazo > 0 {
			pg.Plazo = strconv.Itoa(fp.Plazo)
			pg.UnidadTiempo = fp.UnidadTiempo
		}
		pagos[i] = pg
	}

	detalles := make([]xmlsri.Detalle, len(f.Items))
	for i, it := range f.Items {
		d := xmlsri.Detalle{
			CodigoPrincipal:        it.CodigoPrincipal,
			Descripcion:            it.Descripcion,
			Cantidad:               xmlsri.Qty(it.Cantidad),
			PrecioUnitario:         xmlsri.Qty(it.PrecioUnitario),
			Descuento:              xmlsri.Money(it.Descuento),
			PrecioTotalSinImpuesto: xmlsri.Qty(it.PrecioTotalSinImpuesto),
			Impuestos:              xmlsri.ImpuestosDe(it.Impuestos),
		}
		if it.CodigoAuxiliar != nil {
			d.CodigoAuxiliar = *it.CodigoAuxiliar
		}
		detalles[i] = d
	}

	return xmlsri.Factura{
		ID:             "comprobante",
		Version:        Version,
		InfoTributaria: p.InfoTributaria,
		InfoFactura: xmlsri.InfoFactura{
			FechaEmision:                p.FechaSRI,
			DirEstablecimiento:          xmlsri.DirEstablecimiento(e),
			ContribuyenteEspecial:       e.ContribuyenteEspecial,
			ObligadoContabilidad:        xmlsri.SiNo(e.ObligadoContabilidad),
			TipoIdentificacionComprador: f.Receptor.TipoIdentificacion,
			RazonSocialComprador:        f.Receptor.RazonSocial,
			IdentificacionComprador:     f.Receptor.Identificacion,
			DireccionComprador:          f.Receptor.Direccion,
			TotalSinImpuestos:           xmlsri.Money(f.Totales.TotalSinImpuestos),
			TotalDescuento:              xmlsri.Money(f.Totales.TotalDescuento),
			TotalConImpuestos:           xmlsri.TotalConImpuestos{TotalImpuesto: totales},
			Propina:                     xmlsri.Money(f.Totales.Propina),
			ImporteTotal:                xmlsri.Money(f.Totales.ImporteTotal),
			Moneda:                      "DOLAR",
			Pagos:                       xmlsri.Pagos{Pago: pagos},
		},
		Detalles:      xmlsri.Detalles{Detalle: detalles},
		InfoAdicional: xmlsri.InfoAdicionalDe(f.InfoAdicional),
	}
}
