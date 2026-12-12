package skillplans

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"evesynapse/internal/skillplan"
)

// A small fixture chain: Space Probe (1) → Mechanics (2) → Spaceship
// Command (3, needs Mechanics 1 at its level 1) → Frigate (4, needs
// Spaceship Command 3 at its level 1) → Assault Frigate (5, needs
// Frigate 1 and Space Probe 1 at its level 1). Skill 6 (Electronic
// Warfare) is required by 5 too and floats free otherwise. Edges sit
// on level 1 exactly as EVE draws them; levels themselves chain.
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

// rowLabels renders a row list as "skill:level" strings, the shape
// assertions below read best in.
func rowLabels(rows []tmplRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = fmt.Sprintf("%d:%d", r.SkillID, r.Level)
	}
	return out
}

func labels(s []string) string { return "[" + strings.Join(s, " ") + "]" }

func TestMergeTemplateSpellsOutLevelsAndPrereqs(t *testing.T) {
	g := tmplFixtureGraph{}
	merged, added, err := mergeTemplate(g, nil, []tmplRow{{SkillID: 5, Level: 4}})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	// 5 trains I to IV; 5 at I needs 4 at I and 6 at I; 4 at I needs
	// 3 at III (so 3 spells out I, II, III); 3 at I needs 2 at I; 2
	// at I needs 1 at I.
	want := []string{"1:1", "2:1", "3:1", "3:2", "3:3", "4:1", "6:1", "5:1", "5:2", "5:3", "5:4"}
	if got := rowLabels(merged); !slices.Equal(got, want) {
		t.Errorf("order = %s, want %s", labels(got), labels(want))
	}
	if len(added) != len(want) {
		t.Errorf("added = %d rows, want %d", len(added), len(want))
	}
	if v := orderViolations(g, rowKeys(merged)); v {
		t.Errorf("merged order %v violates a dependency", rowKeys(merged))
	}
}

func TestMergeTemplateKeepsInterleavedOrder(t *testing.T) {
	// The in-game planner interleaves levels the way a training queue
	// runs them; a legal list is stored exactly as written. Skills 1
	// and 6 are prerequisite-free, so any interleaving of their
	// levels is legal.
	g := tmplFixtureGraph{}
	seeds := []tmplRow{
		{SkillID: 1, Level: 1}, {SkillID: 6, Level: 1},
		{SkillID: 1, Level: 2}, {SkillID: 6, Level: 2},
	}
	merged, added, err := mergeTemplate(g, nil, seeds)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	want := []string{"1:1", "6:1", "1:2", "6:2"}
	if got := rowLabels(merged); !slices.Equal(got, want) {
		t.Errorf("order = %s, want it kept as written %s", labels(got), labels(want))
	}
	if len(added) != len(want) {
		t.Errorf("added = %d rows, want %d", len(added), len(want))
	}
	// The existing rows are already there: re-adding the top level of
	// each adds nothing and moves nothing.
	again, addedAgain, err := mergeTemplate(g, merged, []tmplRow{{SkillID: 1, Level: 2}, {SkillID: 6, Level: 2}})
	if err != nil {
		t.Fatalf("re-merge: %v", err)
	}
	if len(addedAgain) != 0 {
		t.Errorf("re-merge added %d rows, want none", addedAgain)
	}
	if got := rowLabels(again); !slices.Equal(got, want) {
		t.Errorf("re-merge order = %s, want %s", labels(got), labels(want))
	}
}

func TestMergeTemplateExtendsChains(t *testing.T) {
	g := tmplFixtureGraph{}
	// Two levels trained, the edit asks for IV: the missing level
	// lands directly before the row that needs it, and the unrelated
	// row in between stays where it is.
	order := []tmplRow{{SkillID: 1, Level: 1}, {SkillID: 1, Level: 2}, {SkillID: 2, Level: 1}}
	merged, added, err := mergeTemplate(g, order, []tmplRow{{SkillID: 1, Level: 4}})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	want := []string{"1:1", "1:2", "2:1", "1:3", "1:4"}
	if got := rowLabels(merged); !slices.Equal(got, want) {
		t.Errorf("order = %s, want %s", labels(got), labels(want))
	}
	if len(added) != 2 {
		t.Errorf("added = %d rows, want two (levels III and IV)", len(added))
	}
}

func TestMergeTemplateCompletesLegacyRows(t *testing.T) {
	// Data from the one-row-per-skill era: skill 2 at III with the
	// levels below it implicit. The next edit spells the chain out.
	g := tmplFixtureGraph{}
	order := []tmplRow{{SkillID: 2, Level: 3}}
	merged, _, err := mergeTemplate(g, order, nil)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	want := []string{"1:1", "2:1", "2:2", "2:3"}
	if got := rowLabels(merged); !slices.Equal(got, want) {
		t.Errorf("order = %s, want %s", labels(got), labels(want))
	}
}

func TestMergeTemplateRepairsBrokenOrder(t *testing.T) {
	g := tmplFixtureGraph{}
	// An order that somehow got 4 before the levels it needs: the
	// next edit settles it, with the untouched rows keeping relative
	// order.
	order := []tmplRow{{SkillID: 4, Level: 1}, {SkillID: 2, Level: 1}, {SkillID: 1, Level: 1}, {SkillID: 3, Level: 3}}
	merged, _, err := mergeTemplate(g, order, nil)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if v := orderViolations(g, rowKeys(merged)); v {
		t.Errorf("repaired order %v still violates a dependency", rowLabels(merged))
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
	order := []tmplRow{{1, 1}, {2, 1}, {3, 1}, {3, 2}, {3, 3}, {4, 1}}
	label := func(rows []tmplRow) []string { return rowLabels(rows) }

	// The level chain: 3 at II cannot leave while 3 at III stands on
	// it — and Frigate I asks for skill 3 at III, above the victim,
	// so it names itself too.
	if got := label(removalBlockers(g, order, tmplRow{3, 2})); !slices.Equal(got, []string{"3:3", "4:1"}) {
		t.Errorf("blockers for 3:2 = %s, want [3:3 4:1]", labels(got))
	}
	// A level-1 prerequisite: 2 at I is what 3 at I trains after.
	if got := label(removalBlockers(g, order, tmplRow{2, 1})); !slices.Equal(got, []string{"3:1"}) {
		t.Errorf("blockers for 2:1 = %s, want [3:1]", labels(got))
	}
	// The bottom of the chain: 1 at I feeds 2 at I.
	if got := label(removalBlockers(g, order, tmplRow{1, 1})); !slices.Equal(got, []string{"2:1"}) {
		t.Errorf("blockers for 1:1 = %s, want [2:1]", labels(got))
	}
	// The exact edge level: 4 at I needs 3 at III.
	if got := label(removalBlockers(g, order, tmplRow{3, 3})); !slices.Equal(got, []string{"4:1"}) {
		t.Errorf("blockers for 3:3 = %s, want [4:1]", labels(got))
	}
	// The top level of a leaf row leaves freely.
	if b := removalBlockers(g, order, tmplRow{4, 1}); len(b) != 0 {
		t.Errorf("blockers for 4:1 = %s, want none", labels(rowLabels(b)))
	}
}

func TestDropOrder(t *testing.T) {
	g := tmplFixtureGraph{}
	current := []tmplRow{{1, 1}, {2, 1}, {3, 1}, {3, 2}, {3, 3}, {6, 1}, {4, 1}, {5, 1}}
	keys := rowKeys(current)

	// A legal single move: 6:1 sits earlier, nothing needs it early.
	placed, _, ok := dropOrder(g, keys, []int64{rowKey(tmplRow{6, 1})}, 1)
	if !ok || !slices.Equal(rowLabels(fromKeys(placed)),
		[]string{"1:1", "6:1", "2:1", "3:1", "3:2", "3:3", "4:1", "5:1"}) {
		t.Errorf("legal move = %s ok=%v", labels(rowLabels(fromKeys(placed))), ok)
	}

	// A single move that splits a dependency is refused outright:
	// 5:1 cannot pass its prerequisite 4:1 upward…
	if _, why, ok := dropOrder(g, keys, []int64{rowKey(tmplRow{5, 1})}, 0); ok {
		t.Errorf("5:1 to the top accepted: %v", why)
	} else if why == "" {
		t.Error("refusal without a reason")
	}
	// …and 1:1 cannot be dragged below 2:1, which needs it.
	if _, _, ok := dropOrder(g, keys, []int64{rowKey(tmplRow{1, 1})}, 3); ok {
		t.Error("1:1 dragged below its dependent accepted")
	}
	// The level chain gates too: 3:2 cannot move above 3:1.
	if _, _, ok := dropOrder(g, keys, []int64{rowKey(tmplRow{3, 2})}, 0); ok {
		t.Error("3:2 dragged above 3:1 accepted")
	}

	// A dragged range lands where it can: dragging 6:1 and 4:1 to the
	// top keeps 6:1 first (nothing gates it) and parks 4:1 right
	// after 3:3.
	placed, _, ok = dropOrder(g, keys, []int64{rowKey(tmplRow{6, 1}), rowKey(tmplRow{4, 1})}, 0)
	if !ok {
		t.Fatalf("range move refused")
	}
	got := rowLabels(fromKeys(placed))
	if !slices.Equal(got, []string{"6:1", "1:1", "2:1", "3:1", "3:2", "3:3", "4:1", "5:1"}) {
		t.Errorf("repaired range = %s", labels(got))
	}
	if v := orderViolations(g, placed); v {
		t.Errorf("repaired range %v violates a dependency", placed)
	}

	// A moved block that no longer matches the list is refused.
	if _, _, ok := dropOrder(g, keys, []int64{rowKey(tmplRow{7, 1})}, 1); ok {
		t.Error("unknown row accepted")
	}
	if _, _, ok := dropOrder(g, keys, []int64{rowKey(tmplRow{2, 1}), rowKey(tmplRow{1, 1})}, 0); ok {
		t.Error("out-of-list-order move accepted")
	}
}

func fromKeys(keys []int64) []tmplRow {
	out := make([]tmplRow, len(keys))
	for i, k := range keys {
		out[i] = rowFromKey(k)
	}
	return out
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
	// Levels are spelled out: the same skill recurs, once per level.
	rows := []tmplRow{{SkillID: 1, Level: 1}, {SkillID: 2, Level: 1}, {SkillID: 1, Level: 2}}
	nameOf := func(id int64) string {
		if id == 1 {
			return "Amarr Frigate"
		}
		return "Space Probe"
	}
	if got := exportText(rows, nameOf, exportDefault); got != "Amarr Frigate 1\nSpace Probe 1\nAmarr Frigate 2\n" {
		t.Errorf("default export = %q", got)
	}
	if got := exportText(rows, nameOf, exportEVEMon); got != "Amarr Frigate I\nSpace Probe I\nAmarr Frigate II\n" {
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
	// The in-game export text (every level one line, training order)
	// imports back into exactly the same list; a Condensed list
	// (minus the implied lower levels and prerequisite rows)
	// re-resolves them.
	g := tmplFixtureGraph{}
	saved := []tmplRow{{1, 1}, {1, 2}, {2, 1}, {3, 1}, {3, 2}, {3, 3}, {4, 1}, {6, 1}, {5, 1}, {5, 2}, {5, 3}, {5, 4}}
	names := map[int64]string{1: "Space Probe", 2: "Mechanics", 3: "Spaceship Command", 4: "Frigate", 5: "Assault Frigate", 6: "Electronic Warfare"}
	resolve := func(entries []importEntry) ([]tmplRow, []string) {
		return resolveImportNames(func(lowers []string) map[string][]int64 {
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
	}

	text := exportText(saved, func(id int64) string { return names[id] }, exportDefault)
	entries, problems := parseImportText(text)
	if len(problems) != 0 {
		t.Fatalf("problems: %v", problems)
	}
	seeds, problems := resolve(entries)
	if len(problems) != 0 {
		t.Fatalf("resolve problems: %v", problems)
	}
	merged, _, err := mergeTemplate(g, nil, seeds)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if got := rowLabels(merged); !slices.Equal(got, rowLabels(saved)) {
		t.Errorf("round trip = %s, want %s", labels(got), labels(rowLabels(saved)))
	}
	if v := orderViolations(g, rowKeys(merged)); v {
		t.Errorf("round-tripped order violates a dependency: %v", rowLabels(merged))
	}

	// The Condensed shape: only the top level of each skill, no
	// prereqs spelled out. Importing resolves both.
	entries, problems = parseImportText("Space Probe 2\nAssault Frigate 4\n")
	if len(problems) != 0 {
		t.Fatalf("condensed problems: %v", problems)
	}
	seeds, problems = resolve(entries)
	if len(problems) != 0 {
		t.Fatalf("condensed resolve problems: %v", problems)
	}
	merged, _, err = mergeTemplate(g, nil, seeds)
	if err != nil {
		t.Fatalf("condensed merge: %v", err)
	}
	want := []string{"1:1", "1:2", "2:1", "3:1", "3:2", "3:3", "4:1", "6:1", "5:1", "5:2", "5:3", "5:4"}
	if got := rowLabels(merged); !slices.Equal(got, want) {
		t.Errorf("condensed import = %s, want %s", labels(got), labels(want))
	}
}
