package app

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// tableRows reads a query's rows as text lines, in the query's order:
// the contents to compare, or (with ctid and xmin) whether any row was
// written again.
func tableRows(t *testing.T, conn *sql.DB, query string) []string {
	t.Helper()
	rows, err := conn.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = v.String
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func sameRows(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestMoversRankedMergeWritesOnlyChanges: re-ranking a region whose
// inputs did not change writes no row (every row keeps its tuple), the
// region's ranking stamp still moves, and after an input changes the
// merged table equals a ranking from empty.
func TestMoversRankedMergeWritesOnlyChanges(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	const region = int64(10000002)
	now := time.Now().UTC().Truncate(time.Second)
	for i, typeID := range []int64{34, 35, 36, 37} {
		f := float64(i + 1)
		for _, stmt := range []string{
			`INSERT INTO market_region_stats (region_id, type_id, sell_orders, isk_traded_7d, avg_orders_7d, avg_vol_7d, avg_vol_30d,
			 mover_hold_days, mover_chg_7v30, daily_spread_profit, updated_at, swept_at)
			 VALUES ($1, $2, 10, $3::float8 * 1e9, 50, 1000, 900, 5, $3::float8, $3::float8 * 1e6, $4, $4)`,
			`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid,
			 flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at)
			 VALUES ($1, $2, $3::float8 * 9, $3::float8 * 10, $3::float8 * 10, $3::float8 * 9, $3::float8 * 10, 0, 0, 0, 0.5, 0.5, 0.5, 5, 5, 1000, 'high', 'region_microstructure', $4)`,
			`INSERT INTO market_value_moves (region_id, type_id, chg_1d, chg_7d, chg_30d, swing_30d, updated_at)
			 VALUES ($1, $2, $3::float8, $3::float8 * 2, $3::float8 * 3, $3::float8, $4)`,
		} {
			if _, err := app.db.ExecContext(ctx, stmt, region, typeID, f, now); err != nil {
				t.Fatalf("seed: %v", err)
			}
		}
	}
	const tuples = `SELECT ctid::text, xmin::text FROM market_movers_ranked ORDER BY sort_by, mode, period, rank`
	const contents = `SELECT sort_by, mode, period, rank, type_id, score, isk_traded_7d, avg_orders_7d FROM market_movers_ranked ORDER BY sort_by, mode, period, rank`

	if err := app.refreshMarketMoversRanked(ctx, region, now); err != nil {
		t.Fatal(err)
	}
	first := tableRows(t, app.db, tuples)
	if len(first) == 0 {
		t.Fatal("no ranked movers written")
	}
	later := now.Add(5 * time.Minute)
	if err := app.refreshMarketMoversRanked(ctx, region, later); err != nil {
		t.Fatal(err)
	}
	if again := tableRows(t, app.db, tuples); !sameRows(first, again) {
		t.Fatalf("an unchanged re-rank wrote rows again:\nbefore %v\nafter  %v", first, again)
	}
	if stamp, err := app.queries.GetMarketTrendStamp(ctx, region); err != nil || !stamp.Equal(later) {
		t.Fatalf("ranking stamp = %v, %v; want %v", stamp, err, later)
	}

	if _, err := app.db.ExecContext(ctx, `UPDATE market_value_moves SET chg_1d = -4, chg_7d = 40 WHERE type_id = 35`); err != nil {
		t.Fatal(err)
	}
	if err := app.refreshMarketMoversRanked(ctx, region, later.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	merged := tableRows(t, app.db, contents)
	if _, err := app.db.ExecContext(ctx, `DELETE FROM market_movers_ranked`); err != nil {
		t.Fatal(err)
	}
	if err := app.refreshMarketMoversRanked(ctx, region, later.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if fromEmpty := tableRows(t, app.db, contents); !sameRows(merged, fromEmpty) {
		t.Fatalf("merge differs from a ranking from empty:\nmerged     %v\nfrom empty %v", merged, fromEmpty)
	}
}
