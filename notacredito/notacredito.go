// Package notacredito builds the XML of an SRI Nota de Crédito (codDoc "04",
// schema v1.1.0), ready to be signed with package firma.
package notacredito

import (
	"errors"
	"fmt"

	"github.com/yapi-sas/sri-go/comprobante"
	"github.com/yapi-sas/sri-go/internal/xmlsri"
)

// Version is the schema version of the generated documents.
const Version = "1.1.0"

// NotaCredito is the content of a credit note.
type NotaCredito struct {
	FechaEmision            string                       `json:"fecha_emision"` // YYYY-MM-DD
	Receptor                comprobante.Receptor         `json:"receptor"`
	CodDocModificado        string                       `json:"cod_doc_modificado"`         // "01" = factura
	NumDocModificado        string                       `json:"num_doc_modificado"`         // "001-001-000000001"
	FechaEmisionDocSustento string                       `json:"fecha_emision_doc_sustento"` // YYYY-MM-DD
	TotalSinImpuestos       float64                      `json:"total_sin_impuestos"`
	ValorModificacion       float64                      `json:"valor_modificacion"`
	Motivo                  string                       `json:"motivo"`
	TotalConImpuestos       []TotalImpuesto              `json:"total_con_impuestos"`
	Items                   []Item                       `json:"items"`
	InfoAdicional           []comprobante.CampoAdicional `json:"info_adicional,omitempty"`
}

// TotalImpuesto is one row of the tax summary (no descuentoAdicional).
type TotalImpuesto struct {
	Codigo           string  `json:"codigo"`
	CodigoPorcentaje string  `json:"codigo_porcentaje"`
	BaseImponible    float64 `json:"base_imponible"`
	Valor            float64 `json:"valor"`
}

// Item is one detail line. CodigoPrincipal and CodigoAuxiliar are written as
// codigoInterno and codigoAdicional, the names the credit note schema uses.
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

// Generar builds the clave de acceso and the unsigned XML of nc, issued by e
// with numbering n.
func Generar(e comprobante.Emisor, nc NotaCredito, n comprobante.Numeracion) (comprobante.Generado, error) {
	if len(nc.Items) == 0 {
		return comprobante.Generado{}, errors.New("nota de crédito: at least one item is required")
	}
	if nc.Motivo == "" {
		return comprobante.Generado{}, errors.New("nota de crédito: motivo is required")
	}
	if nc.CodDocModificado == "" || nc.NumDocModificado == "" {
		return comprobante.Generado{}, errors.New("nota de crédito: the modified document (codDoc and number) is required")
	}
	fechaSustento, _, err := xmlsri.Fecha(nc.FechaEmisionDocSustento)
	if err != nil {
		return comprobante.Generado{}, fmt.Errorf("nota de crédito: fecha del documento sustento: %w", err)
	}
	p, err := xmlsri.Prepare(e, comprobante.CodNotaCredito, nc.FechaEmision, n)
	if err != nil {
		return comprobante.Generado{}, fmt.Errorf("nota de crédito: %w", err)
	}
	b, err := xmlsri.Marshal(build(e, nc, p, fechaSustento))
	if err != nil {
		return comprobante.Generado{}, fmt.Errorf("nota de crédito: marshal: %w", err)
	}
	return comprobante.Generado{ClaveAcceso: p.ClaveAcceso, Secuencial: p.Secuencial, XML: b}, nil
}

func build(e comprobante.Emisor, nc NotaCredito, p xmlsri.Prepared, fechaSustento string) xmlsri.NotaCredito {
	totales := make([]xmlsri.TotalImpuestoNC, len(nc.TotalConImpuestos))
	for i, ti := range nc.TotalConImpuestos {
		totales[i] = xmlsri.TotalImpuestoNC{
			Codigo:           ti.Codigo,
			CodigoPorcentaje: ti.CodigoPorcentaje,
			BaseImponible:    xmlsri.Money(ti.BaseImponible),
			Valor:            xmlsri.Money(ti.Valor),
		}
	}

	detalles := make([]xmlsri.DetalleNC, len(nc.Items))
	for i, it := range nc.Items {
		d := xmlsri.DetalleNC{
			CodigoInterno:          it.CodigoPrincipal,
			Descripcion:            it.Descripcion,
			Cantidad:               xmlsri.Qty(it.Cantidad),
			PrecioUnitario:         xmlsri.Qty(it.PrecioUnitario),
			Descuento:              xmlsri.Money(it.Descuento),
			PrecioTotalSinImpuesto: xmlsri.Qty(it.PrecioTotalSinImpuesto),
			Impuestos:              xmlsri.ImpuestosDe(it.Impuestos),
		}
		if it.CodigoAuxiliar != nil {
			d.CodigoAdicional = *it.CodigoAuxiliar
		}
		detalles[i] = d
	}

	return xmlsri.NotaCredito{
		ID:             "comprobante",
		Version:        Version,
		InfoTributaria: p.InfoTributaria,
		InfoNotaCredito: xmlsri.InfoNotaCredito{
			FechaEmision:                p.FechaSRI,
			DirEstablecimiento:          xmlsri.DirEstablecimiento(e),
			TipoIdentificacionComprador: nc.Receptor.TipoIdentificacion,
			RazonSocialComprador:        nc.Receptor.RazonSocial,
			IdentificacionComprador:     nc.Receptor.Identificacion,
			ContribuyenteEspecial:       e.ContribuyenteEspecial,
			ObligadoContabilidad:        xmlsri.SiNo(e.ObligadoContabilidad),
			CodDocModificado:            nc.CodDocModificado,
			NumDocModificado:            nc.NumDocModificado,
			FechaEmisionDocSustento:     fechaSustento,
			TotalSinImpuestos:           xmlsri.Money(nc.TotalSinImpuestos),
			ValorModificacion:           xmlsri.Money(nc.ValorModificacion),
			Moneda:                      "DOLAR",
			TotalConImpuestos:           xmlsri.TotalConImpuestosNC{TotalImpuesto: totales},
			Motivo:                      nc.Motivo,
		},
		Detalles:      xmlsri.DetallesNC{Detalle: detalles},
		InfoAdicional: xmlsri.InfoAdicionalDe(nc.InfoAdicional),
	}
}
