// Package comprobante holds what every SRI electronic document shares: the
// issuer (emisor), the buyer (receptor), taxes, additional fields, the
// environment (ambiente) and the document type codes. Packages factura and
// notacredito build each document type's XML from these types.
package comprobante

import (
	"fmt"
	"time"
)

// Ambiente is the SRI environment a document is issued for. It is written
// into the clave de acceso and selects the SRI web services the document is
// sent to: a document issued for Pruebas has no legal value, one issued for
// Produccion is a real tax document.
type Ambiente string

const (
	Pruebas    Ambiente = "1"
	Produccion Ambiente = "2"
)

// Valido reports whether a is one of the two environments the SRI defines.
func (a Ambiente) Valido() bool { return a == Pruebas || a == Produccion }

// String returns the SRI's name of the environment.
func (a Ambiente) String() string {
	switch a {
	case Pruebas:
		return "PRUEBAS"
	case Produccion:
		return "PRODUCCION"
	default:
		return fmt.Sprintf("AMBIENTE(%q)", string(a))
	}
}

// Document type codes (codDoc), from the SRI's Ficha Técnica de
// Comprobantes Electrónicos, tabla 3.
const (
	CodFactura      = "01"
	CodLiquidacion  = "03"
	CodNotaCredito  = "04"
	CodNotaDebito   = "05"
	CodGuiaRemision = "06"
	CodRetencion    = "07"
)

// Buyer identification types (tipoIdentificacionComprador), tabla 6.
const (
	IdRUC             = "04"
	IdCedula          = "05"
	IdPasaporte       = "06"
	IdConsumidorFinal = "07"
	IdExterior        = "08"
)

// ConsumidorFinal is the identification the SRI defines for a sale to an
// unidentified final consumer (with IdConsumidorFinal).
const ConsumidorFinal = "9999999999999"

// Emisor is the taxpayer issuing the document and the emission point it is
// issued from. The library does not store it: the caller passes it on every
// document.
type Emisor struct {
	Ambiente Ambiente

	RUC             string // 13 digits
	RazonSocial     string
	NombreComercial string // optional
	DireccionMatriz string

	// DireccionEstablecimiento is the address of the establishment issuing
	// the document. Optional: DireccionMatriz is used when it is empty.
	DireccionEstablecimiento string

	// ContribuyenteEspecial is the resolution number of a special taxpayer.
	// Optional.
	ContribuyenteEspecial string

	ObligadoContabilidad bool

	Establecimiento string // estab: 3 digits, e.g. "001"
	PuntoEmision    string // ptoEmi: 3 digits, e.g. "001"
}

// Receptor is the buyer.
type Receptor struct {
	// TipoIdentificacion is one of the Id* codes.
	TipoIdentificacion string  `json:"tipo_identificacion"`
	Identificacion     string  `json:"identificacion"`
	RazonSocial        string  `json:"razon_social"`
	Direccion          string  `json:"direccion"`
	Email              *string `json:"email,omitempty"`
	Telefono           *string `json:"telefono,omitempty"`
}

// Impuesto is a tax line attached to a detail line.
type Impuesto struct {
	// Codigo: "2" IVA, "3" ICE, "5" IRBPNR.
	Codigo string `json:"codigo"`
	// CodigoPorcentaje for IVA: "0" 0%, "2" 12%, "3" 14%, "4" 15%, "5" 5%,
	// "6" no objeto, "7" exento, "8" 8%, "10" 13%.
	CodigoPorcentaje string  `json:"codigo_porcentaje"`
	Tarifa           float64 `json:"tarifa"`
	BaseImponible    float64 `json:"base_imponible"`
	Valor            float64 `json:"valor"`
}

// CampoAdicional is one entry of infoAdicional (campoAdicional).
type CampoAdicional struct {
	Nombre string `json:"nombre"`
	Valor  string `json:"valor"`
}

// Numeracion is what identifies one document of an emission point: its
// sequential number and the 8-digit código numérico of its clave de acceso.
//
// The SRI does not allow two documents with the same sequential number on one
// emission point: assigning it is the caller's job (a database sequence, a row
// lock...). Retrying the same document must reuse the same Numeracion, so the
// clave de acceso stays the same and the SRI recognizes the retry.
type Numeracion struct {
	Secuencial     uint32 // 1 to 999999999
	CodigoNumerico string // 8 digits chosen by the issuer
}

// Generado is a document ready to be signed.
type Generado struct {
	ClaveAcceso string // 49 digits
	Secuencial  string // 9 digits, zero-padded
	XML         []byte // unsigned, with XML declaration, UTF-8
}

// Ecuador is Ecuador's time zone (America/Guayaquil, UTC-5 all year): the
// zone of an SRI date that names none, and the one printed documents use.
var Ecuador = func() *time.Location {
	loc, err := time.LoadLocation("America/Guayaquil")
	if err != nil {
		// Host without tzdata: Ecuador has no daylight saving time.
		loc = time.FixedZone("ECT", -5*60*60)
	}
	return loc
}()
