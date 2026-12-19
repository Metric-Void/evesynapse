package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"github.com/jackc/pgx/v5"
)

const (
	concRaitaruTypeID = int64(35825)
	concRigTypeID     = int64(37154)
	concRifterTypeID  = int64(587)
	concJitaSystemID  = int64(30000142)
)

func concDirectorReader(t *testing.T, app *Application, q *db.Queries, userID, characterID int64, name string) db.Character {
	t.Helper()
	ch := auditNewChar(t, app, q, userID, characterID, name)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	return ch
}

func concSeedPair(t *testing.T, q *db.Queries, ch db.Character, corpID int64, structures esi.CorpStructures, assets []esi.Asset, at time.Time) {
	t.Helper()
	cache := at.Add(24 * time.Hour)
	auditSeedCorpSnapshot(t, q, ch, corpID, esi.SnapCorpStructures, structures, at, cache)
	auditSeedCorpSnapshot(t, q, ch, corpID, esi.SnapCorpAssets, assets, at, cache)
}

func concWantSlot(structureID int64, at time.Time) []auditSlot {
	return []auditSlot{{
		StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: concRigTypeID, UpdatedAt: at,
	}}
}

func concRequireState(t *testing.T, app *Application, corpID int64, structuresAt, assetsAt time.Time, sourceCharacterID int64) {
	t.Helper()
	var structures, assets time.Time
	var source int64
	if err := app.pool.QueryRow(context.Background(), `
		SELECT structures_fetched_at, assets_fetched_at, source_character_id
		FROM corp_structure_rig_slot_state WHERE corp_id = $1`, corpID).
		Scan(&structures, &assets, &source); err != nil {
		t.Fatalf("read slot state for corporation %d: %v", corpID, err)
	}
	if !structures.Equal(structuresAt) || !assets.Equal(assetsAt) || source != sourceCharacterID {
		t.Fatalf("slot state = structures=%s assets=%s source=%d, want structures=%s assets=%s source=%d",
			structures, assets, source, structuresAt, assetsAt, sourceCharacterID)
	}
}

func concObserved(t *testing.T, app *Application, userID, structureID int64) []industryfac.ObservedRigSlot {
	t.Helper()
	return industryfac.ObservedRigSlots(viewerContext(t, app, userID), app, []int64{structureID})
}

func concResolveObserved(t *testing.T, app *Application, userID, structureID int64, unified bool) (industryfac.ExactFactors, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin observed resolve tx: %v", err)
	}
	defer tx.Rollback(ctx)
	if unified {
		return industryfac.ResolveExactFit(ctx, tx, industryfac.ExactFitRequest{
			UserID: userID, ObservedStructureID: structureID, ProductID: concRifterTypeID, Activity: "manufacturing",
		})
	}
	return industryfac.ResolveObservedExactManufacturing(ctx, tx, userID, structureID, concRifterTypeID)
}

func concDeadlocks(t *testing.T, app *Application) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := app.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire deadlock counter connection: %v", err)
	}
	defer c.Release()
	if _, err := c.Exec(ctx, `SELECT pg_stat_clear_snapshot()`); err != nil {
		t.Fatalf("clear stats snapshot: %v", err)
	}
	var n int64
	if err := c.QueryRow(ctx, `SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`).Scan(&n); err != nil {
		t.Fatalf("read database deadlock counter: %v", err)
	}
	return n
}

// concWaitForBlockedPID waits on an observed pg_locks wait state rather than
// asserting anything after a fixed delay.
func concWaitForBlockedPID(t *testing.T, app *Application, blockerPID int, lockType string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var pid int
		err := app.pool.QueryRow(ctx, `
			SELECT l.pid FROM pg_locks l
			WHERE NOT l.granted
			  AND $1::int = ANY(pg_blocking_pids(l.pid))
			  AND ($2 = '' OR l.locktype = $2)
			ORDER BY l.pid
			LIMIT 1`, blockerPID, lockType).Scan(&pid)
		cancel()
		if err == nil {
			return pid
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("query blocked pid for blocker %d (locktype %q): %v", blockerPID, lockType, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for a session blocked by pid %d (locktype %q)", blockerPID, lockType)
		}
		time.Sleep(2 * time.Millisecond) // Poll observed DB lock wait; not an assertion delay.
	}
}

func concGo(name string, done chan<- error, fn func() error) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("%s panic: %v", name, r)
			}
		}()
		if err := fn(); err != nil {
			done <- fmt.Errorf("%s: %w", name, err)
		} else {
			done <- nil
		}
	}()
}

func concWaitResults(t *testing.T, label string, n int, done <-chan error) {
	t.Helper()
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for i := 0; i < n; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", label, err)
			}
		case <-timer.C:
			t.Fatalf("%s: deadlocked or exceeded its bounded context", label)
		}
	}
}

func TestObservedConcurrencyDistinctUsersRevocationAuthorizationAndWatermark(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedObservedExactSDE(t, app)
	userA, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	userB, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if userA.ID == userB.ID {
		t.Fatal("distinct-user authorization test requires two distinct users")
	}
	const raitaru = int64(1035000000601)
	chA := concDirectorReader(t, app, q, userA.ID, fixtureCharA, "Concurrency A")
	chB := concDirectorReader(t, app, q, userB.ID, fixtureCharB, "Concurrency B")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	t0 := base
	structures := esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: concRaitaruTypeID, SystemID: concJitaSystemID, Name: "Concurrency Raitaru"},
	}
	assets := []esi.Asset{
		{ItemID: raitaru + 1, TypeID: concRigTypeID, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}
	concSeedPair(t, q, chA, fixtureCorpA, structures, assets, t0)
	concSeedPair(t, q, chB, fixtureCorpA, structures, assets, t0)
	app.storeCorpIndustryRigs(ctx, chA, fixtureCorpA)

	assertRetained := func(step string, updatedAt time.Time) {
		t.Helper()
		auditRequireSlots(t, app, raitaru, concWantSlot(raitaru, updatedAt))
		concRequireState(t, app, fixtureCorpA, updatedAt, updatedAt, chA.CharacterID)
	}
	assertAllowed := func(step string, userID int64) {
		t.Helper()
		got := concObserved(t, app, userID, raitaru)
		if len(got) != 1 || got[0].StructureID != raitaru || got[0].CorpID != fixtureCorpA ||
			got[0].Slot != 0 || got[0].RigTypeID != concRigTypeID ||
			got[0].HullTypeID != concRaitaruTypeID || got[0].SystemID != concJitaSystemID {
			t.Fatalf("%s: ObservedRigSlots(user %d) = %+v, want one verified Raitaru slot", step, userID, got)
		}
		factors, err := concResolveObserved(t, app, userID, raitaru, false)
		if err != nil {
			t.Fatalf("%s: ResolveObservedExactManufacturing(user %d): %v", step, userID, err)
		}
		if factors.Band != "high" || factors.Factors.Material <= 0 {
			t.Fatalf("%s: resolved factors(user %d) = %+v", step, userID, factors)
		}
		unified, err := concResolveObserved(t, app, userID, raitaru, true)
		if err != nil || unified.Band != "high" {
			t.Fatalf("%s: ResolveExactFit observed(user %d) = %+v, err=%v", step, userID, unified, err)
		}
	}
	assertDenied := func(step string, userID int64) {
		t.Helper()
		if got := concObserved(t, app, userID, raitaru); len(got) != 0 {
			t.Fatalf("%s: ObservedRigSlots(user %d) = %+v, want none", step, userID, got)
		}
		if got, err := concResolveObserved(t, app, userID, raitaru, false); err == nil {
			t.Fatalf("%s: ResolveObservedExactManufacturing(user %d) = %+v, want error", step, userID, got)
		}
		if got, err := concResolveObserved(t, app, userID, raitaru, true); err == nil {
			t.Fatalf("%s: ResolveExactFit observed(user %d) = %+v, want error", step, userID, got)
		}
	}

	assertRetained("initial", t0)
	assertAllowed("initial A", userA.ID)
	assertAllowed("initial B", userB.ID)

	// Revoking A's assets OAuth grant for the same corporation denies A while
	// B remains a valid joint reader, so the stored observations are retained
	// for B but neither listable nor resolvable by A.
	auditSetScopes(t, app, chA.CharacterID, auditRigScopeStructures)
	chA.Scopes = auditRigScopeStructures
	assertRetained("after A assets revocation", t0)
	assertDenied("after A assets revocation", userA.ID)
	assertAllowed("after A assets revocation B", userB.ID)

	// Denying B's assets access removes the last valid reader; the schema
	// cleanup clears slots but retains the source watermark.
	tRevokeB := base.Add(time.Minute)
	if _, err := app.pool.Exec(ctx, `UPDATE corp_snapshot_access
		SET allowed = false, checked_at = $3
		WHERE character_id = $1 AND corporation_id = $2 AND kind = $4`,
		chB.CharacterID, fixtureCorpA, tRevokeB, esi.SnapCorpAssets); err != nil {
		t.Fatalf("revoke B assets access: %v", err)
	}
	auditRequireSlots(t, app, raitaru, nil)
	concRequireState(t, app, fixtureCorpA, t0, t0, chA.CharacterID)
	assertDenied("after last reader removal A", userA.ID)
	assertDenied("after last reader removal B", userB.ID)

	// Restoring B and replaying the same older pair cannot resurrect cleared
	// slots against the retained watermark.
	tRestoreB := base.Add(2 * time.Minute)
	if _, err := app.pool.Exec(ctx, `UPDATE corp_snapshot_access
		SET allowed = true, checked_at = $3
		WHERE character_id = $1 AND corporation_id = $2 AND kind = $4`,
		chB.CharacterID, fixtureCorpA, tRestoreB, esi.SnapCorpAssets); err != nil {
		t.Fatalf("restore B assets access: %v", err)
	}
	app.storeCorpIndustryRigs(ctx, chB, fixtureCorpA)
	auditRequireSlots(t, app, raitaru, nil)
	concRequireState(t, app, fixtureCorpA, t0, t0, chA.CharacterID)
	assertDenied("stale pair replay B", userB.ID)

	// A genuinely newer authorized pair restores observations for B only.
	tNewer := base.Add(3 * time.Minute)
	newerAssets := []esi.Asset{
		{ItemID: raitaru + 2, TypeID: concRigTypeID, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}
	concSeedPair(t, q, chB, fixtureCorpA, structures, newerAssets, tNewer)
	app.storeCorpIndustryRigs(ctx, chB, fixtureCorpA)
	auditRequireSlots(t, app, raitaru, concWantSlot(raitaru, tNewer))
	concRequireState(t, app, fixtureCorpA, tNewer, tNewer, chB.CharacterID)
	assertDenied("newer pair still denies revoked A", userA.ID)
	assertAllowed("newer pair authorizes B", userB.ID)
}

func TestObservedConcurrencyNewerEmptyWinsOverOlderPopulatedRefresh(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedObservedExactSDE(t, app)
	userA, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	userB, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const raitaru = int64(1035000000602)
	chA := concDirectorReader(t, app, q, userA.ID, fixtureCharA, "Concurrency Refresh A")
	chB := concDirectorReader(t, app, q, userB.ID, fixtureCharB, "Concurrency Refresh B")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	tInitial := base
	tPopulated := base.Add(time.Minute)
	tEmpty := base.Add(2 * time.Minute)
	structures := esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: concRaitaruTypeID, SystemID: concJitaSystemID, Name: "Concurrency Refresh Raitaru"},
	}
	assets := []esi.Asset{
		{ItemID: raitaru + 10, TypeID: concRigTypeID, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}

	concSeedPair(t, q, chA, fixtureCorpA, structures, assets, tInitial)
	app.storeCorpIndustryRigs(ctx, chA, fixtureCorpA)
	auditRequireSlots(t, app, raitaru, concWantSlot(raitaru, tInitial))

	// B has a complete newer empty pair; A has a populated pair in between.
	concSeedPair(t, q, chB, fixtureCorpA, esi.CorpStructures{}, []esi.Asset{}, tEmpty)
	concSeedPair(t, q, chA, fixtureCorpA, structures, assets, tPopulated)
	auditRequireSlots(t, app, raitaru, concWantSlot(raitaru, tInitial))

	deadlocksBefore := concDeadlocks(t, app)
	ctxOld, cancelOld := context.WithTimeout(ctx, 15*time.Second)
	defer cancelOld()
	ctxEmpty, cancelEmpty := context.WithTimeout(ctx, 15*time.Second)
	defer cancelEmpty()
	start := make(chan struct{})
	done := make(chan error, 2)
	concGo("older-populated A", done, func() error {
		<-start
		app.storeCorpIndustryRigs(ctxOld, chA, fixtureCorpA)
		if err := ctxOld.Err(); err != nil {
			return fmt.Errorf("context: %w", err)
		}
		return nil
	})
	concGo("newer-empty B", done, func() error {
		<-start
		app.storeCorpIndustryRigs(ctxEmpty, chB, fixtureCorpA)
		if err := ctxEmpty.Err(); err != nil {
			return fmt.Errorf("context: %w", err)
		}
		return nil
	})
	close(start)
	concWaitResults(t, "concurrent refresh", 2, done)
	if got := concDeadlocks(t, app); got != deadlocksBefore {
		t.Fatalf("database deadlock counter changed during concurrent refresh: before=%d after=%d", deadlocksBefore, got)
	}

	auditRequireSlots(t, app, raitaru, nil)
	concRequireState(t, app, fixtureCorpA, tEmpty, tEmpty, chB.CharacterID)
	if got := concObserved(t, app, userA.ID, raitaru); len(got) != 0 {
		t.Fatalf("A observed slots after empty replacement = %+v, want none", got)
	}
	if got := concObserved(t, app, userB.ID, raitaru); len(got) != 0 {
		t.Fatalf("B observed slots after empty replacement = %+v, want none", got)
	}

	// Replaying the older populated pair after the race must not resurrect
	// slots or move the watermark backwards.
	app.storeCorpIndustryRigs(ctx, chA, fixtureCorpA)
	auditRequireSlots(t, app, raitaru, nil)
	concRequireState(t, app, fixtureCorpA, tEmpty, tEmpty, chB.CharacterID)
}

func TestObservedConcurrencyRevocationDuringReplacementClearsWithoutDeadlock(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedObservedExactSDE(t, app)
	userA, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const raitaru = int64(1035000000603)
	chA := concDirectorReader(t, app, q, userA.ID, fixtureCharA, "Concurrency Revoke A")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	tInitial := base
	tReplacement := base.Add(time.Minute)
	tRestore := base.Add(2 * time.Minute)
	structures := esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: concRaitaruTypeID, SystemID: concJitaSystemID, Name: "Concurrency Revoke Raitaru"},
	}
	assets := []esi.Asset{
		{ItemID: raitaru + 20, TypeID: concRigTypeID, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}

	concSeedPair(t, q, chA, fixtureCorpA, structures, assets, tInitial)
	app.storeCorpIndustryRigs(ctx, chA, fixtureCorpA)
	auditRequireSlots(t, app, raitaru, concWantSlot(raitaru, tInitial))

	// A prepares a newer populated pair that will replace the existing slot,
	// then its replacement transaction is paused mid-DELETE by holding the
	// existing slot row lock.
	concSeedPair(t, q, chA, fixtureCorpA, structures, assets, tReplacement)
	auditRequireSlots(t, app, raitaru, concWantSlot(raitaru, tInitial))

	deadlocksBefore := concDeadlocks(t, app)
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin slot row lock tx: %v", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var lockedStructure int64
	if err := tx.QueryRow(ctx, `SELECT structure_id FROM corp_structure_rig_slots
		WHERE corp_id = $1 AND structure_id = $2 AND slot = 0 FOR UPDATE`,
		fixtureCorpA, raitaru).Scan(&lockedStructure); err != nil {
		t.Fatalf("lock existing observed slot row: %v", err)
	}
	if lockedStructure != raitaru {
		t.Fatalf("locked structure = %d, want %d", lockedStructure, raitaru)
	}
	var testPID int
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&testPID); err != nil {
		t.Fatalf("read slot-lock backend pid: %v", err)
	}

	ctxWorker, cancelWorker := context.WithTimeout(ctx, 15*time.Second)
	defer cancelWorker()
	done := make(chan error, 2)
	concGo("replacement", done, func() error {
		app.storeCorpIndustryRigs(ctxWorker, chA, fixtureCorpA)
		if err := ctxWorker.Err(); err != nil {
			return fmt.Errorf("context: %w", err)
		}
		return nil
	})
	workerPID := concWaitForBlockedPID(t, app, testPID, "")
	if workerPID == testPID {
		t.Fatalf("replacement waits on itself (pid %d)", testPID)
	}

	ctxRevoke, cancelRevoke := context.WithTimeout(ctx, 15*time.Second)
	defer cancelRevoke()
	concGo("revocation", done, func() error {
		if _, err := app.pool.Exec(ctxRevoke, `UPDATE corp_snapshot_access
			SET allowed = false, checked_at = $3
			WHERE character_id = $1 AND corporation_id = $2 AND kind = $4`,
			chA.CharacterID, fixtureCorpA, tReplacement, esi.SnapCorpAssets); err != nil {
			return fmt.Errorf("revoke assets access: %w", err)
		}
		if err := ctxRevoke.Err(); err != nil {
			return fmt.Errorf("context: %w", err)
		}
		return nil
	})
	revokePID := concWaitForBlockedPID(t, app, workerPID, "advisory")
	if revokePID == workerPID || revokePID == testPID {
		t.Fatalf("revocation blocker pids unexpected: revoke=%d worker=%d test=%d", revokePID, workerPID, testPID)
	}

	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("release slot row lock: %v", err)
	}
	concWaitResults(t, "revocation during replacement", 2, done)
	if got := concDeadlocks(t, app); got != deadlocksBefore {
		t.Fatalf("database deadlock counter changed during revocation/replacement: before=%d after=%d", deadlocksBefore, got)
	}

	// The in-flight replacement must not leave populated slots behind after
	// the last reader's revocation cleanup ran.
	auditRequireSlots(t, app, raitaru, nil)
	concRequireState(t, app, fixtureCorpA, tReplacement, tReplacement, chA.CharacterID)
	if got := concObserved(t, app, userA.ID, raitaru); len(got) != 0 {
		t.Fatalf("A observed slots after revocation = %+v, want none", got)
	}
	if got, err := concResolveObserved(t, app, userA.ID, raitaru, false); err == nil {
		t.Fatalf("A resolved observed factors after revocation: %+v", got)
	}

	// Restoring access and replaying the replacement pair cannot resurrect
	// slots because the retained watermark is already at that pair's stamps.
	if _, err := app.pool.Exec(ctx, `UPDATE corp_snapshot_access
		SET allowed = true, checked_at = $3
		WHERE character_id = $1 AND corporation_id = $2 AND kind = $4`,
		chA.CharacterID, fixtureCorpA, tRestore, esi.SnapCorpAssets); err != nil {
		t.Fatalf("restore A assets access: %v", err)
	}
	app.storeCorpIndustryRigs(ctx, chA, fixtureCorpA)
	auditRequireSlots(t, app, raitaru, nil)
	concRequireState(t, app, fixtureCorpA, tReplacement, tReplacement, chA.CharacterID)
}
