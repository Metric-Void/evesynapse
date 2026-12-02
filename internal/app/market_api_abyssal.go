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
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const (
	abyssalWantsPerCycle = 60
	// abyssalWantMissesPerCycle: the drain stops for the cycle after
	// this many lookups that cost an ESI error, so whatever the queue
	// holds it spends at most this much of the shared error budget.
	abyssalWantMissesPerCycle = 3
	abyssalWantRetryAfter     = 10 * time.Minute
	abyssalWantMaxTries       = 5
	abyssalWantKeep           = 7 * 24 * time.Hour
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
	wants = app.screenAbyssalWants(ctx, wants)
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

// Reading rolls during a request, and screening what may reach ESI at
// all. Every bad lookup costs one error of ESI's error budget (100 a
// minute), which every ESI call the app makes shares, so junk is
// dropped before it gets that far and what does get that far is
// bounded per requester.
const (
	abyssalLookupBurst     = 50 // new ESI lookups one requester may start at once
	abyssalLookupPerMinute = 10 // and then per minute
	abyssalLookupParallel  = 8
	// abyssalScoreWait bounds scoring items read during a request; it
	// runs past the request's own deadline when it has to.
	abyssalScoreWait = 2 * time.Minute
	// abyssalErrorReserve: lookups and the queue drain run only while
	// ESI's error budget is above this.
	abyssalErrorReserve = 50
	// Every real mutated item ID is above abyssalItemIDFloor, and a new
	// one is at most abyssalItemIDHeadroom above the newest we hold
	// (item IDs come from one rising counter; about 100 days of items).
	abyssalItemIDFloor    = 1_000_000_000_000
	abyssalItemIDHeadroom = 1_000_000_000
	// abyssalFreshMissFor: how long a miss above the newest stored ID
	// is believed (it could be an item made moments ago). A miss below
	// it is final: item IDs are never reused.
	abyssalFreshMissFor = 10 * time.Minute
)

// abyssalErrorRoom reports whether ESI's error budget leaves room for
// abyssal lookups.
func (app *Application) abyssalErrorRoom() bool {
	remain, reset := app.esi.ErrorBudgetStatus()
	if reset == 0 || time.Now().Unix() >= reset {
		return true
	}
	return remain > abyssalErrorReserve
}

// abyssalLookups is each requester's allowance of new ESI lookups,
// held in memory only (an address is never stored).
func (app *Application) abyssalLookups() *anonThrottle {
	app.abyssalLookupOnce.Do(func() {
		app.abyssalLookupThrottle = newAnonThrottle(abyssalLookupPerMinute, abyssalLookupBurst)
	})
	return app.abyssalLookupThrottle
}

// newestAbyssalItemID is the highest stored mutated item ID, read at
// most once a minute.
func (app *Application) newestAbyssalItemID(ctx context.Context) int64 {
	app.abyssalNewestMu.Lock()
	defer app.abyssalNewestMu.Unlock()
	if app.abyssalNewestID > 0 && time.Since(app.abyssalNewestAt) < time.Minute {
		return app.abyssalNewestID
	}
	if n, err := app.queries.GetNewestAbyssalItemID(ctx); err == nil {
		app.abyssalNewestID, app.abyssalNewestAt = n, time.Now()
	}
	return app.abyssalNewestID
}

// screenAbyssalWants drops, before any ESI call, what cannot be a
// real mutated item: a type no mutaplasmid makes, an ID outside the
// range real items use, or an item ESI already said is not a mutated
// item of that type.
func (app *Application) screenAbyssalWants(ctx context.Context, wants []module.AbyssalWant) []module.AbyssalWant {
	if len(wants) == 0 {
		return nil
	}
	typeIDs := make([]int64, 0, len(wants))
	itemIDs := make([]int64, 0, len(wants))
	for _, w := range wants {
		typeIDs = append(typeIDs, w.TypeID)
		itemIDs = append(itemIDs, w.ItemID)
	}
	mutated := map[int64]bool{}
	if ids, err := app.queries.ListAbyssalResultingTypeIDs(ctx, typeIDs); err == nil {
		for _, id := range ids {
			mutated[id] = true
		}
	}
	newest := app.newestAbyssalItemID(ctx)
	// The ceiling needs a real item to measure from: a fresh install
	// (or a corpus of test IDs) holds none in the real range.
	ceiling := int64(math.MaxInt64)
	if newest >= abyssalItemIDFloor {
		ceiling = newest + abyssalItemIDHeadroom
	}
	misses := map[int64]db.AbyssalProbe{}
	if rows, err := app.queries.ListAbyssalProbesByItems(ctx, itemIDs); err == nil {
		for _, p := range rows {
			if !p.IsDynamic {
				misses[p.ItemID] = p
			}
		}
	}
	now := time.Now()
	var out []module.AbyssalWant
	for _, w := range wants {
		if !mutated[w.TypeID] || w.ItemID < abyssalItemIDFloor || w.ItemID > ceiling {
			continue
		}
		if p, ok := misses[w.ItemID]; ok && p.TypeID == w.TypeID &&
			(w.ItemID <= newest || now.Sub(p.ProbedAt) < abyssalFreshMissFor) {
			continue
		}
		out = append(out, w)
	}
	return out
}

// AbyssalRequester names who is asking in r for abyssal lookups: the
// signed-in account, else the visitor's address (the shared demo
// account counts as its address).
func (app *Application) AbyssalRequester(r *http.Request) string {
	ctx := r.Context()
	if id := app.userID(ctx); id > 0 && !app.sessionIsDemo(ctx) {
		return "u:" + strconv.FormatInt(id, 10)
	}
	return "ip:" + clientAddr(r)
}

// claimAbyssalRead marks an item as being read from ESI now, so the
// submit, the live fill-in and the queue drain never read it twice at
// once. It reports false when someone already is.
func (app *Application) claimAbyssalRead(itemID int64) bool {
	_, busy := app.abyssalReading.LoadOrStore(itemID, struct{}{})
	return !busy
}

func (app *Application) releaseAbyssalRead(itemID int64) {
	app.abyssalReading.Delete(itemID)
}

// ReadAbyssalItems reads unknown mutated items' rolls from ESI during
// a request and scores them, all within wait: the appraisal submit
// waits briefly, the live fill-in longer. It screens wants first,
// skips items already held or being read, spends the requester's
// lookup allowance (module.AbyssalRequesterFrom) and holds off while
// ESI's error budget is low. The result maps each item it read to
// whether its score landed in time (false: still scoring, fills in
// live); the caller queues what is not in it.

func (app *Application) ReadAbyssalItems(ctx context.Context, wants []module.AbyssalWant, wait time.Duration) map[int64]bool {
	read := map[int64]bool{}
	requester := module.AbyssalRequesterFrom(ctx)
	if requester == "" {
		requester = "unknown"
	}
	wants = app.screenAbyssalWants(ctx, wants)
	if len(wants) == 0 {
		return read
	}
	// Items whose rolls we hold are not read again.
	held := map[int64]bool{}
	ids := make([]int64, len(wants))
	for i, w := range wants {
		ids[i] = w.ItemID
	}
	if rows, err := app.queries.ListAbyssalItemsByIDs(ctx, ids); err == nil {
		for _, r := range rows {
			held[r.ItemID] = true
		}
	}
	var todo []module.AbyssalWant
	for _, w := range wants {
		if held[w.ItemID] {
			continue
		}
		if !app.abyssalErrorRoom() {
			break
		}
		if !app.claimAbyssalRead(w.ItemID) {
			continue // another request or the drain is reading it now
		}
		if ok, _ := app.abyssalLookups().allow(requester); !ok {
			app.releaseAbyssalRead(w.ItemID)
			break
		}
		todo = append(todo, w)
	}
	if len(todo) == 0 {
		return read
	}
	lctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	now := time.Now().UTC()
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		fetched []int64
	)
	sem := make(chan struct{}, abyssalLookupParallel)
	for _, w := range todo {
		wg.Add(1)
		sem <- struct{}{}
		go func(w module.AbyssalWant) {
			defer wg.Done()
			defer func() { <-sem }()
			defer app.releaseAbyssalRead(w.ItemID)
			if lctx.Err() != nil || !app.abyssalErrorRoom() {
				return
			}
			if state, err := app.fetchAbyssalWant(lctx, w.ItemID, w.TypeID, now); err == nil && state == abyssalWantFetched {
				// A queued want for it is done: the drain skips it.
				if err := app.queries.SetAbyssalWantState(ctx, db.SetAbyssalWantStateParams{
					ItemID: w.ItemID, State: abyssalWantFetched, TriedAt: timeSet(now),
				}); err != nil {
					logging.Errorf("abyssal wants: mark %d read: %v", w.ItemID, err)
				}
				mu.Lock()
				fetched = append(fetched, w.ItemID)
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	if len(fetched) == 0 {
		return read
	}
	// Scoring may first build its family's model, which has no fixed
	// cost: it runs on its own clock, and the caller waits only until
	// its deadline. An item scored after that is still read (false):
	// its line fills in live once the score lands.
	done := make(chan struct{})
	go func() {
		defer close(done)
		sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), abyssalScoreWait)
		defer scancel()
		app.scoreAbyssalItemIDs(sctx, fetched, now)
	}()
	scored := false
	select {
	case <-done:
		scored = true
	case <-lctx.Done():
	}
	for _, id := range fetched {
		read[id] = scored
	}
	return read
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
	misses := 0
	for _, w := range wants {
		if ctx.Err() != nil || !allowance.take() || misses >= abyssalWantMissesPerCycle || !app.abyssalErrorRoom() {
			break
		}
		if !app.claimAbyssalRead(w.ItemID) {
			continue // a request is reading it now
		}
		state, err := app.fetchAbyssalWant(ctx, w.ItemID, w.TypeID, now)
		app.releaseAbyssalRead(w.ItemID)
		if errors.Is(err, esi.ErrErrorLimit) {
			return stored, true
		}
		if err != nil || state == abyssalWantNotFound {
			misses++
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
		if code, ok := esi.StatusCode(err); ok && (code == http.StatusNotFound || code == http.StatusBadRequest || code == 422) {
			// 404 "Item not found" and 400 "Invalid item ID" both
			// mean there is no such mutated item: final, never retried.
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
