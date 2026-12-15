// Package xmlsri holds the wire structures of the SRI XML documents and the
// number and date formats the SRI schemas require. Element order follows the
// XSD sequences: encoding/xml writes struct fields in declaration order.
package xmlsri

import (
	"encoding/xml"
	"fmt"
	"time"
)

// InfoTributaria is the block every document starts with.
type InfoTributaria struct {
	Ambiente        string `xml:"ambiente"`    // 1=Pruebas, 2=Produccion
	TipoEmision     string `xml:"tipoEmision"` // always "1" (normal)
	RazonSocial     string `xml:"razonSocial"`
	NombreComercial string `xml:"nombreComercial,omitempty"`
	Ruc             string `xml:"ruc"`
	ClaveAcceso     string `xml:"claveAcceso"`
	CodDoc          string `xml:"codDoc"`
	Estab           string `xml:"estab"`
	PtoEmi          string `xml:"ptoEmi"`
	Secuencial      string `xml:"secuencial"` // 9 digits
	DirMatriz       string `xml:"dirMatriz"`
}

// ── Factura v2.1.0 ───────────────────────────────────────────────────────────

// Factura is the root element of a Factura v2.1.0 document.
type Factura struct {
	XMLName        xml.Name       `xml:"factura"`
	ID             string         `xml:"id,attr"`      // always "comprobante"
	Version        string         `xml:"version,attr"` // "2.1.0"
	InfoTributaria InfoTributaria `xml:"infoTributaria"`
	InfoFactura    InfoFactura    `xml:"infoFactura"`
	Detalles       Detalles       `xml:"detalles"`
	InfoAdicional  *InfoAdicional `xml:"infoAdicional,omitempty"`
}

type InfoFactura struct {
	FechaEmision                string            `xml:"fechaEmision"` // DD/MM/YYYY
	DirEstablecimiento          string            `xml:"dirEstablecimiento,omitempty"`
	ContribuyenteEspecial       string            `xml:"contribuyenteEspecial,omitempty"`
	ObligadoContabilidad        string            `xml:"obligadoContabilidad"` // "SI" or "NO"
	TipoIdentificacionComprador string            `xml:"tipoIdentificacionComprador"`
	RazonSocialComprador        string            `xml:"razonSocialComprador"`
	IdentificacionComprador     string            `xml:"identificacionComprador"`
	DireccionComprador          string            `xml:"direccionComprador,omitempty"`
	TotalSinImpuestos           string            `xml:"totalSinImpuestos"`
	TotalDescuento              string            `xml:"totalDescuento"`
	TotalConImpuestos           TotalConImpuestos `xml:"totalConImpuestos"`
	Propina                     string            `xml:"propina"`
	ImporteTotal                string            `xml:"importeTotal"`
	Moneda                      string            `xml:"moneda"` // "DOLAR"
	Pagos                       Pagos             `xml:"pagos"`
}

type TotalConImpuestos struct {
	TotalImpuesto []TotalImpuesto `xml:"totalImpuesto"`
}

type TotalImpuesto struct {
	Codigo             string `xml:"codigo"`
	CodigoPorcentaje   string `xml:"codigoPorcentaje"`
	DescuentoAdicional string `xml:"descuentoAdicional"`
	BaseImponible      string `xml:"baseImponible"`
	Valor              string `xml:"valor"`
}

type Pagos struct {
	Pago []Pago `xml:"pago"`
}

type Pago struct {
	FormaPago    string `xml:"formaPago"`
	Total        string `xml:"total"`
	Plazo        string `xml:"plazo,omitempty"`
	UnidadTiempo string `xml:"unidadTiempo,omitempty"`
}

type Detalles struct {
	Detalle []Detalle `xml:"detalle"`
}

type Detalle struct {
	CodigoPrincipal        string    `xml:"codigoPrincipal"`
	CodigoAuxiliar         string    `xml:"codigoAuxiliar,omitempty"`
	Descripcion            string    `xml:"descripcion"`
	Cantidad               string    `xml:"cantidad"`
	PrecioUnitario         string    `xml:"precioUnitario"`
	Descuento              string    `xml:"descuento"`
	PrecioTotalSinImpuesto string    `xml:"precioTotalSinImpuesto"`
	Impuestos              Impuestos `xml:"impuestos"`
}

type Impuestos struct {
	Impuesto []Impuesto `xml:"impuesto"`
}

type Impuesto struct {
	Codigo           string `xml:"codigo"`
	CodigoPorcentaje string `xml:"codigoPorcentaje"`
	Tarifa           string `xml:"tarifa"`
	BaseImponible    string `xml:"baseImponible"`
	Valor            string `xml:"valor"`
}

type InfoAdicional struct {
	CampoAdicional []CampoAdicional `xml:"campoAdicional"`
}

type CampoAdicional struct {
	Nombre string `xml:"nombre,attr"`
	Valor  string `xml:",chardata"`
}

// ── Nota de Crédito v1.1.0 ───────────────────────────────────────────────────

// NotaCredito is the root element of a Nota de Crédito v1.1.0 document.
type NotaCredito struct {
	XMLName         xml.Name        `xml:"notaCredito"`
	ID              string          `xml:"id,attr"`      // always "comprobante"
	Version         string          `xml:"version,attr"` // "1.1.0"
	InfoTributaria  InfoTributaria  `xml:"infoTributaria"`
	InfoNotaCredito InfoNotaCredito `xml:"infoNotaCredito"`
	Detalles        DetallesNC      `xml:"detalles"`
	InfoAdicional   *InfoAdicional  `xml:"infoAdicional,omitempty"`
}

type InfoNotaCredito struct {
	FechaEmision                string              `xml:"fechaEmision"` // DD/MM/YYYY
	DirEstablecimiento          string              `xml:"dirEstablecimiento,omitempty"`
	TipoIdentificacionComprador string              `xml:"tipoIdentificacionComprador"`
	RazonSocialComprador        string              `xml:"razonSocialComprador"`
	IdentificacionComprador     string              `xml:"identificacionComprador"`
	ContribuyenteEspecial       string              `xml:"contribuyenteEspecial,omitempty"`
	ObligadoContabilidad        string              `xml:"obligadoContabilidad"`
	CodDocModificado            string              `xml:"codDocModificado"`
	NumDocModificado            string              `xml:"numDocModificado"`        // 001-001-000000001
	FechaEmisionDocSustento     string              `xml:"fechaEmisionDocSustento"` // DD/MM/YYYY
	TotalSinImpuestos           string              `xml:"totalSinImpuestos"`
	ValorModificacion           string              `xml:"valorModificacion"`
	Moneda                      string              `xml:"moneda"`
	TotalConImpuestos           TotalConImpuestosNC `xml:"totalConImpuestos"`
	Motivo                      string              `xml:"motivo"`
}

// TotalConImpuestosNC omits descuentoAdicional, unlike the factura's.
type TotalConImpuestosNC struct {
	TotalImpuesto []TotalImpuestoNC `xml:"totalImpuesto"`
}

type TotalImpuestoNC struct {
	Codigo           string `xml:"codigo"`
	CodigoPorcentaje string `xml:"codigoPorcentaje"`
	BaseImponible    string `xml:"baseImponible"`
	Valor            string `xml:"valor"`
}

type DetallesNC struct {
	Detalle []DetalleNC `xml:"detalle"`
}

// DetalleNC uses codigoInterno/codigoAdicional, per the Nota de Crédito XSD.
type DetalleNC struct {
	CodigoInterno          string    `xml:"codigoInterno"`
	CodigoAdicional        string    `xml:"codigoAdicional,omitempty"`
	Descripcion            string    `xml:"descripcion"`
	Cantidad               string    `xml:"cantidad"`
	PrecioUnitario         string    `xml:"precioUnitario"`
	Descuento              string    `xml:"descuento"`
	PrecioTotalSinImpuesto string    `xml:"precioTotalSinImpuesto"`
	Impuestos              Impuestos `xml:"impuestos"`
}

// ── Formats ──────────────────────────────────────────────────────────────────

// Money formats a monetary value with 2 decimal places.
func Money(v float64) string { return fmt.Sprintf("%.2f", v) }

// Qty formats a quantity or unit price with 6 decimal places.
func Qty(v float64) string { return fmt.Sprintf("%.6f", v) }

// SiNo is the SRI's boolean.
func SiNo(b bool) string {
	if b {
		return "SI"
	}
	return "NO"
}

// Fecha converts an ISO date (YYYY-MM-DD) to the SRI's DD/MM/YYYY and
// returns the parsed date too.
func Fecha(iso string) (string, time.Time, error) {
	t, err := time.Parse("2006-01-02", iso)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("date %q is not YYYY-MM-DD", iso)
	}
	return t.Format("02/01/2006"), t, nil
}

// Header is prepended to every generated document.
const Header = xml.Header
