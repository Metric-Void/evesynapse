package reprowatcher

// settings.go is what a profile saves: the versioned JSONB blob behind
// the form. Locations are stored as typed-free numeric IDs (the runner
// re-resolves each one, so a retired station or a structure that left
// CCP's public list narrows the search with a note rather than
// silently widening it). The raw Buy/Sell presentation toggle and the
// notices are view state: they never enter a profile.

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	json "github.com/goccy/go-json"
)

const settingsVersion = 3

// maxProfiles mirrors the SQL insert's cap; maxLocations, maxGroups
// and maxItems bound one form's lists.
const (
	maxLocations = 50
	maxGroups    = 400
	maxItems     = 3000
)

// Toggle keys and labels — legacy (settings version 1). The quick
// toggles used to be stored selections; the picker's tree now carries
// the selection itself and the quick buttons only drive the tree.
// v1 profiles still decode and still run.
type toggleDef struct {
	Key   string
	Label string
	Fam   int64 // the family's market group id
	Comp  bool  // compressed half of the family
}

var toggles = []toggleDef{
	{Key: "asteroid", Label: "Asteroid ores", Fam: groupStandardOres},
	{Key: "asteroid_compressed", Label: "Compressed asteroid ores", Fam: groupStandardOres, Comp: true},
	{Key: "ice", Label: "Ice ores", Fam: groupIceOres},
	{Key: "ice_compressed", Label: "Compressed ice ores", Fam: groupIceOres, Comp: true},
	{Key: "moon", Label: "Moon ores", Fam: groupMoonOres},
	{Key: "moon_compressed", Label: "Compressed moon ores", Fam: groupMoonOres, Comp: true},
}

// tierDef is one tier inclusion. "other" catches Tech III, Abyssal and
// anything else MetaTier names outside the six the goal lists, so
// those never ride in under "T1".
type tierDef struct {
	Key   string
	Label string
}

var tiers = []tierDef{
	{Key: "t1", Label: "T1"},
	{Key: "t2", Label: "T2"},
	{Key: "faction", Label: "Faction"},
	{Key: "storyline", Label: "Storyline"},
	{Key: "deadspace", Label: "Deadspace"},
	{Key: "officer", Label: "Officer"},
	{Key: "other", Label: "Other tiers"},
}

const (
	sideSell = "sell"
	sideBuy  = "buy"
)

// Source security bands, named as the players are. A source order
// counts only when its system's security falls in a ticked band:
// highsec 0.5 and up, lowsec down to 0.1, nullsec the rest.
const (
	bandHigh = "highsec"
	bandLow  = "lowsec"
	bandNull = "nullsec"
)

// allBands lists the bands in card order; a run restricted to all
// three is no restriction at all.
var allBands = []string{bandHigh, bandLow, bandNull}

// bandLabels names each band as the card shows it.
var bandLabels = map[string]string{
	bandHigh: "Highsec",
	bandLow:  "Lowsec",
	bandNull: "Nullsec",
}

type settings struct {
	Version         int      `json:"v"`
	AllRegions      bool     `json:"all_regions,omitempty"`
	Regions         []int64  `json:"regions,omitempty"`
	Locations       []int64  `json:"locations,omitempty"`
	Groups          []int64  `json:"groups,omitempty"`
	Items           []int64  `json:"items,omitempty"`
	Toggles         []string `json:"toggles,omitempty"` // legacy v1; the tree replaced them
	Tiers           []string `json:"tiers,omitempty"`
	OreEff          float64  `json:"ore_eff"`
	ScrapEff        float64  `json:"scrap_eff"`
	GasEff          float64  `json:"gas_eff"` // the player's gas decompression rate
	TaxPct          float64  `json:"tax_pct"`
	CourierISK      float64  `json:"courier_isk"`
	CourierM3       float64  `json:"courier_m3"`
	CourierValuePct float64  `json:"courier_value_pct"`
	OutputSide      string   `json:"output_side"`          // how the Jita output quotes are valued
	RawSide         string   `json:"raw_side"`             // how the input is valued (subtracted)
	Securities      []string `json:"securities,omitempty"` // source security bands to keep

	// One short-lived blob shape stored a single side for both ends;
	// it folds into the two sides at decode.
	LegacySide string `json:"side,omitempty"`
}

func defaultSettings() settings {
	all := make([]string, 0, len(tiers))
	for _, t := range tiers {
		all = append(all, t.Key)
	}
	return settings{
		Version: settingsVersion,
		Regions: []int64{defaultRegion},
		Groups:  []int64{groupStandardOres},
		Tiers:   all,
		// A vanilla analyst's rig: a high-grade ore line with the
		// usual scrapmetal rate beside it.
		OreEff:     90.6,
		ScrapEff:   55,
		GasEff:     gasEffDefault,
		OutputSide: sideSell,
		RawSide:    sideSell,
		Securities: slices.Clone(allBands),
	}
}

// gasEffDefault is the in-game gas decompression rate: every rig hits
// it, so it arrives as the setting's default rather than a hidden
// constant the player cannot see or change.
const gasEffDefault = 95.0

// defaultRegion is The Forge: every benchmark anchors on Jita 4-4
// anyway, and it is the region a fresh visitor means.
const defaultRegion = int64(10000002)

func (s settings) clone() settings {
	out := s
	out.Regions = slices.Clone(s.Regions)
	out.Locations = slices.Clone(s.Locations)
	out.Groups = slices.Clone(s.Groups)
	out.Items = slices.Clone(s.Items)
	out.Toggles = slices.Clone(s.Toggles)
	out.Tiers = slices.Clone(s.Tiers)
	out.Securities = slices.Clone(s.Securities)
	return out
}

func (s settings) encode() ([]byte, error) {
	return json.Marshal(s)
}

func decodeSettings(raw []byte) (settings, error) {
	if len(raw) == 0 {
		return defaultSettings(), nil
	}
	var s settings
	if err := json.Unmarshal(raw, &s); err != nil {
		return settings{}, err
	}
	if s.Version != settingsVersion && s.Version != 2 && s.Version != 1 {
		return settings{}, fmt.Errorf("repro watcher: unsupported settings version %d", s.Version)
	}
	if s.OutputSide != sideBuy {
		s.OutputSide = sideSell
	}
	if s.RawSide != sideBuy {
		s.RawSide = sideSell
	}
	if s.LegacySide == sideBuy {
		s.OutputSide, s.RawSide = sideBuy, sideBuy
	}
	s.LegacySide = ""
	// A blob predating the security card (or naming no band) keeps
	// every source; known bands are kept in card order.
	if kept := filterBands(s.Securities); len(kept) > 0 {
		s.Securities = kept
	} else {
		s.Securities = slices.Clone(allBands)
	}
	// A blob predating the gas rate card refines gas at the in-game
	// fixed 95%, which is what the new setting defaults to; a player
	// who truly typed 0 keeps their 0.
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err == nil {
		if _, ok := keys["gas_eff"]; !ok {
			s.GasEff = gasEffDefault
		}
	}
	return s, nil
}

// filterBands keeps the recognised bands in card order, deduplicated.
func filterBands(got []string) []string {
	var out []string
	for _, want := range allBands {
		if slices.Contains(got, want) && !slices.Contains(out, want) {
			out = append(out, want)
		}
	}
	return out
}

// securities is the queries' band filter: nil when every band is
// ticked, since restricting sources to all space restricts nothing.
func (s settings) securities() []string {
	if len(s.Securities) == 0 || len(s.Securities) >= len(allBands) {
		return nil
	}
	return s.Securities
}

func (s settings) toggleOn(key string) bool { return slices.Contains(s.Toggles, key) }
func (s settings) tierOn(key string) bool   { return slices.Contains(s.Tiers, key) }

// efficiency picks the rate one item refines at: the ore families
// take the player's ore rate, compressed gas the player's gas
// decompression rate, everything else the scrapmetal rate. All three
// are set on the Reprocessing card.
func (s settings) efficiency(ore, gas bool) float64 {
	switch {
	case ore:
		return s.OreEff
	case gas:
		return s.GasEff
	default:
		return s.ScrapEff
	}
}

// percent reads an inclusive 0–100 rate; blank means zero.
func percent(raw string) (float64, error) {
	raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "%"))
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
		return 0, fmt.Errorf("%q is not a rate between 0 and 100", raw)
	}
	return v, nil
}

// nonneg reads an ISK or m³ amount; blank means zero.
func nonneg(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, fmt.Errorf("%q is not a non-negative number", raw)
	}
	return v, nil
}

// formatRate echoes a stored rate without trailing noise.
func formatRate(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
