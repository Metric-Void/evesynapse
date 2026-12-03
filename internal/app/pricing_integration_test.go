package app

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pricing"
)

// TestPricingIncrementalLayer2Scoping verifies that upserting due history for
// 5 pairs recomputes Layer 2 anchors for ONLY those 5 pairs and updates
// anchorStore in RAM without modifying untouched pairs.
func TestPricingIncrementalLayer2Scoping(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &historyCountTransport{calls: map[[2]int64]int{}})
	ctx := context.Background()
	const region int64 = 10000002
	now := time.Now().UTC()

	app.histMem = newHistoryMem()
	app.anchorStore = newAnchorStore()
	if err := app.loadHistoryMem(ctx); err != nil {
		t.Fatalf("loadHistoryMem: %v", err)
	}

	allTypes := []int64{940001, 940002, 940003, 940004, 940005, 940006, 940007, 940008}
	var seedReads []historyRead
	for _, tid := range allTypes {
		var rows []esi.MarketHistoryDay
		for d := 14; d >= 1; d-- {
			rows = append(rows, esi.MarketHistoryDay{
				Date:       now.AddDate(0, 0, -d).Format(time.DateOnly),
				Highest:    105,
				Lowest:     95,
				Average:    100,
				Volume:     500,
				OrderCount: 15,
			})
		}
		seedReads = append(seedReads, historyRead{key: marketKey{RegionID: region, TypeID: tid}, rows: rows})
	}
	if landed, _ := app.storeHistoryReads(ctx, seedReads); len(landed) != len(allTypes) {
		t.Fatalf("seed reads landed %d, want %d", len(landed), len(allTypes))
	}
	if _, err := app.writeHistoryMem(ctx); err != nil {
		t.Fatalf("write seed: %v", err)
	}

	// Backdate all 8 anchor updated_at timestamps so we can observe exact touches.
	oldStamp := now.Add(-2 * time.Hour).Truncate(time.Second)
	if _, err := conn.ExecContext(ctx, `UPDATE market_history_anchors SET updated_at = $1 WHERE region_id = $2`, oldStamp, region); err != nil {
		t.Fatalf("backdate anchors: %v", err)
	}

	// Upsert a new bar for ONLY the first 5 pairs at a higher price (200 ISK).
	dirtyTypes := allTypes[:5]
	untouchedTypes := allTypes[5:]
	todayStr := now.Format(time.DateOnly)
	var dirtyReads []historyRead
	for _, tid := range dirtyTypes {
		dirtyReads = append(dirtyReads, historyRead{
			key: marketKey{RegionID: region, TypeID: tid},
			rows: []esi.MarketHistoryDay{{
				Date:       todayStr,
				Highest:    210,
				Lowest:     190,
				Average:    200,
				Volume:     800,
				OrderCount: 25,
			}},
		})
	}
	if landed, _ := app.storeHistoryReads(ctx, dirtyReads); len(landed) != len(dirtyTypes) {
		t.Fatalf("dirty reads landed %d, want %d", len(landed), len(dirtyTypes))
	}
	if _, err := app.writeHistoryMem(ctx); err != nil {
		t.Fatalf("write dirty: %v", err)
	}

	for _, tid := range dirtyTypes {
		row, err := q.GetMarketHistoryAnchor(ctx, db.GetMarketHistoryAnchorParams{RegionID: region, TypeID: tid})
		if err != nil {
			t.Fatalf("dirty anchor %d: %v", tid, err)
		}
		if !row.UpdatedAt.After(oldStamp) {
			t.Errorf("dirty type %d updated_at = %v, expected refresh after %v", tid, row.UpdatedAt, oldStamp)
		}
		if row.LastHistoryDate.Format(time.DateOnly) != todayStr {
			t.Errorf("dirty type %d last_history_date = %s, want %s", tid, row.LastHistoryDate.Format(time.DateOnly), todayStr)
		}
		if memAnchor, ok := app.anchorStore.get(region, tid); !ok || memAnchor.LastHistoryDate.Format(time.DateOnly) != todayStr {
			t.Errorf("anchorStore missing refreshed dirty type %d: ok=%v %+v", tid, ok, memAnchor)
		}
	}
	for _, tid := range untouchedTypes {
		row, err := q.GetMarketHistoryAnchor(ctx, db.GetMarketHistoryAnchorParams{RegionID: region, TypeID: tid})
		if err != nil {
			t.Fatalf("untouched anchor %d: %v", tid, err)
		}
		if !row.UpdatedAt.Equal(oldStamp) {
			t.Errorf("untouched type %d updated_at changed from %v to %v", tid, oldStamp, row.UpdatedAt)
		}
		if math.Abs(row.HMid-100) > 1e-9 {
			t.Errorf("untouched type %d h_mid = %v, want 100", tid, row.HMid)
		}
	}
}

// TestPricingDailySnapshotImmutability verifies that snapshotting
// market_item_prices into market_item_price_daily uses ON CONFLICT DO NOTHING
// so historical Killmail valuations never mutate after being recorded.
func TestPricingDailySnapshotImmutability(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	const (
		region int64 = 10000002
		typeID int64 = 941001
	)
	day := time.Date(2026, 11, 20, 0, 10, 0, 0, time.UTC)

	if err := upsertItemPricesTx(ctx, q, region, []pricing.ItemPrice{{
		RegionID: int32(region), TypeID: int32(typeID),
		BuyRef: 950, SellRef: 1050, Mark: 1000,
		RawBestBuy: 950, RawBestSell: 1050,
		HSell: 1050, HBuy: 950, HMid: 1000,
		FlowAlpha: 0.5, SellTrust: 0.9, BuyTrust: 0.9,
		SellNearOrders: 8, BuyNearOrders: 8, DailyVolume14d: 250,
		Confidence: pricing.ConfidenceHigh, Source: pricing.SourceRegionMicrostructure,
		UpdatedAt: day,
	}}, day); err != nil {
		t.Fatalf("seed item price: %v", err)
	}

	n1, err := app.snapshotItemPricesDaily(ctx, day)
	if err != nil || n1 < 1 {
		t.Fatalf("first snapshot: n=%d err=%v", n1, err)
	}

	// Mutate live market_item_prices to 5x the original price and re-snapshot.
	if err := upsertItemPricesTx(ctx, q, region, []pricing.ItemPrice{{
		RegionID: int32(region), TypeID: int32(typeID),
		BuyRef: 4900, SellRef: 5100, Mark: 5000,
		RawBestBuy: 4900, RawBestSell: 5100,
		HSell: 5100, HBuy: 4900, HMid: 5000,
		FlowAlpha: 0.8, SellTrust: 0.95, BuyTrust: 0.95,
		SellNearOrders: 12, BuyNearOrders: 12, DailyVolume14d: 900,
		Confidence: pricing.ConfidenceHigh, Source: pricing.SourceRegionMicrostructure,
		UpdatedAt: day.Add(2 * time.Hour),
	}}, day.Add(2*time.Hour)); err != nil {
		t.Fatalf("mutate item price: %v", err)
	}

	n2, err := app.snapshotItemPricesDaily(ctx, day)
	if err != nil {
		t.Fatalf("second snapshot: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("second snapshot inserted %d rows on same day, want 0", n2)
	}

	daily, err := app.GetDailyPricesAtDate(ctx, region, []int64{typeID}, day)
	if err != nil {
		t.Fatalf("GetDailyPricesAtDate: %v", err)
	}
	got, ok := daily[typeID]
	if !ok {
		t.Fatalf("daily snapshot row missing for type %d", typeID)
	}
	if got.Mark != 1000 || got.SellRef != 1050 || got.BuyRef != 950 {
		t.Errorf("daily snapshot mutated: got mark=%v sell=%v buy=%v, want 1000/1050/950", got.Mark, got.SellRef, got.BuyRef)
	}
}

// TestPricingLowRAMModeParity runs identical history + multi-tier order book
// sweeps (including joke orders and margin-scam buy orders) and verifies that
// ItemPrice, WalkBook, Appraisal, LP Store, Top Stations (open_value and
// trade_worth), and Asset valuations match identically between RAM mode and
// LOW_RAM_MODE=1.
func TestPricingLowRAMModeParity(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const (
		region        int64 = 10000002
		stationID     int64 = 60003760
		systemID      int64 = 30000142
		typeA         int64 = 942001 // liquid multi-tier item with joke order + margin-scam bid
		typeB         int64 = 942002 // LP reward / requirement item
		bpObserved    int64 = 942101 // blueprint with vanished likely-sale copy observations
		bpFormulaOnly int64 = 942102 // T1 BPO with market price and formula inputs only
	)

	makeHistory := func(tid int64, lo, hi, avg float64, vol int64) []esi.MarketHistoryDay {
		rows := make([]esi.MarketHistoryDay, 0, 14)
		for d := 14; d >= 1; d-- {
			rows = append(rows, esi.MarketHistoryDay{
				Date:       now.AddDate(0, 0, -d).Format(time.DateOnly),
				Highest:    hi,
				Lowest:     lo,
				Average:    avg,
				Volume:     vol,
				OrderCount: 20,
			})
		}
		return rows
	}
	orders := []esi.MarketOrder{
		// Type A sells: normal competitive cluster around 100-105 + 1000x joke order
		{OrderID: 1, TypeID: typeA, IsBuyOrder: false, Price: 100, VolumeRemain: 40, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 2, TypeID: typeA, IsBuyOrder: false, Price: 102, VolumeRemain: 60, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 3, TypeID: typeA, IsBuyOrder: false, Price: 104, VolumeRemain: 80, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 4, TypeID: typeA, IsBuyOrder: false, Price: 105, VolumeRemain: 100, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 5, TypeID: typeA, IsBuyOrder: false, Price: 100000, VolumeRemain: 1000, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		// Type A buys: margin-scam bait bid (min_volume 5000 >> Q_buy_target) + real bids
		{OrderID: 6, TypeID: typeA, IsBuyOrder: true, Price: 99, VolumeRemain: 5000, MinVolume: 5000, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 7, TypeID: typeA, IsBuyOrder: true, Price: 92, VolumeRemain: 50, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 8, TypeID: typeA, IsBuyOrder: true, Price: 91, VolumeRemain: 60, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 9, TypeID: typeA, IsBuyOrder: true, Price: 90, VolumeRemain: 80, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 10, TypeID: typeA, IsBuyOrder: true, Price: 89, VolumeRemain: 100, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		// Type B sells & buys
		{OrderID: 11, TypeID: typeB, IsBuyOrder: false, Price: 500, VolumeRemain: 50, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 12, TypeID: typeB, IsBuyOrder: false, Price: 505, VolumeRemain: 50, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 13, TypeID: typeB, IsBuyOrder: false, Price: 510, VolumeRemain: 50, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 14, TypeID: typeB, IsBuyOrder: true, Price: 450, VolumeRemain: 40, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 15, TypeID: typeB, IsBuyOrder: true, Price: 445, VolumeRemain: 60, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		{OrderID: 16, TypeID: typeB, IsBuyOrder: true, Price: 440, VolumeRemain: 60, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
	}

	kExactCopy := pricing.BlueprintKey{TypeID: int32(bpObserved), IsCopy: true, Runs: 10, ME: 10, TE: 20}
	kRunsEst := pricing.BlueprintKey{TypeID: int32(bpObserved), IsCopy: true, Runs: 6, ME: 10, TE: 20}
	kFormulaCopy := pricing.BlueprintKey{TypeID: int32(bpFormulaOnly), IsCopy: true, Runs: 5, ME: 10, TE: 20}
	kFormulaResBPO := pricing.BlueprintKey{TypeID: int32(bpFormulaOnly), IsCopy: false, Runs: 0, ME: 10, TE: 20}
	kUnknownRuns := pricing.BlueprintKey{TypeID: int32(bpFormulaOnly), IsCopy: true, Runs: 0, ME: 10, TE: 20}

	type snapshot struct {
		ipA, ipB     pricing.ItemPrice
		walkSell     pricing.BookWalkResult
		walkBuy      pricing.BookWalkResult
		appraisal    module.Appraisal
		stationOpen  float64
		stationTrade float64
		lpIskPerLP   float64
		bpPrices     map[pricing.BlueprintKey]pricing.ItemPrice
		bpAppraisal  module.Appraisal
	}

	runMode := func(lowRAM bool) snapshot {
		t.Helper()
		app, _, q := buildCorpTestApp(t, &countingTransport{})
		app.cfg.lowRAMMode = lowRAM
		if lowRAM {
			app.histMem = nil
			app.anchorStore = nil
			app.priceStore = nil
			app.blueprintStore = nil
		} else {
			app.histMem = newHistoryMem()
			app.anchorStore = newAnchorStore()
			app.priceStore = newPriceStore()
			app.blueprintStore = newBlueprintStore()
			if err := app.loadHistoryMem(ctx); err != nil {
				t.Fatalf("loadHistoryMem: %v", err)
			}
		}

		// Seed SDE group/types, store corp, and one LP offer so RefreshLPOfferValues resolves cleanly.
		if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_groups (group_id, name, category_id) VALUES (1, 'Materials', 4) ON CONFLICT DO NOTHING`); err != nil {
			t.Fatalf("seed sde_groups: %v", err)
		}
		if _, err := app.db.ExecContext(ctx, `INSERT INTO lp_store_corps (corporation_id, name, offer_count, fetched_at) VALUES (1000001, 'Test Store', 1, $1) ON CONFLICT DO NOTHING`, now); err != nil {
			t.Fatalf("seed lp_store_corps: %v", err)
		}
		for _, item := range []struct {
			id   int64
			name string
		}{{typeA, "Alloy A"}, {typeB, "Reward B"}} {
			if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id) VALUES ($1, $2, 1) ON CONFLICT DO NOTHING`, item.id, item.name); err != nil {
				t.Fatalf("seed sde_types %d: %v", item.id, err)
			}
			if err := q.UpsertTypeName(ctx, db.UpsertTypeNameParams{TypeID: item.id, Name: item.name}); err != nil {
				t.Fatalf("seed name %d: %v", item.id, err)
			}
		}
		if err := q.InsertLPOffer(ctx, db.InsertLPOfferParams{
			CorporationID: 1000001, OfferID: 1, TypeID: typeB, Quantity: 10, LpCost: 1000, IskCost: 500,
		}); err != nil {
			t.Fatalf("seed lp offer: %v", err)
		}
		if err := q.InsertLPOfferRequirement(ctx, db.InsertLPOfferRequirementParams{
			CorporationID: 1000001, OfferID: 1, TypeID: typeA, Quantity: 5,
		}); err != nil {
			t.Fatalf("seed lp req: %v", err)
		}

		// Ingest Layer 2 history.
		reads := []historyRead{
			{key: marketKey{RegionID: region, TypeID: typeA}, rows: makeHistory(typeA, 90, 104, 97, 200)},
			{key: marketKey{RegionID: region, TypeID: typeB}, rows: makeHistory(typeB, 445, 505, 475, 100)},
		}
		if landed, _ := app.storeHistoryReads(ctx, reads); len(landed) != 2 {
			t.Fatalf("storeHistoryReads (lowRAM=%v): landed %d, want 2", lowRAM, len(landed))
		}
		if !lowRAM {
			if _, err := app.writeHistoryMem(ctx); err != nil {
				t.Fatalf("writeHistoryMem: %v", err)
			}
		}

		// Ingest Layer 1+3 book sweep.
		nb := newHubBook([][]esi.MarketOrder{orders})
		nb.sweptAt = now
		res, err := app.storeRegionBook(ctx, region, nb, nil)
		if err != nil {
			t.Fatalf("storeRegionBook (lowRAM=%v): %v", lowRAM, err)
		}
		if !lowRAM {
			app.hubBooksMu.Lock()
			if app.hubBooks == nil {
				app.hubBooks = make(map[int64]*hubBook)
			}
			app.hubBooks[region] = nb
			app.hubBooksMu.Unlock()
		}
		app.afterRegionStore(ctx, region, res)

		ipA, ok := app.GetItemPrice(ctx, region, typeA)
		if !ok {
			t.Fatalf("lowRAM=%v: missing ItemPrice for typeA", lowRAM)
		}
		ipB, ok := app.GetItemPrice(ctx, region, typeB)
		if !ok {
			t.Fatalf("lowRAM=%v: missing ItemPrice for typeB", lowRAM)
		}
		// Verify joke order (100000) and margin-scam buy (99 w/ min_volume 5000) were resisted.
		if ipA.SellRef > 110 {
			t.Errorf("lowRAM=%v: joke sell order leaked into Sell=%v", lowRAM, ipA.SellRef)
		}
		if ipA.RawBestBuy >= 99 || ipA.BuyRef >= 95 {
			t.Errorf("lowRAM=%v: margin-scam buy leaked into RawBestBuy=%v Buy=%v", lowRAM, ipA.RawBestBuy, ipA.BuyRef)
		}
		if ipA.AskBest != 100 || ipA.BidBest != 92 || ipA.Ask < ipA.AskBest || ipA.Bid > ipA.BidBest {
			t.Errorf("lowRAM=%v: executable prices AskBest=%v BidBest=%v Ask=%v Bid=%v, want best orders 100/92 with Ask >= AskBest and Bid <= BidBest", lowRAM, ipA.AskBest, ipA.BidBest, ipA.Ask, ipA.Bid)
		}
		if ipA.Mark < ipA.BidBest || ipA.Mark > ipA.AskBest {
			t.Errorf("lowRAM=%v: Mark %v outside the hub spread [%v, %v]", lowRAM, ipA.Mark, ipA.BidBest, ipA.AskBest)
		}

		ws, err := app.WalkBook(ctx, region, typeA, "sell", 70)
		if err != nil {
			t.Fatalf("WalkBook sell: %v", err)
		}
		wb, err := app.WalkBook(ctx, region, typeA, "buy", 70)
		if err != nil {
			t.Fatalf("WalkBook buy: %v", err)
		}
		ap, err := app.AppraiseLinesWithBasis(ctx, []module.AppraisalLine{
			{TypeID: typeA, Quantity: 70, Included: true},
			{TypeID: typeB, Quantity: 10, Included: true},
		}, module.AppraisalBasis{RegionID: region, Mode: module.AppraisalModeSell, CostToBuy: true})
		if err != nil {
			t.Fatalf("AppraiseLinesWithBasis: %v", err)
		}

		lbRows, err := q.ListMarketStationLeaderboardByValue(ctx, db.ListMarketStationLeaderboardByValueParams{
			RegionIds: []int64{region}, RowLimit: 10,
		})
		if err != nil || len(lbRows) == 0 {
			t.Fatalf("leaderboard (lowRAM=%v): len=%d err=%v", lowRAM, len(lbRows), err)
		}
		// The 100,000 ISK joke order (1000 units = 100M ISK) MUST be excluded from open_value.
		if lbRows[0].OpenValue > 1e6 {
			t.Errorf("lowRAM=%v: joke order inflated station open_value to %v", lowRAM, lbRows[0].OpenValue)
		}
		if lbRows[0].TradeWorth <= 0 {
			t.Errorf("lowRAM=%v: expected positive station trade_worth, got %v", lowRAM, lbRows[0].TradeWorth)
		}

		lpRows, err := q.ListLPOfferValues(ctx, db.ListLPOfferValuesParams{
			RegionID: region, CorporationID: 1000001, Instant: true, RowCap: 10,
		})
		if err != nil || len(lpRows) == 0 {
			t.Fatalf("LP offer values (lowRAM=%v): len=%d err=%v", lowRAM, len(lpRows), err)
		}

		// Blueprint pricing parity: seed SDE blueprints, BPO market price,
		// guide adjusted price, and 5 vanished copy observations, then run
		// the unified blueprint pricing pass.
		for _, stmt := range []string{
			`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds, copying_time_seconds, research_me_time_seconds, research_te_time_seconds) VALUES
				(942101, 942002, 1, 10, 3600, 3600, 2100, 2100),
				(942102, 942002, 1, 10, 7200, 7200, 4200, 4200)`,
			`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
				(942101, 942001, 100),
				(942102, 942001, 500)`,
		} {
			if _, err := app.db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("seed blueprint sde: %v", err)
			}
		}
		if err := q.UpsertGuidePrice(ctx, db.UpsertGuidePriceParams{TypeID: typeA, AveragePrice: 100, AdjustedPrice: 1000}); err != nil {
			t.Fatalf("seed guide price: %v", err)
		}
		if _, err := app.db.ExecContext(ctx,
			`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at)
			 VALUES ($1, $2, 45000000, 50000000, 50000000, 45000000, 50000000, 50000000, 45000000, 47500000, 0.5, 1, 1, 6, 4, 2, 'high', 'region_microstructure', $3)`,
			region, bpFormulaOnly, now); err != nil {
			t.Fatalf("seed bpo market price: %v", err)
		}
		for i, ask := range []float64{1_000_000, 1_100_000, 1_200_000, 1_300_000, 1_400_000} {
			if _, err := app.db.ExecContext(ctx,
				`INSERT INTO true_value_contract_observations
				 (contract_id, region_id, type_id, shape, listed_price, sample_price, first_seen_at, last_seen_at, expires_at, vanished_at, is_copy, runs, me, te, issuer_id)
				 VALUES ($1, $2, $3, 'bp_copy', $4, $4, $5, $6, $7, $6, true, 10, 10, 20, $8)`,
				int64(99000+i), region, bpObserved, ask, now.Add(-48*time.Hour), now.Add(-2*time.Hour), now.Add(5*24*time.Hour), int64(500+i)); err != nil {
				t.Fatalf("seed bp obs %d: %v", i, err)
			}
		}
		if _, err := app.recomputeBlueprintPrices(ctx, now); err != nil {
			t.Fatalf("recomputeBlueprintPrices (lowRAM=%v): %v", lowRAM, err)
		}
		if lowRAM && app.blueprintStore != nil {
			t.Fatalf("lowRAM=true must keep blueprintStore nil")
		}
		if !lowRAM && (app.blueprintStore == nil || !app.blueprintStore.loaded.Load()) {
			t.Fatalf("lowRAM=false must populate blueprintStore")
		}

		bpMap, err := app.GetBlueprintPrices(ctx, []pricing.BlueprintKey{
			kExactCopy, kRunsEst, kFormulaCopy, kFormulaResBPO, kUnknownRuns,
		})
		if err != nil {
			t.Fatalf("GetBlueprintPrices (lowRAM=%v): %v", lowRAM, err)
		}
		if _, leaked := bpMap[kUnknownRuns]; leaked {
			t.Errorf("lowRAM=%v: unknown-runs copy should remain unpriced", lowRAM)
		}
		for _, k := range []pricing.BlueprintKey{kExactCopy, kRunsEst, kFormulaCopy, kFormulaResBPO} {
			if _, ok := bpMap[k]; !ok {
				t.Fatalf("lowRAM=%v: missing blueprint price for %+v", lowRAM, k)
			}
		}
		bpAp, err := app.AppraiseLinesWithBasis(ctx, []module.AppraisalLine{
			{TypeID: bpObserved, Quantity: 1, Included: true, BlueprintCopy: true, Runs: 10, MaterialEfficiency: 10, TimeEfficiency: 20},
			{TypeID: bpObserved, Quantity: 1, Included: true, BlueprintCopy: true, Runs: 6, MaterialEfficiency: 10, TimeEfficiency: 20},
			{TypeID: bpFormulaOnly, Quantity: 1, Included: true, BlueprintCopy: true, Runs: 5, MaterialEfficiency: 10, TimeEfficiency: 20},
			{TypeID: bpFormulaOnly, Quantity: 1, Included: true, BlueprintCopy: false, MaterialEfficiency: 10, TimeEfficiency: 20},
		}, module.AppraisalBasis{RegionID: region, Mode: module.AppraisalModeMark})
		if err != nil {
			t.Fatalf("AppraiseLinesWithBasis blueprints (lowRAM=%v): %v", lowRAM, err)
		}

		return snapshot{
			ipA: ipA, ipB: ipB,
			walkSell: ws, walkBuy: wb,
			appraisal:    ap,
			stationOpen:  lbRows[0].OpenValue,
			stationTrade: lbRows[0].TradeWorth,
			lpIskPerLP:   lpRows[0].IskPerLpBuy.Float64,
			bpPrices:     bpMap,
			bpAppraisal:  bpAp,
		}
	}

	ram := runMode(false)
	low := runMode(true)

	near := func(name string, a, b float64) {
		t.Helper()
		if math.Abs(a-b) > 1e-6*math.Max(1, math.Max(math.Abs(a), math.Abs(b))) {
			t.Errorf("%s mismatch: RAM=%v vs LOW_RAM=%v", name, a, b)
		}
	}
	near("typeA.Buy", ram.ipA.BuyRef, low.ipA.BuyRef)
	near("typeA.Sell", ram.ipA.SellRef, low.ipA.SellRef)
	near("typeA.Mark", ram.ipA.Mark, low.ipA.Mark)
	near("typeB.Buy", ram.ipB.BuyRef, low.ipB.BuyRef)
	near("typeB.Sell", ram.ipB.SellRef, low.ipB.SellRef)
	near("typeB.Mark", ram.ipB.Mark, low.ipB.Mark)
	near("typeA.Ask", ram.ipA.Ask, low.ipA.Ask)
	near("typeA.Bid", ram.ipA.Bid, low.ipA.Bid)
	near("typeA.AskBest", ram.ipA.AskBest, low.ipA.AskBest)
	near("typeA.BidBest", ram.ipA.BidBest, low.ipA.BidBest)
	near("typeB.Ask", ram.ipB.Ask, low.ipB.Ask)
	near("typeB.Bid", ram.ipB.Bid, low.ipB.Bid)
	near("walkSell.TotalISK", ram.walkSell.TotalISK, low.walkSell.TotalISK)
	near("walkBuy.TotalISK", ram.walkBuy.TotalISK, low.walkBuy.TotalISK)
	near("appraisal.OfferedValue", ram.appraisal.OfferedValue, low.appraisal.OfferedValue)
	near("station.OpenValue", ram.stationOpen, low.stationOpen)
	near("station.TradeWorth", ram.stationTrade, low.stationTrade)
	near("lp.IskPerLpBuy", ram.lpIskPerLP, low.lpIskPerLP)

	for _, tc := range []struct {
		name     string
		key      pricing.BlueprintKey
		source   string
		evidence string
	}{
		{"exactCopy", kExactCopy, pricing.SourceBlueprintMedian, pricing.EvidenceLikelySale},
		{"runsEst", kRunsEst, pricing.SourceBlueprintRunsEstimate, pricing.EvidenceEstimate},
		{"formulaCopy", kFormulaCopy, pricing.SourceBlueprintFormula, pricing.EvidenceEstimate},
		{"formulaResBPO", kFormulaResBPO, pricing.SourceBlueprintFormula, pricing.EvidenceEstimate},
	} {
		rBP, lBP := ram.bpPrices[tc.key], low.bpPrices[tc.key]
		near(tc.name+".Mark", rBP.Mark, lBP.Mark)
		if rBP.Source != tc.source || lBP.Source != tc.source {
			t.Errorf("%s source = (%q, %q), want %q", tc.name, rBP.Source, lBP.Source, tc.source)
		}
		if rBP.Evidence != tc.evidence || lBP.Evidence != tc.evidence {
			t.Errorf("%s evidence = (%q, %q), want %q", tc.name, rBP.Evidence, lBP.Evidence, tc.evidence)
		}
		if rBP.Samples != lBP.Samples || rBP.Note != lBP.Note {
			t.Errorf("%s metadata mismatch: RAM=(%d %q) vs LOW_RAM=(%d %q)", tc.name, rBP.Samples, rBP.Note, lBP.Samples, lBP.Note)
		}
	}
	near("bpAppraisal.OfferedValue", ram.bpAppraisal.OfferedValue, low.bpAppraisal.OfferedValue)
	if ram.bpAppraisal.PricedOffered != 4 || low.bpAppraisal.PricedOffered != 4 {
		t.Errorf("bpAppraisal priced = (%d, %d), want (4, 4)", ram.bpAppraisal.PricedOffered, low.bpAppraisal.PricedOffered)
	}
}

// TestHubBookV1MigrationFailSoft verifies Guardrail 3: a stale v1 hub-books.gob
// file on disk is discarded and deleted cleanly on boot without erroring.
func TestHubBookV1MigrationFailSoft(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	dir := t.TempDir()
	app.cfg.hubBookDir = dir
	app.cfg.lowRAMMode = false

	v1File := hubBookFile{
		Format: 1,
		Regions: map[int64]hubBookFileRegion{
			10000002: {Orders: 10, SweptAt: time.Now().UTC()},
		},
	}
	if err := writeHubBookFile(dir, v1File); err != nil {
		t.Fatalf("write v1 hub book file: %v", err)
	}
	path := filepath.Join(dir, hubBookFileName)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected v1 file at %s: %v", path, err)
	}

	app.restoreHubBooks(context.Background())

	if app.heldHubBook(10000002) != nil {
		t.Errorf("stale v1 hub book must not be loaded into memory")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("stale v1 hub book file should be deleted after restore attempt, stat err = %v", err)
	}
}

// TestPricingColdStartDailyBackfill verifies that cold-start anchor seeding
// and daily history backfill work idempotently in both RAM mode (histMem) and
// LOW_RAM_MODE=1 (SQL chunked) and produce identical rows.
func TestPricingColdStartDailyBackfill(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const (
		region int64 = 10000002
		typeID int64 = 943001
	)

	// The last five days trade near their highs on a wide range
	// (about 20%): their Mark leans toward the sell side the way a
	// live row's does. The rest average at the midpoint and keep
	// Mark at HMid.
	days := make([]esi.MarketHistoryDay, 0, 20)
	leaned := make(map[string]bool)
	for d := 20; d >= 1; d-- {
		day := esi.MarketHistoryDay{
			Date:       now.AddDate(0, 0, -d).Format(time.DateOnly),
			Highest:    110 + float64(20-d),
			Lowest:     90 + float64(20-d),
			Average:    100 + float64(20-d),
			Volume:     300,
			OrderCount: 12,
		}
		if d <= 5 {
			day.Average = day.Highest - 2
			leaned[day.Date] = true
		}
		days = append(days, day)
	}

	run := func(lowRAM bool) (db.MarketHistoryAnchor, map[string]float64) {
		t.Helper()
		app, _, q := buildCorpTestApp(t, &countingTransport{})
		app.cfg.lowRAMMode = lowRAM
		if err := q.UpsertMarketHistoryDays(ctx, historyDaysParams(marketKey{RegionID: region, TypeID: typeID}, days)); err != nil {
			t.Fatalf("seed market_history: %v", err)
		}
		if lowRAM {
			app.histMem = nil
			app.anchorStore = nil
		} else {
			app.histMem = newHistoryMem()
			app.anchorStore = newAnchorStore()
			if err := app.loadHistoryMem(ctx); err != nil {
				t.Fatalf("loadHistoryMem: %v", err)
			}
		}

		app.maybeSeedAnchorsAndBackfillDaily(ctx, now)
		// Second call must be an idempotent no-op.
		app.maybeSeedAnchorsAndBackfillDaily(ctx, now)

		anchor, err := q.GetMarketHistoryAnchor(ctx, db.GetMarketHistoryAnchorParams{RegionID: region, TypeID: typeID})
		if err != nil {
			t.Fatalf("lowRAM=%v: anchor missing: %v", lowRAM, err)
		}
		dailyRows, err := q.ListMarketItemPriceDailySeries(ctx, db.ListMarketItemPriceDailySeriesParams{
			RegionID: region, TypeIds: []int64{typeID}, SinceDate: now.AddDate(0, 0, -30),
		})
		if err != nil {
			t.Fatalf("lowRAM=%v: daily rows: %v", lowRAM, err)
		}
		if len(dailyRows) != len(days) {
			t.Fatalf("lowRAM=%v: daily rows = %d, want %d", lowRAM, len(dailyRows), len(days))
		}
		marks := make(map[string]float64, len(dailyRows))
		for _, r := range dailyRows {
			if r.Source != pricing.SourceHistoryBackfill {
				t.Errorf("lowRAM=%v: backfill source = %q, want %q", lowRAM, r.Source, pricing.SourceHistoryBackfill)
			}
			date := r.PriceDate.Format(time.DateOnly)
			marks[date] = r.Mark
			if leaned[date] {
				if r.Mark <= r.HMid || r.Mark > r.Sell {
					t.Errorf("lowRAM=%v: %s mark = %v, want above h_mid %v and at most sell %v", lowRAM, date, r.Mark, r.HMid, r.Sell)
				}
			} else if math.Abs(r.Mark-r.HMid) > 1e-9 {
				t.Errorf("lowRAM=%v: %s mark = %v, want h_mid %v", lowRAM, date, r.Mark, r.HMid)
			}
		}
		return anchor, marks
	}

	aRAM, mRAM := run(false)
	aLow, mLow := run(true)
	if math.Abs(aRAM.HMid-aLow.HMid) > 1e-9 || math.Abs(aRAM.HSell-aLow.HSell) > 1e-9 || math.Abs(aRAM.HBuy-aLow.HBuy) > 1e-9 {
		t.Errorf("anchor mismatch RAM=%+v vs LOW_RAM=%+v", aRAM, aLow)
	}
	for day, ramMark := range mRAM {
		if math.Abs(ramMark-mLow[day]) > 1e-9 {
			t.Errorf("daily mark mismatch on %s: RAM=%v vs LOW_RAM=%v", day, ramMark, mLow[day])
		}
	}
}

// TestPricingTrendsBuyDumpImmune verifies that a 7-day buy-dump (where daily
// average falls to the bid while highest and lowest stay unchanged) produces
// zero mover_chg_7v30 in both RAM (figuresFromHistory) and SQL
// (RefreshMarketRegionStatAvgVolume), eliminating bid-ask bounce movers.
func TestPricingTrendsBuyDumpImmune(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &historyCountTransport{calls: map[[2]int64]int{}})
	ctx := context.Background()
	const (
		region int64 = 10000002
		viaSQL int64 = 944001
		viaMem int64 = 944002
	)
	now := time.Now().UTC()

	var bars []esi.MarketHistoryDay
	for d := 30; d >= 1; d-- {
		avg := 98.0 // normal ask-lift regime
		if d <= 7 {
			avg = 90.5 // heavy 7-day buy-dump into bids; bid (90) and ask (100) unchanged!
		}
		bars = append(bars, esi.MarketHistoryDay{
			Date:       now.AddDate(0, 0, -d).Format(time.DateOnly),
			Highest:    100,
			Lowest:     90,
			Average:    avg,
			Volume:     1000,
			OrderCount: 25,
		})
	}

	app.histMem = newHistoryMem()
	if err := app.loadHistoryMem(ctx); err != nil {
		t.Fatalf("loadHistoryMem: %v", err)
	}
	for _, tid := range []int64{viaSQL, viaMem} {
		if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
			RegionID: region, TypeID: tid, BestSell: 100, TypicalSell: 100, SellBand: 100,
			BestBuy: 90, TypicalBuy: 90, SellOrders: 10, BuyOrders: 10,
			SellVolume: 1000, BuyVolume: 1000, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed stat %d: %v", tid, err)
		}
	}
	if err := q.UpsertMarketHistoryDays(ctx, historyDaysParams(marketKey{RegionID: region, TypeID: viaSQL}, bars)); err != nil {
		t.Fatalf("seed sql history: %v", err)
	}
	if err := q.RefreshMarketRegionStatAvgVolume(ctx, db.RefreshMarketRegionStatAvgVolumeParams{RegionID: region, TypeID: viaSQL}); err != nil {
		t.Fatalf("sql refresh: %v", err)
	}
	if landed, _ := app.storeHistoryReads(ctx, []historyRead{{key: marketKey{RegionID: region, TypeID: viaMem}, rows: bars}}); len(landed) != 1 {
		t.Fatalf("mem history landed %d, want 1", len(landed))
	}
	if _, err := app.writeHistoryMem(ctx); err != nil {
		t.Fatalf("writeHistoryMem: %v", err)
	}

	stSQL, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: region, TypeID: viaSQL})
	if err != nil {
		t.Fatalf("read sql stat: %v", err)
	}
	stMem, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: region, TypeID: viaMem})
	if err != nil {
		t.Fatalf("read mem stat: %v", err)
	}
	for label, st := range map[string]db.GetMarketRegionStatRow{"SQL": stSQL, "RAM": stMem} {
		if st.SellMedian7d != 95 || st.SellMedian30d != 95 {
			t.Errorf("%s: sell_median 7d=%v 30d=%v, want 95/95 (flow-neutral midpoint)", label, st.SellMedian7d, st.SellMedian30d)
		}
		if math.Abs(st.MoverChg7v30.Float64) > 1e-9 {
			t.Errorf("%s: buy-dump triggered mover_chg_7v30 = %v%%, want 0%%", label, st.MoverChg7v30.Float64)
		}
	}
}

// TestPricingThinBookContractHandoff verifies end-to-end (Postgres + RAM store
// + 5-min sweep preservation) that buy-only and untraded single-ask regional
// books (Titans, Supercarriers, AT ships) yield Sell/Mark to contract_history
// (true_values) and that subsequent sweeps preserve that valuation while
// updating live Buy telemetry.
func TestPricingThinBookContractHandoff(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const (
		region    int64 = 10000002
		stationID int64 = 60003760
		systemID  int64 = 30000142
		nyxID     int64 = 23913
		avatarID  int64 = 11567
		chamID    int64 = 33675
	)

	for _, lowRAM := range []bool{false, true} {
		app, _, q := buildCorpTestApp(t, &countingTransport{})
		app.cfg.lowRAMMode = lowRAM
		if lowRAM {
			app.anchorStore = nil
			app.priceStore = nil
		} else {
			app.anchorStore = newAnchorStore()
			app.priceStore = newPriceStore()
		}

		// 1. Sweep buy-only Nyx (1.7B bid), 1-ask Avatar (180B ask + 1.97B bid),
		// and buy-only Chameleon (250M bid, no contract estimate).
		orders := []esi.MarketOrder{
			{OrderID: 1, TypeID: nyxID, IsBuyOrder: true, Price: 1.707e9, VolumeRemain: 1, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
			{OrderID: 2, TypeID: avatarID, IsBuyOrder: false, Price: 180e9, VolumeRemain: 1, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
			{OrderID: 3, TypeID: avatarID, IsBuyOrder: true, Price: 1.969e9, VolumeRemain: 1, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
			{OrderID: 4, TypeID: chamID, IsBuyOrder: true, Price: 250.3e6, VolumeRemain: 1, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		}
		nb := newHubBook([][]esi.MarketOrder{orders})
		nb.sweptAt = now
		res, err := app.storeRegionBook(ctx, region, nb, nil)
		if err != nil {
			t.Fatalf("lowRAM=%v initial sweep: %v", lowRAM, err)
		}
		app.afterRegionStore(ctx, region, res)

		// 2. Seed true_values estimates for Nyx (40.27B) and Avatar (142.7B),
		// and dummy build_cost-only for Chameleon (94M, no est_sell).
		seedTrueValue(t, q, nyxID, 38.16e9, 40.27e9, 33)
		seedTrueValue(t, q, avatarID, 119.67e9, 142.7e9, 12)
		seedTrueValue(t, q, chamID, 94.37e6, 0, 0)

		app.syncTrueValueItemPrices(ctx)

		// 3. Re-run sweep with updated troll bids (1.8B on Nyx) and confirm
		// contract_history Sell/Mark survives the sweep while live Buy updates!
		orders2 := []esi.MarketOrder{
			{OrderID: 1, TypeID: nyxID, IsBuyOrder: true, Price: 1.8e9, VolumeRemain: 1, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
			{OrderID: 2, TypeID: avatarID, IsBuyOrder: false, Price: 185e9, VolumeRemain: 1, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
			{OrderID: 3, TypeID: avatarID, IsBuyOrder: true, Price: 2.0e9, VolumeRemain: 1, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
			{OrderID: 4, TypeID: chamID, IsBuyOrder: true, Price: 260e6, VolumeRemain: 1, MinVolume: 1, Duration: 90, LocationID: stationID, SystemID: systemID},
		}
		nb2 := newHubBook([][]esi.MarketOrder{orders2})
		nb2.sweptAt = now.Add(5 * time.Minute)
		res2, err := app.storeRegionBook(ctx, region, nb2, nb)
		if err != nil {
			t.Fatalf("lowRAM=%v second sweep: %v", lowRAM, err)
		}
		app.afterRegionStore(ctx, region, res2)

		gotNyx, ok := app.GetItemPrice(ctx, region, nyxID)
		if !ok || gotNyx.Source != pricing.SourceContractHistory || gotNyx.Mark != 40.27e9 || gotNyx.BuyRef != 1.8e9 {
			t.Errorf("lowRAM=%v Nyx after re-sweep = %+v, want contract_history Mark=40.27B Buy=1.8B", lowRAM, gotNyx)
		}
		gotAvatar, ok := app.GetItemPrice(ctx, region, avatarID)
		if !ok || gotAvatar.Source != pricing.SourceContractHistory || gotAvatar.Mark != 142.7e9 || gotAvatar.BuyRef != 2.0e9 {
			t.Errorf("lowRAM=%v Avatar after re-sweep = %+v, want contract_history Mark=142.7B Buy=2.0B", lowRAM, gotAvatar)
		}
		gotCham, ok := app.GetItemPrice(ctx, region, chamID)
		if !ok || gotCham.Mark != 0 || gotCham.SellRef != 0 || gotCham.BuyRef != 260e6 {
			t.Errorf("lowRAM=%v Chameleon after re-sweep = %+v, want Mark=0 Sell=0 Buy=260M", lowRAM, gotCham)
		}
		if v, _ := app.houseValue(ctx, chamID, region, 0); v != "" {
			t.Errorf("lowRAM=%v Chameleon houseValue = %q, want empty honest gap", lowRAM, v)
		}
	}
}
