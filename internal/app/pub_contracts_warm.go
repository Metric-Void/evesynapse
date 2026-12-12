package app

// ---------------------------------------------------------------------------
// Public contracts, the warming passes (schema 055): what the
// list sweep leaves behind, filled in from the same allowance.
//
// Item lists are fetched once per contract, ever -- a
// contract's list is immutable once issued, so the fetch is
// pure history-keeping. The drain walks newest first, so a
// fresh contract is appraised within a cycle or two and the
// cold backlog backfills behind it. A list that keeps failing
// -- a decode error counts exactly like a fetch error -- is
// parked after a bounded run of failures (schema 060 keeps the
// count and the reason on the contract row) instead of being
// retried on every pass forever. Courier contracts refuse the
// route (their cargo is private): the refusal is recorded and
// never retried. Bids refresh for live auctions on the same
// 30-minute cadence as the list; a bid list is replace-on-
// read, small enough that nothing cleverer is warranted.
//
// Dogma probing is the abyssal corpus being born: every
// singleton item on a live contract is probed exactly once
// against ESI's dynamic-item route (a miss is an ordinary
// module, and costs error budget, so the outcome is stored
// either way and no instance is ever probed twice). A hit
// stores the instance's rolls forever and opens its sighting
// history (pub_contracts.go's completion step keeps the
// sightings of live listings current from there).
// ---------------------------------------------------------------------------

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"net/http"
	"sync"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"

	"github.com/jackc/pgx/v5"
)

const (
	// pubContractItemsPerCycle bounds item-list fetches in
	// one pass: steady state is the new-contract rate, and
	// the first pass over a full corpus drains over a few
	// cycles instead of bursting.
	pubContractItemsPerCycle = 80
	// pubContractBidsPerCycle bounds auction bid refreshes in
	// one pass (auctions are ~1% of the corpus and ride the
	// list route's cadence through their own fetch-state
	// rows, so a pass only ever touches the due slice).
	pubContractBidsPerCycle = 60
	// pubContractProbesPerCycle bounds dogma probes in one
	// pass: paced on purpose, because every miss costs ESI
	// error budget.
	pubContractProbesPerCycle = 60
	// pubContractItemsMaxAttempts is the item drain's parking
	// threshold: a contract whose item list fails this many
	// times in a row (fetch, decode or store) is parked and
	// leaves the drain. Decode failures are deterministic --
	// the same payload fails the same way every pass -- so
	// the bound is small; three leaves room for a transient
	// fetch error or two to clear first.
	pubContractItemsMaxAttempts = 3
)

// pubContractBidsKind names an auction's bid-refresh row in
// market_fetch_state.
func pubContractBidsKind(contractID int64) string {
	return fmt.Sprintf("pubbids_%d", contractID)
}

// warmPublicContractItems fetches the item lists of contracts
// whose lists were never fetched, newest first. One landing
// (or one definitive refusal) per contract, ever; a list that
// keeps failing is parked at pubContractItemsMaxAttempts.
func (app *Application) warmPublicContractItems(ctx context.Context, allowance *fetchBudget) (stored int, limited bool) {
	pending, err := app.queries.ListPublicContractsPendingItems(ctx, pubContractItemsPerCycle)
	if err != nil {
		logging.Errorf("worker: public contracts: pending items: %v", err)
		return 0, false
	}
	// Courier cargo is private by design: ESI refuses its list with a
	// 400, and every refusal spends the app's shared ESI error budget.
	// The contract's type already says so, so it is recorded without
	// asking.
	asks := pending[:0]
	for _, pc := range pending {
		if pc.Type == "courier" {
			app.setPublicContractItemsState(ctx, pc.ContractID, "private")
			stored++
			continue
		}
		asks = append(asks, pc)
	}
	pending = asks
	paths := make([]string, len(pending))
	for i, pc := range pending {
		paths[i] = fmt.Sprintf("/contracts/public/items/%d/", pc.ContractID)
	}
	answers, spent := app.fetchPublicWindows(ctx, paths, allowance)
	for i, pc := range pending[:spent] {
		body, err := answers[i].body, answers[i].err
		if err != nil {
			if errors.Is(err, esi.ErrErrorLimit) {
				return stored, true
			}
			if code, ok := esi.StatusCode(err); ok {
				switch code {
				case http.StatusBadRequest:
					// Courier cargo is private by design: the
					// refusal is the answer, recorded once.
					app.setPublicContractItemsState(ctx, pc.ContractID, "private")
					stored++
					continue
				case http.StatusNotFound, http.StatusForbidden:
					// The contract ended before its list was
					// ever fetched (404, or 403 "Contract not
					// public" once it left the public market);
					// it leaves with the sweep. Final on the
					// first answer: asking again only spends
					// error budget.
					app.setPublicContractItemsState(ctx, pc.ContractID, "gone")
					stored++
					continue
				}
			}
			// Any other refusal is a failed attempt on the
			// record: below the threshold the contract stays
			// pending and is retried next pass; at it, the
			// note parks it.
			app.notePublicContractItemsFailure(ctx, pc.ContractID, "fetch: "+err.Error())
			continue
		}
		var items []esi.PublicContractItem
		if err := json.Unmarshal(body, &items); err != nil {
			logging.Errorf("worker: public contracts: items %d: decode: %v", pc.ContractID, err)
			app.notePublicContractItemsFailure(ctx, pc.ContractID, "decode: "+err.Error())
			continue
		}
		if err := app.storePublicContractItems(ctx, pc.ContractID, items); err != nil {
			logging.Errorf("worker: public contracts: items %d: store: %v", pc.ContractID, err)
			app.notePublicContractItemsFailure(ctx, pc.ContractID, "store: "+err.Error())
			continue
		}
		stored++
	}
	return stored, false
}

// pubContractFetchWindow is how many of the warming passes' reads
// are in flight at once. ESI's rate budgets are still enforced in
// the client (esi/ratelimit.go); the window only stops the reads
// waiting on one another.
const pubContractFetchWindow = 6

// publicAnswer is one read of a window: its body, or why not.
type publicAnswer struct {
	body []byte
	err  error
}

// errPublicReadLost stands for a read whose goroutine panicked.
var errPublicReadLost = errors.New("read did not finish")

// fetchPublicWindows reads auth-free paths pubContractFetchWindow at
// a time, each spending one fetch from allowance, and answers them in
// path order. It stops at the first window that ran out of allowance
// or met ESI's error limit; spent is how many paths were read (the
// first spent answers), which the caller walks in order as it would
// have walked one read after another.
func (app *Application) fetchPublicWindows(ctx context.Context, paths []string, allowance *fetchBudget) (answers []publicAnswer, spent int) {
	for start := 0; start < len(paths) && ctx.Err() == nil; start += pubContractFetchWindow {
		end := min(start+pubContractFetchWindow, len(paths))
		n := 0
		for start+n < end && allowance.Take() {
			n++
		}
		window := make([]publicAnswer, n)
		var wg sync.WaitGroup
		for i := range window {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer recoverWorkerPanic("public contract read")
				window[i].err = errPublicReadLost
				window[i].body, _, window[i].err = app.esi.FetchRaw(ctx, "", paths[start+i])
			}()
		}
		wg.Wait()
		answers = append(answers, window...)
		if n < end-start {
			break // allowance spent
		}
		for _, a := range window {
			if errors.Is(a.err, esi.ErrErrorLimit) {
				return answers, len(answers)
			}
		}
	}
	return answers, len(answers)
}

// storePublicContractItems stores one contract's item list
// and marks it fetched, in one transaction.
func (app *Application) storePublicContractItems(ctx context.Context, contractID int64, items []esi.PublicContractItem) error {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin items store: %w", err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if len(items) > 0 {
		p := db.InsertPublicContractItemsBatchParams{
			ContractID:        contractID,
			RecordIds:         make([]int64, len(items)),
			TypeIds:           make([]int64, len(items)),
			ItemIds:           make([]int64, len(items)),
			Quantities:        make([]int64, len(items)),
			IsIncludeds:       make([]bool, len(items)),
			IsBlueprintCopies: make([]bool, len(items)),
			HasRuns:           make([]bool, len(items)),
			Runs:              make([]int64, len(items)),
			HasMes:            make([]bool, len(items)),
			Mes:               make([]int64, len(items)),
			HasTes:            make([]bool, len(items)),
			Tes:               make([]int64, len(items)),
		}
		for i, item := range items {
			p.RecordIds[i] = item.RecordID
			p.TypeIds[i] = item.TypeID
			p.ItemIds[i] = item.ItemID
			p.Quantities[i] = item.Quantity
			p.IsIncludeds[i] = item.IsIncluded
			p.IsBlueprintCopies[i] = item.IsBlueprintCopy
			if item.Runs != nil {
				p.HasRuns[i] = true
				p.Runs[i] = *item.Runs
			}
			if item.MaterialEfficiency != nil {
				p.HasMes[i] = true
				p.Mes[i] = *item.MaterialEfficiency
			}
			if item.TimeEfficiency != nil {
				p.HasTes[i] = true
				p.Tes[i] = *item.TimeEfficiency
			}
		}
		if err := q.InsertPublicContractItemsBatch(ctx, p); err != nil {
			return fmt.Errorf("insert items for contract %d: %w", contractID, err)
		}
	}
	if err := q.SetPublicContractItemsState(ctx, db.SetPublicContractItemsStateParams{
		ContractID: contractID, ItemsState: "stored",
	}); err != nil {
		return fmt.Errorf("mark items stored %d: %w", contractID, err)
	}
	// A known abyssal instance on this list opens its sighting
	// for the listing now: a relist never re-probes, so this
	// is the moment its new listing enters the history.
	if err := q.OpenAbyssalSightingsForContract(ctx, db.OpenAbyssalSightingsForContractParams{
		ContractID: contractID, LastSeenAt: time.Now().UTC(),
	}); err != nil {
		return fmt.Errorf("open sightings %d: %w", contractID, err)
	}
	if err := q.StampAbyssalSightingAttribution(ctx, contractID); err != nil {
		return fmt.Errorf("stamp sightings %d: %w", contractID, err)
	}
	return tx.Commit(ctx)
}

func (app *Application) setPublicContractItemsState(ctx context.Context, contractID int64, state string) {
	if err := app.queries.SetPublicContractItemsState(ctx, db.SetPublicContractItemsStateParams{
		ContractID: contractID, ItemsState: state,
	}); err != nil {
		logging.Errorf("worker: public contracts: items state %d: %v", contractID, err)
	}
}

// notePublicContractItemsFailure records one failed item-list
// attempt (schema 060): the counter and the reason land on the
// contract row, and at pubContractItemsMaxAttempts the row
// parks itself out of the drain. The parking is visible in
// the log exactly once per contract: the pass that crosses
// the threshold.
func (app *Application) notePublicContractItemsFailure(ctx context.Context, contractID int64, reason string) {
	if err := app.queries.NotePublicContractItemsFailure(ctx, db.NotePublicContractItemsFailureParams{
		ContractID: contractID, Reason: reason, MaxAttempts: pubContractItemsMaxAttempts,
	}); err != nil {
		logging.Errorf("worker: public contracts: items failure note %d: %v", contractID, err)
		return
	}
	ledger, err := app.queries.GetPublicContractItemsLedger(ctx, contractID)
	if err == nil && ledger.ItemsState == "parked" && ledger.ItemsAttempts == pubContractItemsMaxAttempts {
		logging.Errorf("worker: public contracts: items %d: parked after %d failed attempts (last: %s)",
			contractID, ledger.ItemsAttempts, ledger.ItemsError)
	}
}

func nullInt64(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}

func nullInt64Ptr(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

// warmPublicContractBids refreshes the bid lists of live
// auctions whose refresh is due, soonest-ending first. Bids
// are anonymous in ESI and stored as they arrive: an amount
// and a time, nothing else exists to store.
func (app *Application) warmPublicContractBids(ctx context.Context, allowance *fetchBudget) (stored int, limited bool) {
	now := time.Now().UTC()
	auctions, err := app.queries.ListPublicContractLiveAuctions(ctx, db.ListPublicContractLiveAuctionsParams{
		DateExpired: now, Limit: pubContractBidsPerCycle * 4,
	})
	if err != nil {
		logging.Errorf("worker: public contracts: live auctions: %v", err)
		return 0, false
	}
	var due []int64
	var paths []string
	for _, contractID := range auctions {
		if len(due) >= pubContractBidsPerCycle {
			break
		}
		if !app.marketFetchDue(ctx, pubContractBidsKind(contractID), pubContractSweepGate) {
			continue
		}
		due = append(due, contractID)
		paths = append(paths, fmt.Sprintf("/contracts/public/bids/%d/", contractID))
	}
	answers, spent := app.fetchPublicWindows(ctx, paths, allowance)
	for i, contractID := range due[:spent] {
		kind := pubContractBidsKind(contractID)
		body, err := answers[i].body, answers[i].err
		if err != nil {
			if errors.Is(err, esi.ErrErrorLimit) {
				return stored, true
			}
			// A finished auction answers 403 "Contract not public", which
			// settles dead like a 404 (marketFetchFailureState).
			app.recordMarketFetch(ctx, kind, marketFetchFailureState(err), "contract bids failed")
			continue
		}
		var bids []esi.PublicContractBid
		if err := json.Unmarshal(body, &bids); err != nil {
			logging.Errorf("worker: public contracts: bids %d: decode: %v", contractID, err)
			// An empty or torn answer waits out the error gate like a
			// failed fetch, instead of being asked again every cycle.
			app.recordMarketFetch(ctx, kind, fetchStateError, "contract bids decode failed")
			continue
		}
		if err := app.storePublicContractBids(ctx, contractID, bids); err != nil {
			logging.Errorf("worker: public contracts: bids %d: store: %v", contractID, err)
			continue
		}
		app.recordMarketFetch(ctx, kind, fetchStateOK, "")
		stored++
	}
	return stored, false
}

// storePublicContractBids appends any new bids on an auction in a
// single batched insert (auction bids in EVE are immutable and append-only).
func (app *Application) storePublicContractBids(ctx context.Context, contractID int64, bids []esi.PublicContractBid) error {
	if len(bids) == 0 {
		return nil
	}
	p := db.InsertPublicContractBidsBatchParams{
		ContractID: contractID,
		BidIds:     make([]int64, 0, len(bids)),
		Amounts:    make([]float64, 0, len(bids)),
		DateBids:   make([]time.Time, 0, len(bids)),
	}
	for _, bid := range bids {
		at, err := time.Parse(time.RFC3339, bid.DateBid)
		if err != nil {
			continue
		}
		p.BidIds = append(p.BidIds, bid.BidID)
		p.Amounts = append(p.Amounts, bid.Amount)
		p.DateBids = append(p.DateBids, at)
	}
	if len(p.BidIds) == 0 {
		return nil
	}
	if err := app.queries.InsertPublicContractBidsBatch(ctx, p); err != nil {
		return fmt.Errorf("insert bids for contract %d: %w", contractID, err)
	}
	return nil
}

// warmAbyssalProbes probes singleton items no probe has
// ever touched whose type a mutaplasmid can produce, newest
// listing first. Every outcome is stored: a dynamic hit
// opens the instance's corpus row and its sighting for the
// listing that surfaced it; a 404 means the instance is
// gone or was never dynamic, and is never asked about again.
// abyssalProbeFullEvery is how often the probe pass reads every live
// listing. Between full reads it reads only the listings whose items
// were stored since its last read, the only place a new candidate can
// come from; the full read retries probes that failed in passing and
// picks up types a new mutaplasmid mapping made probeable.
const abyssalProbeFullEvery = time.Hour

// abyssalProbeOverlap is how far back each read reaches past the last
// one: items_stored_at is stamped at its transaction's start, so a
// listing can commit after a read that began later than its stamp.
const abyssalProbeOverlap = 10 * time.Minute

// abyssalProbeScan is where the probe pass reads from: since, the
// start of its last finished read, and fullAt, when a full read last
// finished. The zero value makes the first pass a full read.
type abyssalProbeScan struct {
	mu     sync.Mutex
	since  time.Time
	fullAt time.Time
}

// fullDue reports whether the pass at now reads every live listing.
func (s *abyssalProbeScan) fullDue(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.since.IsZero() || now.Sub(s.fullAt) >= abyssalProbeFullEvery
}

// readFrom is the items_stored_at the next partial read starts at.
func (s *abyssalProbeScan) readFrom() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.since.Add(-abyssalProbeOverlap)
}

// done records a read that began at start and left no candidate
// behind.
func (s *abyssalProbeScan) done(start time.Time, full bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.since = start
	if full {
		s.fullAt = start
	}
}

// abyssalProbeCandidates reads the probe pass's candidates: every
// live listing's when full, else the listings stored since the last
// read, with custom plans so the stored-at index serves it.
func (app *Application) abyssalProbeCandidates(ctx context.Context, full bool) ([]db.ListAbyssalProbeCandidatesRow, error) {
	if full {
		return app.queries.ListAbyssalProbeCandidates(ctx, pubContractProbesPerCycle)
	}
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only, nothing to keep
	if _, err := tx.Exec(ctx, setLocalCustomPlans); err != nil {
		return nil, err
	}
	rows, err := app.queries.WithTx(tx).ListAbyssalProbeCandidatesSince(ctx, db.ListAbyssalProbeCandidatesSinceParams{
		StoredSince: app.abyssalProbeScan.readFrom(),
		MaxRows:     pubContractProbesPerCycle,
	})
	if err != nil {
		return nil, err
	}
	out := make([]db.ListAbyssalProbeCandidatesRow, len(rows))
	for i, r := range rows {
		out[i] = db.ListAbyssalProbeCandidatesRow(r)
	}
	return out, nil
}

func (app *Application) warmAbyssalProbes(ctx context.Context, allowance *fetchBudget) (stored int, limited bool) {
	start := time.Now()
	full := app.abyssalProbeScan.fullDue(start)
	candidates, err := app.abyssalProbeCandidates(ctx, full)
	if err != nil {
		logging.Errorf("worker: public contracts: probe candidates: %v", err)
		return 0, false
	}
	// The pass only moves its read forward once it has handled every
	// candidate: a full page or a stop for budget leaves the rest for
	// the next pass to read again.
	finished := false
	defer func() {
		if finished && len(candidates) < pubContractProbesPerCycle {
			app.abyssalProbeScan.done(start, full)
		}
	}()
	now := time.Now().UTC()
	for _, cand := range candidates {
		if !cand.ItemID.Valid {
			continue
		}
		if !allowance.Take() {
			return stored, false
		}
		itemID := cand.ItemID.Int64
		path := fmt.Sprintf("/dogma/dynamic/items/%d/%d/", cand.TypeID, itemID)
		body, _, err := app.esi.FetchRaw(ctx, "", path)
		if err != nil {
			if errors.Is(err, esi.ErrErrorLimit) {
				return stored, true
			}
			if code, ok := esi.StatusCode(err); ok && (code == http.StatusNotFound || code == http.StatusBadRequest) {
				if err := app.queries.InsertAbyssalProbe(ctx, db.InsertAbyssalProbeParams{
					ItemID: itemID, TypeID: cand.TypeID, IsDynamic: false, ProbedAt: now,
				}); err != nil {
					logging.Errorf("worker: public contracts: store probe %d: %v", itemID, err)
					continue
				}
				stored++
			}
			continue // anything else is transient: no probe row, retried by the next full read
		}
		var dyn esi.DynamicItem
		if err := json.Unmarshal(body, &dyn); err != nil {
			logging.Errorf("worker: public contracts: probe %d: decode: %v", itemID, err)
			continue
		}
		attrs, err := json.Marshal(dyn.DogmaAttributes)
		if err != nil {
			logging.Errorf("worker: public contracts: probe %d: encode rolls: %v", itemID, err)
			continue
		}
		if err := app.storeAbyssalProbeHit(ctx, cand, dyn, attrs, now); err != nil {
			logging.Errorf("worker: public contracts: probe %d: store: %v", itemID, err)
			continue
		}
		stored++
	}
	finished = true
	return stored, false
}

// storeAbyssalProbeHit stores one dynamic item: the probe
// outcome, the instance's rolls (first fetch wins; the rolls
// never change), and the opening sighting for the listing
// that surfaced it -- its asking price, region and location,
// first seen when the listing was.
func (app *Application) storeAbyssalProbeHit(ctx context.Context, cand db.ListAbyssalProbeCandidatesRow, dyn esi.DynamicItem, attrs []byte, now time.Time) error {
	itemID := cand.ItemID.Int64
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin probe store: %w", err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if err := q.InsertAbyssalProbe(ctx, db.InsertAbyssalProbeParams{
		ItemID: itemID, TypeID: cand.TypeID, IsDynamic: true, ProbedAt: now,
	}); err != nil {
		return fmt.Errorf("insert probe: %w", err)
	}
	if err := q.UpsertAbyssalItem(ctx, db.UpsertAbyssalItemParams{
		ItemID: itemID, TypeID: cand.TypeID,
		SourceTypeID: dyn.SourceTypeID, MutatorTypeID: dyn.MutatorTypeID,
		CreatedBy: dyn.CreatedBy, Attributes: attrs,
		FetchedAt: now, FirstSeenAt: cand.FirstSeen,
	}); err != nil {
		return fmt.Errorf("upsert abyssal item: %w", err)
	}
	if err := q.UpsertAbyssalSighting(ctx, db.UpsertAbyssalSightingParams{
		ItemID: itemID, ContractID: cand.ContractID, ContractType: cand.Type,
		Price: cand.Price, RegionID: cand.RegionID,
		LocationID:  cand.StartLocationID,
		DateExpired: sql.NullTime{Time: cand.DateExpired, Valid: true},
		FirstSeenAt: cand.FirstSeen, LastSeenAt: now,
	}); err != nil {
		return fmt.Errorf("open sighting: %w", err)
	}
	// A newly known abyssal also changes its contract-mates'
	// attribution: restamp every sighting on the contract.
	if err := q.StampAbyssalSightingAttribution(ctx, cand.ContractID); err != nil {
		return fmt.Errorf("stamp sightings: %w", err)
	}
	return tx.Commit(ctx)
}
