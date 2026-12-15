package sri

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/sony/gobreaker"

	"github.com/yapi-sas/sri-go/clave"
	"github.com/yapi-sas/sri-go/comprobante"
)

// ErrCircuitoAbierto is returned, wrapped, when a circuit breaker is open
// and the call is not made.
var ErrCircuitoAbierto = errors.New("sri: circuit breaker open")

// SOAP 1.1 envelopes with the prefixes of the SRI's WSDL examples.
const (
	envelopeRecepcion = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:ec="http://ec.gob.sri.ws.recepcion">` +
		`<soapenv:Header/><soapenv:Body><ec:validarComprobante><xml>%s</xml></ec:validarComprobante></soapenv:Body></soapenv:Envelope>`

	envelopeAutorizacion = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:ec="http://ec.gob.sri.ws.autorizacion">` +
		`<soapenv:Header/><soapenv:Body><ec:autorizacionComprobante><claveAccesoComprobante>%s</claveAccesoComprobante></ec:autorizacionComprobante></soapenv:Body></soapenv:Envelope>`
)

// envelopeRecepcionDe wraps a signed document for validarComprobante. The
// service expects it Base64-encoded inside <xml> (its Java implementation
// Base64-decodes the string before parsing it), not entity-escaped.
func envelopeRecepcionDe(xmlFirmado []byte) []byte {
	return fmt.Appendf(nil, envelopeRecepcion, base64.StdEncoding.EncodeToString(xmlFirmado))
}

// envelopeAutorizacionDe asks autorizacionComprobante about a clave already
// checked to be 49 digits, so it needs no escaping.
func envelopeAutorizacionDe(claveAcceso string) []byte {
	return fmt.Appendf(nil, envelopeAutorizacion, claveAcceso)
}

// EnviarComprobante sends a signed document to the reception service of
// ambiente, which must be the one the document was issued for.
//
// An error means there is no answer: the network failed, the SRI answered
// with an HTTP 5xx or something unreadable, the circuit breaker is open
// (ErrCircuitoAbierto) or ctx ended. The SRI may still have received the
// document: sending it again is safe, because the SRI recognizes it by its
// clave de acceso.
func (c *Cliente) EnviarComprobante(ctx context.Context, ambiente comprobante.Ambiente, xmlFirmado []byte) (Recepcion, error) {
	if !ambiente.Valido() {
		return Recepcion{}, fmt.Errorf("sri: unknown ambiente %q", string(ambiente))
	}
	if len(xmlFirmado) == 0 {
		return Recepcion{}, errors.New("sri: empty document")
	}
	body, dur, err := c.call(ctx, operacionRecibir, ambiente, c.url(ambiente, pathRecepcion), envelopeRecepcionDe(xmlFirmado))
	if err != nil {
		return Recepcion{}, err
	}
	r, err := parseRecepcion(body)
	if err != nil {
		c.logger.Warn("SRI reception answer unreadable", slog.String("ambiente", ambiente.String()))
		return Recepcion{}, err
	}
	c.logger.Info("SRI reception",
		slog.String("estado", r.Estado),
		slog.String("ambiente", ambiente.String()),
		slog.Duration("duration", dur),
	)
	return r, nil
}

// ConsultarAutorizacion asks the authorization service of ambiente about the
// document with claveAcceso.
//
// Errors mean the same as in EnviarComprobante. An answer whose date cannot
// be read is still an answer: see Autorizacion.FechaAutorizacion.
func (c *Cliente) ConsultarAutorizacion(ctx context.Context, ambiente comprobante.Ambiente, claveAcceso string) (Autorizacion, error) {
	if !ambiente.Valido() {
		return Autorizacion{}, fmt.Errorf("sri: unknown ambiente %q", string(ambiente))
	}
	if _, err := clave.Parse(claveAcceso); err != nil {
		return Autorizacion{}, fmt.Errorf("sri: %w", err)
	}
	body, dur, err := c.call(ctx, operacionAutorizar, ambiente, c.url(ambiente, pathAutorizacion), envelopeAutorizacionDe(claveAcceso))
	if err != nil {
		return Autorizacion{}, err
	}
	a, fechaErr, err := parseAutorizacion(body)
	if err != nil {
		c.logger.Warn("SRI authorization answer unreadable", slog.String("ambiente", ambiente.String()))
		return Autorizacion{}, err
	}
	if fechaErr != nil {
		c.logger.Error("SRI authorization date unusable",
			slog.String("estado", a.Estado),
			slog.String("ambiente", ambiente.String()),
			slog.String("error", fechaErr.Error()),
		)
	}
	c.logger.Info("SRI authorization",
		slog.String("estado", a.Estado),
		slog.String("ambiente", ambiente.String()),
		slog.Duration("duration", dur),
	)
	return a, nil
}

type callResult struct {
	body   []byte
	status int
}

// call posts one envelope through the breaker of (op, ambiente), reports the
// attempt to the observer and returns the body of a 2xx–4xx answer.
func (c *Cliente) call(ctx context.Context, op string, amb comprobante.Ambiente, url string, envelope []byte) ([]byte, time.Duration, error) {
	start := time.Now()
	raw, err := c.breakers[breakerName(op, amb)].Execute(func() (any, error) {
		body, status, err := c.post(ctx, url, envelope)
		res := &callResult{body: body, status: status}
		if err != nil {
			return res, err
		}
		// A 5xx counts as a failure for the breaker: a degraded SRI opens it.
		if status >= 500 {
			return res, fmt.Errorf("sri: %s answered HTTP %d", op, status)
		}
		return res, nil
	})
	dur := time.Since(start)

	// When the breaker is open the callback never runs and raw is nil.
	res, ok := raw.(*callResult)
	if !ok || res == nil {
		res = &callResult{}
	}
	if errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests) {
		err = fmt.Errorf("%w (%s %s): %w", ErrCircuitoAbierto, op, amb.String(), err)
	}

	if c.observador != nil {
		c.observador(context.WithoutCancel(ctx), Intercambio{
			Operacion:  op,
			Ambiente:   amb,
			URL:        url,
			Solicitud:  envelope,
			Respuesta:  res.body,
			EstadoHTTP: res.status,
			Duracion:   dur,
			Err:        err,
		})
	}
	if err != nil {
		c.logger.Warn("SRI call failed",
			slog.String("operation", op),
			slog.String("ambiente", amb.String()),
			slog.Int("http_status", res.status),
			slog.Duration("duration", dur),
			slog.String("error", err.Error()),
		)
		return nil, dur, err
	}
	return res.body, dur, nil
}

func (c *Cliente) post(ctx context.Context, url string, envelope []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(envelope)))
	if err != nil {
		return nil, 0, fmt.Errorf("sri: build request: %w", err)
	}
	req.Header.Set("Content-Type", "text/xml;charset=UTF-8")
	req.Header.Set("SOAPAction", `""`)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("sri: POST %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return body, resp.StatusCode, fmt.Errorf("sri: read response: %w", err)
	}
	return body, resp.StatusCode, nil
}
