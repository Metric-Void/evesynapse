package app

// Home half: a watched global-market type (PLEX)
// stores its history in the global region, whatever region the
// watch was saved under. The Home market health line and the
// briefing watch-move line must read, and name, that region,
// like the Market page does, not the watch's saved region.

import (
	"context"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func TestHomeWatchlistGlobalTypeReadsGlobalRegion(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now()

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO sde_types (type_id, name, group_id, published) VALUES (44992, 'PLEX', 0, 1)`); err != nil {
		t.Fatalf("seed PLEX type: %v", err)
	}
	// The watch is saved under The Forge (10000002), as the
	// watchlist form defaults; PLEX history lives in the
	// global region (19000001) and nowhere else.
	if err := q.UpsertWatchlistEntry(ctx, db.UpsertWatchlistEntryParams{
		UserID: user.ID, TypeID: 44992, RegionID: 10000002,
		ThresholdPct: 5, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed watchlist: %v", err)
	}
	// The estimated value is up 10.0% over 7 days in the global region.
	for _, stmt := range []string{
		`INSERT INTO market_region_stats (region_id, type_id, typical_sell, updated_at, swept_at)
		 VALUES (19000001, 44992, 5500000, $1, $1)`,
		`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid,
		 flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at)
		 VALUES (19000001, 44992, 5400000, 5500000, 5450000, 5400000, 5500000, 0, 0, 0, 0.5, 0.5, 0.5, 3, 3, 10, 'medium', 'region_microstructure', $1)`,
		`INSERT INTO market_value_moves (region_id, type_id, chg_7d, updated_at) VALUES (19000001, 44992, 10, $1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt, now.UTC()); err != nil {
			t.Fatalf("seed global market rows: %v", err)
		}
	}

	shared := &homeMarketShared{app: app, userID: user.ID}
	if line := app.marketHealthLine(ctx, shared); !strings.Contains(line, "watchlist: 1 moving") {
		t.Fatalf("market health line = %q, want the PLEX watch counted as moving", line)
	}

	bundles := []*charSnaps{{ch: db.Character{CharacterID: 777, UserID: user.ID, Name: "Fixture"}}}
	lines := app.briefingMarketLines(ctx, bundles, map[int64]bool{}, map[int64]string{}, shared, now, 0, notifyPrefs{})
	found := false
	for _, l := range lines {
		if strings.Contains(l.html, "in Global PLEX market") {
			found = true
		}
	}
	if !found {
		t.Fatalf("briefing lines = %v, want a watch-move line naming the Global PLEX market", lines)
	}
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("home watchlist reads made %d outbound calls, want 0", got)
	}
}
