package app

// The per-location and per-item value fold (schema 119, schema 208):
// every stack files under the place its outermost container sits in;
// value counts everything a price can value, fitted modules, cargo
// and item-aware abyssal estimates included; ships and volume count
// the top level only; an unestimated mutated singleton adds 0 and
// queues one dogma fetch want under source "assets".

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"evesynapse/internal/esi"
)

func TestFoldAssetLocationValues(t *testing.T) {
	station := int64(60003760)
	other := int64(60008494)
	items := []esi.Asset{
		// An assembled ship with a fitted module and cargo.
		{ItemID: 1, TypeID: 100, Quantity: 1, IsSingleton: true, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 2, TypeID: 200, Quantity: 1, IsSingleton: true, LocationID: 1, LocationType: "item", LocationFlag: "HiSlot0"},
		{ItemID: 3, TypeID: 300, Quantity: 50, LocationID: 1, LocationType: "item", LocationFlag: "Cargo"},
		// Loose stacks at the station: one priced, one not.
		{ItemID: 4, TypeID: 400, Quantity: 1000, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 5, TypeID: 500, Quantity: 7, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
		// A container holding a priced stack.
		{ItemID: 6, TypeID: 600, Quantity: 1, IsSingleton: true, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 7, TypeID: 400, Quantity: 5, LocationID: 6, LocationType: "item", LocationFlag: "Unlocked"},
		// And one loose stack somewhere else entirely.
		{ItemID: 8, TypeID: 400, Quantity: 3, LocationID: other, LocationType: "station", LocationFlag: "Hangar"},
	}
	prices := map[int64]float64{100: 10, 200: 3, 300: 2, 400: 1, 600: 4} // type 500 has no price
	volumes := map[int64]float64{100: 1000, 200: 5, 300: 1, 400: 0.5, 500: 2, 600: 100}

	rows := foldAssetLocationValues(items,
		func(typeID int64) bool { return typeID == 100 },
		func(it esi.Asset) (float64, bool) { p, ok := prices[it.TypeID]; return p, ok },
		func(typeID int64) float64 { return volumes[typeID] })
	if len(rows) != 2 {
		t.Fatalf("folded %d places, want 2: %+v", len(rows), rows)
	}
	byLoc := map[int64]assetLocValue{}
	for _, r := range rows {
		byLoc[r.LocationID] = r
	}

	got := byLoc[station]
	// Every stack at the station counts, the fitted module and
	// the container's contents included.
	if got.TotalStacks != 7 {
		t.Errorf("stacks = %d, want 7", got.TotalStacks)
	}
	if got.TotalItems != 1065 { // 1+1+50+1000+7+1+5
		t.Errorf("items = %d, want 1065", got.TotalItems)
	}
	// Value counts everything priced, at any depth: the hull 10,
	// the module 3, the cargo 2x50, the loose 1000, the container
	// itself 4, and its contents 5. The unpriced stack adds none.
	if got.EstValue != 1122 {
		t.Errorf("value = %v, want 1122", got.EstValue)
	}
	if got.PricedStacks != 6 {
		t.Errorf("priced stacks = %d, want 6 (one stack has no price)", got.PricedStacks)
	}
	// One ship at the top level; the fitted module inside it is
	// not a second one.
	if got.Ships != 1 {
		t.Errorf("ships = %d, want 1", got.Ships)
	}
	// Volume counts the top level only: the hull 1000, the loose
	// 1000x0.5, the unpriced 7x2, the container 100. What is
	// inside the ship or the container adds nothing here.
	if got.Volume != 1614 {
		t.Errorf("volume = %v, want 1614", got.Volume)
	}

	got = byLoc[other]
	if got.TotalStacks != 1 || got.TotalItems != 3 || got.EstValue != 3 || got.Ships != 0 || got.Volume != 1.5 {
		t.Errorf("other place = %+v, want one priced stack of 3 worth 3 at volume 1.5", got)
	}

	// Database fold: an abyssal singleton with a stored estimate adds
	// that estimate to both est_value and value_buy (in both
	// asset_location_values and asset_item_values); a second
	// singleton of the same mutated type with no estimate adds 0,
	// queues one want under source "assets", and renders "Rolls requested".
	f := newAssetsFixture(t)
	ctx := context.Background()
	now := time.Now().UTC().Add(-2 * time.Hour)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.app.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO sde_groups (group_id, name, category_id) VALUES (18, 'Mineral', 4), (52, 'Warp Scrambler', 7) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name, group_id, market_group_id) VALUES
		(34, 'Tritanium', 18, 1),
		(448, 'Warp Scrambler II', 52, 1),
		(47731, 'Gravid Warp Scrambler Mutaplasmid', 52, 1),
		(47732, 'Abyssal Warp Scrambler', 52, 0)
		ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_type_physics (type_id, volume) VALUES (34, 0.01), (47732, 5) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO abyssal_mappings (mutator_type_id, applicable_type_id, resulting_type_id) VALUES (47731, 448, 47732)`)
	exec(`INSERT INTO market_item_prices (
		region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
		h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
		sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at,
		ask_best, bid_best, ask, bid
	) VALUES (10000002, 34, 4.0, 6.0, 5.0, 4.0, 6.0, 6.0, 4.0, 5.0, 0.5, 0.9, 0.9, 10, 10, 100000, 'high', 'region_microstructure', NOW(), 6.0, 4.0, 6.0, 4.0)`)
	exec(`INSERT INTO abyssal_items (
		item_id, type_id, source_type_id, mutator_type_id, created_by,
		attributes, fetched_at, first_seen_at, last_seen_at,
		family, score, percentiles, derived_stats,
		est_value, est_low, est_high, est_basis, est_scope, est_comps,
		premium_mult, scored_at
	) VALUES (
		990001, 47732, 448, 47731, 9001,
		'[]', $1, $1, $1,
		'scram_t2', 0.85, '{}', '[]',
		185000000, 160000000, 210000000, 'corpus', 'module', 12,
		1, $1
	)`, now)

	f.app.esi.StorePlaceName(nestStation, "Jita IV - Moon 4 - Caldari Navy Assembly Plant")
	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 990001, TypeID: 47732, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 1030000990002, TypeID: 47732, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 990003, TypeID: 34, Quantity: 1000, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
	})

	f.app.refreshAssetLocationValues(ctx, f.ch)

	// Per-location fold: Tritanium (5,000 Mark / 4,000 Buy) + scored abyssal (185M both) + unscored abyssal (0).
	var locMark, locBuy float64
	var locPriced, locTotal int64
	if err := f.app.db.QueryRowContext(ctx,
		`SELECT est_value, value_buy, priced_stacks, total_stacks FROM asset_location_values WHERE user_id = $1 AND character_id = $2 AND location_id = $3`,
		f.userID, f.ch.CharacterID, nestStation).Scan(&locMark, &locBuy, &locPriced, &locTotal); err != nil {
		t.Fatalf("read asset_location_values: %v", err)
	}
	if locMark != 185005000 {
		t.Errorf("loc est_value = %v, want 185005000", locMark)
	}
	if locBuy != 185004000 {
		t.Errorf("loc value_buy = %v, want 185004000", locBuy)
	}
	if locPriced != 2 || locTotal != 3 {
		t.Errorf("loc stacks = %d/%d priced, want 2/3", locPriced, locTotal)
	}

	// Stored per-item rows (schema 208): scored abyssal gets 185M and tier "abyssal";
	// unestimated abyssal gets 0 and tier "abyssal_pending".
	var scoredMark, scoredBuy float64
	var scoredTier string
	if err := f.app.db.QueryRowContext(ctx,
		`SELECT est_value, value_buy, price_tier FROM asset_item_values WHERE user_id = $1 AND character_id = $2 AND item_id = 990001`,
		f.userID, f.ch.CharacterID).Scan(&scoredMark, &scoredBuy, &scoredTier); err != nil {
		t.Fatalf("read scored asset_item_values: %v", err)
	}
	if scoredMark != 185000000 || scoredBuy != 185000000 || scoredTier != assetPriceTierAbyssal {
		t.Errorf("scored item = (%v, %v, %q), want (185000000, 185000000, %q)", scoredMark, scoredBuy, scoredTier, assetPriceTierAbyssal)
	}
	var pendMark float64
	var pendHas bool
	var pendTier string
	if err := f.app.db.QueryRowContext(ctx,
		`SELECT est_value, has_value, price_tier FROM asset_item_values WHERE user_id = $1 AND character_id = $2 AND item_id = 1030000990002`,
		f.userID, f.ch.CharacterID).Scan(&pendMark, &pendHas, &pendTier); err != nil {
		t.Fatalf("read pending asset_item_values: %v", err)
	}
	if pendMark != 0 || pendHas || pendTier != assetPriceTierPending {
		t.Errorf("pending item = (%v, %v, %q), want (0, false, %q)", pendMark, pendHas, pendTier, assetPriceTierPending)
	}

	// Exactly one want queued for the unestimated singleton under source "assets" with NULL key_id.
	var wantCount int
	if err := f.app.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM abyssal_wants`).Scan(&wantCount); err != nil {
		t.Fatalf("count abyssal_wants: %v", err)
	}
	if wantCount != 1 {
		t.Fatalf("abyssal_wants count = %d, want 1", wantCount)
	}
	var wantItem, wantType int64
	var wantKey sql.NullInt64
	var wantSource, wantState string
	if err := f.app.db.QueryRowContext(ctx,
		`SELECT item_id, type_id, key_id, source, state FROM abyssal_wants LIMIT 1`).Scan(
		&wantItem, &wantType, &wantKey, &wantSource, &wantState); err != nil {
		t.Fatalf("read abyssal_wants: %v", err)
	}
	if wantItem != 1030000990002 || wantType != 47732 || wantKey.Valid || wantSource != abyssalWantSourceAssets || wantState != abyssalWantPending {
		t.Errorf("abyssal_wants = (item=%d type=%d keyValid=%v source=%q state=%q), want (1030000990002 47732 false assets pending)",
			wantItem, wantType, wantKey.Valid, wantSource, wantState)
	}

	// Rendering /assets/ from stored rows shows both the abyssal estimate and "Rolls requested".
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)
	code, body := getPage(t, f.app, cookie, "/assets/?scope=90000001")
	if code != http.StatusOK {
		t.Fatalf("GET /assets/ = %d", code)
	}
	mustContain(t, "assets abyssal rows", body,
		"185.00\u00a0M",
		"abyssal estimate",
		"Rolls requested",
	)

	// A later fold writes only what moved: the Tritanium stack leaves
	// the snapshot and loses its row, the unchanged abyssal row keeps
	// its stamp, and the place total follows.
	if _, err := f.app.db.ExecContext(ctx, `UPDATE asset_item_values SET computed_at = computed_at - interval '1 hour' WHERE user_id = $1`, f.userID); err != nil {
		t.Fatalf("age item rows: %v", err)
	}
	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 990001, TypeID: 47732, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 1030000990002, TypeID: 47732, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
	})
	f.app.foldAssetLocationValues(ctx, f.ch, true)
	var gone int
	if err := f.app.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM asset_item_values WHERE user_id = $1 AND item_id = 990003`, f.userID).Scan(&gone); err != nil || gone != 0 {
		t.Errorf("departed Tritanium rows = %d (%v), want 0", gone, err)
	}
	var keptAge float64
	if err := f.app.db.QueryRowContext(ctx, `SELECT EXTRACT(EPOCH FROM now() - computed_at) FROM asset_item_values WHERE user_id = $1 AND item_id = 990001`, f.userID).Scan(&keptAge); err != nil || keptAge < 1800 {
		t.Errorf("unchanged abyssal row age = %.0fs (%v), want its old stamp kept", keptAge, err)
	}
	if err := f.app.db.QueryRowContext(ctx,
		`SELECT est_value FROM asset_location_values WHERE user_id = $1 AND character_id = $2 AND location_id = $3`,
		f.userID, f.ch.CharacterID, nestStation).Scan(&locMark); err != nil || locMark != 185000000 {
		t.Errorf("loc est_value after refold = %v (%v), want 185000000", locMark, err)
	}
}
