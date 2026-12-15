// Package sri is a client for the SRI's offline web services: reception
// (RecepcionComprobantesOffline) and authorization
// (AutorizacionComprobantesOffline), in both environments.
//
// The flow is: send the signed document with EnviarComprobante; if the SRI
// answers RECIBIDA, ask for its authorization with ConsultarAutorizacion until
// the answer is AUTORIZADO or NO AUTORIZADO. The client does not retry or
// schedule anything: it fails fast and the caller decides when to try again.
//
// Design notes:
//   - The SOAP envelopes are written by hand. encoding/xml cannot choose
//     namespace prefixes (golang.org/issue/9519) and the SRI expects the ones
//     in its WSDL examples.
//   - Responses are read with encoding/xml, which matches elements by local
//     name: the ns2: prefix the SRI uses does not matter. encoding/xml never
//     resolves external entities.
//   - One circuit breaker per web service and environment: a slow
//     authorization service does not block new submissions, and an outage in
//     Pruebas does not block Produccion.
//   - The client never writes the content of a document in its log or its
//     errors: it carries personal data of the buyer.
package sri

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/sony/gobreaker"

	"github.com/yapi-sas/sri-go/comprobante"
)

const (
	hostPruebas        = "celcer.sri.gob.ec"
	hostProduccion     = "cel.sri.gob.ec"
	pathRecepcion      = "/comprobantes-electronicos-ws/RecepcionComprobantesOffline"
	pathAutorizacion   = "/comprobantes-electronicos-ws/AutorizacionComprobantesOffline"
	maxResponseBytes   = 1 << 20 // 1 MiB
	operacionRecibir   = "recepcion"
	operacionAutorizar = "autorizacion"
)

// Estados the SRI answers.
const (
	EstadoRecibida        = "RECIBIDA"
	EstadoDevuelta        = "DEVUELTA"
	EstadoAutorizado      = "AUTORIZADO"
	EstadoNoAutorizado    = "NO AUTORIZADO"
	EstadoEnProcesamiento = "EN PROCESAMIENTO"
)

// Mensaje is one message the SRI attaches to an answer: why a document was
// returned or not authorized, or a warning.
type Mensaje struct {
	Identificador        string
	Mensaje              string
	Tipo                 string // ERROR, ADVERTENCIA, INFORMATIVO
	InformacionAdicional string
}

// Recepcion is the reception service's answer.
type Recepcion struct {
	// Estado is EstadoRecibida (accepted: ask for its authorization) or
	// EstadoDevuelta (rejected: Mensajes says why; fix and send it again).
	Estado   string
	Mensajes []Mensaje
}

// Autorizacion is the authorization service's answer.
type Autorizacion struct {
	// Estado is EstadoAutorizado, EstadoNoAutorizado or EstadoEnProcesamiento
	// (not decided yet: ask again later). An answer with no authorization for
	// the clave also comes back as EstadoEnProcesamiento. Any other estado is
	// handed over as the SRI wrote it.
	Estado             string
	NumeroAutorizacion string
	// FechaAutorizacion is the zero time when the SRI sent none or sent one
	// that is not an xs:dateTime; FechaAutorizacionCruda keeps what it sent.
	FechaAutorizacion      time.Time
	FechaAutorizacionCruda string
	Ambiente               string // as the SRI writes it: PRUEBAS, PRODUCCION
	// Comprobante is the authorized document as the SRI returns it, the
	// input of ride.DesdeXMLAutorizado.
	Comprobante []byte
	Mensajes    []Mensaje
}

// Intercambio is one attempt to call a web service, for auditing.
type Intercambio struct {
	Operacion  string // "recepcion" or "autorizacion"
	Ambiente   comprobante.Ambiente
	URL        string
	Solicitud  []byte // the SOAP envelope sent
	Respuesta  []byte // the body received, nil when none arrived
	EstadoHTTP int    // 0 when no response arrived
	Duracion   time.Duration
	Err        error // nil when the call was answered
}

// Cliente calls the SRI web services. It is safe for concurrent use.
type Cliente struct {
	http          *http.Client
	logger        *slog.Logger
	observador    func(context.Context, Intercambio)
	avisoCircuito func(nombre string, abierto bool)
	breakers      map[string]*gobreaker.CircuitBreaker
}

// Opcion configures a Cliente.
type Opcion func(*Cliente)

// ConClienteHTTP replaces the HTTP client. The default one bounds every
// phase of a call: 10 s to connect, 10 s for TLS, 35 s for the response
// headers (the SRI takes 20–25 s under load) and 60 s in total.
func ConClienteHTTP(c *http.Client) Opcion { return func(cl *Cliente) { cl.http = c } }

// ConLogger sets where the client logs circuit-breaker changes and the
// outcome of each call (estado, operation, environment, duration; never the
// document). The default discards everything.
func ConLogger(l *slog.Logger) Opcion { return func(cl *Cliente) { cl.logger = l } }

// ConObservador registers a function called after every attempt, answered or
// not, with what was sent and received, e.g. to keep an audit log. It
// receives the caller's context without its cancellation, so it can still
// write after a call the caller abandoned. It runs synchronously: a slow
// observer slows the call down.
//
// The exchange carries the full document, with the buyer's personal data:
// store it as such.
func ConObservador(f func(context.Context, Intercambio)) Opcion {
	return func(cl *Cliente) { cl.observador = f }
}

// ConAvisoCircuito registers a function called when a circuit breaker opens
// or closes, e.g. to export it as a metric. nombre is "recepcion-pruebas",
// "autorizacion-produccion"...
func ConAvisoCircuito(f func(nombre string, abierto bool)) Opcion {
	return func(cl *Cliente) { cl.avisoCircuito = f }
}

// Nuevo builds a client for the SRI's web services.
func Nuevo(opts ...Opcion) *Cliente {
	c := &Cliente{
		http: &http.Client{
			Timeout: 60 * time.Second,
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   10 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 35 * time.Second,
				IdleConnTimeout:       90 * time.Second,
				MaxIdleConnsPerHost:   5,
			},
		},
		logger: slog.New(slog.DiscardHandler),
	}
	for _, o := range opts {
		o(c)
	}
	c.logger = c.logger.With(slog.String("component", "sri"))
	c.breakers = map[string]*gobreaker.CircuitBreaker{}
	for _, op := range []string{operacionRecibir, operacionAutorizar} {
		for _, amb := range []comprobante.Ambiente{comprobante.Pruebas, comprobante.Produccion} {
			name := breakerName(op, amb)
			c.breakers[name] = gobreaker.NewCircuitBreaker(c.breakerSettings(name))
		}
	}
	return c
}

func breakerName(op string, amb comprobante.Ambiente) string {
	if amb == comprobante.Produccion {
		return op + "-produccion"
	}
	return op + "-pruebas"
}

func (c *Cliente) breakerSettings(name string) gobreaker.Settings {
	return gobreaker.Settings{
		Name: name,
		// Half-open: one probe request tests whether the SRI recovered.
		MaxRequests: 1,
		// Counts reset every 2 minutes, so a burst of failures during a short
		// outage does not keep the breaker open once the SRI is back.
		Interval: 2 * time.Minute,
		// Once open, wait 30 s before the probe.
		Timeout: 30 * time.Second,
		// Five failures in a row mean an outage, not noise.
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			return counts.ConsecutiveFailures >= 5
		},
		OnStateChange: func(name string, from, to gobreaker.State) {
			c.logger.Warn("SRI circuit breaker state change",
				slog.String("breaker", name),
				slog.String("from", from.String()),
				slog.String("to", to.String()),
			)
			if c.avisoCircuito != nil {
				c.avisoCircuito(name, to == gobreaker.StateOpen)
			}
		},
	}
}

func (c *Cliente) url(amb comprobante.Ambiente, path string) string {
	if amb == comprobante.Produccion {
		return "https://" + hostProduccion + path
	}
	return "https://" + hostPruebas + path
}
