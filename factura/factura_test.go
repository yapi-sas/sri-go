package factura

import (
	"bytes"
	"encoding/xml"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yapi-sas/sri-go/clave"
	"github.com/yapi-sas/sri-go/comprobante"
	"github.com/yapi-sas/sri-go/internal/identificacion"
)

// update regenerates the golden files: go test ./factura -update
var update = flag.Bool("update", false, "regenerate golden files")

const goldenDir = "../testdata/xml"

// Invented test data: the identifications carry a valid check digit and
// belong to no real taxpayer that we know of.
func emisor() comprobante.Emisor {
	return comprobante.Emisor{
		Ambiente:        comprobante.Pruebas,
		RUC:             "1790000001001",
		RazonSocial:     "EMPRESA DE EJEMPLO S.A.S.",
		NombreComercial: "TIENDA DE EJEMPLO",
		DireccionMatriz: "AV. FICTICIA N10-20 Y CALLE INVENTADA, QUITO",
		Establecimiento: "001",
		PuntoEmision:    "001",
	}
}

func numeracion() comprobante.Numeracion {
	return comprobante.Numeracion{Secuencial: 1, CodigoNumerico: "00000001"}
}

func aFactura() Factura {
	email := "cliente@example.com"
	return Factura{
		FechaEmision: "2026-04-04",
		Receptor: comprobante.Receptor{
			TipoIdentificacion: comprobante.IdCedula,
			Identificacion:     "1711111110",
			RazonSocial:        "CLIENTE DE EJEMPLO",
			Direccion:          "CALLE INVENTADA 456, QUITO",
			Email:              &email,
		},
		Items: []Item{{
			CodigoPrincipal:        "SERV-001",
			Descripcion:            "Servicio de prueba",
			Cantidad:               2,
			PrecioUnitario:         15.50,
			Descuento:              1.00,
			PrecioTotalSinImpuesto: 30.00,
			Impuestos: []comprobante.Impuesto{{
				Codigo: "2", CodigoPorcentaje: "4", Tarifa: 15, BaseImponible: 30, Valor: 4.50,
			}},
		}},
		Totales: Totales{
			TotalSinImpuestos: 30,
			TotalDescuento:    1,
			ImporteTotal:      34.50,
			TotalConImpuestos: []TotalImpuesto{{
				Codigo: "2", CodigoPorcentaje: "4", BaseImponible: 30, Valor: 4.50,
			}},
		},
		FormasPago:    []FormaPago{{Codigo: "01", Total: 34.50}},
		InfoAdicional: []comprobante.CampoAdicional{{Nombre: "Email", Valor: email}},
	}
}

func TestTestDataIsInvented(t *testing.T) {
	if err := identificacion.ValidarRUC(emisor().RUC); err != nil {
		t.Errorf("emisor RUC: %v", err)
	}
	if err := identificacion.ValidarCedula(aFactura().Receptor.Identificacion); err != nil {
		t.Errorf("receptor cédula: %v", err)
	}
}

func TestGenerar_Golden(t *testing.T) {
	got, err := Generar(emisor(), aFactura(), numeracion())
	if err != nil {
		t.Fatalf("Generar: %v", err)
	}
	golden(t, "factura_unsigned.golden.xml", got.XML)

	if want := "0404202601179000000100110010010000000010000000111"; got.ClaveAcceso != want {
		t.Errorf("ClaveAcceso = %s, want %s", got.ClaveAcceso, want)
	}
	if got.Secuencial != "000000001" {
		t.Errorf("Secuencial = %s, want 000000001", got.Secuencial)
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join(goldenDir, name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with -update to create it)", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("output differs from %s\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}

// Structural rules that hold whatever the golden file says.
func TestGenerar_Invariants(t *testing.T) {
	f := aFactura()
	f.FechaEmision = "2026-06-15"
	f.InfoAdicional = nil
	e := emisor()
	e.DireccionEstablecimiento = "LOCAL 2, CENTRO COMERCIAL INVENTADO"
	e.ObligadoContabilidad = true
	e.ContribuyenteEspecial = "12345"
	n := comprobante.Numeracion{Secuencial: 42, CodigoNumerico: "87654321"}

	got, err := Generar(e, f, n)
	if err != nil {
		t.Fatalf("Generar: %v", err)
	}
	s := string(got.XML)

	for _, want := range []string{
		`<?xml version="1.0" encoding="UTF-8"?>`,
		`<factura id="comprobante" version="2.1.0">`,
		"<infoTributaria>", "<infoFactura>", "<detalles>", "<detalle>", "<impuestos>",
		"<pagos>", "<pago>", "<totalConImpuestos>",
		"<fechaEmision>15/06/2026</fechaEmision>",
		"<secuencial>000000042</secuencial>",
		"<claveAcceso>" + got.ClaveAcceso + "</claveAcceso>",
		"<codDoc>01</codDoc>",
		"<dirEstablecimiento>LOCAL 2, CENTRO COMERCIAL INVENTADO</dirEstablecimiento>",
		"<contribuyenteEspecial>12345</contribuyenteEspecial>",
		"<obligadoContabilidad>SI</obligadoContabilidad>",
		"<totalSinImpuestos>30.00</totalSinImpuestos>",
		"<importeTotal>34.50</importeTotal>",
		"<cantidad>2.000000</cantidad>",
		"<precioUnitario>15.500000</precioUnitario>",
		"<moneda>DOLAR</moneda>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("XML lacks %s", want)
		}
	}
	for _, bad := range []string{"2026-06-15", "<infoAdicional>"} {
		if strings.Contains(s, bad) {
			t.Errorf("XML must not contain %s", bad)
		}
	}

	p, err := clave.Parse(got.ClaveAcceso)
	if err != nil {
		t.Fatalf("generated clave: %v", err)
	}
	if p.Secuencial != got.Secuencial || p.CodigoNumerico != n.CodigoNumerico || p.CodDoc != "01" {
		t.Errorf("clave segments %+v do not match the document", p)
	}

	var back struct {
		XMLName xml.Name `xml:"factura"`
	}
	if err := xml.Unmarshal(got.XML, &back); err != nil {
		t.Errorf("generated XML does not parse: %v", err)
	}
}

// Text with XML metacharacters is escaped, never injected as markup.
func TestGenerar_EscapesText(t *testing.T) {
	f := aFactura()
	f.Receptor.RazonSocial = `PÉREZ & HIJOS <S.A.> "ÑANDÚ"`
	got, err := Generar(emisor(), f, numeracion())
	if err != nil {
		t.Fatalf("Generar: %v", err)
	}
	if !strings.Contains(string(got.XML), "PÉREZ &amp; HIJOS &lt;S.A.&gt; &#34;ÑANDÚ&#34;") {
		t.Errorf("razón social not escaped:\n%s", got.XML)
	}
}

func TestGenerar_PlazoOnlyWhenSet(t *testing.T) {
	f := aFactura()
	f.FormasPago = []FormaPago{{Codigo: "19", Total: 34.50, Plazo: 30, UnidadTiempo: "dias"}}
	got, err := Generar(emisor(), f, numeracion())
	if err != nil {
		t.Fatalf("Generar: %v", err)
	}
	if !strings.Contains(string(got.XML), "<plazo>30</plazo>") || !strings.Contains(string(got.XML), "<unidadTiempo>dias</unidadTiempo>") {
		t.Errorf("plazo missing:\n%s", got.XML)
	}
}

// Each of these aborts the build; TestGenerar_Golden is the positive control.
func TestGenerar_Rejects(t *testing.T) {
	cases := map[string]func(*comprobante.Emisor, *Factura, *comprobante.Numeracion){
		"sin_items":          func(_ *comprobante.Emisor, f *Factura, _ *comprobante.Numeracion) { f.Items = nil },
		"sin_formas_de_pago": func(_ *comprobante.Emisor, f *Factura, _ *comprobante.Numeracion) { f.FormasPago = nil },
		"fecha_mal_formada":  func(_ *comprobante.Emisor, f *Factura, _ *comprobante.Numeracion) { f.FechaEmision = "04/04/2026" },
		"secuencial_cero":    func(_ *comprobante.Emisor, _ *Factura, n *comprobante.Numeracion) { n.Secuencial = 0 },
		"secuencial_grande":  func(_ *comprobante.Emisor, _ *Factura, n *comprobante.Numeracion) { n.Secuencial = 1_000_000_000 },
		"codigo_numerico":    func(_ *comprobante.Emisor, _ *Factura, n *comprobante.Numeracion) { n.CodigoNumerico = "1" },
		"ambiente":           func(e *comprobante.Emisor, _ *Factura, _ *comprobante.Numeracion) { e.Ambiente = "3" },
		"ruc":                func(e *comprobante.Emisor, _ *Factura, _ *comprobante.Numeracion) { e.RUC = "179000000100" },
		"razon_social":       func(e *comprobante.Emisor, _ *Factura, _ *comprobante.Numeracion) { e.RazonSocial = "" },
		"direccion_matriz":   func(e *comprobante.Emisor, _ *Factura, _ *comprobante.Numeracion) { e.DireccionMatriz = "" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			e, f, n := emisor(), aFactura(), numeracion()
			edit(&e, &f, &n)
			if got, err := Generar(e, f, n); err == nil {
				t.Fatalf("Generar accepted it: %s", got.XML)
			}
		})
	}
}
