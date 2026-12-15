package sri

import (
	"strings"
	"testing"
)

// The signed XML is covered by an XAdES signature: a single altered byte on the
// way to the SRI invalidates it. Whatever the document contains — markup, CDATA
// terminators, accents, line breaks — the SRI must decode exactly what was
// signed. The WSDL types <xml> as xs:base64Binary.
func TestEnvelopeRecepcion_CarriesTheSignedXMLByteForByte(t *testing.T) {
	t.Parallel()

	docs := map[string]string{
		"typical":          string(fixture(t, "comprobante_autorizado.xml")),
		"markup and CDATA": `<factura><campo><![CDATA[a < b && c > d ]]></campo><otro>]]&gt;</otro></factura>`,
		"accents":          `<factura><razonSocial>ÑANDÚ & CÍA — «año»</razonSocial></factura>`,
		"line breaks":      "<factura>\r\n\t<a>1</a>\n</factura>\n",
		"empty":            "",
	}
	for name, doc := range docs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			envelope := string(envelopeRecepcionDe([]byte(doc)))
			if got := signedXMLIn(t, envelope); got != doc {
				t.Errorf("document the SRI would decode\n got: %q\nwant: %q", got, doc)
			}
		})
	}
}

// The authorization query asks about one access key. The envelope must name the
// operation in the authorization namespace and carry that key and nothing else.
func TestEnvelopeAutorizacion_AsksAboutExactlyThatClave(t *testing.T) {
	t.Parallel()

	envelope := string(envelopeAutorizacionDe(testClave))

	if got := claveIn(t, envelope); got != testClave {
		t.Errorf("clave in the envelope = %q, want %q", got, testClave)
	}
	if n := strings.Count(envelope, testClave); n != 1 {
		t.Errorf("the clave appears %d times in the envelope, want once", n)
	}
}
