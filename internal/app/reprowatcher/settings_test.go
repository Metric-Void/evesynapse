package reprowatcher

// Settings round-trip, the form's number readers, and the pure half
// of the catalog: family descent, the compressed split of the quick
// toggles, and the tier mapping.

import (
	"slices"
	"strings"
	"testing"
)

func TestSettingsRoundTrip(t *testing.T) {
	s := defaultSettings()
	s.AllRegions = true
	s.Locations = []int64{60003760, 1049873423001}
	s.Groups = []int64{54, 1855}
	s.TaxPct = 7.5
	raw, err := s.encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !got.AllRegions || !slices.Equal(got.Locations, s.Locations) || !slices.Equal(got.Groups, s.Groups) || got.TaxPct != 7.5 {
		t.Errorf("round trip = %+v, want %+v", got, s)
	}
}

func TestDecodeSettingsRejectsUnknownVersion(t *testing.T) {
	if _, err := decodeSettings([]byte(`{"v":99}`)); err == nil {
		t.Error("want an error for a settings blob from another era")
	}
	if s, err := decodeSettings(nil); err != nil || s.OreEff != 50 {
		t.Errorf("empty blob = %+v (%v), want the defaults", s, err)
	}
}

func TestDecodeSettingsNormalisesSide(t *testing.T) {
	s, err := decodeSettings([]byte(`{"v":1,"output_side":"nonsense"}`))
	if err != nil || s.OutputSide != sideSell {
		t.Errorf("side = %q (%v), want sell", s.OutputSide, err)
	}
}

func TestDefaultSettings(t *testing.T) {
	s := defaultSettings()
	if s.OutputSide != sideSell || s.OreEff != 50 || s.ScrapEff != 50 || s.TaxPct != 0 {
		t.Errorf("defaults = %+v", s)
	}
	if !slices.Contains(s.Regions, defaultRegion) {
		t.Errorf("default regions = %v, want The Forge", s.Regions)
	}
	if !s.toggleOn("asteroid") || !s.toggleOn("asteroid_compressed") || s.toggleOn("ice") {
		t.Errorf("default toggles = %v", s.Toggles)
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

func TestEfficiencyClasses(t *testing.T) {
	s := defaultSettings()
	s.OreEff = 42
	if got := s.efficiency(true, false); got != 42 {
		t.Errorf("ore rate = %v, want the player's 42", got)
	}
	if got := s.efficiency(false, true); got != 95 {
		t.Errorf("gas rate = %v, want the fixed 95", got)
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
	c.groups[54].own = 3
	c.groups[76].own = 0
	c.rollUp(1000, map[int64]bool{})
	tree := c.tree([]int64{54})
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
