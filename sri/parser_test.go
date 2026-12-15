package sri

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ── Reception ─────────────────────────────────────────────────────────────────

// A RECIBIDA answer is what moves an invoice to polling. The fixture has the
// ns2-prefixed wrapper the SRI puts between Body and the response, which once
// made this parser read an accepted document as "empty estado".
func TestParseReceptionResponse_Recibida(t *testing.T) {
	t.Parallel()

	got, err := parseRecepcion(fixture(t, "recepcion_recibida.xml"))
	if err != nil {
		t.Fatalf("an accepted document was reported as an error: %v", err)
	}
	if got.Estado != "RECIBIDA" {
		t.Errorf("Estado = %q, want RECIBIDA", got.Estado)
	}
	if len(got.Mensajes) != 0 {
		t.Errorf("Comprobantes = %+v, want none", got.Mensajes)
	}
}

// A DEVUELTA answer is a definitive rejection: it must come back as a result,
// with every message the SRI gave, because those messages are the only thing
// that tells the issuer what to fix.
func TestParseReceptionResponse_DevueltaCarriesEveryMessage(t *testing.T) {
	t.Parallel()

	got, err := parseRecepcion(fixture(t, "recepcion_devuelta.xml"))
	if err != nil {
		t.Fatalf("a rejection was reported as an error, which the caller would retry: %v", err)
	}
	if got.Estado != "DEVUELTA" {
		t.Errorf("Estado = %q, want DEVUELTA", got.Estado)
	}
	want := []Mensaje{
		{
			Identificador:        "56",
			Mensaje:              "ERROR ESTABLECIMIENTO CERRADO",
			Tipo:                 "ERROR",
			InformacionAdicional: "El establecimiento 001 está clausurado",
		},
		{
			Identificador:        "65",
			Mensaje:              "FECHA EMISIÓN EXTEMPORANEA",
			Tipo:                 "ADVERTENCIA",
			InformacionAdicional: "La fecha de emisión está fuera del rango de tolerancia",
		},
	}
	if !reflect.DeepEqual(got.Mensajes, want) {
		t.Errorf("messages\n got: %+v\nwant: %+v", got.Mensajes, want)
	}
}

// The SRI pretty-prints some answers; surrounding whitespace is not part of the
// estado the caller compares against.
func TestParseReceptionResponse_EstadoIsTrimmed(t *testing.T) {
	t.Parallel()

	body := bytes.Replace(fixture(t, "recepcion_recibida.xml"),
		[]byte("<estado>RECIBIDA</estado>"), []byte("<estado>\n      RECIBIDA\n    </estado>"), 1)

	got, err := parseRecepcion(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Estado != "RECIBIDA" {
		t.Errorf("Estado = %q, want RECIBIDA", got.Estado)
	}
}

// Anything that is not a reception answer must be an error with no estado: the
// caller treats every non-RECIBIDA estado as a definitive rejection, so a body
// it cannot read must never produce one.
func TestParseReceptionResponse_UnusableBodyIsAnErrorNotAnAnswer(t *testing.T) {
	t.Parallel()

	recibida := fixture(t, "recepcion_recibida.xml")
	cases := map[string][]byte{
		"empty body":             {},
		"whitespace only":        []byte("  \n\t "),
		"not XML":                []byte("Service Temporarily Unavailable"),
		"HTML error page":        []byte("<html><body><h1>502 Bad Gateway</h1></body></html>"),
		"truncated mid-document": recibida[:len(recibida)/2],
		"cut right after estado": cutAfter(t, recibida, "<estado>RECIBIDA</estado>"),
		"mismatched tags":        []byte("<soap:Envelope><soap:Body></soap:Envelope>"),
		"SOAP fault":             fixture(t, "soap_fault.xml"),
		"empty estado":           bytes.Replace(recibida, []byte("RECIBIDA"), nil, 1),
		"authorization answer":   fixture(t, "autorizacion_autorizado.xml"),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := parseRecepcion(body)
			if err == nil {
				t.Errorf("got %+v with no error", got)
			}
			if got.Estado != "" || len(got.Mensajes) != 0 {
				t.Errorf("an unusable body produced an answer: %+v", got)
			}
		})
	}
}

// cutAfter returns body up to and including marker: a response whose connection
// dropped once the estado had already arrived.
func cutAfter(t *testing.T, body []byte, marker string) []byte {
	t.Helper()
	i := bytes.Index(body, []byte(marker))
	if i < 0 {
		t.Fatalf("fixture does not contain %q", marker)
	}
	return body[:i+len(marker)]
}

// ── Authorization ─────────────────────────────────────────────────────────────

// An AUTORIZADO answer is the terminal success: its number and its XML are what
// gets stored as the legal document. Its date has a test of its own below.
func TestParseAuthorizationResponse_Autorizado(t *testing.T) {
	t.Parallel()

	got, _, err := parseAutorizacion(fixture(t, "autorizacion_autorizado.xml"))
	if err != nil {
		t.Fatalf("an authorized document was reported as an error: %v", err)
	}
	if got.Estado != "AUTORIZADO" {
		t.Errorf("Estado = %q, want AUTORIZADO", got.Estado)
	}
	if got.NumeroAutorizacion != testClave {
		t.Errorf("NumeroAutorizacion = %q, want %q", got.NumeroAutorizacion, testClave)
	}
	// The authorized XML is the legal document: it has to be what the SRI
	// returned, byte for byte.
	if want := string(fixture(t, "comprobante_autorizado.xml")); string(got.Comprobante) != want {
		t.Errorf("XMLAuthorized\n got: %s\nwant: %s", got.Comprobante, want)
	}
	if len(got.Mensajes) != 0 {
		t.Errorf("Messages = %+v, want none", got.Mensajes)
	}
}

// The comprobante element is an xs:string: a SOAP stack may send it as CDATA or
// entity-escaped. Both carry the same document.
func TestParseAuthorizationResponse_EscapedComprobanteIsTheSameDocument(t *testing.T) {
	t.Parallel()

	comprobante := fixture(t, "comprobante_autorizado.xml")
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, comprobante); err != nil {
		t.Fatalf("escape: %v", err)
	}
	cdata := append(append([]byte("<![CDATA["), comprobante...), "]]>"...)
	authorized := fixture(t, "autorizacion_autorizado.xml")
	if !bytes.Contains(authorized, cdata) {
		t.Fatal("fixture no longer carries the comprobante as CDATA")
	}
	body := bytes.Replace(authorized, cdata, escaped.Bytes(), 1)

	got, _, err := parseAutorizacion(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if string(got.Comprobante) != string(comprobante) {
		t.Errorf("XMLAuthorized\n got: %s\nwant: %s", got.Comprobante, comprobante)
	}
}

// The caller matches the estado against exact literals; padding around it would
// make an authorized document look like an estado nobody knows.
func TestParseAuthorizationResponse_EstadoIsTrimmed(t *testing.T) {
	t.Parallel()

	body := bytes.Replace(fixture(t, "autorizacion_autorizado.xml"),
		[]byte("<estado>AUTORIZADO</estado>"), []byte("<estado>\n      AUTORIZADO\n    </estado>"), 1)

	got, _, err := parseAutorizacion(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Estado != "AUTORIZADO" {
		t.Errorf("Estado = %q, want AUTORIZADO", got.Estado)
	}
}

// NO AUTORIZADO is the other definitive answer. It must never be an error (the
// caller would retry and resubmit) and it carries the SRI's reasons.
func TestParseAuthorizationResponse_NoAutorizado(t *testing.T) {
	t.Parallel()

	got, _, err := parseAutorizacion(fixture(t, "autorizacion_no_autorizado.xml"))
	if err != nil {
		t.Fatalf("a rejection was reported as an error, which the caller would retry: %v", err)
	}
	if got.Estado != "NO AUTORIZADO" {
		t.Errorf("Estado = %q, want NO AUTORIZADO", got.Estado)
	}
	if got.NumeroAutorizacion != "" {
		t.Errorf("NumeroAutorizacion = %q for a rejected document", got.NumeroAutorizacion)
	}
	want := []Mensaje{{
		Identificador:        "39",
		Mensaje:              "FIRMA INVALIDA",
		Tipo:                 "ERROR",
		InformacionAdicional: "La firma es inválida [Firma inválida (firma y/o certificados alterados)]",
	}}
	if !reflect.DeepEqual(got.Mensajes, want) {
		t.Errorf("messages\n got: %+v\nwant: %+v", got.Mensajes, want)
	}
}

// "Still in process" is one answer to the caller, which waits and asks again
// without resubmitting the document. Two answers count as it: the estado EN
// PROCESAMIENTO, and a list with no autorizacion in it, which is what the SRI
// sends while it holds no authorization for the clave (that fixture is the
// pruebas service's own answer). Both must come out identical: the caller has a
// single way to wait.
func TestParseAuthorizationResponse_StillInProcessIsOneAnswer(t *testing.T) {
	t.Parallel()

	empty := fixture(t, "autorizacion_sin_autorizaciones.xml")
	const list = "<autorizaciones/>"
	if !bytes.Contains(empty, []byte(list)) {
		t.Fatal("fixture no longer carries the empty list this test rewrites")
	}
	cases := map[string][]byte{
		"estado EN PROCESAMIENTO":         fixture(t, "autorizacion_en_procesamiento.xml"),
		"empty list, as the SRI sent it":  empty,
		"empty list, open and close tags": bytes.Replace(empty, []byte(list), []byte("<autorizaciones></autorizaciones>"), 1),
		"empty list, pretty-printed":      bytes.Replace(empty, []byte(list), []byte("<autorizaciones>\n      </autorizaciones>"), 1),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, fechaErr, err := parseAutorizacion(body)
			if err != nil {
				t.Fatalf("a document still in process was reported as an error, which the caller retries by resubmitting: %v", err)
			}
			assertStillInProcess(t, got)
			if fechaErr != nil {
				t.Errorf("an answer that has no date yet was reported for its date: %v", fechaErr)
			}
		})
	}
}

// Nothing but those two answers counts as "still in process". Any other estado
// reaches the caller exactly as written, for it to treat as one it does not
// know — EN PROCESO included, which the owner left out (2026-10-12). Neither
// literal has been captured from the live SRI: EN PROCESAMIENTO comes from this
// codebase and its docs.
func TestParseAuthorizationResponse_UnrecognizedEstadoIsHandedOverAsWritten(t *testing.T) {
	t.Parallel()

	for _, estado := range []string{"EN PROCESO", "EN COLA"} {
		t.Run(estado, func(t *testing.T) {
			t.Parallel()

			body := bytes.Replace(fixture(t, "autorizacion_en_procesamiento.xml"),
				[]byte("<estado>EN PROCESAMIENTO</estado>"), []byte("<estado>"+estado+"</estado>"), 1)

			got, _, err := parseAutorizacion(body)
			if err != nil {
				t.Fatalf("an estado the parser does not know was reported as an error: %v", err)
			}
			if got.Estado != estado {
				t.Errorf("Estado = %q, want %q", got.Estado, estado)
			}
			if got.NumeroAutorizacion != "" || len(got.Comprobante) != 0 || !got.FechaAutorizacion.IsZero() {
				t.Errorf("an estado nobody recognizes came back with authorization data: %+v", got)
			}
		})
	}
}

// ── The authorization date ────────────────────────────────────────────────────

// autorizadoWithFecha returns the AUTORIZADO fixture with its fechaAutorizacion
// element replaced by the given XML; "" removes the element.
func autorizadoWithFecha(t *testing.T, element string) []byte {
	t.Helper()
	const original = "<fechaAutorizacion>2026-03-31T15:30:00-05:00</fechaAutorizacion>"
	body := fixture(t, "autorizacion_autorizado.xml")
	if !bytes.Contains(body, []byte(original)) {
		t.Fatal("fixture no longer carries the fechaAutorizacion this helper rewrites")
	}
	return bytes.Replace(body, []byte(original), []byte(element), 1)
}

// The SRI states when it authorized the document, and that instant is what the
// issuer stores and prints on the RIDE. The
// WSDL types fechaAutorizacion as xs:dateTime, so it arrives in ISO 8601.
func TestParseAuthorizationResponse_AutorizadoCarriesTheSRIDate(t *testing.T) {
	t.Parallel()

	// 15:30 in Ecuador (UTC-5).
	want := time.Date(2026, 3, 31, 20, 30, 0, 0, time.UTC)

	forms := map[string]string{
		"with offset":             "2026-03-31T15:30:00-05:00",
		"with fractional seconds": "2026-03-31T15:30:00.000-05:00",
		"in UTC":                  "2026-03-31T20:30:00Z",
		"without a zone":          "2026-03-31T15:30:00", // xs:dateTime allows it; Ecuador time
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			body := autorizadoWithFecha(t, "<fechaAutorizacion>"+form+"</fechaAutorizacion>")

			got, fechaErr, err := parseAutorizacion(body)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if fechaErr != nil {
				t.Errorf("a date the contract allows was reported as unusable: %v", fechaErr)
			}
			if !got.FechaAutorizacion.Equal(want) {
				t.Errorf("FechaAutorizacion = %s, want %s",
					got.FechaAutorizacion.UTC().Format(time.RFC3339), want.Format(time.RFC3339))
			}
		})
	}
}

// xs:dateTime ignores whitespace around the value, and the SRI pretty-prints
// some answers.
func TestParseAuthorizationResponse_PaddingAroundTheDateIsNotPartOfIt(t *testing.T) {
	t.Parallel()

	body := autorizadoWithFecha(t, "<fechaAutorizacion>\n      2026-03-31T15:30:00-05:00\n    </fechaAutorizacion>")

	got, fechaErr, err := parseAutorizacion(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if fechaErr != nil {
		t.Errorf("a padded date was reported as unusable: %v", fechaErr)
	}
	if want := time.Date(2026, 3, 31, 20, 30, 0, 0, time.UTC); !got.FechaAutorizacion.Equal(want) {
		t.Errorf("FechaAutorizacion = %s, want %s",
			got.FechaAutorizacion.UTC().Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

// The day/month/year form this parser used to read is not in the contract and
// is no longer accepted. It is refused, not guessed at: "03/04/2026" read the
// wrong way round is a wrong date on a legal document.
func TestParseAuthorizationResponse_DayMonthYearDateIsNoLongerRead(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"31/03/2026 15:30:00", "03/04/2026 09:05:00"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			assertDateUnusable(t, autorizadoWithFecha(t, "<fechaAutorizacion>"+value+"</fechaAutorizacion>"), value)
		})
	}
}

// Whatever else is not an xs:dateTime gets the same treatment, and so does an
// AUTORIZADO that names no date at all: either way the invoice would be stored
// without the date the SRI authorized it on.
func TestParseAuthorizationResponse_UnusableDateIsReportedAndTheAnswerStands(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"not a date":        "VALOR-QUE-NO-ES-FECHA",
		"date without time": "2026-03-31",
		"time without date": "15:30:00-05:00",
	}
	for name, value := range values {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertDateUnusable(t, autorizadoWithFecha(t, "<fechaAutorizacion>"+value+"</fechaAutorizacion>"), value)
		})
	}
	t.Run("no fechaAutorizacion on an AUTORIZADO", func(t *testing.T) {
		t.Parallel()
		assertDateUnusable(t, autorizadoWithFecha(t, ""), "")
	})
	t.Run("blank fechaAutorizacion on an AUTORIZADO", func(t *testing.T) {
		t.Parallel()
		assertDateUnusable(t, autorizadoWithFecha(t, "<fechaAutorizacion> </fechaAutorizacion>"), "")
	})
}

// assertDateUnusable checks what an AUTORIZADO answer with an unusable date must
// look like. The SRI's verdict stands — it did authorize, and turning that into
// an error would have the caller resubmit an authorized document — but the
// answer carries no date and the parser reports it. The report must not repeat
// value: the client logs it, and nothing the SRI sent goes to the log.
func assertDateUnusable(t *testing.T, body []byte, value string) {
	t.Helper()

	got, fechaErr, err := parseAutorizacion(body)
	if err != nil {
		t.Fatalf("an authorized document was reported as an error because of its date: %v", err)
	}
	if got.Estado != "AUTORIZADO" || got.NumeroAutorizacion != testClave {
		t.Errorf("the answer did not stand: %+v", got)
	}
	if want := string(fixture(t, "comprobante_autorizado.xml")); string(got.Comprobante) != want {
		t.Errorf("XMLAuthorized\n got: %s\nwant: %s", got.Comprobante, want)
	}
	if !got.FechaAutorizacion.IsZero() {
		t.Errorf("FechaAutorizacion = %s: a date outside the contract was read", got.FechaAutorizacion.Format(time.RFC3339))
	}
	if fechaErr == nil {
		t.Fatal("the unusable date was not reported")
	}
	if value != "" && strings.Contains(fechaErr.Error(), value) {
		t.Errorf("the report repeats what the SRI sent: %v", fechaErr)
	}
}

// A rejected document's date is not stored, but a date that cannot be read is
// reported all the same: it is the earliest sign that the SRI sends a form this
// parser does not know, before an authorized invoice arrives carrying it.
func TestParseAuthorizationResponse_UnreadableDateIsReportedOnAnyEstado(t *testing.T) {
	t.Parallel()

	const original = "<fechaAutorizacion>2026-03-31T15:30:00-05:00</fechaAutorizacion>"
	rejected := fixture(t, "autorizacion_no_autorizado.xml")
	if !bytes.Contains(rejected, []byte(original)) {
		t.Fatal("fixture no longer carries the fechaAutorizacion this test rewrites")
	}

	t.Run("unreadable", func(t *testing.T) {
		t.Parallel()
		body := bytes.Replace(rejected, []byte(original), []byte("<fechaAutorizacion>31/03/2026 15:30:00</fechaAutorizacion>"), 1)

		got, fechaErr, err := parseAutorizacion(body)
		if err != nil {
			t.Fatalf("a rejection was reported as an error because of its date: %v", err)
		}
		if got.Estado != "NO AUTORIZADO" || len(got.Mensajes) != 1 {
			t.Errorf("the answer did not stand: %+v", got)
		}
		if fechaErr == nil {
			t.Error("the unreadable date was not reported")
		}
	})

	// Only an AUTORIZADO owes a date.
	t.Run("absent", func(t *testing.T) {
		t.Parallel()
		body := bytes.Replace(rejected, []byte(original), nil, 1)

		got, fechaErr, err := parseAutorizacion(body)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if got.Estado != "NO AUTORIZADO" {
			t.Errorf("Estado = %q, want NO AUTORIZADO", got.Estado)
		}
		if fechaErr != nil {
			t.Errorf("a rejection without a date was reported for it: %v", fechaErr)
		}
	})
}

// A body that is not an authorization answer must be an error, never a result
// the caller could act on. That includes "still in process", which the caller
// waits on: a fault, another operation's answer or half an answer has no
// autorizacion in it either, and none of them is the SRI saying "not yet".
func TestParseAuthorizationResponse_UnusableBodyIsAnErrorNotAnAnswer(t *testing.T) {
	t.Parallel()

	authorized := fixture(t, "autorizacion_autorizado.xml")
	empty := fixture(t, "autorizacion_sin_autorizaciones.xml")
	if !bytes.Contains(empty, []byte("<autorizaciones/>")) {
		t.Fatal("fixture no longer carries the empty list this test rewrites")
	}
	cases := map[string][]byte{
		"empty body":              {},
		"whitespace only":         []byte("  \n\t "),
		"not XML":                 []byte("Service Temporarily Unavailable"),
		"HTML error page":         []byte("<html><body><h1>502 Bad Gateway</h1></body></html>"),
		"truncated mid-document":  authorized[:len(authorized)/2],
		"cut right after estado":  cutAfter(t, authorized, "<estado>AUTORIZADO</estado>"),
		"cut after autorizacion":  cutAfter(t, authorized, "</autorizacion>"),
		"mismatched tags":         []byte("<soap:Envelope><soap:Body></soap:Envelope>"),
		"SOAP fault":              fixture(t, "soap_fault.xml"),
		"reception answer":        fixture(t, "recepcion_recibida.xml"),
		"cut after an empty list": cutAfter(t, empty, "<autorizaciones/>"),
		"answer without its list": bytes.Replace(empty, []byte("<autorizaciones/>"), nil, 1),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, _, err := parseAutorizacion(body)
			if err == nil {
				t.Errorf("got %+v with no error", got)
			}
			if !reflect.DeepEqual(got, Autorizacion{}) {
				t.Errorf("an unusable body produced an answer: %+v", got)
			}
		})
	}
}

// ── XXE ───────────────────────────────────────────────────────────────────────

// A response is attacker-controlled input the moment anything sits between us
// and the SRI. One that declares an external entity must be refused outright,
// and the entity's target — a local file, a URL — must never be read.
func TestParse_ExternalEntitiesAreNeverResolved(t *testing.T) {
	t.Parallel()

	const secret = "CONTENIDO-QUE-NO-DEBE-SALIR-DEL-SERVIDOR"

	secretFile := filepath.Join(t.TempDir(), "secreto.txt")
	if err := os.WriteFile(secretFile, []byte(secret), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}

	var fetched atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetched.Add(1)
		_, _ = io.WriteString(w, secret)
	}))
	t.Cleanup(srv.Close)

	targets := map[string]string{
		"local file": "file://" + secretFile,
		"URL":        srv.URL + "/xxe",
	}
	for name, target := range targets {
		t.Run(name, func(t *testing.T) {
			doctype := `<!DOCTYPE x [<!ENTITY xxe SYSTEM "` + target + `">]>`

			reception := bytes.Replace(fixture(t, "recepcion_devuelta.xml"),
				[]byte("ERROR ESTABLECIMIENTO CERRADO"), []byte("&xxe;"), 1)
			reception = withDoctype(t, reception, doctype)
			gotR, err := parseRecepcion(reception)
			if err == nil {
				t.Errorf("reception: a response declaring an external entity was accepted: %+v", gotR)
			}
			if leaked := fmt.Sprintf("%+v %v", gotR, err); strings.Contains(leaked, secret) {
				t.Errorf("reception: the entity was resolved and its content came back: %s", leaked)
			}

			authorization := bytes.Replace(fixture(t, "autorizacion_no_autorizado.xml"),
				[]byte("FIRMA INVALIDA"), []byte("&xxe;"), 1)
			authorization = withDoctype(t, authorization, doctype)
			gotA, _, err := parseAutorizacion(authorization)
			if err == nil {
				t.Errorf("authorization: a response declaring an external entity was accepted: %+v", gotA)
			}
			if leaked := fmt.Sprintf("%+v %v", gotA, err); strings.Contains(leaked, secret) {
				t.Errorf("authorization: the entity was resolved and its content came back: %s", leaked)
			}
		})
	}

	if n := fetched.Load(); n != 0 {
		t.Errorf("the parser fetched the external entity %d time(s)", n)
	}
}

// withDoctype puts a DOCTYPE in front of a fixture and checks that the entity
// reference actually made it into the document.
func withDoctype(t *testing.T, body []byte, doctype string) []byte {
	t.Helper()
	if !bytes.HasPrefix(body, []byte("<soap:Envelope")) || !bytes.Contains(body, []byte("&xxe;")) {
		t.Fatal("fixture does not have the shape the XXE test rewrites")
	}
	return append([]byte(`<?xml version="1.0" encoding="UTF-8"?>`+doctype), body...)
}
