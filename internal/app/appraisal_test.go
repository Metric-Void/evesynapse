package app

// The appraisal core's order, floor rule and deal gating,
// plus the worker pass that stamps them onto stored
// contracts (appraisal.go, schema 056).

import (
	"context"
	"net/http"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
)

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
	// 1002 does not trade: the engine's no-real-market rule (schema 217)
	// marks its row, and the estimate takes it over.
	exec(`UPDATE market_item_prices SET no_market = true WHERE region_id = 10000002 AND type_id = 1002`)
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
	// Own-book lines value at Mark, which carries the worth tier.
	if c1.TierMix != "worth:1" || !c1.PricedAt.Valid {
		t.Errorf("9101 mix/stamp = %q/%v, want worth:1 and a stamp", c1.TierMix, c1.PricedAt)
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
		items4[0].PriceTier != module.AppraisalTierWorth {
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
	if !globalOnly.Priced || globalOnly.Tier != module.AppraisalTierFillBuy || globalOnly.UnitPrice != 500 {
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
	if !staleGlobal.Priced || staleGlobal.Tier != module.AppraisalTierFillBuy || staleGlobal.UnitPrice != 300 || staleGlobal.SourceRegionID != 19000001 {
		t.Errorf("stale global line: %+v, want priced at the best sell 300 under the floor rule, sourced globally", staleGlobal)
	}
	if res.Lines[3].Priced {
		t.Errorf("stat-less line priced: %+v, want an honest gap", res.Lines[3])
	}
}
