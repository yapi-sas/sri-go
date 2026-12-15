# sri-go

[English](README.en.md)

Facturación electrónica del SRI (Ecuador) en Go: genera el XML de la factura y
de la nota de crédito, lo firma con XAdES-BES, lo envía a los web services del
SRI (recepción y autorización, en pruebas y producción) y genera el RIDE en PDF.

Es una librería y no un servicio: no trae base de datos, colas ni multiempresa.
Quien la usa decide dónde guarda el secuencial, el certificado y los
comprobantes.

## Qué resuelve

| Paquete | Qué hace |
|---|---|
| `clave` | Genera y valida la clave de acceso de 49 dígitos (módulo 11). |
| `comprobante` | Tipos comunes: `Emisor`, `Receptor`, `Impuesto`, `Numeracion`, ambientes y códigos del SRI. |
| `factura` | XML de la factura (codDoc 01, esquema 2.1.0). |
| `notacredito` | XML de la nota de crédito (codDoc 04, esquema 1.1.0). |
| `firma` | Firma XAdES-BES envuelta (RSA-SHA256) con un `.p12`. Si el `.p12` no trae la cadena de la CA, la descarga una vez por AIA y la cachea; el cliente por defecto solo se conecta a direcciones públicas de internet (protección contra SSRF). |
| `sri` | Cliente SOAP de recepción y autorización, con timeouts por fase, un circuit breaker por operación y ambiente, y un observador para auditar cada intercambio. |
| `ride` | RIDE en PDF de una factura autorizada: código de barras Code-128 de la clave, QR al portal del SRI y fuentes embebidas. |

Además:

- Una respuesta que no se puede leer es un error, nunca un «rechazo».
- Por defecto no registra nada. Con `sri.ConLogger` registra solo los metadatos
  de cada llamada, nunca la clave ni el contenido del comprobante (LOPDP).

## Instalación

```bash
go get github.com/yapi-sas/sri-go
```

Requiere Go 1.26 o posterior. Compila con el último parche de tu versión de Go: la librería procesa XML y certificados que llegan de fuera, y los parches de Go corrigen fallos de seguridad en `crypto/x509`, `net/http` y `encoding/xml`.

## Ejemplo completo

Crear una factura, firmarla, enviarla, esperar la autorización y generar el RIDE.
Hay una versión ejecutable en [`examples/emitir`](examples/emitir/main.go).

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
		RUC:             "1790000001001", // el RUC de tu certificado
		RazonSocial:     "EMPRESA DE EJEMPLO S.A.S.",
		DireccionMatriz: "Av. Amazonas N00-00, Quito",
		Establecimiento: "001",
		PuntoEmision:    "001",
	}

	// 1. Generar el XML. El secuencial lo asignas tú y no se repite en el punto
	//    de emisión. Si reintentas la misma factura, usa la misma Numeracion
	//    para que la clave de acceso no cambie.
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

	// 2. Firmar.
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

	// 3. Enviar.
	cliente := sri.Nuevo()
	rec, err := cliente.EnviarComprobante(ctx, emisor.Ambiente, firmado)
	if err != nil {
		log.Fatal(err) // red, timeout o circuito abierto: se puede reintentar
	}
	if rec.Estado != sri.EstadoRecibida {
		log.Fatalf("devuelta: %+v", rec.Mensajes)
	}

	// 4. Consultar la autorización (en la práctica, con reintentos espaciados).
	aut, err := cliente.ConsultarAutorizacion(ctx, emisor.Ambiente, gen.ClaveAcceso)
	if err != nil {
		log.Fatal(err)
	}
	if aut.Estado != sri.EstadoAutorizado {
		log.Fatalf("%s: %+v", aut.Estado, aut.Mensajes)
	}

	// 5. Generar el RIDE.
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

Para correr el ejemplo ejecutable contra el ambiente de pruebas:

```bash
export SRI_P12=/ruta/a/tu-firma.p12
export SRI_P12_PASSWORD='…'
go run ./examples/emitir -ruc 1790000001001 -razon-social "MI EMPRESA S.A.S." \
    -direccion "Av. Amazonas N00-00, Quito" -secuencial 1
```

## Cosas que conviene saber

- **El secuencial es tuyo.** La librería no guarda estado. Asígnalo con algo que
  no repita números (una secuencia de base de datos, un bloqueo de fila…).
- **Reintentos.** Si `EnviarComprobante` devuelve un error, el SRI pudo haber
  recibido el documento o no. Reenviar el mismo XML firmado es seguro: el SRI lo
  reconoce por su clave de acceso.
- **«EN PROCESAMIENTO».** `ConsultarAutorizacion` devuelve este estado tanto
  cuando el SRI lo dice como cuando todavía no tiene autorización para esa
  clave. En los dos casos hay que esperar y volver a consultar, sin reenviar.
- **Circuit breaker.** Tras 5 fallos seguidos de red o 5xx en una operación y
  ambiente, las llamadas devuelven `sri.ErrCircuitoAbierto` durante 30 s. Los
  rechazos del SRI no cuentan como fallos. `sri.ConAvisoCircuito` te avisa
  cuando el circuito se abre o se cierra.
- **Auditoría.** `sri.ConObservador` recibe cada intercambio completo (sobre,
  respuesta, estado HTTP, duración y error). Contiene datos personales del
  comprador: guárdalo como tales.
- **El certificado.** `firma.DesdeP12` solo lee los bytes que le pasas. Dónde
  guardar el `.p12` y su contraseña (cifrados) es decisión tuya. Si ya tienes la
  clave y el certificado, usa `firma.Nuevo`.
- **El RIDE.** Las fechas salen de la respuesta del SRI, nunca de `time.Now()`.
  Los bytes del PDF cambian entre generaciones (la librería de PDF escribe la
  hora en los metadatos), así que guarda el primero si necesitas una copia
  idéntica.

## Comprobantes soportados

| Comprobante | XML | Firma | Envío y autorización | RIDE |
|---|---|---|---|---|
| Factura (01) | ✅ | ✅ | ✅ | ✅ |
| Nota de crédito (04) | ✅ | ✅ | ✅ | — |

## Lo que falta

- Comprobante de retención (07).
- Guía de remisión (06).
- Liquidación de compra de bienes y prestación de servicios (03).
- Nota de débito (05).
- RIDE de la nota de crédito.
- Factura con reembolsos, exportación o subsidios (campos opcionales del
  esquema 2.1.0 que no se generan).

Las contribuciones son bienvenidas.

## Pruebas

```bash
go test ./...                         # sin base de datos y sin red
go test -tags integration ./sri/...   # contra el SRI de pruebas (celcer)
```

Las pruebas de integración envían una factura real al ambiente de pruebas.
Necesitan un certificado y los datos del emisor en variables de entorno
(`SRI_P12`, `SRI_P12_PASSWORD`, `SRI_RUC`, `SRI_RAZON_SOCIAL`, `SRI_DIRECCION`,
`SRI_SECUENCIAL`). Sin ellas, esa prueba se salta. Todos los datos de prueba del
repositorio son inventados.

## Licencia

Apache License 2.0: ver [LICENSE](LICENSE) y [NOTICE](NOTICE). La firma usa un
fork de [goxades_sri](https://github.com/digitalautonomy/goxades_sri). Las
fuentes Inter y JetBrains Mono del RIDE están bajo la SIL Open Font License 1.1.
