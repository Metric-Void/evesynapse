package app

// The appraisal core's order, floor rule and deal gating,
// plus the worker pass that stamps them onto stored
// contracts (appraisal.go, schema 056).

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
)

func TestResolveAppraisalPriceOrder(t *testing.T) {
	now := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	worth := sql.NullFloat64{Float64: 95, Valid: true}
	hourAgo, daysAgo := now.Add(-time.Hour), now.Add(-10*24*time.Hour)
	freshOwn := &db.MarketRegionStat{TypeID: 1, Worth: worth, BestSell: 100, UpdatedAt: hourAgo, SweptAt: hourAgo}
	freshNoTrades := &db.MarketRegionStat{TypeID: 1, BestSell: 100, UpdatedAt: hourAgo, SweptAt: hourAgo}
	staleOwn := &db.MarketRegionStat{TypeID: 1, Worth: worth, BestSell: 100, UpdatedAt: daysAgo, SweptAt: daysAgo}
	staleNoTrades := &db.MarketRegionStat{TypeID: 1, BestSell: 100, UpdatedAt: daysAgo, SweptAt: daysAgo}
	verifiedOwn := &db.MarketRegionStat{TypeID: 1, Worth: worth, BestSell: 100, UpdatedAt: daysAgo, SweptAt: hourAgo}
	unverifiedOwn := &db.MarketRegionStat{TypeID: 1, Worth: worth, BestSell: 100, UpdatedAt: hourAgo, SweptAt: daysAgo}
	unstampedOwn := &db.MarketRegionStat{TypeID: 1, Worth: worth, BestSell: 100, UpdatedAt: hourAgo, SweptAt: time.Unix(0, 0).UTC()}
	zeroOwn := &db.MarketRegionStat{TypeID: 1, TypicalSell: 100, UpdatedAt: hourAgo}
	tv := &db.TrueValue{TypeID: 1, EstSell: sql.NullFloat64{Float64: 80, Valid: true}, SellSource: tvSampleListing, ComputedAt: now.Add(-2 * time.Hour)}
	tvNone := &db.TrueValue{TypeID: 1, ComputedAt: now}
	tvBuild := &db.TrueValue{TypeID: 1, BuildCost: 50, ComputedAt: now.Add(-2 * time.Hour)}
	tvBuildEst := &db.TrueValue{TypeID: 1, BuildCost: 40, EstSell: sql.NullFloat64{Float64: 80, Valid: true}, SellSource: tvSampleListing, ComputedAt: now.Add(-2 * time.Hour)}
	tvAnchored := &db.TrueValue{TypeID: 1, BuildCost: 50, EstSell: sql.NullFloat64{Float64: 50, Valid: true}, ComputedAt: now.Add(-2 * time.Hour)}
	freshFB := &db.MarketStatsFallback{TypeID: 1, MedianSell: 70, FivepctSell: 60, SourceAsof: hourAgo}
	expiredFB := &db.MarketStatsFallback{TypeID: 1, MedianSell: 70, FivepctSell: 60, SourceAsof: now.Add(-72 * time.Hour)}

	cases := []struct {
		name     string
		own      *db.MarketRegionStat
		tv       *db.TrueValue
		fb       *db.MarketStatsFallback
		wantTier string
		wantUnit float64
		wantOK   bool
	}{
		{"fresh worth beats everything", freshOwn, tv, freshFB, module.AppraisalTierWorth, 95, true},
		{"no trades: the estimate beats the best sell", freshNoTrades, tv, freshFB, module.AppraisalTierEstimate, 80, true},
		{"no trades and no estimate: the fresh best sell", freshNoTrades, tvNone, freshFB, module.AppraisalTierBestSell, 100, true},
		{"stale worth yields to the estimate", staleOwn, tv, freshFB, module.AppraisalTierEstimate, 80, true},
		{"own unchanged for days but verified an hour ago is worth", verifiedOwn, tv, freshFB, module.AppraisalTierWorth, 95, true},
		{"own changed an hour ago but unverified for days yields to the estimate", unverifiedOwn, tv, freshFB, module.AppraisalTierEstimate, 80, true},
		{"a row with no sweep stamp is as fresh as its last change", unstampedOwn, tv, freshFB, module.AppraisalTierWorth, 95, true},
		{"estimate beats a live fallback", nil, tv, freshFB, module.AppraisalTierEstimate, 80, true},
		{"fallback's five-percent sell speaks over a stale row", staleOwn, tvNone, freshFB, module.AppraisalTierFallback, 60, true},
		{"floor rule: stale worth over an expired fallback", staleOwn, nil, expiredFB, module.AppraisalTierWorth, 95, true},
		{"floor rule: stale best sell when nothing traded", staleNoTrades, nil, expiredFB, module.AppraisalTierBestSell, 100, true},
		{"expired fallback alone is silence", nil, nil, expiredFB, module.AppraisalTierUnpriced, 0, false},
		{"nothing stored is unpriced", nil, nil, nil, module.AppraisalTierUnpriced, 0, false},
		{"a typical sell alone is no sell value", zeroOwn, nil, nil, module.AppraisalTierUnpriced, 0, false},
		{"build cost speaks when nothing else does", nil, tvBuild, nil, module.AppraisalTierBuildCost, 50, true},
		{"estimate beats build cost", nil, tvBuildEst, nil, module.AppraisalTierEstimate, 80, true},
		{"live fallback beats build cost", nil, tvBuild, freshFB, module.AppraisalTierFallback, 60, true},
		{"floor rule: stale worth beats build cost", staleOwn, tvBuild, nil, module.AppraisalTierWorth, 95, true},
		{"an anchored row reads as build cost, never as an estimate", nil, tvAnchored, nil, module.AppraisalTierBuildCost, 50, true},
	}
	for _, tc := range cases {
		got := resolveAppraisalPrice(tc.own, tc.tv, tc.fb, now)
		if got.tier != tc.wantTier || got.unit != tc.wantUnit || got.ok != tc.wantOK {
			t.Errorf("%s: got {%s %v %v}, want {%s %v %v}",
				tc.name, got.tier, got.unit, got.ok, tc.wantTier, tc.wantUnit, tc.wantOK)
		}
		if tc.wantOK && got.asOf.IsZero() {
			t.Errorf("%s: a priced line must carry its tier's as-of", tc.name)
		}
	}
	// The floor rule's as-of is the stale row's own stamp: the
	// reader sees the age, not a freshened date.
	got := resolveAppraisalPrice(staleOwn, nil, expiredFB, now)
	if !got.asOf.Equal(staleOwn.SweptAt) {
		t.Errorf("floor rule as-of = %v, want the stale row's %v", got.asOf, staleOwn.SweptAt)
	}
}

func TestResolveAppraisalPriceModes(t *testing.T) {
	now := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	both := &db.MarketRegionStat{TypeID: 1, TypicalSell: 100, BestSell: 100, TypicalBuy: 80, UpdatedAt: now.Add(-time.Hour)}
	sellOnly := &db.MarketRegionStat{TypeID: 1, TypicalSell: 100, BestSell: 100, UpdatedAt: now.Add(-time.Hour)}
	buyOnly := &db.MarketRegionStat{TypeID: 1, TypicalBuy: 80, UpdatedAt: now.Add(-time.Hour)}
	staleBoth := &db.MarketRegionStat{TypeID: 1, TypicalSell: 100, TypicalBuy: 80, UpdatedAt: now.Add(-10 * 24 * time.Hour)}

	cases := []struct {
		name     string
		own      *db.MarketRegionStat
		mode     string
		wantTier string
		wantUnit float64
		wantOK   bool
	}{
		{"buy reads the buy side", both, module.AppraisalModeBuy, module.AppraisalTierTypicalBuy, 80, true},
		{"buy never falls back to the sell side", sellOnly, module.AppraisalModeBuy, module.AppraisalTierUnpriced, 0, false},
		{"split midpoints the sell value and the typical buy", both, module.AppraisalModeSplit, module.AppraisalTierOwnSplit, 90, true},
		{"split uses the sell side alone and says which figure", sellOnly, module.AppraisalModeSplit, module.AppraisalTierBestSell, 100, true},
		{"split uses the buy side alone and says so", buyOnly, module.AppraisalModeSplit, module.AppraisalTierTypicalSplitBuy, 80, true},
		{"stale buy floors as buy, not sell", staleBoth, module.AppraisalModeBuy, module.AppraisalTierTypicalBuy, 80, true},
		{"sell with nothing traded is the best sell", both, module.AppraisalModeSell, module.AppraisalTierBestSell, 100, true},
	}
	for _, tc := range cases {
		got := resolveAppraisalPriceMode(tc.own, nil, nil, now, tc.mode)
		if got.tier != tc.wantTier || got.unit != tc.wantUnit || got.ok != tc.wantOK {
			t.Errorf("%s: got {%s %v %v}, want {%s %v %v}",
				tc.name, got.tier, got.unit, got.ok, tc.wantTier, tc.wantUnit, tc.wantOK)
		}
	}

	// With no buy side anywhere, buy mode stays unpriced: the sell
	// estimate, the fallback's median sell and build cost all exist.
	tv := &db.TrueValue{TypeID: 1, EstSell: sql.NullFloat64{Float64: 120, Valid: true}, SellSource: "typical", BuildCost: 90, ComputedAt: now}
	fb := &db.MarketStatsFallback{TypeID: 1, MedianSell: 110, SourceAsof: now.Add(-time.Hour)}
	if got := resolveAppraisalPriceMode(sellOnly, tv, fb, now, module.AppraisalModeBuy); got.ok || got.unit != 0 {
		t.Errorf("buy mode with only sell-side figures: got {%s %v %v}, want unpriced", got.tier, got.unit, got.ok)
	}
}

func TestAppraisalDealRatioGating(t *testing.T) {
	full := module.Appraisal{OfferedValue: 1000, PricedOffered: 2, OfferedLines: 2}
	partial := module.Appraisal{OfferedValue: 1000, PricedOffered: 1, OfferedLines: 2}

	exchange := db.PubContract{Type: "item_exchange", Price: 850}
	if ratio, ok := appraisalDealRatio(exchange, full); !ok || ratio != 0.85 {
		t.Errorf("full-coverage exchange: got %v/%v, want 0.85/true", ratio, ok)
	}
	if _, ok := appraisalDealRatio(exchange, partial); ok {
		t.Error("partial coverage must store no ratio")
	}
	if _, ok := appraisalDealRatio(db.PubContract{Type: "auction", Buyout: 0}, full); ok {
		t.Error("an auction without a buyout has no ask to judge")
	}
	if ratio, ok := appraisalDealRatio(db.PubContract{Type: "auction", Buyout: 500}, full); !ok || ratio != 0.5 {
		t.Errorf("auction judges its buyout: got %v/%v, want 0.5/true", ratio, ok)
	}
	if _, ok := appraisalDealRatio(db.PubContract{Type: "courier"}, full); ok {
		t.Error("couriers carry no contents value to judge")
	}
	if _, ok := appraisalDealRatio(exchange, module.Appraisal{}); ok {
		t.Error("no offered lines, no ratio")
	}

	// The wanted side is cost, not decoration: an exchange's
	// ratio runs over price plus the valued wants, gated on
	// full wanted coverage exactly like the offered side.
	withWants := module.Appraisal{OfferedValue: 1000, PricedOffered: 2, OfferedLines: 2,
		WantValue: 500, PricedWanted: 1, WantedLines: 1}
	if ratio, ok := appraisalDealRatio(db.PubContract{Type: "item_exchange", Price: 350}, withWants); !ok || ratio != 0.85 {
		t.Errorf("exchange with priced wants: got %v/%v, want 0.85/true ((350+500)/1000)", ratio, ok)
	}
	if ratio, ok := appraisalDealRatio(db.PubContract{Type: "item_exchange", Price: 0}, withWants); !ok || ratio != 0.5 {
		t.Errorf("wants can carry the whole cost: got %v/%v, want 0.5/true", ratio, ok)
	}
	// My case: 1 ISK plus wants worth two and a half
	// times the contents is no deal at any threshold.
	barter := module.Appraisal{OfferedValue: 1000, PricedOffered: 1, OfferedLines: 1,
		WantValue: 2499, PricedWanted: 1, WantedLines: 1}
	ratio, ok := appraisalDealRatio(db.PubContract{Type: "item_exchange", Price: 1}, barter)
	if !ok || ratio != 2.5 {
		t.Errorf("1 ISK + 2499 of wants over 1000 offered: got %v/%v, want 2.5/true", ratio, ok)
	}
	// An unpriced wanted line leaves the cost unknowable: no
	// ratio, however cheap the ISK ask looks.
	unpricedWant := module.Appraisal{OfferedValue: 1000, PricedOffered: 1, OfferedLines: 1,
		WantedLines: 1}
	if _, ok := appraisalDealRatio(db.PubContract{Type: "item_exchange", Price: 1}, unpricedWant); ok {
		t.Error("an unpriced wanted line must store no ratio")
	}
	// A free exchange with no wants still has no cost to judge.
	if _, ok := appraisalDealRatio(db.PubContract{Type: "item_exchange", Price: 0}, full); ok {
		t.Error("a zero-cost exchange has no ratio")
	}
}

// TestAppraisePublicContractsEndToEnd runs the worker pass
// over seeded pricing tables and checks the stored results
// line by line.
// TestAppraisePublicContractsWithinBudget pins the wall-clock
// budget: a pass whose budget is already spent prices nothing
// and leaves the whole slice due, and an unbounded pass then
// drains it.
func TestAppraisePublicContractsWithinBudget(t *testing.T) {
	app, conn, _ := buildCorpTestApp(t, roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
	}))
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, updated_at) VALUES (10000002, 1001, 100, 100, $1)`, now.Add(-time.Hour))
	for i, id := range []int64{9201, 9202, 9203} {
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, price, buyout,
			date_issued, date_expired, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, 'item_exchange', 900, 0, $2, $3, 'stored', 1, $2, $2)`,
			id, now.Add(-time.Hour), now.Add(7*24*time.Hour))
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
			VALUES ($1, $2, 1001, 10, true)`, int64(100+i), id)
	}

	if n := app.appraisePublicContractsWithin(ctx, time.Nanosecond); n != 0 {
		t.Fatalf("budget-spent pass appraised %d contracts, want 0", n)
	}
	if n := app.appraisePublicContracts(ctx); n != 3 {
		t.Fatalf("unbounded pass appraised %d contracts, want the 3 left due", n)
	}
}

func TestAppraisePublicContractsEndToEnd(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
	}))
	ctx := context.Background()
	now := time.Now().UTC()

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	// Pricing inputs: 1001 fresh own typical 100; 1002 stale
	// own typical with an estimate of 80; 1003 estimate only;
	// 1004 live fallback median 25; 1005 expired fallback and
	// a stale own typical of 10 (the floor rule); 1006 nothing.
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, updated_at) VALUES (10000002, 1001, 100, 100, $1)`, now.Add(-time.Hour))
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, updated_at) VALUES (10000002, 1002, 50, 50, $1)`, now.Add(-10*24*time.Hour))
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, updated_at) VALUES (10000002, 1005, 10, 10, $1)`, now.Add(-10*24*time.Hour))
	exec(`INSERT INTO true_values (type_id, build_cost, est_sell, sell_samples, sell_source, computed_at) VALUES (1002, 0, 80, 2, 'listing', $1)`, now)
	exec(`INSERT INTO true_values (type_id, build_cost, est_sell, sell_samples, sell_source, computed_at) VALUES (1003, 0, 30, 2, 'listing', $1)`, now)
	fb := func(typeID int64, median float64, asof time.Time) db.InsertMarketStatsFallbackParams {
		return db.InsertMarketStatsFallbackParams{
			RegionID: 10000002, TypeID: typeID, MedianSell: median, FivepctSell: median,
			Source: "fuzzwork", SourceAsof: asof, FetchedAt: asof,
		}
	}
	if err := q.InsertMarketStatsFallback(ctx, fb(1004, 25, now.Add(-time.Hour))); err != nil {
		t.Fatalf("seed fallback 1004: %v", err)
	}
	if err := q.InsertMarketStatsFallback(ctx, fb(1005, 99, now.Add(-72*time.Hour))); err != nil {
		t.Fatalf("seed fallback 1005: %v", err)
	}

	contract := func(id int64, typ string, price, buyout float64) {
		t.Helper()
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, price, buyout,
			date_issued, date_expired, items_state, last_cycle, first_seen, last_seen)
			VALUES ($1, 10000002, $2, $3, $4, $5, $6, 'stored', 1, $5, $5)`,
			id, typ, price, buyout, now.Add(-time.Hour), now.Add(7*24*time.Hour))
	}
	item := func(rec, contractID, typeID, qty int64, included bool) {
		t.Helper()
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
			VALUES ($1, $2, $3, $4, $5)`, rec, contractID, typeID, qty, included)
	}
	contract(9101, "item_exchange", 850, 0) // asks exactly 85% of 1000
	item(1, 9101, 1001, 10, true)
	contract(9102, "item_exchange", 100, 0) // partial coverage
	item(2, 9102, 1002, 2, true)
	item(3, 9102, 1006, 1, true)
	item(4, 9102, 1003, 3, false)    // wanted side prices too
	contract(9103, "auction", 0, 20) // buyout 20 against a fallback 25
	item(5, 9103, 1004, 1, true)
	contract(9104, "item_exchange", 5, 0) // floor-rule line
	item(6, 9104, 1005, 1, true)
	contract(9105, "item_exchange", 1, 0) // 1 ISK + priced wants: a real, small deal
	item(7, 9105, 1001, 10, true)
	item(8, 9105, 1003, 3, false)
	contract(9106, "item_exchange", 1, 0) // 1 ISK + an unpriceable want: no ratio
	item(9, 9106, 1001, 10, true)
	item(10, 9106, 1006, 1, false)

	if n := app.appraisePublicContracts(ctx); n != 6 {
		t.Fatalf("appraised %d contracts, want 6", n)
	}

	c1, err := q.GetPublicContract(ctx, 9101)
	if err != nil {
		t.Fatalf("read 9101: %v", err)
	}
	if c1.OfferedValue != 1000 || c1.PricedLines != 1 || c1.TotalLines != 1 {
		t.Errorf("9101 totals = %v (%d/%d), want 1000 (1/1)", c1.OfferedValue, c1.PricedLines, c1.TotalLines)
	}
	if !c1.DealRatio.Valid || c1.DealRatio.Float64 != 0.85 {
		t.Errorf("9101 ratio = %v, want 0.85", c1.DealRatio)
	}
	if c1.TierMix != "best_sell:1" || !c1.PricedAt.Valid {
		t.Errorf("9101 mix/stamp = %q/%v, want best_sell:1 and a stamp", c1.TierMix, c1.PricedAt)
	}

	c2, err := q.GetPublicContract(ctx, 9102)
	if err != nil {
		t.Fatalf("read 9102: %v", err)
	}
	if c2.OfferedValue != 160 || c2.WantValue != 90 {
		t.Errorf("9102 values = %v/%v, want 160 offered / 90 wanted", c2.OfferedValue, c2.WantValue)
	}
	if c2.PricedLines != 1 || c2.TotalLines != 2 || c2.DealRatio.Valid {
		t.Errorf("9102 coverage = %d/%d ratio %v, want 1/2 and no ratio",
			c2.PricedLines, c2.TotalLines, c2.DealRatio)
	}
	if c2.TierMix != "estimate:2" {
		t.Errorf("9102 mix = %q, want estimate:2", c2.TierMix)
	}

	c3, err := q.GetPublicContract(ctx, 9103)
	if err != nil {
		t.Fatalf("read 9103: %v", err)
	}
	if !c3.DealRatio.Valid || c3.DealRatio.Float64 != 0.8 {
		t.Errorf("9103 ratio = %v, want 0.8 (buyout over fallback value)", c3.DealRatio)
	}

	// 9105: the cost side is 1 ISK plus 3 x 30 of wanted
	// estimate -- 91 against 1000 offered, a genuine deal the
	// old ISK-only math would have read as 0% of value.
	c5, err := q.GetPublicContract(ctx, 9105)
	if err != nil {
		t.Fatalf("read 9105: %v", err)
	}
	if c5.OfferedValue != 1000 || c5.WantValue != 90 {
		t.Errorf("9105 values = %v/%v, want 1000 offered / 90 wanted", c5.OfferedValue, c5.WantValue)
	}
	if !c5.DealRatio.Valid || c5.DealRatio.Float64 != 0.091 {
		t.Errorf("9105 ratio = %v, want 0.091 ((1+90)/1000)", c5.DealRatio)
	}

	// 9106: the wanted line prices nowhere, so the contract
	// stores no ratio -- a 1-ISK ask must not pose as a deal
	// when part of its price is an item we cannot value.
	c6, err := q.GetPublicContract(ctx, 9106)
	if err != nil {
		t.Fatalf("read 9106: %v", err)
	}
	if c6.WantValue != 0 || c6.DealRatio.Valid {
		t.Errorf("9106 want/ratio = %v/%v, want 0 and no ratio", c6.WantValue, c6.DealRatio)
	}

	items4, err := q.ListPublicContractItems(ctx, 9104)
	if err != nil || len(items4) != 1 {
		t.Fatalf("read 9104 items: %v (%d)", err, len(items4))
	}
	if !items4[0].UnitPrice.Valid || items4[0].UnitPrice.Float64 != 10 ||
		items4[0].PriceTier != module.AppraisalTierBestSell {
		t.Errorf("9104 line = %v/%q, want the stale own 10 via the floor rule",
			items4[0].UnitPrice, items4[0].PriceTier)
	}

	// A second pass inside the refresh age reprices nothing.
	if n := app.appraisePublicContracts(ctx); n != 0 {
		t.Errorf("second pass appraised %d, want 0 (nothing due)", n)
	}
}

// The global market rule: a type with no stat at the basis
// region and a stat at ESI's global market region prices
// from the global row at the own-swept tier (its own
// swept_at governing freshness, floor rule included),
// while a type the hub carries keeps its hub row -- the
// global book is a type's own market, never a borrowed hub.
func TestAppraiseLinesWithBasisGlobalMarket(t *testing.T) {
	app, conn, _ := buildCorpTestApp(t, roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
	}))
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	// 2001: a stat only on the global market.
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, updated_at) VALUES (19000001, 2001, 500, 500, 450, $1)`, now.Add(-time.Hour))
	// 2002: stats at The Forge AND the global market; the
	// hub's own row speaks.
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, updated_at) VALUES (10000002, 2002, 700, 700, 600, $1), (19000001, 2002, 999, 999, 888, $1)`, now.Add(-time.Hour))
	// 2003: a long-stale global stat and nothing else; the
	// floor rule still prices it, as a typical, with its age.
	exec(`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, typical_buy, updated_at) VALUES (19000001, 2003, 300, 300, 0, $1)`, now.Add(-10*24*time.Hour))
	// 2004: no stat anywhere (and no estimate or fallback).
	res, err := app.AppraiseLinesWithBasis(ctx, []module.AppraisalLine{
		{TypeID: 2001, Quantity: 2, Included: true},
		{TypeID: 2002, Quantity: 1, Included: true},
		{TypeID: 2003, Quantity: 3, Included: true},
		{TypeID: 2004, Quantity: 1, Included: true},
	}, module.AppraisalBasis{RegionID: 10000002, Mode: module.AppraisalModeSell, Percent: 100})
	if err != nil {
		t.Fatalf("appraise: %v", err)
	}
	if len(res.Lines) != 4 {
		t.Fatalf("lines = %d, want 4", len(res.Lines))
	}
	globalOnly := res.Lines[0]
	if !globalOnly.Priced || globalOnly.Tier != module.AppraisalTierBestSell || globalOnly.UnitPrice != 500 {
		t.Errorf("global-only line: %+v, want priced at the best sell 500", globalOnly)
	}
	if globalOnly.SourceRegionID != 19000001 {
		t.Errorf("global-only line source region = %d, want the global market 19000001", globalOnly.SourceRegionID)
	}
	if d := globalOnly.AsOf.Sub(now.Add(-time.Hour)); d < -2*time.Second || d > 2*time.Second {
		t.Errorf("global-only line as-of = %v, want the global row's updated_at", globalOnly.AsOf)
	}
	hubOwn := res.Lines[1]
	if !hubOwn.Priced || hubOwn.UnitPrice != 700 || hubOwn.SourceRegionID != 0 {
		t.Errorf("hub-and-global line: %+v, want priced at the hub's 700 with no foreign source", hubOwn)
	}
	staleGlobal := res.Lines[2]
	if !staleGlobal.Priced || staleGlobal.Tier != module.AppraisalTierBestSell || staleGlobal.UnitPrice != 300 || staleGlobal.SourceRegionID != 19000001 {
		t.Errorf("stale global line: %+v, want priced at the best sell 300 under the floor rule, sourced globally", staleGlobal)
	}
	if res.Lines[3].Priced {
		t.Errorf("stat-less line priced: %+v, want an honest gap", res.Lines[3])
	}
}

// TestWalkSellDepthBuysCheapestFirst pins what the units cost now: a
// held sell side walked for a quantity buys from the lowest sell up,
// and a quantity past the book reports a short fill.
func TestWalkSellDepthBuysCheapestFirst(t *testing.T) {
	sells := []bookOrder{
		{OrderID: 3, Price: 12, VolumeRemain: 100},
		{OrderID: 1, Price: 10, VolumeRemain: 50},
		{OrderID: 2, Price: 11, VolumeRemain: 30},
	}
	sortBookSide(sells)
	orders := bookDepthOrders(sells, false)

	val, filled, used := walkDepth(orders, 90)
	if want := 50*10.0 + 30*11.0 + 10*12.0; val != want || filled != 90 || used != 3 {
		t.Fatalf("walk 90 = %v ISK, %d units, %d orders; want %v, 90, 3", val, filled, used, want)
	}
	if val, filled, _ := walkDepth(orders, 500); filled != 180 || val != 50*10.0+30*11.0+100*12.0 {
		t.Fatalf("walk past the book = %v ISK, %d units; want every order, 180 units", val, filled)
	}
	if buys := bookDepthOrders(sells, true); buys[0].price != 12 {
		t.Fatalf("buy side starts at %v; want the highest, 12", buys[0].price)
	}
}
