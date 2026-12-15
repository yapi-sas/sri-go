# sri-go

[Español](README.md)

Electronic invoicing for Ecuador's SRI in Go. It builds the XML of facturas
(invoices) and notas de crédito (credit notes), signs it with XAdES-BES, sends it
to the SRI web services (reception and authorization, in both the test and
production environments) and renders the RIDE, the printed PDF.

It is a library, not a service: no database, no queues, no multi-tenancy. You
decide where the sequential number, the certificate and the documents live.

## What it does

| Package | Purpose |
|---|---|
| `clave` | Builds and checks the 49-digit clave de acceso (access key, modulo 11). |
| `comprobante` | Shared types: `Emisor` (issuer), `Receptor` (buyer), `Impuesto` (tax), `Numeracion` (numbering), environments and SRI codes. |
| `factura` | Invoice XML (codDoc 01, schema 2.1.0). |
| `notacredito` | Credit note XML (codDoc 04, schema 1.1.0). |
| `firma` | Enveloped XAdES-BES signature (RSA-SHA256) from a `.p12`. When the `.p12` lacks the CA chain, it is fetched once through AIA and cached; the default client only connects to public internet addresses (SSRF protection). |
| `sri` | SOAP client for reception and authorization: per-phase timeouts, one circuit breaker per operation and environment, and an observer for auditing every exchange. |
| `ride` | RIDE PDF of an authorized invoice: Code-128 barcode of the access key, QR code to the SRI portal, embedded fonts. |

Also:

- An unreadable answer is an error, never mistaken for a rejection.
- Logs nothing by default. With `sri.ConLogger` it logs call metadata only,
  never the access key or the document content (Ecuador's data protection law,
  LOPDP).

The API uses the SRI's own Spanish terms (`Emisor`, `Receptor`, `Firmar`,
`EnviarComprobante`…), so it matches the official technical documentation.

## Install

```bash
go get github.com/yapi-sas/sri-go
```

Requires Go 1.26 or later. Build with the latest patch release of your Go version: the library parses XML and certificates that come from outside, and Go patch releases fix security bugs in `crypto/x509`, `net/http` and `encoding/xml`.

## Full example

Build an invoice, sign it, send it, wait for the authorization and render the
RIDE. A runnable version lives in [`examples/emitir`](examples/emitir/main.go).

```go
package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/yapi-sas/sri-go/comprobante"
	"github.com/yapi-sas/sri-go/factura"
	"github.com/yapi-sas/sri-go/firma"
	"github.com/yapi-sas/sri-go/ride"
	"github.com/yapi-sas/sri-go/sri"
)

func main() {
	ctx := context.Background()

	emisor := comprobante.Emisor{
		Ambiente:        comprobante.Pruebas,
		RUC:             "1790000001001", // your certificate's RUC
		RazonSocial:     "EMPRESA DE EJEMPLO S.A.S.",
		DireccionMatriz: "Av. Amazonas N00-00, Quito",
		Establecimiento: "001",
		PuntoEmision:    "001",
	}

	// 1. Build the XML. You assign the sequential number, unique per emission
	//    point. Retrying the same invoice must reuse the same Numeracion so
	//    the access key does not change.
	gen, err := factura.Generar(emisor, factura.Factura{
		FechaEmision: time.Now().In(comprobante.Ecuador).Format("2006-01-02"),
		Receptor: comprobante.Receptor{
			TipoIdentificacion: comprobante.IdConsumidorFinal,
			Identificacion:     comprobante.ConsumidorFinal,
			RazonSocial:        "CONSUMIDOR FINAL",
		},
		Items: []factura.Item{{
			CodigoPrincipal: "SERV-001", Descripcion: "Servicio",
			Cantidad: 1, PrecioUnitario: 10, PrecioTotalSinImpuesto: 10,
			Impuestos: []comprobante.Impuesto{{
				Codigo: "2", CodigoPorcentaje: "4", Tarifa: 15, BaseImponible: 10, Valor: 1.5,
			}},
		}},
		Totales: factura.Totales{
			TotalSinImpuestos: 10, ImporteTotal: 11.5,
			TotalConImpuestos: []factura.TotalImpuesto{{
				Codigo: "2", CodigoPorcentaje: "4", BaseImponible: 10, Valor: 1.5,
			}},
		},
		FormasPago: []factura.FormaPago{{Codigo: "01", Total: 11.5}},
	}, comprobante.Numeracion{Secuencial: 1, CodigoNumerico: "12345678"})
	if err != nil {
		log.Fatal(err)
	}

	// 2. Sign.
	p12, err := os.ReadFile(os.Getenv("SRI_P12"))
	if err != nil {
		log.Fatal(err)
	}
	firmante, err := firma.DesdeP12(p12, os.Getenv("SRI_P12_PASSWORD"))
	if err != nil {
		log.Fatal(err)
	}
	firmado, err := firmante.Firmar(ctx, gen.XML)
	if err != nil {
		log.Fatal(err)
	}

	// 3. Send.
	cliente := sri.Nuevo()
	rec, err := cliente.EnviarComprobante(ctx, emisor.Ambiente, firmado)
	if err != nil {
		log.Fatal(err) // network, timeout or open circuit: safe to retry
	}
	if rec.Estado != sri.EstadoRecibida {
		log.Fatalf("returned: %+v", rec.Mensajes)
	}

	// 4. Ask for the authorization (in practice, with spaced retries).
	aut, err := cliente.ConsultarAutorizacion(ctx, emisor.Ambiente, gen.ClaveAcceso)
	if err != nil {
		log.Fatal(err)
	}
	if aut.Estado != sri.EstadoAutorizado {
		log.Fatalf("%s: %+v", aut.Estado, aut.Mensajes)
	}

	// 5. Render the RIDE.
	datos, err := ride.DesdeXMLAutorizado(aut.Comprobante)
	if err != nil {
		log.Fatal(err)
	}
	pdf, err := ride.Generar(ctx, ride.Documento{
		Datos:              datos,
		NumeroAutorizacion: aut.NumeroAutorizacion,
		FechaAutorizacion:  aut.FechaAutorizacion,
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("ride.pdf", pdf, 0o600); err != nil {
		log.Fatal(err)
	}
}
```

Run the example against the test environment:

```bash
export SRI_P12=/path/to/your-signature.p12
export SRI_P12_PASSWORD='…'
go run ./examples/emitir -ruc 1790000001001 -razon-social "MY COMPANY S.A.S." \
    -direccion "Av. Amazonas N00-00, Quito" -secuencial 1
```

## Good to know

- **The sequential number is yours.** The library keeps no state. Assign it with
  something that never repeats a number (a database sequence, a row lock…).
- **Retries.** When `EnviarComprobante` returns an error, the SRI may or may not
  have received the document. Sending the same signed XML again is safe: the
  SRI recognizes it by its access key.
- **"EN PROCESAMIENTO" (in process).** `ConsultarAutorizacion` returns this
  state both when the SRI says so and when it holds no authorization for the key
  yet. Either way, wait and ask again; do not resend.
- **Circuit breaker.** After 5 consecutive network or 5xx failures on one
  operation and environment, calls return `sri.ErrCircuitoAbierto` for 30 s.
  SRI rejections are not failures. `sri.ConAvisoCircuito` tells you when a
  circuit opens or closes.
- **Auditing.** `sri.ConObservador` receives every full exchange (envelope,
  answer, HTTP status, duration, error). It contains the buyer's personal data:
  store it as such.
- **The certificate.** `firma.DesdeP12` only reads the bytes you pass. Where you
  keep the `.p12` and its password (encrypted) is up to you. If you already hold
  the key and certificate, use `firma.Nuevo`.
- **The RIDE.** Dates come from the SRI's answer, never from `time.Now()`. The
  PDF bytes differ between renders (the PDF library writes the time into the
  metadata), so store the first one if you need an identical copy.

## Supported documents

| Document | XML | Signature | Send and authorize | RIDE |
|---|---|---|---|---|
| Factura / invoice (01) | ✅ | ✅ | ✅ | ✅ |
| Nota de crédito / credit note (04) | ✅ | ✅ | ✅ | — |

## Not yet supported

- Comprobante de retención / withholding receipt (07).
- Guía de remisión / delivery note (06).
- Liquidación de compra / purchase settlement (03).
- Nota de débito / debit note (05).
- RIDE for credit notes.
- Invoices with reimbursements, export or subsidy data (optional parts of
  schema 2.1.0 that are not generated).

Contributions are welcome.

## Tests

```bash
go test ./...                         # no database, no network
go test -tags integration ./sri/...   # against the SRI test environment (celcer)
```

The integration tests send a real invoice to the test environment. They need a
certificate and the issuer data in environment variables (`SRI_P12`,
`SRI_P12_PASSWORD`, `SRI_RUC`, `SRI_RAZON_SOCIAL`, `SRI_DIRECCION`,
`SRI_SECUENCIAL`); without them that test is skipped. All test data in the
repository is invented.

## License

Apache License 2.0: see [LICENSE](LICENSE) and [NOTICE](NOTICE). Signing uses a
fork of [goxades_sri](https://github.com/digitalautonomy/goxades_sri). The Inter
and JetBrains Mono fonts used by the RIDE are under the SIL Open Font License 1.1.
