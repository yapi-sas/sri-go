package ride

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"

	"github.com/yapi-sas/sri-go/comprobante"
)

// Datos is what the RIDE prints from the authorized document. Amounts are
// kept as the XML writes them (decimal strings) so nothing is rounded twice.
type Datos struct {
	ClaveAcceso   string
	Ambiente      comprobante.Ambiente
	Estab         string
	PtoEmi        string
	Secuencial    string
	FechaEmision  string // DD/MM/YYYY, as in the XML
	Emisor        Emisor
	Comprador     Comprador
	Items         []Item
	Totales       Totales
	Pagos         []Pago
	InfoAdicional []CampoAdicional
}

// Emisor is the issuer, as infoTributaria names it.
type Emisor struct {
	RUC             string
	RazonSocial     string
	NombreComercial string
	DirMatriz       string
}

// Comprador is the buyer.
type Comprador struct {
	TipoIdentificacion string
	Identificacion     string
	RazonSocial        string
	Direccion          string
}

// Item is one detail line.
type Item struct {
	Codigo                 string
	Descripcion            string
	Cantidad               string
	PrecioUnitario         string
	Descuento              string
	PrecioTotalSinImpuesto string
}

// Totales are the invoice totals. Subtotales has one entry per
// (impuesto, porcentaje) pair of the document.
type Totales struct {
	Subtotales       []Subtotal
	TotalDescuento   string
	TotalSinImpuesto string
	Propina          string
	ImporteTotal     string
}

// Subtotal is one row of the tax summary, e.g. "IVA 15%".
type Subtotal struct {
	Label         string
	BaseImponible string
	Valor         string
}

// Pago is one payment method.
type Pago struct {
	FormaPago string // SRI catalog code (tabla 24)
	Total     string
}

// CampoAdicional is one entry of infoAdicional.
type CampoAdicional struct {
	Nombre string
	Valor  string
}

// DesdeXMLAutorizado reads the authorized factura (the <comprobante> the SRI
// returns with the authorization, or the signed XML that was sent) into the
// data the RIDE prints. Only facturas (codDoc 01) are supported.
func DesdeXMLAutorizado(b []byte) (Datos, error) {
	var f facturaXML
	dec := xml.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&f); err != nil {
		return Datos{}, fmt.Errorf("ride: parse authorized factura: %w", err)
	}
	if f.XMLName.Local != "factura" {
		return Datos{}, fmt.Errorf("ride: root element is <%s>, want <factura>", f.XMLName.Local)
	}
	it := f.InfoTributaria
	if it.CodDoc != comprobante.CodFactura {
		return Datos{}, fmt.Errorf("ride: codDoc %q is not a factura (01)", it.CodDoc)
	}
	if it.ClaveAcceso == "" {
		return Datos{}, errors.New("ride: the document has no claveAcceso")
	}

	inf := f.InfoFactura
	out := Datos{
		ClaveAcceso:  it.ClaveAcceso,
		Ambiente:     comprobante.Ambiente(it.Ambiente),
		Estab:        it.Estab,
		PtoEmi:       it.PtoEmi,
		Secuencial:   it.Secuencial,
		FechaEmision: inf.FechaEmision,
		Emisor: Emisor{
			RUC:             it.Ruc,
			RazonSocial:     it.RazonSocial,
			NombreComercial: it.NombreComercial,
			DirMatriz:       it.DirMatriz,
		},
		Comprador: Comprador{
			TipoIdentificacion: inf.TipoIdentificacionComprador,
			Identificacion:     inf.IdentificacionComprador,
			RazonSocial:        inf.RazonSocialComprador,
			Direccion:          inf.DireccionComprador,
		},
		Totales: Totales{
			TotalDescuento:   inf.TotalDescuento,
			TotalSinImpuesto: inf.TotalSinImpuestos,
			Propina:          inf.Propina,
			ImporteTotal:     inf.ImporteTotal,
		},
	}
	for _, d := range f.Detalles {
		out.Items = append(out.Items, Item(d))
	}
	for _, ti := range inf.TotalConImpuestos {
		out.Totales.Subtotales = append(out.Totales.Subtotales, Subtotal{
			Label:         impuestoLabel(ti.Codigo, ti.CodigoPorcentaje),
			BaseImponible: ti.BaseImponible,
			Valor:         ti.Valor,
		})
	}
	for _, p := range inf.Pagos {
		out.Pagos = append(out.Pagos, Pago(p))
	}
	for _, c := range f.InfoAdicional {
		out.InfoAdicional = append(out.InfoAdicional, CampoAdicional(c))
	}
	return out, nil
}

// facturaXML holds only the elements the RIDE prints. Unknown elements, the
// signature among them, are ignored.
type facturaXML struct {
	XMLName        xml.Name
	InfoTributaria struct {
		Ambiente        string `xml:"ambiente"`
		RazonSocial     string `xml:"razonSocial"`
		NombreComercial string `xml:"nombreComercial"`
		Ruc             string `xml:"ruc"`
		ClaveAcceso     string `xml:"claveAcceso"`
		CodDoc          string `xml:"codDoc"`
		Estab           string `xml:"estab"`
		PtoEmi          string `xml:"ptoEmi"`
		Secuencial      string `xml:"secuencial"`
		DirMatriz       string `xml:"dirMatriz"`
	} `xml:"infoTributaria"`
	InfoFactura struct {
		FechaEmision                string `xml:"fechaEmision"`
		TipoIdentificacionComprador string `xml:"tipoIdentificacionComprador"`
		RazonSocialComprador        string `xml:"razonSocialComprador"`
		IdentificacionComprador     string `xml:"identificacionComprador"`
		DireccionComprador          string `xml:"direccionComprador"`
		TotalSinImpuestos           string `xml:"totalSinImpuestos"`
		TotalDescuento              string `xml:"totalDescuento"`
		TotalConImpuestos           []struct {
			Codigo           string `xml:"codigo"`
			CodigoPorcentaje string `xml:"codigoPorcentaje"`
			BaseImponible    string `xml:"baseImponible"`
			Valor            string `xml:"valor"`
		} `xml:"totalConImpuestos>totalImpuesto"`
		Propina      string `xml:"propina"`
		ImporteTotal string `xml:"importeTotal"`
		Pagos        []struct {
			FormaPago string `xml:"formaPago"`
			Total     string `xml:"total"`
		} `xml:"pagos>pago"`
	} `xml:"infoFactura"`
	Detalles []struct {
		Codigo                 string `xml:"codigoPrincipal"`
		Descripcion            string `xml:"descripcion"`
		Cantidad               string `xml:"cantidad"`
		PrecioUnitario         string `xml:"precioUnitario"`
		Descuento              string `xml:"descuento"`
		PrecioTotalSinImpuesto string `xml:"precioTotalSinImpuesto"`
	} `xml:"detalles>detalle"`
	InfoAdicional []struct {
		Nombre string `xml:"nombre,attr"`
		Valor  string `xml:",chardata"`
	} `xml:"infoAdicional>campoAdicional"`
}

// impuestoLabel maps (codigo, codigoPorcentaje) to the label the RIDE prints,
// per the SRI catalog. Unknown combinations print their codes, so a rate is
// never silently mislabelled.
//
//	codigo 2 = IVA: codigoPorcentaje 0 = 0%, 2 = 12%, 3 = 14%, 4 = 15%,
//	  5 = 5%, 6 = no objeto, 7 = exento, 8 = 8%, 10 = 13%
//	codigo 3 = ICE (rate varies by product)
//	codigo 5 = IRBPNR
func impuestoLabel(codigo, codigoPorcentaje string) string {
	switch codigo {
	case "2":
		switch codigoPorcentaje {
		case "0":
			return "IVA 0%"
		case "2":
			return "IVA 12%"
		case "3":
			return "IVA 14%"
		case "4":
			return "IVA 15%"
		case "5":
			return "IVA 5%"
		case "6":
			return "NO OBJETO IVA"
		case "7":
			return "EXENTO IVA"
		case "8":
			return "IVA 8%"
		case "10":
			return "IVA 13%"
		default:
			return "IVA cod." + codigoPorcentaje
		}
	case "3":
		return "ICE"
	case "5":
		return "IRBPNR"
	default:
		return "IMPUESTO " + codigo + "." + codigoPorcentaje
	}
}
