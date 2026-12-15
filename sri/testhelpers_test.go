package sri

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fixtureDir holds SOAP responses shaped after the SRI's published WSDLs
// (RecepcionComprobantesOffline and AutorizacionComprobantesOffline): the
// ns2-prefixed operation wrapper, unqualified inner elements, element order and
// types. They are written from that contract, not captured from the live
// service — except autorizacion_sin_autorizaciones.xml, which is the pruebas
// service's own answer with the access key replaced. go test runs in the
// package directory, hence the three levels up.
const fixtureDir = "../testdata/soap"

// testClave is the 49-digit access key every fixture refers to.
const testClave = "3103202601179000000100110010010000000421234567817"

// SRI hosts and paths, as published in the service WSDLs.
const (
	wantHostPruebas       = "celcer.sri.gob.ec"
	wantHostProduccion    = "cel.sri.gob.ec"
	wantPathReception     = "/comprobantes-electronicos-ws/RecepcionComprobantesOffline"
	wantPathAuthorization = "/comprobantes-electronicos-ws/AutorizacionComprobantesOffline"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

// ── Fake SRI ──────────────────────────────────────────────────────────────────

// sriRequest is one request as the SRI would have received it.
type sriRequest struct {
	Host        string
	Path        string
	Method      string
	ContentType string
	SOAPAction  string
	Body        string
}

// fakeSRI is a local HTTPS server standing in for both SRI environments.
type fakeSRI struct {
	mu       sync.Mutex
	requests []sriRequest
	dialed   []string
	handler  http.HandlerFunc
}

func (f *fakeSRI) setHandler(h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = h
}

// respond makes every following request get the given status and body.
func (f *fakeSRI) respond(status int, body []byte) {
	f.setHandler(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/xml;charset=UTF-8")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
}

// hang makes every following request stay unanswered until the client gives up.
func (f *fakeSRI) hang(t *testing.T) {
	t.Helper()
	released := make(chan struct{})
	t.Cleanup(func() { close(released) })
	f.setHandler(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-released:
		}
	})
}

func (f *fakeSRI) Requests() []sriRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sriRequest(nil), f.requests...)
}

// Dialed returns every host:port the client tried to connect to.
func (f *fakeSRI) Dialed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dialed...)
}

func (f *fakeSRI) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	f.mu.Lock()
	f.requests = append(f.requests, sriRequest{
		Host:        r.Host,
		Path:        r.URL.Path,
		Method:      r.Method,
		ContentType: r.Header.Get("Content-Type"),
		SOAPAction:  r.Header.Get("SOAPAction"),
		Body:        string(body),
	})
	h := f.handler
	f.mu.Unlock()

	if h == nil {
		http.Error(w, "fakeSRI: no response configured", http.StatusTeapot)
		return
	}
	h(w, r)
}

// ── Test environment ──────────────────────────────────────────────────────────

type testEnv struct {
	c    *Cliente
	sri  *fakeSRI
	obs  *recorder
	logs *syncBuffer
}

// newTestEnv builds the production client and points it at a fakeSRI.
//
// The client is the one New returns, with its real transport and timeouts. Only
// the dialer is replaced, so that whatever host the client asks for, the TCP
// connection lands on the local server: the client still builds and requests the
// real SRI URLs (which the fake records), and no test can reach the SRI.
func newTestEnv(t *testing.T, extra ...Opcion) *testEnv {
	t.Helper()

	sri := &fakeSRI{}
	srv := httptest.NewTLSServer(http.HandlerFunc(sri.serve))
	t.Cleanup(srv.Close)

	logs := &syncBuffer{}
	obs := &recorder{}
	c := Nuevo(append([]Opcion{
		ConLogger(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
		ConObservador(obs.observe),
	}, extra...)...)

	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("client transport is %T, want *http.Transport", c.http.Transport)
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	// The httptest certificate is issued for example.com, not for the SRI hosts.
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12}
	local := srv.Listener.Addr().String()
	tr.DialContext = func(ctx context.Context, network, requested string) (net.Conn, error) {
		sri.mu.Lock()
		sri.dialed = append(sri.dialed, requested)
		sri.mu.Unlock()
		var d net.Dialer
		return d.DialContext(ctx, network, local)
	}
	t.Cleanup(tr.CloseIdleConnections)

	return &testEnv{c: c, sri: sri, obs: obs, logs: logs}
}

// syncBuffer is a bytes.Buffer safe to use as a log sink.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// records returns the log as the JSON objects the handler wrote, one per line.
func (b *syncBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %v\n%s", err, line)
		}
		out = append(out, rec)
	}
	return out
}

// ── Observer recorder ────────────────────────────────────────────────────────

// recorder keeps every Intercambio the client reports to its observer, with
// whether the context it got was already done.
type recorder struct {
	mu        sync.Mutex
	exchanges []Intercambio
	ctxDone   []bool
}

func (r *recorder) observe(ctx context.Context, x Intercambio) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.exchanges = append(r.exchanges, x)
	r.ctxDone = append(r.ctxDone, ctx.Err() != nil)
}

func (r *recorder) All() []Intercambio {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Intercambio(nil), r.exchanges...)
}

// only returns the single exchange, failing the test if there is not exactly one.
func (r *recorder) only(t *testing.T) Intercambio {
	t.Helper()
	all := r.All()
	if len(all) != 1 {
		t.Fatalf("observer saw %d exchanges, want exactly 1", len(all))
	}
	return all[0]
}

// ── Request envelope decoding ─────────────────────────────────────────────────

// Namespaces the SRI's SOAP stack expects on a request.
const (
	nsSOAPEnvelope  = "http://schemas.xmlsoap.org/soap/envelope/"
	nsReception     = "http://ec.gob.sri.ws.recepcion"
	nsAuthorization = "http://ec.gob.sri.ws.autorizacion"
)

// sentEnvelope is a request envelope read back the way a namespace-aware SOAP
// server reads it.
type sentEnvelope struct {
	XMLName xml.Name
	Body    struct {
		Reception *struct {
			XML struct {
				XMLName xml.Name
				Value   string `xml:",chardata"`
			} `xml:"xml"`
		} `xml:"http://ec.gob.sri.ws.recepcion validarComprobante"`
		Authorization *struct {
			Clave struct {
				XMLName xml.Name
				Value   string `xml:",chardata"`
			} `xml:"claveAccesoComprobante"`
		} `xml:"http://ec.gob.sri.ws.autorizacion autorizacionComprobante"`
	} `xml:"http://schemas.xmlsoap.org/soap/envelope/ Body"`
}

func decodeSentEnvelope(t *testing.T, raw string) sentEnvelope {
	t.Helper()
	var env sentEnvelope
	if err := xml.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("request envelope is not well-formed XML: %v\n%s", err, raw)
	}
	if env.XMLName.Space != nsSOAPEnvelope || env.XMLName.Local != "Envelope" {
		t.Fatalf("request root is {%s}%s, want a SOAP 1.1 Envelope", env.XMLName.Space, env.XMLName.Local)
	}
	return env
}

// signedXMLIn returns the document carried by a validarComprobante envelope, as
// the SRI obtains it: Base64-decoding the <xml> element.
func signedXMLIn(t *testing.T, rawEnvelope string) string {
	t.Helper()
	env := decodeSentEnvelope(t, rawEnvelope)
	if env.Body.Reception == nil {
		t.Fatalf("envelope carries no {%s}validarComprobante:\n%s", nsReception, rawEnvelope)
	}
	if ns := env.Body.Reception.XML.XMLName.Space; ns != "" {
		t.Fatalf("<xml> is qualified with %q; the WSDL declares it unqualified", ns)
	}
	doc, err := base64.StdEncoding.DecodeString(env.Body.Reception.XML.Value)
	if err != nil {
		t.Fatalf("<xml> is not Base64: %v", err)
	}
	return string(doc)
}

// claveIn returns the access key an autorizacionComprobante envelope asks about.
func claveIn(t *testing.T, rawEnvelope string) string {
	t.Helper()
	env := decodeSentEnvelope(t, rawEnvelope)
	if env.Body.Authorization == nil {
		t.Fatalf("envelope carries no {%s}autorizacionComprobante:\n%s", nsAuthorization, rawEnvelope)
	}
	if ns := env.Body.Authorization.Clave.XMLName.Space; ns != "" {
		t.Fatalf("<claveAccesoComprobante> is qualified with %q; the WSDL declares it unqualified", ns)
	}
	return env.Body.Authorization.Clave.Value
}

// assertStillInProcess checks the one shape "still in process" takes: the
// estado, and no authorization number, date or document. Ambiente is whatever
// the SRI echoed and is not part of the verdict.
func assertStillInProcess(t *testing.T, got Autorizacion) {
	t.Helper()
	if got.Estado != EstadoEnProcesamiento || got.NumeroAutorizacion != "" ||
		!got.FechaAutorizacion.IsZero() || got.FechaAutorizacionCruda != "" ||
		len(got.Comprobante) != 0 || len(got.Mensajes) != 0 {
		t.Errorf("answer is not a plain EN PROCESAMIENTO: %+v", got)
	}
}
