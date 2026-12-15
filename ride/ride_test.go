package ride

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yapi-sas/sri-go/comprobante"
)

const goldenClave = "0404202601179000000100110010010000000010000000111"

func goldenFactura(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../testdata/xml/factura_unsigned.golden.xml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func goldenDocumento(t *testing.T) Documento {
	t.Helper()
	d, err := DesdeXMLAutorizado(goldenFactura(t))
	if err != nil {
		t.Fatalf("DesdeXMLAutorizado: %v", err)
	}
	return Documento{
		Datos:              d,
		NumeroAutorizacion: d.ClaveAcceso,
		FechaAutorizacion:  time.Date(2026, 4, 4, 20, 30, 0, 0, time.UTC),
	}
}

func assertPDF(t *testing.T, b []byte) {
	t.Helper()
	if !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Fatalf("output is not a PDF, starts with %q", b[:min(8, len(b))])
	}
	if !bytes.Contains(b[max(0, len(b)-32):], []byte("%%EOF")) {
		t.Fatal("output is not a complete PDF: no EOF marker")
	}
	// A RIDE with fonts, barcode and QR is well over a few KB.
	if len(b) < 2000 {
		t.Fatalf("PDF suspiciously small: %d bytes", len(b))
	}
}

func TestDesdeXMLAutorizado_ReadsTheFactura(t *testing.T) {
	t.Parallel()
	d, err := DesdeXMLAutorizado(goldenFactura(t))
	if err != nil {
		t.Fatal(err)
	}
	if d.ClaveAcceso != goldenClave || d.Ambiente != comprobante.Pruebas ||
		d.Estab != "001" || d.PtoEmi != "001" || d.Secuencial != "000000001" ||
		d.FechaEmision != "04/04/2026" {
		t.Errorf("header = %+v", d)
	}
	if d.Emisor.RUC != "1790000001001" || d.Emisor.RazonSocial != "EMPRESA DE EJEMPLO S.A.S." {
		t.Errorf("emisor = %+v", d.Emisor)
	}
	if d.Comprador.RazonSocial != "CLIENTE DE EJEMPLO" {
		t.Errorf("comprador = %+v", d.Comprador)
	}
	if len(d.Items) == 0 || d.Items[0].Codigo == "" || d.Items[0].Cantidad == "" {
		t.Errorf("items = %+v", d.Items)
	}
	if len(d.Totales.Subtotales) != 1 || d.Totales.Subtotales[0].Label != "IVA 15%" {
		t.Errorf("subtotales = %+v", d.Totales.Subtotales)
	}
	if d.Totales.ImporteTotal == "" {
		t.Error("ImporteTotal is empty")
	}
	if len(d.Pagos) != 1 || d.Pagos[0].FormaPago != "01" {
		t.Errorf("pagos = %+v", d.Pagos)
	}
	want := CampoAdicional{Nombre: "Email", Valor: "cliente@example.com"}
	if len(d.InfoAdicional) != 1 || d.InfoAdicional[0] != want {
		t.Errorf("infoAdicional = %+v, want [%+v]", d.InfoAdicional, want)
	}
}

// The SRI returns the signed document: the signature must not get in the way.
func TestDesdeXMLAutorizado_IgnoresTheSignature(t *testing.T) {
	t.Parallel()
	signed := bytes.Replace(goldenFactura(t), []byte("</factura>"),
		[]byte(`<ds:Signature xmlns:ds="http://www.w3.org/2000/09/xmldsig#" Id="Signature1"><ds:SignedInfo/></ds:Signature></factura>`), 1)
	d, err := DesdeXMLAutorizado(signed)
	if err != nil {
		t.Fatal(err)
	}
	if d.ClaveAcceso != goldenClave {
		t.Errorf("ClaveAcceso = %q", d.ClaveAcceso)
	}
}

func TestDesdeXMLAutorizado_RejectsWhatIsNotAFactura(t *testing.T) {
	t.Parallel()
	nc, err := os.ReadFile("../testdata/xml/nota_credito_unsigned.golden.xml")
	if err != nil {
		t.Fatal(err)
	}
	f := string(goldenFactura(t))
	cases := map[string]string{
		"nota de crédito":   string(nc),
		"codDoc of another": strings.Replace(f, "<codDoc>01</codDoc>", "<codDoc>07</codDoc>", 1),
		"no claveAcceso":    strings.Replace(f, goldenClave, "", 1),
		"truncated":         f[:len(f)/2],
		"not XML":           "%PDF-1.4",
		"empty":             "",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := DesdeXMLAutorizado([]byte(doc)); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestGenerar_ProducesAPDF(t *testing.T) {
	t.Parallel()
	b, err := Generar(context.Background(), goldenDocumento(t))
	if err != nil {
		t.Fatal(err)
	}
	assertPDF(t, b)
}

// What the RIDE states comes from the document and the SRI's answer, never
// from the moment it is rendered: the PDF's creation date is the authorization
// date, whenever the RIDE is generated.
func TestGenerar_CreationDateIsTheAuthorizationDate(t *testing.T) {
	t.Parallel()
	doc := goldenDocumento(t)
	b, err := Generar(context.Background(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte("/CreationDate (D:20260404203000)"); !bytes.Contains(b, want) {
		t.Errorf("PDF does not carry %s", want)
	}

	// Control: another authorization date gives another creation date.
	doc.FechaAutorizacion = doc.FechaAutorizacion.Add(time.Hour)
	c, err := Generar(context.Background(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(c, []byte("/CreationDate (D:20260404213000)")) {
		t.Error("the creation date did not follow the authorization date")
	}
}

// An authorized document whose date the SRI sent unreadable still gets its
// RIDE, with the date left blank.
func TestGenerar_WithoutAnAuthorizationDate(t *testing.T) {
	t.Parallel()
	doc := goldenDocumento(t)
	doc.FechaAutorizacion = time.Time{}
	b, err := Generar(context.Background(), doc)
	if err != nil {
		t.Fatal(err)
	}
	assertPDF(t, b)
}

func TestGenerar_WithALogo(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := range 8 {
		img.Set(x, x, color.RGBA{R: 200, A: 255})
	}
	var logo bytes.Buffer
	if err := png.Encode(&logo, img); err != nil {
		t.Fatal(err)
	}
	doc := goldenDocumento(t)
	doc.Logo, doc.LogoMIME = logo.Bytes(), "image/png"

	b, err := Generar(context.Background(), doc)
	if err != nil {
		t.Fatal(err)
	}
	assertPDF(t, b)
}

func TestGenerar_Rejects(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*Documento){
		"short clave":          func(d *Documento) { d.ClaveAcceso = "too-short" },
		"clave with bad digit": func(d *Documento) { d.ClaveAcceso = goldenClave[:48] + "0" },
		"no autorización":      func(d *Documento) { d.NumeroAutorizacion = " " },
		"logo of unknown type": func(d *Documento) { d.Logo, d.LogoMIME = []byte("GIF89a"), "image/gif" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			doc := goldenDocumento(t)
			mutate(&doc)
			if _, err := Generar(context.Background(), doc); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestGenerar_CanceledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Generar(ctx, goldenDocumento(t)); err == nil {
		t.Error("rendered with a canceled context")
	}
}

// The date is printed in Ecuador time whatever zone it comes in.
func TestFechaRIDE_IsEcuadorTime(t *testing.T) {
	t.Parallel()
	utc := time.Date(2026, 4, 4, 20, 30, 0, 0, time.UTC)
	if got, want := fechaRIDE(utc), "04/04/2026 15:30:00"; got != want {
		t.Errorf("fechaRIDE(UTC) = %q, want %q", got, want)
	}
	if got := fechaRIDE(time.Time{}); got != "" {
		t.Errorf("fechaRIDE(zero) = %q, want empty", got)
	}
}

func TestImpuestoLabel(t *testing.T) {
	t.Parallel()
	cases := []struct{ codigo, pct, want string }{
		{"2", "0", "IVA 0%"},
		{"2", "2", "IVA 12%"},
		{"2", "4", "IVA 15%"},
		{"2", "5", "IVA 5%"},
		{"2", "6", "NO OBJETO IVA"},
		{"2", "7", "EXENTO IVA"},
		{"2", "10", "IVA 13%"},
		{"2", "99", "IVA cod.99"},
		{"3", "any", "ICE"},
		{"5", "any", "IRBPNR"},
		{"99", "1", "IMPUESTO 99.1"},
	}
	for _, tc := range cases {
		if got := impuestoLabel(tc.codigo, tc.pct); got != tc.want {
			t.Errorf("(%s,%s) = %q, want %q", tc.codigo, tc.pct, got, tc.want)
		}
	}
}

func TestFormatters(t *testing.T) {
	t.Parallel()
	money := map[string]string{"100.000000": "100.00", "100.5": "100.50", "100.123456": "100.12", "100": "100.00", "": "0.00"}
	for in, want := range money {
		if got := formatMoney(in); got != want {
			t.Errorf("formatMoney(%q) = %q, want %q", in, got, want)
		}
	}
	qty := map[string]string{"1.000000": "1", "1.500000": "1.5", "2.250000": "2.25", "3": "3"}
	for in, want := range qty {
		if got := formatQty(in); got != want {
			t.Errorf("formatQty(%q) = %q, want %q", in, got, want)
		}
	}
	if got := groupClave("12345678"); got != "1234567 8" {
		t.Errorf("groupClave = %q", got)
	}
}

// gofpdf writes into the font slices it is given. Fonts are padded with zeros,
// so the bytes usually come out unchanged, but concurrent renders race on them:
// run with -race (as CI does), which fails this test if Generar hands gofpdf
// the embedded slices.
func TestGenerar_LeavesTheEmbeddedFontsIntactAndIsConcurrent(t *testing.T) {
	t.Parallel()
	before := [][]byte{
		bytes.Clone(fontInterRegular), bytes.Clone(fontInterSemiBold), bytes.Clone(fontInterBold),
		bytes.Clone(fontMonoRegular), bytes.Clone(fontMonoSemiBold), bytes.Clone(fontMonoBold),
	}
	doc := goldenDocumento(t)
	done := make(chan error, 4)
	for range 4 {
		go func() {
			_, err := Generar(context.Background(), doc)
			done <- err
		}()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	after := [][]byte{fontInterRegular, fontInterSemiBold, fontInterBold, fontMonoRegular, fontMonoSemiBold, fontMonoBold}
	for i := range before {
		if !bytes.Equal(before[i], after[i]) {
			t.Errorf("embedded font %d was modified by rendering", i)
		}
	}
}
