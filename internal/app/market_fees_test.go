package app

import (
	"bytes"
	"html/template"
	"math"
	"strings"
	"testing"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/tradefees"
)

func TestBestProfileRatesAvoidsPhantomHybrid(t *testing.T) {
	jitaOwner := stationOwner{corpID: 1000035, factionID: 500001, known: true}
	// Char A: max skills, zero standing -> broker 1.5%, tax 3.375% (round-trip 6.375%).
	charA := charFeeProfile{
		id:              101,
		name:            "Skill Trader",
		brokerRelations: 5,
		accounting:      5,
		standings:       map[standingKey]float64{},
	}
	// Char B: level 0 skills, 10.0 corp + 10.0 faction standing -> broker 2.5%, tax 7.5% (round-trip 12.5%).
	charB := charFeeProfile{
		id:              102,
		name:            "Standing Alt",
		brokerRelations: 0,
		accounting:      0,
		standings: map[standingKey]float64{
			{fromType: "corporation", fromID: 1000035}: 10.0,
			{fromType: "faction", fromID: 500001}:      10.0,
		},
	}

	broker, tax := bestProfileRates([]charFeeProfile{charA, charB}, jitaOwner, true)
	wantBroker := tradefees.BrokerFeeRate(5, 0, 0) // 1.5%, NOT phantom 1.0%
	wantTax := tradefees.SalesTaxRate(5)           // 3.375%
	if math.Abs(broker-wantBroker) > 1e-9 || math.Abs(tax-wantTax) > 1e-9 {
		t.Fatalf("bestProfileRates = (broker=%.5f, tax=%.5f), want real Char A (%.5f, %.5f)", broker, tax, wantBroker, wantTax)
	}
}

func TestBestProfileRatesPicksBestRealCharacterPerStation(t *testing.T) {
	jitaOwner := stationOwner{corpID: 1000035, factionID: 500001, known: true}
	amarrOwner := stationOwner{corpID: 1000084, factionID: 500003, known: true}

	caldariAlt := charFeeProfile{
		id: 201, name: "Jita Pilot", brokerRelations: 5, accounting: 5,
		standings: map[standingKey]float64{
			{fromType: "corporation", fromID: 1000035}: 10.0,
			{fromType: "faction", fromID: 500001}:      10.0,
		},
	}
	amarrAlt := charFeeProfile{
		id: 202, name: "Amarr Pilot", brokerRelations: 5, accounting: 5,
		standings: map[standingKey]float64{
			{fromType: "corporation", fromID: 1000084}: 10.0,
			{fromType: "faction", fromID: 500003}:      10.0,
		},
	}

	// Each hub picks the character with real standing at that station (1.0% broker).
	jb, _ := bestProfileRates([]charFeeProfile{caldariAlt, amarrAlt}, jitaOwner, true)
	ab, _ := bestProfileRates([]charFeeProfile{caldariAlt, amarrAlt}, amarrOwner, true)
	if math.Abs(jb-0.01) > 1e-9 || math.Abs(ab-0.01) > 1e-9 {
		t.Fatalf("per-station best broker = (jita=%.5f, amarr=%.5f), want (0.01, 0.01)", jb, ab)
	}

	// Location-agnostic (useStanding=false) ignores standings and uses skills only (1.5% broker).
	nb, nt := bestProfileRates([]charFeeProfile{caldariAlt, amarrAlt}, jitaOwner, false)
	if math.Abs(nb-0.015) > 1e-9 || math.Abs(nt-tradefees.SalesTaxRate(5)) > 1e-9 {
		t.Fatalf("no-station rates = (%.5f, %.5f), want (0.015, %.5f)", nb, nt, tradefees.SalesTaxRate(5))
	}
}

func TestTradeFeeSelectionAndTemplateRendering(t *testing.T) {
	chars := []db.Character{
		{CharacterID: 11, Name: "Active Pilot"},
		{CharacterID: 22, Name: "Jita Alt"},
	}

	// Default (empty scope) selects active character only.
	selDef := parseTradeFeeSelection("", 11, chars)
	if selDef.mode != "active" || selDef.param() != "" || !selDef.scope.has(11) || selDef.scope.has(22) {
		t.Fatalf("default selection = %+v, want active char 11 only", selDef)
	}

	// "best" selects all characters for per-station best evaluation.
	selBest := parseTradeFeeSelection("best", 11, chars)
	if selBest.mode != "best" || selBest.param() != "best" || !selBest.scope.all {
		t.Fatalf("best selection = %+v, want best mode with all chars", selBest)
	}

	// Legacy "all" maps cleanly to "best".
	selLegacyAll := parseTradeFeeSelection("all", 11, chars)
	if selLegacyAll.mode != "best" || !selLegacyAll.scope.all {
		t.Fatalf("legacy all selection = %+v, want best mode", selLegacyAll)
	}

	// Specific character ID selects that character only.
	selChar := parseTradeFeeSelection("22", 11, chars)
	if selChar.mode != "char" || selChar.param() != "22" || selChar.scope.has(11) || !selChar.scope.has(22) {
		t.Fatalf("char selection = %+v, want char 22 only", selChar)
	}

	// Render the FeeMode selector via the real charselector.html template.
	aset := buildTradeFeeAssetSelector(chars, selDef, tradeFeeInfoForPath("/market/scanner/"), func(s string) string {
		if s == "" {
			return "/market/scanner/"
		}
		return "/market/scanner/?scope=" + s
	})
	tmpl, err := template.ParseFS(templatesFS, "templates/charselector.html")
	if err != nil {
		t.Fatalf("parse charselector.html: %v", err)
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "charselectormulti", aset); err != nil {
		t.Fatalf("execute charselectormulti: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Active: Active Pilot",
		"Best skills &amp; standing",
		`href="/market/scanner/?scope=best"`,
		`href="/market/scanner/?scope=22"`,
		`class="fee-info"`,
		"net station-trading margins",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered fee selector missing %q", want)
		}
	}
}

func TestTradeFeeSelectionInvalidFallsBackToActive(t *testing.T) {
	chars := []db.Character{
		{CharacterID: 11, Name: "Main"},
		{CharacterID: 22, Name: "Alt"},
	}
	for _, raw := range []string{"99999999", "bogus", "99999999,88888888"} {
		sel := parseTradeFeeSelection(raw, 11, chars)
		if sel.mode != "active" || sel.param() != "" {
			t.Errorf("raw=%q: got mode=%q param=%q, want active / empty", raw, sel.mode, sel.param())
		}
	}
	multi := parseTradeFeeSelection("11,22", 11, chars)
	if multi.mode != "best" || multi.param() != "best" {
		t.Errorf("legacy multi: got mode=%q param=%q, want best", multi.mode, multi.param())
	}
}
