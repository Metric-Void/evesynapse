package ideas

import (
	"reflect"
	"strings"
	"testing"
)

// The golden fixture: one data set as a legacy answer (the model
// transcribed the figures), as a new answer (the model references
// rows and judges), and the rows as sent. Composing the new answer
// must render EXACTLY the legacy lines, page and brief forms alike.
var goldenRows = []Row{
	{N: 1, Item: "Tritanium", Station: "Jita IV - Moon 4 - Caldari Navy Assembly Plant", Buy: "4.00", Sell: "10.00", Spread: "150.0%", Sold: "20", Profit: "120.00"},
	{N: 2, Item: "Pyerite", Station: "Amarr VIII - Oris - Emperor Family Academy", Buy: "90.10", Sell: "100.40", Spread: "11.4%", Sold: "2,000", Profit: "20,600.00"},
}

const goldenLegacy = "### Station Flips\n" +
	"*Fast movers at the hub.*\n" +
	"* **Tritanium** · Jita IV - Moon 4 - Caldari Navy Assembly Plant · Best buy 4.00 · Best sell 10.00 · Spread 150.0% · 20 sold per day · Estimated daily profit 120.00 — deep volume at the hub\n" +
	"* **Pyerite** · Amarr VIII - Oris - Emperor Family Academy · Best buy 90.10 · Best sell 100.40 · Spread 11.4% · 2,000 sold per day · Estimated daily profit 20,600.00 — steady margin, calm route\n"

const goldenModern = "### Station Flips\n" +
	"*Fast movers at the hub.*\n" +
	"* **Tritanium** (#1) — deep volume at the hub\n" +
	"* **Pyerite** (#2) — steady margin, calm route\n"

func TestGoldenNewAnswerComposesToLegacyLines(t *testing.T) {
	legacy := Parse(goldenLegacy, nil)
	modern := Parse(goldenModern, goldenRows)
	if len(legacy) != 1 || len(modern) != 1 {
		t.Fatalf("groups: legacy %d, modern %d", len(legacy), len(modern))
	}
	if !reflect.DeepEqual(modern[0].Ideas, legacy[0].Ideas) {
		t.Errorf("composed ideas differ from the legacy lines:\nmodern %q\nlegacy %q", modern[0].Ideas, legacy[0].Ideas)
	}
	if !reflect.DeepEqual(modern[0].Briefs, legacy[0].Briefs) {
		t.Errorf("composed briefs differ from the legacy briefs:\nmodern %q\nlegacy %q", modern[0].Briefs, legacy[0].Briefs)
	}
	for _, idea := range modern[0].Ideas {
		if strings.Contains(string(idea), "(#") {
			t.Errorf("a row reference leaked into the rendered line: %q", idea)
		}
	}
}

// The displayed item name comes from the ROW, not the model's text:
// a transcription slip in the name cannot reach the page.
func TestParseTakesItemNameFromTheRow(t *testing.T) {
	groups := Parse("### Flips\n* **Trit** (#1) — deep volume\n", goldenRows)
	if len(groups) != 1 || len(groups[0].Ideas) != 1 {
		t.Fatalf("groups: %+v", groups)
	}
	got := string(groups[0].Ideas[0])
	if !strings.Contains(got, "<strong>Tritanium</strong>") || strings.Contains(got, "Trit<") {
		t.Errorf("the row's item name did not win: %q", got)
	}
}

// Each fallback keeps the line: the model's own item and reason,
// with no figure segment and no reference.
func TestParseReferenceFallbacks(t *testing.T) {
	for name, line := range map[string]string{
		"missing reference":     "* **Pyerite** — plain reason",
		"out of range":          "* **Pyerite** (#99) — far reason",
		"unparseable reference": "* **Pyerite** (#x) — odd reason",
	} {
		groups := Parse("### Flips\n"+line+"\n", goldenRows)
		if len(groups) != 1 || len(groups[0].Ideas) != 1 {
			t.Fatalf("%s: groups %+v", name, groups)
		}
		got := string(groups[0].Ideas[0])
		if strings.Contains(got, "Best buy") || strings.Contains(got, "(#") {
			t.Errorf("%s: fallback line carries figures or a reference: %q", name, got)
		}
		if !strings.Contains(got, "<strong>Pyerite</strong>") || !strings.Contains(got, "reason") {
			t.Errorf("%s: fallback lost the item or the reason: %q", name, got)
		}
	}
}

// A stored answer with no row set (every answer written before rows
// were stored) parses verbatim, exactly as today.
func TestParseLegacyBodyWithoutRows(t *testing.T) {
	groups := Parse(goldenLegacy, nil)
	if len(groups) != 1 || len(groups[0].Ideas) != 2 {
		t.Fatalf("groups: %+v", groups)
	}
	if !strings.Contains(string(groups[0].Ideas[0]), "Best buy 4.00") {
		t.Errorf("a legacy line did not render verbatim: %q", groups[0].Ideas[0])
	}
	if got := DecodeRows(""); got != nil {
		t.Errorf("an empty stored row set decoded to %v, want nil", got)
	}
	if got := DecodeRows("{not json"); got != nil {
		t.Errorf("a damaged stored row set decoded to %v, want nil", got)
	}
	raw, err := EncodeRows(goldenRows)
	if err != nil || !reflect.DeepEqual(DecodeRows(raw), goldenRows) {
		t.Errorf("the row set did not round-trip: %v (%q)", err, raw)
	}
}

func TestParseCanonicalStrategiesAndCards(t *testing.T) {
	rows := []Row{
		{
			N: 1, TypeID: 34, Item: "Tritanium", Station: "Jita IV - Moon 4",
			Buy: "4.00", Sell: "10.00", Spread: "150.0%", Sold: "20", Profit: "120.00",
			Turnover: "4.2B", Orders: "14B / 9S", Heat: "quiet", SupplyDays: "0.8d",
			VolSurge: "1.6x", Volatility: "5.2%", HubArb: "Amarr +14.2%",
			Value: "7.50", Value7: "+3.2%", True: "11.50", ContractGap: "+15.0%",
			Trend: "+4.1%", VsValue: "-1.2%", Signal: "Supported",
		},
		{
			N: 2, TypeID: 35, Item: "Pyerite", Station: "Jita IV - Moon 4",
			Buy: "90.10", Sell: "100.40", Spread: "11.4%", Sold: "2,000", Profit: "20,600.00",
			Turnover: "200M", Orders: "8B / 6S", Heat: "3/12h", SupplyDays: "2.5d",
		},
	}
	// Out-of-order headings with numbering and "and" wording normalize to
	// CanonicalStrategies order with fixed accents.
	body := "### 5. Regional Arbitrage\n" +
		"*Haul to higher-priced hubs.*\n" +
		"* **Tritanium** (#1) - strong post-fee spread into Amarr with steady daily demand.\n\n" +
		"### 1. Station Trading\n" +
		"*Liquid hub spreads with manageable undercut heat.*\n" +
		"* **Pyerite** (#2) - calm order book and clean daily turnover.\n\n" +
		"### Margin and Niche Flips\n" +
		"*Wider spreads on quieter books.*\n" +
		"* **Tritanium** (#1) - wide margin with low competition.\n"

	groups := Parse(body, rows)
	if len(groups) != 3 {
		t.Fatalf("groups = %d, want 3", len(groups))
	}
	wantTitles := []string{"Station Trading", "Margin &amp; Niche Flips", "Regional Arbitrage"}
	wantAccents := []int{1, 2, 5}
	for i, want := range wantTitles {
		if string(groups[i].Title) != want {
			t.Errorf("group %d title = %q, want %q", i, groups[i].Title, want)
		}
		if groups[i].Accent != wantAccents[i] {
			t.Errorf("group %d accent = %d, want %d", i, groups[i].Accent, wantAccents[i])
		}
		if !groups[i].HasCards || len(groups[i].Cards) != 1 {
			t.Fatalf("group %d cards = %+v, want 1 row-backed card", i, groups[i].Cards)
		}
	}
	c := groups[2].Cards[0]
	if !c.HasRow || c.Rank != 1 || c.TypeID != 34 || c.HubArb != "Amarr +14.2%" || c.Orders != "14B / 9S" || c.SignalClass() != "Supported" {
		t.Errorf("unexpected card fields: %+v", c)
	}
	if strings.Contains(string(c.Reason), "(#") || !strings.Contains(string(c.Reason), "Amarr") {
		t.Errorf("unexpected card reason: %q", c.Reason)
	}
}
