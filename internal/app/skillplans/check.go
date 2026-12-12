package skillplans

// Skill Check (Epic 1): judge the account's pilots against a skill
// template, an item's or ship's listed requirements, or one blueprint
// activity's requirements. The requirements are resolved once per
// request; every pilot is then judged from its stored snapshots:
// active levels decide readiness, trained levels catch skills that
// are trained but not active, and what is still to train is expanded
// through the training prerequisites of the not-yet-trained targets
// and timed against the recorded attributes at the Omega rate,
// starting now. No ESI is called here; a missing snapshot means
// unknown, and a missing attribute or skill-meta read leaves the gap
// untimed rather than invented.

import (
	"cmp"
	"slices"
	"time"

	"evesynapse/internal/skillplan"
)

// checkTarget is one requirement the check measures: a skill at its
// needed level.
type checkTarget struct {
	SkillID int64
	Level   int
}

// checkPilot is one pilot's stored state, assembled by the handler.
type checkPilot struct {
	CharacterID int64
	Name        string
	// Known is false when the pilot has no skills snapshot yet: the
	// verdict is then unknown, neither ready nor missing.
	Known bool
	// Active is each trained skill's active level; Trained its
	// trained level (trained > active: learned, not installed).
	Active  map[int64]int
	Trained map[int64]int
	// SP is the skill points in each skill, partial progress
	// included; they carry the remaining-SP estimate.
	SP         map[int64]int64
	AttrsKnown bool
	Attrs      skillplan.AttrSet
	// FetchedAt is the skills snapshot's stamp, shown as its age.
	FetchedAt time.Time
}

// checkState is a pilot's verdict kind.
type checkState string

const (
	checkReady    checkState = "ready"    // every target met at active level: 0 days
	checkTrain    checkState = "train"    // gaps with a training estimate
	checkUntimed  checkState = "untimed"  // gaps known, but no estimate (missing attributes or meta)
	checkInactive checkState = "inactive" // trained to the level but not active at it
	checkUnknown  checkState = "unknown"  // no skills snapshot yet
)

// checkGap is one skill the pilot does not meet at active level.
type checkGap struct {
	SkillID int64
	Level   int   // the level needed
	Have    int   // the pilot's active level
	SP      int64 // skill points still to train (0 when untimed)
	// Trained is true when the pilot has the level trained but not
	// active: there is nothing left to train, only to make active.
	Trained bool
}

// checkVerdict is one pilot's result.
type checkVerdict struct {
	Pilot   checkPilot
	State   checkState
	Gaps    []checkGap
	Seconds float64 // the training estimate, -1 when there is none
	// Queued is unused for now: the estimate deliberately starts
	// now, ignoring what waits in the live queue.
}

// checkRoster judges every pilot against the requirements and returns
// the rows in the page's order: ready pilots first (0 days), then
// timed pilots by unrounded duration, then the untimed/inactive/
// unknown rows, each bucket ordered by name and id.
func checkRoster(g skillplan.Graph, targets []checkTarget, pilots []checkPilot) []checkVerdict {
	out := make([]checkVerdict, 0, len(pilots))
	for _, p := range pilots {
		out = append(out, judgePilot(g, targets, p))
	}
	slices.SortStableFunc(out, func(a, b checkVerdict) int {
		ra, rb := stateRank(a.State), stateRank(b.State)
		if ra != rb {
			return cmp.Compare(ra, rb)
		}
		if ra == 1 { // timed pilots: unrounded duration first
			if c := cmp.Compare(a.Seconds, b.Seconds); c != 0 {
				return c
			}
		}
		if c := cmp.Compare(a.Pilot.Name, b.Pilot.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.Pilot.CharacterID, b.Pilot.CharacterID)
	})
	return out
}

// stateRank orders the buckets: ready, then timed, then everything
// without a duration.
func stateRank(s checkState) int {
	switch s {
	case checkReady:
		return 0
	case checkTrain:
		return 1
	default:
		return 2
	}
}

// judgePilot measures one pilot against the targets.
func judgePilot(g skillplan.Graph, targets []checkTarget, p checkPilot) checkVerdict {
	v := checkVerdict{Pilot: p, Seconds: -1}
	if !p.Known {
		v.State = checkUnknown
		return v
	}
	// Direct targets, at active level. Trained-but-not-active is its
	// own verdict: the skill cannot be used now and cannot be
	// retrained, so the pilot is neither ready nor timed.
	missingTrained := map[int64]int{} // to train: skill -> needed level
	for _, t := range targets {
		if p.Active[t.SkillID] >= t.Level {
			continue
		}
		if p.Trained[t.SkillID] >= t.Level {
			v.Gaps = append(v.Gaps, checkGap{SkillID: t.SkillID, Level: t.Level, Have: p.Active[t.SkillID], Trained: true})
			continue
		}
		if t.Level > missingTrained[t.SkillID] {
			missingTrained[t.SkillID] = t.Level
		}
	}
	// Expand training prerequisites only for the skills still to
	// train: someone who already meets a requirement does not need
	// its chain. Walk depth-first with a visited set; a graph loop
	// (which the SDE should not contain) ends the walk instead of
	// recursing forever.
	seen := map[int64]bool{}
	var walk func(id int64) bool
	walk = func(id int64) bool {
		if seen[id] {
			return true
		}
		seen[id] = true
		ok := true
		for _, r := range g.Requirements(id) {
			if p.Active[r.SkillID] >= r.Level {
				continue // already satisfied at active level
			}
			if p.Trained[r.SkillID] >= r.Level {
				// trained, just not active: a gap with nothing to train
				if !gapListed(v.Gaps, r.SkillID, r.Level) {
					v.Gaps = append(v.Gaps, checkGap{SkillID: r.SkillID, Level: r.Level, Have: p.Active[r.SkillID], Trained: true})
				}
				ok = false
				continue
			}
			if r.Level > missingTrained[r.SkillID] {
				missingTrained[r.SkillID] = r.Level
			}
			if !walk(r.SkillID) {
				ok = false
			}
		}
		seen[id] = false // allow re-walk from another path at a deeper level
		return ok
	}
	for _, t := range targets {
		if _, toTrain := missingTrained[t.SkillID]; toTrain {
			walk(t.SkillID)
		}
	}

	if len(missingTrained) == 0 {
		if len(v.Gaps) == 0 {
			v.State, v.Seconds = checkReady, 0
		} else {
			v.State = checkInactive // everything else is trained; it is only not active
		}
		sortGaps(v.Gaps)
		return v
	}

	// Time what is left: prerequisites before dependents, remaining
	// SP per skill at the recorded attributes (held constant).
	order, ordered := trainOrder(g, missingTrained)
	var total float64
	bySkill := map[int64]checkGap{}
	untimed := !ordered // a data loop cannot be ordered, so it cannot be timed
	for _, id := range order {
		level := missingTrained[id]
		meta, ok := g.Meta(id)
		if !ok {
			untimed = true
			bySkill[id] = checkGap{SkillID: id, Level: level, Have: p.Active[id]}
			continue
		}
		target := skillplan.SPForLevel(meta.Rank, level)
		left := target - p.SP[id]
		if left < 0 {
			left = 0
		}
		if !p.AttrsKnown {
			untimed = true
			bySkill[id] = checkGap{SkillID: id, Level: level, Have: p.Active[id]}
			continue
		}
		total += skillplan.TrainSeconds(meta, p.Attrs, left)
		bySkill[id] = checkGap{SkillID: id, Level: level, Have: p.Active[id], SP: left}
	}
	for _, id := range order {
		v.Gaps = append(v.Gaps, bySkill[id])
	}
	sortGaps(v.Gaps)
	if untimed {
		v.State = checkUntimed
		return v
	}
	v.State, v.Seconds = checkTrain, total
	return v
}

// gapListed reports whether the gap set already names this skill.
func gapListed(gaps []checkGap, skillID int64, level int) bool {
	for _, g := range gaps {
		if g.SkillID == skillID && g.Level >= level {
			return true
		}
	}
	return false
}

// sortGaps orders a pilot's gaps: the trained-not-active rows first
// (they change what the pilot must do, not how long it takes), then
// by skill name order is the page's job; here skill id keeps it
// deterministic.
func sortGaps(gaps []checkGap) {
	slices.SortStableFunc(gaps, func(a, b checkGap) int {
		if a.Trained != b.Trained {
			if a.Trained {
				return -1
			}
			return 1
		}
		if a.SP != b.SP {
			return cmp.Compare(b.SP, a.SP) // biggest gaps first
		}
		return cmp.Compare(a.SkillID, b.SkillID)
	})
}

// trainOrder topologically orders the skills still to train so every
// prerequisite is trained before the skill that needs it. A graph
// loop cannot be ordered: those skills are appended anyway and
// ordered is false, so the caller leaves the verdict untimed.
func trainOrder(g skillplan.Graph, need map[int64]int) (order []int64, ordered bool) {
	inSet := make(map[int64]bool, len(need))
	for id := range need {
		inSet[id] = true
	}
	indegree := make(map[int64]int, len(need))
	dependents := make(map[int64][]int64, len(need))
	for id := range need {
		for _, r := range g.Requirements(id) {
			if inSet[r.SkillID] && r.SkillID != id {
				indegree[id]++
				dependents[r.SkillID] = append(dependents[r.SkillID], id)
			}
		}
	}
	var ready []int64
	for id := range need {
		if indegree[id] == 0 {
			ready = append(ready, id)
		}
	}
	slices.Sort(ready)
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		order = append(order, id)
		for _, dep := range dependents[id] {
			indegree[dep]--
			if indegree[dep] == 0 {
				ready = append(ready, dep)
				slices.Sort(ready)
			}
		}
	}
	ordered = len(order) == len(need)
	if !ordered {
		placed := make(map[int64]bool, len(order))
		for _, id := range order {
			placed[id] = true
		}
		var rest []int64
		for id := range need {
			if !placed[id] {
				rest = append(rest, id)
			}
		}
		slices.Sort(rest)
		order = append(order, rest...)
	}
	return order, ordered
}
