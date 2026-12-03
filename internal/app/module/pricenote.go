package module

import (
	"fmt"
	"html/template"
)

// PriceNoted renders a price figure with its price note: the engine's
// words on why the price is what it is (pricing.ValueNote, BookNote and
// the walk notes that ride with them), never text a page writes. The note
// costs the cell one small glyph after the figure; hover or focus opens
// it in the one price hover layer (.spark-hover / .spark-pop, app.js),
// under the sparkline when card holds one. With JS off the note rides
// as the title, and screen readers read it inline. An empty note and an
// empty card leave the figure bare. Every page shows price notes through
// this one helper (Nate 2026-12-03); FRONTEND.md "Price hovers".
func PriceNoted(fig any, card template.HTML, note string) template.HTML {
	inner := figureHTML(fig)
	if note == "" {
		if card == "" {
			return inner
		}
		return `<span class="spark-hover" tabindex="0">` + inner + `<span class="spark-pop">` + card + `</span></span>`
	}
	esc := template.HTML(template.HTMLEscapeString(note))
	return `<span class="spark-hover price-noted" tabindex="0" title="` + esc + `">` + inner +
		`<sup class="price-note" aria-hidden="true">*</sup><span class="visually-hidden"> (` + esc + `)</span>` +
		`<span class="spark-pop">` + card + `<span class="spark-note">` + esc + `</span></span></span>`
}

func figureHTML(fig any) template.HTML {
	switch f := fig.(type) {
	case template.HTML:
		return f
	case string:
		return template.HTML(template.HTMLEscapeString(f))
	default:
		return template.HTML(template.HTMLEscapeString(fmt.Sprint(f)))
	}
}
