package app

import (
	"fmt"
	"runtime/metrics"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// How long the worker's cycle takes, and how far behind it is. Kept so
// that its limits can be seen coming on the Sync page instead of being
// met: a cycle that takes longer and longer, a fetch allowance that is
// used up every time, characters put off to the next cycle, data that
// is further and further past its cache window when its turn comes.
//
// Nothing here changes what the worker does. It only measures.
// ---------------------------------------------------------------------------

// workerRecentCycles is how many finished cycles are kept for the
// "lately" line: about an hour of them at one a minute.
const workerRecentCycles = 60

// phaseTiming is how long one part of a cycle took.
type phaseTiming struct {
	Name string
	Took time.Duration
}

// workerTiming is the measurements of one finished cycle.
type workerTiming struct {
	At         time.Time
	Took       time.Duration
	Characters int // characters eligible for syncing
	// How many of them are in each tier (worker_tiers.go).
	Active, Watched, Recent, Dormant, Asleep int
	Fetches                                  int // of the character pass's allowance
	Budget                                   int // that allowance
	Deferred                                 int // characters put off to the next cycle
	// Overdue is how far past its cache window the stalest data of
	// an active account was when the cycle began: what somebody with
	// the site open was looking at. NeverFetched: some active
	// character had data that had never been fetched at all.
	Overdue      time.Duration
	NeverFetched bool
	// RateHeld is how many characters were left alone because ESI
	// rate-limited them, and Budgets the rate-limit budgets ESI
	// reported during the cycle, one per group of routes, the tightest
	// first (empty when it reported none).
	RateHeld int
	Budgets  []esi.RateHeadroom
	Phases   []phaseTiming
	// CharacterBreakdown is the character pass by part, summed across
	// its lanes (characterPassTimes.summary), for the overrun log.
	CharacterBreakdown string
}

// phaseClock times the parts of a cycle, one after another.
type phaseClock struct {
	start, last time.Time
	phases      []phaseTiming
}

func newPhaseClock(now time.Time) *phaseClock { return &phaseClock{start: now, last: now} }

// mark closes the part that has just finished.
func (c *phaseClock) mark(name string, now time.Time) {
	c.phases = append(c.phases, phaseTiming{Name: name, Took: now.Sub(c.last)})
	c.last = now
}

// used reports how much of a fetch allowance of size was spent.
func (b *fetchBudget) used(size int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return size - b.left
}

// recordWorkerTiming stores a finished cycle's measurements and adds
// it to the recent ones. A cycle that outran the worker's one-minute
// tick is said in the log, since the next one starts late because of
// it.
func (app *Application) recordWorkerTiming(t workerTiming) {
	app.updateWorkerStatus(func(s *workerStatus) {
		s.Timing = t
		s.Recent = append(s.Recent, t)
		if len(s.Recent) > workerRecentCycles {
			s.Recent = append([]workerTiming(nil), s.Recent[len(s.Recent)-workerRecentCycles:]...)
		}
	})
	if t.Took > time.Minute {
		logWorkerOverrun(t)
	}
}

// shortDuration writes a duration the way the Sync page shows it:
// "0.4s", "12s", "3m 20s", "2h 5m".
func shortDuration(d time.Duration) string {
	switch {
	case d < 0:
		d = 0
		fallthrough
	case d < 10*time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

// workerTimingView is the Sync page's account of the worker's pace.
// statRow is one figure on the Sync page: what it is, and its value.
type statRow struct{ Label, Value string }

// budgetRow is one of ESI's rate-limit groups as last seen.
type budgetRow struct {
	Group string
	Left  int
	Limit string // "150/15m"; "" when ESI did not say
}

type workerTimingView struct {
	Last    string   // the last cycle, in a line
	Phases  []string // where its time went, longest first
	Budgets []string // ESI's rate-limit budgets seen, the tightest first
	Lately  string   // the recent cycles, in a line; "" with fewer than two

	// The same figures a row each, which is how the Sync page lays
	// them out; the lines above are what the log and the tests read.
	// The phase split and the recent-cycle averages are not rows
	// here: the Admin analytics page carries both, and this page
	// does not restate them.
	LastRows   []statRow
	BudgetRows []budgetRow
	// Behind: the worker is not keeping up, and why, in words.
	Behind string
}

// workerTimingViewFor turns the stored measurements into the page's
// lines. Empty before the first cycle has finished.
func workerTimingViewFor(s workerStatus) *workerTimingView {
	t := s.Timing
	if t.At.IsZero() {
		return nil
	}
	v := &workerTimingView{}
	tiers := fmt.Sprintf("%d active, %d watched, %d recent, %d dormant", t.Active, t.Watched, t.Recent, t.Dormant)
	if t.Asleep > 0 {
		tiers += fmt.Sprintf(", %d asleep", t.Asleep)
	}
	parts := []string{
		"took " + shortDuration(t.Took),
		humanize.Plural(t.Characters, "character") + " (" + tiers + ")",
		fmt.Sprintf("%d of %d fetches", t.Fetches, t.Budget),
	}
	if t.Deferred > 0 {
		parts = append(parts, fmt.Sprintf("%d put off to the next cycle", t.Deferred))
	}
	if t.RateHeld > 0 {
		parts = append(parts, humanize.Plural(t.RateHeld, "character")+" left alone at ESI's request (rate limit)")
	}
	switch {
	case t.NeverFetched:
		parts = append(parts, "some data not fetched yet")
	case t.Overdue > 0:
		parts = append(parts, "stalest active data "+shortDuration(t.Overdue)+" past its refresh time")
	}
	v.Last = strings.Join(parts, " · ")
	v.LastRows = []statRow{
		{"Took", shortDuration(t.Took)},
		{"Characters", strconv.Itoa(t.Characters) + ": " + tiers},
		{"Fetches", fmt.Sprintf("%d of %d allowed", t.Fetches, t.Budget)},
	}
	if t.Deferred > 0 {
		v.LastRows = append(v.LastRows, statRow{"Put off to the next cycle", humanize.Plural(t.Deferred, "character")})
	}
	if t.RateHeld > 0 {
		v.LastRows = append(v.LastRows, statRow{"Left alone at ESI's request", humanize.Plural(t.RateHeld, "character") + " (rate limit)"})
	}
	switch {
	case t.NeverFetched:
		v.LastRows = append(v.LastRows, statRow{"Stalest active data", "some not fetched yet"})
	case t.Overdue > 0:
		v.LastRows = append(v.LastRows, statRow{"Stalest active data", shortDuration(t.Overdue) + " past its refresh time"})
	}

	// ESI's budgets, the tightest first: which groups of routes are
	// nearest their limit, which is where to ease off next.
	for i, b := range t.Budgets {
		if i == 8 {
			break
		}
		line := fmt.Sprintf("%s %d left", b.Group, b.Remaining)
		if b.Limit != "" {
			line += " of " + b.Limit
		}
		v.Budgets = append(v.Budgets, line)
		v.BudgetRows = append(v.BudgetRows, budgetRow{Group: b.Group, Left: b.Remaining, Limit: b.Limit})
	}

	phases := append([]phaseTiming(nil), t.Phases...)
	for i := 1; i < len(phases); i++ {
		for j := i; j > 0 && phases[j].Took > phases[j-1].Took; j-- {
			phases[j], phases[j-1] = phases[j-1], phases[j]
		}
	}
	for _, p := range phases {
		if p.Took >= 50*time.Millisecond {
			v.Phases = append(v.Phases, p.Name+" "+shortDuration(p.Took))
		}
	}

	if n := len(s.Recent); n >= 2 {
		var total, longest, worst time.Duration
		spent, deferred := 0, 0
		fetches, most := 0, 0
		var active, watched, recent, dormant, asleep int
		for _, r := range s.Recent {
			total += r.Took
			fetches += r.Fetches
			if r.Fetches > most {
				most = r.Fetches
			}
			active, watched, recent, dormant, asleep = active+r.Active, watched+r.Watched, recent+r.Recent, dormant+r.Dormant, asleep+r.Asleep
			if r.Took > longest {
				longest = r.Took
			}
			if r.Overdue > worst {
				worst = r.Overdue
			}
			if r.Fetches >= r.Budget && r.Budget > 0 {
				spent++
			}
			if r.Deferred > 0 {
				deferred++
			}
		}
		lately := []string{
			fmt.Sprintf("last %d cycles: average %s, longest %s", n, shortDuration(total/time.Duration(n)), shortDuration(longest)),
		}
		// What the characters cost: the fetches a cycle makes, beside how
		// many characters were in each tier while it made them. One cycle
		// says little (a tier's characters come due in bursts); an hour's
		// average is what to size the allowance by.
		mean := func(sum int) string { return strconv.FormatFloat(float64(sum)/float64(n), 'f', 1, 64) }
		lately = append(lately, fmt.Sprintf("fetches: average %s a cycle, most %d", mean(fetches), most))
		mix := fmt.Sprintf("characters on average: %s active, %s watched, %s recent, %s dormant", mean(active), mean(watched), mean(recent), mean(dormant))
		if asleep > 0 {
			mix += ", " + mean(asleep) + " asleep"
		}
		lately = append(lately, mix)
		if spent > 0 {
			lately = append(lately, fmt.Sprintf("allowance used up in %d", spent))
		}
		if deferred > 0 {
			lately = append(lately, fmt.Sprintf("characters put off in %d", deferred))
		}
		if worst > 0 {
			lately = append(lately, "stalest data up to "+shortDuration(worst)+" late")
		}
		v.Lately = strings.Join(lately, " · ")

		// Not keeping up: most recent cycles ran out of allowance or
		// put characters off. One such cycle is a busy minute; most
		// of an hour of them is the limit.
		switch {
		case deferred*2 > n:
			v.Behind = fmt.Sprintf("The worker is not keeping up: it put characters off in %d of the last %d cycles. Data is refreshed later than its cache window allows.", deferred, n)
		case longest > time.Minute:
			v.Behind = "A cycle took longer than the minute between cycles, so the next one started late."
		}
	}
	return v
}

// logWorkerOverrun says in the log that a cycle outran the tick.
func logWorkerOverrun(t workerTiming) {
	var parts []string
	for _, p := range t.Phases {
		if p.Took >= time.Second {
			parts = append(parts, p.Name+" "+shortDuration(p.Took))
		}
	}
	logging.Warnf("worker: the cycle took %s, longer than the minute between cycles (%s)", shortDuration(t.Took), strings.Join(parts, ", "))
	if t.CharacterBreakdown != "" {
		logging.Warnf("worker: characters breakdown: %s", t.CharacterBreakdown)
	}
}

// characterPassTimes sums how long the character pass spent in each of
// its parts, across all its lanes, and how long the slowest character
// took. The lanes run side by side, so the parts add up to more than
// the phase's own time. Kept for the overrun log only.
type characterPassTimes struct {
	took      map[string]time.Duration
	slowest   time.Duration
	slowestID int64
}

func (t *characterPassTimes) add(name string, d time.Duration) {
	if t.took == nil {
		t.took = map[string]time.Duration{}
	}
	t.took[name] += d
}

// character notes one character's whole refresh.
func (t *characterPassTimes) character(id int64, d time.Duration) {
	if d > t.slowest {
		t.slowest, t.slowestID = d, id
	}
}

func (t *characterPassTimes) merge(o characterPassTimes) {
	for name, d := range o.took {
		t.add(name, d)
	}
	t.character(o.slowestID, o.slowest)
}

// summary writes the parts longest first, leaving out those under a
// tenth of a second: "core 20s, ledger 12s, slowest 9.1s (character
// 90000001)". Empty when no character was refreshed.
func (t characterPassTimes) summary() string {
	if len(t.took) == 0 {
		return ""
	}
	names := make([]string, 0, len(t.took))
	for name, d := range t.took {
		if d >= 100*time.Millisecond {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		if t.took[names[i]] != t.took[names[j]] {
			return t.took[names[i]] > t.took[names[j]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, 0, len(names)+1)
	for _, name := range names {
		parts = append(parts, name+" "+shortDuration(t.took[name]))
	}
	parts = append(parts, fmt.Sprintf("slowest %s (character %d)", shortDuration(t.slowest), t.slowestID))
	return strings.Join(parts, ", ")
}

// runtimeSample is the Go runtime's own figures at one moment. The
// worker logs them every ten minutes so a slow cycle can be told apart
// as load (GC share, goroutines) or as drift over uptime (heap and
// live objects that only grow).
type runtimeSample struct {
	heap, total, objects, goroutines, gcCycles uint64
	gcCPU, allCPU                              float64 // seconds
}

var runtimeSampleNames = [...]string{
	"/memory/classes/heap/objects:bytes",
	"/memory/classes/total:bytes",
	"/gc/heap/objects:objects",
	"/sched/goroutines:goroutines",
	"/gc/cycles/total:gc-cycles",
	"/cpu/classes/gc/total:cpu-seconds",
	"/cpu/classes/total:cpu-seconds",
}

func readRuntimeSample() runtimeSample {
	var samples [len(runtimeSampleNames)]metrics.Sample
	for i, name := range runtimeSampleNames {
		samples[i].Name = name
	}
	metrics.Read(samples[:])
	u := func(i int) uint64 {
		if samples[i].Value.Kind() == metrics.KindUint64 {
			return samples[i].Value.Uint64()
		}
		return 0
	}
	f := func(i int) float64 {
		if samples[i].Value.Kind() == metrics.KindFloat64 {
			return samples[i].Value.Float64()
		}
		return 0
	}
	return runtimeSample{heap: u(0), total: u(1), objects: u(2), goroutines: u(3), gcCycles: u(4), gcCPU: f(5), allCPU: f(6)}
}

// since writes the sample against an earlier one: "heap 1840 MB of
// 2310 MB, 9120000 live objects, 412 goroutines, 31 GC cycles, GC 4.2%
// of CPU". The GC share is of all the CPU the process could have used
// since the earlier sample (the runtime's own estimate).
func (s runtimeSample) since(prev runtimeSample) string {
	share := 0.0
	if all := s.allCPU - prev.allCPU; all > 0 {
		share = (s.gcCPU - prev.gcCPU) / all * 100
	}
	const mb = 1 << 20
	return fmt.Sprintf("heap %d MB of %d MB, %d live objects, %d goroutines, %d GC cycles, GC %.1f%% of CPU",
		s.heap/mb, s.total/mb, s.objects, s.goroutines, s.gcCycles-prev.gcCycles, share)
}
