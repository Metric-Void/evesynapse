package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/esi"
)

func TestShortDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:                   "0.0s",
		400 * time.Millisecond:         "0.4s",
		9900 * time.Millisecond:        "9.9s",
		12 * time.Second:               "12s",
		3*time.Minute + 20*time.Second: "3m 20s",
		2*time.Hour + 5*time.Minute:    "2h 5m",
	} {
		if got := shortDuration(d); got != want {
			t.Errorf("shortDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestPhaseClock(t *testing.T) {
	start := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	c := newPhaseClock(start)
	c.mark("ordering", start.Add(200*time.Millisecond))
	c.mark("characters", start.Add(5*time.Second))
	if len(c.phases) != 2 || c.phases[0].Took != 200*time.Millisecond || c.phases[1].Took != 4800*time.Millisecond {
		t.Fatalf("phases %+v", c.phases)
	}
}

// TestWorkerTimingView: the Sync page's lines say what the last cycle
// did and where its time went, sum up the recent ones, and say so
// plainly when the worker is not keeping up.
func TestWorkerTimingView(t *testing.T) {
	if workerTimingViewFor(workerStatus{}) != nil {
		t.Fatal("something is shown before any cycle has finished")
	}
	at := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	easy := workerTiming{
		At: at, Took: 3200 * time.Millisecond, Characters: 14, Active: 1, Watched: 2, Recent: 5, Dormant: 6, Fetches: 37, Budget: 120, Overdue: 2 * time.Minute,
		Phases: []phaseTiming{{"ordering", 10 * time.Millisecond}, {"characters", 2500 * time.Millisecond}, {"notifications", 600 * time.Millisecond}},
	}
	v := workerTimingViewFor(workerStatus{Timing: easy, Recent: []workerTiming{easy}})
	if want := "took 3.2s · 14 characters (1 active, 2 watched, 5 recent, 6 dormant) · 37 of 120 fetches · stalest active data 2m 0s past its refresh time"; v.Last != want {
		t.Errorf("last cycle: %q, want %q", v.Last, want)
	}
	// Longest first; a part too short to matter is left out.
	if got := strings.Join(v.Phases, ", "); got != "characters 2.5s, notifications 0.6s" {
		t.Errorf("phases: %q", got)
	}
	if v.Lately != "" || v.Behind != "" {
		t.Errorf("one cycle is not a trend: lately %q, behind %q", v.Lately, v.Behind)
	}

	// An hour of full allowances and characters put off.
	busy := workerTiming{At: at, Took: 48 * time.Second, Characters: 900, Fetches: 120, Budget: 120, Deferred: 700, Overdue: 3 * time.Hour}
	recent := []workerTiming{easy}
	for i := 0; i < 9; i++ {
		recent = append(recent, busy)
	}
	v = workerTimingViewFor(workerStatus{Timing: busy, Recent: recent})
	for _, want := range []string{"900 characters", "120 of 120 fetches", "700 put off to the next cycle", "3h 0m past its refresh time"} {
		if !strings.Contains(v.Last, want) {
			t.Errorf("last cycle %q is missing %q", v.Last, want)
		}
	}
	// (One cycle of 37 fetches with 1, 2, 5 and 6 characters in the
	// tiers, and nine of 120 with none counted.)
	for _, want := range []string{"last 10 cycles", "longest 48s", "allowance used up in 9", "characters put off in 9", "up to 3h 0m late",
		"fetches: average 111.7 a cycle, most 120", "characters on average: 0.1 active, 0.2 watched, 0.5 recent, 0.6 dormant"} {
		if !strings.Contains(v.Lately, want) {
			t.Errorf("lately %q is missing %q", v.Lately, want)
		}
	}
	if !strings.Contains(v.Behind, "not keeping up") || !strings.Contains(v.Behind, "9 of the last 10") {
		t.Errorf("behind: %q", v.Behind)
	}
	if strings.Contains(v.Lately, "asleep") {
		t.Errorf("lately mentions asleep with none: %q", v.Lately)
	}
	sleepy := easy
	sleepy.Asleep = 3
	if v = workerTimingViewFor(workerStatus{Timing: sleepy, Recent: []workerTiming{sleepy, easy}}); !strings.Contains(v.Lately, "6.0 dormant, 1.5 asleep") {
		t.Errorf("lately with asleep characters: %q", v.Lately)
	}

	// A cycle that outran the minute, without putting anyone off.
	slow := workerTiming{At: at, Took: 95 * time.Second, Characters: 14, Fetches: 30, Budget: 120}
	v = workerTimingViewFor(workerStatus{Timing: slow, Recent: []workerTiming{easy, slow}})
	if !strings.Contains(v.Behind, "longer than the minute") {
		t.Errorf("a cycle over a minute: behind %q", v.Behind)
	}
	// ESI's budgets are listed, tightest first as given.
	budgeted := easy
	budgeted.Budgets = []esi.RateHeadroom{{Group: "char-notification", Remaining: 6, Limit: "30/15m"}, {Group: "char-wallet", Remaining: 90, Limit: "150/15m"}}
	if v = workerTimingViewFor(workerStatus{Timing: budgeted}); strings.Join(v.Budgets, "; ") != "char-notification 6 left of 30/15m; char-wallet 90 left of 150/15m" {
		t.Errorf("budgets: %q", v.Budgets)
	}
	// Data never fetched is said as that, not as a lateness.
	fresh := workerTiming{At: at, Took: time.Second, Characters: 1, Budget: 120, NeverFetched: true}
	if v = workerTimingViewFor(workerStatus{Timing: fresh}); !strings.Contains(v.Last, "some data not fetched yet") {
		t.Errorf("never fetched: %q", v.Last)
	}
}

// TestWorkerCycleIsTimed: a real cycle records its measurements, keeps
// only the recent ones, and the Sync page shows them.
func TestWorkerCycleIsTimed(t *testing.T) {
	f := newNotifyFixture(t)
	f.app.cfg.adminCharIDs = map[int64]bool{f.ch.CharacterID: true}
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)

	_, body := getPage(t, f.app, cookie, "/admin/sync/")
	if strings.Contains(body, "<h3>Last cycle</h3>") {
		t.Fatal("the Sync page shows a cycle before one has run")
	}

	f.app.refreshCycle(f.ctx)
	timing := f.app.snapshotWorkerStatus().Timing
	if timing.At.IsZero() || timing.Took <= 0 || timing.Characters != 1 || timing.Budget != maxFetchesPerCycle || !timing.NeverFetched {
		t.Fatalf("recorded %+v; want one character whose data had never been fetched", timing)
	}
	var names []string
	for _, p := range timing.Phases {
		names = append(names, p.Name)
	}
	// The cycle's own phases, with the ones modules add where they run.
	want := []string{"ordering", "guide and indices", "true values", "places and sov", "characters"}
	if moduleCompiledIn("swarm") {
		want = append(want, "swarm fetch")
	}
	want = append(want, "market data", "abyssal scoring", "blueprint medians", "contract appraisal", "public records")
	if moduleCompiledIn("doctrines") {
		want = append(want, "doctrine fit search")
	}
	if moduleCompiledIn("swarm") {
		want = append(want, "swarm")
	}
	want = append(want, "foresight", "names", "battle reports", "fleet reports", "corp pulse", "notifications")
	if moduleCompiledIn("discord") {
		want = append(want, "discord announce ops", "discord role sync", "discord kick pass")
	}
	if got := strings.Join(names, ","); got != strings.Join(want, ",") {
		t.Fatalf("phases %q, want %q", got, strings.Join(want, ","))
	}
	if timing.Fetches < 0 || timing.Fetches > maxFetchesPerCycle {
		t.Fatalf("%d fetches counted against an allowance of %d", timing.Fetches, maxFetchesPerCycle)
	}
	_, body = getPage(t, f.app, cookie, "/admin/sync/")
	mustContain(t, "/sync/ after a cycle", body, "<h3>Last cycle</h3>", "<tr><td>Took</td><td>", "<tr><td>Characters</td><td>1: 1 active, 0 watched, 0 recent, 0 dormant</td></tr>", fmt.Sprintf(" of %d allowed</td>", maxFetchesPerCycle))

	// Only the recent cycles are kept.
	for i := 0; i < workerRecentCycles+5; i++ {
		f.app.recordWorkerTiming(workerTiming{At: time.Now(), Took: time.Second, Budget: 120})
	}
	if n := len(f.app.snapshotWorkerStatus().Recent); n != workerRecentCycles {
		t.Fatalf("%d cycles kept, want %d", n, workerRecentCycles)
	}
}
