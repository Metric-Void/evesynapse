package app

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func seedMoverType(t *testing.T, app *Application, typeID int64, name string) {
	t.Helper()
	if _, err := app.db.ExecContext(context.Background(),
		`INSERT INTO sde_types (type_id, name, group_id, published) VALUES ($1, $2, 1, 1)
		 ON CONFLICT (type_id) DO UPDATE SET name = excluded.name`, typeID, name); err != nil {
		t.Fatalf("seed sde_types %d: %v", typeID, err)
	}
}

// TestTrendsIngestRankingAndWhatChangedFilter verifies the full ingest-to-UI
// path for volume-confirmed movers, rolling 7-day averages, ISK/trade-count
// floors (100M Forge / 20M other hubs), cross-hub confirmation, spread-profit
// and ISK-move sorts, raw % warning signs, and the filtered What changed feed.
func TestTrendsIngestRankingAndWhatChangedFilter(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()

	const (
		forge  int64 = 10000002
		domain int64 = 10000043

		typeConfirmedMulti int64 = 910001 // passes all gates in Forge + rises in Domain
		typeConfirmedOne   int64 = 910002 // passes all gates in Forge only
		typeManipulated    int64 = 910003 // thin spike, widening spread, low trades, 1 hub
		typeShortHold      int64 = 910004 // passes ISK + trades + vol, but only 3 of 7 days held
		typeFallingVol     int64 = 910005 // passes ISK + trades + hold, but 7d vol < 30d vol
		typeSpreadLeader   int64 = 910006 // passes gates with largest daily spread profit
		typeDomainOnly     int64 = 910007 // 35M ISK/day in Domain (clears 20M hub default)
	)
	seedMoverType(t, app, typeConfirmedMulti, "Alpha Confirmed Multi")
	seedMoverType(t, app, typeConfirmedOne, "Beta Confirmed Single")
	seedMoverType(t, app, typeManipulated, "Gamma Manipulated Spike")
	seedMoverType(t, app, typeShortHold, "Delta Short Hold")
	seedMoverType(t, app, typeFallingVol, "Epsilon Low Vol Ratio")
	seedMoverType(t, app, typeSpreadLeader, "Zeta Spread Leader")
	seedMoverType(t, app, typeDomainOnly, "Eta Domain Mover")

	// Mark other hub regions fresh so the sweep touches only The Forge and Domain.
	for _, region := range marketRegions {
		if region.ID != forge && region.ID != domain {
			markRegionFresh(t, q, region.ID)
		}
	}

	now := time.Now().UTC()
	dayStr := func(offset int) string { return now.AddDate(0, 0, -offset).Format("2006-01-02") }

	// seedValue sets one day's value close (market_region_stats_daily
	// mark), what Trends ranks moves against.
	seedValue := func(regionID, typeID int64, offset int, mark float64) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, `UPDATE market_region_stats_daily SET mark = $4 WHERE region_id = $1 AND type_id = $2 AND day = $3`,
			regionID, typeID, dayStr(offset), mark); err != nil {
			t.Fatalf("seed value close (%d,%d,-%d): %v", regionID, typeID, offset, err)
		}
	}
	seedDaily := func(regionID, typeID int64, offset int, sell, buy float64) {
		t.Helper()
		if err := q.UpsertMarketRegionStatDaily(ctx, db.UpsertMarketRegionStatDailyParams{
			RegionID: regionID, TypeID: typeID, Day: dayStr(offset),
			BestSell: sell, BestBuy: buy,
			SellOrders: 10, BuyOrders: 10, SellVolume: 10000, BuyVolume: 10000,
			Mark: (sell + buy) / 2,
		}); err != nil {
			t.Fatalf("seed daily (%d,%d,-%d): %v", regionID, typeID, offset, err)
		}
	}
	seedHist := func(regionID, typeID int64, offset int, avg float64, vol, orders int64) {
		t.Helper()
		if err := q.UpsertMarketHistory(ctx, db.UpsertMarketHistoryParams{
			RegionID: regionID, TypeID: typeID, Date: dayStr(offset),
			Average: avg, Highest: avg, Lowest: avg, Volume: vol, OrderCount: orders,
		}); err != nil {
			t.Fatalf("seed history (%d,%d,-%d): %v", regionID, typeID, offset, err)
		}
	}

	// 1. Alpha Confirmed Multi (Forge + Domain): baseline 100, last 5 history days 140 (+40%),
	//    7d vol 2,000,000 * 140 = 280M ISK/day, 30 trades/day, 7d vol > 30d vol.
	for d := 29; d >= 1; d-- {
		p := 100.0
		vol := int64(1_000_000)
		if d <= 5 {
			p = 140.0
			vol = 2_000_000
		}
		seedDaily(forge, typeConfirmedMulti, d, p, p*0.95)
		seedHist(forge, typeConfirmedMulti, d, p, vol, 30)

		dp := 100.0
		if d <= 5 {
			dp = 125.0
		}
		seedDaily(domain, typeConfirmedMulti, d, dp, dp*0.95)
		seedHist(domain, typeConfirmedMulti, d, dp, 300_000, 15)
	}

	// 2. Beta Confirmed Single (Forge only): baseline 100, last 5 history days 120 (+20%),
	//    200M ISK/day, 20 trades/day; flat in Domain.
	for d := 29; d >= 1; d-- {
		p := 100.0
		vol := int64(1_500_000)
		if d <= 5 {
			p = 120.0
			vol = 1_700_000
		}
		seedDaily(forge, typeConfirmedOne, d, p, p*0.96)
		seedHist(forge, typeConfirmedOne, d, p, vol, 20)
		seedDaily(domain, typeConfirmedOne, d, 100.0, 95.0)
		seedHist(domain, typeConfirmedOne, d, 100.0, 100_000, 12)
	}

	// 3. Gamma Manipulated Spike (Forge only): baseline 100 (5% spread),
	//    spikes to 600 today (buy stays 100 -> 500% spread, widened > 2x),
	//    tiny history (1M ISK/day, 2 trades/day).
	for d := 29; d >= 1; d-- {
		p := 100.0
		if d <= 6 {
			p = 400.0
		}
		seedDaily(forge, typeManipulated, d, p, 95.0)
		seedHist(forge, typeManipulated, d, 100.0, 10_000, 2)
	}
	// Its value a week back sat lower, so the value really moved: raw %
	// mode lists it, with the warning signs of a thin, one-hub market.
	for d := 7; d <= 9; d++ {
		seedValue(forge, typeManipulated, d, 60.0)
	}

	// 4. Delta Short Hold (Forge): baseline 100, only 3 days (-1, -2, -3) at 150
	//    (and missing days -4..-7 in history so median_7d = 150 but hold_days = 3 < 4).
	for d := 29; d >= 8; d-- {
		seedDaily(forge, typeShortHold, d, 100.0, 95.0)
		seedHist(forge, typeShortHold, d, 100.0, 1_500_000, 25)
	}
	for d := 3; d >= 1; d-- {
		seedDaily(forge, typeShortHold, d, 150.0, 140.0)
		seedHist(forge, typeShortHold, d, 150.0, 3_000_000, 40)
	}

	// 5. Epsilon Low Vol Ratio (Forge): baseline 100, last 5 days 135 (+35%),
	//    passes ISK (135M) and trades (20/d) and hold (5d), but 7d vol (1M) < 30d vol (3M).
	for d := 29; d >= 1; d-- {
		p := 100.0
		vol := int64(4_000_000)
		if d <= 5 {
			p = 135.0
		}
		if d <= 7 {
			vol = 1_000_000
		}
		seedDaily(forge, typeFallingVol, d, p, p*0.95)
		seedHist(forge, typeFallingVol, d, p, vol, 20)
	}

	// 6. Zeta Spread Leader (Forge): modest +10% move (100 -> 110) over 5 days,
	//    180M ISK/day, 25 trades/day, wide profitable spread (sell 110, buy 80) and deep book.
	for d := 29; d >= 1; d-- {
		p := 100.0
		if d <= 5 {
			p = 110.0
		}
		seedDaily(forge, typeSpreadLeader, d, p, 80.0)
		seedHist(forge, typeSpreadLeader, d, p, 1_700_000, 25)
	}

	// 7. Eta Domain Mover (Domain only): 35M ISK/day (clears Domain's 20M default),
	//    15 trades/day, baseline 100 -> 130 for 5 days.
	for d := 29; d >= 1; d-- {
		p := 100.0
		if d <= 5 {
			p = 130.0
		}
		seedDaily(domain, typeDomainOnly, d, p, p*0.95)
		seedHist(domain, typeDomainOnly, d, p, 300_000, 15)
	}

	// Orders sit at their region's hub station, as ESI's always carry a
	// place: the engine's hub best orders read only those.
	hubs := map[int64][2]int64{forge: {60003760, 30000142}, domain: {60008494, 30002187}}
	makeOrdersIn := func(regionID, baseID, typeID int64, sell, buy float64, vol int64) []esi.MarketOrder {
		h := hubs[regionID]
		var out []esi.MarketOrder
		for i := int64(0); i < 6; i++ {
			out = append(out,
				esi.MarketOrder{OrderID: baseID + i, TypeID: typeID, Price: sell, VolumeRemain: vol, LocationID: h[0], SystemID: h[1], Range: "station"},
				esi.MarketOrder{OrderID: baseID + 50 + i, TypeID: typeID, IsBuyOrder: true, Price: buy, VolumeRemain: vol, LocationID: h[0], SystemID: h[1], Range: "station"},
			)
		}
		return out
	}

	var forgeBook []esi.MarketOrder
	forgeBook = append(forgeBook, makeOrdersIn(forge, 1000, typeConfirmedMulti, 140, 133, 500_000)...)
	forgeBook = append(forgeBook, makeOrdersIn(forge, 2000, typeConfirmedOne, 120, 115, 500_000)...)
	forgeBook = append(forgeBook, makeOrdersIn(forge, 3000, typeManipulated, 600, 100, 5_000)...)
	forgeBook = append(forgeBook, makeOrdersIn(forge, 4000, typeShortHold, 150, 140, 500_000)...)
	forgeBook = append(forgeBook, makeOrdersIn(forge, 5000, typeFallingVol, 135, 128, 500_000)...)
	forgeBook = append(forgeBook, makeOrdersIn(forge, 6000, typeSpreadLeader, 110, 80, 1_000_000)...)
	transport.books[forge] = [][]esi.MarketOrder{forgeBook}

	var domainBook []esi.MarketOrder
	domainBook = append(domainBook, makeOrdersIn(domain, 7000, typeConfirmedMulti, 125, 118, 200_000)...)
	domainBook = append(domainBook, makeOrdersIn(domain, 8000, typeConfirmedOne, 100, 95, 200_000)...)
	domainBook = append(domainBook, makeOrdersIn(domain, 9000, typeDomainOnly, 130, 123, 200_000)...)
	transport.books[domain] = [][]esi.MarketOrder{domainBook}

	sweepUntilIdle(t, app)

	// Verify stored ingest metrics directly.
	stAlpha, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: forge, TypeID: typeConfirmedMulti})
	if err != nil {
		t.Fatalf("get alpha stat: %v", err)
	}
	if stAlpha.ConfirmedHubs < 1 {
		t.Errorf("alpha confirmed_hubs = %d, want >= 1", stAlpha.ConfirmedHubs)
	}
	if stAlpha.MoverHoldDays < 4 {
		t.Errorf("alpha mover_hold_days = %d, want >= 4", stAlpha.MoverHoldDays)
	}
	if stAlpha.IskTraded7d < 100_000_000 {
		t.Errorf("alpha isk_traded_7d = %.0f, want >= 100M", stAlpha.IskTraded7d)
	}
	if stAlpha.SellMedian7d != 140 || stAlpha.SellMedian30d != 100 {
		t.Errorf("alpha history medians = (7d=%.2f, 30d=%.2f), want (140, 100)", stAlpha.SellMedian7d, stAlpha.SellMedian30d)
	}
	// Watchlist watchMove reads the stored value move (market_value_moves),
	// the measure Trends ranks on, never the typical ask or the traded
	// mover change.
	var valueChg7 float64
	if err := app.db.QueryRowContext(ctx, `SELECT chg_7d FROM market_value_moves WHERE region_id = $1 AND type_id = $2`, forge, typeConfirmedMulti).Scan(&valueChg7); err != nil {
		t.Fatalf("alpha value move: %v", err)
	}
	wm := app.watchMove(ctx, typeConfirmedMulti, forge)
	if !wm.Has7 || wm.Chg7 != valueChg7 || valueChg7 <= 0 {
		t.Errorf("watchMove(alpha) = %+v, want the stored rising value move %v", wm, valueChg7)
	}

	stGamma, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: forge, TypeID: typeManipulated})
	if err != nil {
		t.Fatalf("get gamma stat: %v", err)
	}
	if !stGamma.SpreadWidened {
		t.Errorf("gamma spread_widened = false, want true (spread_pct=%+v)", stGamma.SpreadPct)
	}
	if stGamma.ConfirmedHubs != 0 {
		t.Errorf("gamma confirmed_hubs = %d, want 0", stGamma.ConfirmedHubs)
	}

	stDelta, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: forge, TypeID: typeShortHold})
	if err != nil {
		t.Fatalf("get delta stat: %v", err)
	}
	if stDelta.MoverHoldDays != 3 {
		t.Errorf("delta mover_hold_days = %d, want 3", stDelta.MoverHoldDays)
	}

	// 1) Default Trends view in The Forge: volume-confirmed move, 100M ISK, 10 trades/day.
	rec := get(app, nil, "/market/trends/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /market/trends/ = %d", rec.Code)
	}
	body := rec.Body.String()
	mustContain(t, "/market/trends/ (default)", body,
		"Alpha Confirmed Multi",
		"&#43;1 hub",
		"Beta Confirmed Single",
		"Zeta Spread Leader",
		"100.00\u00a0M ISK",
	)
	for _, excluded := range []string{"Gamma Manipulated Spike", "Delta Short Hold", "Epsilon Low Vol Ratio"} {
		if strings.Contains(body, excluded) {
			t.Errorf("default volume-confirmed Trends unexpectedly included %q", excluded)
		}
	}

	// 2) Domain default uses the 20M ISK floor so Eta Domain Mover (35M ISK/day) appears.
	recDom := get(app, nil, "/market/trends/?region=10000043")
	if recDom.Code != http.StatusOK {
		t.Fatalf("GET /market/trends/?region=10000043 = %d", recDom.Code)
	}
	mustContain(t, "Domain default", recDom.Body.String(), "Eta Domain Mover", "20.00\u00a0M ISK")

	// 3) Spread profit sort ranks Zeta Spread Leader #1.
	recProfit := get(app, nil, "/market/trends/?sort=spread_profit")
	if recProfit.Code != http.StatusOK {
		t.Fatalf("GET /market/trends/?sort=spread_profit = %d", recProfit.Code)
	}
	profitBody := recProfit.Body.String()
	idxZeta := strings.Index(profitBody, "Zeta Spread Leader")
	idxBeta := strings.Index(profitBody, "Beta Confirmed Single")
	if idxZeta < 0 || idxBeta < 0 || idxZeta > idxBeta {
		t.Errorf("spread_profit sort did not rank Zeta Spread Leader ahead of Beta Confirmed Single")
	}

	// 4) Raw % mode keeps the floors it is given; with them at 0 it shows
	//    a thin spike with manipulation warning columns.
	recRaw := get(app, nil, "/market/trends/?sort=raw_pct&minisk=0&mintrades=0")
	if recRaw.Code != http.StatusOK {
		t.Fatalf("GET /market/trends/?sort=raw_pct = %d", recRaw.Code)
	}
	rawBody := recRaw.Body.String()
	mustContain(t, "raw % mode", rawBody,
		"Gamma Manipulated Spike",
		"warning signs shown",
		"Low",
		"Widening",
		"1 hub only",
	)

	// 5) What changed enforces ISK/day and trades/day floors in SQL,
	//    and shows everything when 0 floors are selected.
	today := dayStr(0)
	if _, err := app.db.ExecContext(ctx, `
		INSERT INTO market_changes (region_id, type_id, day, kind, before, after, pct, detected_at) VALUES
		($1, $2, $3, 'price_up', 100, 140, 40, now()),
		($1, $4, $3, 'spread_wide', 5, 500, 495, now())
		ON CONFLICT (region_id, type_id, day, kind) DO UPDATE SET before = excluded.before, after = excluded.after, pct = excluded.pct`,
		forge, typeConfirmedMulti, today, typeManipulated); err != nil {
		t.Fatalf("seed market_changes: %v", err)
	}
	recChanges := get(app, nil, "/market/trends/?mode=changes")
	if recChanges.Code != http.StatusOK {
		t.Fatalf("GET /market/trends/?mode=changes = %d", recChanges.Code)
	}
	changesBody := recChanges.Body.String()
	mustContain(t, "What changed (default floors)", changesBody,
		"Alpha Confirmed Multi",
		"100.00\u00a0M ISK",
	)
	if strings.Contains(changesBody, "Gamma Manipulated Spike") {
		t.Errorf("What changed with default 100M ISK / 10 trades floor leaked Gamma Manipulated Spike")
	}

	recChangesRaw := get(app, nil, "/market/trends/?mode=changes&sort=raw_pct&minisk=0&mintrades=0")
	if recChangesRaw.Code != http.StatusOK {
		t.Fatalf("GET /market/trends/?mode=changes&sort=raw_pct = %d", recChangesRaw.Code)
	}
	mustContain(t, "What changed (0 floors)", recChangesRaw.Body.String(),
		"Alpha Confirmed Multi",
		"Gamma Manipulated Spike",
	)

	// 6) Market Movers widget: confirmed default, Domain 20M default, spread_profit, isk_move, and raw_pct.
	def := homeWidgetRegistry[widgetMovers]
	if def == nil {
		t.Fatalf("widgetMovers not registered")
	}
	runWidget := func(opts map[string]string) *moversWidgetView {
		o := def.defaultOptions()
		for k, v := range opts {
			o[k] = v
		}
		in := &widgetInput{
			Opts:  o,
			Forms: []string{"small", "tall", "medium", "large"},
		}
		return buildMoversWidget(ctx, app, in).(*moversWidgetView)
	}

	wDefault := runWidget(nil)
	if len(wDefault.Rising) == 0 || wDefault.Rising[0].TypeID != typeConfirmedMulti {
		t.Fatalf("default movers rising = %+v, want Alpha Confirmed Multi first", wDefault.Rising)
	}
	if len(wDefault.Moves) == 0 || wDefault.Moves[0].TypeID != typeConfirmedMulti {
		t.Fatalf("default movers tall Moves = %+v, want Alpha Confirmed Multi first from stored table", wDefault.Moves)
	}
	if wDefault.Rising[0].HubBadge != "+1 hub" {
		t.Errorf("default movers top HubBadge = %q, want +1 hub", wDefault.Rising[0].HubBadge)
	}
	// Tall-only form reads directly from the stored combined bucket without needing Rising/Falling.
	tallIn := &widgetInput{Opts: def.defaultOptions(), Forms: []string{"tall"}}
	wTall := buildMoversWidget(ctx, app, tallIn).(*moversWidgetView)
	if !wTall.Any() || len(wTall.Moves) == 0 || wTall.Moves[0].TypeID != typeConfirmedMulti {
		t.Errorf("tall-only movers = %+v, want Moves populated with Alpha first", wTall)
	}
	for _, r := range wDefault.Rising {
		if r.TypeID == typeManipulated || r.TypeID == typeShortHold || r.TypeID == typeFallingVol {
			t.Errorf("default movers widget unexpectedly included gated item %s", r.Name)
		}
	}

	wDomain := runWidget(map[string]string{"region": "10000043"})
	foundEta := false
	for _, r := range wDomain.Rising {
		if r.TypeID == typeDomainOnly {
			foundEta = true
		}
	}
	if !foundEta {
		t.Errorf("Domain default movers widget missing Eta Domain Mover (35M ISK/d >= 20M hub default)")
	}

	wProfit := runWidget(map[string]string{"sort": moversSortSpreadProfit})
	if len(wProfit.Rising) == 0 || wProfit.Rising[0].TypeID != typeSpreadLeader {
		t.Errorf("spread_profit movers widget top = %+v, want Zeta Spread Leader", wProfit.Rising)
	}

	wRaw := runWidget(map[string]string{"sort": moversSortRawPct, "min_isk": "0", "min_trades": "0"})
	if len(wRaw.Rising) == 0 || wRaw.Rising[0].TypeID != typeManipulated {
		t.Fatalf("raw_pct movers widget top = %+v, want Gamma Manipulated Spike", wRaw.Rising)
	}
	for _, wantWarn := range []string{"trades/d", "widening spread", "1 hub only"} {
		if !strings.Contains(wRaw.Rising[0].Warn, wantWarn) {
			t.Errorf("raw_pct movers widget warning %q missing %q", wRaw.Rising[0].Warn, wantWarn)
		}
	}

	// Render every form of movers.html to guarantee no template runtime errors.
	ts, err := homeTemplateSet()
	if err != nil {
		t.Fatalf("homeTemplateSet: %v", err)
	}
	for _, form := range []string{"small", "tall", "medium", "large"} {
		for _, view := range []*moversWidgetView{wDefault, wRaw} {
			var buf bytes.Buffer
			if err := ts.ExecuteTemplate(&buf, "w-movers-"+form, map[string]any{
				"BodyClass": "w-body-test",
				"Data":      view,
			}); err != nil {
				t.Errorf("render w-movers-%s: %v", form, err)
			}
		}
	}
}

// TestHubConfirmationSkipsRowsAStoreHolds pins that the cross-hub
// confirmation never waits on a hub row another transaction holds
// (a sweep store): it sets every other row at once, and the held row
// on the next refresh after the store ends.
func TestHubConfirmationSkipsRowsAStoreHolds(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &regionBookTransport{books: map[int64][][]esi.MarketOrder{}})
	ctx := context.Background()
	const forge, domain, item int64 = 10000002, 10000043, 910101
	for _, region := range []int64{forge, domain} {
		if _, err := app.db.ExecContext(ctx,
			`INSERT INTO market_region_stats (region_id, type_id, isk_traded_7d, traded_avg_7d, traded_avg_30d, ma_trend_pct, updated_at)
			 VALUES ($1, $2, 1e9, 112, 100, 12, now())`, region, item); err != nil {
			t.Fatalf("seed %d: %v", region, err)
		}
	}
	confirmed := func(region int64) int64 {
		t.Helper()
		st, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: region, TypeID: item})
		if err != nil {
			t.Fatalf("read %d: %v", region, err)
		}
		return st.ConfirmedHubs
	}
	refresh := func() {
		t.Helper()
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, err := q.RefreshMarketHubConfirmation(rctx, db.RefreshMarketHubConfirmationParams{
			HubRegions: marketHubRegionIDs(), TypeIds: []int64{item},
		}); err != nil {
			t.Fatalf("refresh: %v", err)
		}
	}
	store, err := app.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer store.Rollback()
	if _, err := store.ExecContext(ctx,
		`UPDATE market_region_stats SET swept_at = now() WHERE region_id = $1 AND type_id = $2`, domain, item); err != nil {
		t.Fatalf("hold domain row: %v", err)
	}
	refresh()
	if got := confirmed(forge); got != 1 {
		t.Errorf("forge confirmed_hubs = %d while domain is held, want 1", got)
	}
	if err := store.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if got := confirmed(domain); got != 0 {
		t.Errorf("held domain row written: confirmed_hubs = %d, want 0 until the next refresh", got)
	}
	refresh()
	if got := confirmed(domain); got != 1 {
		t.Errorf("domain confirmed_hubs = %d after the store ended, want 1", got)
	}
}

// TestTrendsScoringFiltersAndDisplayAlignment verifies the volatility-normalized
// confirmed score, signal weighting, unconstrained mark display, period-matched
// ISK move display, volatile/spread_profit alignment, and new signal/hub/flow filters.
func TestTrendsScoringFiltersAndDisplayAlignment(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &regionBookTransport{books: map[int64][][]esi.MarketOrder{}})
	ctx := context.Background()
	const forge int64 = 10000002

	const (
		typeSteadyBacked  int64 = 920001
		typeSteadyStretch int64 = 920002
		typeNoisySmall    int64 = 920003
		typeVolatileCool  int64 = 920004
		typeUntrustedSpr  int64 = 920005
	)
	for id, name := range map[int64]string{
		typeSteadyBacked:  "Steady Backed Staple",
		typeSteadyStretch: "Steady Stretched Staple",
		typeNoisySmall:    "Noisy Small Mover",
		typeVolatileCool:  "Volatile Cooling Item",
		typeUntrustedSpr:  "Untrusted Wide Spread",
	} {
		if _, err := app.db.ExecContext(ctx,
			`INSERT INTO sde_types (type_id, name, group_id, published) VALUES ($1, $2, 18, 1)
			 ON CONFLICT (type_id) DO UPDATE SET name = excluded.name`, id, name); err != nil {
			t.Fatalf("seed sde_type %d: %v", id, err)
		}
	}

	now := time.Now().UTC()
	seed := func(id int64, mark, markUncon, ask, bid, flow float64, conf string, nearOrders int64,
		isk7, orders7, vol7, vol30, maTrend, holdDays, spreadProfit, spreadPct, vol30d float64,
		confirmedHubs int64, chg1, chg7, chg30, swing30 float64, signal string) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, `
			INSERT INTO market_item_prices (
				region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
				h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
				sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source,
				mark_unconstrained, ask_best, bid_best, updated_at
			) VALUES (
				$1, $2, $6, $5, $3, $6, $5,
				$5, $6, $3, $7, 1, 1,
				$9, $9, $11, $8, 'test',
				$4, $5, $6, $10
			)`,
			forge, id, mark, markUncon, ask, bid, flow, conf, nearOrders, now, vol7); err != nil {
			t.Fatalf("seed price %d: %v", id, err)
		}
		if _, err := app.db.ExecContext(ctx, `
			INSERT INTO market_region_stats (region_id, type_id, sell_orders, sell_far, isk_traded_7d, avg_orders_7d, avg_vol_7d, avg_vol_30d,
				ma_trend_pct, mover_hold_days, daily_spread_profit, spread_pct, volatility_30d, confirmed_hubs, updated_at, swept_at)
			VALUES ($1, $2, 12, 0, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)`,
			forge, id, isk7, orders7, vol7, vol30, maTrend, int64(holdDays), spreadProfit, spreadPct, vol30d, confirmedHubs, now); err != nil {
			t.Fatalf("seed stat %d: %v", id, err)
		}
		if _, err := app.db.ExecContext(ctx, `
			INSERT INTO market_value_moves (region_id, type_id, chg_1d, chg_7d, chg_30d, swing_30d, signal, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			forge, id, chg1, chg7, chg30, swing30, signal, now); err != nil {
			t.Fatalf("seed move %d: %v", id, err)
		}
	}

	// Steady Backed: 6% 7d move, 1% swing (floored to 2%), 2B ISK/day, Supported, multi-hub, clean flow.
	// Also has capped mark=1000 vs mark_unconstrained=1250 to verify unconstrained display.
	seed(typeSteadyBacked, 1000, 1250, 1300, 1200, 0.60, "high", 10,
		2_000_000_000, 80, 1_600_000, 1_200_000, 6.0, 6, 50_000_000, 7.7, 1.0,
		2, 2.0, 6.0, 10.0, 1.0, "Supported")
	// Steady Stretched: identical to Steady Backed except Stretched signal and single-hub + buy-dump flow.
	seed(typeSteadyStretch, 1250, 1250, 1300, 1200, 0.15, "high", 10,
		2_000_000_000, 80, 1_600_000, 1_200_000, 6.0, 6, 40_000_000, 7.7, 1.0,
		0, 2.0, 6.0, 10.0, 1.0, "Stretched")
	// Noisy Small: 18% 7d move, 15% swing, 150M ISK/day -> lower vol-normalized + liquidity score than Steady Backed.
	seed(typeNoisySmall, 500, 500, 520, 480, 0.50, "high", 8,
		150_000_000, 30, 300_000, 200_000, 12.0, 5, 10_000_000, 7.7, 15.0,
		0, 1.0, 18.0, 25.0, 15.0, "Supported")
	// Volatile Cooling: 22% swing, but 7d vol (100k) < 30d vol (150k) -> should still appear on volatile confirmed.
	seed(typeVolatileCool, 2000, 2000, 2100, 1900, 0.50, "high", 6,
		500_000_000, 40, 100_000, 150_000, 4.0, 4, 20_000_000, 9.5, 22.0,
		1, 3.0, 8.0, 12.0, 22.0, "Supported")
	// Untrusted Wide Spread: huge daily_spread_profit, but confidence='low' and sell_near_orders=0 -> gated out of spread_profit.
	seed(typeUntrustedSpr, 10000, 10000, 12000, 8000, 0.50, "low", 0,
		300_000_000, 20, 30_000, 20_000, 5.0, 5, 900_000_000, 33.3, 4.0,
		0, 1.0, 5.0, 8.0, 4.0, "Supported")

	if _, err := q.MergeMarketMoversRankedForRegion(ctx, db.MergeMarketMoversRankedForRegionParams{
		RegionID: forge, Now: now,
	}); err != nil {
		t.Fatalf("MergeMarketMoversRankedForRegion: %v", err)
	}
	if err := q.UpsertMarketMoversStamp(ctx, db.UpsertMarketMoversStampParams{
		RegionID: forge, RankedAt: now,
	}); err != nil {
		t.Fatalf("UpsertMarketMoversStamp: %v", err)
	}

	// 1) Confirmed rising 7d: Steady Backed outranks both Steady Stretched (0.7x) and Noisy Small (vol-normalized + liq).
	// Also verify unconstrained mark (1,250.00 ISK) is rendered instead of capped 1,000.00 ISK.
	rec := get(app, nil, "/market/trends/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /market/trends/ = %d", rec.Code)
	}
	body := rec.Body.String()
	idxBacked := strings.Index(body, "Steady Backed Staple")
	idxStretched := strings.Index(body, "Steady Stretched Staple")
	idxNoisy := strings.Index(body, "Noisy Small Mover")
	if idxBacked < 0 || idxStretched < 0 || idxNoisy < 0 {
		t.Fatalf("missing expected rows in confirmed rising")
	}
	if !(idxBacked < idxStretched && idxBacked < idxNoisy) {
		t.Errorf("ranking order wrong: backed=%d stretched=%d noisy=%d", idxBacked, idxStretched, idxNoisy)
	}
	mustContain(t, "unconstrained mark display", body, "1,250.00 ISK")

	// 2) Signal, multi-hub, and buy-dump filters.
	recFilt := get(app, nil, "/market/trends/?signal=Supported&hubs=multi&flow=clean")
	if recFilt.Code != http.StatusOK {
		t.Fatalf("GET filtered trends = %d", recFilt.Code)
	}
	filtBody := recFilt.Body.String()
	mustContain(t, "filtered trends", filtBody, "Steady Backed Staple", "Signal: Supported", "Multi-hub only", "Buy-dump hidden")
	if strings.Contains(filtBody, "Steady Stretched Staple") || strings.Contains(filtBody, "Noisy Small Mover") {
		t.Errorf("filtered trends leaked excluded rows")
	}

	// 3) Volatile confirmed includes Volatile Cooling even though avg_vol_7d < avg_vol_30d,
	//    omits spread_profit from Rank by, and falls back from spread_profit to confirmed.
	recVol := get(app, nil, "/market/trends/?mode=volatile&sort=spread_profit")
	if recVol.Code != http.StatusOK {
		t.Fatalf("GET volatile trends = %d", recVol.Code)
	}
	volBody := recVol.Body.String()
	mustContain(t, "volatile confirmed", volBody, "Volatile Cooling Item", "Volume-confirmed move")
	if strings.Contains(volBody, `value="spread_profit"`) {
		t.Errorf("volatile mode should omit spread_profit from Rank by select")
	}
	if strings.Contains(volBody, "7d vol &gt;= 30d") || strings.Contains(volBody, "7d vol >= 30d") {
		t.Errorf("volatile mode should not show 7d vol >= 30d chip")
	}

	// 4) Volatile + raw_pct keeps Volatility (30d) column visible.
	recVolRaw := get(app, nil, "/market/trends/?mode=volatile&sort=raw_pct")
	if recVolRaw.Code != http.StatusOK {
		t.Fatalf("GET volatile raw_pct = %d", recVolRaw.Code)
	}
	mustContain(t, "volatile raw_pct", recVolRaw.Body.String(), "Volatility (30d)", "22.0%")

	// 5) ISK move on period=1 displays ISK move (1d) header and the 1d score (~39.22M for Steady Backed, not 7d ~113.21M).
	recISK1 := get(app, nil, "/market/trends/?sort=isk_move&period=1")
	if recISK1.Code != http.StatusOK {
		t.Fatalf("GET isk_move 1d = %d", recISK1.Code)
	}
	mustContain(t, "isk_move 1d", recISK1.Body.String(), "ISK move (1d)", "39.22\u00a0M")

	// 6) Spread profit gates out Untrusted Wide Spread and shows the Spread column.
	recSpr := get(app, nil, "/market/trends/?sort=spread_profit")
	if recSpr.Code != http.StatusOK {
		t.Fatalf("GET spread_profit = %d", recSpr.Code)
	}
	sprBody := recSpr.Body.String()
	mustContain(t, "spread_profit", sprBody, "Steady Backed Staple", ">Spread</th>", "7.7%")
	if strings.Contains(sprBody, "Untrusted Wide Spread") {
		t.Errorf("spread_profit leaked untrusted low-confidence item")
	}

	// 7) What changed hides Rank by, shows active period chip, and has fixed footnote.
	recChg := get(app, nil, "/market/trends/?mode=changes&period=7")
	if recChg.Code != http.StatusOK {
		t.Fatalf("GET mode=changes = %d", recChg.Code)
	}
	chgBody := recChg.Body.String()
	mustContain(t, "mode=changes", chgBody, "Last 7 days")
	if strings.Contains(chgBody, `name="sort"`) {
		t.Errorf("mode=changes should hide Rank by select")
	}
}
