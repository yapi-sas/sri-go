package sri

import (
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yapi-sas/sri-go/comprobante"
)

// Reception answer:
//
//	<soap:Envelope><soap:Body>
//	  <ns2:validarComprobanteResponse xmlns:ns2="http://ec.gob.sri.ws.recepcion">
//	    <RespuestaRecepcionComprobante>
//	      <estado>RECIBIDA</estado>
//	      <comprobantes><comprobante>
//	        <claveAcceso>…</claveAcceso>
//	        <mensajes><mensaje>
//	          <identificador>35</identificador><mensaje>…</mensaje>
//	          <tipo>ERROR</tipo><informacionAdicional>…</informacionAdicional>
//	        </mensaje></mensajes>
//	      </comprobante></comprobantes>
//	    </RespuestaRecepcionComprobante>
//	  </ns2:validarComprobanteResponse>
//	</soap:Body></soap:Envelope>
type xmlRecepcion struct {
	XMLName xml.Name `xml:"Envelope"`
	Body    struct {
		Response struct {
			Estado       string `xml:"estado"`
			Comprobantes struct {
				Comprobante []struct {
					ClaveAcceso string `xml:"claveAcceso"`
					Mensajes    struct {
						Mensaje []xmlMensaje `xml:"mensaje"`
					} `xml:"mensajes"`
				} `xml:"comprobante"`
			} `xml:"comprobantes"`
		} `xml:"validarComprobanteResponse>RespuestaRecepcionComprobante"`
	} `xml:"Body"`
}

// Authorization answer:
//
//	<soap:Envelope><soap:Body>
//	  <ns2:autorizacionComprobanteResponse>
//	    <RespuestaAutorizacionComprobante>
//	      <numeroComprobantes>1</numeroComprobantes>
//	      <autorizaciones><autorizacion>
//	        <estado>AUTORIZADO</estado>
//	        <numeroAutorizacion>…</numeroAutorizacion>
//	        <fechaAutorizacion>2026-03-31T15:30:00-05:00</fechaAutorizacion>
//	        <ambiente>PRUEBAS</ambiente>
//	        <comprobante><![CDATA[<?xml …]]></comprobante>
//	        <mensajes>…</mensajes>
//	      </autorizacion></autorizaciones>
//	    </RespuestaAutorizacionComprobante>
//	  </ns2:autorizacionComprobanteResponse>
//	</soap:Body></soap:Envelope>
//
// While the SRI holds no authorization for the clave the list is empty.
type xmlAutorizacionEnvelope struct {
	XMLName xml.Name `xml:"Envelope"`
	Body    struct {
		// Pointers tell an empty list from a body with no list at all (a SOAP
		// fault, another operation's answer).
		Response *struct {
			Autorizaciones *struct {
				Autorizacion []xmlAutorizacion `xml:"autorizacion"`
			} `xml:"autorizaciones"`
		} `xml:"autorizacionComprobanteResponse>RespuestaAutorizacionComprobante"`
	} `xml:"Body"`
}

type xmlAutorizacion struct {
	Estado             string `xml:"estado"`
	NumeroAutorizacion string `xml:"numeroAutorizacion"`
	FechaAutorizacion  string `xml:"fechaAutorizacion"`
	Ambiente           string `xml:"ambiente"`
	Comprobante        string `xml:"comprobante"` // CDATA or escaped XML
	Mensajes           struct {
		Mensaje []xmlMensaje `xml:"mensaje"`
	} `xml:"mensajes"`
}

type xmlMensaje struct {
	Identificador        string `xml:"identificador"`
	Mensaje              string `xml:"mensaje"`
	Tipo                 string `xml:"tipo"`
	InformacionAdicional string `xml:"informacionAdicional"`
}

func mensajes(in []xmlMensaje) []Mensaje {
	var out []Mensaje
	for _, m := range in {
		out = append(out, Mensaje(m))
	}
	return out
}

func parseRecepcion(body []byte) (Recepcion, error) {
	var env xmlRecepcion
	if err := xml.Unmarshal(body, &env); err != nil {
		return Recepcion{}, fmt.Errorf("sri: unreadable reception answer: %w", err)
	}
	estado := strings.TrimSpace(env.Body.Response.Estado)
	if estado == "" {
		return Recepcion{}, errors.New("sri: reception answer without estado (a SOAP fault or an unexpected format)")
	}
	var msgs []Mensaje
	for _, c := range env.Body.Response.Comprobantes.Comprobante {
		msgs = append(msgs, mensajes(c.Mensajes.Mensaje)...)
	}
	return Recepcion{Estado: estado, Mensajes: msgs}, nil
}

// parseAutorizacion reads the first authorization of the answer (the SRI
// returns one per clave). fechaErr concerns the date alone and does not void
// the answer.
func parseAutorizacion(body []byte) (a Autorizacion, fechaErr, err error) {
	var env xmlAutorizacionEnvelope
	if err := xml.Unmarshal(body, &env); err != nil {
		return Autorizacion{}, nil, fmt.Errorf("sri: unreadable authorization answer: %w", err)
	}
	resp := env.Body.Response
	if resp == nil || resp.Autorizaciones == nil {
		return Autorizacion{}, nil, errors.New("sri: authorization answer without <autorizaciones> (a SOAP fault or an unexpected format)")
	}
	if len(resp.Autorizaciones.Autorizacion) == 0 {
		return Autorizacion{Estado: EstadoEnProcesamiento}, nil, nil
	}

	x := resp.Autorizaciones.Autorizacion[0]
	a = Autorizacion{
		Estado:                 strings.TrimSpace(x.Estado),
		NumeroAutorizacion:     strings.TrimSpace(x.NumeroAutorizacion),
		FechaAutorizacionCruda: x.FechaAutorizacion,
		Ambiente:               strings.TrimSpace(x.Ambiente),
		Mensajes:               mensajes(x.Mensajes.Mensaje),
	}
	if x.Comprobante != "" {
		a.Comprobante = []byte(x.Comprobante)
	}

	// fechaAutorizacion is optional and absent while in process; only an
	// AUTORIZADO owes one.
	switch fecha := strings.TrimSpace(x.FechaAutorizacion); {
	case fecha != "":
		a.FechaAutorizacion, fechaErr = parseFecha(fecha)
	case a.Estado == EstadoAutorizado:
		fechaErr = errFechaFalta
	}
	return a, fechaErr, nil
}

// Neither error carries the value the SRI sent.
var (
	errFechaNoEsDateTime = errors.New("fechaAutorizacion is not an xs:dateTime")
	errFechaFalta        = errors.New("AUTORIZADO answer without fechaAutorizacion")
)

// parseFecha reads fechaAutorizacion as the WSDL declares it: an xs:dateTime
// with optional fractional seconds and an optional zone. A value without a
// zone is Ecuador time.
func parseFecha(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", s, comprobante.Ecuador); err == nil {
		return t, nil
	}
	return time.Time{}, errFechaNoEsDateTime
}
