//go:build integration

// Tests against the SRI's real pruebas services (celcer.sri.gob.ec). They need
// network access and run only with:
//
//	go test -tags integration ./sri/...
//
// TestIntegracion_EmitirFactura also needs a real signing certificate and the
// issuer data registered with the SRI for it:
//
//	SRI_P12             path to the .p12
//	SRI_P12_PASSWORD    its password
//	SRI_RUC             issuer RUC (the certificate's)
//	SRI_RAZON_SOCIAL    issuer razón social
//	SRI_DIRECCION       issuer main address
//	SRI_SECUENCIAL      a sequential number not used yet on 001-001 in pruebas
//
// Nothing of this is in the repository.
package sri_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/yapi-sas/sri-go/clave"
	"github.com/yapi-sas/sri-go/comprobante"
	"github.com/yapi-sas/sri-go/factura"
	"github.com/yapi-sas/sri-go/firma"
	"github.com/yapi-sas/sri-go/ride"
	"github.com/yapi-sas/sri-go/sri"
)

// Asking about a clave the SRI never received is answered as "no authorization
// yet": it proves the endpoint, the envelope and the parser against the real
// service without sending any document.
func TestIntegracion_ConsultarClaveDesconocida(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	c, err := clave.Generar(clave.Params{
		Fecha:          time.Now().In(comprobante.Ecuador),
		CodDoc:         comprobante.CodFactura,
		RUC:            "1790000001001",
		Ambiente:       string(comprobante.Pruebas),
		Estab:          "001",
		PtoEmi:         "001",
		Secuencial:     "000000001",
		CodigoNumerico: codigoAlAzar(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	aut, err := sri.Nuevo().ConsultarAutorizacion(ctx, comprobante.Pruebas, c)
	if err != nil {
		t.Fatalf("ConsultarAutorizacion: %v", err)
	}
	if aut.Estado != sri.EstadoEnProcesamiento {
		t.Errorf("Estado = %q, want %q for a clave the SRI never received", aut.Estado, sri.EstadoEnProcesamiento)
	}
}

func TestIntegracion_EmitirFactura(t *testing.T) {
	env := map[string]string{}
	for _, k := range []string{"SRI_P12", "SRI_P12_PASSWORD", "SRI_RUC", "SRI_RAZON_SOCIAL", "SRI_DIRECCION", "SRI_SECUENCIAL"} {
		env[k] = os.Getenv(k)
		if env[k] == "" {
			t.Skipf("%s is not set", k)
		}
	}
	secuencial, err := strconv.ParseUint(env["SRI_SECUENCIAL"], 10, 32)
	if err != nil {
		t.Fatalf("SRI_SECUENCIAL: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	emisor := comprobante.Emisor{
		Ambiente:        comprobante.Pruebas,
		RUC:             env["SRI_RUC"],
		RazonSocial:     env["SRI_RAZON_SOCIAL"],
		DireccionMatriz: env["SRI_DIRECCION"],
		Establecimiento: "001",
		PuntoEmision:    "001",
	}
	gen, err := factura.Generar(emisor, factura.Factura{
		FechaEmision: time.Now().In(comprobante.Ecuador).Format("2006-01-02"),
		Receptor: comprobante.Receptor{
			TipoIdentificacion: comprobante.IdConsumidorFinal,
			Identificacion:     comprobante.ConsumidorFinal,
			RazonSocial:        "CONSUMIDOR FINAL",
		},
		Items: []factura.Item{{
			CodigoPrincipal: "PRUEBA-1", Descripcion: "Prueba de integración",
			Cantidad: 1, PrecioUnitario: 1, PrecioTotalSinImpuesto: 1,
			Impuestos: []comprobante.Impuesto{{Codigo: "2", CodigoPorcentaje: "4", Tarifa: 15, BaseImponible: 1, Valor: 0.15}},
		}},
		Totales: factura.Totales{
			TotalSinImpuestos: 1, ImporteTotal: 1.15,
			TotalConImpuestos: []factura.TotalImpuesto{{Codigo: "2", CodigoPorcentaje: "4", BaseImponible: 1, Valor: 0.15}},
		},
		FormasPago: []factura.FormaPago{{Codigo: "01", Total: 1.15}},
	}, comprobante.Numeracion{Secuencial: uint32(secuencial), CodigoNumerico: codigoAlAzar(t)})
	if err != nil {
		t.Fatal(err)
	}

	p12, err := os.ReadFile(env["SRI_P12"])
	if err != nil {
		t.Fatal(err)
	}
	firmante, err := firma.DesdeP12(p12, env["SRI_P12_PASSWORD"])
	if err != nil {
		t.Fatal(err)
	}
	firmado, err := firmante.Firmar(ctx, gen.XML)
	if err != nil {
		t.Fatal(err)
	}

	c := sri.Nuevo()
	rec, err := c.EnviarComprobante(ctx, comprobante.Pruebas, firmado)
	if err != nil {
		t.Fatalf("EnviarComprobante: %v", err)
	}
	if rec.Estado != sri.EstadoRecibida {
		t.Fatalf("recepción %s: %+v", rec.Estado, rec.Mensajes)
	}

	var aut sri.Autorizacion
	for range 20 {
		aut, err = c.ConsultarAutorizacion(ctx, comprobante.Pruebas, gen.ClaveAcceso)
		if err != nil {
			t.Fatalf("ConsultarAutorizacion: %v", err)
		}
		if aut.Estado != sri.EstadoEnProcesamiento {
			break
		}
		time.Sleep(3 * time.Second)
	}
	if aut.Estado != sri.EstadoAutorizado {
		t.Fatalf("autorización %s: %+v", aut.Estado, aut.Mensajes)
	}

	datos, err := ride.DesdeXMLAutorizado(aut.Comprobante)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ride.Generar(ctx, ride.Documento{
		Datos: datos, NumeroAutorizacion: aut.NumeroAutorizacion, FechaAutorizacion: aut.FechaAutorizacion,
	}); err != nil {
		t.Fatal(err)
	}
}

func codigoAlAzar(t *testing.T) string {
	t.Helper()
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%08d", n.Int64())
}
