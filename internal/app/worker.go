package app

import (
	"context"
	"database/sql"
	"errors"
	"evesynapse/internal/app/module"
	"fmt"
	json "github.com/goccy/go-json"
	"net/http"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Panic containment. The HTTP recoverer only covers request
// handlers; a panic on any worker goroutine, a payload shape ESI
// never sent before, a nil the code didn't expect, would end the
// whole process and take the site down with it. Every worker
// goroutine and pass therefore runs under one of the guards
// below: the panic is logged with its stack and the work is
// simply retried on its next tick. Worker code releases its locks
// and transactions with defer, so a recovered pass leaves nothing
// held.
// ---------------------------------------------------------------------------

// recoverWorkerPanic is the deferred guard itself; what names the
// work for the log line. It must be deferred directly (recover
// only sees a panic from the deferred function's own frame).
func recoverWorkerPanic(what string) {
	if r := recover(); r != nil {
		logging.Errorf("worker: PANIC in %s (recovered; it retries on its next tick): %v\n%s", what, r, debug.Stack())
	}
}

// runGuarded runs one worker pass under recoverWorkerPanic.
func runGuarded(what string, pass func()) {
	defer recoverWorkerPanic(what)
	pass()
}

// guardedCycle runs one minute-cycle pass under the guard and,
// when the pass panicked, clears the "warming" flag it left set so
// the Sync and Admin pages say what happened instead of showing a
// cycle that never ends.
func (app *Application) guardedCycle(ctx context.Context, cycle func(context.Context)) {
	defer func() {
		if r := recover(); r != nil {
			logging.Errorf("worker: PANIC in refresh cycle (recovered; the next cycle retries): %v\n%s", r, debug.Stack())
			app.updateWorkerStatus(func(s *workerStatus) {
				s.Warming = false
				s.Summary = "cycle stopped by an internal error; see the server log"
			})
		}
	}()
	cycle(ctx)
}

// workerStatus is the worker's user-visible heartbeat: when the last
// cycle ran, what it did, and how many names it has resolved since
// boot. The Sync and Admin pages read it via snapshotWorkerStatus.
type workerStatus struct {
	LastRunAt          time.Time
	Summary            string
	Warming            bool // a cycle is running right now
	NamesResolvedTotal int  // cumulative since boot
	// Timing is the last finished cycle's measurements and Recent the
	// last hour's worth (worker_timing.go).
	Timing workerTiming
	Recent []workerTiming
}

// markCharacterPriority flags a character for first-in-line warm-up
// on the next worker cycle (fresh SSO logins, Sync-page re-warm
// requests).
func (app *Application) markCharacterPriority(characterID int64) {
	app.priorityMu.Lock()
	defer app.priorityMu.Unlock()
	app.priorityChars[characterID] = true
}

// takePriorityCharacters drains the priority set: the IDs are
// consumed (removed) and returned for this cycle's ordering.
func (app *Application) takePriorityCharacters() []int64 {
	app.priorityMu.Lock()
	defer app.priorityMu.Unlock()
	ids := make([]int64, 0, len(app.priorityChars))
	for id := range app.priorityChars {
		ids = append(ids, id)
	}
	app.priorityChars = make(map[int64]bool)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func (app *Application) snapshotWorkerStatus() workerStatus {
	app.workerMu.Lock()
	defer app.workerMu.Unlock()
	return app.worker
}

func (app *Application) updateWorkerStatus(fn func(*workerStatus)) {
	app.workerMu.Lock()
	defer app.workerMu.Unlock()
	fn(&app.worker)
}

// workerStatusText renders the status for the Sync/Admin pages.
func (app *Application) workerStatusText() string {
	s := app.snapshotWorkerStatus()
	if s.LastRunAt.IsZero() {
		return "Worker starting…"
	}
	summary := s.Summary
	if summary == "" {
		summary = "idle"
	}
	if s.Warming {
		summary += " (warming now)"
	}
	return fmt.Sprintf("%s · last run %s · %s names resolved since boot",
		summary, s.LastRunAt.UTC().Format("2006-01-02 15:04 UTC"), esi.FormatInt(int64(s.NamesResolvedTotal)))
}

// runWorker is the background ESI refresh scheduler. Every minute it
// walks every linked character, makes sure their access token is
// usable (refreshing near-expiry tokens), and re-fetches any cached
// snapshot whose cached_until has passed. It then warms the local
// name caches (types, groups, places) from the fresh snapshots so
// page renders never wait on ESI. If ESI answers with its
// error-limit status (420/429) the cycle stops and the next tick
// retries, CCP asks clients to back off instead of hammering.
//
// Logging is deliberately quiet: one summary line per cycle only when
// something was refreshed or failed, plus a 10-minute heartbeat so
// liveness is visible without spamming the console.
//
// The same goroutine also hosts the hourly SDE maintenance tick
// (first import + daily update check; sde.go).
func (app *Application) runWorker(ctx context.Context) {
	logging.Infof("worker: started")

	// Hub books saved by the last clean shutdown come back before
	// the market lane's first sweep compares against them.
	app.restoreHubBooks(ctx)

	// The search index builds once here, at startup, so the
	// first search after a restart reads memory instead of
	// waiting for a user to trigger the build. The build runs
	// in the background; searches before it lands serve SQL.
	// Low-RAM mode skips it (kickSearchIndexBuild returns at
	// once there).
	app.kickSearchIndexBuild()

	// The market stat pack builds in the background at startup as
	// well (market_stat_pack.go): renders before it lands serve
	// SQL, low-RAM mode skips it.
	app.kickStatPackBuild()

	// The recent kills feed primes its resident ring at startup
	// as well (killboard_recent.go).
	app.primeRecentKills(ctx)

	// SDE universe topology builds in the background at startup as well
	// (sde_memory.go).
	app.kickSDETopologyBuild()

	// Entity directory builds in the background at startup as well
	// (entity_directory.go).
	app.kickEntityDirectoryBuild()

	// The two loops below run beside the minute cycle. runWorker
	// waits for them on the way out, so when it returns the whole
	// worker has stopped and Close may close the database handles
	// without any pass still querying them.
	var children sync.WaitGroup
	children.Add(16)

	// The public killmail stream (killfeed.go) is its own paced
	// loop: one file every 100 ms while kills arrive, six seconds
	// while it waits for the next.
	go func() {
		defer children.Done()
		runGuarded("killfeed", func() { app.runKillfeed(ctx) })
	}()

	// The pilot activity backfill (pilot_activity.go) works
	// through the pilots intel readings have met, one at a time,
	// at zKillboard's pace.
	go func() {
		defer children.Done()
		runGuarded("pilot backfill", func() { app.runPilotBackfill(ctx) })
	}()

	// The corporation killboard backfill (corp_backfill.go)
	// works through the corporations profiles and killmail pages
	// have met, one at a time, at the same pace.
	go func() {
		defer children.Done()
		runGuarded("corp backfill", func() { app.runCorpBackfill(ctx) })
	}()

	// The attacker restore (killboard_restore.go) reads back from
	// ESI the attacker rows pruned before the stats fold counted
	// their ships.
	go func() {
		defer children.Done()
		runGuarded("killboard restore", func() { app.runKillAttackerRestore(ctx) })
	}()

	// The stats rebuild (killboard_rebuild.go) runs at once: kills,
	// losses, ISK and systems need only the permanent involvement
	// record.
	go func() {
		defer children.Done()
		runGuarded("killboard stats rebuild", func() { app.runKillStatsRebuild(ctx) })
	}()

	// The archive restore (killboard_archive.go) adds the ships flown
	// of kills counted without attacker rows, from the daily killmail
	// archives, after the rebuild.
	go func() {
		defer children.Done()
		runGuarded("killboard archive", func() { app.runKillArchiveRestore(ctx) })
	}()

	// The residue step (residue_model.go) reads what settled
	// reports left unparsed, one report at a time, on the local
	// reader, so a slow pass never competes with the web tier.
	go func() {
		defer children.Done()
		runGuarded("residue step", func() { app.runResidueWorker(ctx) })
	}()

	// The game log readers (battle_queue.go) read the logs the
	// upload form and Axon queue for battle reports.
	go func() {
		defer children.Done()
		n := battleLogReaders(app.cfg.battleLogReaders)
		runGuarded("battle log readers", func() { app.battleQueue().run(ctx, n, app.readBattleJob) })
	}()

	// SDE maintenance runs alongside the ESI cycle: a first import
	// when the static-data tables are empty, then update checks
	// after each downtime, see sdeMaintenance in sde.go. It
	// only ever starts background operations, so it never delays
	// snapshot refreshes.
	go func() {
		defer children.Done()
		runGuarded("SDE maintenance", func() { app.sdeMaintenance(ctx) })
	}()

	// The urgent want drain polls the want queues every few
	// seconds so a click that outruns proactive coverage fills in
	// within seconds instead of waiting for the minute cycle.
	go func() {
		defer children.Done()
		app.runUrgentDrain(ctx)
	}()

	// The Tranquility status refresh (intel.go) keeps the stored
	// server status on its own minute ticker, off the cycle, so
	// the status verdict recovers with ESI instead of with the
	// next completed cycle.
	go func() {
		defer children.Done()
		runGuarded("server status refresh", func() { app.runServerStatusRefresh(ctx) })
	}()

	// The public sweep lanes (market_lanes.go): hub order books and
	// public contracts, each on ESI's own cache windows and off the
	// cycle, so a long sweep never holds the cycle behind it.
	go func() {
		defer children.Done()
		app.runMarketLane(ctx)
	}()
	go func() {
		defer children.Done()
		app.runContractLane(ctx)
	}()
	// The history lane (market_history_lane.go): every swept pair's
	// daily history, kept current beside the sweeps.
	go func() {
		defer children.Done()
		app.runHistoryLane(ctx)
	}()
	// Running fleets (fleet_read.go), read every minute whatever the
	// character pass is doing.
	go func() {
		defer children.Done()
		app.runFleetLane(ctx)
	}()
	// The heap watchdog (admin_memory.go): writes a pprof heap profile
	// to disk if live heap use crosses the memory limit, before an OOM
	// kill erases the evidence.
	go func() {
		defer children.Done()
		runGuarded("heap watchdog", func() { app.runHeapWatchdog(ctx) })
	}()
	defer func() {
		children.Wait()
		logging.Infof("worker: stopped")
	}()

	cycle := time.NewTicker(time.Minute)
	heartbeat := time.NewTicker(10 * time.Minute)
	sdeTick := time.NewTicker(sdeCheckEvery / 2)
	defer cycle.Stop()
	defer heartbeat.Stop()
	defer sdeTick.Stop()
	// The Go runtime's figures go out with the heartbeat, each
	// against the last (worker_timing.go).
	runtimeLast := readRuntimeSample()

	// First pass right away so a cold start doesn't wait a minute for
	// fresh data.
	app.guardedCycle(ctx, app.refreshCycle)

	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			logging.Infof("worker: alive")
			runtimeNow := readRuntimeSample()
			logging.Infof("worker: runtime: %s", runtimeNow.since(runtimeLast))
			runtimeLast = runtimeNow
		case <-sdeTick.C:
			runGuarded("SDE maintenance", func() { app.sdeMaintenance(ctx) })
		case <-cycle.C:
			app.guardedCycle(ctx, app.refreshCycle)
		}
	}
}

// refreshCycle performs one pass over all characters. See runWorker.
func (app *Application) refreshCycle(ctx context.Context) {
	// The cycle's passes share one read and one decode of each
	// stored snapshot (core_snapshots.go), however many of them
	// look at it.
	ctx = withCycleSnapshotCache(ctx)
	// Expired page wants nobody is polling for any more go here;
	// the banner's own count only ever settles the scope it is
	// asked about (worker_pagewants.go).
	app.sweepPageWants(time.Now())
	app.maybeEnforceAllowedMemberships(ctx)

	clock := newPhaseClock(time.Now())
	app.updateWorkerStatus(func(s *workerStatus) {
		s.LastRunAt = clock.start
		s.Warming = true
	})

	characters, err := app.queries.ListAllCharacters(ctx)
	if err != nil {
		logging.Errorf("worker: list characters: %v", err)
		app.updateWorkerStatus(func(s *workerStatus) {
			s.Warming = false
			s.Summary = "could not list characters"
		})
		return
	}

	// Which accounts are being told things somewhere other than the
	// site: they are never let fall asleep (worker_tiers.go).
	app.refreshListening(ctx)

	// Parked characters (token_dead, owner_changed) are never
	// synced until the user signs them in again; the demo
	// account's pilots never sync at all (characterMaySync).
	// They are counted for the status line but cost no fetches.
	var eligible []db.Character
	parked := 0
	for _, ch := range characters {
		if app.characterMaySync(ctx, ch) {
			eligible = append(eligible, ch)
		} else {
			parked++
		}
	}

	// Due order: characters flagged since the last cycle (fresh
	// logins, Sync page requests) first, then most-overdue first
	// (earliest cached_until across the core kinds; a kind with no
	// snapshot at all counts as due immediately). With dozens of
	// linked characters the stalest work always goes first.
	eligible, due := app.orderByDueTimed(ctx, eligible)
	eligible = orderByPriority(eligible, app.takePriorityCharacters())
	timing := workerTiming{At: clock.start, Characters: len(eligible), Budget: app.fetchesPerCycle()}
	// Lateness is measured where somebody is looking: an active
	// account's data is meant to be as fresh as ESI allows, and a
	// dormant one's is held back on purpose.
	//
	// And only for a character that was already active in the cycle
	// before. One that has just become active still has the data of the
	// tier it was in, held back for up to six hours by design, and this
	// cycle is the one that refreshes it.
	for _, ch := range eligible {
		tier := app.tierOf(ch, clock.start)
		wasActive := app.activity.noteTier(ch.CharacterID, tier == tierActive)
		switch tier {
		case tierActive:
			timing.Active++
			at, known := due[ch.CharacterID]
			switch {
			case !known || at.IsZero():
				timing.NeverFetched = true
			case !wasActive:
				// just become active: not lateness (above)
			case clock.start.Sub(at) > timing.Overdue:
				timing.Overdue = clock.start.Sub(at)
			}
		case tierWatched:
			timing.Watched++
		case tierRecent:
			timing.Recent++
		case tierAsleep:
			timing.Asleep++
		default:
			timing.Dormant++
		}
	}
	clock.mark("ordering", time.Now())

	c := &cycleState{app: app, allowance: &fetchBudget{left: app.fetchesPerCycle()}, halt: newHalt()}

	// The market guide: one public call mirrors into
	// the stored table on ESI's cache window, ahead of the
	// character pass so asset valuation, the net-worth card
	// and the daily sampler below, always has prices to work
	// with. Fresh tables cost nothing here.
	if stored, gLimited := app.refreshGuidePrices(ctx); stored {
		c.refreshed++
	} else if gLimited {
		logging.Warnf("worker: ESI error limit hit refreshing guide prices; backing off until next cycle")
		c.limited = true
	}

	// Module jobs that follow the guide refresh (the public fits
	// module's: pages missing or out of date are built here, not on a
	// visitor's request, and the views counted since the last cycle are
	// written in one batch).
	app.runModuleJobs(ctx, module.AfterGuidePrices, nil)

	// Industry cost indices ride the same window: one public
	// call keeps the planner's installation fees honest, and a
	// fresh table is never refetched early.
	if stored, iLimited := app.refreshCostIndices(ctx); stored {
		c.refreshed++
	} else if iLimited {
		logging.Warnf("worker: ESI error limit hit refreshing cost indices; backing off until next cycle")
		c.limited = true
	}
	clock.mark("guide and indices", time.Now())

	// True values ride behind both: the bottom-up price of
	// everything manufacturable, computed from the stored
	// guide, the Forge sweep and the cost indices above
	// (plus the stored public-contract corpus), ahead of
	// the character pass so valuation reads fresh rows.
	app.refreshTrueValues(ctx)
	clock.mark("true values", time.Now())

	// Fallback prices: the Fuzzwork aggregate mirror, the
	// layer under our own sweeps for the regions they do not
	// cover. Self-gated to an hourly orderset poll; a fresh
	// mirror costs this cycle nothing.
	app.refreshFallbackPrices(ctx)

	// Place activity (schema 075): ESI's public hourly per-system
	// kills/jumps aggregates and the stored sovereignty snapshot,
	// mirrored and distilled for the system and region pages. Self-gated
	// on ESI's cache windows like the mirrors above, so a fresh
	// collection costs this cycle nothing.
	if app.refreshPlaceActivity(ctx) {
		c.refreshed++
	}
	if app.refreshPlaceSovereignty(ctx) {
		c.refreshed++
	}
	// The sovereignty tracker's live contests (intel_sov.go), mirrored
	// the same way.
	if app.refreshSovCampaigns(ctx) {
		c.refreshed++
		// The contests moved: fights open and end (sov_fights.go).
		app.syncSovFights(ctx)
	}
	clock.mark("places and sov", time.Now())

	// The character pass, several characters at a time
	// (worker_lanes.go).
	c.refreshCharacters(ctx, eligible)
	if ctx.Err() != nil {
		app.updateWorkerStatus(func(s *workerStatus) { s.Warming = false })
		return
	}
	clock.mark("characters", time.Now())

	// Fleets that have started keep the doctrine they flew, whatever
	// happens to it later (corp_doctrine_access.go).
	c.pass("storing fleet doctrines", func() (int, bool) {
		stored, err := app.snapshotFleetDoctrines(ctx, 0, time.Now().UTC())
		if err != nil {
			logging.Errorf("worker: fleet doctrines: %v", err)
		}
		return stored, false
	})

	// Module passes that run ahead of the public-data passes (the
	// swarm's fetch phase: gossip when due, then demand-driven pulls;
	// peer traffic spends no ESI budget, and pulling first means the
	// passes below find the shared entries already staged).
	app.runCycleJobs(ctx, c, module.BeforePublicData, characters, clock)

	// refreshPublicData marks its own steps; this closes the last of
	// them, the name queues and the public records.
	c.refreshPublicData(ctx, characters, clock)
	clock.mark("public records", time.Now())

	// Module passes that follow the public-data passes (the swarm's
	// spot checks on what its fetch phase staged, from what is left of
	// the allowance).
	app.runCycleJobs(ctx, c, module.AfterPublicData, characters, clock)

	// What an event in the game makes likely to be opened next, best
	// worth first, from what is left of the allowance (foresight.go).
	app.foreseeWars(ctx, time.Now())
	c.pass("warming ahead of a page view", func() (int, bool) {
		if app.warmingPaused() {
			return 0, false
		}
		return app.foresightSpend(ctx, c.allowance, time.Now())
	})
	clock.mark("foresight", time.Now())
	c.warmNames(ctx, characters)
	clock.mark("names", time.Now())

	// Battle reports (battle_correlate.go): recent fights matched
	// again, so a mail that landed after its fight joins it. Local
	// reads only; no ESI call.
	app.correlateRecentFights(ctx)
	clock.mark("battle reports", time.Now())

	// Fleet reports (fleet_reports.go): closed fleets' battles, points
	// and leaderboards, from stored logs and mails. No ESI call.
	app.refreshFleetReports(ctx)
	clock.mark("fleet reports", time.Now())

	// Corp pulse change log (home_pulse.go): diff the stored
	// corp snapshots into pulse_events. The diff is local, so it
	// runs whether or not ESI was reachable; it spends from the
	// allowance only to name members it has not seen before.
	c.pass("recording corp pulse", func() (int, bool) {
		return app.refreshPulseEvents(ctx, characters, c.allowance)
	})
	clock.mark("corp pulse", time.Now())

	// Last, with everything this cycle fetched already stored: turn
	// what is newly true into notifications (notify.go). Local data
	// only, so it runs whether or not ESI was reachable.
	runGuarded("notifications", func() {
		if n := app.notifyCycle(ctx, characters, time.Now()); n > 0 {
			logging.Infof("worker: %d new notification(s)", n)
		}
	})
	clock.mark("notifications", time.Now())

	// The demo account's daily restore (demo.go): puts the
	// shared test-drive account back to its seed state.
	runGuarded("demo reset", func() {
		app.maybeResetDemo(ctx, time.Now())
	})

	// Module jobs that follow the notifications (Discord's, for one:
	// new ops to their channels, roles brought in line with what was
	// just synced, then removals). Each runs under its own guard.
	app.runModuleJobs(ctx, module.AfterNotifications, clock.mark)
	timing.Took, timing.Phases = time.Since(clock.start), clock.phases
	timing.Fetches, timing.Deferred = c.allowance.used(app.fetchesPerCycle()), c.deferred
	timing.RateHeld = c.rateHeld
	timing.CharacterBreakdown = c.times.summary()
	timing.Budgets = app.esi.TakeRateBudgets()
	app.recordWorkerTiming(timing)
	// The analytics flush rides the cycle's end: the per-minute
	// counters land about once a minute and this cycle's row with
	// them (stats_recorder.go).
	app.flushStats(ctx, timing)

	summary := cycleSummary(c.refreshed, c.namesResolved, c.failed, c.limited, parked, c.deferred)
	app.updateWorkerStatus(func(s *workerStatus) {
		s.Warming = false
		s.Summary = summary
		s.NamesResolvedTotal += c.namesResolved
	})

	if c.refreshed > 0 || c.failed > 0 || c.namesResolved > 0 {
		logging.Infof("worker: cycle done: %s", summary)
	}
}

// cycleState is one refresh cycle while it runs: what it has done so far
// and what it may still spend. Its methods are the cycle's passes.
type cycleState struct {
	app *Application

	refreshed     int // datasets fetched and stored
	namesResolved int // names added to the local caches
	failed        int // fetches that failed, and characters with no usable token
	deferred      int // characters left for the next cycle

	// limited is set once ESI says to back off (its error limit).
	// Nothing more is fetched in this cycle after that. halt is the
	// same thing said to every character being refreshed at that
	// moment, each of which has a cycleState of its own
	// (worker_lanes.go).
	limited bool
	halt    *atomic.Bool
	// allowance is the cycle's shared fetch budget.
	allowance *fetchBudget
	// current is the character being refreshed (0 between characters)
	// and characterHeld that ESI rate-limited it during this cycle, so
	// its remaining passes are skipped. rateHeld counts characters set
	// aside for that reason.
	current       int64
	characterHeld bool
	rateHeld      int
	// times is how long the character pass spent in each part
	// (worker_timing.go), for the overrun log.
	times characterPassTimes
}

// pass runs one piece of the cycle, unless ESI has already said to
// back off. What it stored is counted, and if it is where the
// back-off came from that is logged (what names the pass in the log
// line) and the cycle stops fetching.
func (c *cycleState) pass(what string, run func() (stored int, limited bool)) {
	if c.stopped() || c.characterHeld {
		return
	}
	stored, limited := run()
	c.refreshed += stored
	if limited {
		c.noteLimit(what)
	}
}

// noteLimit records that ESI refused a request for going over a
// limit. If the refusal was a rate limit on the character being
// worked on (a 429: that character's own budget), only that character
// is set aside, for as long as ESI said; the cycle carries on with the
// rest. Otherwise it was the application's error limit, and the cycle
// stops fetching.
func (c *cycleState) noteLimit(what string) {
	if c.current != 0 {
		if until := c.app.esi.RateLimitedUntil(c.current, time.Now()); !until.IsZero() {
			logging.Warnf("worker: ESI rate limit for character %d %s; leaving it until %s", c.current, what, until.UTC().Format("15:04:05"))
			c.characterHeld = true
			c.rateHeld++
			return
		}
	}
	// A rate limit on one group of routes (a public bucket, or one
	// held at its reserve) stops only the pass that ran into it: the
	// cycle's other passes use other buckets. Only the application's
	// error limit stops everything.
	if !c.app.esi.HardLimitActive(time.Now()) {
		logging.Warnf("worker: ESI rate limit %s; that pass waits for the next cycle", what)
		return
	}
	logging.Warnf("worker: ESI error limit hit %s; backing off until next cycle", what)
	c.limited = true
	if c.halt != nil {
		c.halt.Store(true)
	}
}

// stopped reports whether ESI has said to back off, to this pass or
// to another character's running beside it.
func (c *cycleState) stopped() bool {
	return c.limited || (c.halt != nil && c.halt.Load())
}

// characterPass is pass for one character's further datasets. Those
// keep their own per-character caps and freshness gates; on top of
// that they hold back once the cycle's fetch allowance is spent, so
// a spent budget stops new work rather than cutting a pass short.
func (c *cycleState) characterPass(what string, ch db.Character, run func() (stored int, limited bool)) {
	if c.allowance.exhausted() {
		return
	}
	c.pass(fmt.Sprintf("%s for character %d", what, ch.CharacterID), run)
}

// refreshCharacter brings one character up to date: the core
// snapshots first, then the datasets behind the other pages. It
// reports false when the character's token is unusable and nothing
// was attempted.
func (c *cycleState) refreshCharacter(ctx context.Context, ch db.Character) bool {
	app := c.app
	c.current, c.characterHeld = ch.CharacterID, false
	defer func() { c.current, c.characterHeld = 0, false }()
	if !app.esi.RateLimitedUntil(ch.CharacterID, time.Now()).IsZero() {
		c.rateHeld++
		return true // ESI asked for this character to be left alone for now
	}
	ctx = esi.WithCharacter(ctx, ch.CharacterID)

	// Each part's time goes to the cycle's character breakdown
	// (worker_timing.go).
	began := time.Now()
	lap := began
	step := func(name string) {
		now := time.Now()
		c.times.add(name, now.Sub(lap))
		lap = now
	}
	defer func() { c.times.character(ch.CharacterID, time.Since(began)) }()

	// How often this character's data is refreshed follows how
	// recently anyone looked at its account (worker_tiers.go). With
	// nothing due it is left alone, before its token is touched.
	now := time.Now()
	tier := app.tierOf(ch, now)
	fresh, coreDue := c.coreFreshness(ctx, ch, tier, now)
	further := app.activity.furtherDue(ch.CharacterID, tierFurtherHold(tier), now)
	step("due checks")
	if !coreDue && !further {
		return true
	}

	// Ensure the token is usable before touching snapshots; a
	// revoked refresh token means this character needs a fresh
	// login, and fetching would only fail three more times.
	// (A definitive rejection parks the character inside
	// validAccessToken, see auth_links.go.)
	_, err := app.validAccessToken(ctx, ch)
	step("token")
	if err != nil {
		logging.Warnf("worker: token for character %d unusable: %v", ch.CharacterID, err)
		c.failed++
		return false
	}

	c.refreshCoreSnapshots(ctx, ch, fresh)
	step("core")
	if !further {
		return true
	}
	app.activity.furtherDone(ch.CharacterID, now)

	// Killmail details behind the recent list: immutable once
	// posted, so each missing detail is fetched once and kept.
	// Bounded per character per cycle (warmKillmailDetails).
	c.characterPass("warming killmail details", ch, func() (int, bool) {
		return app.warmKillmailDetails(ctx, ch)
	})
	step("killmails")

	// Corporation datasets: the corp_* snapshots behind the
	// corporation subpages, plus the details behind the corp's
	// recent killmail list (corp_worker.go). 403 role refusals
	// are recorded state there, not failures.
	c.characterPass("warming corp killmail details", ch, func() (int, bool) {
		stored := app.refreshCorpSnapshots(ctx, ch)
		warmed, limited := app.warmCorpKillmailDetails(ctx, ch)
		if !limited && moduleCompiledIn("contracts") {
			// The item lists behind the corporation's contracts.
			items, itemsLimited := app.warmCorpContractItems(ctx, ch)
			warmed, limited = warmed+items, itemsLimited
		}
		return stored + warmed, limited
	})
	step("corp")

	// Economy datasets: the wallet/orders/
	// contracts/industry snapshots, plus the contract item
	// lists behind the contracts snapshot (economy_worker.go).
	c.characterPass("warming contract items", ch, func() (int, bool) {
		stored := app.refreshEconomySnapshots(ctx, ch)
		warmed, limited := 0, false
		if moduleCompiledIn("contracts") {
			warmed, limited = app.warmContractItems(ctx, ch)
		}
		return stored + warmed, limited
	})
	step("economy")

	// Datasets: planetary industry (colonies +
	// layouts, planets_worker.go) and mail/calendar/contacts
	// (list kinds + bodies + event details, comms_worker.go).
	// Both passes spend from the cycle's shared fetch
	// allowance, so they compose with the core pass's budget
	// instead of adding an unbounded tail.
	c.characterPass("refreshing planetary industry", ch, func() (int, bool) {
		return app.refreshPlanetarySnapshots(ctx, ch, c.allowance)
	})
	step("planets")
	c.characterPass("refreshing mail/calendar/contacts", ch, func() (int, bool) {
		return app.refreshCommsSnapshots(ctx, ch, c.allowance)
	})
	step("comms")

	// The names players gave their ships and containers, for the
	// Assets page (char_assets_names_worker.go). At most one call per
	// character per cycle, and usually none.
	c.characterPass("warming asset names", ch, func() (int, bool) {
		return app.warmCharacterAssetNames(ctx, ch)
	})
	step("asset names")

	// Daily wallet history (schema 019): record today from
	// the snapshots just stored. Pure local reads, no fetch
	// budget spent, no extra ESI calls.
	app.sampleWalletHistory(ctx, ch, time.Now())
	step("wallet history")

	// Per-location asset values (schema 119): fold the asset
	// snapshot just stored into the Assets page directory's
	// rows, at the same house prices as the net worth sample.
	app.refreshAssetLocationValues(ctx, ch)
	step("asset values")

	// Blueprint buildability (schema 122): judge each owned
	// blueprint against the skill and asset snapshots just stored.
	app.refreshBlueprintBuildable(ctx, ch)
	step("blueprints")

	// Doctrine readiness (schema 183): which of the account's
	// pilots can fly each fit of its doctrines, against the skill
	// snapshots just stored.
	app.refreshDoctrineReadiness(ctx, ch.UserID)
	step("doctrines")

	// Profit ledger (schema 104): fold the journal, transaction and
	// job snapshots just stored into the durable ledger and its
	// attribution, after the day's net worth sample it reads.
	app.refreshProfitLedger(ctx, ch, time.Now())
	step("ledger")
	return true
}

// refreshCoreSnapshots fetches the character's core datasets that are
// not fresh (coreFreshness), stopping at the first failure; the
// failed kind waits coreRetryAfterError, so a kind that keeps failing
// never holds back the ones after it. A kind
// ESI has definitively refused settles instead (fetch_refusal.go):
// it is recorded once and skipped from then on, and the pass moves
// to the next kind rather than ending on it.
func (c *cycleState) refreshCoreSnapshots(ctx context.Context, ch db.Character, fresh map[string]bool) {
	app := c.app
	granted := scopeSet(ch.Scopes)
	// The character's recorded fetch outcomes, read once for the
	// whole pass: a settled refusal skips its kind before any
	// fetch allowance is spent on it.
	var states map[string]db.SnapshotFetchState
	statesLoaded := false
	for _, kind := range coreSnapshotKinds {
		if fresh[kind] {
			continue // inside ESI's cache window, or fetched recently enough for its tier
		}
		// A kind whose required scope the character never granted
		// is not planned at all (kind_scopes.go): ESI could only
		// refuse it. A row with no recorded scopes is unknown, not
		// locked, and fetches as before.
		if kindExcludedByGrants(granted, kind) {
			continue
		}
		if !statesLoaded {
			statesLoaded = true
			states = map[string]db.SnapshotFetchState{}
			if rows, err := app.queries.ListSnapshotFetchStatesByCharacter(ctx, ch.CharacterID); err != nil {
				logging.Errorf("worker: list fetch states for character %d: %v", ch.CharacterID, err)
			} else {
				for _, row := range rows {
					states[row.Kind] = row
				}
			}
		}
		if state, ok := states[kind]; ok && fetchStateSettled(state) {
			continue // refused before and still settled: no fetch, no log
		}
		if state, ok := states[kind]; ok && state.State == fetchStateError && !refusalDetail(state.Detail) &&
			time.Since(state.AttemptedAt) < coreRetryAfterError {
			continue // failed lately: the kinds after it get their turn meanwhile
		}

		if c.stopped() || !c.allowance.take() {
			break
		}
		if err := app.esi.FetchAndStoreSnapshot(ctx, ch, kind); err != nil {
			c.failed++
			if errors.Is(err, esi.ErrErrorLimit) {
				c.noteLimit("refreshing " + kind)
				break // don't keep pushing this character this cycle
			}
			if app.recordFetchRefusal(ctx, ch.CharacterID, kind, err) {
				continue // settled: the remaining kinds still get their turn
			}
			if isDefinitiveTokenFailure(err) {
				// The access token itself was rejected:
				// park the character rather than failing
				// the same way every cycle.
				app.markCharacterTokenDead(ctx, ch.CharacterID)
				logging.Warnf("worker: character %d token rejected refreshing %s; parked until re-login", ch.CharacterID, kind)
			} else {
				logging.Errorf("worker: refresh %s for character %d: %v", kind, ch.CharacterID, err)
				// Recorded, so the next cycle passes over this
				// kind for coreRetryAfterError and refreshes the
				// ones after it instead of failing on it again.
				app.recordCorpFetchState(ctx, ch.CharacterID, kind, fetchStateError, err.Error())
			}
			break // don't keep pushing this character this cycle
		}
		if state, ok := states[kind]; ok && state.State == fetchStateError && !refusalDetail(state.Detail) {
			app.recordCorpFetchState(ctx, ch.CharacterID, kind, fetchStateOK, "")
		}
		c.refreshed++
	}
}

// coreRetryAfterError is how long a core kind whose fetch failed
// (not a refusal, not the error limit) waits before it is asked
// again.
const coreRetryAfterError = 10 * time.Minute

// refreshPublicData runs the passes that are not about one
// character: market data, the name queues, and the public records
// pages have asked for.
func (c *cycleState) refreshPublicData(ctx context.Context, characters []db.Character, clock *phaseClock) {
	app := c.app

	// Market pass: price-history warming for
	// watchlists/wants/order types, and per-order health from
	// regional books. Public data, spending from its own
	// allowance. The region sweep and the public contract
	// sweeps run on lanes of their own (runMarketLane,
	// runContractLane), so a long sweep never holds this cycle.
	marketAllowance := &fetchBudget{left: maxMarketFetchesPerCycle}
	c.pass("refreshing market data", func() (int, bool) {
		return app.refreshMarketWarm(ctx, characters, marketAllowance)
	})
	clock.mark("market data", time.Now())

	// LP stores (schema 102): the NPC loyalty stores on a daily
	// gate and a fetch lane of their own; their offer values are
	// rewritten from the stat pack when a store changes (and by
	// each region's sweep completion above).
	c.pass("refreshing LP stores", func() (int, bool) {
		return app.refreshLPStores(ctx)
	})

	// Abyssal scoring (schema 057): rolls become scores and
	// stored estimates, so the appraisal pass below can
	// price mutated lines from them in the same cycle.
	// Market API usage (schema 108): counted in memory per request,
	// stored here once a cycle.
	app.flushMarketAPIUsage(ctx)
	// Abyssal wants (schema 108): items API callers asked to have
	// priced, read on their own small lane ahead of scoring so they
	// price in the same cycle.
	c.pass("reading requested abyssal items", func() (int, bool) {
		return app.refreshAbyssalWants(ctx)
	})
	c.pass("scoring abyssal items", func() (int, bool) {
		return app.scoreAbyssalItems(ctx), false
	})
	clock.mark("abyssal scoring", time.Now())

	// Contract appraisal (schema 056): prices the due slice of
	// stored contract lines from stored pricing inputs alone
	// (appraisal.go), so the search pages only ever read
	// finished numbers. The pass runs on a wall-clock budget.
	c.pass("appraising public contracts", func() (int, bool) {
		return app.appraisePublicContractsWithin(ctx, appraisalBudgetPerCycle), false
	})
	clock.mark("contract appraisal", time.Now())

	// Module jobs that follow the market pass (Trade Ideas' model
	// refresh, for one): it starts beside the cycle and returns at once,
	// so the cycle never waits on it.
	app.runModuleJobs(ctx, module.AfterMarket, nil)

	// Structure names: resolve the due slice of the structure
	// queue across every scoped character (structures.go).
	c.pass("resolving structure names", func() (int, bool) {
		return app.resolveStructureNames(ctx, characters, c.allowance)
	})

	// Planet names: resolve the due slice of the planet queue
	// (public endpoint, no token, planets_names.go).
	c.pass("resolving planet names", func() (int, bool) {
		return app.resolvePlanetNames(ctx, c.allowance)
	})

	// Public records: resolve any pilot names the topbar search
	// is waiting on, note the counterparty orbit (everyone the
	// deployment's data mentions) ahead of the pilot drain, then
	// fill the pilot queue (strangers viewed on /pilot/) and the
	// item-description wants the item details page notes. Public
	// endpoints, same cycle allowance.
	c.pass("resolving pilot names", func() (int, bool) {
		return app.refreshPilotNameWants(ctx, c.allowance)
	})
	app.notePilotOrbit(ctx)
	c.pass("draining pilot records", func() (int, bool) {
		return app.refreshPilotRecords(ctx, c.allowance)
	})
	// Public organization records: the whole alliance universe
	// is seeded daily so records exist before anyone visits,
	// then corporations and alliances drain from their queues on
	// a budget of their own (orgFetchesPerCycle), so a busy cycle
	// never leaves a corporation someone is looking at unnamed.
	c.pass("seeding alliance universe", func() (int, bool) {
		return app.seedAllianceUniverse(ctx, c.allowance)
	})
	orgAllowance := &fetchBudget{left: orgFetchesPerCycle}
	c.pass("draining corporation records", func() (int, bool) {
		return app.refreshCorporationRecords(ctx, orgAllowance)
	})
	c.pass("draining alliance records", func() (int, bool) {
		return app.refreshAllianceRecords(ctx, orgAllowance)
	})
	c.pass("draining type details", func() (int, bool) {
		return app.refreshTypeDetails(ctx, c.allowance)
	})
}

// warmNames resolves whatever names the local caches still lack,
// then spends what is left of the lookup budget on public intel.
func (c *cycleState) warmNames(ctx context.Context, characters []db.Character) {
	app := c.app

	// Name warm-up: resolve whatever the local caches still lack,
	// type names (persisted in type_names), type→group links, group
	// names, station/system names, from the characters' latest
	// snapshots, so renders resolve from memory/DB only. Bounded
	// per cycle; whatever doesn't fit converges over later cycles.
	budget := &warmBudget{left: maxWarmLookupsPerCycle}
	ids := make([]int64, len(characters))
	for i, ch := range characters {
		ids[i] = ch.CharacterID
	}
	app.nameMarks.prune(ids)
	if !c.limited {
		for _, ch := range characters {
			if ctx.Err() != nil {
				break
			}
			c.namesResolved += app.warmCharacterNames(ctx, ch, budget)
			if budget.errorLimited() {
				logging.Warnf("worker: ESI error limit hit during name warm-up; resuming next cycle")
				c.limited = true
				break
			}
			if c.allowance.exhausted() {
				break
			}
		}
	}

	// Intel (public data): global snapshots, war details and the
	// public name caches, spending whatever of the cycle's lookup
	// budget the character pass left. Runs with zero characters
	// linked too, none of it needs a token.
	if !c.limited {
		iStored, iNames, iLimited := app.refreshIntel(ctx, budget)
		c.refreshed += iStored
		c.namesResolved += iNames
		if iLimited {
			logging.Warnf("worker: ESI error limit hit refreshing intel; backing off until next cycle")
			c.limited = true
		}
	}
	// The map's live layers fold the stored snapshots and kills and
	// store the standing gate camps (a no-op when nothing they read
	// has moved). They read only the database, so they run while ESI
	// is limited too: kills keep arriving, and a camp must not lapse
	// because ESI is unwell.
	app.refreshMapLayers(ctx)
	// The killboard: merge our characters' killmails, price the
	// unpriced, prune details past two years. Local work only.
	runGuarded("killboard", func() { app.killboardMaintenance(ctx) })
	runGuarded("scans", func() { app.pruneScans(ctx) })
	runGuarded("channels", func() { app.pruneIntelReports(ctx) })
	runGuarded("2fa events", func() { app.pruneWebAuthnEvents(ctx) })
	runGuarded("emptied accounts", func() { app.deleteDueAccounts(ctx) })
}

// cycleSummary builds the one-line status/log summary of a cycle.
func cycleSummary(refreshed, namesResolved, failed int, limited bool, parked, deferred int) string {
	var parts []string
	if refreshed > 0 {
		parts = append(parts, fmt.Sprintf("refreshed %d snapshot(s)", refreshed))
	}
	if namesResolved > 0 {
		parts = append(parts, fmt.Sprintf("resolved %d name(s)", namesResolved))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failure(s)", failed))
	}
	if parked > 0 {
		parts = append(parts, fmt.Sprintf("%d awaiting re-login", parked))
	}
	if deferred > 0 {
		parts = append(parts, fmt.Sprintf("%d deferred (cycle budget)", deferred))
	}
	if len(parts) == 0 {
		parts = append(parts, "idle")
	}
	if limited {
		parts = append(parts, "ESI error limit, backing off")
	}
	var out strings.Builder
	out.WriteString(parts[0])
	for _, p := range parts[1:] {
		out.WriteString(", " + p)
	}
	return out.String()
}

// coreSnapshotKinds are the per-character snapshot kinds the main
// worker pass keeps warm (the set).
var coreSnapshotKinds = []string{
	esi.SnapProfile, esi.SnapSkills, esi.SnapStandings, esi.SnapSkillqueue, esi.SnapAttributes, esi.SnapWallet, esi.SnapAssets,
	esi.SnapLocation, esi.SnapShip, esi.SnapOnline, esi.SnapClones,
	esi.SnapImplants, esi.SnapFittings, esi.SnapFatigue, esi.SnapKillmails,
	esi.SnapCorpRoles,
}

// maxFetchesPerCycle is the default bound on snapshot fetches in the
// character pass of one worker cycle with one lane (fetchesPerCycle
// gives the bound in use). It is sized to the worker, not to ESI, which
// budgets each character separately: one lane, at about 0.3 seconds a
// fetch, fits about 180 in its minute beside the other passes. The
// stalest work goes first (due order) and the rest waits for the next
// cycle; the killmail, corp and economy sub-passes keep their own
// per-character caps.
const maxFetchesPerCycle = 180

// fetchBudget is one pass's fetch allowance for one cycle: the
// character pass and the market pass each hold one, so public
// market data never queues behind character warming. Safe for
// concurrent use: the region sweep pass advances every hub
// region in parallel from the market lane's one allowance.
type fetchBudget struct {
	mu   sync.Mutex
	left int
}

// Take and Exhausted are take and exhausted for the modules' cycle jobs
// (module.Budget).
func (b *fetchBudget) Take() bool { return b.take() }

func (b *fetchBudget) Exhausted() bool { return b.exhausted() }

// take spends one fetch, reporting whether it was available.
func (b *fetchBudget) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.left <= 0 {
		return false
	}
	b.left--
	return true
}

func (b *fetchBudget) exhausted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.left <= 0
}

// orderByDueTimed is orderByDue, also reporting each character's due
// moment: the earliest time at which any of its core data could have
// been refreshed, zero when something has never been fetched. The map
// is nil when freshness could not be read.
func (app *Application) orderByDueTimed(ctx context.Context, characters []db.Character) (ordered []db.Character, dueAt map[int64]time.Time) {
	out := append([]db.Character(nil), characters...)
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]int64, 0, len(out))
	for _, ch := range out {
		ids = append(ids, ch.CharacterID)
	}
	metas, err := app.queries.ListSnapshotMetaForCharacters(ctx, ids)
	if err != nil {
		// Unreadable state: every character is equally due, so
		// the given order stands.
		logging.Errorf("worker: order characters by overdue: %v", err)
		return out, nil
	}
	byChar := make(map[int64][]db.ListSnapshotMetaForCharactersRow, len(out))
	for _, meta := range metas {
		byChar[meta.CharacterID] = append(byChar[meta.CharacterID], meta)
	}
	due := make(map[int64]time.Time, len(out))
	for _, ch := range out {
		due[ch.CharacterID] = dueKeyFromMeta(byChar[ch.CharacterID], scopeSet(ch.Scopes))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return due[out[i].CharacterID].Before(due[out[j].CharacterID])
	})
	return out, due
}

// dueKeyFromMeta computes a character's most-overdue moment from its
// snapshot freshness rows: the earliest cached_until across the core
// kinds this pass refreshes, pulled to the zero time when one of them
// has never been fetched.
//
// Only the core kinds count, and only those the character has granted
// access to (granted; empty means unknown, and everything counts). The
// table also holds things fetched once and never again (a mail's body,
// one calendar event) and core kinds a character has no scope for;
// counting those would make such a character permanently the most
// overdue.
func dueKeyFromMeta(snaps []db.ListSnapshotMetaForCharactersRow, granted map[string]bool) time.Time {
	until := make(map[string]sql.NullTime, len(snaps))
	seen := make(map[string]bool, len(snaps))
	for _, snap := range snaps {
		seen[snap.Kind] = true
		until[snap.Kind] = snap.CachedUntil
	}
	var earliest time.Time
	for _, kind := range coreSnapshotKinds {
		if kindExcludedByGrants(granted, kind) {
			continue // can never be fetched: not something to be late with
		}
		if !seen[kind] {
			return time.Time{} // never fetched: most due
		}
		if at := until[kind]; at.Valid && (earliest.IsZero() || at.Time.Before(earliest)) {
			earliest = at.Time
		}
	}
	return earliest
}

// orderByPriority stably reorders characters so flagged IDs come
// first (in flag order); unflagged characters keep their order, and
// flags for characters that no longer exist are ignored.
func orderByPriority(characters []db.Character, priority []int64) []db.Character {
	if len(priority) == 0 {
		return characters
	}
	rank := make(map[int64]int, len(priority))
	for i, id := range priority {
		rank[id] = i
	}
	out := append([]db.Character(nil), characters...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, iok := rank[out[i].CharacterID]
		rj, jok := rank[out[j].CharacterID]
		if iok != jok {
			return iok
		}
		return ri < rj
	})
	return out
}

// ---------------------------------------------------------------------------
// Name warm-up. A per-cycle lookup budget keeps a huge account from
// turning one cycle into an ESI marathon; a 420/429 anywhere stops
// the whole pass until the next cycle.
// ---------------------------------------------------------------------------

const (
	// maxWarmLookupsPerCycle caps total ESI lookups across all
	// characters and name kinds in one worker cycle.
	maxWarmLookupsPerCycle = 400
	// warmPoolSize is the warm-up worker-pool width.
	warmPoolSize = 6
)

// warmBudget is the shared lookup allowance for one warm-up pass.
type warmBudget struct {
	mu      sync.Mutex
	left    int
	limited bool // ESI error limit hit: stop everything
}

// take spends one lookup, reporting whether it was available.
func (b *warmBudget) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limited || b.left <= 0 {
		return false
	}
	b.left--
	return true
}

func (b *warmBudget) hitLimit() {
	b.mu.Lock()
	b.limited = true
	b.mu.Unlock()
}

func (b *warmBudget) stopped() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limited || b.left <= 0
}

func (b *warmBudget) errorLimited() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limited
}

// runWarmPool runs work over ids with a small goroutine pool,
// stopping early when the budget runs out or ESI answers with its
// error-limit status. It returns how many ids work resolved.
func (app *Application) runWarmPool(ctx context.Context, ids []int64, budget *warmBudget, work func(context.Context, int64) bool) int {
	if len(ids) == 0 {
		return 0
	}
	jobs := make(chan int64)
	var resolved atomic.Int64
	var wg sync.WaitGroup
	workers := warmPoolSize
	if len(ids) < workers {
		workers = len(ids)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				if ctx.Err() != nil || budget.stopped() {
					continue // drain without spending lookups
				}
				if !budget.take() {
					continue
				}
				if guardedWarm(ctx, id, work) {
					resolved.Add(1)
				}
			}
		}()
	}
feed:
	for _, id := range ids {
		select {
		case jobs <- id:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	return int(resolved.Load())
}

// guardedWarm runs one pool item under the worker panic guard. The
// guard sits per item, not per goroutine: a pool goroutine that
// died would stop draining jobs and leave the feeder blocked. A
// panicking item counts as unresolved.
func guardedWarm(ctx context.Context, id int64, work func(context.Context, int64) bool) (resolved bool) {
	defer recoverWorkerPanic("name warm-up")
	return work(ctx, id)
}

// warmCharacterNames resolves every name the local caches still lack
// for one character, derived from its latest skills + assets
// snapshots: type names, type→group links, group names, and
// station/system names, plus character names for the victims and
// final-blow attackers in its stored killmail details. It returns
// how many entries were resolved.
// (Structure ids met in snapshots are noted for the background
// structure-name queue, see structures.go, never fetched here;
// pages render "Structure #<id>" until the queue lands a name.)
func (app *Application) warmCharacterNames(ctx context.Context, ch db.Character, budget *warmBudget) int {
	// Which snapshots changed since the last complete pass harvested
	// them (nameHarvestMarks): only those are read with their payloads
	// and decoded. The names an unchanged snapshot refers to were
	// resolved by that pass.
	meta, err := app.queries.ListSnapshotMetaByCharacter(ctx, ch.CharacterID)
	if err != nil {
		logging.Errorf("worker: warm names for character %d: list snapshots: %v", ch.CharacterID, err)
		return 0
	}
	now := time.Now()
	present := make(map[string]time.Time, len(meta))
	var changed []string
	for _, m := range meta {
		present[m.Kind] = m.FetchedAt
		if !app.nameMarks.fresh(ch.CharacterID, m.Kind, m.FetchedAt, now) {
			changed = append(changed, m.Kind)
		}
	}
	var snaps []db.CharacterSnapshot
	if len(changed) > 0 {
		snaps, err = app.queries.ListSnapshotsForKinds(ctx, db.ListSnapshotsForKindsParams{CharacterID: ch.CharacterID, Kinds: changed})
		if err != nil {
			logging.Errorf("worker: warm names for character %d: read snapshots: %v", ch.CharacterID, err)
			return 0
		}
	}

	// What the snapshots refer to (worker_name_harvest.go).
	harvest := &nameHarvest{app: app, characterID: ch.CharacterID, wants: newNameWants()}
	harvested := make(map[string]bool, len(snaps))
	for _, snap := range snaps {
		harvest.snapshot(ctx, snap)
		harvested[snap.Kind] = true
	}
	wants := harvest.wants

	// Structure ids met in this character's snapshots join the
	// background resolution queue (structures.go). A plain queue
	// note, no fetches, resolution runs once per cycle.
	if len(wants.structures) > 0 {
		ids := make([]int64, 0, len(wants.structures))
		for id := range wants.structures {
			ids = append(ids, id)
		}
		app.noteStructureIDs(ctx, ids...)
	}

	// With no skills/assets yet, the type/group/place passes
	// simply no-op on empty ID sets; the character-name pass at
	// the end may still have work to do.
	typeIDs := sortedInt64Keys(wants.types)

	// One pass per kind of name, each resolving what the local
	// caches still lack. They run in this order and stop as soon
	// as the cycle's budget is spent or ESI says to back off.
	passes := []func() int{
		func() int { return app.warmMissingTypeNames(ctx, typeIDs, budget) },
		func() int { return app.warmMissingTypeGroups(ctx, typeIDs, budget) },
		func() int { return app.warmMissingGroupNames(ctx, typeIDs, budget) },
		func() int { return app.warmMissingPlaceNames(ctx, wants.places, budget) },
		func() int { return app.warmMissingPlanetNames(ctx, wants.planets, budget) },
		func() int { return app.warmMissingSchematics(ctx, wants.schematics, budget) },
		func() int {
			// The killmail details are only read once this pass is
			// reached: no point loading them for a pass that will
			// not run. (Corp rosters and the other snapshots
			// harvested above feed the same set.)
			harvest.killmailPeople(ctx)
			return app.warmMissingCharacterNames(ctx, wants.characters, budget)
		},
	}
	resolved := 0
	for _, pass := range passes {
		resolved += pass()
		if budget.stopped() {
			break
		}
	}
	// Only a pass that ran to the end inside the budget marks what it
	// harvested; a cut-short pass leaves the marks, so the next cycle
	// reads those snapshots again and finishes their names.
	if !budget.stopped() {
		app.nameMarks.record(ch.CharacterID, present, harvested, now)
	}
	return resolved
}

// warmMissingTypeNames resolves the type names not yet persisted in
// type_names.
func (app *Application) warmMissingTypeNames(ctx context.Context, typeIDs []int64, budget *warmBudget) int {
	have := app.esi.CachedTypeNames(ctx, typeIDs)
	now := time.Now().UTC()
	var missing []int64
	for _, id := range typeIDs {
		if app.esi.TypeIDMissed(id) {
			continue // ESI already refused this id (esi/name_misses.go)
		}
		if _, ok := have[id]; ok {
			continue
		}
		// Swarm first: the warming cycle's own misses are pull
		// demand too, not only a reader's. Noting the miss is
		// what lets the next swarm pull ask a peer for the name
		// before this instance spends its own ESI budget on it;
		// with no peer the note is inert (no pull ever reads it)
		// and the fetch below runs exactly as it always has.
		app.esi.NoteTypeNameMiss(id)
		// A dedicated node's budget before this one's: defer
		// only while a covering peer may deliver, never past
		// the grace, the own fetch below is the fallback and
		// it is not made to wait on a peer that cannot serve.
		if app.deferFetch(ctx, module.FetchKindTypeName, strconv.FormatInt(id, 10), now) {
			continue
		}
		missing = append(missing, id)
	}
	return app.runWarmPool(ctx, missing, budget, func(ctx context.Context, id int64) bool {
		return app.warmTypeName(ctx, budget, id)
	})
}

// warmMissingTypeGroups resolves type → group links (skill-sheet
// grouping). Fetching a type to learn its group also refreshes its
// name when one is present.
func (app *Application) warmMissingTypeGroups(ctx context.Context, typeIDs []int64, budget *warmBudget) int {
	have := app.esi.CachedTypeGroups(ctx, typeIDs)
	var missing []int64
	for _, id := range typeIDs {
		if app.esi.TypeIDMissed(id) {
			continue
		}
		if _, ok := have[id]; !ok {
			missing = append(missing, id)
		}
	}
	return app.runWarmPool(ctx, missing, budget, func(ctx context.Context, id int64) bool {
		return app.warmTypeGroup(ctx, budget, id)
	})
}

// warmMissingGroupNames resolves the name of every group those
// types belong to.
func (app *Application) warmMissingGroupNames(ctx context.Context, typeIDs []int64, budget *warmBudget) int {
	groupIDs := make(map[int64]bool)
	for _, gid := range app.esi.CachedTypeGroups(ctx, typeIDs) {
		if gid > 0 {
			groupIDs[gid] = true
		}
	}
	gids := sortedInt64Keys(groupIDs)
	have := app.esi.CachedGroupNames(ctx, gids)
	var missing []int64
	for _, gid := range gids {
		if _, ok := have[gid]; !ok {
			missing = append(missing, gid)
		}
	}
	return app.runWarmPool(ctx, missing, budget, func(ctx context.Context, id int64) bool {
		return app.warmGroupName(ctx, budget, id)
	})
}

// validPlaceID reports whether id sits in the ID space of its
// warm kind: solar systems occupy 30M-40M, NPC stations 60M-70M.
// Anything else (0 above all, or an ID from another entity space)
// is not a place the /universe/ endpoints can name, and asking
// ESI about it spends the shared error budget on a guaranteed
// 404.
func validPlaceID(kind string, id int64) bool {
	switch kind {
	case "solar_system":
		return id >= 30_000_000 && id < 40_000_000
	case "station":
		return id >= 60_000_000 && id < 70_000_000
	}
	return false
}

// warmDefinitive reports whether an ESI failure settles a warm
// target for good: a 400/404/422 is ESI saying the ID is not the
// thing the endpoint names, the same classification the market
// fetch state machine gives definitive failures. Transient
// failures (5xx, network, error limit) never settle; they keep
// the pass's ordinary retry-next-cycle behavior.
func warmDefinitive(err error) bool {
	code, ok := esi.StatusCode(err)
	return ok && (code == http.StatusBadRequest || code == http.StatusNotFound || code == http.StatusUnprocessableEntity)
}

// warmMissingPlaceNames resolves station and solar-system names
// (asset locations, colony systems). places maps each id to
// "station" or "solar_system".
func (app *Application) warmMissingPlaceNames(ctx context.Context, places map[int64]string, budget *warmBudget) int {
	pathByID := make(map[int64]string, len(places))
	var missing []int64
	for id, kind := range places {
		if !validPlaceID(kind, id) {
			continue // not an ID ESI can name; never enqueue it
		}
		if app.esi.PlaceNameMissed(id) {
			continue // ESI already said this ID is not a place
		}
		if _, ok := app.esi.CachedPlaceName(ctx, id); ok {
			continue
		}
		dir := "stations"
		if kind == "solar_system" {
			dir = "systems"
		}
		pathByID[id] = fmt.Sprintf("/universe/%s/%d/", dir, id)
		missing = append(missing, id)
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i] < missing[j] })
	return app.runWarmPool(ctx, missing, budget, func(ctx context.Context, id int64) bool {
		return app.warmPlaceName(ctx, budget, pathByID[id], id)
	})
}

// planetMissSettled reports whether the planet_names store holds
// a fresh definitive miss for id (see planetMissingWindow): the
// queue pass in planets_worker.go trusts a 404 that long, and the
// warm pass honors the same answer instead of re-asking inside
// the window.
func (app *Application) planetMissSettled(ctx context.Context, id int64) bool {
	row, err := app.queries.GetPlanetName(ctx, id)
	if err != nil || row.State != esi.PlanetMissing || !row.ResolvedAt.Valid {
		return false
	}
	return time.Since(row.ResolvedAt.Time) < planetMissingWindow
}

// warmMissingPlanetNames resolves the names of the character's
// colony planets (the place cache carries them; they resolve from
// the static data).
func (app *Application) warmMissingPlanetNames(ctx context.Context, planetIDs map[int64]bool, budget *warmBudget) int {
	var missing []int64
	for _, id := range sortedInt64Keys(planetIDs) {
		if id <= 0 {
			continue
		}
		if _, ok := app.esi.CachedPlaceName(ctx, id); ok {
			continue
		}
		if _, ok := app.esi.CachedPlanetName(ctx, id); ok {
			continue // the durable planet_names row already holds it
		}
		if app.planetMissSettled(ctx, id) {
			continue // ESI already said this ID is not a planet
		}
		missing = append(missing, id)
	}
	return app.runWarmPool(ctx, missing, budget, func(ctx context.Context, id int64) bool {
		return app.warmPlanetName(ctx, budget, id)
	})
}

// warmMissingSchematics resolves the PI schematics behind the
// colony layouts' factory pins.
func (app *Application) warmMissingSchematics(ctx context.Context, schematicIDs map[int64]bool, budget *warmBudget) int {
	var missing []int64
	for _, id := range sortedInt64Keys(schematicIDs) {
		if _, ok := app.esi.CachedSchematic(id); ok {
			continue
		}
		missing = append(missing, id)
	}
	return app.runWarmPool(ctx, missing, budget, func(ctx context.Context, id int64) bool {
		return app.warmSchematic(ctx, budget, id)
	})
}

// warmMissingCharacterNames resolves the names of the people the
// snapshots and killmails mention.
func (app *Application) warmMissingCharacterNames(ctx context.Context, characterIDs map[int64]bool, budget *warmBudget) int {
	var missing []int64
	for _, id := range sortedInt64Keys(characterIDs) {
		if _, ok := app.esi.CachedCharacterName(id); ok {
			continue
		}
		if app.esi.CharacterNameMissed(id) {
			continue // ESI already said this ID is not a character
		}
		missing = append(missing, id)
	}
	return app.runWarmPool(ctx, missing, budget, func(ctx context.Context, id int64) bool {
		return app.warmCharacterName(ctx, budget, id)
	})
}

// fetchTypeForWarm GETs one type for the warm-up pass, translating
// an ESI error-limit response into a budget stop. A definitive
// refusal is remembered (durably, esi/name_misses.go), so the type
// passes never ask about that id again.
func (app *Application) fetchTypeForWarm(ctx context.Context, budget *warmBudget, id int64) (esi.Type, bool) {
	var t esi.Type
	if err := app.esi.Get(ctx, "", fmt.Sprintf("/universe/types/%d/", id), &t); err != nil {
		if errors.Is(err, esi.ErrErrorLimit) {
			budget.hitLimit()
		} else if warmDefinitive(err) {
			app.esi.StoreTypeIDMiss(id)
		} else if ctx.Err() == nil {
			logging.Errorf("worker: warm type %d: %v", id, err)
		}
		return esi.Type{}, false
	}
	return t, true
}

func (app *Application) warmTypeName(ctx context.Context, budget *warmBudget, id int64) bool {
	t, ok := app.fetchTypeForWarm(ctx, budget, id)
	if !ok || t.Name == "" {
		return false
	}
	app.esi.StoreTypeName(ctx, id, t)
	return true
}

func (app *Application) warmTypeGroup(ctx context.Context, budget *warmBudget, id int64) bool {
	t, ok := app.fetchTypeForWarm(ctx, budget, id)
	if !ok || t.GroupID <= 0 {
		return false
	}
	app.esi.StoreTypeName(ctx, id, t)
	return true
}

func (app *Application) warmGroupName(ctx context.Context, budget *warmBudget, id int64) bool {
	return warmESIName(ctx, app, budget, fmt.Sprintf("/universe/groups/%d/", id), "warm group", id,
		func(g *esi.Group) string { return g.Name }, app.esi.StoreGroupName)
}

// warmESIName reads entity id from an ESI path and stores its name
// when ESI returns one. An error-limit answer spends the warm budget;
// any other error is logged under what, unless the context ended.
func warmESIName[T any](ctx context.Context, app *Application, budget *warmBudget, path, what string, id int64, nameOf func(*T) string, store func(id int64, name string)) bool {
	var v T
	if err := app.esi.Get(ctx, "", path, &v); err != nil {
		if errors.Is(err, esi.ErrErrorLimit) {
			budget.hitLimit()
		} else if ctx.Err() == nil {
			logging.Errorf("worker: %s %d: %v", what, id, err)
		}
		return false
	}
	name := nameOf(&v)
	if name == "" {
		return false
	}
	store(id, name)
	return true
}

func (app *Application) warmPlaceName(ctx context.Context, budget *warmBudget, path string, id int64) bool {
	var place esi.Station
	if err := app.esi.Get(ctx, "", path, &place); err != nil {
		if errors.Is(err, esi.ErrErrorLimit) {
			budget.hitLimit()
		} else if warmDefinitive(err) {
			// Settled: remember the answer so the stored
			// snapshots that keep re-deriving this want stop
			// spending fetches (and error budget) on it.
			app.esi.StorePlaceNameMiss(id)
		} else if ctx.Err() == nil {
			logging.Errorf("worker: warm place %s: %v", path, err)
		}
		return false
	}
	if place.Name == "" {
		return false
	}
	app.esi.StorePlaceName(id, place.Name)
	return true
}

func (app *Application) warmCharacterName(ctx context.Context, budget *warmBudget, id int64) bool {
	if app.esi.CharacterNameMissed(id) {
		return false // not a character; ESI answered definitively once already
	}
	name, err := app.esi.CharacterName(ctx, id)
	if err != nil {
		if errors.Is(err, esi.ErrErrorLimit) {
			budget.hitLimit()
		} else if ctx.Err() == nil {
			logging.Errorf("worker: warm character %d: %v", id, err)
		}
		return false
	}
	return name != ""
}

// warmPlanetName resolves one planet's name from the static data
// into the place-name cache, and persists it in planet_names (schema
// 025) so the name survives restarts instead of re-warming every
// cold start.
func (app *Application) warmPlanetName(ctx context.Context, budget *warmBudget, id int64) bool {
	planet, err := app.esi.FetchPlanet(ctx, id)
	if err != nil {
		if errors.Is(err, esi.ErrErrorLimit) {
			budget.hitLimit()
		} else if warmDefinitive(err) {
			// Settled: record the miss in planet_names with
			// the same state the queue pass writes, so both
			// passes stop re-asking until the miss ages out.
			if serr := app.queries.SetPlanetName(ctx, db.SetPlanetNameParams{
				PlanetID: id, Name: "", State: esi.PlanetMissing,
				ResolvedAt: timeSet(time.Now().UTC()),
			}); serr != nil {
				logging.Errorf("worker: record planet miss %d: %v", id, serr)
			}
		} else if ctx.Err() == nil {
			logging.Errorf("worker: warm planet %d: %v", id, err)
		}
		return false
	}
	if planet.Name == "" {
		return false
	}
	app.esi.StorePlaceName(id, planet.Name)
	if err := app.queries.SetPlanetName(ctx, db.SetPlanetNameParams{
		PlanetID: id, Name: planet.Name, State: esi.PlanetResolved,
		ResolvedAt: timeSet(time.Now().UTC()),
	}); err != nil {
		logging.Errorf("worker: persist planet name %d: %v", id, err)
	}
	return true
}

// warmSchematic resolves one PI schematic (name + cycle time)
// into the client's schematic cache.
func (app *Application) warmSchematic(ctx context.Context, budget *warmBudget, id int64) bool {
	s, err := app.esi.FetchSchematic(ctx, id)
	if err != nil {
		if errors.Is(err, esi.ErrErrorLimit) {
			budget.hitLimit()
		} else if ctx.Err() == nil && !warmDefinitive(err) {
			logging.Errorf("worker: warm schematic %d: %v", id, err)
		}
		return false
	}
	return s.SchematicName != ""
}

// ---------------------------------------------------------------------------
// Killmail detail warming. The recent-killmails list is a snapshot;
// the detail payloads behind it are immutable, so the worker fills
// the killmail_details store once per killmail (bounded per cycle)
// and pages render from the store only, never from the network.
// ---------------------------------------------------------------------------

// maxKillmailDetailsPerCycle bounds detail fetches per character
// per worker cycle; a busy character's backlog converges over a
// few cycles instead of turning one cycle into an ESI marathon.
const maxKillmailDetailsPerCycle = 100

// warmKillmailDetails fetches detail payloads for the entries of
// the character's recent-killmails snapshot that are not stored
// yet, at most maxKillmailDetailsPerCycle of them. It reports how
// many were stored and whether ESI's error limit stopped the pass.
// The detail endpoint is public (the hash authorizes it), so no
// character token is involved. The corporation pass shares this
// machinery via warmKillmailDetailsFor.
func (app *Application) warmKillmailDetails(ctx context.Context, ch db.Character) (fetched int, limited bool) {
	return app.warmKillmailDetailsFor(ctx, ch, esi.SnapKillmails)
}

// warmKillmailDetailsFor is warmKillmailDetails against an
// arbitrary recent-list snapshot kind (the character's killmails,
// or the corporation's).
func (app *Application) warmKillmailDetailsFor(ctx context.Context, ch db.Character, kind string) (fetched int, limited bool) {
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: kind})
	if err != nil {
		return 0, false // no recent list yet; nothing to warm
	}
	var refs []esi.KillmailRef
	if err := json.Unmarshal([]byte(snap.Payload), &refs); err != nil {
		logging.Errorf("worker: warm killmail details for character %d: decode recent list: %v", ch.CharacterID, err)
		return 0, false
	}

	for _, ref := range refs {
		if fetched >= maxKillmailDetailsPerCycle {
			break
		}
		if ref.KillmailID <= 0 || ref.KillmailHash == "" {
			continue
		}
		if _, err := app.queries.GetKillmailDetail(ctx, ref.KillmailID); err == nil {
			continue // already stored (by any character's list)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("worker: warm killmail details for character %d: read detail %d: %v", ch.CharacterID, ref.KillmailID, err)
			continue
		}

		body, _, err := app.esi.FetchRaw(ctx, "", fmt.Sprintf("/killmails/%d/%s/", ref.KillmailID, ref.KillmailHash))
		if err != nil {
			if errors.Is(err, esi.ErrErrorLimit) {
				return fetched, true
			}
			if ctx.Err() == nil {
				logging.Errorf("worker: killmail detail %d for character %d: %v", ref.KillmailID, ch.CharacterID, err)
			}
			continue
		}
		if err := app.queries.UpsertKillmailDetail(ctx, db.UpsertKillmailDetailParams{
			KillmailID:  ref.KillmailID,
			CharacterID: ch.CharacterID,
			Hash:        ref.KillmailHash,
			Payload:     string(body),
			FetchedAt:   time.Now().UTC(),
		}); err != nil {
			logging.Errorf("worker: store killmail detail %d for character %d: %v", ref.KillmailID, ch.CharacterID, err)
			continue
		}
		fetched++
	}
	return fetched, false
}

func sortedInt64Keys(set map[int64]bool) []int64 {
	keys := make([]int64, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// runModuleJobs runs every registered module's worker jobs that follow
// the given pass, in registration order, each under its own panic guard
// and, where mark is given, its own phase in the cycle's timing. A job
// that omits its phase follows the market pass.
func (app *Application) runModuleJobs(ctx context.Context, phase module.JobPhase, mark func(string, time.Time)) {
	for _, m := range registeredModules {
		for _, job := range m.WorkerJobs {
			after := job.After
			if after == "" {
				after = module.AfterMarket
			}
			if after != phase || job.Start == nil {
				continue
			}
			runGuarded(job.Name, func() { job.Start(ctx, app) })
			if mark != nil {
				mark(job.Name, time.Now())
			}
		}
	}
}
