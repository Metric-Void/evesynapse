package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"evesynapse/internal/pricing"
)

// TestUnchangedOwnRowsAreNotStale pins Nate's 2026-12-03 ruling: a row the
// sweep left unchanged was verified by that sweep, so while the region's
// sweep is current the outside aggregate never replaces it, however old the
// row's own write; once the sweep itself stalls, the aggregate may.
func TestUnchangedOwnRowsAreNotStale(t *testing.T) {
	app, conn, _ := buildCorpTestApp(t, roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header)}, nil
	}))
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	// An actively listed type whose orders have not changed for 5 hours.
	exec(`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
		h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders,
		daily_volume_14d, confidence, source, updated_at, ask_best, bid_best, ask, bid)
		VALUES (10000002, 4001, 90, 100, 95, 90, 100, 0, 0, 0, 0.5, 0.9, 0.9, 1, 1, 0, 'high', 'region_microstructure', $1, 100, 90, 100, 90)`,
		now.Add(-5*time.Hour))
	fuzz := []pricing.ItemPrice{pricing.FromOutsideFallback(10000002, 4001, 500, 400, now)}

	// The region's sweep verified its book a minute ago.
	exec(`INSERT INTO market_region_sweeps (region_id, swept_at) VALUES (10000002, $1)`, now.Add(-time.Minute))
	if err := app.materializeFallbackItemPrices(ctx, 10000002, fuzz, now); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if p, ok := app.GetItemPrice(ctx, 10000002, 4001); !ok || p.Source != pricing.SourceRegionMicrostructure || p.Mark != 95 {
		t.Fatalf("with a current sweep: %+v, want our own 95", p)
	}

	// The sweep stalled 5 hours ago too: now the row is stale.
	exec(`UPDATE market_region_sweeps SET swept_at = $1 WHERE region_id = 10000002`, now.Add(-5*time.Hour))
	app.regionVerified.Delete(int64(10000002))
	if err := app.materializeFallbackItemPrices(ctx, 10000002, fuzz, now); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if p, ok := app.GetItemPrice(ctx, 10000002, 4001); !ok || p.Source != pricing.SourceOutsideFallback {
		t.Fatalf("with a stalled sweep: %+v, want the outside fallback", p)
	}
}
