package sri

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/yapi-sas/sri-go/comprobante"
)

// The observer is how a caller keeps an audit trail of what was sent to the
// SRI and what came back. A call that reaches no observer is a call nobody can
// later prove was made — or was not.

func TestObservador_AnsweredCallIsReportedInFull(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	answer := fixture(t, "recepcion_recibida.xml")
	env.sri.respond(http.StatusOK, answer)

	if _, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML)); err != nil {
		t.Fatalf("EnviarComprobante: %v", err)
	}

	x := env.obs.only(t)
	if x.Operacion != "recepcion" || x.Ambiente != comprobante.Pruebas {
		t.Errorf("Operacion, Ambiente = %q, %q, want recepcion, pruebas", x.Operacion, x.Ambiente)
	}
	if x.URL != "https://"+wantHostPruebas+wantPathReception {
		t.Errorf("URL = %s", x.URL)
	}
	if string(x.Solicitud) != env.sri.Requests()[0].Body {
		t.Errorf("Solicitud is not what was sent to the SRI:\n%s", x.Solicitud)
	}
	if string(x.Respuesta) != string(answer) {
		t.Errorf("Respuesta is not what the SRI answered:\n%s", x.Respuesta)
	}
	if x.EstadoHTTP != http.StatusOK || x.Err != nil || x.Duracion <= 0 {
		t.Errorf("EstadoHTTP, Err, Duracion = %d, %v, %v; want 200, nil, > 0", x.EstadoHTTP, x.Err, x.Duracion)
	}
}

func TestObservador_AuthorizationIsReportedUnderItsOwnOperation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.sri.respond(http.StatusOK, fixture(t, "autorizacion_no_autorizado.xml"))

	if _, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Produccion, testClave); err != nil {
		t.Fatalf("ConsultarAutorizacion: %v", err)
	}
	x := env.obs.only(t)
	if x.Operacion != "autorizacion" || x.Ambiente != comprobante.Produccion {
		t.Errorf("Operacion, Ambiente = %q, %q", x.Operacion, x.Ambiente)
	}
	if got := claveIn(t, string(x.Solicitud)); got != testClave {
		t.Errorf("Solicitud asks about %q, want %q", got, testClave)
	}
}

// The calls that fail are the ones the audit trail exists for.
func TestObservador_FailedCallsAreReportedToo(t *testing.T) {
	t.Parallel()

	t.Run("server error keeps status and body", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		fault := fixture(t, "soap_fault.xml")
		env.sri.respond(http.StatusInternalServerError, fault)

		if _, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML)); err == nil {
			t.Fatal("a 500 returned no error")
		}
		x := env.obs.only(t)
		if x.Err == nil || x.EstadoHTTP != http.StatusInternalServerError || string(x.Respuesta) != string(fault) {
			t.Errorf("Err, EstadoHTTP, Respuesta = %v, %d, %s", x.Err, x.EstadoHTTP, x.Respuesta)
		}
		if got := signedXMLIn(t, string(x.Solicitud)); got != signedXML {
			t.Errorf("Solicitud does not carry the document that was sent: %s", got)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.hang(t)
		env.c.http.Timeout = 150 * time.Millisecond

		if _, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave); err == nil {
			t.Fatal("a call the SRI never answered returned no error")
		}
		x := env.obs.only(t)
		if x.Err == nil || x.EstadoHTTP != 0 || x.Respuesta != nil {
			t.Errorf("Err, EstadoHTTP, Respuesta = %v, %d, %q; want an error and nothing received", x.Err, x.EstadoHTTP, x.Respuesta)
		}
	})

	t.Run("call skipped by the open breaker", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		env.sri.respond(http.StatusServiceUnavailable, nil)
		for range 5 {
			_, _ = env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
		}
		_, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
		if !errors.Is(err, ErrCircuitoAbierto) {
			t.Fatalf("breaker is not open after 5 failures: %v", err)
		}
		all := env.obs.All()
		if len(all) != 6 {
			t.Fatalf("observer saw %d exchanges, want 6: one per attempt, the skipped one included", len(all))
		}
		if skipped := all[5]; !errors.Is(skipped.Err, ErrCircuitoAbierto) || skipped.EstadoHTTP != 0 || skipped.Respuesta != nil {
			t.Errorf("skipped exchange = %+v, want ErrCircuitoAbierto and nothing received", skipped)
		}
	})

	t.Run("answer that cannot be read", func(t *testing.T) {
		t.Parallel()
		env := newTestEnv(t)
		page := []byte("<html><body>Servicio en mantenimiento</body></html>")
		env.sri.respond(http.StatusOK, page)

		if _, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML)); err == nil {
			t.Fatal("an HTML page returned no error")
		}
		// The HTTP call itself succeeded: the observer sees the page, and the
		// caller gets the parse error.
		x := env.obs.only(t)
		if string(x.Respuesta) != string(page) || x.EstadoHTTP != http.StatusOK {
			t.Errorf("Respuesta, EstadoHTTP = %s, %d", x.Respuesta, x.EstadoHTTP)
		}
	})
}

// A call the caller abandons may already have reached the SRI. The observer
// still hears about it, with a context it can still write with.
func TestObservador_CallCutShortByTheCallerIsStillReported(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	reached := make(chan struct{})
	released := make(chan struct{})
	t.Cleanup(func() { close(released) })
	env.sri.setHandler(func(_ http.ResponseWriter, r *http.Request) {
		close(reached)
		select {
		case <-r.Context().Done():
		case <-released:
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-reached
		cancel()
	}()
	if _, err := env.c.EnviarComprobante(ctx, comprobante.Pruebas, []byte(signedXML)); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	x := env.obs.only(t)
	if !errors.Is(x.Err, context.Canceled) {
		t.Errorf("Err = %v, want context.Canceled", x.Err)
	}
	env.obs.mu.Lock()
	done := env.obs.ctxDone[0]
	env.obs.mu.Unlock()
	if done {
		t.Error("the observer got a canceled context: it could not persist the exchange")
	}
}
