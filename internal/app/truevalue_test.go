package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/pricing"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// True values (schema 051): the contracts filter's honesty, the
// worker pass's arithmetic over a fixture SDE, and every
// consumer's resolution order -- The Forge's swept typical
// sell, then the estimated sell, then unpriced. The guide's
// average prices nothing, anywhere.
// ---------------------------------------------------------------------------

func TestTrueValueContractFilters(t *testing.T) {
	thin := map[int64]float64{11567: 550e9, 2001: 2e6}
	ships := map[int64]bool{11567: true}

	// The netting pricer: our own stored prices in the house
	// order (Forge worth, then the stored estimated sell, then
	// the Forge best sell, then the stored build cost). 3010
	// carries both worth and an estimate and the worth must win;
	// 3012 an estimate and a best sell, and the estimate wins;
	// 3013 only a best sell; 3002 only an
	// estimated sell; 3004 is in no house source and stays
	// unpriced (CCP's published prices are never a price, so
	// the pricer does not take them); 3006 only
	// a build cost (a cost input to the netting arithmetic,
	// quoted as nobody's price); 3007 a legacy anchored row
	// -- its figure names no evidence tier, so it is no
	// estimate, and it too nets at its build cost.
	priceOf := tvStoredPricerFrom(
		tvMarketSell{
			worth:    map[int64]float64{34: 5.5, 3001: 250, 3010: 100, 3011: 1e10},
			bestSell: map[int64]float64{3012: 80, 3013: 40},
		},
		map[int64]db.TrueValue{
			3012: {TypeID: 3012, EstSell: sql.NullFloat64{Float64: 60, Valid: true}, SellSource: tvSampleListing},
			3002: {TypeID: 3002, EstSell: sql.NullFloat64{Float64: 45, Valid: true}, SellSource: tvSampleListing},
			3006: {TypeID: 3006, BuildCost: 33},
			3007: {TypeID: 3007, BuildCost: 70, EstSell: sql.NullFloat64{Float64: 70, Valid: true}},
			3010: {TypeID: 3010, EstSell: sql.NullFloat64{Float64: 90, Valid: true}, SellSource: tvSampleListing},
		})
	for id, want := range map[int64]float64{34: 5.5, 3001: 250, 3002: 45, 3006: 33, 3007: 70, 3010: 100, 3012: 60, 3013: 40} {
		if got, ok := priceOf(id); !ok || got != want {
			t.Errorf("priceOf(%d) = (%v, %v), want (%v, true)", id, got, ok, want)
		}
	}
	for _, id := range []int64{3004, 9999} {
		if _, ok := priceOf(id); ok {
			t.Errorf("priceOf priced %d, which nothing of ours knows", id)
		}
	}

	// The stored-estimate invariant: a figure counts as an
	// estimated sell only when an evidence tier stands behind
	// it. A legacy anchored row (the build cost copied into
	// the sell column, no tier named) reads as no estimate to
	// every consumer.
	if _, ok := storedEstimate(db.TrueValue{EstSell: sql.NullFloat64{Float64: 70, Valid: true}}); ok {
		t.Error("anchored row read as an estimate")
	}
	if est, ok := storedEstimate(db.TrueValue{EstSell: sql.NullFloat64{Float64: 70, Valid: true}, SellSource: tvSampleListing}); !ok || est != 70 {
		t.Errorf("tier-backed row = (%v, %v), want (70, true)", est, ok)
	}
	if _, ok := storedEstimate(db.TrueValue{}); ok {
		t.Error("empty row read as an estimate")
	}

	// Item-list filter: exactly the thin type, at an in-band
	// unit price (the single shape).
	item := func(id int64, qty int64) tvPublicContractItem {
		return tvPublicContractItem{TypeID: id, Quantity: qty, IsIncluded: true}
	}
	if id, unit, shape, ok := tvContractSampleFor(590e9, []tvPublicContractItem{item(11567, 1)}, thin, ships, priceOf); !ok || id != 11567 || unit != 590e9 || shape != tvContractShapeSingle {
		t.Errorf("clean hull contract = (%d, %v, %q, %v), want (11567, 590e9, single, true)", id, unit, shape, ok)
	}
	if _, _, _, ok := tvContractSampleFor(55e9, []tvPublicContractItem{item(11567, 1)}, thin, ships, priceOf); ok {
		t.Error("scam-priced hull contract sampled")
	}
	if _, _, _, ok := tvContractSampleFor(590e9, []tvPublicContractItem{item(11567, 2)}, thin, ships, priceOf); ok {
		t.Error("two-hull contract sampled (ships sample at quantity 1)")
	}
	if _, _, _, ok := tvContractSampleFor(590e9, []tvPublicContractItem{item(9999, 1)}, thin, ships, priceOf); ok {
		t.Error("contract for a non-thin type sampled")
	}
	// A non-ship thin type samples per unit across quantity.
	if id, unit, shape, ok := tvContractSampleFor(9e6, []tvPublicContractItem{item(2001, 5)}, thin, ships, priceOf); !ok || id != 2001 || unit != 1.8e6 || shape != tvContractShapeSingle {
		t.Errorf("bulk contract = (%d, %v, %q, %v), want (2001, 1.8e6, single, true)", id, unit, shape, ok)
	}

	// The fitted shape: one hull plus other items, netted at
	// stored prices, the residual under the same band. A hull
	// with minerals aboard is a fit whose price the netting
	// can speak for -- the shape titans actually trade in.
	fitted := []tvPublicContractItem{item(11567, 1), item(3001, 2), item(3002, 3)}
	if id, unit, shape, ok := tvContractSampleFor(590e9, fitted, thin, ships, priceOf); !ok || id != 11567 || unit != 590e9-635 || shape != tvContractShapeFitted {
		t.Errorf("fitted hull contract = (%d, %v, %q, %v), want (11567, %v, fitted, true)", id, unit, shape, ok, 590e9-635)
	}
	if id, unit, shape, ok := tvContractSampleFor(590e9, []tvPublicContractItem{item(11567, 1), item(34, 500)}, thin, ships, priceOf); !ok || id != 11567 || unit != 590e9-2750 || shape != tvContractShapeFitted {
		t.Errorf("hull plus minerals = (%d, %v, %q, %v), want (11567, %v, fitted, true)", id, unit, shape, ok, 590e9-2750)
	}
	// The residual must still land in the band: netting 30B
	// of modules out of a 130B contract leaves 100B against
	// a 110B floor.
	heavy := []tvPublicContractItem{item(11567, 1), item(3011, 3)}
	if _, _, _, ok := tvContractSampleFor(130e9, heavy, thin, ships, priceOf); ok {
		t.Error("fitted contract with an out-of-band residual sampled")
	}
	// An extra item stored prices cannot value rejects the
	// contract outright -- the residual would be a guess.
	if _, _, _, ok := tvContractSampleFor(590e9, []tvPublicContractItem{item(11567, 1), item(9999, 1)}, thin, ships, priceOf); ok {
		t.Error("fitted contract with an unpriceable extra sampled")
	}
	// Two thin hulls aboard: which one is the subject is
	// ambiguous, netting or not.
	thin2 := map[int64]float64{11567: 550e9, 2001: 2e6, 22852: 44e9}
	ships2 := map[int64]bool{11567: true, 22852: true}
	if _, _, _, ok := tvContractSampleFor(600e9, []tvPublicContractItem{item(11567, 1), item(22852, 1)}, thin2, ships2, priceOf); ok {
		t.Error("two-thin-hull contract sampled")
	}
	// A second thin type of any kind aboard rejects too.
	if _, _, _, ok := tvContractSampleFor(590e9, []tvPublicContractItem{item(11567, 1), item(2001, 5)}, thin, ships, priceOf); ok {
		t.Error("fitted contract with another thin type aboard sampled")
	}
	// Two units of the hull is not the fitted shape either.
	if _, _, _, ok := tvContractSampleFor(590e9, []tvPublicContractItem{item(11567, 2), item(3001, 1)}, thin, ships, priceOf); ok {
		t.Error("fitted contract with two hulls sampled")
	}

	// Ship types no longer price through this function at
	// all: they feed every tier into the learned correction
	// (truevalue_learn.go, pinned in truevalue_learn_test.go).
	// What remains here is the tiered estimate thin NON-ship
	// types still use, over the samples inside their anchor's
	// band: the strongest tier with two samples speaks --
	// recorded sales over likely sales over asks -- and a
	// lone sample at any tier cannot.
	tiered := func(p float64, source string) tvContractSample {
		return tvContractSample{price: p, at: time.Now(), source: source}
	}
	if est, source, n, ok := estimatedSellTiered([]tvContractSample{
		tiered(600e9, tvSampleFulfilled), tiered(620e9, tvSampleFulfilled),
		tiered(590e9, tvSampleListing), tiered(595e9, tvSampleListing), tiered(598e9, tvSampleListing),
	}); !ok || est != 610e9 || source != tvSampleFulfilled || n != 2 {
		t.Errorf("fulfilled over listings = (%v, %q, %d, %v), want (610e9, fulfilled, 2, true)", est, source, n, ok)
	}
	if est, source, n, ok := estimatedSellTiered([]tvContractSample{
		tiered(600e9, tvSampleFulfilled),
		tiered(500e9, tvSampleVanished), tiered(520e9, tvSampleVanished),
		tiered(590e9, tvSampleListing), tiered(610e9, tvSampleListing),
	}); !ok || est != 510e9 || source != tvSampleVanished || n != 2 {
		t.Errorf("vanished over listings = (%v, %q, %d, %v), want (510e9, vanished, 2, true)", est, source, n, ok)
	}
	if est, source, n, ok := estimatedSellTiered([]tvContractSample{
		tiered(600e9, tvSampleFulfilled), tiered(500e9, tvSampleVanished), tiered(590e9, tvSampleListing),
	}); ok || est != 0 || source != "" || n != 3 {
		t.Errorf("one sample per tier = (%v, %q, %d, %v), want no estimate (0, \"\", 3, false)", est, source, n, ok)
	}

	// The vanish margin: gone a day or more before expiry is
	// an exit expiry cannot explain; gone inside it is not
	// evidence.
	nowT := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	if !tvVanishedBeforeExpiry(nowT, nowT.Add(25*time.Hour)) {
		t.Error("vanished 25h before expiry not counted")
	}
	if tvVanishedBeforeExpiry(nowT, nowT.Add(23*time.Hour)) {
		t.Error("vanished 23h before expiry counted")
	}
	if tvVanishedBeforeExpiry(nowT, nowT.Add(-time.Hour)) {
		t.Error("vanished after expiry counted")
	}

	// Thin: The Forge trades too little of it, or nothing at all.
	volume := map[int64]float64{2: 3, 3: 5000}
	if !isThinType(volume, 2) || isThinType(volume, 3) || !isThinType(volume, 9999) {
		t.Error("thin classification wrong (low-volume thin, healthy not, untraded thin)")
	}
}

// TestTrueValueWorkerPass runs the pass over a fixture SDE and
// pins its arithmetic, its thin-market rule, and its honesty
// about what is not manufacturable.
//
// Fixture economics: mineral 34 sweeps The Forge at a typical
// sell of 5 (guide: average 5.5, adjusted 4, volume huge).
// Facility: Sotiyo role bonuses 0.99 mat / 0.95 cost, T2 rig
// -2.4% at the null multiplier 2.1 -> matFactor 0.940104;
// reference index 0.02 -> fee rate 0.02*0.95 + 0.0025 + 0.04 =
// 0.0615 of EIV.
func TestTrueValueWorkerPass(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now().UTC()

	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (6, 'Ship'), (900, 'Fixture')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (25, 'Titan', 6), (910, 'Fixture Goods', 900)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(34, 'Tritanium', 910, 2, 1),
			(5001, 'Fixture Component', 910, 2, 1),
			(5003, 'Fixture Titan', 25, 2, 1),
			(6001, 'Fixture Widget', 910, 2, 1)`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds) VALUES
			(7001, 5001, 1, 100, 300),
			(7003, 5003, 1, 1, 3600),
			(7006, 6001, 1, 100, 60)`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(7001, 34, 100),
			(7003, 5001, 10),
			(7006, 34, 2)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35827, 2600, 0.99), (35827, 2601, 0.95),
			(37147, 2594, -2.4), (37147, 2357, 2.1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	guide := []db.UpsertGuidePriceParams{
		{TypeID: 34, AveragePrice: 5.5, AdjustedPrice: 4},
		{TypeID: 5001, AveragePrice: 0, AdjustedPrice: 500},
		{TypeID: 5003, AveragePrice: 0, AdjustedPrice: 999},
		{TypeID: 6001, AveragePrice: 100, AdjustedPrice: 90},
	}
	for _, g := range guide {
		if err := q.UpsertGuidePrice(ctx, g); err != nil {
			t.Fatalf("seed guide: %v", err)
		}
	}
	if err := q.UpsertGuidePricesMeta(ctx, db.UpsertGuidePricesMetaParams{
		FetchedAt: now, CachedUntil: mustTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("seed guide meta: %v", err)
	}
	stats := []db.UpsertMarketRegionStatParams{
		{RegionID: 10000002, TypeID: 34, BestSell: 5, TypicalSell: 5, AvgDailyVolume: 1_000_000, UpdatedAt: now},
		{RegionID: 10000002, TypeID: 6001, BestSell: 95, TypicalSell: 95, AvgDailyVolume: 5000, UpdatedAt: now},
	}
	for _, s := range stats {
		if err := q.UpsertMarketRegionStat(ctx, s); err != nil {
			t.Fatalf("seed stats: %v", err)
		}
	}
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: trueValueReferenceSystemID, Activity: "manufacturing", CostIndex: 0.02,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}

	app.refreshTrueValues(ctx)

	// Component: ceil(100 x .9 x .940104) = 85 of 34 at 5 =
	// 425, plus fee EIV 400 x .0615 = 24.6 -> 449.6. Thin
	// (no average): no contract evidence has spoken, so no
	// estimated sell is stored -- the build cost is not a
	// price and is never stored as one.
	comp, err := q.GetTrueValue(ctx, 5001)
	if err != nil {
		t.Fatalf("component true value: %v", err)
	}
	if math.Abs(comp.BuildCost-449.6) > 0.01 {
		t.Errorf("component build cost = %v, want 449.6", comp.BuildCost)
	}
	if comp.EstSell.Valid || comp.SellSamples != 0 || comp.SellSource != "" {
		t.Errorf("component est = %+v samples %d source %q, want no estimate stored", comp.EstSell, comp.SellSamples, comp.SellSource)
	}

	// Titan (hull ME 2): ceil(10 x .98 x .940104) = 10
	// components at 449.6 = 4496, plus fee EIV 5000 x .0615
	// = 307.5 -> 4803.5.
	titan, err := q.GetTrueValue(ctx, 5003)
	if err != nil {
		t.Fatalf("titan true value: %v", err)
	}
	if math.Abs(titan.BuildCost-4803.5) > 0.01 {
		t.Errorf("titan build cost = %v, want 4803.5", titan.BuildCost)
	}
	if titan.EstSell.Valid {
		t.Errorf("titan est = %+v, want no estimate stored (no contract evidence)", titan.EstSell)
	}

	// Healthy widget (average + real volume): a build cost
	// is stored, but no estimated sell -- the market rules.
	widget, err := q.GetTrueValue(ctx, 6001)
	if err != nil {
		t.Fatalf("widget true value: %v", err)
	}
	if widget.BuildCost <= 0 {
		t.Errorf("widget build cost = %v, want a stored cost", widget.BuildCost)
	}
	if widget.EstSell.Valid {
		t.Errorf("healthy type has an estimated sell (%v); the market price must rule alone", widget.EstSell.Float64)
	}

	// The mineral is not manufacturable: no row.
	if _, err := q.GetTrueValue(ctx, 34); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("mineral true value err = %v, want no row", err)
	}
}

// TestTrueValuePassIdlesOnUnchangedInputs: a completed pass
// does not run again while its inputs (the guide's vintage,
// the sweep's stamp) are unchanged -- a row deleted behind
// its back stays deleted -- and runs again as soon as an
// input moves.
func TestTrueValuePassIdlesOnUnchangedInputs(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now().UTC()

	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (6, 'Ship'), (900, 'Fixture')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (25, 'Titan', 6), (910, 'Fixture Goods', 900)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(34, 'Tritanium', 910, 2, 1),
			(5001, 'Fixture Component', 910, 2, 1),
			(6001, 'Fixture Widget', 910, 2, 1)`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds) VALUES
			(7001, 5001, 1, 100, 300),
			(7006, 6001, 1, 100, 60)`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(7001, 34, 100),
			(7006, 34, 2)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35827, 2600, 0.99), (35827, 2601, 0.95),
			(37147, 2594, -2.4), (37147, 2357, 2.1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	for _, g := range []db.UpsertGuidePriceParams{
		{TypeID: 34, AveragePrice: 5.5, AdjustedPrice: 4},
		{TypeID: 5001, AveragePrice: 0, AdjustedPrice: 500},
		{TypeID: 6001, AveragePrice: 100, AdjustedPrice: 90},
	} {
		if err := q.UpsertGuidePrice(ctx, g); err != nil {
			t.Fatalf("seed guide: %v", err)
		}
	}
	if err := q.UpsertGuidePricesMeta(ctx, db.UpsertGuidePricesMetaParams{
		FetchedAt: now, CachedUntil: mustTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("seed guide meta: %v", err)
	}
	for _, s := range []db.UpsertMarketRegionStatParams{
		{RegionID: 10000002, TypeID: 34, BestSell: 5, TypicalSell: 5, AvgDailyVolume: 1_000_000, UpdatedAt: now},
		{RegionID: 10000002, TypeID: 6001, BestSell: 95, TypicalSell: 95, AvgDailyVolume: 5000, UpdatedAt: now},
	} {
		if err := q.UpsertMarketRegionStat(ctx, s); err != nil {
			t.Fatalf("seed stats: %v", err)
		}
	}
	mirrorStatsToItemPrices(t, conn)
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: trueValueReferenceSystemID, Activity: "manufacturing", CostIndex: 0.02,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}

	app.refreshTrueValues(ctx)
	if _, err := q.GetTrueValue(ctx, 6001); err != nil {
		t.Fatalf("first pass stored no widget row: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM true_values WHERE type_id = 6001`); err != nil {
		t.Fatalf("delete widget row: %v", err)
	}

	// Unchanged inputs: the pass idles, so the deleted row is
	// not recomputed.
	app.refreshTrueValues(ctx)
	if _, err := q.GetTrueValue(ctx, 6001); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unchanged inputs: widget row err = %v, want no row (the pass ran)", err)
	}

	// The sweep's stamp moves: the pass runs again and the
	// row returns.
	if _, err := conn.ExecContext(ctx, `UPDATE market_region_stats SET updated_at = $1 WHERE region_id = 10000002`, now.Add(2*time.Hour)); err != nil {
		t.Fatalf("move sweep stamp: %v", err)
	}
	app.refreshTrueValues(ctx)
	if _, err := q.GetTrueValue(ctx, 6001); err != nil {
		t.Fatalf("moved inputs: widget row not recomputed: %v", err)
	}
}

// TestTrueValueCorpusPricing: the stored public-contract
// corpus is the listing tier's price of record, and ships
// price from it the abyssal way (truevalue_learn.go). Two
// bare asks inside the titan's band price it through its own
// bounded factor -- the shrunk weighted median of their log
// ratios to its build cost; a prize ship with NO blueprint
// at all (no build cost, no ladder) prices from the learned
// level of its own asks -- a fitted contract netted at
// stored prices, a 9x outlier trimmed -- and a contract
// carrying two thin hulls speaks for neither.
func TestTrueValueCorpusPricing(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now().UTC()

	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (6, 'Ship'), (900, 'Fixture')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (25, 'Titan', 6), (910, 'Fixture Goods', 900)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(34, 'Tritanium', 910, 2, 1),
			(5001, 'Fixture Component', 910, 2, 1),
			(5003, 'Fixture Titan', 25, 2, 1),
			(5005, 'Fixture Prize Ship', 25, 2, 1)`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds) VALUES
			(7001, 5001, 1, 100, 300),
			(7003, 5003, 1, 1, 3600)`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(7001, 34, 100),
			(7003, 5001, 10)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35827, 2600, 0.99), (35827, 2601, 0.95),
			(37147, 2594, -2.4), (37147, 2357, 2.1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	guide := []db.UpsertGuidePriceParams{
		{TypeID: 34, AveragePrice: 5.5e6, AdjustedPrice: 4e6},
		{TypeID: 5001, AveragePrice: 0, AdjustedPrice: 5e8},
		{TypeID: 5003, AveragePrice: 0, AdjustedPrice: 999},
	}
	for _, g := range guide {
		if err := q.UpsertGuidePrice(ctx, g); err != nil {
			t.Fatalf("seed guide: %v", err)
		}
	}
	if err := q.UpsertGuidePricesMeta(ctx, db.UpsertGuidePricesMetaParams{
		FetchedAt: now, CachedUntil: mustTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("seed guide meta: %v", err)
	}
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: 10000002, TypeID: 34, BestSell: 5e6, TypicalSell: 5e6, AvgDailyVolume: 1_000_000, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed stats: %v", err)
	}
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: trueValueReferenceSystemID, Activity: "manufacturing", CostIndex: 0.02,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}

	// The corpus: live item exchanges with their item lists
	// stored, as the contract sweep leaves them.
	contracts := []struct {
		id    int64
		price float64
		items []tvPublicContractItem
	}{
		{9001, 5.3e9, []tvPublicContractItem{{TypeID: 5003, Quantity: 1, IsIncluded: true}}},
		{9002, 6.1e9, []tvPublicContractItem{{TypeID: 5003, Quantity: 1, IsIncluded: true}}},
		{9003, 4e10, []tvPublicContractItem{{TypeID: 5005, Quantity: 1, IsIncluded: true}}},
		{9004, 5e10, []tvPublicContractItem{{TypeID: 5005, Quantity: 1, IsIncluded: true}}},
		{9005, 6e10, []tvPublicContractItem{{TypeID: 5005, Quantity: 1, IsIncluded: true}}},
		{9006, 9e11, []tvPublicContractItem{{TypeID: 5005, Quantity: 1, IsIncluded: true}}},
		{9007, 52e9, []tvPublicContractItem{{TypeID: 5005, Quantity: 1, IsIncluded: true}, {TypeID: 34, Quantity: 500, IsIncluded: true}}},
		{9008, 7e10, []tvPublicContractItem{{TypeID: 5005, Quantity: 1, IsIncluded: true}, {TypeID: 5003, Quantity: 1, IsIncluded: true}}},
	}
	recordID := int64(1)
	for _, c := range contracts {
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO pub_contracts (contract_id, region_id, type, price, date_issued, date_expired, items_state, first_seen, last_seen)
			 VALUES ($1, 10000002, 'item_exchange', $2, $3, $4, 'stored', $3, $3)`,
			c.id, c.price, now.Add(-24*time.Hour), now.Add(7*24*time.Hour)); err != nil {
			t.Fatalf("seed contract %d: %v", c.id, err)
		}
		for _, it := range c.items {
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
				 VALUES ($1, $2, $3, $4, $5)`,
				recordID, c.id, it.TypeID, it.Quantity, it.IsIncluded); err != nil {
				t.Fatalf("seed contract item: %v", err)
			}
			recordID++
		}
	}

	app.refreshTrueValues(ctx)

	// Titan: build cost at the evidence fixture's scale
	// (4803.5e6); its two in-band corpus asks price it
	// through its own factor: the weighted median log ratio
	// (the lower ask's, log(5.3e9 / 4803.5e6)) shrunk by its
	// effective count, 2/(2+6) -- 4803.5e6 x exp(0.25 x
	// 0.09836) = 4.9231e9. The two-hull contract 9008 is no
	// sample.
	titan, err := q.GetTrueValue(ctx, 5003)
	if err != nil {
		t.Fatalf("titan true value: %v", err)
	}
	if math.Abs(titan.BuildCost-4803.5e6) > 1 {
		t.Errorf("titan build cost = %v, want 4803.5e6", titan.BuildCost)
	}
	if !titan.EstSell.Valid || math.Abs(titan.EstSell.Float64-4.9231e9) > 1e6 || titan.SellSource != tvSampleListing || titan.SellSamples != 2 {
		t.Errorf("titan est = %+v source %q samples %d, want ~4.9231e9 from 2 corpus listings",
			titan.EstSell, titan.SellSource, titan.SellSamples)
	}

	// Prize ship: no blueprint, so build cost 0 and no
	// ladder; its asks set a learned level (the fitted one
	// netted to 49.5e9, the 9e11 outlier trimmed): the
	// survivors' weighted mean log price, exp(24.6226) =
	// 4.9373e10.
	prize, err := q.GetTrueValue(ctx, 5005)
	if err != nil {
		t.Fatalf("prize ship true value: %v", err)
	}
	if prize.BuildCost != 0 {
		t.Errorf("prize build cost = %v, want 0 (no blueprint)", prize.BuildCost)
	}
	if !prize.EstSell.Valid || math.Abs(prize.EstSell.Float64-4.9373e10) > 4e8 ||
		prize.SellSource != tvSampleListing || prize.SellSamples != 4 {
		t.Errorf("prize est = %+v source %q samples %d, want ~4.9373e10 from 4 contracts",
			prize.EstSell, prize.SellSource, prize.SellSamples)
	}
}

// TestTrueValueLeafPriceHouseOrder: a BOM leaf prices in the
// house order inside the pass itself, the stored estimated
// sell when the sweep has no typical for it, and a leaf only
// the guide knows (average and adjusted both present) prices
// nothing, leaving the product that builds from it unpriced
// rather than fossil-priced.
func TestTrueValueLeafPriceHouseOrder(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now().UTC()

	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (900, 'Fixture')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (910, 'Fixture Goods', 900)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(7001, 'Fixture Exotic', 910, 2, 1),
			(7002, 'Fixture Fossil', 910, 2, 1),
			(6002, 'Fixture Gadget', 910, 2, 1),
			(6003, 'Fixture Gizmo', 910, 2, 1)`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds) VALUES
			(8002, 6002, 1, 100, 60),
			(8003, 6003, 1, 100, 60)`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(8002, 7001, 10),
			(8003, 7002, 5)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35827, 2600, 0.99), (35827, 2601, 0.95),
			(37147, 2594, -2.4), (37147, 2357, 2.1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	// The fossil leaf carries the guide's full hand, an
	// average and an adjusted, and nothing else.
	if err := q.UpsertGuidePrice(ctx, db.UpsertGuidePriceParams{
		TypeID: 7002, AveragePrice: 50, AdjustedPrice: 40,
	}); err != nil {
		t.Fatalf("seed guide: %v", err)
	}
	if err := q.UpsertGuidePricesMeta(ctx, db.UpsertGuidePricesMetaParams{
		FetchedAt: now, CachedUntil: mustTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("seed guide meta: %v", err)
	}
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: trueValueReferenceSystemID, Activity: "manufacturing", CostIndex: 0.02,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}
	// The exotic leaf's stored estimate from an earlier pass.
	seedTrueValue(t, q, 7001, 90, 123, 2)
	// The Forge's market is swept (the pass waits until it is), but
	// prices neither leaf.
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: defaultMarketRegion, TypeID: 34, BestSell: 5, TypicalSell: 5, AvgDailyVolume: 1_000_000, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed stats: %v", err)
	}

	app.refreshTrueValues(ctx)

	// Gadget: ceil(10 x .9 x .940104) = 9 exotic at the stored
	// estimate 123 = 1107. No guide row for 7001, so no EIV
	// base exists and the job fee is left out entirely.
	gadget, err := q.GetTrueValue(ctx, 6002)
	if err != nil {
		t.Fatalf("gadget true value: %v", err)
	}
	if math.Abs(gadget.BuildCost-1107) > 0.01 {
		t.Errorf("gadget build cost = %v, want 1107 (leaves at the stored estimated sell)", gadget.BuildCost)
	}

	// Gizmo: its only leaf prices from nothing the house
	// trusts, so the gizmo stays unpriced, no row at all.
	if _, err := q.GetTrueValue(ctx, 6003); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("gizmo true value err = %v, want no row (guide-priced leaves price nothing)", err)
	}
}

// tvPricesTransport serves one price guide; every other call
// fails (the page fetches its book and finds none, which the
// market page renders honestly).
type tvPricesTransport struct{ calls int }

func (s *tvPricesTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.calls++
	header := make(http.Header)
	if req.URL.Path == "/markets/prices/" {
		header.Set("Expires", time.Now().Add(2*time.Hour).UTC().Format(http.TimeFormat))
		body, _ := json.Marshal([]esi.MarketPrice{
			{TypeID: 11567, AveragePrice: 0, AdjustedPrice: 64840457150.95},
			{TypeID: 3001, AveragePrice: 250, AdjustedPrice: 200},
			{TypeID: 3002, AveragePrice: 0, AdjustedPrice: 40},
			{TypeID: 3005, AveragePrice: 777, AdjustedPrice: 700},
		})
		return &http.Response{StatusCode: http.StatusOK, Header: header,
			Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	}
	if strings.HasPrefix(req.URL.Path, "/markets/10000002/orders/") {
		// An empty book: the page renders its price cards
		// from the guide alone.
		return &http.Response{StatusCode: http.StatusOK, Header: header,
			Body: io.NopCloser(strings.NewReader(`[]`))}, nil
	}
	return &http.Response{StatusCode: http.StatusInternalServerError, Header: header,
		Body: io.NopCloser(strings.NewReader(`{"error":"fixture"}`))}, nil
}

func seedTrueValue(t *testing.T, q *db.Queries, typeID int64, build, est float64, samples int64) {
	t.Helper()
	estv := sql.NullFloat64{}
	if est > 0 {
		estv = sql.NullFloat64{Float64: est, Valid: true}
	}
	// A seeded estimate represents a tier-backed one (the
	// only kind the worker writes): two or more samples name
	// the listing tier behind it.
	source := ""
	if est > 0 && samples >= 2 {
		source = tvSampleListing
	}
	if err := q.UpsertTrueValues(context.Background(), db.UpsertTrueValuesParams{
		TypeIds: []int64{typeID}, BuildCosts: []float64{build}, EstSells: []float64{estv.Float64},
		HasEsts: []bool{estv.Valid}, SellSamples: []int64{samples}, SellSources: []string{source},
		ComputedAt: time.Now().UTC(), ProfileVersion: trueValueProfileVersion,
	}); err != nil {
		t.Fatalf("seed true value %d: %v", typeID, err)
	}
}

// TestTrueValueFitPricing: an Avatar-hulled fit prices its
// hull at the estimated sell, not at CCP's 64.8B fossil --
// in the stored reprice and in the fitting tool's own sum.
// A line the sweep prices goes at its Forge typical; a line
// only the guide knows (3005: average 777, adjusted 700)
// prices nothing at all.
func TestTrueValueFitPricing(t *testing.T) {
	transport := &tvPricesTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedTrueValue(t, q, 11567, 550e9, 590e9, 4)
	seedTrueValue(t, q, 3002, 30, 45, 2) // a module tier too: avg 0, adj 40, est 45
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: 10000002, TypeID: 3001, BestSell: 250, TypicalSell: 250, AvgDailyVolume: 100,
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed region stat: %v", err)
	}

	saved := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: "Avatar fixture", ShipTypeID: 11567, IsPublic: true,
		CreatedAt: saved, UpdatedAt: saved,
		ItemsJson: `{"name":"Avatar fixture","shipTypeId":11567,"items":[{"typeId":3001,"qty":2},{"typeId":3002,"qty":3},{"typeId":3005,"qty":1}]}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}

	if stored, limited := app.refreshGuidePrices(ctx); limited || !stored {
		t.Fatalf("guide refresh = (stored %v, limited %v), want (true, false)", stored, limited)
	}
	got, err := q.GetPublicFitting(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := 590e9 + 2*250 + 3*45 // hull at est, 3001 at Forge typical, 3002 at est; 3005 unpriced
	if got.TotalPrice != want {
		t.Errorf("repriced fit = %v ISK, want %v (hull at estimated sell, not the 64.8B adjusted)", got.TotalPrice, want)
	}

	doc := &fitview.FitDoc{
		ShipTypeID: 11567,
		Items:      []fitview.FitDocItem{{TypeID: 3001, Qty: 2}, {TypeID: 3002, Qty: 3}, {TypeID: 3005, Qty: 1}},
	}
	cost := app.FitBuilder().FitCost(ctx, doc, nil)
	if cost.HullRaw != 590e9 || cost.TotalRaw != want {
		t.Errorf("FitCost hull/total = %v / %v, want 590e9 / %v", cost.HullRaw, cost.TotalRaw, want)
	}
	if cost.Unpriced != 1 {
		t.Errorf("FitCost unpriced lines = %d, want 1 (the guide-average-only module)", cost.Unpriced)
	}
}

// TestTrueValueItemPage: the item page of a contract-traded
// type shows Build cost and Estimated sell with its basis,
// and CCP's adjusted price no longer poses as the price;
// a healthy type's page is untouched.
func TestTrueValueItemPage(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (6, 'Ship'), (900, 'Fixture')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (25, 'Titan', 6), (910, 'Fixture Minerals', 900)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(11567, 'Avatar', 25, 2, 1),
			(34, 'Tritanium', 910, 2, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	app.pricesMu.Lock()
	app.prices = map[int64]esi.MarketPrice{
		11567: {TypeID: 11567, AveragePrice: 0, AdjustedPrice: 64840457150.95},
		34:    {TypeID: 34, AveragePrice: 5.9, AdjustedPrice: 5},
	}
	app.pricesMu.Unlock()

	seedTrueValue(t, q, 11567, 550e9, 590e9, 4)
	// A stored row with no estimated sell behind it: the page
	// shows its build cost as the value, labeled as build cost,
	// and never presents it as an estimated sell.
	seedTrueValue(t, q, 34, 4.2, 0, 0)

	code, body := getPage(t, app, cookie, "/items/type/11567/")
	if code != http.StatusOK {
		t.Fatalf("avatar page: status %d", code)
	}
	mustContain(t, "/items/type/11567/", body,
		"Build cost", "550,000,000,000",
		"Estimated sell", "590,000,000,000", "from 4 public contracts",
	)
	if strings.Contains(body, "Adjusted price") || strings.Contains(body, "64,840,457,150.95") {
		t.Error("avatar page still presents CCP's adjusted price")
	}

	code, body = getPage(t, app, cookie, "/items/type/34/")
	if code != http.StatusOK {
		t.Fatalf("tritanium page: status %d", code)
	}
	mustContain(t, "/items/type/34/", body, "ISK, Build cost")
	if strings.Contains(body, "Estimated sell") {
		t.Error("build-cost-only type's page presents its build cost as an estimated sell")
	}
}

// TestTrueValueMarketPage: the market page's valuation card for
// a contract-traded type presents the stored true-value estimate
// and its basis line.
func TestTrueValueMarketPage(t *testing.T) {
	transport := &tvPricesTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	if err := q.UpsertTypeName(ctx, db.UpsertTypeNameParams{TypeID: 11567, Name: "Avatar"}); err != nil {
		t.Fatalf("seed type name: %v", err)
	}
	seedTrueValue(t, q, 11567, 550e9, 590e9, 4)
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	code, body := getPage(t, app, cookie, "/market/?type=11567&region=10000002")
	if code != http.StatusOK {
		t.Fatalf("market page: status %d", code)
	}
	mustContain(t, "/market/ avatar", body,
		`kpi-k">Estimated value`,
		"590,000,000,000",
		"from 4 public contracts",
	)
}

// TestTrueValueNetWorthFallback: net worth and the daily
// sampler price a hangar in the house order -- the Forge
// typical beats the guide average where both exist, and the
// estimated sell covers both a type the guide lacks entirely
// and one whose only guide price is the adjusted fossil.
func TestTrueValueNetWorthFallback(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	seedSnapshot(t, q, fixtureCharA, esi.SnapWallet, 1000.5)
	seedSnapshot(t, q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 31, TypeID: 34, Quantity: 100}, // Forge typical 6 (guide average 5 must not win)
		{ItemID: 32, TypeID: 5001, Quantity: 1}, // guide adjusted 40 only; est 700
		{ItemID: 33, TypeID: 4242, Quantity: 2}, // no guide row at all; est 500
	})
	setHomeLayout(t, q, user.ID, `[{"id":"networth"}]`)
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	if err := q.UpsertGuidePrice(ctx, db.UpsertGuidePriceParams{
		TypeID: 34, AdjustedPrice: 4, AveragePrice: 5,
	}); err != nil {
		t.Fatalf("seed guide: %v", err)
	}
	if err := q.UpsertGuidePrice(ctx, db.UpsertGuidePriceParams{
		TypeID: 5001, AdjustedPrice: 40, AveragePrice: 0,
	}); err != nil {
		t.Fatalf("seed guide: %v", err)
	}
	if err := q.UpsertGuidePricesMeta(ctx, db.UpsertGuidePricesMetaParams{
		FetchedAt: time.Now().UTC(), CachedUntil: mustTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("seed guide meta: %v", err)
	}
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: 10000002, TypeID: 34, BestSell: 6, TypicalSell: 6, AvgDailyVolume: 1_000_000,
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed region stat: %v", err)
	}
	seedTrueValue(t, q, 5001, 650, 700, 2)
	seedTrueValue(t, q, 4242, 480, 500, 2)

	// Assets: 100x6 + 1x700 + 2x500 = 2300; total 3300.50,
	// every stack priced.
	app.foldAssetLocationValues(ctx, ch, true)
	code, body := getPage(t, app, cookie, "/")
	if code != http.StatusOK {
		t.Fatalf("GET /: status %d", code)
	}
	mustContain(t, "/", body, "2,300.00", "3,300.50")
	if strings.Contains(body, "items priced") {
		t.Error("net worth reports partial coverage when every stack priced via true values")
	}

	app.sampleWalletHistory(ctx, ch, time.Now())
	rows, err := q.ListWalletHistorySamples(ctx, db.ListWalletHistorySamplesParams{
		UserID: user.ID, CharacterID: fixtureCharA,
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("samples: %v (%d rows)", err, len(rows))
	}
	if !rows[0].NetWorth.Valid || rows[0].NetWorth.Float64 != 3300.5 {
		t.Errorf("sample net worth = %+v, want 3300.5 (same order as the widget)", rows[0].NetWorth)
	}
}

// TestFitPricingGlobalMarketFill: a global-market type (its only
// swept book is the global region's) prices in fit valuation at
// its global typical -- in the stored reprice and in the fitting
// tool's own sum -- and the own-swept global typical beats its
// stored estimated sell. A type holding both a Forge row and a
// global row prices from The Forge.
func TestFitPricingGlobalMarketFill(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	now := time.Now().UTC()
	seed := func(regionID, typeID int64, typical float64) {
		t.Helper()
		if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
			RegionID: regionID, TypeID: typeID, BestSell: typical, TypicalSell: typical, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed region stat (%d, %d): %v", regionID, typeID, err)
		}
	}
	// 3010, the hull: the global book only.
	seed(globalMarketRegion, 3010, 7_500_000)
	// 3007, an item: the global book only, plus an estimated
	// sell far below it -- the swept global typical must win.
	seed(globalMarketRegion, 3007, 5_000_000)
	seedTrueValue(t, q, 3007, 300, 400, 3)
	// 3008, an item holding both books: The Forge wins.
	seed(defaultMarketRegion, 3008, 100)
	seed(globalMarketRegion, 3008, 999)
	// Each row traded at its price in the last 7 days, so its worth
	// speaks ahead of the stored estimate.
	if _, err := app.db.ExecContext(ctx, `UPDATE market_region_stats SET isk_traded_7d = typical_sell, avg_vol_7d = 1 WHERE type_id IN (3007, 3008, 3010)`); err != nil {
		t.Fatalf("seed traded averages: %v", err)
	}

	saved := now.Add(-48 * time.Hour).Truncate(time.Second)
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: "Global fixture", ShipTypeID: 3010, IsPublic: true,
		CreatedAt: saved, UpdatedAt: saved,
		ItemsJson: `{"name":"Global fixture","shipTypeId":3010,"items":[{"typeId":3007,"qty":2},{"typeId":3008,"qty":3}]}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}

	app.repriceFittings(ctx)
	got, err := q.GetPublicFitting(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := float64(7_500_000 + 2*5_000_000 + 3*100)
	if got.TotalPrice != want {
		t.Errorf("repriced fit = %v ISK, want %v (hull and 3007 at their global typicals, 3008 at its Forge typical)", got.TotalPrice, want)
	}

	doc := &fitview.FitDoc{
		ShipTypeID: 3010,
		Items:      []fitview.FitDocItem{{TypeID: 3007, Qty: 2}, {TypeID: 3008, Qty: 3}},
	}
	cost := app.FitBuilder().FitCost(ctx, doc, nil)
	if cost.HullRaw != 7_500_000 || cost.TotalRaw != want {
		t.Errorf("FitCost hull/total = %v / %v, want 7500000 / %v (the global fill, same as the reprice)", cost.HullRaw, cost.TotalRaw, want)
	}
	if cost.Unpriced != 0 {
		t.Errorf("FitCost unpriced lines = %d, want 0 (every line holds a swept typical)", cost.Unpriced)
	}
}

// TestFitPricingGlobalOnlyReprice: with no Forge typical and no
// estimated sell anywhere in the database, a fit whose types
// price only from the global book still reprices -- the stored
// reprice's source guard counts the global book as a price
// source, not just The Forge's.
func TestFitPricingGlobalOnlyReprice(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	now := time.Now().UTC()
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: globalMarketRegion, TypeID: 3010, BestSell: 7_500_000, TypicalSell: 7_500_000, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed region stat: %v", err)
	}
	saved := now.Add(-48 * time.Hour).Truncate(time.Second)
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: "Global only fixture", ShipTypeID: 3010, IsPublic: true,
		CreatedAt: saved, UpdatedAt: saved,
		ItemsJson: `{"name":"Global only fixture","shipTypeId":3010,"items":[]}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}
	if n := app.repriceFittings(ctx); n != 1 {
		t.Fatalf("repriced fits = %d, want 1 (the global book alone is a price source)", n)
	}
	got, err := q.GetPublicFitting(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalPrice != 7_500_000 {
		t.Errorf("repriced fit = %v ISK, want 7500000 (the hull at its global typical)", got.TotalPrice)
	}
}

// TestHouseValuationsFollowTheAppraisalOrder: assets, net worth and
// profit value a unit in the appraisal tool's order. A fresh Forge
// worth wins; a traded item's stale row still speaks over a stored
// estimate (estimates price only items with no real market) and over
// the outside fallback, and still speaks when nothing else can; a build cost prices only what nothing else
// does; the guide average prices nothing.
func TestHouseValuationsFollowTheAppraisalOrder(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	now := time.Now().UTC()
	stale := now.Add(-2 * fallbackOwnFresh)

	stat := func(typeID int64, sell float64, at time.Time) {
		t.Helper()
		if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
			RegionID: defaultMarketRegion, TypeID: typeID, BestSell: sell, TypicalSell: sell, AvgDailyVolume: 1000,
			UpdatedAt: at, SweptAt: at,
		}); err != nil {
			t.Fatalf("seed region stat %d: %v", typeID, err)
		}
	}
	fallback := func(typeID int64, median float64, asOf time.Time) {
		t.Helper()
		if err := q.InsertMarketStatsFallback(ctx, db.InsertMarketStatsFallbackParams{
			RegionID: defaultMarketRegion, TypeID: typeID, MedianSell: median, FivepctSell: median, Source: "fuzzwork",
			SourceAsof: asOf, FetchedAt: asOf,
		}); err != nil {
			t.Fatalf("seed fallback %d: %v", typeID, err)
		}
	}
	stat(9001, 100, now) // fresh worth beats the estimate
	seedTrueValue(t, q, 9001, 0, 80, 2)
	stat(9002, 100, stale) // a traded item's stale row keeps speaking over an estimate
	seedTrueValue(t, q, 9002, 0, 80, 2)
	stat(9003, 100, stale) // stale, but its own trades beat the outside fallback
	fallback(9003, 90, now)
	stat(9004, 100, stale) // stale worth when the fallback expired
	// One unit a day traded at 100: worth 100 on each row.
	if _, err := app.db.ExecContext(ctx, `UPDATE market_region_stats SET isk_traded_7d = 100, avg_vol_7d = 1 WHERE type_id IN (9001, 9002, 9003, 9004)`); err != nil {
		t.Fatalf("seed trades: %v", err)
	}
	fallback(9004, 90, now.Add(-2*fallbackHardExpiry))
	seedTrueValue(t, q, 9005, 33, 0, 0) // build cost only
	if err := q.UpsertGuidePrice(ctx, db.UpsertGuidePriceParams{TypeID: 9006, AveragePrice: 50, AdjustedPrice: 40}); err != nil {
		t.Fatalf("seed guide: %v", err)
	}

	values := app.houseValuations(ctx, []int64{9001, 9002, 9003, 9004, 9005, 9006})
	for id, want := range map[int64]float64{9001: 100, 9002: 100, 9003: 100, 9004: 100, 9005: 33} {
		if got, ok := houseValueOf(values, id); !ok || got != want {
			t.Errorf("value of %d = (%v, %v), want (%v, true)", id, got, ok, want)
		}
	}
	if got, ok := houseValueOf(values, 9006); ok {
		t.Errorf("guide-only type valued at %v, want unpriced", got)
	}
}

// TestTrueValueContractOnlyPrices pins contract-only ask medians: a
// type with no order-book price and no build cost gets a stored
// estimate from 5+ single-item live and vanished-before-expiry asks,
// materializes into market_item_prices as contract_history, keeps
// its age for 30 days when asks thin out, and clears once expired; a
// type with fewer than 5 qualifying asks or with a market price does
// not take a contract-only estimate, and one that gains a market price
// loses it. With no Forge market price at all the pass waits.
func TestTrueValueContractOnlyPrices(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (6, 'Ship'), (17, 'Commodity'), (900, 'Fixture')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (474, 'Acceleration Gate Keys', 17), (910, 'Fixture Goods', 900)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(34, 'Tritanium', 910, 2, 1),
			(5001, 'Fixture Component', 910, 2, 1),
			(28260, 'Contract Key', 474, 0, 1),
			(28261, 'Thin Contract Key', 474, 0, 1),
			(28262, 'Market Priced Key', 474, 2, 1),
			(28263, 'Retired Ask Key', 474, 0, 1)`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds) VALUES
			(7001, 5001, 1, 100, 300)`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(7001, 34, 100)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35827, 2600, 0.99), (35827, 2601, 0.95),
			(37147, 2594, -2.4), (37147, 2357, 2.1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	for _, g := range []db.UpsertGuidePriceParams{
		{TypeID: 34, AveragePrice: 5.5, AdjustedPrice: 4},
		{TypeID: 5001, AveragePrice: 0, AdjustedPrice: 500},
	} {
		if err := q.UpsertGuidePrice(ctx, g); err != nil {
			t.Fatalf("seed guide: %v", err)
		}
	}
	if err := q.UpsertGuidePricesMeta(ctx, db.UpsertGuidePricesMetaParams{
		FetchedAt: now, CachedUntil: mustTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("seed guide meta: %v", err)
	}
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: trueValueReferenceSystemID, Activity: "manufacturing", CostIndex: 0.02,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}

	recordID := int64(1)
	seedContract := func(id int64, price float64, departedAt *time.Time, expiredAt time.Time, items []tvPublicContractItem) {
		var dep sql.NullTime
		if departedAt != nil {
			dep = sql.NullTime{Time: *departedAt, Valid: true}
		}
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO pub_contracts (contract_id, region_id, type, price, date_issued, date_expired, items_state, first_seen, last_seen, departed_at)
			 VALUES ($1, 10000002, 'item_exchange', $2, $3, $4, 'stored', $3, $3, $5)`,
			id, price, now.Add(-48*time.Hour), expiredAt, dep); err != nil {
			t.Fatalf("seed contract %d: %v", id, err)
		}
		for _, it := range items {
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
				 VALUES ($1, $2, $3, $4, $5)`,
				recordID, id, it.TypeID, it.Quantity, it.IsIncluded); err != nil {
				t.Fatalf("seed contract item: %v", err)
			}
			recordID++
		}
	}

	vanishedAt := now.Add(-6 * time.Hour)
	futureExp := now.Add(7 * 24 * time.Hour)

	// Type 28260 is contract-only. Three live single-item asks (5M, 6M
	// a unit, 7M) and a bundle with Tritanium (no single subject) are
	// asks; two watched listings left before expiry at 8M and 9M (the
	// observation store's likely sales). Likely sales outrank asks, so
	// it prices at their median, 8.5M.
	seedContract(10001, 5_000_000, nil, futureExp, []tvPublicContractItem{{TypeID: 28260, Quantity: 1, IsIncluded: true}})
	seedContract(10002, 12_000_000, nil, futureExp, []tvPublicContractItem{{TypeID: 28260, Quantity: 2, IsIncluded: true}})
	seedContract(10003, 7_000_000, nil, futureExp, []tvPublicContractItem{{TypeID: 28260, Quantity: 1, IsIncluded: true}})
	seedContract(10007, 90_000_000, nil, futureExp, []tvPublicContractItem{{TypeID: 28260, Quantity: 1, IsIncluded: true}, {TypeID: 34, Quantity: 10, IsIncluded: true}})
	for i, price := range []float64{8_000_000, 9_000_000} {
		if _, err := conn.ExecContext(ctx, `INSERT INTO true_value_contract_observations
			(contract_id, region_id, type_id, shape, listed_price, sample_price, first_seen_at, last_seen_at, expires_at, vanished_at)
			VALUES ($1, 10000002, 28260, 'single', $2, $2, $3, $4, $5, $4)`,
			20001+int64(i), price, now.Add(-72*time.Hour), vanishedAt, futureExp); err != nil {
			t.Fatalf("seed vanished observation: %v", err)
		}
	}

	// Type 28261: four live asks and no sales: with no build cost to
	// band against, asks alone need tvEvidenceOnlyMinListings.
	for i := int64(0); i < 4; i++ {
		seedContract(10100+i, 4_000_000, nil, futureExp, []tvPublicContractItem{{TypeID: 28261, Quantity: 1, IsIncluded: true}})
	}

	// Type 28262 has a Forge market price: not contract-only.
	for i := int64(0); i < 5; i++ {
		seedContract(10200+i, 10_000_000, nil, futureExp, []tvPublicContractItem{{TypeID: 28262, Quantity: 1, IsIncluded: true}})
	}

	// Type 28263 carries a row from the retired contract-ask median
	// and no contracts now: the pass clears its estimate.
	if _, err := conn.ExecContext(ctx, `INSERT INTO true_values (type_id, build_cost, est_sell, sell_samples, sell_source, computed_at, profile_version)
		VALUES (28263, 0, 1000000, 5, 'contract_asks', $1, $2)`, now, trueValueProfileVersion); err != nil {
		t.Fatalf("seed retired row: %v", err)
	}
	// Type 28262 carries a contract estimate from before it had a
	// market price: once the market prices it, the pass clears it.
	if _, err := conn.ExecContext(ctx, `INSERT INTO true_values (type_id, build_cost, est_sell, sell_samples, sell_source, computed_at, profile_version)
		VALUES (28262, 0, 9000000, 5, 'listing', $1, $2)`, now, trueValueProfileVersion); err != nil {
		t.Fatalf("seed stale contract row: %v", err)
	}

	// No Forge market price yet: the pass waits instead of taking
	// every contract item for contract-only.
	app.refreshTrueValues(ctx)
	if _, err := q.GetTrueValue(ctx, 28260); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("pass without market prices wrote 28260 (err %v), want it to wait", err)
	}

	for _, st := range []db.UpsertMarketRegionStatParams{
		{RegionID: defaultMarketRegion, TypeID: 34, BestSell: 5, TypicalSell: 5, AvgDailyVolume: 1_000_000, UpdatedAt: now},
		{RegionID: defaultMarketRegion, TypeID: 28262, BestSell: 25_000_000, TypicalSell: 25_000_000, AvgDailyVolume: 5, UpdatedAt: now},
	} {
		if err := q.UpsertMarketRegionStat(ctx, st); err != nil {
			t.Fatalf("seed stats: %v", err)
		}
	}
	app.refreshTrueValues(ctx)

	got, err := q.GetTrueValue(ctx, 28260)
	if err != nil {
		t.Fatalf("get contract-only true value: %v", err)
	}
	if !got.EstSell.Valid || math.Abs(got.EstSell.Float64-8_500_000) > 1 || got.SellSamples != 2 || got.SellSource != tvSampleVanished {
		t.Fatalf("28260 true_value = %+v, want EstSell=8.5M from 2 %q samples", got, tvSampleVanished)
	}
	if basis := trueValueBasis(got); basis != "from 2 likely sales" {
		t.Errorf("trueValueBasis(28260) = %q, want %q", basis, "from 2 likely sales")
	}
	ip, ok := app.GetItemPrice(ctx, defaultMarketRegion, 28260)
	if !ok || ip.Source != pricing.SourceContractHistory || math.Abs(ip.SellRef-8_500_000) > 1 {
		t.Fatalf("28260 ItemPrice = %+v (ok=%v), want contract_history 8.5M", ip, ok)
	}

	if got, err := q.GetTrueValue(ctx, 28261); err != nil || got.EstSell.Valid {
		t.Errorf("28261 (4 asks, no sales) true_value = %+v (%v), want a row with no estimate", got, err)
	}
	if ip, ok := app.GetItemPrice(ctx, defaultMarketRegion, 28261); ok && ip.Source == pricing.SourceContractHistory {
		t.Errorf("28261 priced from asks alone: %+v", ip)
	}
	if got, err := q.GetTrueValue(ctx, 28262); err != nil || got.EstSell.Valid {
		t.Errorf("28262 (market-priced) true_value = %+v (%v), want its contract estimate cleared", got, err)
	}
	if got, err := q.GetTrueValue(ctx, 28263); err != nil || got.EstSell.Valid || got.SellSource != "" {
		t.Errorf("28263 (retired ask row) = %+v (%v), want its estimate cleared", got, err)
	}
}

func TestBlueprintObservationCorpusIngest(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// Seed minimal SDE, guide, Forge stats, and cost index so refreshTrueValues runs.
	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (9, 'Blueprint'), (900, 'Fixture')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (105, 'Blueprint', 9), (910, 'Fixture Goods', 900)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
			(34, 'Tritanium', 910, 2, 1),
			(5001, 'Fixture Component', 910, 2, 1),
			(7001, 'Fixture Blueprint', 105, 0, 1)`,
		`INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds, copying_time_seconds, research_me_time_seconds, research_te_time_seconds) VALUES
			(7001, 5001, 1, 100, 300, 240, 105, 105)`,
		`INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
			(7001, 34, 100)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(35827, 2600, 0.99), (35827, 2601, 0.95),
			(37147, 2594, -2.4), (37147, 2357, 2.1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	if err := q.UpsertGuidePrice(ctx, db.UpsertGuidePriceParams{TypeID: 34, AveragePrice: 5.5, AdjustedPrice: 4}); err != nil {
		t.Fatalf("seed guide: %v", err)
	}
	if err := q.UpsertGuidePricesMeta(ctx, db.UpsertGuidePricesMetaParams{
		FetchedAt: now, CachedUntil: mustTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("seed guide meta: %v", err)
	}
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: defaultMarketRegion, TypeID: 34, BestSell: 5, TypicalSell: 5, AvgDailyVolume: 1_000_000, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed stats: %v", err)
	}
	if err := q.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
		SolarSystemID: trueValueReferenceSystemID, Activity: "manufacturing", CostIndex: 0.02,
	}); err != nil {
		t.Fatalf("seed cost index: %v", err)
	}

	recordID := int64(1)
	seedBPContract := func(id, issuerID int64, price float64, issued, expired time.Time, departed, storedAt *time.Time, isCopy bool, runs, me, te int64, extraItem bool) {
		t.Helper()
		var dep, stored sql.NullTime
		if departed != nil {
			dep = sql.NullTime{Time: *departed, Valid: true}
		}
		if storedAt != nil {
			stored = sql.NullTime{Time: *storedAt, Valid: true}
		}
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO pub_contracts (contract_id, region_id, type, issuer_id, price, date_issued, date_expired, items_state, first_seen, last_seen, departed_at, items_stored_at)
			 VALUES ($1, 10000002, 'item_exchange', $2, $3, $4, $5, 'stored', $4, $4, $6, $7)`,
			id, issuerID, price, issued, expired, dep, stored); err != nil {
			t.Fatalf("seed bp contract %d: %v", id, err)
		}
		var runsVal sql.NullInt64
		if isCopy {
			runsVal = sql.NullInt64{Int64: runs, Valid: true}
		}
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included, is_blueprint_copy, runs, material_efficiency, time_efficiency)
			 VALUES ($1, $2, 7001, 1, TRUE, $3, $4, $5, $6)`,
			recordID, id, isCopy, runsVal, me, te); err != nil {
			t.Fatalf("seed bp item %d: %v", id, err)
		}
		recordID++
		if extraItem {
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
				 VALUES ($1, $2, 34, 10, TRUE)`,
				recordID, id); err != nil {
				t.Fatalf("seed extra item %d: %v", id, err)
			}
			recordID++
		}
	}

	futureExp := now.Add(7 * 24 * time.Hour)
	pastExp := now.Add(-12 * time.Hour)
	van6h := now.Add(-6 * time.Hour)
	issued48h := now.Add(-48 * time.Hour)
	issued4h := now.Add(-4 * time.Hour)

	// (a) Initial backfill corpus:
	// 20001: live BPC (10 runs, ME 10, TE 20), sub-1M price (500k) to also test confirmed sale harvest.
	seedBPContract(20001, fixtureCharA, 500_000, issued48h, futureExp, nil, nil, true, 10, 10, 20, false)
	// 20002: live researched BPO (ME 10, TE 20).
	seedBPContract(20002, 500, 120_000_000, issued48h, futureExp, nil, nil, false, 0, 10, 20, false)
	// 20003: already departed-before-expiry BPC (7d backfill warm start).
	seedBPContract(20003, 500, 38_000_000, issued48h, futureExp, &van6h, nil, true, 10, 10, 20, false)
	// Excluded rows: unresearched BPO (0/0), unknown-runs BPC (runs 0), multi-item bundle, expired unsold.
	seedBPContract(20004, 500, 10_000_000, issued48h, futureExp, nil, nil, false, 0, 0, 0, false)
	seedBPContract(20005, 500, 10_000_000, issued48h, futureExp, nil, nil, true, 0, 10, 20, false)
	seedBPContract(20006, 500, 10_000_000, issued48h, futureExp, nil, nil, true, 10, 10, 20, true)
	seedBPContract(20007, 500, 99_000_000, issued48h, pastExp, &van6h, nil, true, 10, 10, 20, false)

	// (c) Cancel-and-relist test fixtures (exact variant: type 7001, copy, 10 runs, ME 10, TE 20):
	// 20010 (issuer 501, 50M, vanished -6h) + 20011 (issuer 501, 45M strictly lower, issued -4h) -> 20010 EXCLUDED.
	seedBPContract(20010, 501, 50_000_000, issued48h, futureExp, &van6h, nil, true, 10, 10, 20, false)
	seedBPContract(20011, 501, 45_000_000, issued4h, futureExp, nil, nil, true, 10, 10, 20, false)
	// 20012 (issuer 502, 40M, vanished -6h) + 20013 (issuer 502, 40M same-price restock, issued -4h) -> 20012 KEPT.
	seedBPContract(20012, 502, 40_000_000, issued48h, futureExp, &van6h, nil, true, 10, 10, 20, false)
	seedBPContract(20013, 502, 40_000_000, issued4h, futureExp, nil, nil, true, 10, 10, 20, false)
	// 20014 (issuer 503, 42M, vanished -6h) + 20015 (issuer 504 different seller, 35M, issued -4h) -> 20014 KEPT.
	seedBPContract(20014, 503, 42_000_000, issued48h, futureExp, &van6h, nil, true, 10, 10, 20, false)
	seedBPContract(20015, 504, 35_000_000, issued4h, futureExp, nil, nil, true, 10, 10, 20, false)

	// Seed a linked character who finished contract 20001 (500k BPC sale).
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	charContracts, _ := json.Marshal([]esi.Contract{{
		ContractID:    20001,
		IssuerID:      fixtureCharA,
		AcceptorID:    777777,
		Type:          "item_exchange",
		Status:        "finished",
		Price:         500_000,
		DateIssued:    issued48h.Format(time.RFC3339),
		DateCompleted: now.Add(-2 * time.Hour).Format(time.RFC3339),
	}})
	if err := q.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: fixtureCharA, Kind: esi.SnapContracts, Payload: string(charContracts),
		FetchedAt: now, CachedUntil: sql.NullTime{Time: now.Add(time.Hour), Valid: true},
	}); err != nil {
		t.Fatalf("seed character contracts snapshot: %v", err)
	}

	app.refreshTrueValues(ctx)

	// Verify ingest inclusion/exclusion and confirmed sale harvest.
	type obsRow struct {
		shape      string
		isCopy     bool
		runs       int32
		me, te     int16
		issuerID   int64
		vanishedAt sql.NullTime
		sold       bool
	}
	loadObs := func() map[int64]obsRow {
		t.Helper()
		rows, err := conn.QueryContext(ctx,
			`SELECT contract_id, shape, is_copy, runs, me, te, issuer_id, vanished_at, sold FROM true_value_contract_observations`)
		if err != nil {
			t.Fatalf("query observations: %v", err)
		}
		defer rows.Close()
		out := make(map[int64]obsRow)
		for rows.Next() {
			var id int64
			var r obsRow
			if err := rows.Scan(&id, &r.shape, &r.isCopy, &r.runs, &r.me, &r.te, &r.issuerID, &r.vanishedAt, &r.sold); err != nil {
				t.Fatalf("scan observation: %v", err)
			}
			out[id] = r
		}
		return out
	}

	obs := loadObs()
	if r, ok := obs[20001]; !ok || r.shape != tvContractShapeBPCopy || !r.isCopy || r.runs != 10 || r.me != 10 || r.te != 20 || !r.sold || !r.vanishedAt.Valid {
		t.Fatalf("20001 (confirmed BPC sale) = %+v (ok=%v), want bp_copy sold=true vanished", r, ok)
	}
	if r, ok := obs[20002]; !ok || r.shape != tvContractShapeBPResearch || r.isCopy || r.runs != 0 || r.me != 10 || r.te != 20 || r.vanishedAt.Valid {
		t.Fatalf("20002 (live researched BPO) = %+v (ok=%v), want live bp_research", r, ok)
	}
	if r, ok := obs[20003]; !ok || r.shape != tvContractShapeBPCopy || !r.vanishedAt.Valid || r.sold {
		t.Fatalf("20003 (backfilled vanished BPC) = %+v (ok=%v), want vanished bp_copy", r, ok)
	}
	for _, excluded := range []int64{20004, 20005, 20006, 20007} {
		if r, ok := obs[excluded]; ok {
			t.Errorf("contract %d should be excluded, got %+v", excluded, r)
		}
	}

	// (b) Incremental arrival + departure before expiry -> vanished with zero ESI exit probes.
	storedNow := now.Add(time.Minute)
	seedBPContract(20020, 505, 44_000_000, now, futureExp, nil, &storedNow, true, 10, 8, 16, false)
	if _, err := conn.ExecContext(ctx, `UPDATE pub_contracts SET departed_at = $1 WHERE contract_id = 20002`, now.Add(-time.Hour)); err != nil {
		t.Fatalf("depart 20002: %v", err)
	}
	app.refreshTrueValues(ctx)

	obs = loadObs()
	if r, ok := obs[20020]; !ok || r.shape != tvContractShapeBPCopy || r.me != 8 || r.te != 16 {
		t.Fatalf("20020 (incremental BPC) = %+v (ok=%v), want bp_copy 8/16", r, ok)
	}
	if r := obs[20002]; !r.vanishedAt.Valid {
		t.Fatalf("20002 should be marked vanished after departing before expiry, got %+v", r)
	}
	probes, err := q.ListTVExitProbes(ctx, db.ListTVExitProbesParams{
		ProbeAfter: now.Add(-tvExitProbeWindow),
		MaxRows:    50,
	})
	if err != nil {
		t.Fatalf("list exit probes: %v", err)
	}
	if len(probes) != 0 {
		t.Errorf("ListTVExitProbes returned %d blueprint rows, want 0", len(probes))
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("ESI calls during blueprint sync/vanish = %d, want 0", calls)
	}

	// (c) The blueprint evidence is ranked like every type's
	// (tvObservationSample, rankContractEvidence): each observation sits in
	// one tier, and a same-issuer relist at a lower price within 24h
	// (20010 at 50M, relisted by issuer 501 as 20011 at 45M) is no sale,
	// while a same-price restock (20012) and another issuer's undercut
	// (20014) stay likely sales.
	samples, err := q.ListTVObservationSamples(ctx, db.ListTVObservationSamplesParams{
		Blueprints: true, VanishedSince: now.Add(-tvBPEvidenceRetention), IncludeLive: true, AsOf: now,
	})
	if err != nil {
		t.Fatalf("list blueprint evidence: %v", err)
	}
	byContract := make(map[int64]db.ListTVObservationSamplesRow, len(samples))
	for _, r := range samples {
		byContract[r.ContractID] = r
	}
	wantTier := map[int64]string{20001: tvSampleFulfilled, 20003: tvSampleVanished, 20012: tvSampleVanished, 20014: tvSampleVanished, 20020: tvSampleListing}
	for id, want := range wantTier {
		r, ok := byContract[id]
		if !ok {
			t.Errorf("contract %d missing from the blueprint evidence", id)
			continue
		}
		if s, ok := tvObservationSample(r); !ok || s.source != want {
			t.Errorf("contract %d tier = %q (kept %v), want %q", id, s.source, ok, want)
		}
	}
	if r, ok := byContract[20010]; !ok || !r.UndercutRelist {
		t.Errorf("20010 = %+v (ok=%v), want flagged as an undercut relist", r, ok)
	} else if _, kept := tvObservationSample(r); kept {
		t.Error("20010 (undercut relist) kept as evidence; it is no sale")
	}

	// (d) 90-day purge for vanished blueprints vs 240-day retention for non-blueprints.
	if _, err := conn.ExecContext(ctx, `UPDATE true_value_contract_observations SET vanished_at = $1 WHERE contract_id = 20003`, now.Add(-95*24*time.Hour)); err != nil {
		t.Fatalf("age bp 20003 past 90d: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE true_value_contract_observations SET vanished_at = $1 WHERE contract_id = 20012`, now.Add(-85*24*time.Hour)); err != nil {
		t.Fatalf("age bp 20012 to 85d: %v", err)
	}
	// Non-blueprint vanished observations: 120d (must survive) and 245d (must purge).
	for _, nb := range []struct {
		id  int64
		age time.Duration
	}{
		{20090, 120 * 24 * time.Hour},
		{20091, 245 * 24 * time.Hour},
	} {
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO true_value_contract_observations (contract_id, region_id, type_id, shape, listed_price, sample_price, first_seen_at, last_seen_at, expires_at, vanished_at)
			 VALUES ($1, 10000002, 5001, 'single', 10000000, 10000000, $2, $2, $3, $4)`,
			nb.id, now.Add(-nb.age-24*time.Hour), now.Add(-nb.age+7*24*time.Hour), now.Add(-nb.age)); err != nil {
			t.Fatalf("seed non-bp observation %d: %v", nb.id, err)
		}
	}

	// A confirmed sale is never purged, however old (schema 219).
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO true_value_contract_observations (contract_id, region_id, type_id, shape, listed_price, sample_price, first_seen_at, last_seen_at, expires_at, vanished_at, sold)
		 VALUES (20092, 10000002, 5001, 'single', 10000000, 10000000, $1, $1, $2, $3, true)`,
		now.Add(-401*24*time.Hour), now.Add(-393*24*time.Hour), now.Add(-400*24*time.Hour)); err != nil {
		t.Fatalf("seed old sale: %v", err)
	}
	// While a type has 15 observations or fewer, none go for age: a
	// rare item keeps every sighting.
	app.purgeContractObservations(ctx, now)
	obs = loadObs()
	for _, id := range []int64{20003, 20012, 20090, 20091, 20092} {
		if _, exists := obs[id]; !exists {
			t.Errorf("observation %d purged while its type has 15 or fewer", id)
		}
	}
	// Past the floor the retention ages apply, sales excepted.
	var bpType int64
	if err := conn.QueryRowContext(ctx, `SELECT type_id FROM true_value_contract_observations WHERE contract_id = 20003`).Scan(&bpType); err != nil {
		t.Fatalf("blueprint type: %v", err)
	}
	for i := int64(0); i < 15; i++ {
		for j, typeID := range []int64{5001, bpType} {
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO true_value_contract_observations (contract_id, region_id, type_id, shape, listed_price, sample_price, first_seen_at, last_seen_at, expires_at)
				 VALUES ($1, 10000002, $2, 'single', 10000000, 10000000, $3, $3, $4)`,
				30000+int64(j)*100+i, typeID, now.Add(-time.Hour), now.Add(7*24*time.Hour)); err != nil {
				t.Fatalf("seed newer observation: %v", err)
			}
		}
	}
	app.purgeContractObservations(ctx, now)
	obs = loadObs()
	if _, exists := obs[20003]; exists {
		t.Errorf("vanished blueprint 20003 (95d old) survived 90d purge past the floor")
	}
	if _, exists := obs[20012]; !exists {
		t.Errorf("vanished blueprint 20012 (85d old) was purged before 90d")
	}
	if _, exists := obs[20090]; !exists {
		t.Errorf("vanished non-blueprint 20090 (120d old) was purged before 240d")
	}
	if _, exists := obs[20091]; exists {
		t.Errorf("vanished non-blueprint 20091 (245d old) survived 240d purge past the floor")
	}
	if _, exists := obs[20092]; !exists {
		t.Errorf("confirmed sale 20092 (400d old) was purged")
	}
}
