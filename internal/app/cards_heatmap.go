package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"evesynapse/internal/app/sectorheat"
	"evesynapse/internal/card"
	db "evesynapse/internal/db/sqlc"
)

// heatmapCardParams are the Sector HMAP filters a share card draws: the
// page's own query keys, so a shared link and its image agree. The
// watchlist preset is a pilot's own and draws the full economy.
type heatmapCardParams struct {
	region           int64
	regionName       string
	color, size, set string
	sector           string
	// hidePLEX and hideInjectors follow the page's hide setting, so
	// the card leaves out what the map left out.
	hidePLEX, hideInjectors bool
}

func (app *Application) heatmapCardParamsFrom(q url.Values) heatmapCardParams {
	p := heatmapCardParams{region: app.DefaultMarketRegion(), color: "7d", size: "isk", set: "all"}
	if id, err := strconv.ParseInt(q.Get("region"), 10, 64); err == nil {
		if _, ok := app.MarketHubName(id); ok {
			p.region = id
		}
	}
	p.regionName, _ = app.MarketHubName(p.region)
	p.color = sectorheat.MetricByKey(q.Get("color")).Key
	switch q.Get("size") {
	case "depth", "equal":
		p.size = q.Get("size")
	}
	if _, ok := sectorheat.PresetSectors[q.Get("set")]; ok {
		p.set = q.Get("set")
	}
	if sectorheat.Label(q.Get("sector")) != "Other" {
		p.sector = q.Get("sector")
	}
	p.hidePLEX, p.hideInjectors, _ = sectorheat.ParseHide(q)
	return p
}

// handleHeatmapCard serves the Sector HMAP's share image: the map as the
// filters draw it, under the card's header and wordmark, through the
// shared draw path (one draw per version, the draw cap, the byte cache).
func (app *Application) handleHeatmapCard(w http.ResponseWriter, r *http.Request) {
	p := app.heatmapCardParamsFrom(r.URL.Query())
	perSector := int32(12)
	if p.sector != "" {
		perSector = 30
	}
	rows, err := app.queries.ListMarketSectorHeat(r.Context(), db.ListMarketSectorHeatParams{RegionID: p.region, MaxRank: perSector})
	if err != nil {
		http.Error(w, "card unavailable", http.StatusServiceUnavailable)
		return
	}
	var asOf time.Time
	for _, row := range rows {
		if row.UpdatedAt.After(asOf) {
			asOf = row.UpdatedAt
		}
	}
	key := fmt.Sprintf("hmap:%d:%s:%s:%s:%s:%t:%t", p.region, p.color, p.size, p.set, p.sector, p.hidePLEX, p.hideInjectors)
	sum := sha256.Sum256([]byte(key + "|" + asOf.UTC().Format(time.RFC3339Nano)))
	version := hex.EncodeToString(sum[:12])
	app.serveDrawn(w, r, key, version, 5*time.Minute, func(context.Context) ([]byte, bool, error) {
		data, err := card.HeatmapPNG(heatmapCard(rows, p, asOf))
		return data, true, err
	})
}

// heatmapCard lays the stored tiles out in the card's map box.
func heatmapCard(rows []db.ListMarketSectorHeatRow, p heatmapCardParams, asOf time.Time) card.Heatmap {
	metric := sectorheat.MetricByKey(p.color)
	keep := map[string]bool{}
	for _, k := range sectorheat.PresetSectors[p.set] {
		keep[k] = true
	}
	tiles := make([]sectorheat.Tile, 0, len(rows))
	for _, row := range rows {
		if (len(keep) > 0 && !keep[row.Sector]) || (p.sector != "" && row.Sector != p.sector) {
			continue
		}
		in := sectorheat.FromRow(row)
		if sectorheat.Hidden(in, p.hidePLEX, p.hideInjectors) {
			continue
		}
		tiles = append(tiles, sectorheat.NewTile(in, metric, p.size))
	}
	order := sectorheat.Sectors
	per := 12
	if p.sector != "" {
		order, per = []sectorheat.SectorDef{{Key: p.sector, Label: sectorheat.Label(p.sector)}}, 30
	}
	sectors := sectorheat.LayoutIn(tiles, order, per, nil, card.HeatAreaW, card.HeatAreaH, card.HeatHead)
	h := card.Heatmap{}
	for _, s := range sectors {
		cs := card.HeatSector{Label: s.Label, Change: s.Change, X: s.Left / 100, Y: s.Top / 100, W: s.W / 100, H: s.H / 100}
		switch s.Dir {
		case "up":
			cs.Dir = 1
		case "down":
			cs.Dir = -1
		}
		for _, t := range s.Tiles {
			cs.Tiles = append(cs.Tiles, card.HeatTile{Name: t.Name, Value: t.Value, Mark: t.MarkShort + " ISK", Step: t.Step(), HasValue: t.HasValue(), Shock: t.Shock,
				X: t.Left / 100, Y: t.Top / 100, W: t.W / 100, H: t.H / 100})
		}
		h.Sectors = append(h.Sectors, cs)
	}
	sizeLabel := map[string]string{"isk": "sized by ISK traded (7d)", "depth": "sized by depth", "equal": "equal size"}[p.size]
	where := p.regionName
	if p.sector != "" {
		where += ", " + sectorheat.Label(p.sector)
	}
	h.Caption = where + " · colored by " + metric.Label + " · " + sizeLabel
	if !asOf.IsZero() {
		h.Caption += " · " + asOf.UTC().Format("Jan 2, 15:04") + " UTC"
	}
	return h
}
