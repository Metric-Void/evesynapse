// Package ideas is the stored trade-ideas answer: the model's
// markdown-shaped text parsed into strategy groups (with the model's
// text escaped, never markup), and the readers that load it from the
// database. The Trade Ideas module (internal/app/tradeideas) writes the
// answer and renders its page; core's home widget reads the same stored
// answer through this package, so neither depends on the other.
package ideas

import (
	"context"
	"fmt"
	json "github.com/goccy/go-json"
	"html/template"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// Row is one scanner row of the CSV a trade-ideas answer was written
// from, exactly as it was sent to the model: the 1-based row number
// the model's "(#n)" references name, and the pre-formatted figure
// strings (never re-derived numbers). The answer stores its rows
// beside its body (trade_ideas.rows), and Parse composes each idea's
// figure segment from them, so the model never transcribes, and
// never slips on, the figures it used to copy out of the CSV.
// CanonicalStrategies lists the fixed EVE Online trade strategies
// Trade Ideas organizes opportunities into. Strategy headings matching
// one of these titles normalize to its canonical label, order, and
// accent slot; legacy answers with other headings still render verbatim.
var CanonicalStrategies = []string{
	"Station Trading",
	"Margin & Niche Flips",
	"Supply Gaps & Thin Books",
	"Undervalued & Pullbacks",
	"Regional Arbitrage",
	"Momentum & Breakouts",
}

type Row struct {
	N       int    `json:"n"`
	TypeID  int64  `json:"type_id,omitempty"`
	Item    string `json:"item"`
	Station string `json:"station"`
	Buy     string `json:"buy"`
	Sell    string `json:"sell"`
	Spread  string `json:"spread"` // as sent, with its "%" (e.g. "12.3%")
	Sold    string `json:"sold"`   // sold per day, as sent
	Profit  string `json:"profit"` // estimated daily profit, as sent
	// Order-book depth, liquidity, volatility, and cross-market anchors;
	// empty on rows stored before these columns were sent.
	Turnover    string `json:"turnover,omitempty"`     // 7-day daily ISK traded (compact, e.g. "4.2B")
	Orders      string `json:"orders,omitempty"`       // station order counts (e.g. "14B / 9S")
	Heat        string `json:"heat,omitempty"`         // 12h undercut beats at station (e.g. "4/12h" or "quiet")
	SupplyDays  string `json:"supply_days,omitempty"`  // station sell volume / daily volume (e.g. "0.8d")
	VolSurge    string `json:"vol_surge,omitempty"`    // 7d vs 30d daily volume ratio (e.g. "1.8x")
	Volatility  string `json:"volatility,omitempty"`   // 30-day price volatility % (e.g. "6.4%")
	HubArb      string `json:"hub_arb,omitempty"`      // best net inter-hub arb (e.g. "Amarr +14.2%")
	ContractGap string `json:"contract_gap,omitempty"` // contract true value vs station best sell (e.g. "+18.4%")
	// Momentum against the value anchor (markethistory.ReadValueTrend),
	// as sent; empty on rows stored before they were sent.
	Value   string `json:"value,omitempty"`      // estimated value, ISK
	Value7  string `json:"value_7d,omitempty"`   // the estimated value's 7-day move, with its "%"
	True    string `json:"true_value,omitempty"` // the stored true value (contract evidence), ISK; empty with none, never zero
	Trend   string `json:"trend,omitempty"`      // VWAP (7d) against VWAP (30d), with its "%"
	VsValue string `json:"vs_value,omitempty"`   // the estimated value against VWAP (7d), with its "%"
	Signal  string `json:"signal,omitempty"`     // Supported, Stretched, Pullback, Discount, Rebound, Falling or Range
}

// DecodeRows reads a stored row set. Anything unusable (an answer
// written before rows were stored, a damaged value) reads as no
// rows, and the body renders verbatim, as it always has.
func DecodeRows(raw string) []Row {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var rows []Row
	if err := json.Unmarshal([]byte(raw), &rows); err != nil || len(rows) == 0 {
		return nil
	}
	return rows
}

// EncodeRows renders a row set for storage beside an answer's body.
func EncodeRows(rows []Row) (string, error) {
	b, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// The two models that can answer, as stored with each answer.
const (
	// GemmaModel is Cloudflare Workers AI's Gemma.
	GemmaModel = "@cf/google/gemma-4-26b-a4b-it"
	// MuseModel is Meta's Muse Wonder.
	MuseModel = "muse-wonder-1.0"
	// GeminiModel is Google's Gemini 4 Hydrogen, the default Gemini
	// model (GEMINI_MODEL picks another).
	GeminiModel = "gemini-4-hydrogen"
)

// ModelLabel names the model behind a stored answer for the page and
// module footers.
func ModelLabel(model string) string {
	if strings.HasPrefix(model, "muse-") {
		return "Muse Wonder"
	}
	if rest, ok := strings.CutPrefix(model, "gemini-"); ok {
		// Named from the ID: gemini-4-neon is "Gemini 4 Neon".
		label := "Gemini"
		for _, word := range strings.Split(rest, "-") {
			if word != "" {
				label += " " + strings.ToUpper(word[:1]) + word[1:]
			}
		}
		return label
	}
	return "Gemma"
}

// Stored reads the page's saved answer (row 2), falling back to the
// module's own short answer (row 1) until the first page answer
// lands. The home module displays a smaller amount of the page's
// answer and never asks itself. Rendered reads only, one bounded row,
// no fetches. configured says whether a model is set up, for the
// empty state's wording.
func Stored(ctx context.Context, q *db.Queries, configured bool) *Widget {
	w := &Widget{Configured: configured}
	// The page's row and the module's row are different types, so
	// carry the shared fields out instead of the row itself.
	var body, rows string
	var asOf time.Time
	var model string
	if page, err := q.GetTradeIdeasPage(ctx); err == nil && strings.TrimSpace(page.Body) != "" {
		body, rows, asOf, model = page.Body, page.Rows.String, page.AsOf, page.Model
	} else if mod, err := q.GetTradeIdeas(ctx); err == nil && strings.TrimSpace(mod.Body) != "" {
		body, rows, asOf, model = mod.Body, mod.Rows.String, mod.AsOf, mod.Model
	} else {
		return w
	}
	w.Groups = Parse(body, DecodeRows(rows))
	w.HasIdeas = len(w.Groups) > 0
	w.AsOf = asOf.UTC().Format("Jan 2, 3:04 PM")
	w.Model = ModelLabel(model)
	return w
}

// StoredPage reads the page's own, longer answer, falling back to the
// module's until the first one lands.
func StoredPage(ctx context.Context, q *db.Queries, configured bool) *Widget {
	row, err := q.GetTradeIdeasPage(ctx)
	if err != nil || strings.TrimSpace(row.Body) == "" {
		return Stored(ctx, q, configured)
	}
	w := &Widget{Configured: configured, Detailed: true}
	w.Groups = Parse(row.Body, DecodeRows(row.Rows.String))
	w.HasIdeas = len(w.Groups) > 0
	w.AsOf = row.AsOf.UTC().Format("Jan 2, 3:04 PM")
	w.Model = ModelLabel(row.Model)
	return w
}

// Widget is the stored answer for the page and the home
// module: the ideas grouped by strategy, with their age. The model's
// text is escaped first and only strong survives as markup
// (Inline): the model's text is data, never markup.
type Widget struct {
	Groups     []Group
	AsOf       string // "Jan 2, 3:04 PM", empty until an answer lands
	HasIdeas   bool
	Model      string // the model that answered, for the footer ("Gemini 4 Hydrogen", "Muse Wonder", "Gemma")
	Configured bool   // a model is configured (Meta key or Cloudflare credentials)
	Detailed   bool   // the page's own answer: each idea carries its figures
}

// Card is one structured trade idea for the Trade Ideas page: the
// referenced row's verified market figures plus the analyst's one-line
// judgment. When HasRow is false, the page renders Reason as fallback.
type Card struct {
	Rank        int
	TypeID      int64
	Item        string
	Station     string
	Buy         string
	Sell        string
	Spread      string
	Sold        string
	Profit      string
	Turnover    string
	Orders      string
	Heat        string
	SupplyDays  string
	VolSurge    string
	Volatility  string
	HubArb      string
	Value       string
	Value7      string
	True        string
	ContractGap string
	Trend       string
	VsValue     string
	Signal      string
	Reason      template.HTML
	HasRow      bool
}

// SignalClass returns the safe CSS class suffix for Card.Signal, or
// empty when Signal is not one of the known value-trend labels.
func (c Card) SignalClass() string {
	switch c.Signal {
	case "Supported", "Stretched", "Pullback", "Discount", "Rebound", "Falling", "Range":
		return c.Signal
	default:
		return ""
	}
}

// Group is one strategy: a tab on the page and the module.
type Group struct {
	ID     string // "ti-1", ...: the tab's panel id, unique on a page
	Accent int    // 1-6, fixed per canonical strategy or rotating by place
	Title  template.HTML
	Desc   template.HTML   // the one-line description, if any
	Ideas  []template.HTML // one bullet each, best first
	// Briefs parallel Ideas: the item and its first short detail, for
	// the home module at its resting size (a verbose model's full
	// line is too much there; More and the page show Ideas).
	Briefs   []template.HTML
	Cards    []Card          // structured cards parallel to Ideas when rows exist
	HasCards bool            // true when at least one card resolved against a stored row
	Notes    []template.HTML // plain lines under the heading
}

// More is how many ideas a list capped at n leaves out.
func (g Group) More(n int) int {
	if len(g.Ideas) <= n {
		return 0
	}
	return len(g.Ideas) - n
}

// maxOutLines caps one render's source lines: the
// stored answer is already capped, this is the belt beside it. The
// page's answer runs to some 130 lines (six strategies of twenty).
const maxOutLines = 400

// Parse reads the stored markdown-shaped answer (###
// headers, * bullets, **bold**, *italic* lines) into one group per
// strategy. An idea in the current answer shape,
// "* **Item** (#n), reason", is composed at parse time: the
// "(#n)" reference (never rendered) names a row of the answer's
// stored row set, and the displayed line takes its item name and
// figure segment from that row, in the exact format the model used
// to transcribe. A body with no row set (every answer written
// before rows were stored) renders verbatim, as it always has.
// Text is HTML-escaped before any marker becomes an
// element, so model text can never inject markup; leftover
// asterisks are marker noise (EVE item names contain none) and are
// dropped. Lines before the first header, or an answer with no
// headers at all, land in a group titled "Ideas"; a group with
// nothing in it is dropped.
func Parse(body string, rows []Row) []Group {
	rowByN := make(map[int]Row, len(rows))
	for _, r := range rows {
		rowByN[r.N] = r
	}
	type parsedGroup struct {
		group    Group
		canonIdx int // 0..len(CanonicalStrategies)-1, or -1 for non-canonical
	}
	var groups []parsedGroup
	canonSlot := make(map[int]int, len(CanonicalStrategies))
	cur := -1
	ensure := func() {
		if cur < 0 {
			groups = append(groups, parsedGroup{group: Group{Title: "Ideas"}, canonIdx: -1})
			cur = len(groups) - 1
		}
	}
	used := 0
	for raw := range strings.SplitSeq(body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if used >= maxOutLines {
			break
		}
		used++
		switch content, isList := stripMarker(line); {
		case strings.HasPrefix(line, "#"):
			rawTitle := strings.TrimSpace(strings.TrimLeft(line, "#"))
			if rawTitle == "" {
				continue
			}
			if canon, idx, ok := canonicalStrategy(rawTitle); ok {
				if existing, seen := canonSlot[idx]; seen {
					cur = existing
					continue
				}
				groups = append(groups, parsedGroup{
					group:    Group{Title: Inline(canon)},
					canonIdx: idx,
				})
				cur = len(groups) - 1
				canonSlot[idx] = cur
				continue
			}
			title := stripStrong(Inline(rawTitle))
			if title == "" {
				continue
			}
			groups = append(groups, parsedGroup{group: Group{Title: title}, canonIdx: -1})
			cur = len(groups) - 1
		case isList:
			composed, card := composeIdeaCard(content, rowByN)
			if item := Inline(composed); item != "" {
				ensure()
				g := &groups[cur].group
				g.Ideas = append(g.Ideas, item)
				g.Briefs = append(g.Briefs, Inline(brief(composed)))
				if card.HasRow {
					g.HasCards = true
				}
				g.Cards = append(g.Cards, card)
			}
		case len(line) > 2 && strings.HasPrefix(line, "*") && strings.HasSuffix(line, "*"):
			if desc := Inline(strings.Trim(line, "*")); desc != "" {
				ensure()
				if groups[cur].group.Desc == "" {
					groups[cur].group.Desc = desc
				} else {
					groups[cur].group.Notes = append(groups[cur].group.Notes, desc)
				}
			}
		default:
			if para := Inline(line); para != "" {
				ensure()
				groups[cur].group.Notes = append(groups[cur].group.Notes, para)
			}
		}
	}
	// Order canonical strategies in their fixed CanonicalStrategies order,
	// then any non-canonical (legacy) groups in their original order.
	ordered := make([]parsedGroup, 0, len(groups))
	for idx := range CanonicalStrategies {
		if pos, ok := canonSlot[idx]; ok {
			ordered = append(ordered, groups[pos])
		}
	}
	for _, pg := range groups {
		if pg.canonIdx < 0 {
			ordered = append(ordered, pg)
		}
	}
	out := make([]Group, 0, len(ordered))
	for _, pg := range ordered {
		g := pg.group
		if len(g.Ideas) == 0 && len(g.Notes) == 0 {
			continue
		}
		for i := range g.Cards {
			g.Cards[i].Rank = i + 1
		}
		g.ID = fmt.Sprintf("ti-%d", len(out)+1)
		if pg.canonIdx >= 0 {
			g.Accent = pg.canonIdx%6 + 1
		} else {
			g.Accent = len(out)%6 + 1
		}
		out = append(out, g)
	}
	return out
}

// canonicalStrategy normalizes a markdown heading against
// CanonicalStrategies (case-insensitive, stripping bold markers,
// leading numbering, and "&" vs "and" wording differences).
func canonicalStrategy(raw string) (string, int, bool) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "*", ""))
	// Strip optional leading numbering like "1. " or "1) ".
	if i := strings.IndexAny(s, ".)"); i > 0 && i < 4 {
		digits := true
		for j := range i {
			if s[j] < '0' || s[j] > '9' {
				digits = false
				break
			}
		}
		if digits {
			s = strings.TrimSpace(s[i+1:])
		}
	}
	s = strings.TrimRight(s, ".:-")
	norm := normalizeStrategyKey(s)
	for i, c := range CanonicalStrategies {
		if norm == normalizeStrategyKey(c) {
			return c, i, true
		}
	}
	return "", -1, false
}

func normalizeStrategyKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " & ", " and ")
	s = strings.ReplaceAll(s, "&", " and ")
	return strings.Join(strings.Fields(s), " ")
}

// composeIdeaCard resolves one idea bullet against the answer's stored
// row set, returning both the legacy single-line string (for home
// widgets and backward-compatible rendering) and a structured Card for
// the Trade Ideas page.
func composeIdeaCard(content string, rowByN map[int]Row) (string, Card) {
	if len(rowByN) == 0 {
		return content, Card{Reason: Inline(content)}
	}
	n, valid, cleaned, present := splitRowRef(content)
	if !present {
		return content, Card{Reason: Inline(content)}
	}
	head, reason := splitItemReason(cleaned)
	if valid {
		if r, ok := rowByN[n]; ok {
			line := "**" + r.Item + "** · " + r.Station +
				" · Best buy " + r.Buy +
				" · Best sell " + r.Sell +
				" · Spread " + r.Spread +
				" · " + r.Sold + " sold per day" +
				" · Estimated daily profit " + r.Profit
			if r.Value != "" {
				line += " · Estimated value " + r.Value
				if r.Value7 != "" {
					line += " (7d " + r.Value7 + ")"
				}
			}
			if r.True != "" {
				line += " · True value " + r.True
			}
			if r.Signal != "" {
				line += " · Trend vs value " + r.Signal + " (VWAP 7d vs 30d " + r.Trend + ", value vs VWAP 7d " + r.VsValue + ")"
			}
			if reason != "" {
				line += " — " + reason
			}
			card := Card{
				TypeID:      r.TypeID,
				Item:        r.Item,
				Station:     r.Station,
				Buy:         r.Buy,
				Sell:        r.Sell,
				Spread:      r.Spread,
				Sold:        r.Sold,
				Profit:      r.Profit,
				Turnover:    r.Turnover,
				Orders:      r.Orders,
				Heat:        r.Heat,
				SupplyDays:  r.SupplyDays,
				VolSurge:    r.VolSurge,
				Volatility:  r.Volatility,
				HubArb:      r.HubArb,
				Value:       r.Value,
				Value7:      r.Value7,
				True:        r.True,
				ContractGap: r.ContractGap,
				Trend:       r.Trend,
				VsValue:     r.VsValue,
				Signal:      r.Signal,
				Reason:      Inline(reason),
				HasRow:      true,
			}
			return line, card
		}
	}
	// The reference named nothing: the model's item and reason,
	// with no figure segment and no reference.
	if reason == "" {
		return head, Card{Reason: Inline(head)}
	}
	return head + " — " + reason, Card{Item: strings.TrimSpace(strings.ReplaceAll(head, "*", "")), Reason: Inline(reason)}
}

// splitRowRef removes a "(#n)" reference from a bullet and reports
// what it held. present is true when a "(#...)" token was there at
// all; valid only when it was a plain row number.
func splitRowRef(content string) (n int, valid bool, cleaned string, present bool) {
	open := strings.Index(content, "(#")
	if open < 0 {
		return 0, false, content, false
	}
	end := strings.Index(content[open:], ")")
	if end < 0 {
		return 0, false, content, false
	}
	end += open
	inner := content[open+2 : end]
	cleaned = strings.TrimSpace(strings.ReplaceAll(content[:open]+" "+content[end+1:], "  ", " "))
	if v, err := strconv.Atoi(inner); err == nil && inner != "" {
		return v, true, cleaned, true
	}
	return 0, false, cleaned, true
}

// splitItemReason splits a bullet's head (the bold item, usually)
// from its reason at the first dash separator.
func splitItemReason(s string) (head, reason string) {
	for _, sep := range []string{" — ", " – ", " - "} {
		if before, after, ok := strings.Cut(s, sep); ok {
			return strings.TrimSpace(before), strings.TrimSpace(after)
		}
	}
	return strings.TrimSpace(s), ""
}

// briefMax caps a brief's detail, in runes.
const briefMax = 44

// brief shortens one idea line (markdown) for the compact
// module: the bolded item, then the first clause of what follows it
// (up to the first " · ", ", ", "; " or ". "), cut at a word near
// briefMax with an ellipsis. A line with no bold item keeps
// its own first clause.
func brief(line string) string {
	head, rest := "", line
	if strings.HasPrefix(line, "**") {
		if end := strings.Index(line[2:], "**"); end >= 0 {
			head = line[:end+4]
			rest = line[end+4:]
		}
	}
	rest = strings.TrimLeft(rest, " :·—–-,")
	for _, sep := range []string{" · ", " — ", " – ", "; ", ". "} {
		if i := strings.Index(rest, sep); i >= 0 {
			rest = rest[:i]
		}
	}
	rest = strings.TrimSpace(rest)
	if r := []rune(rest); len(r) > briefMax {
		cut := string(r[:briefMax])
		if sp := strings.LastIndex(cut, " "); sp > briefMax/2 {
			cut = cut[:sp]
		}
		rest = strings.TrimRight(cut, " ,;:") + "…"
	}
	switch {
	case head == "":
		return rest
	case rest == "":
		return head
	}
	return head + " — " + rest
}

// stripStrong drops strong tags from a heading the model bolded:
// a tab label is plain text.
func stripStrong(h template.HTML) template.HTML {
	return template.HTML(strings.NewReplacer("<strong>", "", "</strong>", "").Replace(string(h)))
}

// stripMarker removes one leading bullet marker ("* ",
// "- ", "N. ") and reports whether the line is a list item.
func stripMarker(line string) (string, bool) {
	if strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "- ") {
		return strings.TrimSpace(line[2:]), true
	}
	if dot := strings.Index(line, ". "); dot > 0 && dot < 5 {
		numbered := true
		for i := range dot {
			if line[i] < '0' || line[i] > '9' {
				numbered = false
				break
			}
		}
		if numbered {
			return strings.TrimSpace(line[dot+2:]), true
		}
	}
	return line, false
}

// Inline escapes text, turns **pairs** into strong,
// and drops leftover asterisks.
func Inline(text string) template.HTML {
	esc := template.HTMLEscapeString(text)
	var out strings.Builder
	for {
		a := strings.Index(esc, "**")
		if a < 0 {
			break
		}
		b := strings.Index(esc[a+2:], "**")
		if b < 0 {
			break
		}
		b += a + 2
		out.WriteString(esc[:a])
		out.WriteString("<strong>" + esc[a+2:b] + "</strong>")
		esc = esc[b+2:]
	}
	out.WriteString(esc)
	return template.HTML(strings.ReplaceAll(out.String(), "*", ""))
}
