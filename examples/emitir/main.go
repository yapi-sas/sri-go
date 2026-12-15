// Command emitir issues one factura end to end: it builds the XML, signs it
// with a .p12 certificate, sends it to the SRI, waits for the authorization
// and writes the RIDE.
//
// It uses the pruebas environment unless -produccion is given. The SRI checks
// that the RUC matches the certificate's, so use your own data:
//
//	export SRI_P12=/ruta/a/firma.p12
//	export SRI_P12_PASSWORD='…'
//	go run ./examples/emitir -ruc 1790000001001 -razon-social "MI EMPRESA S.A.S." \
//	    -direccion "Av. Siempre Viva 123, Quito" -secuencial 1
//
// The password is read from the environment, never from a flag, so it does
// not end up in the shell history.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"os/signal"
	"time"

	"github.com/yapi-sas/sri-go/comprobante"
	"github.com/yapi-sas/sri-go/factura"
	"github.com/yapi-sas/sri-go/firma"
	"github.com/yapi-sas/sri-go/ride"
	"github.com/yapi-sas/sri-go/sri"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		ruc         = flag.String("ruc", "", "RUC del emisor (13 dígitos, el del certificado)")
		razonSocial = flag.String("razon-social", "", "razón social del emisor")
		direccion   = flag.String("direccion", "", "dirección de la matriz")
		estab       = flag.String("estab", "001", "código del establecimiento")
		ptoEmi      = flag.String("pto-emi", "001", "código del punto de emisión")
		secuencial  = flag.Uint("secuencial", 0, "secuencial de la factura (no repetido en ese punto de emisión)")
		codigo      = flag.String("codigo", "", "código numérico de 8 dígitos; al reintentar, pasa el mismo (por defecto, uno al azar)")
		obligado    = flag.Bool("obligado-contabilidad", false, "el emisor está obligado a llevar contabilidad")
		produccion  = flag.Bool("produccion", false, "emitir en producción (por defecto, pruebas)")
		salida      = flag.String("out", "ride.pdf", "archivo donde escribir el RIDE")
		xmlSalida   = flag.String("xml", "factura-firmada.xml", "archivo donde escribir el XML firmado")
	)
	flag.Parse()

	p12Path, password := os.Getenv("SRI_P12"), os.Getenv("SRI_P12_PASSWORD")
	if p12Path == "" || *ruc == "" || *razonSocial == "" || *direccion == "" || *secuencial == 0 {
		flag.Usage()
		return errors.New("faltan SRI_P12, -ruc, -razon-social, -direccion o -secuencial")
	}
	if *codigo == "" {
		*codigo = codigoAlAzar()
		fmt.Println("código numérico:", *codigo, "(pásalo con -codigo si reintentas esta misma factura)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	ambiente := comprobante.Pruebas
	if *produccion {
		ambiente = comprobante.Produccion
	}
	emisor := comprobante.Emisor{
		Ambiente:             ambiente,
		RUC:                  *ruc,
		RazonSocial:          *razonSocial,
		DireccionMatriz:      *direccion,
		ObligadoContabilidad: *obligado,
		Establecimiento:      *estab,
		PuntoEmision:         *ptoEmi,
	}

	// 1. Build the factura: one service at IVA 15%, sold to the final consumer.
	f := factura.Factura{
		FechaEmision: time.Now().In(comprobante.Ecuador).Format("2006-01-02"),
		Receptor: comprobante.Receptor{
			TipoIdentificacion: comprobante.IdConsumidorFinal,
			Identificacion:     comprobante.ConsumidorFinal,
			RazonSocial:        "CONSUMIDOR FINAL",
		},
		Items: []factura.Item{{
			CodigoPrincipal:        "SERV-001",
			Descripcion:            "Servicio de ejemplo",
			Cantidad:               1,
			PrecioUnitario:         10,
			PrecioTotalSinImpuesto: 10,
			Impuestos: []comprobante.Impuesto{{
				Codigo: "2", CodigoPorcentaje: "4", Tarifa: 15, BaseImponible: 10, Valor: 1.5,
			}},
		}},
		Totales: factura.Totales{
			TotalSinImpuestos: 10,
			ImporteTotal:      11.5,
			TotalConImpuestos: []factura.TotalImpuesto{{
				Codigo: "2", CodigoPorcentaje: "4", BaseImponible: 10, Valor: 1.5,
			}},
		},
		FormasPago: []factura.FormaPago{{Codigo: "01", Total: 11.5}},
	}
	gen, err := factura.Generar(emisor, f, comprobante.Numeracion{
		Secuencial:     uint32(*secuencial), //nolint:gosec // flag value, validated by factura.Generar
		CodigoNumerico: *codigo,
	})
	if err != nil {
		return fmt.Errorf("generar factura: %w", err)
	}
	fmt.Println("clave de acceso:", gen.ClaveAcceso)

	// 2. Sign it (XAdES-BES).
	p12, err := os.ReadFile(p12Path) //nolint:gosec // path chosen by the user running the example
	if err != nil {
		return fmt.Errorf("leer el .p12: %w", err)
	}
	firmante, err := firma.DesdeP12(p12, password)
	if err != nil {
		return fmt.Errorf("abrir el .p12: %w", err)
	}
	firmado, err := firmante.Firmar(ctx, gen.XML)
	if err != nil {
		return fmt.Errorf("firmar: %w", err)
	}
	if err := os.WriteFile(*xmlSalida, firmado, 0o600); err != nil { //nolint:gosec // output path chosen by the user
		return err
	}

	// 3. Send it to the SRI.
	cliente := sri.Nuevo(sri.ConLogger(slog.New(slog.NewTextHandler(os.Stderr, nil))))
	rec, err := cliente.EnviarComprobante(ctx, ambiente, firmado)
	if err != nil {
		return fmt.Errorf("enviar: %w", err)
	}
	fmt.Println("recepción:", rec.Estado)
	if rec.Estado != sri.EstadoRecibida {
		imprimirMensajes(rec.Mensajes)
		return fmt.Errorf("el SRI devolvió la factura")
	}

	// 4. Wait for the authorization.
	var aut sri.Autorizacion
	for intento := 1; ; intento++ {
		aut, err = cliente.ConsultarAutorizacion(ctx, ambiente, gen.ClaveAcceso)
		if err != nil {
			return fmt.Errorf("consultar autorización: %w", err)
		}
		if aut.Estado != sri.EstadoEnProcesamiento || intento == 10 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	fmt.Println("autorización:", aut.Estado, aut.NumeroAutorizacion)
	if aut.Estado != sri.EstadoAutorizado {
		imprimirMensajes(aut.Mensajes)
		return fmt.Errorf("la factura no quedó autorizada (%s)", aut.Estado)
	}

	// 5. Render the RIDE from the authorized document.
	datos, err := ride.DesdeXMLAutorizado(aut.Comprobante)
	if err != nil {
		return err
	}
	pdf, err := ride.Generar(ctx, ride.Documento{
		Datos:              datos,
		NumeroAutorizacion: aut.NumeroAutorizacion,
		FechaAutorizacion:  aut.FechaAutorizacion,
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(*salida, pdf, 0o600); err != nil { //nolint:gosec // output path chosen by the user
		return err
	}
	fmt.Println("RIDE:", *salida)
	return nil
}

func imprimirMensajes(ms []sri.Mensaje) {
	for _, m := range ms {
		fmt.Printf("  [%s] %s %s %s\n", m.Tipo, m.Identificador, m.Mensaje, m.InformacionAdicional)
	}
}

func codigoAlAzar() string {
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%08d", n.Int64())
}
