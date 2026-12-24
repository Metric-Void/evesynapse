package reprowatcher

// Settings round-trip, the form's number readers, and the pure half
// of the catalog: family descent, the compressed split of the quick
// toggles, and the tier mapping.

import (
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestSettingsRoundTrip(t *testing.T) {
	s := defaultSettings()
	s.AllRegions = true
	s.Locations = []int64{60003760, 1049873423001}
	s.Groups = []int64{54, 1855}
	s.Items = []int64{34, 90001}
	s.TaxPct = 7.5
	s.MinTurnover = ptrFloat(125000.5)
	s.MinUnits = ptrInt(0) // explicit zero is still enabled
	s.FilterMode = filterModeOr
	s.FilterDays = 30
	s.OutputSide = "avg7"
	s.RawSide = "avg30"
	s.Securities = []string{bandHigh, bandNull}
	raw, err := s.encode()
	if err != nil {
		t.Fatal(err)
	}
	// An explicit zero floor must survive omitempty as an enabled limit.
	if !strings.Contains(string(raw), `"min_units":0`) || !strings.Contains(string(raw), `"min_turnover":125000.5`) {
		t.Errorf("encoded settings lost an enabled floor: %s", raw)
	}
	got, err := decodeSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !got.AllRegions || !slices.Equal(got.Locations, s.Locations) || !slices.Equal(got.Groups, s.Groups) ||
		!slices.Equal(got.Items, s.Items) || got.TaxPct != 7.5 || !slices.Equal(got.Securities, s.Securities) ||
		!sameFloatPtr(got.MinTurnover, s.MinTurnover) || !sameIntPtr(got.MinUnits, s.MinUnits) ||
		got.FilterMode != filterModeOr || got.FilterDays != 30 ||
		got.OutputSide != "avg7" || got.RawSide != "avg30" || quoteDays(got.RawSide) != 30 {
		t.Errorf("round trip = %+v, want %+v", got, s)
	}
	// Disabled floors encode as absent keys and come back nil.
	off := defaultSettings()
	raw, err = off.encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"min_turnover"`) || strings.Contains(string(raw), `"min_units"`) {
		t.Errorf("nil floors should not be stored: %s", raw)
	}
	got, err = decodeSettings(raw)
	if err != nil || got.MinTurnover != nil || got.MinUnits != nil {
		t.Errorf("nil floor round trip = %v/%v (%v), want nil/nil", got.MinTurnover, got.MinUnits, err)
	}
}

func ptrFloat(v float64) *float64 { return &v }
func ptrInt(v int64) *int64       { return &v }
func sameFloatPtr(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
func sameIntPtr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestQuoteDays(t *testing.T) {
	for side, want := range map[string]int{
		sideBuy: 0, sideSell: 0, "avg1": 1, "avg7": 7, "avg30": 30,
		"": 0, "nonsense": 0, "AVG7": 0,
	} {
		if got := quoteDays(side); got != want {
			t.Errorf("quoteDays(%q) = %d, want %d", side, got, want)
		}
	}
}

func TestDecodeSettingsQuoteSides(t *testing.T) {
	for _, side := range []string{sideBuy, sideSell, "avg1", "avg7", "avg30"} {
		raw := []byte(`{"v":4,"output_side":"` + side + `","raw_side":"` + side + `"}`)
		s, err := decodeSettings(raw)
		if err != nil || s.OutputSide != side || s.RawSide != side {
			t.Errorf("decode side %q = %q/%q (%v), want both preserved", side, s.OutputSide, s.RawSide, err)
		}
	}
	s, err := decodeSettings([]byte(`{"v":4,"output_side":"avg7","raw_side":"bogus"}`))
	if err != nil || s.OutputSide != "avg7" || s.RawSide != sideSell {
		t.Errorf("mixed sides = %q/%q (%v), want avg7/sell", s.OutputSide, s.RawSide, err)
	}
}

func TestDecodeSettingsTradingFieldsBackCompat(t *testing.T) {
	// A v3 blob predating the trading filters decodes with both floors
	// off, mode "and" and a 7-day lookback.
	s, err := decodeSettings([]byte(`{"v":3}`))
	if err != nil || s.MinTurnover != nil || s.MinUnits != nil || s.FilterMode != filterModeAnd || s.FilterDays != 7 {
		t.Errorf("v3 defaults = %+v (%v)", s, err)
	}
	// Stored numeric floors survive as enabled; explicit 0 is enabled,
	// while malformed negatives are dropped to nil.
	for _, c := range []struct {
		raw       string
		wantTurn  *float64
		wantUnits *int64
	}{
		{`{"v":4,"min_turnover":5000.5,"min_units":12}`, ptrFloat(5000.5), ptrInt(12)},
		{`{"v":4,"min_turnover":0,"min_units":0}`, ptrFloat(0), ptrInt(0)},
		{`{"v":4,"min_turnover":-1,"min_units":-2}`, nil, nil},
		{`{"v":4,"min_turnover":null,"min_units":null}`, nil, nil},
	} {
		s, err := decodeSettings([]byte(c.raw))
		if err != nil || !sameFloatPtr(s.MinTurnover, c.wantTurn) || !sameIntPtr(s.MinUnits, c.wantUnits) {
			t.Errorf("decode %s = turnover %v units %v (%v), want %v/%v",
				c.raw, derefFloat(s.MinTurnover), derefInt(s.MinUnits), err, derefFloat(c.wantTurn), derefInt(c.wantUnits))
		}
	}
	// Filter mode and days keep permitted values and normalise anything
	// else to the defaults.
	for _, c := range []struct {
		raw  string
		mode string
		days int
	}{
		{`{"v":4,"filter_mode":"or","filter_days":1}`, filterModeOr, 1},
		{`{"v":4,"filter_mode":"and","filter_days":30}`, filterModeAnd, 30},
		{`{"v":4,"filter_mode":"nonsense","filter_days":2}`, filterModeAnd, 7},
		{`{"v":4,"filter_mode":""}`, filterModeAnd, 7},
	} {
		s, err := decodeSettings([]byte(c.raw))
		if err != nil || s.FilterMode != c.mode || s.FilterDays != c.days {
			t.Errorf("decode %s = %q/%d (%v), want %q/%d", c.raw, s.FilterMode, s.FilterDays, err, c.mode, c.days)
		}
	}
}

func derefFloat(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}
func derefInt(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func TestFormatMinimums(t *testing.T) {
	if got := formatMinimumTurnover(nil); got != "" {
		t.Errorf("nil turnover rendered %q, want blank", got)
	}
	if got := formatMinimumTurnover(ptrFloat(0)); got != "0" {
		t.Errorf("explicit zero turnover rendered %q, want 0", got)
	}
	if got := formatMinimumTurnover(ptrFloat(125000.5)); got != "125000.5" {
		t.Errorf("turnover rendered %q", got)
	}
	if got := formatMinimumUnits(nil); got != "" {
		t.Errorf("nil units rendered %q, want blank", got)
	}
	if got := formatMinimumUnits(ptrInt(0)); got != "0" {
		t.Errorf("explicit zero units rendered %q, want 0", got)
	}
	if got := formatMinimumUnits(ptrInt(42)); got != "42" {
		t.Errorf("units rendered %q", got)
	}
}

func TestSettingsFromFormTradingAndSides(t *testing.T) {
	base := url.Values{
		"regions":    {"10000002"},
		"tiers":      {"t1"},
		"securities": {"highsec"},
	}
	parse := func(extra url.Values) (settings, string) {
		form := url.Values{}
		for k, vs := range base {
			form[k] = slices.Clone(vs)
		}
		for k, vs := range extra {
			form[k] = vs
		}
		r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		return (&page{}).settingsFromForm(r)
	}

	// Omitted optional controls: floors off, "and"/7 defaults, sell sides.
	s, reason := parse(nil)
	if reason != "" || s.MinTurnover != nil || s.MinUnits != nil || s.FilterMode != filterModeAnd ||
		s.FilterDays != 7 || s.OutputSide != sideSell || s.RawSide != sideSell {
		t.Errorf("blank form = %+v (%q)", s, reason)
	}
	// Explicit zero floors are enabled, and every new option parses.
	s, reason = parse(url.Values{
		"min_turnover": {"0"}, "min_units": {"0"},
		"filter_mode": {"or"}, "filter_days": {"30"},
		"output_side": {"avg7"}, "raw_side": {"avg30"},
	})
	if reason != "" || s.MinTurnover == nil || *s.MinTurnover != 0 || s.MinUnits == nil || *s.MinUnits != 0 ||
		s.FilterMode != filterModeOr || s.FilterDays != 30 || s.OutputSide != "avg7" || s.RawSide != "avg30" {
		t.Errorf("explicit form = %+v (%q)", s, reason)
	}
	// Blank floor fields are nil, not zero.
	s, reason = parse(url.Values{"min_turnover": {"  "}, "min_units": {""}})
	if reason != "" || s.MinTurnover != nil || s.MinUnits != nil {
		t.Errorf("blank floor form = %+v (%q), want nil floors", s, reason)
	}
	// Nonsense floors are rejected with the field named.
	for field, val := range map[string]string{
		"min_turnover": "-1", "min_units": "-1", "min_units_bad": "1.5",
	} {
		if field == "min_units_bad" {
			continue
		}
		if _, reason := parse(url.Values{field: {val}}); reason == "" {
			t.Errorf("form %s=%s was accepted", field, val)
		}
	}
	if _, reason := parse(url.Values{"min_turnover": {"abc"}}); reason == "" {
		t.Error("min_turnover=abc was accepted")
	}
	if _, reason := parse(url.Values{"min_units": {"1.5"}}); reason == "" {
		t.Error("min_units=1.5 was accepted")
	}
	// Unknown dropdown values fall back to the defaults.
	s, reason = parse(url.Values{
		"filter_mode": {"bogus"}, "filter_days": {"2"},
		"output_side": {"bogus"}, "raw_side": {"avg1"},
	})
	if reason != "" || s.FilterMode != filterModeAnd || s.FilterDays != 7 ||
		s.OutputSide != sideSell || s.RawSide != "avg1" {
		t.Errorf("unknown options = %+v (%q)", s, reason)
	}
}

func TestDecodeSettingsRejectsUnknownVersion(t *testing.T) {
	if _, err := decodeSettings([]byte(`{"v":99}`)); err == nil {
		t.Error("want an error for a settings blob from another era")
	}
	if s, err := decodeSettings(nil); err != nil || s.OreEff != 90.6 {
		t.Errorf("empty blob = %+v (%v), want the defaults", s, err)
	}
}

func TestDecodeSettingsNormalisesSide(t *testing.T) {
	s, err := decodeSettings([]byte(`{"v":1,"output_side":"nonsense"}`))
	if err != nil || s.OutputSide != sideSell || s.RawSide != sideSell {
		t.Errorf("sides = %q/%q (%v), want sell/sell", s.OutputSide, s.RawSide, err)
	}
	// The blob that briefly stored one side for both ends folds in.
	s, err = decodeSettings([]byte(`{"v":2,"side":"buy"}`))
	if err != nil || s.OutputSide != sideBuy || s.RawSide != sideBuy {
		t.Errorf("legacy side blob = %q/%q (%v), want buy/buy", s.OutputSide, s.RawSide, err)
	}
	// The fold drops the legacy key: a re-saved profile stores two sides.
	raw, err := s.encode()
	if err != nil || strings.Contains(string(raw), `"side":`) || !strings.Contains(string(raw), `"output_side":"buy"`) {
		t.Errorf("re-encoded = %s (%v), want two sides and no single-side key", raw, err)
	}
}

func TestDecodeSettingsNormalisesBands(t *testing.T) {
	// A blob predating the security card keeps every band; named
	// bands survive in card order, nonsense names simply drop out.
	for _, c := range []struct {
		raw  string
		want []string
	}{
		{`{"v":2}`, allBands},
		{`{"v":2,"securities":["nullsec","highsec"]}`, []string{bandHigh, bandNull}},
		{`{"v":2,"securities":["nullsec","webspace"]}`, []string{bandNull}},
		{`{"v":2,"securities":[]}`, allBands},
	} {
		s, err := decodeSettings([]byte(c.raw))
		if err != nil || !slices.Equal(s.Securities, c.want) {
			t.Errorf("decode %s = %v (%v), want %v", c.raw, s.Securities, err, c.want)
		}
	}
}

func TestDefaultSettings(t *testing.T) {
	s := defaultSettings()
	if s.OutputSide != sideSell || s.RawSide != sideSell || s.OreEff != 90.6 || s.ScrapEff != 55 || s.TaxPct != 0 {
		t.Errorf("defaults = %+v", s)
	}
	if s.GasEff != 95 {
		t.Errorf("default gas rate = %v, want the in-game 95", s.GasEff)
	}
	if s.MinTurnover != nil || s.MinUnits != nil {
		t.Errorf("default floors = %v/%v, want both off (nil)", s.MinTurnover, s.MinUnits)
	}
	if s.FilterMode != filterModeAnd || s.FilterDays != 7 {
		t.Errorf("default trading filter = %q/%d, want and/7", s.FilterMode, s.FilterDays)
	}
	if !slices.Contains(s.Regions, defaultRegion) {
		t.Errorf("default regions = %v, want The Forge", s.Regions)
	}
	if !slices.Equal(s.Groups, []int64{groupStandardOres}) {
		t.Errorf("default groups = %v, want the asteroid family ticked", s.Groups)
	}
	if !slices.Equal(s.Securities, allBands) {
		t.Errorf("default securities = %v, want every band ticked", s.Securities)
	}
	if s.securities() != nil {
		t.Errorf("all bands ticked must impose no filter, got %v", s.securities())
	}
	two := s.clone()
	two.Securities = []string{bandHigh, bandLow}
	if got := two.securities(); !slices.Equal(got, two.Securities) {
		t.Errorf("two bands must filter to themselves, got %v", got)
	}
	for _, want := range []string{"t1", "t2", "faction", "storyline", "deadspace", "officer", "other"} {
		if !s.tierOn(want) {
			t.Errorf("default tiers miss %s", want)
		}
	}
}

func TestPercentAndNonneg(t *testing.T) {
	for _, raw := range []string{"", "  ", "5", "5%", " 7.5 %", "0", "100"} {
		if _, err := percent(raw); err != nil {
			t.Errorf("percent(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{"-1", "100.1", "abc", "Inf", "NaN"} {
		if _, err := percent(raw); err == nil {
			t.Errorf("percent(%q) accepted nonsense", raw)
		}
	}
	if v, err := percent("50%"); err != nil || v != 50 {
		t.Errorf("percent(50%%) = %v (%v)", v, err)
	}
	if _, err := nonneg("-2"); err == nil {
		t.Error("nonneg(-2) accepted a negative")
	}
}

func TestDecodeSettingsGasRate(t *testing.T) {
	// A v2 blob predating the gas card decodes to the in-game 95; a
	// v3 blob keeps whatever the player set, even an explicit 0.
	for _, c := range []struct {
		raw  string
		want float64
	}{
		{`{"v":2}`, 95},
		{`{"v":3,"gas_eff":88}`, 88},
		{`{"v":3,"gas_eff":0}`, 0},
	} {
		s, err := decodeSettings([]byte(c.raw))
		if err != nil || s.GasEff != c.want {
			t.Errorf("decode %s gas = %v (%v), want %v", c.raw, s.GasEff, err, c.want)
		}
	}
}

func TestEfficiencyClasses(t *testing.T) {
	s := defaultSettings()
	s.OreEff = 42
	s.GasEff = 95
	if got := s.efficiency(true, false); got != 42 {
		t.Errorf("ore rate = %v, want the player's 42", got)
	}
	if got := s.efficiency(false, true); got != 95 {
		t.Errorf("gas rate = %v, want the player's 95", got)
	}
	if got := s.efficiency(false, false); got != s.ScrapEff {
		t.Errorf("scrapmetal rate = %v, want the player's", got)
	}
}

// fixtureCatalog is a hand-built SDE fragment: the three ore families
// under a Resource root, Compressed Gas, and one non-ore group.
func fixtureCatalog() *catalog {
	rows := []struct {
		id, parent int64
		name       string
	}{
		{1000, 0, "Resource"},
		{54, 1000, "Ore"},
		{1855, 1000, "Ice"},
		{2395, 1000, "Moon"},
		{2814, 1000, "Compressed Gas"},
		{76, 1000, "Scrapmetal"},
	}
	c := &catalog{groups: map[int64]*groupInfo{}, roots: []int64{1000}}
	c.groups[1000] = &groupInfo{id: 1000, name: "Resource"}
	for _, r := range rows {
		if r.id == 1000 {
			continue
		}
		g := &groupInfo{id: r.id, parent: r.parent, name: r.name}
		c.groups[r.id] = g
		c.groups[r.parent].children = append(c.groups[r.parent].children, r.id)
	}
	return c
}

func TestFamilyAndDescendant(t *testing.T) {
	c := fixtureCatalog()
	if ore, gas := c.family(54); !ore || gas {
		t.Errorf("family(54) = %v/%v, want ore", ore, gas)
	}
	if ore, gas := c.family(2814); ore || !gas {
		t.Errorf("family(2814) = %v/%v, want gas", ore, gas)
	}
	if ore, gas := c.family(76); ore || gas {
		t.Errorf("family(76) = %v/%v, want neither", ore, gas)
	}
	if c.descendantOf(1000, 54) {
		t.Error("the root must not count as a descendant of an ore family")
	}
}

func TestToggleWantedSplitsCompressed(t *testing.T) {
	c := fixtureCatalog()
	on := settings{Toggles: []string{"asteroid"}}
	both := settings{Toggles: []string{"asteroid", "asteroid_compressed"}}
	for _, tc := range []struct {
		name   string
		s      settings
		group  int64
		want   bool
		reason string
	}{
		{"Veldspar", on, 54, true, "regular ore under a regular toggle"},
		{"Compressed Veldspar", on, 54, false, "compressed under a regular toggle"},
		{"Compressed Veldspar", settings{Toggles: []string{"asteroid_compressed"}}, 54, true, "compressed half"},
		{"Batch Compressed Veldspar", both, 54, false, "legacy stays out of the toggles"},
		{"Veldspar", settings{Toggles: []string{"asteroid_compressed"}}, 54, false, "the compressed half must not take regular ore"},
		{"Compressed Glacy Desert File", both, 1855, false, "ice is not toggled"},
		{"Compressed Nitrogen Isotopes", both, 2814, false, "gas is not an ore family"},
		{"Veldspar", settings{}, 54, false, "no toggles, no claims"},
	} {
		if got := c.toggleWanted(tc.s, tc.group, tc.name); got != tc.want {
			t.Errorf("toggleWanted(%q, group %d, toggles %v) = %v, want %v (%s)",
				tc.name, tc.group, tc.s.Toggles, got, tc.want, tc.reason)
		}
	}
}

func TestClosureDedupesAndSorts(t *testing.T) {
	c := fixtureCatalog()
	got := c.closure([]int64{54, 1000, 54, 999999})
	want := []int64{54, 76, 1000, 1855, 2395, 2814}
	if !slices.Equal(got, want) {
		t.Errorf("closure = %v, want %v", got, want)
	}
}

func TestTreePrunesEmptySubtrees(t *testing.T) {
	c := fixtureCatalog()
	leaves := []treeType{
		{ID: 1, Group: 54, Name: "Veldspar"},
		{ID: 2, Group: 54, Name: "Compressed Veldspar"},
		{ID: 3, Group: 54, Name: "Jaspet"},
	}
	tree := c.tree([]int64{54}, nil, leaves, func(int64) bool { return true })
	if len(tree) != 1 {
		t.Fatalf("tree roots = %d, want the one non-empty root", len(tree))
	}
	root := tree[0]
	if len(root.Children) != 1 || root.Children[0].ID != 54 {
		t.Fatalf("root children = %+v, want only the ore family", root.Children)
	}
	if root.Types != 3 || root.Children[0].Types != 3 {
		t.Errorf("counts = %d/%d, want 3/3", root.Types, root.Children[0].Types)
	}
	if !root.Checked || !root.Children[0].Checked || root.Sel != 3 {
		t.Errorf("a ticked family must read all-selected: %+v", root)
	}

	// A single picked item leaves every branch above it partly
	// selected; the tier trim can empty the forest entirely.
	partial := c.tree(nil, []int64{2}, leaves, func(int64) bool { return true })
	if len(partial) != 1 || !partial[0].Partial || partial[0].Checked {
		t.Errorf("single pick = %+v, want every branch partly selected", partial)
	}
	if len(c.tree(nil, nil, leaves, func(meta int64) bool { return false })) != 0 {
		t.Error("a tier trim that keeps nothing must yield an empty forest")
	}
}

func TestTierKeyMapsNewTiersToOther(t *testing.T) {
	// Unknown meta groups are Tech I, as the item sheet reads them;
	// only the named newer classes fall to "other".
	for meta, want := range map[int64]string{
		0: "t1", 1: "t1", 2: "t2", 53: "t2", 3: "storyline", 4: "faction",
		52: "faction", 5: "officer", 6: "deadspace", 14: "other", 15: "other", 77: "t1",
	} {
		if got := tierKey(meta); got != want {
			t.Errorf("tierKey(%d) = %q, want %q", meta, got, want)
		}
	}
}

func TestFormatUnit(t *testing.T) {
	for _, tc := range []struct{ got, want string }{
		{formatUnit(19.399), "19.399"},
		{formatUnit(-3), "-3"},
		{formatUnit(9.3990001), "9.399"},
		{formatUnit(1234.5), "1,234.50"},
		{formatUnit(-0.00001), "0"},
	} {
		if !strings.Contains(tc.got, tc.want) && tc.got != tc.want {
			t.Errorf("formatUnit = %q, want %q", tc.got, tc.want)
		}
	}
}

func TestChunks(t *testing.T) {
	ids := []int64{1, 2, 3, 4, 5}
	got := chunks(ids, 2)
	if len(got) != 3 || len(got[0]) != 2 || len(got[2]) != 1 || got[2][0] != 5 {
		t.Errorf("chunks = %v", got)
	}
	if chunks([]int64{}, 2) != nil || chunks(nil, 2) != nil {
		t.Error("empty input must chunk to nothing")
	}
	one := chunks(ids, 5)
	if len(one) != 1 {
		t.Errorf("exact-size chunks = %v, want one", one)
	}
}
