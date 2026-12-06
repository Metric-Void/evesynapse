package heatmap

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

// The map's own units: a 16 by 9 box the layout runs in, and the share
// of a sector's height its header band takes, so tiles lay out in the
// space under it.
const (
	mapW, mapH   = 160.0, 90.0
	headerUnits  = 3.2
	tilesPerFull = 12 // tiles per sector on the full map
	tilesZoomed  = 30 // tiles in one zoomed sector (the stored top)
	shockSigma   = 2.5
)

// sector is one of the map's groups, in display order.
type sector struct{ Key, Label string }

var sectors = []sector{
	{"plex", "PLEX & Skills"},
	{"minerals", "Minerals"},
	{"ships", "Ships"},
	{"pi_fuel", "PI & Fuel"},
	{"moon", "Moon & Reactions"},
	{"modules", "Modules & Implants"},
}

// presets are the sector sets the page offers; watch reads the
// signed-in pilot's watchlist instead of the stored tops.
var presets = []struct{ Key, Label string }{
	{"all", "Full Economy"},
	{"industry", "Industry"},
	{"ships", "Ships"},
	{"plex", "PLEX & Skills"},
	{"watch", "Watchlist"},
}

var presetSectors = map[string][]string{
	"industry": {"minerals", "pi_fuel", "moon"},
	"ships":    {"ships"},
	"plex":     {"plex"},
}

// metrics color the tiles; limit is the move that takes the full color.
var metrics = []struct {
	Key, Label string
	limit      float64
}{
	{"1d", "1D", 6},
	{"7d", "7D", 15},
	{"30d", "30D", 15},
	{"vwap", "vs VWAP (30d)", 15},
	{"sigma", "Sigma (σ)", 3.5},
}

var sizes = []struct{ Key, Label string }{
	{"isk", "ISK traded (7d)"},
	{"depth", "Depth (ISK)"},
	{"equal", "Equal size"},
}

// Choice is one option of a page control, its link and whether it is on.
type Choice struct {
	Key, Label, Href string
	Active           bool
}

// Tile is one item on the map and its row in the table.
type Tile struct {
	TypeID      int64
	Name        string
	Sector      string // the sector's label
	SectorKey   string
	Href        string // the item's market page in this region
	PickHref    string // this page with the item open in the inspector
	Picked      bool
	Value       string // the colored figure: "+3.4%" or "+2.8σ"
	Heat        string // the color class: hm-up-3, hm-dn-1, hm-flat
	Shock       bool   // a move of 2.5σ or more, or sell supply down by half
	ShockText   string // why, for the badge and the inspector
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
	SortMetric  float64
	SortISK     float64

	metric float64
	weight float64
	hasVal bool
}

// Sector is one laid-out sector box and its tiles.
type Sector struct {
	Key, Label string
	Href       string // zoom into this sector
	Change     string // the sector's ISK-weighted move on the chosen metric
	Dir        string
	Left, Top  float64 // percent of the map
	W, H       float64
	Tiles      []Tile
}

// View is the /market/heatmap/ page body.
type View struct {
	RegionID    int64
	RegionName  string
	Picker      module.RegionPicker
	Colors      []Choice
	Sizes       []Choice
	Presets     []Choice
	Views       []Choice
	ColorLabel  string
	Limit       string // the legend's ends: "15%" or "3.5σ"
	Query       string // the filter as typed
	Color       string
	Size        string
	Preset      string
	ViewMode    string // map or table
	Zoom        string // the zoomed sector's label, "" on the full map
	ZoomKey     string
	FullHref    string // back to the full map
	Sectors     []Sector
	Rows        []Tile // every shown tile, for the table and the narrow page
	Summary     string // "35 items, 371.3T ISK traded in 7 days, 6 shock alerts"
	AsOf        string
	HasData     bool
	SignedIn    bool
	WatchEmpty  bool // the watchlist preset with nothing watched here
	Inspect     *Tile
	CloseHref   string
	Depth       string // the console's depth: "1" with the inspector open
	FilterParam string
}

func choiceKey(q map[string][]string, name, fallback string, allowed func(string) bool) string {
	if v := module.QueryValue(q, name); v != "" && allowed(v) {
		return v
	}
	return fallback
}

func (p *page) buildView(ctx context.Context, q map[string][]string) *View {
	regionID := p.deps.DefaultMarketRegion()
	if raw := module.QueryValue(q, "region"); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if _, ok := p.deps.MarketHubName(id); ok {
				regionID = id
			}
		}
	}
	regionName, _ := p.deps.MarketHubName(regionID)
	v := &View{RegionID: regionID, RegionName: regionName}
	v.Color = choiceKey(q, "color", "7d", func(s string) bool {
		for _, m := range metrics {
			if m.Key == s {
				return true
			}
		}
		return false
	})
	v.Size = choiceKey(q, "size", "isk", func(s string) bool { return s == "isk" || s == "depth" || s == "equal" })
	v.Preset = choiceKey(q, "set", "all", func(s string) bool {
		for _, pr := range presets {
			if pr.Key == s {
				return true
			}
		}
		return false
	})
	v.ViewMode = choiceKey(q, "view", "map", func(s string) bool { return s == "map" || s == "table" })
	v.ZoomKey = choiceKey(q, "sector", "", func(s string) bool {
		for _, sc := range sectors {
			if sc.Key == s {
				return true
			}
		}
		return false
	})
	v.Query = strings.TrimSpace(module.QueryValue(q, "q"))
	userID := p.deps.UserID(ctx)
	v.SignedIn = userID != 0

	// Every link keeps the page's other choices.
	state := url.Values{}
	state.Set("region", strconv.FormatInt(regionID, 10))
	set := func(k, val, def string) {
		if val != "" && val != def {
			state.Set(k, val)
		}
	}
	set("color", v.Color, "7d")
	set("size", v.Size, "isk")
	set("set", v.Preset, "all")
	set("view", v.ViewMode, "map")
	set("sector", v.ZoomKey, "")
	set("q", v.Query, "")
	href := func(k, val, def string) string {
		s := url.Values{}
		for key, vals := range state {
			s[key] = vals
		}
		s.Del("pick")
		if val == "" || val == def {
			s.Del(k)
		} else {
			s.Set(k, val)
		}
		return "/market/heatmap/?" + s.Encode()
	}
	v.Picker = module.RegionPicker{Picks: p.deps.RegionPicks(ctx, hubIDs(p.deps), regionID, func(id int64) string { return href("region", strconv.FormatInt(id, 10), "") })}
	var limit float64
	for _, m := range metrics {
		v.Colors = append(v.Colors, Choice{Key: m.Key, Label: m.Label, Href: href("color", m.Key, "7d"), Active: m.Key == v.Color})
		if m.Key == v.Color {
			v.ColorLabel, limit = m.Label, m.limit
		}
	}
	if v.Color == "sigma" {
		v.Limit = fmt.Sprintf("%.1fσ", limit)
	} else {
		v.Limit = fmt.Sprintf("%.0f%%", limit)
	}
	for _, s := range sizes {
		v.Sizes = append(v.Sizes, Choice{Key: s.Key, Label: s.Label, Href: href("size", s.Key, "isk"), Active: s.Key == v.Size})
	}
	for _, pr := range presets {
		if pr.Key == "watch" && !v.SignedIn {
			continue
		}
		ch := Choice{Key: pr.Key, Label: pr.Label, Active: pr.Key == v.Preset}
		s := url.Values{}
		for key, vals := range state {
			s[key] = vals
		}
		s.Del("sector")
		if pr.Key == "all" {
			s.Del("set")
		} else {
			s.Set("set", pr.Key)
		}
		ch.Href = "/market/heatmap/?" + s.Encode()
		v.Presets = append(v.Presets, ch)
	}
	v.Views = []Choice{
		{Key: "map", Label: "Map", Href: href("view", "map", "map"), Active: v.ViewMode == "map"},
		{Key: "table", Label: "Table", Href: href("view", "table", "map"), Active: v.ViewMode == "table"},
	}
	v.FullHref = href("sector", "", "")

	tiles, asOf := p.readTiles(ctx, regionID, userID, v)
	v.HasData = len(tiles) > 0 || v.Preset == "watch"
	if !asOf.IsZero() {
		v.AsOf = "Figures as of " + asOf.UTC().Format("Jan 2, 15:04") + " UTC"
	}

	// Filter, color and group.
	needle := strings.ToLower(v.Query)
	labelOf := map[string]string{}
	for _, sc := range sectors {
		labelOf[sc.Key] = sc.Label
	}
	bySector := map[string][]Tile{}
	shocks := 0
	totalISK := 0.0
	pick, _ := strconv.ParseInt(module.QueryValue(q, "pick"), 10, 64)
	for _, t := range tiles {
		if needle != "" && !strings.Contains(strings.ToLower(t.Name), needle) && !strings.Contains(strings.ToLower(t.Sector), needle) {
			continue
		}
		t.Heat = heatClass(t.metric, limit, t.hasVal)
		s := url.Values{}
		for key, vals := range state {
			s[key] = vals
		}
		s.Set("pick", strconv.FormatInt(t.TypeID, 10))
		t.PickHref = "/market/heatmap/?" + s.Encode()
		t.Picked = t.TypeID == pick
		switch v.Size {
		case "equal":
			t.weight = 1
		case "depth":
			t.weight = math.Max(t.weight, 1)
		}
		if t.Shock {
			shocks++
		}
		totalISK += t.SortISK
		key := t.SectorKey
		if v.Preset == "watch" && key == "" {
			key = "watch"
		}
		bySector[key] = append(bySector[key], t)
		v.Rows = append(v.Rows, t)
		if t.Picked {
			tt := t
			v.Inspect = &tt
		}
	}
	v.Summary = fmt.Sprintf("%s, %s ISK traded in 7 days, %s",
		humanize.Plural(len(v.Rows), "item"), humanize.ISKCompact(totalISK), humanize.Plural(shocks, "shock alert"))

	// Lay the sectors out by their summed weight, then each sector's
	// tiles in the space under its header band.
	order := sectors
	if v.Preset == "watch" {
		order = append([]sector{{"watch", "Watchlist"}}, sectors...)
		labelOf["watch"] = "Watchlist"
	}
	var shown []Sector
	var weights []float64
	for _, sc := range order {
		ts := bySector[sc.Key]
		if len(ts) == 0 {
			continue
		}
		if v.ZoomKey != "" && sc.Key != v.ZoomKey {
			continue
		}
		limitN := tilesPerFull
		if v.ZoomKey != "" {
			limitN = tilesZoomed
		}
		if len(ts) > limitN {
			ts = ts[:limitN]
		}
		sum, wsum, wmove := 0.0, 0.0, 0.0
		for _, t := range ts {
			sum += t.weight
			if t.hasVal {
				wsum += t.SortISK
				wmove += t.SortISK * t.metric
			}
		}
		out := Sector{Key: sc.Key, Label: sc.Label, Tiles: ts, Href: href("sector", sc.Key, "")}
		if sc.Key == "watch" {
			out.Href = ""
		}
		if wsum > 0 {
			move := wmove / wsum
			out.Change, out.Dir = metricText(v.Color, move), dir(move)
		}
		shown = append(shown, out)
		weights = append(weights, sum)
	}
	if v.ZoomKey != "" {
		v.Zoom = labelOf[v.ZoomKey]
	}
	boxes := squarify(weights, rect{W: mapW, H: mapH})
	for i := range shown {
		b := boxes[i]
		shown[i].Left, shown[i].Top = pct(b.X, mapW), pct(b.Y, mapH)
		shown[i].W, shown[i].H = pct(b.W, mapW), pct(b.H, mapH)
		inner := rect{W: b.W, H: math.Max(b.H-headerUnits, 0.1)}
		tw := make([]float64, len(shown[i].Tiles))
		for k, t := range shown[i].Tiles {
			tw[k] = t.weight
		}
		for k, r := range squarify(tw, inner) {
			t := &shown[i].Tiles[k]
			t.Left, t.Top = pct(r.X, inner.W), pct(r.Y, inner.H)
			t.W, t.H = pct(r.W, inner.W), pct(r.H, inner.H)
			// In map units: about 11 by 4 holds a name, 7 by 2.6 a figure.
			t.ShowName = r.W >= 11 && r.H >= 4.5
			t.ShowFigures = r.W >= 7 && r.H >= 2.6
		}
	}
	v.Sectors = shown
	v.WatchEmpty = v.Preset == "watch" && len(v.Rows) == 0
	v.FilterParam = v.Query
	if v.Inspect != nil {
		s := url.Values{}
		for key, vals := range state {
			s[key] = vals
		}
		v.CloseHref = "/market/heatmap/?" + s.Encode()
		v.Depth = "1"
	}
	return v
}

// readTiles loads the stored tiles (or the watchlist's) and makes them
// display-ready for the chosen color and size.
func (p *page) readTiles(ctx context.Context, regionID, userID int64, v *View) ([]Tile, time.Time) {
	var out []Tile
	var asOf time.Time
	labelOf := map[string]string{}
	for _, sc := range sectors {
		labelOf[sc.Key] = sc.Label
	}
	keep := map[string]bool{}
	for _, k := range presetSectors[v.Preset] {
		keep[k] = true
	}
	maxRank := int32(tilesPerFull)
	if v.ZoomKey != "" {
		maxRank = tilesZoomed
	}
	add := func(typeID int64, name, sectorKey string, mark, sell, buy float64, c1, c7, c30 sql.NullFloat64, vwap float64,
		vol, sigma sql.NullFloat64, isk, depth float64, supplyDown bool) {
		t := Tile{TypeID: typeID, Name: name, SectorKey: sectorKey, Sector: labelOf[sectorKey], SortISK: isk}
		if t.Sector == "" {
			t.Sector = "Other"
		}
		t.Href = fmt.Sprintf("/market/?type=%d&region=%d", typeID, regionID)
		t.Mark, t.MarkShort = esi.FormatISK(mark), humanize.ISKCompact(mark)
		t.BestSell, t.BestBuy = iskOrBlank(sell), iskOrBlank(buy)
		t.Chg1d, t.Dir1d = pctText(c1), dirNull(c1)
		t.Chg7d, t.Dir7d = pctText(c7), dirNull(c7)
		t.Chg30d, t.Dir30d = pctText(c30), dirNull(c30)
		var vs sql.NullFloat64
		if vwap > 0 {
			vs = sql.NullFloat64{Float64: (mark - vwap) / vwap * 100, Valid: true}
		}
		t.VsVWAP, t.DirVWAP = pctText(vs), dirNull(vs)
		if vol.Valid && vol.Float64 > 0 {
			t.Volatility = fmt.Sprintf("%.1f%%", vol.Float64)
		}
		if sigma.Valid {
			t.Sigma, t.DirSigma = fmt.Sprintf("%+.1fσ", sigma.Float64), dir(sigma.Float64)
		}
		t.ISKTraded = humanize.ISKCompact(isk)
		t.Depth = humanize.ISKCompact(depth)
		switch v.Color {
		case "1d":
			t.metric, t.hasVal = c1.Float64, c1.Valid
		case "7d":
			t.metric, t.hasVal = c7.Float64, c7.Valid
		case "30d":
			t.metric, t.hasVal = c30.Float64, c30.Valid
		case "vwap":
			t.metric, t.hasVal = vs.Float64, vs.Valid
		case "sigma":
			t.metric, t.hasVal = sigma.Float64, sigma.Valid
		}
		if t.hasVal {
			t.Value = metricText(v.Color, t.metric)
			t.SortMetric = t.metric
		}
		var why []string
		if sigma.Valid && math.Abs(sigma.Float64) >= shockSigma {
			why = append(why, fmt.Sprintf("Today's move is %+.1fσ against its Volatility (30d).", sigma.Float64))
		}
		if supplyDown {
			why = append(why, "Sell-side supply fell by half or more against its 7-day level.")
		}
		t.Shock, t.ShockText = len(why) > 0, strings.Join(why, " ")
		t.weight = isk
		if v.Size == "depth" {
			t.weight = depth
		}
		out = append(out, t)
	}
	if v.Preset == "watch" {
		if userID == 0 {
			return nil, asOf
		}
		rows, err := p.queries.ListMarketSectorHeatWatched(ctx, db.ListMarketSectorHeatWatchedParams{RegionID: regionID, UserID: userID})
		if err != nil {
			logging.Errorf("heatmap: watchlist tiles for region %d: %v", regionID, err)
			return nil, asOf
		}
		for _, r := range rows {
			sig := sql.NullFloat64{Float64: r.Sigma1d, Valid: r.Volatility30d.Valid && r.Volatility30d.Float64 > 0 && r.Chg1d.Valid}
			add(r.TypeID, r.Name, "", r.Mark, r.BestSell, r.BestBuy, r.Chg1d, r.Chg7d, r.Chg30d, r.Vwap30d, r.Volatility30d, sig, r.IskTraded7d, r.DepthIsk, r.SupplyDown)
		}
		return out, asOf
	}
	rows, err := p.queries.ListMarketSectorHeat(ctx, db.ListMarketSectorHeatParams{RegionID: regionID, MaxRank: maxRank})
	if err != nil {
		logging.Errorf("heatmap: tiles for region %d: %v", regionID, err)
		return nil, asOf
	}
	for _, r := range rows {
		if len(keep) > 0 && !keep[r.Sector] {
			continue
		}
		if r.UpdatedAt.After(asOf) {
			asOf = r.UpdatedAt
		}
		add(r.TypeID, r.Name, r.Sector, r.Mark, r.BestSell, r.BestBuy, r.Chg1d, r.Chg7d, r.Chg30d, r.Vwap30d, r.Volatility30d, r.Sigma1d, r.IskTraded7d, r.DepthIsk, r.SupplyDown)
	}
	return out, asOf
}

func hubIDs(deps module.Deps) []int64 {
	out := make([]int64, 0, len(deps.MarketRegions()))
	for _, r := range deps.MarketRegions() {
		out = append(out, r.ID)
	}
	return out
}

// heatClass buckets a move into one of six steps each way of the
// legend's limit; a move under 4% of the limit, or no figure, is flat.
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

func metricText(color string, v float64) string {
	if color == "sigma" {
		return fmt.Sprintf("%+.1fσ", v)
	}
	return fmt.Sprintf("%+.1f%%", v)
}

func pctText(v sql.NullFloat64) string {
	if !v.Valid {
		return ""
	}
	return fmt.Sprintf("%+.1f%%", v.Float64)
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
