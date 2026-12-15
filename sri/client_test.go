package sri

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sony/gobreaker"

	"github.com/yapi-sas/sri-go/comprobante"
)

const signedXML = `<?xml version="1.0" encoding="UTF-8"?><factura id="comprobante"><razonSocialComprador>CONSUMIDOR FINAL</razonSocialComprador></factura>`

// ── Where each call goes ──────────────────────────────────────────────────────

// A document issued in pruebas must never reach the production SRI,
// where it would be a real invoice, and a production document must never be sent
// to pruebas, where its authorization means nothing. Each ambiente has its own
// host and each operation its own service.
func TestCliente_EachAmbienteGoesToItsOwnSRIHost(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		ambiente comprobante.Ambiente
		host     string
	}{
		{"pruebas", comprobante.Pruebas, wantHostPruebas},
		{"produccion", comprobante.Produccion, wantHostProduccion},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/reception", func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			env.sri.respond(http.StatusOK, fixture(t, "recepcion_recibida.xml"))

			if _, err := env.c.EnviarComprobante(context.Background(), tc.ambiente, []byte(signedXML)); err != nil {
				t.Fatalf("EnviarComprobante: %v", err)
			}
			assertOnlyRequest(t, env, tc.host, wantPathReception)
		})
		t.Run(tc.name+"/authorization", func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			env.sri.respond(http.StatusOK, fixture(t, "autorizacion_autorizado.xml"))

			if _, err := env.c.ConsultarAutorizacion(context.Background(), tc.ambiente, testClave); err != nil {
				t.Fatalf("ConsultarAutorizacion: %v", err)
			}
			assertOnlyRequest(t, env, tc.host, wantPathAuthorization)
		})
	}
}

// assertOnlyRequest checks that the SRI received exactly one request, on the
// given host and service, over TLS on 443, and that nothing was dialed elsewhere.
func assertOnlyRequest(t *testing.T, env *testEnv, host, path string) {
	t.Helper()

	reqs := env.sri.Requests()
	if len(reqs) != 1 {
		t.Fatalf("the SRI received %d requests, want 1", len(reqs))
	}
	if reqs[0].Host != host {
		t.Errorf("request went to host %q, want %q", reqs[0].Host, host)
	}
	if reqs[0].Path != path {
		t.Errorf("request went to path %q, want %q", reqs[0].Path, path)
	}
	if dialed := env.sri.Dialed(); !reflect.DeepEqual(dialed, []string{host + ":443"}) {
		t.Errorf("connections opened to %v, want only %s:443", dialed, host)
	}
	if url := env.obs.only(t).URL; url != "https://"+host+path {
		t.Errorf("observed URL = %q, want https://%s%s", url, host, path)
	}
}

// An ambiente the client does not know is a configuration error. It must fail
// before any network activity: falling back to either environment would send a
// document somewhere nobody chose.
func TestCliente_UnknownAmbienteNeverReachesTheNetwork(t *testing.T) {
	t.Parallel()

	for _, ambiente := range []comprobante.Ambiente{"", "0", "3", "02", "PRODUCCION", " 2"} {
		t.Run("ambiente="+string(ambiente), func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			env.sri.respond(http.StatusOK, fixture(t, "recepcion_recibida.xml"))

			rec, err := env.c.EnviarComprobante(context.Background(), ambiente, []byte(signedXML))
			if err == nil {
				t.Errorf("EnviarComprobante accepted ambiente %q: %+v", ambiente, rec)
			}
			auth, err := env.c.ConsultarAutorizacion(context.Background(), ambiente, testClave)
			if err == nil {
				t.Errorf("ConsultarAutorizacion accepted ambiente %q: %+v", ambiente, auth)
			}

			if n := len(env.sri.Requests()); n != 0 {
				t.Errorf("%d request(s) reached an SRI host", n)
			}
			if dialed := env.sri.Dialed(); len(dialed) != 0 {
				t.Errorf("connections were opened to %v", dialed)
			}
		})
	}
}

// ── What is sent ──────────────────────────────────────────────────────────────

func TestEnviarComprobante_PostsTheSignedDocumentAsSOAP(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.sri.respond(http.StatusOK, fixture(t, "recepcion_recibida.xml"))

	if _, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML)); err != nil {
		t.Fatalf("EnviarComprobante: %v", err)
	}

	req := env.sri.Requests()[0]
	if req.Method != http.MethodPost {
		t.Errorf("method = %s, want POST", req.Method)
	}
	if req.ContentType != "text/xml;charset=UTF-8" {
		t.Errorf("Content-Type = %q, want the SOAP 1.1 media type", req.ContentType)
	}
	if req.SOAPAction != `""` {
		t.Errorf("SOAPAction = %q, want the empty action the WSDL declares", req.SOAPAction)
	}
	if got := signedXMLIn(t, req.Body); got != signedXML {
		t.Errorf("document received by the SRI\n got: %s\nwant: %s", got, signedXML)
	}
}

func TestConsultarAutorizacion_AsksAboutTheGivenClave(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.sri.respond(http.StatusOK, fixture(t, "autorizacion_autorizado.xml"))

	if _, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave); err != nil {
		t.Fatalf("ConsultarAutorizacion: %v", err)
	}

	req := env.sri.Requests()[0]
	if req.Method != http.MethodPost {
		t.Errorf("method = %s, want POST", req.Method)
	}
	if got := claveIn(t, req.Body); got != testClave {
		t.Errorf("clave received by the SRI = %q, want %q", got, testClave)
	}
}

// ── Answers versus failures ───────────────────────────────────────────────────
//
// The caller acts on exactly two shapes. An answer (nil error) is the SRI's
// word: RECIBIDA moves on, anything else is a definitive rejection. An error is
// "we do not know", and is retried. Mixing them up in either direction is the
// failure that matters: a rejection retried forever, or an outage recorded as
// the SRI rejecting a valid invoice.

func TestCliente_DefinitiveAnswersComeBackAsResults(t *testing.T) {
	t.Parallel()

	t.Run("DEVUELTA", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.respond(http.StatusOK, fixture(t, "recepcion_devuelta.xml"))

		got, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
		if err != nil {
			t.Fatalf("a rejection came back as an error: %v", err)
		}
		if got.Estado != "DEVUELTA" || len(got.Mensajes) != 2 {
			t.Errorf("got %+v, want DEVUELTA with its 2 messages", got)
		}
	})

	t.Run("NO AUTORIZADO", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.respond(http.StatusOK, fixture(t, "autorizacion_no_autorizado.xml"))

		got, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
		if err != nil {
			t.Fatalf("a rejection came back as an error: %v", err)
		}
		if got.Estado != "NO AUTORIZADO" || len(got.Mensajes) != 1 {
			t.Errorf("got %+v, want NO AUTORIZADO with its message", got)
		}
	})
}

// A 5xx is the SRI failing, whatever its body says. Even a body that reads as an
// acceptance must not be taken as one.
func TestCliente_ServerErrorIsNeverReadAsAnAnswer(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			env := newTestEnv(t)
			env.sri.respond(status, fixture(t, "recepcion_recibida.xml"))
			rec, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
			if err == nil {
				t.Errorf("reception: HTTP %d was read as an answer: %+v", status, rec)
			}
			if !reflect.DeepEqual(rec, Recepcion{}) {
				t.Errorf("reception: HTTP %d produced a result: %+v", status, rec)
			}

			env = newTestEnv(t)
			env.sri.respond(status, fixture(t, "autorizacion_autorizado.xml"))
			auth, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
			if err == nil {
				t.Errorf("authorization: HTTP %d was read as an answer: %+v", status, auth)
			}
			if !reflect.DeepEqual(auth, Autorizacion{}) {
				t.Errorf("authorization: HTTP %d produced a result: %+v", status, auth)
			}
		})
	}
}

// A 200 whose body is not a SOAP answer (a proxy page, a fault) is also "we do
// not know".
func TestCliente_UnreadableAnswerIsAnError(t *testing.T) {
	t.Parallel()

	bodies := map[string][]byte{
		"HTML page":  []byte("<html><body>Servicio en mantenimiento</body></html>"),
		"SOAP fault": fixture(t, "soap_fault.xml"),
		"empty":      {},
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			env := newTestEnv(t)
			env.sri.respond(http.StatusOK, body)
			rec, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
			if err == nil || !reflect.DeepEqual(rec, Recepcion{}) {
				t.Errorf("reception: got (%+v, %v), want an error and no result", rec, err)
			}

			env = newTestEnv(t)
			env.sri.respond(http.StatusOK, body)
			auth, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
			if err == nil || !reflect.DeepEqual(auth, Autorizacion{}) {
				t.Errorf("authorization: got (%+v, %v), want an error and no result", auth, err)
			}
		})
	}
}

// ── Still in process ──────────────────────────────────────────────────────────

// While the SRI has not decided, the caller must wait and ask again — never
// resubmit: the SRI answers a repeated clave with an error and ends up blocking
// it. The caller has one answer it waits on, so both answers that count as "not
// yet" must reach it as that same answer, and never as an error.
func TestConsultarAutorizacion_StillInProcessReachesTheCallerAsOneAnswer(t *testing.T) {
	t.Parallel()

	answers := map[string]string{
		"estado EN PROCESAMIENTO":      "autorizacion_en_procesamiento.xml",
		"empty list of authorizations": "autorizacion_sin_autorizaciones.xml",
	}
	for name, file := range answers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			env.sri.respond(http.StatusOK, fixture(t, file))

			got, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
			if err != nil {
				t.Fatalf("a document still in process came back as an error, which the caller retries by resubmitting: %v", err)
			}
			assertStillInProcess(t, got)
		})
	}
}

// Nothing else counts. An estado the client does not recognize — EN PROCESO is
// the one that was once assumed — is handed over as written, so the caller
// treats it as unknown instead of waiting on it.
func TestConsultarAutorizacion_UnrecognizedEstadoIsNotTakenForStillInProcess(t *testing.T) {
	t.Parallel()

	for _, estado := range []string{"EN PROCESO", "EN COLA"} {
		t.Run(estado, func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			env.sri.respond(http.StatusOK, []byte(strings.Replace(string(fixture(t, "autorizacion_en_procesamiento.xml")),
				"<estado>EN PROCESAMIENTO</estado>", "<estado>"+estado+"</estado>", 1)))

			got, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
			if err != nil {
				t.Fatalf("ConsultarAutorizacion: %v", err)
			}
			if got.Estado != estado {
				t.Errorf("Estado = %q, want %q", got.Estado, estado)
			}
		})
	}
}

// ── The authorization date ────────────────────────────────────────────────────

// errorRecords returns what the client logged at error level.
func errorRecords(t *testing.T, env *testEnv) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, rec := range env.logs.records(t) {
		if rec["level"] == "ERROR" {
			out = append(out, rec)
		}
	}
	return out
}

// An answer whose date cannot be used still reaches the caller — the SRI's
// verdict stands — but with no date, and that is what gets stored. It must not
// happen quietly: the log says so at error level, and the answer keeps the raw
// value in FechaAutorizacionCruda so the caller, who knows the clave, can repair
// the stored date. The report carries nothing of what the SRI sent nor the clave
// (LOPDP): the answer is in the observer, not in the log.
func TestConsultarAutorizacion_UnusableAuthorizationDateIsReported(t *testing.T) {
	t.Parallel()

	const original = "<fechaAutorizacion>2026-03-31T15:30:00-05:00</fechaAutorizacion>"
	cases := map[string]struct {
		element string
		value   string
	}{
		"day/month/year": {"<fechaAutorizacion>31/03/2026 15:30:00</fechaAutorizacion>", "31/03/2026 15:30:00"},
		"not a date":     {"<fechaAutorizacion>VALOR-0999999999-QUE-NO-ES-FECHA</fechaAutorizacion>", "VALOR-0999999999-QUE-NO-ES-FECHA"},
		"no date at all": {"", ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			authorized := string(fixture(t, "autorizacion_autorizado.xml"))
			if !strings.Contains(authorized, original) {
				t.Fatal("fixture no longer carries the fechaAutorizacion this test rewrites")
			}
			env.sri.respond(http.StatusOK, []byte(strings.Replace(authorized, original, tc.element, 1)))

			got, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
			if err != nil {
				t.Fatalf("an authorized document came back as an error because of its date: %v", err)
			}
			if got.Estado != "AUTORIZADO" || got.NumeroAutorizacion != testClave {
				t.Errorf("the answer did not stand: %+v", got)
			}
			if !got.FechaAutorizacion.IsZero() {
				t.Errorf("FechaAutorizacion = %s, want none", got.FechaAutorizacion.Format(time.RFC3339))
			}

			reports := errorRecords(t, env)
			if len(reports) != 1 {
				t.Fatalf("the unusable date was reported %d time(s) at error level, want once:\n%s", len(reports), env.logs.String())
			}
			if got.FechaAutorizacionCruda != tc.value {
				t.Errorf("FechaAutorizacionCruda = %q, want %q", got.FechaAutorizacionCruda, tc.value)
			}
			if strings.Contains(env.logs.String(), testClave) {
				t.Errorf("the report names the clave:\n%s", env.logs.String())
			}

			seen := env.logs.String()
			leaks := map[string]string{
				"the buyer's name":           "CONSUMIDOR FINAL",
				"the buyer's identification": "9999999999999",
			}
			if tc.value != "" {
				leaks["the value the SRI sent as the date"] = tc.value
			}
			for what, needle := range leaks {
				if strings.Contains(seen, needle) {
					t.Errorf("%s reached the log:\n%s", what, seen)
				}
			}
		})
	}
}

// The report above is an alarm somebody has to act on. Answers with nothing
// wrong in their date must not raise it: a date in the contract's form, and the
// answers that owe none (rejected with its date, still in process).
func TestConsultarAutorizacion_UsableAnswersRaiseNoDateAlarm(t *testing.T) {
	t.Parallel()

	for _, file := range []string{
		"autorizacion_autorizado.xml",
		"autorizacion_no_autorizado.xml",
		"autorizacion_en_procesamiento.xml",
		"autorizacion_sin_autorizaciones.xml",
	} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			env.sri.respond(http.StatusOK, fixture(t, file))

			if _, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave); err != nil {
				t.Fatalf("ConsultarAutorizacion: %v", err)
			}
			if reports := errorRecords(t, env); len(reports) != 0 {
				t.Errorf("a usable answer was reported at error level: %v", reports)
			}
			if !strings.Contains(env.logs.String(), `"component":"sri"`) {
				t.Fatal("the client logged nothing: this test would pass without checking anything")
			}
		})
	}
}

// ── Timeouts ──────────────────────────────────────────────────────────────────

// An SRI that accepts the connection and never answers must not hold a caller
// slot forever. The call ends on the client's own deadline with an error the
// caller can recognize as a timeout, and with no result.
func TestCliente_TimeoutIsAnErrorTheCallerCanTellFromARejection(t *testing.T) {
	t.Parallel()

	t.Run("reception", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.hang(t)
		env.c.http.Timeout = 150 * time.Millisecond

		start := time.Now()
		got, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
		assertTimeout(t, err, time.Since(start))
		if !reflect.DeepEqual(got, Recepcion{}) {
			t.Errorf("a timed-out call produced a result: %+v", got)
		}
	})

	t.Run("authorization", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.hang(t)
		env.c.http.Timeout = 150 * time.Millisecond

		start := time.Now()
		got, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
		assertTimeout(t, err, time.Since(start))
		if !reflect.DeepEqual(got, Autorizacion{}) {
			t.Errorf("a timed-out call produced a result: %+v", got)
		}
	})
}

func assertTimeout(t *testing.T, err error, elapsed time.Duration) {
	t.Helper()
	if err == nil {
		t.Fatal("a call the SRI never answered returned no error")
	}
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Errorf("error is not recognizable as a timeout: %v", err)
	}
	if elapsed > 5*time.Second {
		t.Errorf("the call took %s to give up on a 150ms deadline", elapsed)
	}
}

// The timeout test above shortens the deadline to keep the suite fast. This one
// checks the client that production gets: no phase of the exchange — waiting for
// headers, the TLS handshake, the whole round trip — is left without a limit.
func TestNew_NoPhaseOfAnSRICallIsUnbounded(t *testing.T) {
	t.Parallel()

	c := Nuevo()

	if c.http.Timeout <= 0 {
		t.Errorf("http.Client.Timeout = %s: a call could run forever", c.http.Timeout)
	}
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is %T, want *http.Transport", c.http.Transport)
	}
	if tr.ResponseHeaderTimeout <= 0 {
		t.Errorf("ResponseHeaderTimeout = %s: a server that never sends headers is not cut off", tr.ResponseHeaderTimeout)
	}
	if tr.TLSHandshakeTimeout <= 0 {
		t.Errorf("TLSHandshakeTimeout = %s: a stalled handshake is not cut off", tr.TLSHandshakeTimeout)
	}
	if tr.ResponseHeaderTimeout >= c.http.Timeout {
		t.Errorf("ResponseHeaderTimeout (%s) is not below the overall cap (%s)", tr.ResponseHeaderTimeout, c.http.Timeout)
	}
}

// When the caller shuts down it cancels the context of its in-flight calls. The
// client must give up right then, not wait out its own much longer deadline.
func TestCliente_StopsWaitingWhenTheCallerGivesUp(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.sri.hang(t)
	// The client's own deadline is the fallback being ruled out: the call has to
	// end well before it, on the caller's 100ms.
	env.c.http.Timeout = 3 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	got, err := env.c.EnviarComprobante(ctx, comprobante.Pruebas, []byte(signedXML))
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the caller's context.DeadlineExceeded", err)
	}
	if !reflect.DeepEqual(got, Recepcion{}) {
		t.Errorf("an abandoned call produced a result: %+v", got)
	}
	if elapsed > 2*time.Second {
		t.Errorf("the call ran for %s after a 100ms context: it waited for the client's own deadline", elapsed)
	}
}

// ── Circuit breaker ───────────────────────────────────────────────────────────

// After five failures in a row the SRI is treated as down: the next call is not
// made at all, and its error says so, so the caller can tell "we did not call"
// from "the SRI said no".
func TestCliente_BreakerOpensAfterFiveFailuresAndStopsCalling(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.sri.respond(http.StatusServiceUnavailable, nil)

	for i := 1; i <= 5; i++ {
		_, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
		if err == nil {
			t.Fatalf("call %d: a 503 returned no error", i)
		}
		if errors.Is(err, gobreaker.ErrOpenState) {
			t.Fatalf("call %d: the breaker opened before five consecutive failures", i)
		}
	}
	if n := len(env.sri.Requests()); n != 5 {
		t.Fatalf("the SRI received %d requests during the 5 failing calls, want 5", n)
	}

	// The SRI is healthy again, but the breaker has not been told yet.
	env.sri.respond(http.StatusOK, fixture(t, "recepcion_recibida.xml"))

	got, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
	if !errors.Is(err, gobreaker.ErrOpenState) {
		t.Errorf("err = %v, want one that wraps gobreaker.ErrOpenState", err)
	}
	if !reflect.DeepEqual(got, Recepcion{}) {
		t.Errorf("a short-circuited call produced a result: %+v", got)
	}
	if n := len(env.sri.Requests()); n != 5 {
		t.Errorf("the SRI received %d requests, want still 5: an open breaker must not call", n)
	}
}

// Reception and authorization are different services. One being down must not
// stop the other: polling documents already received has to continue while
// reception is failing, and the other way around.
func TestCliente_OneEndpointDownDoesNotBlockTheOther(t *testing.T) {
	t.Parallel()

	t.Run("reception down, authorization still polled", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.respond(http.StatusServiceUnavailable, nil)
		for range 5 {
			_, _ = env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
		}
		if _, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML)); !errors.Is(err, gobreaker.ErrOpenState) {
			t.Fatalf("reception breaker is not open after 5 failures: %v", err)
		}

		env.sri.respond(http.StatusOK, fixture(t, "autorizacion_autorizado.xml"))
		got, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
		if err != nil {
			t.Fatalf("authorization was blocked by the reception breaker: %v", err)
		}
		if got.Estado != "AUTORIZADO" {
			t.Errorf("Estado = %q, want AUTORIZADO", got.Estado)
		}
	})

	t.Run("authorization down, reception still sent", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.respond(http.StatusServiceUnavailable, nil)
		for range 5 {
			_, _ = env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave)
		}
		if _, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave); !errors.Is(err, gobreaker.ErrOpenState) {
			t.Fatalf("authorization breaker is not open after 5 failures: %v", err)
		}

		env.sri.respond(http.StatusOK, fixture(t, "recepcion_recibida.xml"))
		got, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
		if err != nil {
			t.Fatalf("reception was blocked by the authorization breaker: %v", err)
		}
		if got.Estado != "RECIBIDA" {
			t.Errorf("Estado = %q, want RECIBIDA", got.Estado)
		}
	})
}

// The SRI rejecting documents is the SRI working. A run of rejections — one
// issuer with a bad certificate is enough — must not open the breaker and stop
// every other document.
func TestCliente_RejectionsDoNotOpenTheBreaker(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.sri.respond(http.StatusOK, fixture(t, "recepcion_devuelta.xml"))

	const calls = 12
	for i := 1; i <= calls; i++ {
		got, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if got.Estado != "DEVUELTA" {
			t.Fatalf("call %d: Estado = %q, want DEVUELTA", i, got.Estado)
		}
	}
	if n := len(env.sri.Requests()); n != calls {
		t.Errorf("the SRI received %d requests, want %d", n, calls)
	}
}

// ── What must never be logged ─────────────────────────────────────────────────

// Invoices carry the buyer's name and identification. The application log is not
// the place for them (LOPDP): neither the document sent, nor the SRI's answer,
// nor any error built from them may end up there. Errors count because callers
// log them and store them.
func TestCliente_DocumentContentStaysOutOfTheLogAndTheErrors(t *testing.T) {
	t.Parallel()

	const buyer = "COMPRADOR-1711111110-CLIENTE-DE-EJEMPLO"
	const sriText = "DETALLE-DEVUELTO-POR-EL-SRI-0900000001"
	doc := []byte(`<factura><razonSocialComprador>` + buyer + `</razonSocialComprador></factura>`)
	answer := strings.Replace(string(fixture(t, "recepcion_devuelta.xml")),
		"El establecimiento 001 está clausurado", sriText, 1)

	assertClean := func(t *testing.T, env *testEnv, err error) {
		t.Helper()
		seen := env.logs.String()
		if err != nil {
			seen += "\n" + err.Error()
		}
		for what, needle := range map[string]string{
			"the buyer's data":              buyer,
			"the signed document in Base64": base64.StdEncoding.EncodeToString(doc),
			"the SRI's answer":              sriText,
		} {
			if strings.Contains(seen, needle) {
				t.Errorf("%s reached the log or the returned error:\n%s", what, seen)
			}
		}
		if !strings.Contains(env.logs.String(), `"component":"sri"`) {
			t.Fatal("the client logged nothing: this test would pass without checking anything")
		}
	}

	t.Run("answered", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.respond(http.StatusOK, []byte(answer))
		_, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, doc)
		if err != nil {
			t.Fatalf("EnviarComprobante: %v", err)
		}
		assertClean(t, env, err)
	})

	t.Run("server error", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.respond(http.StatusInternalServerError, []byte(answer))
		_, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, doc)
		if err == nil {
			t.Fatal("a 500 returned no error")
		}
		assertClean(t, env, err)
	})

	t.Run("unreadable answer", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.respond(http.StatusOK, []byte("<html>"+sriText+"</html>"))
		_, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, doc)
		if err == nil {
			t.Fatal("an HTML page returned no error")
		}
		assertClean(t, env, err)
	})
}
