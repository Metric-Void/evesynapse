package app

// The Market page's regions strip: one row per hub region for the
// item being looked at, read from the stats the region sweep stores
// (market_region_stats.go). Reading only; nothing here fetches.

import (
	"context"
	"database/sql"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
)

// marketRegionStatRow is one row of the item page's regions table, from
// the region's engine ItemPrice only: Value is Mark, BuyPrice (Ask) what
// buying a typical order costs at the region's hub now, SellsNow (Bid)
// what selling one fetches there now, and Chg7 today's value against its
// daily close 7 days before. A region the engine does not price shows
// "no data yet"; an outside-fallback row shows its value only, labeled.
type marketRegionStatRow struct {
	TypeID     int64 // the item, for the row's links
	RegionID   int64
	RegionName string
	Active     bool        // the region the page is currently showing
	HasData    bool        // the engine prices this type in this region
	Value      string      // esi.FormatISK of Mark, "" when none
	BuyPrice   string      // esi.FormatISK of Ask, "" when the hub lists no sell order
	SellsNow   string      // esi.FormatISK of Bid, "" when the hub has no usable buy order
	Age        string      // "12 minutes ago", "" when HasData is false
	At         time.Time   // the time Age counts from
	Source     string      // fallbackSourceLabel on fallback rows, "Global PLEX market" on global-book rows, "" on our own
	Market     bool        // the market page shows this region; the all-regions table may also list others
	Chg7       trendFigure // Value against its daily close 7 days before
	ask        float64     // Ask, for the all-regions order
}

// regionPriceRow fills a regions-table row's figures from the region's
// ItemPrice. close7 is the region's daily Mark close 7 days before (0
// when none); sweptAt the region's latest sweep stamp, when later than
// the row's own.
func regionPriceRow(row *marketRegionStatRow, ip pricing.ItemPrice, close7 float64, sweptAt, now time.Time) bool {
	if ip.Mark <= 0 && ip.Ask <= 0 && ip.Bid <= 0 {
		return false
	}
	row.HasData = true
	if ip.Mark > 0 {
		row.Value = esi.FormatISK(ip.Mark)
	}
	if ip.Source != pricing.SourceOutsideFallback {
		if ip.Ask > 0 {
			row.BuyPrice, row.ask = esi.FormatISK(ip.Ask), ip.Ask
		}
		if ip.Bid > 0 {
			row.SellsNow = esi.FormatISK(ip.Bid)
		}
	} else {
		row.Source = fallbackSourceLabel
	}
	if close7 > 0 && ip.Mark > 0 {
		row.Chg7 = newTrendFigure(sql.NullFloat64{Float64: (ip.Mark/close7 - 1) * 100, Valid: true})
	}
	asOf := ip.UpdatedAt
	if sweptAt.After(asOf) {
		asOf = sweptAt
	}
	row.Age, row.At = ageText(now, asOf), asOf
	return true
}

// markCloses7 reads typeID's daily Mark close 7 days before now in each
// of regionIDs: one bounded read (a primary-key lookup per region).
func (app *Application) markCloses7(ctx context.Context, typeID int64, regionIDs []int64, now time.Time) map[int64]float64 {
	out := make(map[int64]float64, len(regionIDs))
	if len(regionIDs) == 0 {
		return out
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -7)
	rows, err := app.queries.ListMarketItemPriceMarksAt(ctx, db.ListMarketItemPriceMarksAtParams{
		RegionIds: regionIDs, TypeID: typeID, PriceDate: day,
	})
	if err != nil {
		logging.Errorf("market: value closes for type %d: %v", typeID, err)
		return out
	}
	for _, r := range rows {
		out[r.RegionID] = r.Mark
	}
	return out
}

// attachRegionStats fills an item view's hub-regions table from the
// engine's stored ItemPrices. Pure database read: the table never
// triggers a fetch; regions the engine does not price render as "no
// data yet".
func (app *Application) attachRegionStats(ctx context.Context, item *marketItem) {
	if item == nil {
		return
	}
	ipByRegion := make(map[int64]pricing.ItemPrice)
	if ipRows, err := app.GetItemPricesByType(ctx, item.TypeID); err != nil {
		logging.Errorf("market: item prices for type %d: %v", item.TypeID, err)
	} else {
		for _, ip := range ipRows {
			ipByRegion[int64(ip.RegionID)] = ip
		}
	}
	sweptAt := make(map[int64]time.Time)
	if rows, err := regionStats(app.queries.ListMarketRegionStatsByType(ctx, item.TypeID)); err != nil {
		logging.Errorf("market: region stats for type %d: %v", item.TypeID, err)
	} else {
		for i := range rows {
			sweptAt[rows[i].RegionID] = rows[i].SweptAt
		}
	}
	now := time.Now().UTC()
	ids := make([]int64, 0, len(marketRegions)+1)
	for _, region := range marketRegions {
		ids = append(ids, region.ID)
	}
	ids = append(ids, globalMarketRegion)
	closes := app.markCloses7(ctx, item.TypeID, ids, now)
	item.RegionStats = item.RegionStats[:0]
	for _, region := range marketRegions {
		row := marketRegionStatRow{
			TypeID:     item.TypeID,
			RegionID:   region.ID,
			RegionName: region.Name,
			Market:     true,
			Active:     region.ID == item.RegionID,
		}
		priceRegion := region.ID
		ip, hasIP := ipByRegion[priceRegion]
		if !hasIP {
			if gip, ok := ipByRegion[globalMarketRegion]; ok {
				ip, hasIP, priceRegion = gip, true, globalMarketRegion
			}
		}
		if hasIP && regionPriceRow(&row, ip, closes[priceRegion], sweptAt[priceRegion], now) && priceRegion == globalMarketRegion && row.Source == "" {
			row.Source = "Global PLEX market"
		}
		item.RegionStats = append(item.RegionStats, row)
	}
}
