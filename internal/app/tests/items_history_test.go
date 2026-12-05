package tests

import (
	"context"
	"strings"
	"testing"

	"evesynapse/internal/apptest"
)

// The item browser's price history is the Market page's history
// section, same chart, same states, same warming, not the bare
// sparkline it used to draw. These tests pin both ends of that
// contract: stored rows render the full chart, and no rows render
// the live pending section that polls the shared fragment while
// the view leaves the same want the Market view leaves.

func TestItemPageHistoryChart(t *testing.T) {
	rig := apptest.Build(t, nil)
	conn := rig.DB()
	ctx := context.Background()
	stmts := []string{
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (34, 'Tritanium', 18, 1, 1)`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (18, 'Mineral', 4)`,
		`INSERT INTO sde_categories (category_id, name) VALUES (4, 'Material')`,
		`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`,
		`INSERT INTO market_region_stats (region_id, type_id, best_sell, typical_sell, sell_band, best_buy, typical_buy, buy_band, sell_orders, buy_orders, sell_volume, buy_volume, updated_at, avg_daily_volume) VALUES (10000002, 34, 6.5, 6.4, 7.0, 5.9, 6.0, 5.5, 40, 35, 1000000, 900000, NOW(), 500000)`,
		`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at, ask, bid, ask_best, bid_best) VALUES (10000002, 34, 5.9, 6.5, 6.2, 5.9, 6.5, 0, 0, 0, 0.5, 0.5, 0.5, 5, 5, 10, 'medium', 'region_microstructure', NOW(), 6.5, 5.9, 6.5, 5.9)`,
		`INSERT INTO market_history (region_id, type_id, date, average, highest, lowest, volume, order_count) VALUES
		   (10000002, 34, '2026-10-13', 5.50, 6, 5, 900000, 90),
		   (10000002, 34, '2026-10-14', 6.00, 6.5, 5.5, 950000, 95),
		   (10000002, 34, '2026-10-15', 6.40, 7, 6, 990000, 99)`,
	}
	for _, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	code, body := apptest.GetPage(t, rig, nil, "/items/type/34/")
	if code != 200 {
		t.Fatalf("item page status = %d", code)
	}
	apptest.MustContain(t, "/items/type/34/ (chart)", body,
		"Price history, The Forge",
		`class="pchart"`,
		`data-chart-scrub="true"`,
		"<polyline",
		`class="chart-line"`,
		"</span>VWAP (7d)</span>",
		"</span>VWAP (30d)</span>",
		"Donchian channel",
		"Daily wicks",
		"</span>Units</span>",
		"</span>Orders</span>",
		"Volume",
		"3d in The Forge · Avg",
		"Last recorded days",
		"2026-10-15",
		"Hub prices",
		`href="/items/type/34/?range=7d"`,
		`data-history-fragment="/market/history-fragment?region=10000002&amp;type=34&amp;range=7d&amp;page=item"`,
		`>7D</a>`,
	)
	if strings.Contains(body, `class="spark"`) {
		t.Error("item page still renders the old bare sparkline")
	}
	// Selecting a range via the item page or the shared history fragment
	// keeps item-page range links instead of redirecting to /market/.
	code, frag := apptest.GetPage(t, rig, nil, "/market/history-fragment?region=10000002&type=34&range=7d&page=item")
	if code != 200 {
		t.Fatalf("history fragment status = %d", code)
	}
	apptest.MustContain(t, "/market/history-fragment (item page)", frag,
		`href="/items/type/34/?range=7d" data-no-swap data-history-fragment="/market/history-fragment?region=10000002&amp;type=34&amp;range=7d&amp;page=item" data-range="7d" class="active" aria-current="true"`,
	)
	// The page reads as a fact sheet: the hub prices panel, then
	// the price history in its own panel below it.
	hubAt := strings.Index(body, "<h3>Hub prices</h3>")
	histAt := strings.Index(body, `<section class="l-panel ib-history">`)
	if hubAt < 0 || histAt < 0 {
		t.Fatal("item page lacks the hub prices or price history panel")
	}
	if histAt < hubAt {
		t.Error("price history renders above the hub prices; it belongs below them")
	}
}

func TestItemPageHistoryPendingQueuesWant(t *testing.T) {
	rig := apptest.Build(t, nil)
	conn := rig.DB()
	q := rig.Queries()
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	apptest.SeedCharacter(t, q, user.ID, apptest.FixtureCharA, "Alpha Pilot")
	stmts := []string{
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (34, 'Tritanium', 18, 1, 1)`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (18, 'Mineral', 4)`,
		`INSERT INTO sde_categories (category_id, name) VALUES (4, 'Material')`,
		`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`,
		`INSERT INTO market_region_stats (region_id, type_id, best_sell, typical_sell, sell_band, best_buy, typical_buy, buy_band, sell_orders, buy_orders, sell_volume, buy_volume, updated_at, avg_daily_volume) VALUES (10000002, 34, 6.5, 6.4, 7.0, 5.9, 6.0, 5.5, 40, 35, 1000000, 900000, NOW(), 500000)`,
		`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at, ask, bid, ask_best, bid_best) VALUES (10000002, 34, 5.9, 6.5, 6.2, 5.9, 6.5, 0, 0, 0, 0.5, 0.5, 0.5, 5, 5, 10, 'medium', 'region_microstructure', NOW(), 6.5, 5.9, 6.5, 5.9)`,
	}
	for _, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	cookie := apptest.SessionCookie(t, rig, user.ID, apptest.FixtureCharA, "Alpha Pilot")
	code, body := apptest.GetPage(t, rig, cookie, "/items/type/34/")
	if code != 200 {
		t.Fatalf("item page status = %d", code)
	}
	// No stored history: the section is the market's live pending
	// state, it names the shared fragment it will poll until the
	// chart swaps in, without the reader going anywhere.
	apptest.MustContain(t, "/items/type/34/ (pending)", body,
		"Price history, The Forge",
		`data-poll-state="pending"`,
		`data-poll-url="/market/history-fragment?region=10000002&amp;type=34&amp;range=3m"`,
		"This item is queued",
	)
	// And the view leaves the worker the same want a Market view
	// leaves.
	var wants int
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM market_history_wants WHERE region_id = 10000002 AND type_id = 34`,
	).Scan(&wants); err != nil {
		t.Fatalf("count wants: %v", err)
	}
	if wants != 1 {
		t.Fatalf("market_history_wants rows = %d, want 1", wants)
	}
}
