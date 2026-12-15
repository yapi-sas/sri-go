package firma

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beevik/etree"
	dsig "github.com/russellhaering/goxmldsig"
	"software.sslmate.com/src/go-pkcs12"
)

// unsignedXML is a minimal Factura with invented data. Its root carries
// id="comprobante", the attribute the SRI requires and the one that caused
// the reference-ID collision (bug 9a below).
const unsignedXML = `<?xml version="1.0" encoding="UTF-8"?>
<factura id="comprobante" version="2.1.0">
  <infoTributaria>
    <ambiente>1</ambiente>
    <tipoEmision>1</tipoEmision>
    <razonSocial>EMPRESA DE EJEMPLO S.A.S.</razonSocial>
    <ruc>1790000001001</ruc>
    <claveAcceso>0404202601179000000100110010010000000010000000111</claveAcceso>
    <codDoc>01</codDoc>
    <estab>001</estab>
    <ptoEmi>001</ptoEmi>
    <secuencial>000000001</secuencial>
    <dirMatriz>AV. FICTICIA N10-20 Y CALLE INVENTADA, QUITO</dirMatriz>
  </infoTributaria>
  <infoFactura>
    <fechaEmision>04/04/2026</fechaEmision>
    <obligadoContabilidad>NO</obligadoContabilidad>
    <tipoIdentificacionComprador>07</tipoIdentificacionComprador>
    <razonSocialComprador>CONSUMIDOR FINAL</razonSocialComprador>
    <identificacionComprador>9999999999999</identificacionComprador>
    <totalSinImpuestos>10.00</totalSinImpuestos>
    <totalDescuento>0.00</totalDescuento>
    <totalConImpuestos>
      <totalImpuesto>
        <codigo>2</codigo>
        <codigoPorcentaje>0</codigoPorcentaje>
        <descuentoAdicional>0.00</descuentoAdicional>
        <baseImponible>10.00</baseImponible>
        <valor>0.00</valor>
      </totalImpuesto>
    </totalConImpuestos>
    <propina>0.00</propina>
    <importeTotal>10.00</importeTotal>
    <moneda>DOLAR</moneda>
    <pagos>
      <pago>
        <formaPago>01</formaPago>
        <total>10.00</total>
      </pago>
    </pagos>
  </infoFactura>
  <detalles>
    <detalle>
      <codigoPrincipal>TEST-001</codigoPrincipal>
      <descripcion>Servicio de prueba</descripcion>
      <cantidad>1.000000</cantidad>
      <precioUnitario>10.000000</precioUnitario>
      <descuento>0.00</descuento>
      <precioTotalSinImpuesto>10.000000</precioTotalSinImpuesto>
      <impuestos>
        <impuesto>
          <codigo>2</codigo>
          <codigoPorcentaje>0</codigoPorcentaje>
          <tarifa>0.00</tarifa>
          <baseImponible>10.000000</baseImponible>
          <valor>0.00</valor>
        </impuesto>
      </impuestos>
    </detalle>
  </detalles>
</factura>`

// newCert generates a self-signed RSA certificate. aia, when set, becomes its
// Authority Information Access URL.
func newCert(t *testing.T, cn, aia string, isCA bool) (*rsa.PrivateKey, *x509.Certificate) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	if aia != "" {
		tmpl.IssuingCertificateURL = []string{aia}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return key, cert
}

func newFirmante(t *testing.T, opts ...Opcion) (*Firmante, *x509.Certificate) {
	t.Helper()
	key, cert := newCert(t, "Certificado de Prueba", "", false)
	f, err := Nuevo(key, cert, nil, append([]Opcion{SinDescargaAIA()}, opts...)...)
	if err != nil {
		t.Fatalf("Nuevo: %v", err)
	}
	return f, cert
}

// TestFirmar_Structure guards the three bugs found in the first SRI
// integration:
//
//   - 9a: ReferenceMainDocumentId "comprobante" collided with the root's
//     id="comprobante".
//   - 9b: re-indenting the document after building it changed the C14N
//     output and broke the digest (TestFirmar_VerifiesCryptographically).
//   - 9c: the SRI's Java validator rejected self-closing tags.
func TestFirmar_Structure(t *testing.T) {
	signingAt := time.Date(2026, 4, 4, 9, 35, 3, 0, time.UTC)
	f, _ := newFirmante(t, ConReloj(func() time.Time { return signingAt }))

	b, err := f.Firmar(context.Background(), []byte(unsignedXML))
	if err != nil {
		t.Fatalf("Firmar: %v", err)
	}
	signed := string(b)

	if i := indexSelfClosing(signed); i >= 0 {
		t.Errorf("self-closing tag at %d: ...%s...", i, signed[max(0, i-20):min(len(signed), i+60)])
	}
	for _, want := range []string{
		"<ds:Signature ", "<ds:SignedInfo>", "<ds:SignatureValue ", "<ds:X509Certificate>",
		"QualifyingProperties", "SigningCertificate", "<xades:SigningTime>2026-04-04T09:35:03",
		`URI="#comprobante"`, `<factura id="comprobante"`,
		`xmlns:ds="http://www.w3.org/2000/09/xmldsig#"`,
		`xmlns:xades="http://uri.etsi.org/01903/v1.3.2#"`,
	} {
		if !strings.Contains(signed, want) {
			t.Errorf("signed XML lacks %s", want)
		}
	}
	if n := strings.Count(signed, "<ds:Reference "); n != 2 {
		t.Errorf("want 2 ds:Reference (comprobante + signed properties), got %d", n)
	}
	sigID := extractAttr(signed, "<ds:Signature ", "Id")
	if !strings.HasPrefix(sigID, "Signature") || len(sigID) != len("Signature")+6 {
		t.Errorf("Signature Id %q is not MITyCLib style (Signature + 6 digits)", sigID)
	}
	if !strings.Contains(signed, `Target="#`+sigID+`"`) {
		t.Errorf("QualifyingProperties Target does not point at Signature Id %q", sigID)
	}
}

// The document digest and the RSA signature over SignedInfo verify with an
// independent implementation.
func TestFirmar_VerifiesCryptographically(t *testing.T) {
	f, cert := newFirmante(t)
	signed, err := f.Firmar(context.Background(), []byte(unsignedXML))
	if err != nil {
		t.Fatalf("Firmar: %v", err)
	}
	if err := verify(signed, cert); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}

	// Positive control above; a changed amount must break it.
	tampered := bytes.Replace(signed, []byte("<importeTotal>10.00</importeTotal>"), []byte("<importeTotal>99.00</importeTotal>"), 1)
	if bytes.Equal(tampered, signed) {
		t.Fatal("tampering did not change the document")
	}
	if err := verify(tampered, cert); err == nil {
		t.Fatal("a tampered document verified")
	}
	_, other := newCert(t, "Otro", "", false)
	if err := verify(signed, other); err == nil {
		t.Fatal("verified against a different certificate")
	}
	// The signing time is covered too (signed properties).
	redated := bytes.Replace(signed, []byte("<xades:SigningTime>"), []byte("<xades:SigningTime>1"), 1)
	if err := verify(redated, cert); err == nil {
		t.Fatal("a re-dated signature verified")
	}
}

// verify checks an enveloped XAdES-BES signature the way the SRI does: every
// ds:Reference digest (the document without its signature, and the signed
// properties) and the RSA-SHA256 signature over ds:SignedInfo, all with
// exclusive C14N. goxmldsig v1.1.0 cannot do it: it checks only the last
// reference of a multi-reference signature.
func verify(signed []byte, cert *x509.Certificate) error {
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(signed); err != nil {
		return err
	}
	root := doc.Root()
	sig := root.SelectElement("ds:Signature")
	if sig == nil {
		return errors.New("no ds:Signature")
	}
	c14n := dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
	qualified := func(el *etree.Element) *etree.Element {
		c := el.Copy()
		c.CreateAttr("xmlns:ds", dsig.Namespace)
		c.CreateAttr("xmlns:xades", "http://uri.etsi.org/01903/v1.3.2#")
		return c
	}
	digest := func(el *etree.Element) (string, error) {
		b, err := c14n.Canonicalize(el)
		if err != nil {
			return "", err
		}
		h := sha256.Sum256(b)
		return base64.StdEncoding.EncodeToString(h[:]), nil
	}

	signedInfo := sig.SelectElement("ds:SignedInfo")
	if signedInfo == nil {
		return errors.New("no ds:SignedInfo")
	}
	if m := signedInfo.FindElement("ds:SignatureMethod"); m == nil || m.SelectAttrValue("Algorithm", "") != "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256" {
		return errors.New("signature method is not rsa-sha256")
	}
	refs := signedInfo.SelectElements("ds:Reference")
	if len(refs) != 2 {
		return fmt.Errorf("want 2 references, got %d", len(refs))
	}
	for _, ref := range refs {
		uri := ref.SelectAttrValue("URI", "")
		var target *etree.Element
		if uri == "#"+root.SelectAttrValue("id", "") {
			target = root.Copy()
			target.RemoveChild(target.SelectElement("ds:Signature"))
		} else if el := sig.FindElement("//[@Id='" + strings.TrimPrefix(uri, "#") + "']"); el != nil {
			target = qualified(el)
		} else {
			return fmt.Errorf("reference %s points nowhere", uri)
		}
		got, err := digest(target)
		if err != nil {
			return err
		}
		if want := strings.TrimSpace(ref.SelectElement("ds:DigestValue").Text()); got != want {
			return fmt.Errorf("digest of %s does not match", uri)
		}
	}

	canon, err := c14n.Canonicalize(qualified(signedInfo))
	if err != nil {
		return err
	}
	sv, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(sig.SelectElement("ds:SignatureValue").Text()), ""))
	if err != nil {
		return err
	}
	h := sha256.Sum256(canon)
	return rsa.VerifyPKCS1v15(cert.PublicKey.(*rsa.PublicKey), crypto.SHA256, h[:], sv)
}

func TestFirmar_DoesNotModifyInput(t *testing.T) {
	f, _ := newFirmante(t)
	in := []byte(unsignedXML)
	if _, err := f.Firmar(context.Background(), in); err != nil {
		t.Fatalf("Firmar: %v", err)
	}
	if string(in) != unsignedXML {
		t.Fatal("Firmar modified its input")
	}
}

func TestFirmar_RejectsInvalidXML(t *testing.T) {
	f, _ := newFirmante(t)
	for _, in := range []string{"", "not xml", "<factura id=\"comprobante\">"} {
		if _, err := f.Firmar(context.Background(), []byte(in)); err == nil {
			t.Errorf("Firmar(%q) accepted it", in)
		}
	}
}

func TestNuevo_RejectsMismatchedKey(t *testing.T) {
	key, _ := newCert(t, "A", "", false)
	_, cert := newCert(t, "B", "", false)
	if _, err := Nuevo(key, cert, nil); err == nil {
		t.Fatal("Nuevo accepted a key that does not match the certificate")
	}
	if _, err := Nuevo(nil, cert, nil); err == nil {
		t.Fatal("Nuevo accepted a nil key")
	}
}

func TestDesdeP12(t *testing.T) {
	key, cert := newCert(t, "Certificado de Prueba", "", false)
	_, ca := newCert(t, "CA de Prueba", "", true)
	p12, err := pkcs12.Modern.Encode(key, cert, []*x509.Certificate{ca}, "clave-de-prueba")
	if err != nil {
		t.Fatalf("encode p12: %v", err)
	}

	if _, err := DesdeP12(p12, "otra"); err == nil {
		t.Fatal("DesdeP12 accepted a wrong password")
	}

	f, err := DesdeP12(p12, "clave-de-prueba")
	if err != nil {
		t.Fatalf("DesdeP12: %v", err)
	}
	if !f.Certificado().Equal(cert) {
		t.Fatal("Certificado() is not the P12's certificate")
	}
	signed, err := f.Firmar(context.Background(), []byte(unsignedXML))
	if err != nil {
		t.Fatalf("Firmar: %v", err)
	}
	// The chain from the P12 is embedded without downloading anything.
	if n := strings.Count(string(signed), "<ds:X509Certificate>"); n != 2 {
		t.Fatalf("want leaf + CA in X509Data, got %d certificates", n)
	}
	if err := verify(signed, cert); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
}

func TestExpandSelfClosingTags(t *testing.T) {
	for in, want := range map[string]string{
		`<ds:DigestMethod Algorithm="http://www.w3.org/2001/04/xmlenc#sha256"/>`: `<ds:DigestMethod Algorithm="http://www.w3.org/2001/04/xmlenc#sha256"></ds:DigestMethod>`,
		`<foo/>`: `<foo></foo>`,
		`<ds:DigestValue>abc123</ds:DigestValue>`:       `<ds:DigestValue>abc123</ds:DigestValue>`,
		`<a/><b attr="x"/><c>text</c>`:                  `<a></a><b attr="x"></b><c>text</c>`,
		`<?xml version="1.0" encoding="UTF-8"?><root/>`: `<?xml version="1.0" encoding="UTF-8"?><root></root>`,
	} {
		if got := string(expandSelfClosingTags([]byte(in))); got != want {
			t.Errorf("expand(%s) = %s, want %s", in, got, want)
		}
	}
}

// ── AIA chain download ──────────────────────────────────────────────────────

func caServer(t *testing.T, der []byte, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/pkix-cert")
		_, _ = w.Write(der)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The chain is downloaded once and embedded; later signatures reuse it.
func TestFirmar_DownloadsChainOnce(t *testing.T) {
	_, ca := newCert(t, "CA de Prueba", "", true)
	var hits atomic.Int32
	srv := caServer(t, ca.Raw, &hits)

	key, cert := newCert(t, "Certificado de Prueba", srv.URL, false)
	f, err := Nuevo(key, cert, nil, ConClienteHTTP(srv.Client()))
	if err != nil {
		t.Fatalf("Nuevo: %v", err)
	}
	for range 3 {
		signed, err := f.Firmar(context.Background(), []byte(unsignedXML))
		if err != nil {
			t.Fatalf("Firmar: %v", err)
		}
		if n := strings.Count(string(signed), "<ds:X509Certificate>"); n != 2 {
			t.Fatalf("want leaf + CA, got %d certificates", n)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("CA host hit %d times, want 1", got)
	}
}

// A failed download still signs (without the chain) and is retried next time.
func TestFirmar_RetriesFailedDownload(t *testing.T) {
	_, ca := newCert(t, "CA de Prueba", "", true)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(ca.Raw)
	}))
	t.Cleanup(srv.Close)

	key, cert := newCert(t, "Certificado de Prueba", srv.URL, false)
	f, err := Nuevo(key, cert, nil, ConClienteHTTP(srv.Client()))
	if err != nil {
		t.Fatalf("Nuevo: %v", err)
	}
	first, err := f.Firmar(context.Background(), []byte(unsignedXML))
	if err != nil {
		t.Fatalf("first Firmar: %v", err)
	}
	if n := strings.Count(string(first), "<ds:X509Certificate>"); n != 1 {
		t.Fatalf("first signature: want only the leaf, got %d certificates", n)
	}
	second, err := f.Firmar(context.Background(), []byte(unsignedXML))
	if err != nil {
		t.Fatalf("second Firmar: %v", err)
	}
	if n := strings.Count(string(second), "<ds:X509Certificate>"); n != 2 {
		t.Fatalf("second signature: want leaf + CA, got %d certificates", n)
	}
}

func TestSinDescargaAIA_MakesNoRequest(t *testing.T) {
	var hits atomic.Int32
	srv := caServer(t, nil, &hits)
	key, cert := newCert(t, "Certificado de Prueba", srv.URL, false)
	f, err := Nuevo(key, cert, nil, SinDescargaAIA(), ConClienteHTTP(srv.Client()))
	if err != nil {
		t.Fatalf("Nuevo: %v", err)
	}
	if _, err := f.Firmar(context.Background(), []byte(unsignedXML)); err != nil {
		t.Fatalf("Firmar: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("SinDescargaAIA still downloaded the chain")
	}
}

// A hung CA host must not outlive the caller's context.
func TestFetchAIACerts_HonorsContextCancellation(t *testing.T) {
	t.Parallel()
	released := make(chan struct{})
	t.Cleanup(func() { close(released) })
	hit := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case hit <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-released:
		}
	}))
	t.Cleanup(srv.Close)
	_, leaf := newCert(t, "Hoja", srv.URL, false)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan []*x509.Certificate, 1)
	go func() { done <- fetchAIACerts(ctx, &http.Client{Timeout: 10 * time.Second}, leaf) }()

	select {
	case <-hit:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("AIA endpoint was never called")
	}
	cancel()
	select {
	case chain := <-done:
		if len(chain) != 0 {
			t.Fatalf("want no certificates from a canceled fetch, got %d", len(chain))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fetchAIACerts ignored the context cancellation")
	}
}

func TestFetchAIACerts_StopsAtUnreachableHost(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // connection refused
	_, leaf := newCert(t, "Hoja", srv.URL, false)
	if chain := fetchAIACerts(context.Background(), http.DefaultClient, leaf); len(chain) != 0 {
		t.Fatalf("want an empty chain, got %d", len(chain))
	}
}

func TestFetchAIACerts_RejectsErrorStatusAndGarbage(t *testing.T) {
	t.Parallel()
	for name, h := range map[string]http.HandlerFunc{
		"status_404": func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) },
		"garbage":    func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("not a certificate")) },
	} {
		srv := httptest.NewServer(h)
		_, leaf := newCert(t, "Hoja", srv.URL, false)
		if chain := fetchAIACerts(context.Background(), srv.Client(), leaf); len(chain) != 0 {
			t.Errorf("%s: want an empty chain, got %d", name, len(chain))
		}
		srv.Close()
	}
}

// PEM responses are accepted too; the walk stops at a self-signed root.
func TestFetchAIACerts_PEMAndStopsAtRoot(t *testing.T) {
	t.Parallel()
	var srvURL string
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		// A self-signed root whose own AIA points back here: following it
		// would loop.
		_, root := newCert(t, "Raíz", srvURL, true)
		_, _ = w.Write([]byte("-----BEGIN CERTIFICATE-----\n" + base64LineWrap(root.Raw) + "\n-----END CERTIFICATE-----\n"))
	}))
	t.Cleanup(srv.Close)
	srvURL = srv.URL
	_, leaf := newCert(t, "Hoja", srv.URL, false)

	chain := fetchAIACerts(context.Background(), srv.Client(), leaf)
	if len(chain) != 1 || chain[0].Subject.CommonName != "Raíz" {
		t.Fatalf("want [Raíz], got %d certificates", len(chain))
	}
	if hits.Load() != 1 {
		t.Fatalf("walked past the self-signed root: %d requests", hits.Load())
	}
}

// ── helpers ─────────────────────────────────────────────────────────────────

// indexSelfClosing returns the index of the first self-closing tag in s, or
// -1. It skips <?...?> and <!...>.
func indexSelfClosing(s string) int {
	for i := 0; i < len(s)-2; i++ {
		if s[i] != '<' || s[i+1] == '?' || s[i+1] == '!' {
			continue
		}
		j := strings.Index(s[i:], ">")
		if j < 0 {
			break
		}
		if strings.HasSuffix(s[i:i+j+1], "/>") {
			return i
		}
		i += j
	}
	return -1
}

// extractAttr returns attribute attr of the first tag starting with prefix.
func extractAttr(s, prefix, attr string) string {
	idx := strings.Index(s, prefix)
	if idx < 0 {
		return ""
	}
	end := strings.Index(s[idx:], ">")
	if end < 0 {
		return ""
	}
	tag := s[idx : idx+end+1]
	needle := attr + `="`
	i := strings.Index(tag, needle)
	if i < 0 {
		return ""
	}
	i += len(needle)
	j := strings.Index(tag[i:], `"`)
	if j < 0 {
		return ""
	}
	return tag[i : i+j]
}

// ── AIA and SSRF ────────────────────────────────────────────────────────────

// The AIA URL is written by whoever issued the certificate. With the default
// client, a certificate pointing at an internal address (here, loopback) is
// signed without its chain and the address is never contacted. The control
// case, with a client that allows loopback, proves the server and the
// certificate are otherwise good.
func TestFirmar_DefaultClientNeverContactsInternalAIA(t *testing.T) {
	_, ca := newCert(t, "CA de Prueba", "", true)
	var hits atomic.Int32
	srv := caServer(t, ca.Raw, &hits)
	key, cert := newCert(t, "Certificado de Prueba", srv.URL, false)

	for _, tc := range []struct {
		name      string
		opts      []Opcion
		wantCerts int
		wantHits  int32
	}{
		{"default_client", nil, 1, 0},
		{"control_loopback_allowed", []Opcion{ConClienteHTTP(srv.Client())}, 2, 1},
	} {
		hits.Store(0)
		f, err := Nuevo(key, cert, nil, tc.opts...)
		if err != nil {
			t.Fatalf("%s: Nuevo: %v", tc.name, err)
		}
		signed, err := f.Firmar(context.Background(), []byte(unsignedXML))
		if err != nil {
			t.Fatalf("%s: Firmar: %v", tc.name, err)
		}
		if n := strings.Count(string(signed), "<ds:X509Certificate>"); n != tc.wantCerts {
			t.Errorf("%s: %d certificates embedded, want %d", tc.name, n, tc.wantCerts)
		}
		if got := hits.Load(); got != tc.wantHits {
			t.Errorf("%s: AIA host hit %d times, want %d", tc.name, got, tc.wantHits)
		}
	}
}

type recordingTransport struct{ calls atomic.Int32 }

func (r *recordingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls.Add(1)
	return nil, errors.New("recorded")
}

// Only http and https AIA URLs leave the process, whatever client is used.
func TestFetchCertFromURL_OnlyHTTPAndHTTPS(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"ldap://ca.example/cn=CA", "file:///etc/passwd", "ftp://ca.example/ca.crt", "gopher://ca.example/"} {
		rt := &recordingTransport{}
		if _, err := fetchCertFromURL(context.Background(), &http.Client{Transport: rt}, u); err == nil {
			t.Errorf("%s: want an error", u)
		}
		if rt.calls.Load() != 0 {
			t.Errorf("%s: reached the transport", u)
		}
	}
	// Control: an http URL does reach the transport.
	rt := &recordingTransport{}
	_, _ = fetchCertFromURL(context.Background(), &http.Client{Transport: rt}, "http://ca.example/ca.crt")
	if rt.calls.Load() != 1 {
		t.Fatalf("http URL reached the transport %d times, want 1", rt.calls.Load())
	}
}

func TestDefaultHTTPClient_RedirectsAndProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.example:3128")
	c := defaultHTTPClient()
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Fatal("the default client must not use a proxy: the guard would check the proxy's address, not the target's")
	}
	req := func(raw string) *http.Request {
		r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	via := func(n int) []*http.Request { return make([]*http.Request, n) }

	if err := c.CheckRedirect(req("https://ca.example/b.crt"), via(1)); err != nil {
		t.Errorf("one https redirect: %v", err) // control
	}
	if err := c.CheckRedirect(req("https://ca.example/b.crt"), via(3)); err != nil {
		t.Errorf("a third redirect was refused: %v", err) // control: three are allowed
	}
	if err := c.CheckRedirect(req("https://ca.example/b.crt"), via(4)); err == nil {
		t.Error("a fourth redirect was allowed")
	}
	if err := c.CheckRedirect(req("file:///etc/passwd"), via(1)); err == nil {
		t.Error("a redirect to file:// was allowed")
	}
}
