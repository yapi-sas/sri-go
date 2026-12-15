package sri

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/yapi-sas/sri-go/comprobante"
)

// An open circuit is reported with the library's own sentinel, so callers do
// not need to import gobreaker to tell "the SRI is down, wait" from a rejection.
func TestCliente_OpenCircuitIsErrCircuitoAbierto(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.sri.respond(http.StatusServiceUnavailable, nil)
	for range 5 {
		_, _ = env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
	}

	_, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
	if !errors.Is(err, ErrCircuitoAbierto) {
		t.Fatalf("err = %v, want one that wraps ErrCircuitoAbierto", err)
	}

	// Control: a failing call before the circuit opens is not reported as open.
	fresh := newTestEnv(t)
	fresh.sri.respond(http.StatusServiceUnavailable, nil)
	_, err = fresh.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
	if err == nil || errors.Is(err, ErrCircuitoAbierto) {
		t.Fatalf("first 503: err = %v, want an error that is not ErrCircuitoAbierto", err)
	}
}

// Pruebas and producción are different services run by the SRI. An outage of
// the pruebas service, common in practice, must not stop production documents.
func TestCliente_PruebasDownDoesNotBlockProduccion(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.sri.respond(http.StatusServiceUnavailable, nil)
	for range 5 {
		_, _ = env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML))
	}
	if _, err := env.c.EnviarComprobante(context.Background(), comprobante.Pruebas, []byte(signedXML)); !errors.Is(err, ErrCircuitoAbierto) {
		t.Fatalf("pruebas circuit is not open after 5 failures: %v", err)
	}

	env.sri.respond(http.StatusOK, fixture(t, "recepcion_recibida.xml"))
	got, err := env.c.EnviarComprobante(context.Background(), comprobante.Produccion, []byte(signedXML))
	if err != nil {
		t.Fatalf("producción was blocked by the pruebas circuit: %v", err)
	}
	if got.Estado != EstadoRecibida {
		t.Errorf("Estado = %q, want %s", got.Estado, EstadoRecibida)
	}
}

// ConAvisoCircuito hears the circuit open, with its name, so it can be exported
// as a metric or an alert.
func TestConAvisoCircuito_HearsTheCircuitOpen(t *testing.T) {
	t.Parallel()

	type aviso struct {
		nombre  string
		abierto bool
	}
	var (
		mu     sync.Mutex
		avisos []aviso
	)
	env := newTestEnv(t, ConAvisoCircuito(func(nombre string, abierto bool) {
		mu.Lock()
		defer mu.Unlock()
		avisos = append(avisos, aviso{nombre, abierto})
	}))
	env.sri.respond(http.StatusServiceUnavailable, nil)

	for i := range 5 {
		_, _ = env.c.ConsultarAutorizacion(context.Background(), comprobante.Produccion, testClave)
		mu.Lock()
		n := len(avisos)
		mu.Unlock()
		if i < 4 && n != 0 {
			t.Fatalf("after %d failure(s) the circuit was reported %+v, want nothing yet", i+1, avisos)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	want := []aviso{{"autorizacion-produccion", true}}
	if len(avisos) != 1 || avisos[0] != want[0] {
		t.Errorf("avisos = %+v, want %+v", avisos, want)
	}
}

// A clave that is not a valid access key never reaches the SRI: it would be
// written into the SOAP envelope, and a malformed one could alter it.
func TestConsultarAutorizacion_InvalidClaveNeverReachesTheNetwork(t *testing.T) {
	t.Parallel()

	bad := map[string]string{
		"empty":           "",
		"short":           testClave[:48],
		"wrong digit":     testClave[:48] + "0",
		"markup":          "</claveAccesoComprobante><x>" + testClave[:20],
		"letters":         "310320260117900000010011001001000000042123456781A",
		"surrounding pad": " " + testClave,
	}
	for name, clave := range bad {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			env.sri.respond(http.StatusOK, fixture(t, "autorizacion_autorizado.xml"))

			if _, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, clave); err == nil {
				t.Errorf("ConsultarAutorizacion accepted clave %q", clave)
			}
			if n := len(env.sri.Requests()); n != 0 {
				t.Errorf("the SRI received %d request(s) for an invalid clave", n)
			}
		})
	}

	// Control: the valid clave does reach the SRI through the same path.
	env := newTestEnv(t)
	env.sri.respond(http.StatusOK, fixture(t, "autorizacion_autorizado.xml"))
	if _, err := env.c.ConsultarAutorizacion(context.Background(), comprobante.Pruebas, testClave); err != nil {
		t.Fatalf("valid clave: %v", err)
	}
	if n := len(env.sri.Requests()); n != 1 {
		t.Errorf("valid clave: the SRI received %d request(s), want 1", n)
	}
}
