package skillplans

import (
	"testing"

	"evesynapse/internal/skillplan"
)

// judgePilot and checkRoster against the same fixture chain: the
// check measures active levels, catches trained-but-inactive, keeps
// unknown pilots unknown, times what is left at the recorded
// attributes, and orders ready → timed → untimed.

func fixtureTargets() []checkTarget {
	return []checkTarget{{SkillID: 5, Level: 2}}
}

func TestJudgePilotReady(t *testing.T) {
	p := checkPilot{
		CharacterID: 1, Name: "Ready Ron", Known: true,
		Active:     map[int64]int{1: 5, 2: 5, 3: 5, 4: 5, 5: 2, 6: 1},
		Trained:    map[int64]int{1: 5, 2: 5, 3: 5, 4: 5, 5: 2, 6: 1},
		SP:         map[int64]int64{},
		AttrsKnown: true, Attrs: skillplan.FlatAttrSet,
	}
	v := judgePilot(tmplFixtureGraph{}, fixtureTargets(), p)
	if v.State != checkReady || v.Seconds != 0 || len(v.Gaps) != 0 {
		t.Errorf("verdict = %+v, want ready with no gaps", v)
	}
}

func TestJudgePilotUnknown(t *testing.T) {
	v := judgePilot(tmplFixtureGraph{}, fixtureTargets(), checkPilot{
		CharacterID: 2, Name: "Fresh Fred",
		Active: map[int64]int{}, Trained: map[int64]int{}, SP: map[int64]int64{},
	})
	if v.State != checkUnknown || v.Seconds != -1 {
		t.Errorf("verdict = %+v, want unknown", v)
	}
}

func TestJudgePilotTrainedNotActive(t *testing.T) {
	// Everything trained, nothing installed: the pilot is neither
	// ready (the skill cannot be used) nor timed (there is nothing
	// left to train).
	p := checkPilot{
		CharacterID: 3, Name: "Remap Rae", Known: true,
		Active:  map[int64]int{5: 1},
		Trained: map[int64]int{1: 5, 2: 5, 3: 5, 4: 5, 5: 2, 6: 1},
		SP:      map[int64]int64{}, AttrsKnown: true, Attrs: skillplan.FlatAttrSet,
	}
	v := judgePilot(tmplFixtureGraph{}, fixtureTargets(), p)
	if v.State != checkInactive {
		t.Errorf("state = %s, want inactive (verdict %+v)", v.State, v)
	}
	if v.Seconds != -1 {
		t.Errorf("seconds = %v, want no estimate", v.Seconds)
	}
	if len(v.Gaps) == 0 {
		t.Error("the inactive gaps are not listed")
	}
}

func TestJudgePilotTimesTheChain(t *testing.T) {
	// A pilot at level 0 everywhere: the whole chain trains, and the
	// estimate is the sum of the remaining SP at the flat attributes.
	p := checkPilot{
		CharacterID: 4, Name: "Brand New Ned", Known: true,
		Active: map[int64]int{}, Trained: map[int64]int{}, SP: map[int64]int64{},
		AttrsKnown: true, Attrs: skillplan.FlatAttrSet,
	}
	v := judgePilot(tmplFixtureGraph{}, fixtureTargets(), p)
	if v.State != checkTrain {
		t.Fatalf("state = %s, want train", v.State)
	}
	var want float64
	for _, tc := range []struct {
		id    int64
		level int
	}{{1, 1}, {2, 1}, {3, 3}, {4, 1}, {5, 2}, {6, 1}} {
		meta, _ := tmplFixtureGraph{}.Meta(tc.id)
		left := skillplan.SPForLevel(meta.Rank, tc.level)
		want += skillplan.TrainSeconds(meta, skillplan.FlatAttrSet, left)
	}
	if v.Seconds <= 0 || absDelta(v.Seconds, want) > 1 {
		t.Errorf("seconds = %v, want %v", v.Seconds, want)
	}
	if len(v.Gaps) != 6 {
		t.Errorf("gaps = %d, want six", len(v.Gaps))
	}
}

func TestJudgePilotPartiallyTrainedShortensTime(t *testing.T) {
	// One skill already at its target SP: the estimate covers only
	// what is left, and a sub-day remainder stays sub-day (never
	// rounded to zero and never shown as ready).
	p := checkPilot{
		CharacterID: 5, Name: "Almost Ada", Known: true,
		Active:     map[int64]int{},
		Trained:    map[int64]int{},
		SP:         map[int64]int64{1: 999999, 2: 999999, 3: 999999, 4: 999999, 6: 999999, 5: skillplan.SPForLevel(1, 1)},
		AttrsKnown: true, Attrs: skillplan.FlatAttrSet,
	}
	v := judgePilot(tmplFixtureGraph{}, fixtureTargets(), p)
	if v.State != checkTrain {
		t.Fatalf("state = %s, want train", v.State)
	}
	// Skill 5 is one level short with everything else covered: half
	// an hour's worth at most, still > 0 — a positive estimate is
	// never rounded down to ready.
	if v.Seconds <= 0 || v.Seconds > 3600 {
		t.Errorf("seconds = %v, want a sub-hour remainder", v.Seconds)
	}
}

func TestJudgePilotUntimedWithoutAttributes(t *testing.T) {
	p := checkPilot{
		CharacterID: 6, Name: "No Attrs Nia", Known: true,
		Active: map[int64]int{}, Trained: map[int64]int{}, SP: map[int64]int64{},
		AttrsKnown: false,
	}
	v := judgePilot(tmplFixtureGraph{}, fixtureTargets(), p)
	if v.State != checkUntimed || v.Seconds != -1 {
		t.Errorf("verdict = %+v, want untimed", v)
	}
	if len(v.Gaps) == 0 {
		t.Error("the gaps are still listed, estimate or not")
	}
}

func TestCheckRosterOrders(t *testing.T) {
	ready := checkPilot{CharacterID: 1, Name: "Ready Ron", Known: true,
		Active: map[int64]int{1: 5, 2: 5, 3: 5, 4: 5, 5: 2, 6: 1}, Trained: map[int64]int{}, SP: map[int64]int64{}, AttrsKnown: true, Attrs: skillplan.FlatAttrSet}
	almost := checkPilot{CharacterID: 2, Name: "Almost Ada", Known: true,
		Active: map[int64]int{1: 5, 2: 5, 3: 5, 4: 5, 6: 1}, Trained: map[int64]int{},
		SP:         map[int64]int64{5: skillplan.SPForLevel(1, 2) - 3000},
		AttrsKnown: true, Attrs: skillplan.FlatAttrSet}
	fresh := checkPilot{CharacterID: 3, Name: "Brand New Ned", Known: true,
		Active: map[int64]int{}, Trained: map[int64]int{}, SP: map[int64]int64{}, AttrsKnown: true, Attrs: skillplan.FlatAttrSet}
	unknown := checkPilot{CharacterID: 4, Name: "Zoe Unknown"}
	inactive := checkPilot{CharacterID: 5, Name: "Aaron Inactive", Known: true,
		Active: map[int64]int{}, Trained: map[int64]int{1: 5, 2: 5, 3: 5, 4: 5, 5: 2, 6: 1}, SP: map[int64]int64{}, AttrsKnown: true, Attrs: skillplan.FlatAttrSet}
	untimed := checkPilot{CharacterID: 6, Name: "Bella Untimed", Known: true,
		Active: map[int64]int{}, Trained: map[int64]int{}, SP: map[int64]int64{}, AttrsKnown: false}

	rows := checkRoster(tmplFixtureGraph{}, fixtureTargets(), []checkPilot{untimed, inactive, unknown, fresh, almost, ready})
	var got []int64
	for _, v := range rows {
		got = append(got, v.Pilot.CharacterID)
	}
	// ready, then timed shortest first (almost before fresh), then
	// the untimed bucket by name (Aaron, Bella, Zoe).
	want := []int64{1, 2, 3, 5, 6, 4}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	// The untimed bucket never carries a duration.
	for _, v := range rows[3:] {
		if v.Seconds != -1 {
			t.Errorf("pilot %d has %.0fs in the untimed bucket", v.Pilot.CharacterID, v.Seconds)
		}
	}
}

func absDelta(a, b float64) float64 {
	if a > b {
		return a - b
	}
	return b - a
}
