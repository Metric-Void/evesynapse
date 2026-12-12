package skillplans

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"evesynapse/internal/skillplan"
)

// A small fixture chain: Space Probe (1) → Mechanics (2) → Spaceship
// Command (3, needs Mechanics 1) → Frigate (4, needs Spaceship Command
// 3) → Assault Frigate (5, needs Frigate 1 and Space Probe 1). Skill 6
// (Electronic Warfare) is required by 5 too and floats free otherwise.
type tmplFixtureGraph struct{}

var tmplFixtureReqs = map[int64][]skillplan.Requirement{
	2: {{SkillID: 1, Level: 1}},
	3: {{SkillID: 2, Level: 1}},
	4: {{SkillID: 3, Level: 3}},
	5: {{SkillID: 4, Level: 1}, {SkillID: 6, Level: 1}},
}

func (tmplFixtureGraph) Meta(skillID int64) (skillplan.SkillMeta, bool) {
	if skillID >= 1 && skillID <= 6 {
		// The intelligence/memory pair most training uses, so the
		// fixture trains at a real rate under the flat attribute set.
		return skillplan.SkillMeta{Rank: 1, Primary: skillplan.AttrIntelligence, Secondary: skillplan.AttrMemory}, true
	}
	return skillplan.SkillMeta{}, false
}

func (tmplFixtureGraph) Requirements(typeID int64) []skillplan.Requirement {
	return tmplFixtureReqs[typeID]
}

func ids(rows []tmplRow) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.SkillID
	}
	return out
}

func TestMergeTemplatePullsPrereqsInOrder(t *testing.T) {
	g := tmplFixtureGraph{}
	merged, added, err := mergeTemplate(g, nil, []tmplRow{{SkillID: 5, Level: 4}})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	// 5 needs 4 and 6; 4 needs 3 at 3; 3 needs 2; 2 needs 1.
	want := []int64{1, 2, 3, 4, 6, 5}
	if got := ids(merged); !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	// The prerequisite levels are the ones the dependents ask for;
	// only the seed carries its own level 4.
	levels := map[int64]int{}
	for _, r := range merged {
		levels[r.SkillID] = r.Level
	}
	if levels[3] != 3 || levels[5] != 4 || levels[1] != 1 {
		t.Errorf("levels = %v", levels)
	}
	if len(added) != 6 {
		t.Errorf("added = %v, want six skills", added)
	}
	if v := orderViolations(g, ids(merged)); v {
		t.Errorf("merged order %v violates a dependency", ids(merged))
	}
}

func TestMergeTemplateMergesLevelsToMax(t *testing.T) {
	g := tmplFixtureGraph{}
	order := []tmplRow{{SkillID: 1, Level: 2}, {SkillID: 2, Level: 3}}
	merged, added, err := mergeTemplate(g, order, []tmplRow{{SkillID: 2, Level: 4}})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if len(added) != 0 {
		t.Errorf("added = %v, want none", added)
	}
	if !slices.Equal(ids(merged), []int64{1, 2}) {
		t.Errorf("order = %v", ids(merged))
	}
	if merged[1].Level != 4 {
		t.Errorf("level of skill 2 = %d, want 4", merged[1].Level)
	}
	if merged[0].Level != 2 {
		t.Errorf("level of skill 1 = %d, want its own 2 (the graph only needs 1)", merged[0].Level)
	}
}

func TestMergeTemplateRepairsBrokenOrder(t *testing.T) {
	g := tmplFixtureGraph{}
	// An order that somehow got 4 before its prerequisites: the next
	// edit settles it, with the untouched rows keeping relative order.
	order := []tmplRow{{SkillID: 4, Level: 1}, {SkillID: 2, Level: 1}, {SkillID: 1, Level: 1}, {SkillID: 3, Level: 3}}
	merged, _, err := mergeTemplate(g, order, nil)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if v := orderViolations(g, ids(merged)); v {
		t.Errorf("repaired order %v still violates a dependency", ids(merged))
	}
}

func TestMergeTemplateRejectsBadLevels(t *testing.T) {
	g := tmplFixtureGraph{}
	if _, _, err := mergeTemplate(g, nil, []tmplRow{{SkillID: 1, Level: 6}}); err == nil {
		t.Error("level VI accepted")
	}
	if _, _, err := mergeTemplate(g, nil, []tmplRow{{SkillID: 99, Level: 1}}); err == nil {
		t.Error("unknown skill accepted")
	}
}

func TestRemovalBlockers(t *testing.T) {
	g := tmplFixtureGraph{}
	order := []tmplRow{{SkillID: 1, Level: 1}, {SkillID: 2, Level: 1}, {SkillID: 3, Level: 3}, {SkillID: 4, Level: 1}}
	blocked := removalBlockers(g, order, 2)
	if !slices.Equal(blocked, []int64{3}) {
		t.Errorf("blockers for 2 = %v, want [3]", blocked)
	}
	if b := removalBlockers(g, order, 4); len(b) != 0 {
		t.Errorf("blockers for 4 = %v, want none", b)
	}
}

func TestDropOrder(t *testing.T) {
	g := tmplFixtureGraph{}
	current := []int64{1, 2, 3, 6, 4, 5}

	// A legal single move: 6 sits earlier, nothing needs it early.
	placed, _, ok := dropOrder(g, current, []int64{6}, 1)
	if !ok || !slices.Equal(placed, []int64{1, 6, 2, 3, 4, 5}) {
		t.Errorf("legal move = %v ok=%v", placed, ok)
	}

	// A single move that splits a dependency is refused outright:
	// 5 cannot pass its prerequisite 4 upward…
	if _, why, ok := dropOrder(g, current, []int64{5}, 0); ok {
		t.Errorf("5 to the top accepted: %v", why)
	} else if why == "" {
		t.Error("refusal without a reason")
	}
	// …and 1 cannot be dragged below 2, which needs it.
	if _, _, ok := dropOrder(g, current, []int64{1}, 3); ok {
		t.Error("1 dragged below its dependent accepted")
	}

	// A dragged range lands where it can: dragging 6 and 4 to the top
	// keeps 6 first (nothing gates it) and parks 4 right after 3.
	placed, _, ok = dropOrder(g, current, []int64{6, 4}, 0)
	if !ok || !slices.Equal(placed, []int64{6, 1, 2, 3, 4, 5}) {
		t.Errorf("repaired range = %v ok=%v", placed, ok)
	}
	if v := orderViolations(g, placed); v {
		t.Errorf("repaired range %v violates a dependency", placed)
	}

	// A moved block that no longer matches the list is refused.
	if _, _, ok := dropOrder(g, current, []int64{7}, 1); ok {
		t.Error("unknown skill accepted")
	}
	if _, _, ok := dropOrder(g, current, []int64{2, 1}, 0); ok {
		t.Error("out-of-list-order move accepted")
	}
}

func TestParseImportText(t *testing.T) {
	entries, problems := parseImportText("Amarr Frigate 5\r\nSpace Probe I\r\ngunnery iv\r\n\r\n  Hull Upgrades 2 \r\n")
	if len(problems) != 0 {
		t.Fatalf("problems: %v", problems)
	}
	want := []importEntry{{1, "Amarr Frigate", 5}, {2, "Space Probe", 1}, {3, "gunnery", 4}, {5, "Hull Upgrades", 2}}
	if len(entries) != len(want) {
		t.Fatalf("entries = %v, want %v", entries, want)
	}
	for i, e := range entries {
		if e != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, e, want[i])
		}
	}

	// A line without a level names its line instead of guessing one.
	entries, problems = parseImportText("Amarr Frigate 5\nSpaceship Command\n")
	if len(entries) != 1 || len(problems) != 1 || !strings.Contains(problems[0], "line 2") {
		t.Errorf("entries=%v problems=%v", entries, problems)
	}
	// A level outside I–V is a problem, not a clamp.
	if _, problems = parseImportText("Gunnery 9"); len(problems) == 0 {
		t.Error("level 9 accepted")
	}
}

func TestExportTextFormats(t *testing.T) {
	rows := []tmplRow{{SkillID: 1, Level: 5}, {SkillID: 2, Level: 1}}
	nameOf := func(id int64) string {
		if id == 1 {
			return "Amarr Frigate"
		}
		return "Space Probe"
	}
	if got := exportText(rows, nameOf, exportDefault); got != "Amarr Frigate 5\nSpace Probe 1\n" {
		t.Errorf("default export = %q", got)
	}
	if got := exportText(rows, nameOf, exportEVEMon); got != "Amarr Frigate V\nSpace Probe I\n" {
		t.Errorf("evemon export = %q", got)
	}
}

func TestResolveImportNames(t *testing.T) {
	exact := func(lowers []string) map[string][]int64 {
		table := map[string][]int64{
			"amarr frigate":  {4},
			"space probe":    {1},
			"electronics":    {7, 8}, // two skills share the name
			"hull upgrades":  {2},
			"electronics li": {7},
		}
		out := map[string][]int64{}
		for _, l := range lowers {
			if ids, ok := table[l]; ok {
				out[l] = ids
			}
		}
		return out
	}
	entries, problems := parseImportText("Amarr Frigate 5\nElectronics 2\nSpaceship Command 3\nElectronics LI 1\n")
	if len(problems) != 0 {
		t.Fatalf("parse problems: %v", problems)
	}
	seeds, problems := resolveImportNames(exact, entries)
	if len(problems) != 2 {
		t.Fatalf("problems = %v, want the ambiguous and the unknown line", problems)
	}
	if !strings.Contains(problems[0], "line 2") || !strings.Contains(problems[1], "line 3") {
		t.Errorf("problems = %v", problems)
	}
	if len(seeds) != 2 || seeds[0].SkillID != 4 || seeds[1].SkillID != 7 {
		t.Errorf("seeds = %v", seeds)
	}
}

func TestImportRoundTrip(t *testing.T) {
	// The in-game export text (one line per skill, training order)
	// imports back into the same levels; a Condensed list (minus the
	// prerequisite rows) re-resolves them.
	g := tmplFixtureGraph{}
	saved := []tmplRow{{SkillID: 1, Level: 2}, {SkillID: 2, Level: 1}, {SkillID: 3, Level: 3}, {SkillID: 4, Level: 1}, {SkillID: 6, Level: 1}, {SkillID: 5, Level: 4}}
	names := map[int64]string{1: "Space Probe", 2: "Mechanics", 3: "Spaceship Command", 4: "Frigate", 5: "Assault Frigate", 6: "Electronic Warfare"}
	text := exportText(saved, func(id int64) string { return names[id] }, exportDefault)
	entries, problems := parseImportText(text)
	if len(problems) != 0 {
		t.Fatalf("problems: %v", problems)
	}
	seeds, problems := resolveImportNames(func(lowers []string) map[string][]int64 {
		out := map[string][]int64{}
		for id, name := range names {
			lower := strings.ToLower(name)
			for _, l := range lowers {
				if l == lower {
					out[lower] = []int64{id}
				}
			}
		}
		return out
	}, entries)
	if len(problems) != 0 {
		t.Fatalf("resolve problems: %v", problems)
	}
	merged, added, err := mergeTemplate(g, nil, seeds)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if len(added) != 6 {
		t.Errorf("added = %v", added)
	}
	got := map[int64]int{}
	for _, r := range merged {
		got[r.SkillID] = r.Level
	}
	if !maps.Equal(got, map[int64]int{1: 2, 2: 1, 3: 3, 4: 1, 5: 4, 6: 1}) {
		t.Errorf("levels after round trip = %v", got)
	}
	if v := orderViolations(g, ids(merged)); v {
		t.Errorf("round-tripped order violates a dependency: %v", ids(merged))
	}
}
