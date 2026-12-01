package app

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Signed-out /pilot/ views queue at most one row per pilot, never for
// an ID outside the player character ranges, and no more new pilots
// per minute than the budget allows. Each row costs ESI calls and a
// 'missing' one stays forever, so a break here grows the queue
// silently.
func TestPilotQueueGuard(t *testing.T) {
	ctx := context.Background()
	app, conn, _ := buildCorpTestApp(t, &countingTransport{})
	clock := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	app.pilotWants.now = func() time.Time { return clock }

	rows := func(id int64) (n int, noted sql.NullTime) {
		t.Helper()
		if err := conn.QueryRowContext(ctx, `SELECT count(*), max(noted_at) FROM pilot_records WHERE character_id = $1`, id).Scan(&n, &noted); err != nil {
			t.Fatalf("count pilot %d: %v", id, err)
		}
		return n, noted
	}
	get := func(path string) int {
		t.Helper()
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code
	}

	// An NPC agent's ID is not a player character: no row.
	if code := get("/pilot/?character=3018677"); code != http.StatusNotFound {
		t.Fatalf("implausible pilot: status %d, want 404", code)
	}
	if n, _ := rows(3018677); n != 0 {
		t.Fatalf("implausible pilot queued %d rows, want 0", n)
	}

	// A plausible unknown pilot is queued once; a second view and
	// the fragment poll leave the row as it was.
	const stranger = int64(93300501)
	if code := get("/pilot/?character=93300501"); code != http.StatusOK {
		t.Fatalf("plausible pilot: status %d", code)
	}
	n, first := rows(stranger)
	if n != 1 || !first.Valid {
		t.Fatalf("plausible pilot: %d rows, noted %v; want 1 noted row", n, first)
	}
	time.Sleep(5 * time.Millisecond)
	get("/pilot/?character=93300501")
	get("/pilot/fragment?character=93300501")
	if n, again := rows(stranger); n != 1 || !again.Time.Equal(first.Time) {
		t.Fatalf("repeat views: %d rows, noted %v then %v; want 1 row, unchanged", n, first.Time, again.Time)
	}

	// The budget had one new pilot taken above; the rest of the
	// minute's allowance queues, and the next one does not.
	for i := int64(1); i < anonPilotWantsPerMinute; i++ {
		app.loadPilotView(ctx, stranger+i)
	}
	over := stranger + anonPilotWantsPerMinute
	app.loadPilotView(ctx, over)
	if n, _ := rows(over - 1); n != 1 {
		t.Fatalf("pilot %d inside the budget: %d rows, want 1", over-1, n)
	}
	if n, _ := rows(over); n != 0 {
		t.Fatalf("pilot over the budget queued %d rows, want 0", n)
	}
	// A minute later the budget has refilled and a view queues it.
	clock = clock.Add(time.Minute)
	app.loadPilotView(ctx, over)
	if n, _ := rows(over); n != 1 {
		t.Fatalf("pilot after refill: %d rows, want 1", n)
	}
}
