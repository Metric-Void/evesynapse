package app

import (
	"context"
	"evesynapse/internal/esi"
	"math"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/tradefees"
)

// An offer's ISK per LP: net product proceeds after broker fee and
// sales tax (or sales tax alone for instant buy sales), less the ISK
// cost and the required items at their typical sell, over the LP;
// blueprint copies and offers needing an unpriced item stay unpriced.
func TestRefreshLPOfferValues(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(s string, args ...any) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, s, args...); err != nil {
			t.Fatalf("%v: %s", err, s)
		}
	}
	exec(`INSERT INTO sde_groups (group_id, name, category_id) VALUES (1, 'Charges', 8), (2, 'Blueprints', 9) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name, group_id) VALUES (100, 'Ammo', 1), (101, 'Ammo Blueprint', 2), (34, 'Tritanium', 1), (999, 'Rare', 1) ON CONFLICT DO NOTHING`)
	for _, s := range []struct {
		typeID    int64
		sell, buy float64
	}{{100, 50, 40}, {101, 1e9, 9e8}, {34, 5, 4}} {
		exec(`INSERT INTO market_region_stats (region_id, type_id, best_sell, best_buy, updated_at) VALUES (10000002, $1, $2, $3, $4)`, s.typeID, s.sell, s.buy, now)
		// The engine's row: the hub's best sell and a typical order at
		// sell, the buy orders paying buy.
		exec(`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
			h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders,
			daily_volume_14d, confidence, source, updated_at, ask_best, bid_best, ask, bid)
			VALUES (10000002, $1, $3::float8, $2::float8, ($2::float8 + $3::float8) / 2, $3, $2, 0, 0, 0, 0.5, 0, 0, 5, 5, 100, 'high', 'region_microstructure', $4, $2, $3, $2, $3)`,
			s.typeID, s.sell, s.buy, now)
	}
	// 100 ammo for 1,000 LP and 1,000 ISK plus 200 Tritanium:
	// net sell proceeds = 100*50*(1 - tax - broker), net buy proceeds = 100*40*(1 - tax).
	exec(`INSERT INTO lp_offers VALUES (1, 1, 100, 100, 1000, 1000, 0), (1, 2, 101, 1, 1000, 0, 0), (1, 3, 100, 100, 1000, 0, 0)`)
	exec(`INSERT INTO lp_offer_requirements VALUES (1, 1, 34, 200), (1, 3, 999, 1)`)
	if err := app.refreshLPOfferValues(ctx, q, 10000002, now); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	rows, err := q.ListLPOfferValues(ctx, db.ListLPOfferValuesParams{RegionID: 10000002, RowCap: 10})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows without a store row = %d, want 0 (the store join)", len(rows))
	}
	exec(`INSERT INTO lp_store_corps (corporation_id, name, offer_count) VALUES (1, 'Store', 3)`)
	rows, err = q.ListLPOfferValues(ctx, db.ListLPOfferValuesParams{RegionID: 10000002, RowCap: 10})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].OfferID != 1 {
		t.Fatalf("priced rows = %+v, want offer 1 only", rows)
	}
	wantSell := tradefees.LPOfferISKPerLP(100, 50, 1000, 200*5, 1000, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax())
	if got := rows[0].IskPerLpSell.Float64; math.Abs(got-wantSell) > 1e-9 {
		t.Errorf("ISK per LP (sell) = %v, want %v", got, wantSell)
	}
	wantBuy := tradefees.LPOfferISKPerLP(100, 40, 1000, 200*5, 1000, 0, tradefees.PerfectSalesTax())
	if got := rows[0].IskPerLpBuy.Float64; math.Abs(got-wantBuy) > 1e-9 {
		t.Errorf("ISK per LP (instant) = %v, want %v", got, wantBuy)
	}
	n, err := q.CountLPOfferValuesUnpriced(ctx, db.CountLPOfferValuesUnpricedParams{RegionID: 10000002})
	if err != nil || n != 2 {
		t.Errorf("unpriced = %d (%v), want 2 (blueprint copy, unpriced requirement)", n, err)
	}
}

// The browser's Fuzzwork-parity surface: ISK-per-LP and LP-cost
// range filters bind in SQL, an item name finds the stores selling
// it across corporations, and the CSV and JSON exports carry the
// same filters at the export cap.
func TestMarketLPFiltersAndExports(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	exec := func(s string, args ...any) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, s, args...); err != nil {
			t.Fatalf("%v: %s", err, s)
		}
	}
	exec(`INSERT INTO sde_groups (group_id, name, category_id) VALUES (1, 'Charges', 8) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (100, 'Ammo', 1, 1, 1), (200, 'Implant', 1, 1, 1), (34, 'Tritanium', 1, 1, 1) ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO lp_store_corps (corporation_id, name, offer_count) VALUES (1, 'Store One', 2), (2, 'Store Two', 1)`)
	// Store One's Ammo also needs 200 Tritanium, whose stored
	// averages (not its typicals) are what the icon tooltip shows.
	exec(`INSERT INTO lp_offer_requirements VALUES (1, 1, 34, 200)`)
	exec(`INSERT INTO market_region_stats (region_id, type_id, best_sell, best_buy, updated_at) VALUES (10000002, 34, 6.5, 4.25, $1)`, time.Now().UTC())
	exec(`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
		h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders,
		daily_volume_14d, confidence, source, updated_at, ask_best, bid_best, ask, bid)
		VALUES (10000002, 34, 4.25, 6.5, 5.4, 4.25, 6.5, 0, 0, 0, 0.5, 0, 0, 5, 5, 100, 'high', 'region_microstructure', $1, 6.5, 4.25, 6.5, 4.25)`, time.Now().UTC())
	// Ammo at Store One: 3.0 ISK/LP for 1,000 LP. Implant at Store
	// One: 900 ISK/LP for 50,000 LP. Ammo also at Store Two: 2.5.
	now := time.Now().UTC()
	exec(`INSERT INTO lp_offer_values (region_id, corporation_id, offer_id, type_id, quantity, lp_cost, isk_cost, required_cost, unit_sell, unit_buy, isk_per_lp_sell, isk_per_lp_buy, daily_volume, prices_at, updated_at) VALUES
		(10000002, 1, 1, 100, 100, 1000, 1000, 1300, 50, 40, 3.0, 2.0, 500, $1, $1),
		(10000002, 1, 2, 200, 1, 50000, 0, 0, 45000000, 44000000, 900.0, 880.0, 30, $1, $1),
		(10000002, 2, 1, 100, 100, 1000, 1000, 0, 45, 38, 2.5, 1.8, 500, $1, $1)`, now)

	view := app.buildMarketLPView(ctx, map[string][]string{})
	if len(view.Rows) != 3 {
		t.Fatalf("unfiltered rows = %d, want 3", len(view.Rows))
	}
	if view.Rows[0].ISKPerLPDir != "up" {
		t.Fatalf("best row dir = %q, want up", view.Rows[0].ISKPerLPDir)
	}
	for _, row := range view.Rows {
		if row.TypeID != 100 || row.StoreID != 1 {
			continue
		}
		if len(row.Requirements) != 1 {
			t.Fatalf("ammo requirements = %+v, want the one Tritanium need", row.Requirements)
		}
		req := row.Requirements[0]
		if req.TipLines != "Needs|200;Buy price|6.50;Sells now for|4.25;Items total|1,300.00" {
			t.Errorf("requirement tooltip = %q, want the best prices", req.TipLines)
		}
		if !strings.Contains(req.IconURL, "/types/34/icon") || !strings.Contains(req.Href, "type=34") {
			t.Errorf("requirement icon/link = %q / %q, want type 34", req.IconURL, req.Href)
		}
	}
	view = app.buildMarketLPView(ctx, map[string][]string{"minisklp": {"100"}})
	if len(view.Rows) != 1 || view.Rows[0].TypeID != 200 {
		t.Fatalf("minisklp rows = %+v, want only the implant", view.Rows)
	}
	view = app.buildMarketLPView(ctx, map[string][]string{"maxlp": {"5000"}})
	if len(view.Rows) != 2 {
		t.Fatalf("maxlp rows = %d, want the two 1,000 LP offers", len(view.Rows))
	}
	view = app.buildMarketLPView(ctx, map[string][]string{"item": {"Ammo"}})
	if len(view.Rows) != 2 || view.Rows[0].StoreID != 1 || view.Rows[1].StoreID != 2 {
		t.Fatalf("find-stores rows = %+v, want Ammo at both stores", view.Rows)
	}
	view = app.buildMarketLPView(ctx, map[string][]string{"item": {"No Such Item"}})
	if len(view.Rows) != 0 {
		t.Fatalf("unknown item rows = %d, want 0", len(view.Rows))
	}

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	_ = user
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Tester")
	code, body := getPage(t, app, cookie, "/market/lp/export.csv?minisklp=100")
	if code != 200 || !strings.Contains(body, "Implant") || strings.Contains(body, "Ammo") {
		t.Fatalf("csv export: code %d body %.200q", code, body)
	}
	code, body = getPage(t, app, cookie, "/market/lp/export.json?item=Ammo")
	if code != 200 || !strings.Contains(body, `"isk_per_lp": 2`) || !strings.Contains(body, "Store Two") {
		t.Fatalf("json export (buy default): code %d body %.300q", code, body)
	}
	code, body = getPage(t, app, cookie, "/market/lp/export.json?item=Ammo&side=sell")
	if code != 200 || !strings.Contains(body, `"isk_per_lp": 3`) || !strings.Contains(body, "Store Two") {
		t.Fatalf("json export (sell side): code %d body %.300q", code, body)
	}

	// The console: the reader's LP per store sums over their pilots,
	// picking an offer opens it in the inspector with the redemptions
	// that LP covers, and an active filter shows as a chip that drops it.
	seedCharacter(t, q, user.ID, 9101, "Pilot One")
	seedCharacter(t, q, user.ID, 9102, "Pilot Two")
	seedSnapshot(t, q, 9101, esi.SnapLoyalty, `[{"corporation_id":1,"loyalty_points":2500},{"corporation_id":77,"loyalty_points":900}]`)
	seedSnapshot(t, q, 9102, esi.SnapLoyalty, `[{"corporation_id":1,"loyalty_points":1200}]`)
	code, body = getPage(t, app, cookie, "/market/lp/?minisklp=1&offer=1-1")
	if code != 200 {
		t.Fatalf("lp page: code %d", code)
	}
	for _, want := range []string{
		`class="l-console lp" data-depth="2"`,
		`data-row-sel data-sel="/market/lp/?`,
		`>Market Details</a>`,
		`href="/items/type/100/">Item Details</a>`,
		`<span class="dir-val">3,700 LP</span>`,
		`Pilot One 2,500 · Pilot Two 1,200`,
		`<dt>Redemptions it covers</dt><dd>3</dd>`,
		`ISK per LP ≥ 1`,
		`Output vs daily volume`,
		`One redemption is 20% of daily regional sales`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("lp page lacks %q", want)
		}
	}
	if strings.Contains(body, "Corporation 77") {
		t.Errorf("lp page lists LP with a corporation that runs no store")
	}
}
