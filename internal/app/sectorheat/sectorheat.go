// Package sectorheat builds the Sector HMAP's map: tiles from the stored
// figures (market_sector_heat), colored by a chosen move and laid out as
// a squarified treemap of sectors. The Sector HMAP page and the market
// browser's opening view both render it through the "sectorheat-map"
// partial (templates/sectorheat.html).
package sectorheat

import (
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"strings"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
)

// The map's own units: a 16 by 9 box the layout runs in, and the height
// a sector's head band takes, so its tiles lay out in the space under it.
const (
	mapW, mapH  = 160.0, 90.0
	headerUnits = 3.2
	// The portrait map phones get: a 2 by 3 box drawn about 360 px
	// wide, so a unit is near 3.6 px against about 6.25 px on the
	// landscape map. Its head band and the name and figure thresholds
	// are scaled to match, so tiles only carry text that fits there.
	tallW, tallH    = 100.0, 150.0
	tallHeaderUnits = 6.0
	tallTextUnit    = 3.0
	// ShockSigma is the day's move, in sigmas, that marks a tile.
	ShockSigma = 2.5
)

// SectorDef is one of the map's groups, in display order.
type SectorDef struct{ Key, Label string }

// Sectors are the map's groups. The keys match market_sector_heat.sector.
var Sectors = []SectorDef{
	{"plex", "PLEX & Skills"},
	{"minerals", "Minerals"},
	{"ships", "Ships"},
	{"pi_fuel", "PI & Fuel"},
	{"moon", "Moon & Reactions"},
	{"modules", "Modules & Implants"},
}

// PresetSectors are the sector sets the map's presets show; a preset
// not listed (the full economy) shows every sector.
var PresetSectors = map[string][]string{
	"industry": {"minerals", "pi_fuel", "moon"},
	"ships":    {"ships"},
	"plex":     {"plex"},
}

// Metric is one move a map can be colored by; Limit is the move that
// takes the full color.
type Metric struct {
	Key, Label string
	Limit      float64
}

// Metrics are the colorings, the default (7d) second.
var Metrics = []Metric{
	{"1d", "1D", 6},
	{"7d", "7D", 15},
	{"30d", "30D", 15},
	{"vwap", "vs VWAP (30d)", 15},
	{"sigma", "Sigma", 3.5},
}

// MetricByKey returns the coloring for a key, else the 7-day one.
func MetricByKey(key string) Metric {
	for _, m := range Metrics {
		if m.Key == key {
			return m
		}
	}
	return Metrics[1]
}

// LimitText is the legend's end for a coloring: "15%" or "3.5 sigma".
func (m Metric) LimitText() string {
	if m.Key == "sigma" {
		return fmt.Sprintf("%.1f sigma", m.Limit)
	}
	return fmt.Sprintf("%.0f%%", m.Limit)
}

// Input is one item's stored figures.
type Input struct {
	TypeID               int64
	Name, SectorKey      string
	Mark, BestSell       float64
	BestBuy, VWAP30d     float64
	Chg1d, Chg7d, Chg30d sql.NullFloat64
	Volatility, Sigma    sql.NullFloat64
	ISKTraded, DepthISK  float64
	SupplyDown           bool
}

// Tile is one item on the map and its row in a table.
type Tile struct {
	TypeID      int64
	Name        string
	Sector      string // the sector's label
	SectorKey   string
	Href        string // where the tile leads (set by the page)
	Picked      bool
	Value       string // the colored figure: "+3.4%" or "+2.8 sigma"
	Heat        string // the color class: hm-up-3, hm-dn-1, hm-flat, hm-none
	Shock       bool   // a move of 2.5 sigma or more, or sell supply down by half
	ShockText   string // why, for the badge, hover title and inspector
	ShockBadge  string // the badge's short text
	Mark        string
	MarkShort   string
	BestSell    string
	BestBuy     string
	Chg1d       string
	Chg7d       string
	Chg30d      string
	VsVWAP      string
	Volatility  string
	Sigma       string
	ISKTraded   string
	Depth       string
	Dir1d       string // up, down or "" for each change cell's color
	Dir7d       string
	Dir30d      string
	DirVWAP     string
	DirSigma    string
	Left, Top   float64 // percent of the sector's tile area
	W, H        float64
	ShowName    bool // the tile is big enough for its name
	ShowFigures bool // and for its figures
	SortISK     float64
	SortSigma   float64 // Sigma's raw figure, for the table's sort
	SortMark    float64 // the raw estimated value, for the live refresh's flash

	metric float64
	weight float64
	hasVal bool
}

// Sector is one laid-out sector box and its tiles.
type Sector struct {
	Key, Label string
	Href       string // zoom into this sector, "" where the map cannot
	Change     string // the tiles' move on the coloring, weighted by ISK traded
	Dir        string
	Left, Top  float64 // percent of the map
	W, H       float64
	Tiles      []Tile
}

// Map is what the "sectorheat-map" partial renders: the laid-out sectors,
// the coloring's label and legend ends, and whether tiles open the page's
// inspector (a console level link) or lead straight to the item. Tall is
// the same map laid out in portrait (LayoutTall) for narrow screens; a
// map without it shows nowhere narrow.
type Map struct {
	Sectors    []Sector
	Tall       []Sector
	ColorLabel string
	Limit      string
	Pick       bool
}

// TallMap is the map with its portrait layout in place of the landscape
// one, for the partial's second box.
func (m Map) TallMap() Map {
	m.Sectors, m.Tall = m.Tall, nil
	return m
}

// TipLines is the tile's hover card rows for the shared item tooltip
// (fittip.js, data-tip-lines): "label|value|class" rows joined by ";",
// the class good or bad on a move up or down. Empty figures drop out.
func (t Tile) TipLines() string {
	var rows []string
	add := func(label, value, d string) {
		if value == "" {
			return
		}
		cls := ""
		switch d {
		case "up":
			cls = "good"
		case "down":
			cls = "bad"
		}
		rows = append(rows, label+"|"+value+"|"+cls)
	}
	add("Estimated value", t.Mark+" ISK", "")
	if t.BestSell != "" {
		add("Best Sell", t.BestSell+" ISK", "")
	}
	if t.BestBuy != "" {
		add("Best Buy", t.BestBuy+" ISK", "")
	}
	add("1D", t.Chg1d, t.Dir1d)
	add("7D", t.Chg7d, t.Dir7d)
	add("30D", t.Chg30d, t.Dir30d)
	add("vs VWAP (30d)", t.VsVWAP, t.DirVWAP)
	add("Volatility (30d)", t.Volatility, "")
	add("Sigma (1d)", t.Sigma, t.DirSigma)
	add("ISK traded (7d)", t.ISKTraded+" ISK", "")
	return strings.Join(rows, ";")
}

// Label is a sector key's label ("Other" for none).
func Label(key string) string {
	for _, s := range Sectors {
		if s.Key == key {
			return s.Label
		}
	}
	return "Other"
}

// PLEXTypeID is PLEX, the one item in the "plex" sector that is not a
// skill injector or extractor.
const PLEXTypeID = 44992

// Hidden reports whether the map's settings hide an item: PLEX, or the
// skill injectors and Skill Extractor (the rest of the "plex" sector).
// Both trade more ISK than anything else in every hub.
func Hidden(in Input, hidePLEX, hideInjectors bool) bool {
	if in.TypeID == PLEXTypeID {
		return hidePLEX
	}
	return hideInjectors && in.SectorKey == "plex"
}

// ParseHide reads the map's hide settings (hide=plex, hide=injectors,
// repeated or comma-joined; hide=none shows both): what is hidden, and
// the known keys in a fixed order. With no hide at all both are hidden:
// PLEX and the skill injectors trade over half of a hub's ISK. The page
// and its share card read it alike.
func ParseHide(q map[string][]string) (plex, injectors bool, keys []string) {
	raws, named := q["hide"]
	if !named {
		return true, true, []string{"plex", "injectors"}
	}
	for _, raw := range raws {
		for _, key := range strings.Split(raw, ",") {
			switch strings.TrimSpace(key) {
			case "plex":
				plex = true
			case "injectors":
				injectors = true
			}
		}
	}
	if plex {
		keys = append(keys, "plex")
	}
	if injectors {
		keys = append(keys, "injectors")
	}
	return plex, injectors, keys
}

// NewTile makes one item display-ready for a coloring and a sizing
// (isk, depth or equal).
func NewTile(in Input, m Metric, size string) Tile {
	t := Tile{TypeID: in.TypeID, Name: in.Name, SectorKey: in.SectorKey, Sector: Label(in.SectorKey), SortISK: in.ISKTraded, SortMark: in.Mark}
	t.Mark, t.MarkShort = esi.FormatISK(in.Mark), humanize.ISKCompact(in.Mark)
	t.BestSell, t.BestBuy = iskOrBlank(in.BestSell), iskOrBlank(in.BestBuy)
	t.Chg1d, t.Dir1d = pctText(in.Chg1d), dirNull(in.Chg1d)
	t.Chg7d, t.Dir7d = pctText(in.Chg7d), dirNull(in.Chg7d)
	t.Chg30d, t.Dir30d = pctText(in.Chg30d), dirNull(in.Chg30d)
	var vs sql.NullFloat64
	if in.VWAP30d > 0 {
		vs = sql.NullFloat64{Float64: (in.Mark - in.VWAP30d) / in.VWAP30d * 100, Valid: true}
	}
	t.VsVWAP, t.DirVWAP = pctText(vs), dirNull(vs)
	if in.Volatility.Valid && in.Volatility.Float64 > 0 {
		t.Volatility = fmt.Sprintf("%.1f%%", in.Volatility.Float64)
	}
	if in.Sigma.Valid {
		t.Sigma, t.DirSigma = sigmaText(in.Sigma.Float64), dir(in.Sigma.Float64)
		t.SortSigma = in.Sigma.Float64
	}
	t.ISKTraded = humanize.ISKCompact(in.ISKTraded)
	t.Depth = humanize.ISKCompact(in.DepthISK)
	switch m.Key {
	case "1d":
		t.metric, t.hasVal = in.Chg1d.Float64, in.Chg1d.Valid
	case "7d":
		t.metric, t.hasVal = in.Chg7d.Float64, in.Chg7d.Valid
	case "30d":
		t.metric, t.hasVal = in.Chg30d.Float64, in.Chg30d.Valid
	case "vwap":
		t.metric, t.hasVal = vs.Float64, vs.Valid
	case "sigma":
		t.metric, t.hasVal = in.Sigma.Float64, in.Sigma.Valid
	}
	if t.hasVal {
		t.Value = metricText(m.Key, t.metric)
	}
	t.Heat = heatClass(t.metric, m.Limit, t.hasVal)
	var why []string
	if in.Sigma.Valid && math.Abs(in.Sigma.Float64) >= ShockSigma {
		why = append(why, fmt.Sprintf("Today's move is %s against its Volatility (30d).", sigmaText(in.Sigma.Float64)))
		t.ShockBadge = sigmaText(in.Sigma.Float64)
	}
	if in.SupplyDown {
		why = append(why, "Sell-side supply fell by half or more against its 7-day level.")
		if t.ShockBadge == "" {
			t.ShockBadge = "Supply down"
		}
	}
	t.Shock, t.ShockText = len(why) > 0, strings.Join(why, " ")
	switch size {
	case "equal":
		t.weight = 1
	case "depth":
		t.weight = math.Max(in.DepthISK, 1)
	default:
		t.weight = in.ISKTraded
	}
	return t
}

// FromRow is one stored tile (market_sector_heat) as the map's input.
func FromRow(r db.ListMarketSectorHeatRow) Input {
	return Input{TypeID: r.TypeID, Name: r.Name, SectorKey: r.Sector, Mark: r.Mark, BestSell: r.BestSell, BestBuy: r.BestBuy,
		VWAP30d: r.Vwap30d, Chg1d: r.Chg1d, Chg7d: r.Chg7d, Chg30d: r.Chg30d, Volatility: r.Volatility30d, Sigma: r.Sigma1d,
		ISKTraded: r.IskTraded7d, DepthISK: r.DepthIsk, SupplyDown: r.SupplyDown}
}

// Step is the tile's color step, -6 to 6 (0 flat or no figure), the
// number behind its Heat class.
func (t Tile) Step() int {
	var n int
	if _, err := fmt.Sscanf(strings.TrimPrefix(strings.TrimPrefix(t.Heat, "hm-up-"), "hm-dn-"), "%d", &n); err != nil {
		return 0
	}
	if strings.HasPrefix(t.Heat, "hm-dn-") {
		return -n
	}
	return n
}

// HasValue reports whether the tile has a figure for its coloring.
func (t Tile) HasValue() bool { return t.hasVal }

// Layout groups tiles by sector in the given order (at most perSector
// each, in the order given), lays the sectors out by their summed
// weight, then each sector's tiles in the space under its head band.
// sectorHref links a sector's head; it may return "".
func Layout(tiles []Tile, order []SectorDef, perSector int, sectorHref func(key string) string) []Sector {
	return LayoutIn(tiles, order, perSector, sectorHref, mapW, mapH, headerUnits)
}

// LayoutTall is Layout in the portrait box phones get, with the text
// thresholds scaled to the narrower drawing.
func LayoutTall(tiles []Tile, order []SectorDef, perSector int, sectorHref func(key string) string) []Sector {
	return layoutBox(tiles, order, perSector, sectorHref, tallW, tallH, tallHeaderUnits, tallTextUnit)
}

// LayoutIn is Layout in a box of boxW by boxH units whose sectors keep
// head units for their label band: the share card lays out in its own
// wider box so its tiles keep their shape.
func LayoutIn(tiles []Tile, order []SectorDef, perSector int, sectorHref func(key string) string, boxW, boxH, head float64) []Sector {
	return layoutBox(tiles, order, perSector, sectorHref, boxW, boxH, head, boxW/mapW)
}

// layoutBox lays out in a box of boxW by boxH units; unit scales the
// name and figure thresholds, which are in landscape map units.
func layoutBox(tiles []Tile, order []SectorDef, perSector int, sectorHref func(key string) string, boxW, boxH, head, unit float64) []Sector {
	by := map[string][]Tile{}
	for _, t := range tiles {
		by[t.SectorKey] = append(by[t.SectorKey], t)
	}
	var shown []Sector
	var weights []float64
	for _, sc := range order {
		ts := by[sc.Key]
		if len(ts) == 0 {
			continue
		}
		if perSector > 0 && len(ts) > perSector {
			ts = ts[:perSector]
		}
		sum, wsum, wmove := 0.0, 0.0, 0.0
		for _, t := range ts {
			sum += t.weight
			if t.hasVal {
				wsum += t.SortISK
				wmove += t.SortISK * t.metric
			}
		}
		out := Sector{Key: sc.Key, Label: sc.Label, Tiles: ts}
		if sectorHref != nil {
			out.Href = sectorHref(sc.Key)
		}
		if wsum > 0 {
			out.Change, out.Dir = signed(wmove/wsum, "%"), dir(wmove/wsum)
		}
		shown = append(shown, out)
		weights = append(weights, sum)
	}
	boxes := squarify(weights, rect{W: boxW, H: boxH})
	for i := range shown {
		b := boxes[i]
		shown[i].Left, shown[i].Top = pct(b.X, boxW), pct(b.Y, boxH)
		shown[i].W, shown[i].H = pct(b.W, boxW), pct(b.H, boxH)
		inner := rect{W: b.W, H: math.Max(b.H-head, 0.1)}
		tw := make([]float64, len(shown[i].Tiles))
		for k, t := range shown[i].Tiles {
			tw[k] = t.weight
		}
		for k, r := range squarify(tw, inner) {
			t := &shown[i].Tiles[k]
			t.Left, t.Top = pct(r.X, inner.W), pct(r.Y, inner.H)
			t.W, t.H = pct(r.W, inner.W), pct(r.H, inner.H)
			// In map units: about 7 by 3.4 holds a name (clipped to two
			// lines), 4.5 by 1.8 a figure.
			t.ShowName = r.W >= 7*unit && r.H >= 3.4*unit
			t.ShowFigures = r.W >= 4.5*unit && r.H >= 1.8*unit
		}
	}
	return shown
}

// heatClass buckets a move into one of six steps each way of the
// legend's limit; a move under 4% of the limit is flat, no figure none.
func heatClass(v, limit float64, has bool) string {
	if !has || limit <= 0 {
		return "hm-none"
	}
	t := math.Max(-1, math.Min(1, v/limit))
	if math.Abs(t) < 0.04 {
		return "hm-flat"
	}
	step := int(math.Ceil(math.Abs(t) * 6))
	if t > 0 {
		return "hm-up-" + strconv.Itoa(step)
	}
	return "hm-dn-" + strconv.Itoa(step)
}

// signed is a figure with its sign, a move that rounds to zero unsigned.
func signed(v float64, unit string) string {
	if math.Abs(v) < 0.05 {
		return "0.0" + unit
	}
	return fmt.Sprintf("%+.1f", v) + unit
}

func sigmaText(v float64) string { return signed(v, " sigma") }

func metricText(key string, v float64) string {
	if key == "sigma" {
		return sigmaText(v)
	}
	return signed(v, "%")
}

func pctText(v sql.NullFloat64) string {
	if !v.Valid {
		return ""
	}
	return signed(v.Float64, "%")
}

func dir(v float64) string {
	switch {
	case v >= 0.05:
		return "up"
	case v <= -0.05:
		return "down"
	}
	return ""
}

func dirNull(v sql.NullFloat64) string {
	if !v.Valid {
		return ""
	}
	return dir(v.Float64)
}

func iskOrBlank(v float64) string {
	if v <= 0 {
		return ""
	}
	return esi.FormatISK(v)
}

func pct(v, of float64) float64 {
	if of <= 0 {
		return 0
	}
	return math.Round(v/of*10000) / 100
}
