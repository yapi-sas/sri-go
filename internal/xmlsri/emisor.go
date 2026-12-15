package xmlsri

import (
	"encoding/xml"
	"errors"
	"fmt"

	"github.com/yapi-sas/sri-go/clave"
	"github.com/yapi-sas/sri-go/comprobante"
)

// Prepared is what every document type needs before building its XML: the
// emission date in both formats, the sequential number and the clave de
// acceso, already validated.
type Prepared struct {
	FechaSRI       string // DD/MM/YYYY
	Secuencial     string // 9 digits
	ClaveAcceso    string
	InfoTributaria InfoTributaria
}

// Prepare validates the issuer and numbering of a document of type codDoc
// issued on fechaISO (YYYY-MM-DD) and builds its clave de acceso and
// infoTributaria block.
func Prepare(e comprobante.Emisor, codDoc, fechaISO string, n comprobante.Numeracion) (Prepared, error) {
	if !e.Ambiente.Valido() {
		return Prepared{}, fmt.Errorf("emisor: ambiente %q must be %q or %q", string(e.Ambiente), comprobante.Pruebas, comprobante.Produccion)
	}
	if e.RazonSocial == "" {
		return Prepared{}, errors.New("emisor: razón social is required")
	}
	if e.DireccionMatriz == "" {
		return Prepared{}, errors.New("emisor: dirección matriz is required")
	}
	if n.Secuencial == 0 || n.Secuencial > 999_999_999 {
		return Prepared{}, fmt.Errorf("secuencial %d must be between 1 and 999999999", n.Secuencial)
	}
	fechaSRI, fecha, err := Fecha(fechaISO)
	if err != nil {
		return Prepared{}, fmt.Errorf("fecha de emisión: %w", err)
	}
	secuencial := fmt.Sprintf("%09d", n.Secuencial)

	ca, err := clave.Generar(clave.Params{
		Fecha:          fecha,
		CodDoc:         codDoc,
		RUC:            e.RUC,
		Ambiente:       string(e.Ambiente),
		Estab:          e.Establecimiento,
		PtoEmi:         e.PuntoEmision,
		Secuencial:     secuencial,
		CodigoNumerico: n.CodigoNumerico,
	})
	if err != nil {
		return Prepared{}, err
	}

	return Prepared{
		FechaSRI:    fechaSRI,
		Secuencial:  secuencial,
		ClaveAcceso: ca,
		InfoTributaria: InfoTributaria{
			Ambiente:        string(e.Ambiente),
			TipoEmision:     "1",
			RazonSocial:     e.RazonSocial,
			NombreComercial: e.NombreComercial,
			Ruc:             e.RUC,
			ClaveAcceso:     ca,
			CodDoc:          codDoc,
			Estab:           e.Establecimiento,
			PtoEmi:          e.PuntoEmision,
			Secuencial:      secuencial,
			DirMatriz:       e.DireccionMatriz,
		},
	}, nil
}

// DirEstablecimiento is the establishment address, the matriz when unset.
func DirEstablecimiento(e comprobante.Emisor) string {
	if e.DireccionEstablecimiento != "" {
		return e.DireccionEstablecimiento
	}
	return e.DireccionMatriz
}

// ImpuestosDe converts detail-line taxes to their wire form.
func ImpuestosDe(in []comprobante.Impuesto) Impuestos {
	out := make([]Impuesto, len(in))
	for i, imp := range in {
		out[i] = Impuesto{
			Codigo:           imp.Codigo,
			CodigoPorcentaje: imp.CodigoPorcentaje,
			Tarifa:           Money(imp.Tarifa),
			BaseImponible:    Qty(imp.BaseImponible),
			Valor:            Money(imp.Valor),
		}
	}
	return Impuestos{Impuesto: out}
}

// InfoAdicionalDe converts the additional fields, nil when there are none.
func InfoAdicionalDe(in []comprobante.CampoAdicional) *InfoAdicional {
	if len(in) == 0 {
		return nil
	}
	campos := make([]CampoAdicional, len(in))
	for i, kv := range in {
		campos[i] = CampoAdicional(kv)
	}
	return &InfoAdicional{CampoAdicional: campos}
}

// Marshal renders a document with the XML declaration, indented as the
// golden files expect.
func Marshal(doc any) ([]byte, error) {
	b, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(Header), b...), nil
}
