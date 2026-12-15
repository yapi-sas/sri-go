package notacredito

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yapi-sas/sri-go/clave"
	"github.com/yapi-sas/sri-go/comprobante"
	"github.com/yapi-sas/sri-go/internal/identificacion"
)

// update regenerates the golden files: go test ./notacredito -update
var update = flag.Bool("update", false, "regenerate golden files")

const goldenDir = "../testdata/xml"

// Invented test data, with valid check digits.
func emisor() comprobante.Emisor {
	return comprobante.Emisor{
		Ambiente:        comprobante.Pruebas,
		RUC:             "1790000001001",
		RazonSocial:     "EMPRESA DE EJEMPLO S.A.S.",
		DireccionMatriz: "AV. FICTICIA N10-20 Y CALLE INVENTADA, QUITO",
		Establecimiento: "001",
		PuntoEmision:    "001",
	}
}

func numeracion() comprobante.Numeracion {
	return comprobante.Numeracion{Secuencial: 1, CodigoNumerico: "00000001"}
}

func aNota() NotaCredito {
	return NotaCredito{
		FechaEmision: "2026-04-04",
		Receptor: comprobante.Receptor{
			TipoIdentificacion: comprobante.IdCedula,
			Identificacion:     "1711111110",
			RazonSocial:        "CLIENTE DE EJEMPLO",
			Direccion:          "CALLE INVENTADA 456, QUITO",
		},
		CodDocModificado:        comprobante.CodFactura,
		NumDocModificado:        "001-001-000000005",
		FechaEmisionDocSustento: "2026-04-01",
		TotalSinImpuestos:       100,
		ValorModificacion:       115,
		Motivo:                  "Devolución de mercadería",
		TotalConImpuestos: []TotalImpuesto{
			{Codigo: "2", CodigoPorcentaje: "4", BaseImponible: 100, Valor: 15},
		},
		Items: []Item{{
			CodigoPrincipal:        "PROD-001",
			Descripcion:            "Producto devuelto",
			Cantidad:               1,
			PrecioUnitario:         100,
			PrecioTotalSinImpuesto: 100,
			Impuestos: []comprobante.Impuesto{
				{Codigo: "2", CodigoPorcentaje: "4", Tarifa: 15, BaseImponible: 100, Valor: 15},
			},
		}},
		InfoAdicional: []comprobante.CampoAdicional{{Nombre: "Referencia", Valor: "NC-2026-001"}},
	}
}

func TestTestDataIsInvented(t *testing.T) {
	if err := identificacion.ValidarRUC(emisor().RUC); err != nil {
		t.Errorf("emisor RUC: %v", err)
	}
	if err := identificacion.ValidarCedula(aNota().Receptor.Identificacion); err != nil {
		t.Errorf("receptor cédula: %v", err)
	}
}

func TestGenerar_Golden(t *testing.T) {
	got, err := Generar(emisor(), aNota(), numeracion())
	if err != nil {
		t.Fatalf("Generar: %v", err)
	}
	path := filepath.Join(goldenDir, "nota_credito_unsigned.golden.xml")
	if *update {
		if err := os.WriteFile(path, got.XML, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	} else {
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read golden %s: %v (run with -update to create it)", path, err)
		}
		if !bytes.Equal(got.XML, want) {
			t.Errorf("output differs from %s\n--- got\n%s\n--- want\n%s", path, got.XML, want)
		}
	}
	// Computed independently of package clave (see clave_test.go).
	if want := "0404202604179000000100110010010000000010000000110"; got.ClaveAcceso != want {
		t.Errorf("ClaveAcceso = %s, want %s", got.ClaveAcceso, want)
	}
}

func TestGenerar_Invariants(t *testing.T) {
	nc := aNota()
	nc.FechaEmision = "2026-06-15"
	nc.FechaEmisionDocSustento = "2026-06-10"
	nc.NumDocModificado = "001-001-000000042"
	nc.Motivo = "Error en precio"
	nc.InfoAdicional = nil
	aux := "AUX-9"
	nc.Items[0].CodigoAuxiliar = &aux
	e := emisor()
	e.ContribuyenteEspecial = "12345"

	got, err := Generar(e, nc, comprobante.Numeracion{Secuencial: 42, CodigoNumerico: "87654321"})
	if err != nil {
		t.Fatalf("Generar: %v", err)
	}
	s := string(got.XML)

	for _, want := range []string{
		`<notaCredito id="comprobante" version="1.1.0">`,
		"<infoTributaria>", "<infoNotaCredito>", "<detalles>", "<detalle>", "<impuestos>", "<totalConImpuestos>",
		"<codDoc>04</codDoc>",
		"<fechaEmision>15/06/2026</fechaEmision>",
		"<fechaEmisionDocSustento>10/06/2026</fechaEmisionDocSustento>",
		"<codDocModificado>01</codDocModificado>",
		"<numDocModificado>001-001-000000042</numDocModificado>",
		"<motivo>Error en precio</motivo>",
		"<codigoInterno>PROD-001</codigoInterno>",
		"<codigoAdicional>AUX-9</codigoAdicional>",
		"<descuento>0.00</descuento>",
		"<totalSinImpuestos>100.00</totalSinImpuestos>",
		"<valorModificacion>115.00</valorModificacion>",
		"<moneda>DOLAR</moneda>",
		"<contribuyenteEspecial>12345</contribuyenteEspecial>",
		"<obligadoContabilidad>NO</obligadoContabilidad>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("XML lacks %s", want)
		}
	}
	// Elements of the factura schema that the credit note schema rejects.
	for _, bad := range []string{"2026-06-15", "2026-06-10", "<pagos>", "<codigoPrincipal>", "<descuentoAdicional>", "<infoAdicional>"} {
		if strings.Contains(s, bad) {
			t.Errorf("XML must not contain %s", bad)
		}
	}

	p, err := clave.Parse(got.ClaveAcceso)
	if err != nil {
		t.Fatalf("generated clave: %v", err)
	}
	if p.CodDoc != comprobante.CodNotaCredito || p.Secuencial != "000000042" {
		t.Errorf("clave segments %+v do not match the document", p)
	}
}

// TestGenerar_Golden is the positive control for each rejection.
func TestGenerar_Rejects(t *testing.T) {
	cases := map[string]func(*NotaCredito){
		"sin_items":      func(nc *NotaCredito) { nc.Items = nil },
		"sin_motivo":     func(nc *NotaCredito) { nc.Motivo = "" },
		"sin_cod_doc":    func(nc *NotaCredito) { nc.CodDocModificado = "" },
		"sin_num_doc":    func(nc *NotaCredito) { nc.NumDocModificado = "" },
		"fecha_sustento": func(nc *NotaCredito) { nc.FechaEmisionDocSustento = "" },
		"fecha_emision":  func(nc *NotaCredito) { nc.FechaEmision = "2026-13-01" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			nc := aNota()
			edit(&nc)
			if got, err := Generar(emisor(), nc, numeracion()); err == nil {
				t.Fatalf("Generar accepted it: %s", got.XML)
			}
		})
	}
}
