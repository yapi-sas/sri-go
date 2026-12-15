package clave

import (
	"strings"
	"testing"
	"time"
)

// The expected values below were computed with an independent implementation
// of the algorithm, checked against a clave de acceso the SRI authorized. The
// RUC 1790000001001 is invented (valid check digit, no real taxpayer intended).
const testRUC = "1790000001001"

func TestModulo11(t *testing.T) {
	tests := []struct {
		name, input, want string
	}{
		{"known_clave", "040420260117900000010011001001000000005000000011", "3"},
		{"remainder_0_gives_0", strings.Repeat("0", 48), "0"},
		// 1 × 2 = 2 → 11 - 2 = 9
		{"single_digit", "1", "9"},
		// 5 × 2 = 10 → 11 - 10 = 1 → "1"
		{"remainder_1_gives_1", "5", "1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Modulo11(tc.input)
			if err != nil {
				t.Fatalf("Modulo11(%q): %v", tc.input, err)
			}
			if got != tc.want {
				t.Errorf("Modulo11(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestModulo11_RejectsNonDigit(t *testing.T) {
	for _, in := range []string{"04042026011790000001001100100100000000500000001X", "", " 1"} {
		if got, err := Modulo11(in); err == nil {
			t.Errorf("Modulo11(%q) = %q, want an error", in, got)
		}
	}
}

func validParams() Params {
	return Params{
		Fecha:          time.Date(2026, 4, 4, 0, 0, 0, 0, time.UTC),
		CodDoc:         "01",
		RUC:            testRUC,
		Ambiente:       "1",
		Estab:          "001",
		PtoEmi:         "001",
		Secuencial:     "000000005",
		CodigoNumerico: "00000001",
	}
}

func TestGenerar(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Params)
		want string
	}{
		{"factura_pruebas", func(*Params) {}, "0404202601179000000100110010010000000050000000113"},
		{"produccion_other_point", func(p *Params) {
			p.Fecha = time.Date(2026, 1, 15, 23, 59, 0, 0, time.UTC)
			p.Ambiente, p.Estab, p.PtoEmi = "2", "002", "003"
			p.Secuencial, p.CodigoNumerico = "000009999", "99999999"
		}, "1501202601179000000100120020030000099999999999916"},
		{"nota_credito", func(p *Params) {
			p.CodDoc, p.Secuencial = "04", "000000001"
		}, "0404202604179000000100110010010000000010000000110"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := validParams()
			tc.edit(&p)
			got, err := Generar(p)
			if err != nil {
				t.Fatalf("Generar: %v", err)
			}
			if got != tc.want {
				t.Errorf("Generar =\n  %s\nwant\n  %s", got, tc.want)
			}
			if _, err := Parse(got); err != nil {
				t.Errorf("Parse(Generar(...)) = %v", err)
			}
		})
	}
}

// Every malformed segment aborts the build. The positive control is
// TestGenerar: the same params with nothing edited do produce a clave.
func TestGenerar_RejectsMalformedSegments(t *testing.T) {
	cases := map[string]func(*Params){
		"ruc_no_numerico":        func(p *Params) { p.RUC = "179000000100X" },
		"ruc_corto":              func(p *Params) { p.RUC = "179000000" },
		"estab_no_numerico":      func(p *Params) { p.Estab = "0O1" },
		"estab_largo":            func(p *Params) { p.Estab = "0001" },
		"pto_corto":              func(p *Params) { p.PtoEmi = "01" },
		"ambiente_vacio":         func(p *Params) { p.Ambiente = "" },
		"ambiente_desconocido":   func(p *Params) { p.Ambiente = "3" },
		"secuencial_largo":       func(p *Params) { p.Secuencial = "0000000050" },
		"codigo_numerico_vacio":  func(p *Params) { p.CodigoNumerico = "" },
		"codigo_numerico_letras": func(p *Params) { p.CodigoNumerico = "ABCDEFGH" },
		"cod_doc_un_digito":      func(p *Params) { p.CodDoc = "1" },
		"fecha_cero":             func(p *Params) { p.Fecha = time.Time{} },
		"segmentos_compensados":  func(p *Params) { p.Estab, p.PtoEmi = "0010", "01" }, // right total length, wrong segments
		"anio_de_cinco_digitos":  func(p *Params) { p.Fecha = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			p := validParams()
			edit(&p)
			got, err := Generar(p)
			if err == nil {
				t.Fatalf("Generar accepted malformed params and returned %q", got)
			}
			if got != "" {
				t.Fatalf("expected empty clave on error, got %q", got)
			}
		})
	}
}

func TestParse(t *testing.T) {
	const c = "3103202601179000000100110010010000000421234567817"
	got, err := Parse(c)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := Partes{
		Fecha:          time.Date(2026, 3, 31, 0, 0, 0, 0, time.UTC),
		CodDoc:         "01",
		RUC:            testRUC,
		Ambiente:       "1",
		Estab:          "001",
		PtoEmi:         "001",
		Secuencial:     "000000042",
		CodigoNumerico: "12345678",
		TipoEmision:    "1",
	}
	if got != want {
		t.Errorf("Parse =\n  %+v\nwant\n  %+v", got, want)
	}
}

func TestParse_Rejects(t *testing.T) {
	const good = "3103202601179000000100110010010000000421234567817"
	cases := map[string]string{
		"wrong_check_digit": good[:48] + "0",
		"short":             good[:48],
		"letter":            "X" + good[1:],
		"impossible_date":   "3102202601179000000100110010010000000421234567810", // valid check digit, 31 Feb
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(c); err == nil {
				t.Errorf("Parse(%q) accepted an invalid clave", c)
			}
		})
	}
}
