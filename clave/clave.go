// Package clave builds and checks the 49-digit clave de acceso, the legal
// identifier of every SRI electronic document.
//
// Format (Ficha Técnica de Comprobantes Electrónicos, sección 4):
//
//	DDMMAAAA(8) codDoc(2) RUC(13) ambiente(1) estab(3) ptoEmi(3)
//	secuencial(9) codigoNumerico(8) tipoEmision(1) verificador(1)
package clave

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Longitud is the length of a clave de acceso.
const Longitud = 49

// baseLen is the length of the clave before its check digit.
const baseLen = Longitud - 1

// tipoEmisionNormal is the only emission type the SRI still accepts.
const tipoEmisionNormal = "1"

// Params are the segments of a clave de acceso.
type Params struct {
	Fecha          time.Time // emission date; only the calendar day is used
	CodDoc         string    // 2 digits, e.g. "01" for a factura
	RUC            string    // 13 digits
	Ambiente       string    // "1" pruebas, "2" producción
	Estab          string    // 3 digits
	PtoEmi         string    // 3 digits
	Secuencial     string    // 9 digits
	CodigoNumerico string    // 8 digits
}

// Generar builds the clave de acceso for p.
//
// Every segment is validated rather than trusted: a malformed segment would
// otherwise produce a 49-character key with a silently wrong check digit,
// which the SRI rejects with an opaque error.
func Generar(p Params) (string, error) {
	segs := []struct {
		name, value string
		n           int
	}{
		{"codDoc", p.CodDoc, 2},
		{"ruc", p.RUC, 13},
		{"ambiente", p.Ambiente, 1},
		{"estab", p.Estab, 3},
		{"ptoEmi", p.PtoEmi, 3},
		{"secuencial", p.Secuencial, 9},
		{"codigoNumerico", p.CodigoNumerico, 8},
	}
	for _, s := range segs {
		if len(s.value) != s.n || !digits(s.value) {
			return "", fmt.Errorf("clave de acceso: %s %q must be %d digits", s.name, s.value, s.n)
		}
	}
	if p.Ambiente != "1" && p.Ambiente != "2" {
		return "", fmt.Errorf("clave de acceso: ambiente %q must be \"1\" or \"2\"", p.Ambiente)
	}
	if p.Fecha.IsZero() {
		return "", errors.New("clave de acceso: fecha is required")
	}
	if y := p.Fecha.Year(); y < 1000 || y > 9999 {
		return "", fmt.Errorf("clave de acceso: year %d does not fit in 4 digits", y)
	}

	base := fmt.Sprintf("%02d%02d%04d", p.Fecha.Day(), int(p.Fecha.Month()), p.Fecha.Year()) +
		p.CodDoc + p.RUC + p.Ambiente + p.Estab + p.PtoEmi + p.Secuencial +
		p.CodigoNumerico + tipoEmisionNormal

	check, err := Modulo11(base)
	if err != nil {
		return "", err
	}
	return base + check, nil
}

// Modulo11 computes the SRI check digit of a numeric string. Weights cycle
// through 2..7 from right to left; a result of 11 is "0" and 10 is "1".
//
// A non-digit is an error instead of counting as zero, which would yield a
// well-formed but wrong check digit.
func Modulo11(base string) (string, error) {
	if base == "" {
		return "", errors.New("clave de acceso: empty base")
	}
	coefs := [...]int{2, 3, 4, 5, 6, 7}
	sum := 0
	n := len(base)
	for i := n - 1; i >= 0; i-- {
		c := base[i]
		if c < '0' || c > '9' {
			return "", fmt.Errorf("clave de acceso: non-numeric character %q at position %d", string(c), i)
		}
		sum += int(c-'0') * coefs[(n-1-i)%len(coefs)]
	}
	switch rem := 11 - (sum % 11); rem {
	case 11:
		return "0", nil
	case 10:
		return "1", nil
	default:
		return strconv.Itoa(rem), nil
	}
}

// Partes are the segments read back from a clave de acceso.
type Partes struct {
	Fecha          time.Time // midnight UTC of the emission date
	CodDoc         string
	RUC            string
	Ambiente       string
	Estab          string
	PtoEmi         string
	Secuencial     string
	CodigoNumerico string
	TipoEmision    string
}

// Parse checks a clave de acceso (length, digits, date and check digit) and
// returns its segments.
func Parse(c string) (Partes, error) {
	if len(c) != Longitud || !digits(c) {
		return Partes{}, fmt.Errorf("clave de acceso: must be %d digits", Longitud)
	}
	want, err := Modulo11(c[:baseLen])
	if err != nil {
		return Partes{}, err
	}
	if c[baseLen:] != want {
		return Partes{}, errors.New("clave de acceso: wrong check digit")
	}
	fecha, err := time.Parse("02012006", c[0:8])
	if err != nil {
		return Partes{}, fmt.Errorf("clave de acceso: invalid date %q", c[0:8])
	}
	return Partes{
		Fecha:          fecha,
		CodDoc:         c[8:10],
		RUC:            c[10:23],
		Ambiente:       c[23:24],
		Estab:          c[24:27],
		PtoEmi:         c[27:30],
		Secuencial:     c[30:39],
		CodigoNumerico: c[39:47],
		TipoEmision:    c[47:48],
	}, nil
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
