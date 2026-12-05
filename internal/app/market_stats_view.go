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
	BestSell   string      // esi.FormatISK of AskBest, "" when the hub lists no sell order
	BestBuy    string      // esi.FormatISK of BidBest, "" when the hub has no real buy order
	Age        string      // "12 minutes ago", "" when HasData is false
	At         time.Time   // the time Age counts from
	Source     string      // fallbackSourceLabel on fallback rows, "Global" on global-book rows, "" on our own
	Market     bool        // the market page shows this region; the all-regions table may also list others
	Chg7       trendFigure // Value against its daily close 7 days before
	ask        float64     // AskBest, for the all-regions order
}

// regionPriceRow fills a regions-table row's figures from the region's
// ItemPrice. close7 is the region's daily Mark close 7 days before (0
// when none); sweptAt the region's latest sweep stamp, when later than
// the row's own.
func regionPriceRow(row *marketRegionStatRow, ip pricing.ItemPrice, chg7 sql.NullFloat64, sweptAt, now time.Time) bool {
	if ip.Mark <= 0 && ip.AskBest <= 0 && ip.BidBest <= 0 {
		return false
	}
	row.HasData = true
	if ip.Mark > 0 {
		row.Value = esi.FormatISK(ip.Mark)
	}
	if ip.Source != pricing.SourceOutsideFallback {
		// Top of book at the hub; a joke bid (pricing.BuySideEmpty) is
		// no buyer and shows as none.
		if ip.AskBest > 0 {
			row.BestSell, row.ask = esi.FormatISK(ip.AskBest), ip.AskBest
		}
		if ip.BidBest > 0 && !pricing.BuySideEmpty(ip) {
			row.BestBuy = esi.FormatISK(ip.BidBest)
		}
	} else {
		row.Source = fallbackSourceLabel
	}
	if chg7.Valid && ip.Mark > 0 {
		row.Chg7 = newTrendFigure(chg7)
	}
	asOf := ip.UpdatedAt
	if sweptAt.After(asOf) {
		asOf = sweptAt
	}
	row.Age, row.At = ageText(now, asOf), asOf
	return true
}

// valueChanges7 reads typeID's stored 7-day value change in each of
// regionIDs (market_value_moves chg_7d: the live value against its
// daily close 7-9 days back), one bounded read.
func (app *Application) valueChanges7(ctx context.Context, typeID int64, regionIDs []int64, now time.Time) map[int64]sql.NullFloat64 {
	out := make(map[int64]sql.NullFloat64, len(regionIDs))
	if len(regionIDs) == 0 {
		return out
	}
	rows, err := app.queries.ListMarketValueMovesByType(ctx, db.ListMarketValueMovesByTypeParams{
		TypeID: typeID, RegionIds: regionIDs,
	})
	if err != nil {
		logging.Errorf("market: value moves for type %d: %v", typeID, err)
		return out
	}
	for _, r := range rows {
		out[r.RegionID] = r.Chg7d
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
	closes := app.valueChanges7(ctx, item.TypeID, ids, now)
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
			row.Source = "Global"
		}
		item.RegionStats = append(item.RegionStats, row)
	}
	// A global-market type (PLEX) has one book for every hub: one
	// "Global" row instead of the same figures once per hub region.
	allGlobal := len(item.RegionStats) > 0
	for _, r := range item.RegionStats {
		if r.Source != "Global" {
			allGlobal = false
			break
		}
	}
	if allGlobal {
		row := item.RegionStats[0]
		row.RegionID, row.RegionName, row.Source = globalMarketRegion, "Global", ""
		row.Active = item.RegionID == globalMarketRegion
		item.RegionStats = append(item.RegionStats[:0], row)
	}
}
