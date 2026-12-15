// Package ride renders the RIDE (Representación Impresa del Documento
// Electrónico), the printed PDF of an authorized factura.
//
// The layout complies with Anexo 2 of the SRI Ficha Técnica de Comprobantes
// Electrónicos (v2.32):
//   - The 49-digit clave de acceso is rendered as a Code-128 barcode of full
//     content width, readable by laser scanners.
//   - A QR code complements it, pointing to the SRI's public verification
//     portal.
//   - The authorization number and date are the ones the SRI returned, never
//     time.Now(), so what the RIDE says does not change between renders. The
//     PDF bytes do (the PDF library writes the current time as ModDate and
//     orders some objects by map iteration): store the first render if a
//     byte-identical copy is needed.
//   - Subtotals iterate the document's own <totalConImpuestos>, with labels
//     taken from the SRI catalog (no hardcoded rates).
//
// Fonts (Inter and JetBrains Mono, SIL Open Font License 1.1) are embedded, so
// rendering needs no file at runtime.
package ride

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/johnfercher/maroto/v2"
	"github.com/johnfercher/maroto/v2/pkg/components/code"
	"github.com/johnfercher/maroto/v2/pkg/components/col"
	"github.com/johnfercher/maroto/v2/pkg/components/image"
	"github.com/johnfercher/maroto/v2/pkg/components/line"
	"github.com/johnfercher/maroto/v2/pkg/components/row"
	"github.com/johnfercher/maroto/v2/pkg/components/text"
	"github.com/johnfercher/maroto/v2/pkg/config"
	"github.com/johnfercher/maroto/v2/pkg/consts/align"
	"github.com/johnfercher/maroto/v2/pkg/consts/barcode"
	"github.com/johnfercher/maroto/v2/pkg/consts/border"
	"github.com/johnfercher/maroto/v2/pkg/consts/extension"
	"github.com/johnfercher/maroto/v2/pkg/consts/fontstyle"
	"github.com/johnfercher/maroto/v2/pkg/consts/orientation"
	"github.com/johnfercher/maroto/v2/pkg/consts/pagesize"
	"github.com/johnfercher/maroto/v2/pkg/core"
	"github.com/johnfercher/maroto/v2/pkg/core/entity"
	"github.com/johnfercher/maroto/v2/pkg/props"
	"github.com/johnfercher/maroto/v2/pkg/repository"

	"github.com/yapi-sas/sri-go/clave"
	"github.com/yapi-sas/sri-go/comprobante"
)

// ── Embedded fonts ──────────────────────────────────────────────────────────

//go:embed fonts/Inter-Regular.ttf
var fontInterRegular []byte

//go:embed fonts/Inter-SemiBold.ttf
var fontInterSemiBold []byte

//go:embed fonts/Inter-Bold.ttf
var fontInterBold []byte

//go:embed fonts/JetBrainsMono-Regular.ttf
var fontMonoRegular []byte

//go:embed fonts/JetBrainsMono-SemiBold.ttf
var fontMonoSemiBold []byte

//go:embed fonts/JetBrainsMono-Bold.ttf
var fontMonoBold []byte

// Font family identifiers used in props.Text{Family: ...}. The Bold style of
// each family is SemiBold; the "*-strong" families expose true Bold for the
// elements that need the most emphasis (TOTAL A PAGAR).
const (
	fontInter       = "inter"
	fontInterStrong = "inter-strong"
	fontMono        = "mono"
	fontMonoStrong  = "mono-strong"
)

// ── Colors ──────────────────────────────────────────────────────────────────

var (
	colorRed     = &props.Color{Red: 220, Green: 38, Blue: 38}   // accent
	colorRedSoft = &props.Color{Red: 250, Green: 232, Blue: 228} // pill background
	colorRedAlt  = &props.Color{Red: 252, Green: 246, Blue: 244} // alt-row tint
	colorInk     = &props.Color{Red: 28, Green: 27, Blue: 24}    // dark warm
	colorCream   = &props.Color{Red: 250, Green: 249, Blue: 245} // surface
	colorMuted   = &props.Color{Red: 107, Green: 107, Blue: 106} // muted gray
	colorBorder  = &props.Color{Red: 230, Green: 228, Blue: 222} // 1px lines
	colorWhite   = &props.Color{Red: 255, Green: 255, Blue: 255} // base
)

// ── Public API ───────────────────────────────────────────────────────────────

// Documento is everything a RIDE prints: the authorized factura (Datos, from
// DesdeXMLAutorizado) and what the SRI answered when it authorized it.
type Documento struct {
	Datos

	// NumeroAutorizacion is the SRI's numeroAutorizacion. In the offline
	// scheme it equals the clave de acceso.
	NumeroAutorizacion string

	// FechaAutorizacion is the SRI's fechaAutorizacion, printed in Ecuador
	// time. When zero (the SRI sent none that could be read) the field is
	// left blank.
	FechaAutorizacion time.Time

	// Logo is optional: PNG or JPEG bytes, with LogoMIME "image/png" or
	// "image/jpeg". Without it, the first letter of the razón social is
	// printed in its place.
	Logo     []byte
	LogoMIME string
}

// Generar renders the RIDE PDF. The context is checked before rendering only:
// rendering is synchronous and CPU-bound.
func Generar(ctx context.Context, p Documento) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := clave.Parse(p.ClaveAcceso); err != nil {
		return nil, fmt.Errorf("ride: %w", err)
	}
	if strings.TrimSpace(p.NumeroAutorizacion) == "" {
		return nil, errors.New("ride: NumeroAutorizacion is required")
	}
	if len(p.Logo) > 0 && p.LogoMIME != "image/png" && p.LogoMIME != "image/jpeg" {
		return nil, fmt.Errorf("ride: LogoMIME %q is not image/png or image/jpeg", p.LogoMIME)
	}

	customFonts, err := loadFonts()
	if err != nil {
		return nil, fmt.Errorf("ride: load fonts: %w", err)
	}

	cfg := config.NewBuilder().
		WithPageSize(pagesize.A4).
		WithOrientation(orientation.Vertical).
		WithLeftMargin(12).
		WithRightMargin(12).
		WithTopMargin(12).
		WithBottomMargin(12).
		WithCustomFonts(customFonts).
		WithDefaultFont(&props.Font{Family: fontInter, Size: 9, Color: colorInk}).
		// The PDF's creation date is the authorization date, not the render's.
		WithCreationDate(creationDate(p.FechaAutorizacion)).
		WithPageNumber(props.PageNumber{
			Pattern: "Página {current} de {total}",
			Place:   props.Bottom,
			Color:   colorMuted,
			Family:  fontMono,
			Size:    7,
		}).
		Build()

	m := maroto.New(cfg)
	var r renderer

	r.renderHeader(m, p)
	r.renderAuthBand(m, p)
	r.renderSpacer(m, 3)
	r.renderBuyerCard(m, p)
	r.renderSpacer(m, 3)
	r.renderItemsTable(m, p)
	r.renderSpacer(m, 4)
	r.renderTotalsBlock(m, p)
	r.renderSpacer(m, 4)
	r.renderBarcodeSection(m, p)
	if len(p.InfoAdicional) > 0 {
		r.renderSpacer(m, 3)
		r.renderAdditionalInfo(m, p)
	}
	r.renderFooter(m)

	doc, err := m.Generate()
	if err != nil {
		return nil, fmt.Errorf("ride: generate: %w", err)
	}
	return doc.GetBytes(), nil
}

type renderer struct{}

// fechaRIDE is the authorization date as the RIDE prints it, in Ecuador time
// whatever zone it comes in, or "" when there is none.
func fechaRIDE(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(comprobante.Ecuador).Format("02/01/2006 15:04:05")
}

func creationDate(t time.Time) time.Time {
	if t.IsZero() {
		return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return t.UTC()
}

// loadFonts registers the embedded TTFs with maroto, each as a private copy.
//
// The copy is not optional: gofpdf (utf8FontFile.generateChecksum) appends to
// subslices of the font it is given, which writes into the bytes past them.
// Handing it the embedded slices would let one render alter the fonts every
// later render reads, and two concurrent renders race on them.
func loadFonts() ([]*entity.CustomFont, error) {
	return repository.New().
		AddUTF8FontFromBytes(fontInter, fontstyle.Normal, bytes.Clone(fontInterRegular)).
		AddUTF8FontFromBytes(fontInter, fontstyle.Bold, bytes.Clone(fontInterSemiBold)).
		AddUTF8FontFromBytes(fontInterStrong, fontstyle.Normal, bytes.Clone(fontInterBold)).
		AddUTF8FontFromBytes(fontInterStrong, fontstyle.Bold, bytes.Clone(fontInterBold)).
		AddUTF8FontFromBytes(fontMono, fontstyle.Normal, bytes.Clone(fontMonoRegular)).
		AddUTF8FontFromBytes(fontMono, fontstyle.Bold, bytes.Clone(fontMonoSemiBold)).
		AddUTF8FontFromBytes(fontMonoStrong, fontstyle.Normal, bytes.Clone(fontMonoBold)).
		AddUTF8FontFromBytes(fontMonoStrong, fontstyle.Bold, bytes.Clone(fontMonoBold)).
		Load()
}

// ── Sections ────────────────────────────────────────────────────────────────

func (r renderer) renderSpacer(m core.Maroto, h float64) {
	m.AddRows(row.New(h))
}

// ── Header ──────────────────────────────────────────────────────────────────
//
// Layout: logo (2/12) · emisor info (6/12) · factura number (4/12), with a
// 1pt red rule below.

func (r renderer) renderHeader(m core.Maroto, p Documento) {
	m.AddRows(
		row.New(22).Add(
			r.headerLogoCol(p),
			r.headerEmisorCol(p),
			r.headerFacturaCol(p),
		),
	)
	// Breathing room between content and the red rule.
	m.AddRows(row.New(2))
	// Red 1pt accent rule.
	m.AddRows(line.NewRow(1.5, props.Line{
		Color:       colorRed,
		Thickness:   0.6,
		SizePercent: 100,
	}))
	// Breathing room between the rule and the auth band.
	m.AddRows(row.New(2))
}

func (r renderer) headerLogoCol(p Documento) core.Col {
	if len(p.Logo) > 0 {
		ext := extension.Png
		if p.LogoMIME == "image/jpeg" {
			ext = extension.Jpeg
		}
		// White background handles PNGs with transparent regions (gofpdf renders
		// alpha as black without an explicit backing color).
		return image.NewFromBytesCol(2, p.Logo, ext, props.Rect{Center: true, Percent: 85}).
			WithStyle(&props.Cell{BackgroundColor: colorWhite})
	}
	// Fallback monogram: first letter of the razón social on an accent square.
	// Top offset chosen to vertically center an 18pt glyph in a 22mm cell:
	// (22mm - 18pt[~6.3mm]) / 2 ≈ 7.8mm to the baseline-relative anchor.
	letter := initialLetter(p.Emisor.RazonSocial)
	return col.New(2).Add(
		text.New(letter, props.Text{
			Family: fontInterStrong,
			Style:  fontstyle.Bold,
			Size:   22,
			Align:  align.Center,
			Color:  colorWhite,
			Top:    7,
		}),
	).WithStyle(&props.Cell{
		BackgroundColor: colorRed,
	})
}

func initialLetter(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "·"
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0]))
}

func (r renderer) headerEmisorCol(p Documento) core.Col {
	em := p.Emisor
	name := em.RazonSocial
	addr := em.DirMatriz

	return col.New(6).Add(
		text.New(name, props.Text{
			Family: fontInterStrong,
			Style:  fontstyle.Bold,
			Size:   12,
			Color:  colorInk,
			Top:    1,
			Left:   3,
		}),
		text.New("RUC "+em.RUC, props.Text{
			Family: fontMono,
			Size:   8,
			Color:  colorInk,
			Top:    7,
			Left:   3,
		}),
		text.New(addr, props.Text{
			Family: fontInter,
			Size:   8,
			Color:  colorMuted,
			Top:    11,
			Left:   3,
		}),
	)
}

func (r renderer) headerFacturaCol(p Documento) core.Col {
	d := p.Datos
	num := fmt.Sprintf("%s-%s-%s", d.Estab, d.PtoEmi, d.Secuencial)
	return col.New(4).Add(
		text.New("FACTURA ELECTRÓNICA", props.Text{
			Family: fontInter,
			Style:  fontstyle.Bold,
			Size:   7.5,
			Color:  colorRed,
			Align:  align.Right,
			Top:    1,
			Right:  3,
		}),
		text.New(num, props.Text{
			Family: fontMonoStrong,
			Style:  fontstyle.Bold,
			Size:   14,
			Color:  colorInk,
			Align:  align.Right,
			Top:    5,
			Right:  3,
		}),
		text.New("Emitida el "+d.FechaEmision, props.Text{
			Family: fontInter,
			Size:   8,
			Color:  colorMuted,
			Align:  align.Right,
			Top:    13,
			Right:  3,
		}),
		text.New("doc · 01 · serie "+d.Estab+"-"+d.PtoEmi, props.Text{
			Family: fontMono,
			Size:   7,
			Color:  colorMuted,
			Align:  align.Right,
			Top:    17,
			Right:  3,
		}),
	)
}

// ── Authorization band ──────────────────────────────────────────────────────
//
// Ink-on-white band: clave de acceso (left) + auth date + environment pill
// (right). The clave is grouped in blocks of 7 for readability per usual
// SRI display conventions.

func (r renderer) renderAuthBand(m core.Maroto, p Documento) {
	m.AddRow(14,
		col.New(8).Add(
			text.New("AUTORIZACIÓN SRI", props.Text{
				Family: fontInter,
				Style:  fontstyle.Bold,
				Size:   6.5,
				Color:  &props.Color{Red: 200, Green: 200, Blue: 200},
				Top:    2.2,
				Left:   3,
			}),
			text.New(groupClave(p.NumeroAutorizacion), props.Text{
				Family: fontMono,
				Size:   7.5,
				Color:  colorWhite,
				Top:    6,
				Left:   3,
			}),
		).WithStyle(&props.Cell{BackgroundColor: colorInk}),
		col.New(4).Add(
			text.New("FECHA AUTORIZACIÓN", props.Text{
				Family: fontInter,
				Style:  fontstyle.Bold,
				Size:   6.5,
				Color:  &props.Color{Red: 200, Green: 200, Blue: 200},
				Align:  align.Right,
				Top:    2.2,
				Right:  3,
			}),
			text.New(fechaRIDE(p.FechaAutorizacion)+"   "+envLabel(p.Ambiente), props.Text{
				Family: fontMono,
				Size:   7.5,
				Color:  colorWhite,
				Align:  align.Right,
				Top:    6,
				Right:  3,
			}),
		).WithStyle(&props.Cell{BackgroundColor: colorInk}),
	)
}

// groupClave inserts a thin space every 7 chars for legibility.
func groupClave(s string) string {
	var b strings.Builder
	for i, ch := range s {
		if i > 0 && i%7 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

func envLabel(ambiente comprobante.Ambiente) string {
	if ambiente == comprobante.Produccion {
		return "● PRODUCCIÓN"
	}
	return "○ PRUEBAS"
}

// ── Buyer card ──────────────────────────────────────────────────────────────
//
// Two rows of two fields each, all on a cream background. Razón social is
// bold and slightly larger; the rest sit at the body type size.

func (r renderer) renderBuyerCard(m core.Maroto, p Documento) {
	c := p.Comprador

	cellStyle := &props.Cell{
		BackgroundColor: colorCream,
		BorderColor:     colorBorder,
		BorderType:      border.Full,
		BorderThickness: 0.2,
	}

	m.AddRow(13,
		col.New(6).Add(
			text.New("RAZÓN SOCIAL", props.Text{
				Family: fontInter, Style: fontstyle.Bold,
				Size: 6.5, Color: colorMuted, Top: 2, Left: 3,
			}),
			text.New(c.RazonSocial, props.Text{
				Family: fontInterStrong, Style: fontstyle.Bold,
				Size: 11, Color: colorInk, Top: 5.5, Left: 3,
			}),
		).WithStyle(cellStyle),
		col.New(6).Add(
			text.New("DIRECCIÓN", props.Text{
				Family: fontInter, Style: fontstyle.Bold,
				Size: 6.5, Color: colorMuted, Top: 2, Left: 3,
			}),
			text.New(safe(c.Direccion, "—"), props.Text{
				Family: fontInter,
				Size:   9, Color: colorInk, Top: 6, Left: 3, Right: 3,
			}),
		).WithStyle(cellStyle),
	)

	m.AddRow(11,
		col.New(6).Add(
			text.New("IDENTIFICACIÓN · TIPO", props.Text{
				Family: fontInter, Style: fontstyle.Bold,
				Size: 6.5, Color: colorMuted, Top: 1.5, Left: 3,
			}),
			text.New(c.Identificacion+"  ·  "+tipoIDLabel(c.TipoIdentificacion), props.Text{
				Family: fontMono,
				Size:   9, Color: colorInk, Top: 5, Left: 3,
			}),
		).WithStyle(cellStyle),
		col.New(6).Add(
			text.New("FECHA EMISIÓN", props.Text{
				Family: fontInter, Style: fontstyle.Bold,
				Size: 6.5, Color: colorMuted, Top: 1.5, Left: 3,
			}),
			text.New(p.FechaEmision, props.Text{
				Family: fontMono,
				Size:   9, Color: colorInk, Top: 5, Left: 3,
			}),
		).WithStyle(cellStyle),
	)
}

func tipoIDLabel(code string) string {
	switch code {
	case "04":
		return "RUC"
	case "05":
		return "CÉDULA"
	case "06":
		return "PASAPORTE"
	case "07":
		return "CONSUMIDOR FINAL"
	case "08":
		return "ID. EXTERIOR"
	default:
		return code
	}
}

func safe(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

// ── Items table ─────────────────────────────────────────────────────────────
//
// Columns (12-grid): Cód(2) · Descripción(5) · Cant(1) · P.Unit(1) · Desc(1) · Total(2)

// Items table column widths in 12-grid units. Total = 12.
//
// Cód=2 · Descripción=4 · Cant=1 · P.Unit=2 · Desc=1 · Total=2
//
// P.Unit is widened to 2 because SRI XMLs store unit prices with 6 decimals
// (regulatory requirement) — even after we round to 2 for display, longer
// values like "$12,345.67" need ≥18mm to fit comfortably.
const (
	colCod    = 2
	colDesc   = 4
	colCant   = 1
	colUnit   = 2
	colDescon = 1
	colTotal  = 2
)

func (r renderer) renderItemsTable(m core.Maroto, p Documento) {
	headStyle := &props.Cell{BackgroundColor: colorInk}
	headText := props.Text{
		Family: fontInter, Style: fontstyle.Bold,
		Size: 7, Color: colorWhite, Top: 2.2,
	}

	m.AddRow(7,
		col.New(colCod).Add(text.New("CÓD.", textShifted(headText, 3, align.Left))).WithStyle(headStyle),
		col.New(colDesc).Add(text.New("DESCRIPCIÓN", textShifted(headText, 1, align.Left))).WithStyle(headStyle),
		col.New(colCant).Add(text.New("CANT.", textShifted(headText, 1, align.Right))).WithStyle(headStyle),
		col.New(colUnit).Add(text.New("P. UNIT.", textShifted(headText, 2, align.Right))).WithStyle(headStyle),
		col.New(colDescon).Add(text.New("DESC.", textShifted(headText, 1, align.Right))).WithStyle(headStyle),
		col.New(colTotal).Add(text.New("TOTAL S/IVA", textShifted(headText, 3, align.Right))).WithStyle(headStyle),
	)

	for i, it := range p.Items {
		bg := colorWhite
		if i%2 == 1 {
			bg = colorRedAlt
		}
		rowStyle := &props.Cell{
			BackgroundColor: bg,
			BorderColor:     colorBorder,
			BorderType:      border.Bottom,
			BorderThickness: 0.1,
		}

		m.AddRow(8,
			col.New(colCod).Add(text.New(it.Codigo, props.Text{
				Family: fontMono, Size: 7.5, Color: colorMuted,
				Top: 2.5, Left: 3,
			})).WithStyle(rowStyle),
			col.New(colDesc).Add(text.New(it.Descripcion, props.Text{
				Family: fontInter, Size: 8.5, Color: colorInk,
				Top: 2.5, Left: 1, Right: 1,
			})).WithStyle(rowStyle),
			col.New(colCant).Add(text.New(formatQty(it.Cantidad), props.Text{
				Family: fontMono, Size: 8.5, Color: colorInk,
				Align: align.Right, Top: 2.5, Right: 1,
			})).WithStyle(rowStyle),
			col.New(colUnit).Add(text.New("$"+formatMoney(it.PrecioUnitario), props.Text{
				Family: fontMono, Size: 8.5, Color: colorInk,
				Align: align.Right, Top: 2.5, Right: 2,
			})).WithStyle(rowStyle),
			col.New(colDescon).Add(text.New("$"+formatMoney(it.Descuento), props.Text{
				Family: fontMono, Size: 8.5,
				Color: discountColor(it.Descuento),
				Align: align.Right, Top: 2.5, Right: 1,
			})).WithStyle(rowStyle),
			col.New(colTotal).Add(text.New("$"+formatMoney(it.PrecioTotalSinImpuesto), props.Text{
				Family: fontMonoStrong, Style: fontstyle.Bold, Size: 8.5,
				Color: colorInk, Align: align.Right, Top: 2.5, Right: 3,
			})).WithStyle(rowStyle),
		)
	}
}

func discountColor(s string) *props.Color {
	if isZero(s) {
		return colorMuted
	}
	return colorInk
}

// formatQty strips trailing zeros from a decimal quantity:
//
//	"1.000000" → "1"
//	"1.500000" → "1.5"
//	"2.250000" → "2.25"
func formatQty(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	return s
}

// formatMoney truncates a SRI 6-decimal monetary string to 2 decimals for
// display. The XML keeps the 6-decimal precision for legal correctness;
// the printed RIDE shows 2 decimals as is conventional for currency display.
//
//	"100.000000" → "100.00"
//	"100.500000" → "100.50"
//	"100.123456" → "100.12"
//	"100"        → "100.00"
//	""           → "0.00"
func formatMoney(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "0.00"
	}
	dot := strings.Index(s, ".")
	if dot < 0 {
		return s + ".00"
	}
	frac := s[dot+1:]
	if len(frac) >= 2 {
		return s[:dot+3]
	}
	// Pad single-digit fraction (e.g. "100.5" → "100.50")
	return s[:dot+1] + frac + strings.Repeat("0", 2-len(frac))
}

// textShifted returns a copy of t with its Left/Right adjusted and Align set.
// Helper to compose header cell texts without restating the full struct.
func textShifted(t props.Text, side float64, a align.Type) props.Text {
	t.Align = a
	switch a {
	case align.Left:
		t.Left = side
	case align.Right:
		t.Right = side
	}
	return t
}

// ── Totals block ────────────────────────────────────────────────────────────
//
// Two columns: forma de pago card (left, 6/12) · totals card (right, 6/12).
// The totals card has multiple rows internally; the final row (TOTAL A PAGAR)
// is painted ink with white text — the visually dominant element of the page.
//
// Maroto cannot mix backgrounds inside a single column, so each visual "row"
// of the totals card is implemented as its own AddRow call, with the left
// half (forma de pago) only painted on the FIRST row of the stack — taller
// than the rest — and empty col(6) spacers on the rows after.

func (r renderer) renderTotalsBlock(m core.Maroto, p Documento) {
	t := p.Totales

	type totalsRow struct {
		label string
		value string
		bold  bool
	}

	// Build the breakdown rows in the canonical order, skipping zero values.
	var rows []totalsRow
	// Subtotals by impuesto (shows the base imponible — e.g. "Subtotal IVA 15%: $100.00").
	for _, s := range t.Subtotales {
		if isZero(s.BaseImponible) {
			continue
		}
		rows = append(rows, totalsRow{
			label: "Subtotal " + s.Label,
			value: "$" + formatMoney(s.BaseImponible),
		})
	}
	if !isZero(t.TotalDescuento) {
		rows = append(rows, totalsRow{label: "Total descuento", value: "$" + formatMoney(t.TotalDescuento)})
	}
	rows = append(rows, totalsRow{label: "Subtotal sin impuestos", value: "$" + formatMoney(t.TotalSinImpuesto), bold: true})
	// Tax amounts (e.g. "IVA 15%: $15.00").
	for _, s := range t.Subtotales {
		if isZero(s.Valor) {
			continue
		}
		rows = append(rows, totalsRow{label: s.Label, value: "$" + formatMoney(s.Valor), bold: true})
	}
	if !isZero(t.Propina) {
		rows = append(rows, totalsRow{label: "Propina", value: "$" + formatMoney(t.Propina), bold: true})
	}

	// ── Left column: forma de pago card (rendered alongside the FIRST totals row)
	pago := paymentLine(p.Pagos)
	pagoLeftCol := col.New(6).Add(
		text.New("FORMA DE PAGO", props.Text{
			Family: fontInter, Style: fontstyle.Bold,
			Size: 7, Color: colorRed, Top: 2, Left: 1,
		}),
		text.New(pago.label, props.Text{
			Family: fontInter, Style: fontstyle.Bold,
			Size: 10, Color: colorInk, Top: 7, Left: 1,
		}),
		text.New(pago.amount, props.Text{
			Family: fontMonoStrong, Style: fontstyle.Bold,
			Size: 12, Color: colorInk, Top: 13, Left: 1,
		}),
		text.New("Pago aplicado a la fecha de emisión.", props.Text{
			Family: fontInter, Size: 7.5,
			Color: colorMuted, Top: 21, Left: 1, Right: 4,
		}),
	)

	cardCellStyle := &props.Cell{
		BackgroundColor: colorCream,
		BorderColor:     colorBorder,
		BorderType:      border.Full,
		BorderThickness: 0.2,
	}

	// Render each breakdown row. The first one is taller and shares the row
	// with the forma-de-pago column on the left.
	for i, r := range rows {
		labelText := text.New(r.label, props.Text{
			Family: fontInter,
			Style: func() fontstyle.Type {
				if r.bold {
					return fontstyle.Bold
				}
				return fontstyle.Normal
			}(),
			Size:  8.5,
			Color: ifBoldColor(r.bold),
			Top:   1.6, Left: 3,
		})
		valueText := text.New(r.value, props.Text{
			Family: fontMonoStrong,
			Style: func() fontstyle.Type {
				if r.bold {
					return fontstyle.Bold
				}
				return fontstyle.Normal
			}(),
			Size:  9,
			Color: ifBoldColor(r.bold),
			Align: align.Right, Top: 1.6, Right: 3,
		})

		rightStyle := *cardCellStyle
		// Top border only on the first card row, side+top on first, etc.
		if i == 0 {
			rightStyle.BorderType = border.Left | border.Right | border.Top
		} else {
			rightStyle.BorderType = border.Left | border.Right
		}

		if i == 0 {
			// Tall first row carries the forma-de-pago card on the left.
			m.AddRow(28,
				pagoLeftCol,
				col.New(6).Add(labelText, valueText).WithStyle(&rightStyle),
			)
		} else {
			m.AddRow(6,
				col.New(6),
				col.New(6).Add(labelText, valueText).WithStyle(&rightStyle),
			)
		}
	}

	// Closing border (bottom) before the TOTAL A PAGAR ink row.
	closingStyle := *cardCellStyle
	closingStyle.BorderType = border.Left | border.Right | border.Bottom
	m.AddRow(1.5,
		col.New(6),
		col.New(6).WithStyle(&closingStyle),
	)

	// TOTAL A PAGAR — ink background, white text. Spans the right half (6/12).
	m.AddRow(10,
		col.New(6),
		col.New(6).Add(
			text.New("TOTAL A PAGAR", props.Text{
				Family: fontInterStrong, Style: fontstyle.Bold,
				Size: 10, Color: colorWhite, Top: 3, Left: 4,
			}),
			text.New("$"+formatMoney(t.ImporteTotal), props.Text{
				Family: fontMonoStrong, Style: fontstyle.Bold,
				Size: 14, Color: colorWhite, Align: align.Right,
				Top: 2.5, Right: 4,
			}),
		).WithStyle(&props.Cell{BackgroundColor: colorInk}),
	)
}

// isZero returns true for empty strings and "0", "0.00", "0.0", etc.
func isZero(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	for _, ch := range s {
		if ch != '0' && ch != '.' && ch != ',' {
			return false
		}
	}
	return true
}

func ifBoldColor(bold bool) *props.Color {
	if bold {
		return colorInk
	}
	return colorMuted
}

type paymentDescriptor struct {
	label  string
	amount string
}

func paymentLine(pagos []Pago) paymentDescriptor {
	if len(pagos) == 0 {
		return paymentDescriptor{label: "—", amount: ""}
	}
	p := pagos[0]
	return paymentDescriptor{
		label:  formaPagoLabel(p.FormaPago),
		amount: "$" + formatMoney(p.Total),
	}
}

// formaPagoLabel maps SRI forma_pago codes to human-readable labels.
func formaPagoLabel(code string) string {
	switch code {
	case "01":
		return "✦ Sin sistema financiero"
	case "15":
		return "✦ Compensación de deudas"
	case "16":
		return "✦ Tarjeta de débito"
	case "17":
		return "✦ Dinero electrónico"
	case "18":
		return "✦ Tarjeta prepago"
	case "19":
		return "✦ Tarjeta de crédito"
	case "20":
		return "✦ Transferencia / sistema financiero"
	case "21":
		return "✦ Endoso de títulos"
	default:
		return "✦ Forma de pago " + code
	}
}

// ── Barcode + QR section ────────────────────────────────────────────────────

func (r renderer) renderBarcodeSection(m core.Maroto, p Documento) {
	cellStyle := &props.Cell{
		BackgroundColor: colorCream,
		BorderColor:     colorBorder,
		BorderType:      border.Top,
		BorderThickness: 0.2,
	}

	m.AddRow(28,
		col.New(9).Add(
			text.New("CLAVE DE ACCESO · CODE-128", props.Text{
				Family: fontInter, Style: fontstyle.Bold,
				Size: 6.5, Color: colorMuted,
				Top: 2, Left: 3,
			}),
			code.NewBar(p.ClaveAcceso, props.Barcode{
				Center:  true,
				Percent: 90,
				Type:    barcode.Code128,
				Proportion: props.Proportion{
					Width: 280, Height: 36,
				},
			}),
			text.New(p.ClaveAcceso, props.Text{
				Family: fontMono, Size: 6.5,
				Color: colorInk, Align: align.Center,
				Top: 23, Left: 6, Right: 6,
			}),
		).WithStyle(cellStyle),
		col.New(3).Add(
			// Labels stacked at the top of the cell.
			text.New("VERIFICA EN", props.Text{
				Family: fontInter, Style: fontstyle.Bold,
				Size: 6, Color: colorMuted,
				Align: align.Center, Top: 1.5,
			}),
			text.New("sri.gob.ec", props.Text{
				Family: fontMono, Style: fontstyle.Bold,
				Size: 7, Color: colorInk,
				Align: align.Center, Top: 4.5,
			}),
			// QR pushed below the labels via Rect.Top.
			code.NewQr(qrPayload(p.ClaveAcceso), props.Rect{
				Top: 8, Percent: 65, Center: true,
			}),
		).WithStyle(cellStyle),
	)
}

// qrPayload encodes the SRI public verification portal URL with the clave de
// acceso. The portal does not currently auto-fill the field, but it lands the
// reader on the SRI's own page, not on the issuer's.
func qrPayload(claveAcceso string) string {
	return "https://srienlinea.sri.gob.ec/comprobantes-electronicos-internet/publico/validezComprobantes.jsf?clave=" + claveAcceso
}

// ── Additional info pills ───────────────────────────────────────────────────

// infoRowHeight returns the mm height needed for a pill row so the longest
// value fits without clipping. Each pill is 4/12 cols = 62mm; with 3+2mm
// horizontal padding that leaves ~57mm. At 7.5pt mono (~1.6mm/char) that's
// ≈30 chars/line conservative. Value text starts at top=4.2mm.
func infoRowHeight(items []CampoAdicional) float64 {
	const charsPerLine = 30
	maxLines := 1
	for _, c := range items {
		n := (len([]rune(c.Valor)) + charsPerLine - 1) / charsPerLine
		if n > maxLines {
			maxLines = n
		}
	}
	h := 4.2 + float64(maxLines)*3.0 + 1.5
	if h < 9.0 {
		return 9.0
	}
	return h
}

func (r renderer) renderAdditionalInfo(m core.Maroto, p Documento) {
	m.AddRow(5,
		text.NewCol(12, "INFORMACIÓN ADICIONAL", props.Text{
			Family: fontInter, Style: fontstyle.Bold,
			Size: 6.5, Color: colorMuted, Top: 1, Left: 1,
		}),
	)

	pillStyle := &props.Cell{
		BackgroundColor: colorRedSoft,
		BorderColor:     colorBorder,
		BorderType:      border.Full,
		BorderThickness: 0.15,
	}

	// Render up to 6 pills, 3 per row, compact.
	infos := p.InfoAdicional
	if len(infos) > 6 {
		infos = infos[:6]
	}
	for i := 0; i < len(infos); i += 3 {
		end := i + 3
		if end > len(infos) {
			end = len(infos)
		}
		cols := make([]core.Col, 0, 3)
		for _, c := range infos[i:end] {
			label := c.Nombre
			value := c.Valor
			cols = append(cols, col.New(4).Add(
				text.New(label+":", props.Text{
					Family: fontInter, Style: fontstyle.Bold,
					Size: 6.5, Color: colorMuted,
					Top: 1.5, Left: 3,
				}),
				text.New(value, props.Text{
					Family: fontMono, Size: 7.5,
					Color: colorInk,
					Top:   4.2, Left: 3, Right: 2,
				}),
			).WithStyle(pillStyle))
		}
		// Pad to 12-grid.
		for len(cols) < 3 {
			cols = append(cols, col.New(4))
		}
		m.AddRow(infoRowHeight(infos[i:end]), cols[0], cols[1], cols[2])
		m.AddRow(1) // gap
	}
}

// ── Footer ──────────────────────────────────────────────────────────────────

func (r renderer) renderFooter(m core.Maroto) {
	m.AddRows(line.NewRow(1.5, props.Line{
		Color:       colorRed,
		Thickness:   0.4,
		SizePercent: 100,
	}))
	m.AddRow(5,
		text.NewCol(12, "Este documento es la Representación Impresa de un Comprobante Electrónico autorizado por el SRI. No requiere firma ni sello.",
			props.Text{
				Family: fontInter, Size: 6.5,
				Color: colorMuted, Align: align.Center, Top: 1.5,
			}),
	)
}
