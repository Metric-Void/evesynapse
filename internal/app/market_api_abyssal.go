package app

// Abyssal wants (schema 108): mutated items an API caller asked to
// have priced that the corpus has not seen. A request never reaches
// ESI itself; it queues the item, and this pass reads a bounded
// handful of rolls per cycle on its own fetch lane, landing them in
// abyssal_items the same way a contract listing's item lands (no
// sighting: the caller's item is not a listing, so it never enters
// the calibration corpus). The scoring pass then prices it like any
// other, and the caller's next ask finds the stored estimate.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"net/http"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const (
	abyssalWantsPerCycle  = 20
	abyssalWantRetryAfter = 10 * time.Minute
	abyssalWantMaxTries   = 5
	abyssalWantKeep       = 7 * 24 * time.Hour
)

// Want states.
const (
	abyssalWantPending  = "pending"
	abyssalWantFetched  = "fetched"
	abyssalWantNotFound = "not_mutated" // ESI knows no dynamic item by that id and type
	abyssalWantFailed   = "failed"
)

// refreshAbyssalWants is the worker pass.
// What one requester may have waiting in the abyssal queue (Nate
// 2026-12-02), so one large paste or estate cannot hold everyone
// else's items back; the worker drains abyssalWantsPerCycle a cycle
// whatever the queue holds. API keys keep their own daily cap.
const (
	abyssalWantsPerAccount     = 500  // pending per signed-in account, appraisal and assets together
	abyssalWantsPerAnonRequest = 50   // new items one signed-out paste may queue (no IP is stored)
	abyssalWantsPendingCeiling = 5000 // pending across everyone
)

// QueueAbyssalWants queues mutated items for the worker's dogma fetch
// under source, for userID (0 when signed out), within the limits
// above. It returns the item IDs now pending: newly queued or already
// waiting.
func (app *Application) QueueAbyssalWants(ctx context.Context, source string, userID int64, wants []module.AbyssalWant) map[int64]bool {
	out := make(map[int64]bool, len(wants))
	if len(wants) == 0 {
		return out
	}
	ids := make([]int64, len(wants))
	for i, w := range wants {
		ids[i] = w.ItemID
	}
	state := make(map[int64]string, len(wants))
	if rows, err := app.queries.ListAbyssalWantsByItems(ctx, ids); err == nil {
		for _, row := range rows {
			state[row.ItemID] = row.State
		}
	}
	left := -1 // new items this call may still queue, read on first need
	now := time.Now().UTC()
	for _, w := range wants {
		if st, ok := state[w.ItemID]; ok {
			out[w.ItemID] = st == abyssalWantPending
			continue
		}
		if left < 0 {
			left = app.abyssalWantRoom(ctx, userID)
		}
		if left == 0 {
			continue
		}
		if _, err := app.queries.AddAbyssalWant(ctx, db.AddAbyssalWantParams{
			ItemID: w.ItemID, TypeID: w.TypeID, Source: source,
			UserID: sql.NullInt64{Int64: userID, Valid: userID > 0}, RequestedAt: now,
		}); err != nil {
			logging.Errorf("abyssal wants: queue %d for %s: %v", w.ItemID, source, err)
			continue
		}
		left--
		out[w.ItemID] = true
	}
	return out
}

// abyssalWantRoom is how many new items userID (0 when signed out)
// may queue now: the requester's own room, never past the shared
// ceiling. A failed count reads as no room.
func (app *Application) abyssalWantRoom(ctx context.Context, userID int64) int {
	total, err := app.queries.CountPendingAbyssalWants(ctx)
	if err != nil {
		logging.Errorf("abyssal wants: count pending: %v", err)
		return 0
	}
	own := int64(abyssalWantsPerAnonRequest)
	if userID > 0 {
		n, err := app.queries.CountPendingAbyssalWantsByUser(ctx, userID)
		if err != nil {
			logging.Errorf("abyssal wants: count pending for user %d: %v", userID, err)
			return 0
		}
		own = abyssalWantsPerAccount - n
	}
	return int(max(0, min(own, abyssalWantsPendingCeiling-total)))
}

func (app *Application) refreshAbyssalWants(ctx context.Context) (stored int, limited bool) {
	now := time.Now().UTC()
	_ = app.queries.PruneAbyssalWants(ctx, now.Add(-abyssalWantKeep))
	wants, err := app.queries.ListPendingAbyssalWants(ctx, db.ListPendingAbyssalWantsParams{
		RetryBefore: now.Add(-abyssalWantRetryAfter), RowCap: abyssalWantsPerCycle,
	})
	if err != nil {
		logging.Errorf("worker: abyssal wants: list: %v", err)
		return 0, false
	}
	allowance := &fetchBudget{left: abyssalWantsPerCycle}
	for _, w := range wants {
		if ctx.Err() != nil || !allowance.take() {
			break
		}
		state, err := app.fetchAbyssalWant(ctx, w.ItemID, w.TypeID, now)
		if errors.Is(err, esi.ErrErrorLimit) {
			return stored, true
		}
		if err != nil {
			logging.Warnf("worker: abyssal wants: item %d: %v", w.ItemID, err)
			if w.Attempts+1 >= abyssalWantMaxTries {
				state = abyssalWantFailed
			} else {
				state = abyssalWantPending
			}
		}
		if err := app.queries.SetAbyssalWantState(ctx, db.SetAbyssalWantStateParams{
			ItemID: w.ItemID, State: state, TriedAt: timeSet(now),
		}); err != nil {
			logging.Errorf("worker: abyssal wants: mark %d: %v", w.ItemID, err)
		}
		if state == abyssalWantFetched {
			stored++
		}
	}
	return stored, false
}

// fetchAbyssalWant reads one item's rolls and stores them.
func (app *Application) fetchAbyssalWant(ctx context.Context, itemID, typeID int64, now time.Time) (string, error) {
	body, _, err := app.esi.FetchRaw(ctx, "", fmt.Sprintf("/dogma/dynamic/items/%d/%d/", typeID, itemID))
	if err != nil {
		if code, ok := esi.StatusCode(err); ok && (code == http.StatusNotFound || code == 422) {
			_ = app.queries.InsertAbyssalProbe(ctx, db.InsertAbyssalProbeParams{ItemID: itemID, TypeID: typeID, IsDynamic: false, ProbedAt: now})
			return abyssalWantNotFound, nil
		}
		return "", err
	}
	var dyn esi.DynamicItem
	if err := json.Unmarshal(body, &dyn); err != nil {
		return "", fmt.Errorf("decode: %w", err)
	}
	attrs, err := json.Marshal(dyn.DogmaAttributes)
	if err != nil {
		return "", fmt.Errorf("encode rolls: %w", err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if err := q.InsertAbyssalProbe(ctx, db.InsertAbyssalProbeParams{ItemID: itemID, TypeID: typeID, IsDynamic: true, ProbedAt: now}); err != nil {
		return "", err
	}
	if err := q.UpsertAbyssalItem(ctx, db.UpsertAbyssalItemParams{
		ItemID: itemID, TypeID: typeID, SourceTypeID: dyn.SourceTypeID, MutatorTypeID: dyn.MutatorTypeID,
		CreatedBy: dyn.CreatedBy, Attributes: attrs, FetchedAt: now, FirstSeenAt: now,
	}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return abyssalWantFetched, nil
}
