package heatmap

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/app/sectorheat"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

const (
	tilesPerFull = 12 // tiles per sector on the full map
	tilesZoomed  = 30 // tiles in one zoomed sector (the stored top)
)

// presets are the sector sets the page offers; watch reads the
// signed-in pilot's watchlist instead of the stored tops.
var presets = []struct{ Key, Label string }{
	{"all", "Full Economy"},
	{"industry", "Industry"},
	{"ships", "Ships"},
	{"plex", "PLEX & Skills"},
	{"watch", "Watchlist"},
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

// View is the /market/heatmap/ page body. The map fields (Sectors,
// ColorLabel, Limit) feed the shared "sectorheat-map" partial.
type View struct {
	RegionID   int64
	RegionName string
	Picker     module.RegionPicker
	Colors     []Choice
	Sizes      []Choice
	Presets    []Choice
	Views      []Choice
	ColorLabel string
	Limit      string // the legend's ends: "15%" or "3.5 sigma"
	SizeLabel  string
	Query      string // the filter as typed
	Color      string
	Size       string
	Preset     string
	ViewMode   string // map or table
	Zoom       string // the zoomed sector's label, "" on the full map
	ZoomKey    string
	FullHref   string // back to the full map
	Sectors    []sectorheat.Sector
	Map        sectorheat.Map
	Rows       []sectorheat.Tile // every shown tile, for the table and the narrow page
	Summary    string            // "35 items, 371.3T ISK traded in 7 days, 6 shock alerts"
	AsOf       string
	HasData    bool
	SignedIn   bool
	WatchEmpty bool // the watchlist preset with nothing watched here
	Inspect    *sectorheat.Tile
	CloseHref  string
	Depth      string // the console's depth: "1" for the map, "2" with the inspector open
	// The map's settings: PLEX and the skill injectors can be hidden
	// (hide=plex, hide=injectors), so the rest of a hub gets the room.
	// Hide lists the keys set; SettingsOpen shows the settings form in
	// the page (the settings link without JavaScript); AllHidden is a
	// view the settings emptied.
	HidePLEX      bool
	HideInjectors bool
	Hide          []string
	HideLabel     string   // the settings control's note: "PLEX and injectors hidden"
	HideParams    []string // what links carry: nil for the default (both hidden), else the keys or "none"
	SettingsOpen  bool
	SettingsHref  string
	AllHidden     bool
	// Share is the share dialog: the map's card as the filters draw it
	// and the page's link with those filters; CardPath is that card,
	// the page's og:image.
	Share    *module.ShareCard
	CardPath string
}

func choiceKey(q map[string][]string, name, fallback string, allowed func(string) bool) string {
	if v := module.QueryValue(q, name); v != "" && allowed(v) {
		return v
	}
	return fallback
}

// parseHide reads the map's hide settings (hide=plex, hide=injectors,
// repeated or comma-joined; hide=none shows both): what is hidden, and
// the known keys in a fixed order. With no hide at all both are hidden:
// PLEX and the skill injectors trade over half of a hub's ISK.
func parseHide(q map[string][]string) (plex, injectors bool, keys []string) {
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

// hideParams is what links carry for a set of hidden keys: nothing for
// the default (both hidden), else the keys, or "none" to show both.
func hideParams(keys []string) []string {
	switch len(keys) {
	case 2:
		return nil
	case 0:
		return []string{"none"}
	}
	return keys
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
	v.Color = sectorheat.MetricByKey(module.QueryValue(q, "color")).Key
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
	v.ZoomKey = choiceKey(q, "sector", "", func(s string) bool { return sectorheat.Label(s) != "Other" })
	v.Query = strings.TrimSpace(module.QueryValue(q, "q"))
	v.HidePLEX, v.HideInjectors, v.Hide = parseHide(q)
	switch {
	case v.HidePLEX && v.HideInjectors:
		v.HideLabel = "PLEX and injectors hidden"
	case v.HidePLEX:
		v.HideLabel = "PLEX hidden"
	case v.HideInjectors:
		v.HideLabel = "Injectors hidden"
	}
	v.SettingsOpen = module.QueryValue(q, "settings") == "1"
	userID := p.deps.UserID(ctx)
	v.SignedIn = userID != 0
	if v.Preset == "watch" && !v.SignedIn {
		v.Preset = "all"
	}

	// Every link keeps the page's other choices.
	state := url.Values{}
	state.Set("region", strconv.FormatInt(regionID, 10))
	keep := func(k, val, def string) {
		if val != "" && val != def {
			state.Set(k, val)
		}
	}
	keep("color", v.Color, "7d")
	keep("size", v.Size, "isk")
	keep("set", v.Preset, "all")
	keep("view", v.ViewMode, "map")
	keep("sector", v.ZoomKey, "")
	keep("q", v.Query, "")
	v.HideParams = hideParams(v.Hide)
	if v.HideParams != nil {
		state["hide"] = append([]string(nil), v.HideParams...)
	}
	link := func(change func(url.Values)) string {
		s := url.Values{}
		for key, vals := range state {
			s[key] = append([]string(nil), vals...)
		}
		change(s)
		return "/market/heatmap/?" + s.Encode()
	}
	set := func(k, val, def string) string {
		return link(func(s url.Values) {
			if val == "" || val == def {
				s.Del(k)
			} else {
				s.Set(k, val)
			}
		})
	}
	v.Picker = module.RegionPicker{Picks: p.deps.RegionPicks(ctx, hubIDs(p.deps), regionID, func(id int64) string { return set("region", strconv.FormatInt(id, 10), "") })}
	metric := sectorheat.MetricByKey(v.Color)
	v.ColorLabel, v.Limit = metric.Label, metric.LimitText()
	for _, m := range sectorheat.Metrics {
		v.Colors = append(v.Colors, Choice{Key: m.Key, Label: m.Label, Href: set("color", m.Key, "7d"), Active: m.Key == v.Color})
	}
	for _, s := range sizes {
		v.Sizes = append(v.Sizes, Choice{Key: s.Key, Label: s.Label, Href: set("size", s.Key, "isk"), Active: s.Key == v.Size})
		if s.Key == v.Size {
			v.SizeLabel = s.Label
		}
	}
	for _, pr := range presets {
		if pr.Key == "watch" && !v.SignedIn {
			continue
		}
		key := pr.Key
		v.Presets = append(v.Presets, Choice{Key: key, Label: pr.Label, Active: key == v.Preset, Href: link(func(s url.Values) {
			s.Del("sector")
			if key == "all" {
				s.Del("set")
			} else {
				s.Set("set", key)
			}
		})})
	}
	v.Views = []Choice{
		{Key: "map", Label: "Map", Href: set("view", "map", "map"), Active: v.ViewMode == "map"},
		{Key: "table", Label: "Table", Href: set("view", "table", "map"), Active: v.ViewMode == "table"},
	}
	v.FullHref = set("sector", "", "")
	v.SettingsHref = set("settings", "1", "")
	// The share link and its card carry the map's filters (not the
	// typed filter, the view or a pick; a watchlist is a pilot's own).
	share := url.Values{}
	share.Set("region", strconv.FormatInt(regionID, 10))
	for _, k := range []string{"color", "size", "set", "sector"} {
		if val := state.Get(k); val != "" && !(k == "set" && val == "watch") {
			share.Set(k, val)
		}
	}
	if v.HideParams != nil {
		share["hide"] = append([]string(nil), v.HideParams...)
	}
	sharePath := "/market/heatmap/?" + share.Encode()
	v.CardPath = "/market/heatmap/card.png?" + share.Encode()
	slug := strings.ToLower(strings.ReplaceAll(regionName, " ", "-"))
	v.Share = &module.ShareCard{
		ID: "hm-share", Title: "Share this heatmap",
		Lead:  "The map as it is set now: region, coloring, size and preset. The link opens the same view.",
		Image: v.CardPath, Download: v.CardPath + "&download=1", Width: 1200, Height: 630,
		Alt: "Sector heatmap of " + regionName, Link: sharePath, FileName: "evesynapse-hmap-" + slug + ".png",
		URL: p.deps.SiteURL(sharePath),
	}

	inputs, asOf := p.readInputs(ctx, regionID, userID, v)
	v.HasData = len(inputs) > 0 || v.Preset == "watch"
	if !asOf.IsZero() {
		v.AsOf = "Figures as of " + asOf.UTC().Format("Jan 2, 15:04") + " UTC"
	}

	needle := strings.ToLower(v.Query)
	pick, _ := strconv.ParseInt(module.QueryValue(q, "pick"), 10, 64)
	var tiles []sectorheat.Tile
	shocks, totalISK, hidden := 0, 0.0, 0
	for _, in := range inputs {
		if sectorheat.Hidden(in, v.HidePLEX, v.HideInjectors) {
			hidden++
			continue
		}
		if v.Preset == "watch" {
			in.SectorKey = "watch"
		}
		t := sectorheat.NewTile(in, metric, v.Size)
		if v.Preset == "watch" {
			t.Sector = "Watchlist"
		}
		if needle != "" && !strings.Contains(strings.ToLower(t.Name), needle) && !strings.Contains(strings.ToLower(t.Sector), needle) {
			continue
		}
		typeID := t.TypeID
		t.Href = link(func(s url.Values) { s.Set("pick", strconv.FormatInt(typeID, 10)) })
		t.Picked = t.TypeID == pick
		if t.Shock {
			shocks++
		}
		totalISK += t.SortISK
		tiles = append(tiles, t)
		if t.Picked {
			tt := t
			v.Inspect = &tt
		}
	}
	v.Summary = fmt.Sprintf("%s, %s ISK traded in 7 days, %s",
		humanize.Plural(len(tiles), "item"), humanize.ISKCompact(totalISK), humanize.Plural(shocks, "shock alert"))

	order := sectorheat.Sectors
	per := tilesPerFull
	if v.Preset == "watch" {
		order, per = []sectorheat.SectorDef{{Key: "watch", Label: "Watchlist"}}, 60
	}
	if v.ZoomKey != "" {
		order, per = []sectorheat.SectorDef{{Key: v.ZoomKey, Label: sectorheat.Label(v.ZoomKey)}}, tilesZoomed
		v.Zoom = sectorheat.Label(v.ZoomKey)
	}
	sectorHref := func(key string) string {
		if key == "watch" || v.ZoomKey != "" {
			return ""
		}
		return set("sector", key, "")
	}
	v.Sectors = sectorheat.Layout(tiles, order, per, sectorHref)
	// Phones get the map in portrait with the top half of each
	// sector's tiles, so the tiles stay big enough to read and tap.
	tall := sectorheat.LayoutTall(tiles, order, (per+1)/2, sectorHref)
	v.Map = sectorheat.Map{Sectors: v.Sectors, Tall: tall, ColorLabel: v.ColorLabel, Limit: v.Limit, Pick: true}
	// The table lists what the map shows.
	for _, s := range v.Sectors {
		v.Rows = append(v.Rows, s.Tiles...)
	}
	v.WatchEmpty = v.Preset == "watch" && len(v.Rows) == 0 && hidden == 0
	v.AllHidden = len(v.Rows) == 0 && hidden > 0 && needle == ""
	// The console has no directory pane: the map is level 1 and an
	// open item level 2, so a phone (one pane, the reader's level)
	// shows the map, not an empty level 0.
	v.Depth = "1"
	if v.Inspect != nil {
		v.CloseHref = link(func(url.Values) {})
		v.Depth = "2"
	}
	return v
}

// readInputs loads the stored tiles (or the watchlist's) for the view.
func (p *page) readInputs(ctx context.Context, regionID, userID int64, v *View) ([]sectorheat.Input, time.Time) {
	var out []sectorheat.Input
	var asOf time.Time
	if v.Preset == "watch" {
		rows, err := p.queries.ListMarketSectorHeatWatched(ctx, db.ListMarketSectorHeatWatchedParams{RegionID: regionID, UserID: userID})
		if err != nil {
			logging.Errorf("heatmap: watchlist tiles for region %d: %v", regionID, err)
			return nil, asOf
		}
		for _, r := range rows {
			in := sectorheat.Input{TypeID: r.TypeID, Name: r.Name, SectorKey: r.Sector, Mark: r.Mark, BestSell: r.BestSell, BestBuy: r.BestBuy,
				VWAP30d: r.Vwap30d, Chg1d: r.Chg1d, Chg7d: r.Chg7d, Chg30d: r.Chg30d, Volatility: r.Volatility30d,
				ISKTraded: r.IskTraded7d, DepthISK: r.DepthIsk, SupplyDown: r.SupplyDown}
			if r.Volatility30d.Valid && r.Volatility30d.Float64 > 0 && r.Chg1d.Valid {
				in.Sigma.Float64, in.Sigma.Valid = r.Sigma1d, true
			}
			out = append(out, in)
		}
		return out, asOf
	}
	maxRank := int32(tilesPerFull)
	if v.ZoomKey != "" {
		maxRank = tilesZoomed
	}
	keep := map[string]bool{}
	for _, k := range sectorheat.PresetSectors[v.Preset] {
		keep[k] = true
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
		out = append(out, sectorheat.FromRow(r))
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
