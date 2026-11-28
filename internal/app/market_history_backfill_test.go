package app

import (
	"context"
	"strings"
	"testing"

	db "evesynapse/internal/db/sqlc"
)

// backfillFixture is one archive day in the archive's own column
// order: a Forge row, a Delve row, and a wormhole region row, which
// has no market and is skipped.
const backfillFixture = `average,date,highest,lowest,order_count,volume,http_last_modified,region_id,type_id
5.5,2026-11-20,6.0,5.0,120,900000,2026-11-21T11:03:05Z,10000002,34
7.25,2026-11-20,8.0,7.0,4,1500,2026-11-21T11:03:05Z,10000060,35
1.0,2026-11-20,1.0,1.0,1,1,2026-11-21T11:03:05Z,11000001,34
`

// TestMarketHistoryBackfillKeepsStoredRows pins the archive import:
// it adds the days ESI has not given us, never overwrites a row
// fetched from ESI, skips regions without a market, and a second
// import of the same day adds nothing.
func TestMarketHistoryBackfillKeepsStoredRows(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	if err := q.UpsertMarketHistory(ctx, db.UpsertMarketHistoryParams{
		RegionID: 10000002, TypeID: 34, Date: "2026-11-20", Average: 5.9, Highest: 6.1, Lowest: 5.1, Volume: 1000000, OrderCount: 130,
	}); err != nil {
		t.Fatalf("seed ESI row: %v", err)
	}

	added, err := app.importMarketHistoryCSV(ctx, strings.NewReader(backfillFixture))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if added != 1 {
		t.Errorf("first import added %d rows, want 1 (the Delve row)", added)
	}
	var forgeAvg, delveAvg float64
	var wormhole int
	if err := app.db.QueryRowContext(ctx, `SELECT average FROM market_history WHERE region_id = 10000002 AND type_id = 34 AND date = '2026-11-20'`).Scan(&forgeAvg); err != nil {
		t.Fatalf("read Forge row: %v", err)
	}
	if forgeAvg != 5.9 {
		t.Errorf("Forge average = %v, want the ESI row's 5.9", forgeAvg)
	}
	if err := app.db.QueryRowContext(ctx, `SELECT average FROM market_history WHERE region_id = 10000060 AND type_id = 35 AND date = '2026-11-20'`).Scan(&delveAvg); err != nil {
		t.Fatalf("read Delve row: %v", err)
	}
	if delveAvg != 7.25 {
		t.Errorf("Delve average = %v, want 7.25", delveAvg)
	}
	if err := app.db.QueryRowContext(ctx, `SELECT count(*) FROM market_history WHERE region_id = 11000001`).Scan(&wormhole); err != nil {
		t.Fatalf("count wormhole rows: %v", err)
	}
	if wormhole != 0 {
		t.Errorf("wormhole region rows = %d, want 0", wormhole)
	}

	again, err := app.importMarketHistoryCSV(ctx, strings.NewReader(backfillFixture))
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if again != 0 {
		t.Errorf("second import added %d rows, want 0", again)
	}
}
