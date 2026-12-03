package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/module"
)

// TestNoRealMarketPricesAtValueEverywhere pins the money rule for items
// with no real market (Nate 2026-12-03): a Hel whose hub book holds a
// 400M lowball bid and a joke 400M ask is worth its contract value in
// every appraisal mode and in the contract deal's cost to buy, and the
// hub's orders only ride in the note.
func TestNoRealMarketPricesAtValueEverywhere(t *testing.T) {
	app, conn, _ := buildCorpTestApp(t, roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
	}))
	ctx := context.Background()
	now := time.Now().UTC()
	const hel = 22852
	if _, err := conn.ExecContext(ctx, `INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark,
		raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
		sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at,
		ask_best, bid_best, ask, bid, no_market)
		VALUES (10000002, $1, 4e8, 39.86e9, 39.86e9, 4e8, 4e8, 0, 0, 0, 0.5, 0, 0,
		1, 1, 0, 'fallback', 'contract_history', $2, 4e8, 4e8, 4e8, 4e8, true)`, hel, now); err != nil {
		t.Fatalf("seed Hel: %v", err)
	}
	lines := []module.AppraisalLine{{TypeID: hel, Quantity: 1, Included: true}}
	for _, b := range []module.AppraisalBasis{
		{Mode: module.AppraisalModeSell},
		{Mode: module.AppraisalModeSell, CostToBuy: true},
		{Mode: module.AppraisalModeBuy},
		{Mode: module.AppraisalModeSplit},
		{Mode: module.AppraisalModeMark},
	} {
		b.RegionID, b.Percent = 10000002, 100
		res, err := app.AppraiseLinesWithBasis(ctx, lines, b)
		if err != nil {
			t.Fatalf("%s: %v", b.Mode, err)
		}
		ln := res.Lines[0]
		if !ln.Priced || ln.UnitPrice != 39.86e9 {
			t.Errorf("%s (cost to buy %v): Hel = %.0f priced=%v, want the 39.86B contract value", b.Mode, b.CostToBuy, ln.UnitPrice, ln.Priced)
		}
		if !strings.Contains(ln.DepthNote, "No real market") || !strings.Contains(ln.DepthNote, "best buy order 400M ISK") {
			t.Errorf("%s: note = %q, want the no-market note with the hub's orders", b.Mode, ln.DepthNote)
		}
	}
}
