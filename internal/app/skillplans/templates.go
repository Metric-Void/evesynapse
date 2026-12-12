package skillplans

// Skill templates: account-owned, ordered lists of skill levels
// (Epic 1). The list spells levels out, the way the in-game planner
// and EVEMon export them: “Assault Frigates IV” is four rows, I
// through IV, and a plan may interleave them the way live training
// does — Frigate I, Logistics Frigate I, Frigate II, … Two rules order the
// list, and nothing else does:
//
//   - a skill's level N trains after its own level N-1;
//   - a skill's level 1 requires its listed prerequisites at the
//     stated levels — EVE attaches requirement edges to the moment a
//     skill is entered, never to a higher level.
//
// Higher levels inherit prerequisites only through the level chain.
// The order is the account's own inside those rules. The functions
// here are pure over a skillplan.Graph; the handlers load the graph,
// apply the result, and name the skills through the regular caches.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"evesynapse/internal/esi"
	"evesynapse/internal/skillplan"
)

// tmplRow is one saved template row: one level of one skill. The
// same skill appears once per level the list trains it to.
type tmplRow struct {
	SkillID int64
	Level   int
}

// rowKey packs a row into one int64 (levels run 1..5, the packing
// leaves room to spare). Row identity — in orders, in the drag
// script's payload, in the moved/gap language — is this key.
func rowKey(r tmplRow) int64 { return r.SkillID*8 + int64(r.Level) }

func rowFromKey(k int64) tmplRow { return tmplRow{SkillID: k / 8, Level: int(k % 8)} }

func rowKeys(rows []tmplRow) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = rowKey(r)
	}
	return out
}

// rowReqs are the rows that must sit earlier in the list than r: the
// skill's previous level, or — for level 1 — its listed prerequisites
// at the levels they ask for.
func rowReqs(g skillplan.Graph, r tmplRow) []int64 {
	if r.Level > 1 {
		return []int64{rowKey(tmplRow{SkillID: r.SkillID, Level: r.Level - 1})}
	}
	reqs := g.Requirements(r.SkillID)
	if len(reqs) == 0 {
		return nil
	}
	out := make([]int64, 0, len(reqs))
	for _, q := range reqs {
		out = append(out, rowKey(tmplRow{SkillID: q.SkillID, Level: q.Level}))
	}
	return out
}

// closureLevels is the level every skill must reach for the seeds to
// be listable: each seed's own level and, recursively, every
// prerequisite's required level (the highest any dependent asks
// for). A prerequisite loop in the SDE graph is an error naming the
// skills around it, since no order of the list could ever satisfy it.
func closureLevels(g skillplan.Graph, seeds []tmplRow) (map[int64]int, error) {
	need := map[int64]int{}
	var walk func(id int64, level int, stack []int64) error
	walk = func(id int64, level int, stack []int64) error {
		if idx := slices.Index(stack, id); idx >= 0 {
			return fmt.Errorf("the skill data has a prerequisite loop through skill %d; it cannot be listed", id)
		}
		if need[id] >= level {
			return nil // walked once already; the walk does not depend on level
		}
		need[id] = level
		if _, ok := g.Meta(id); !ok {
			return fmt.Errorf("skill %d has no training data in the static data; try again after the next SDE import", id)
		}
		stack = append(stack, id)
		for _, r := range g.Requirements(id) {
			if err := walk(r.SkillID, r.Level, stack); err != nil {
				return err
			}
		}
		return nil
	}
	for _, s := range seeds {
		if err := walk(s.SkillID, s.Level, nil); err != nil {
			return nil, err
		}
	}
	return need, nil
}

// mergeTemplate adds the seeds to the current order, dependency-safe:
// a missing row is appended, its earlier levels and level-1
// prerequisites are inserted before the row that needs them, and rows
// the edit does not touch keep their relative order. Rows already in
// the list are not moved or duplicated; the list stays spelled out
// level by level. added names the rows newly in the list.
func mergeTemplate(g skillplan.Graph, order []tmplRow, seeds []tmplRow) (merged []tmplRow, added []tmplRow, err error) {
	for _, s := range seeds {
		if s.Level < 1 || s.Level > 5 {
			return nil, nil, fmt.Errorf("levels run from I to V")
		}
		if _, ok := g.Meta(s.SkillID); !ok {
			return nil, nil, fmt.Errorf("that is not a known skill")
		}
	}
	// The closure spans the existing rows too: an SDE update that
	// added a prerequisite fails the next edit loudly instead of
	// quietly storing an order nothing could train.
	if _, err := closureLevels(g, append(slices.Clone(order), seeds...)); err != nil {
		return nil, nil, err
	}

	inList := make(map[int64]bool, len(order)+len(seeds)*5)
	seq := make([]int64, 0, len(order)+len(seeds)*5)
	var addedNew []tmplRow
	for _, r := range order {
		k := rowKey(r)
		if !inList[k] {
			inList[k] = true
			seq = append(seq, k)
		}
	}
	for _, s := range seeds {
		k := rowKey(s)
		if !inList[k] {
			inList[k] = true
			seq = append(seq, k)
			addedNew = append(addedNew, s)
		}
	}

	// Place every required row before the rows that need it. A
	// missing one is inserted directly before the row that needs it;
	// one that sits too late is picked up and moved. Each pass only
	// adds rows that must exist or moves rows provably too late,
	// every skill has at most five levels, and the closure proved no
	// loop exists, so this settles.
	limit := 5*len(seq) + 10
	for pass := 0; pass <= limit; pass++ {
		changed := false
		for i := 0; i < len(seq); i++ {
			row := rowFromKey(seq[i])
			for _, req := range rowReqs(g, row) {
				p := slices.Index(seq, req)
				switch {
				case p == i: // impossible: a skill requiring itself
					return nil, nil, fmt.Errorf("the skill data has a prerequisite loop through skill %d; it cannot be listed", row.SkillID)
				case p < 0:
					seq = slices.Insert(seq, i, req)
					addedNew = append(addedNew, rowFromKey(req))
					// continue scanning at the row the requirements belong to
					i = slices.Index(seq, rowKey(row))
					changed = true
				case p > i:
					seq = slices.Insert(slices.Delete(seq, p, p+1), i, req)
					i = slices.Index(seq, rowKey(row))
					changed = true
				}
			}
		}
		if !changed {
			rows := make([]tmplRow, 0, len(seq))
			for _, k := range seq {
				rows = append(rows, rowFromKey(k))
			}
			return rows, addedNew, nil
		}
	}
	return nil, nil, fmt.Errorf("the skill data has a prerequisite loop; the list cannot be ordered")
}

// removalBlockers names the rows that still need the victim: removing
// it would leave them untrainable. Three kinds name themselves: the
// skill's next level (which trains directly after it), a level-1 row
// whose listed prerequisite is the victim at exactly its level, and —
// covering lists older data may not have spelled out — a level-1 row
// whose prerequisite asks for the skill at a level above the victim.
// Removal is allowed once the naming rows are gone.
func removalBlockers(g skillplan.Graph, rows []tmplRow, victim tmplRow) []tmplRow {
	var out []tmplRow
	for _, r := range rows {
		k := rowKey(r)
		if k == rowKey(victim) {
			continue
		}
		if r.SkillID == victim.SkillID {
			if r.Level == victim.Level+1 {
				out = append(out, r) // the chain above it
			}
			continue
		}
		if r.Level != 1 {
			continue // its own level-1 row, if listed, names the blocker
		}
		for _, q := range g.Requirements(r.SkillID) {
			if q.SkillID == victim.SkillID && q.Level >= victim.Level {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// orderViolations checks a candidate order: every row's required
// rows inside the list must precede it.
func orderViolations(g skillplan.Graph, keys []int64) bool {
	pos := make(map[int64]int, len(keys))
	for i, k := range keys {
		pos[k] = i
	}
	for i, k := range keys {
		for _, req := range rowReqs(g, rowFromKey(k)) {
			if p, ok := pos[req]; ok && p >= i {
				return true
			}
		}
	}
	return false
}

// dropOrder places the dragged rows at the requested gap of the
// current order and repairs what the drag cannot satisfy: the first
// row takes the earliest legal gap at or after the requested one when
// its own gap would break a dependency, and every later dragged row
// takes the earliest legal gap at or after the preceding placed
// one — after its prerequisites and before any row that still needs
// it. A single dragged row is never relocated: a move that breaks a
// dependency is refused outright, as the live insertion line warned.
// ok is false (with the reason) when no legal list exists and the
// whole edit must be refused.
func dropOrder(g skillplan.Graph, current []int64, moved []int64, gap int) (placed []int64, whyNot string, ok bool) {
	if len(moved) == 0 || len(moved) > len(current) || !subsetOrdered(current, moved) {
		return nil, "That move no longer matches the list; reload the page and try again.", false
	}
	movedSet := make(map[int64]bool, len(moved))
	for _, k := range moved {
		movedSet[k] = true
	}
	// The rest keep their order. The gap counts the rows of the
	// current list before the drop point; the dragged rows lift out
	// first, so the insertion index in the rest is the gap minus the
	// dragged rows it spans.
	insertAt := -1
	var rest []int64
	for i, k := range current {
		if movedSet[k] {
			continue
		}
		if insertAt < 0 && i >= gap {
			insertAt = len(rest)
		}
		rest = append(rest, k)
	}
	if insertAt < 0 {
		insertAt = len(rest)
	}
	seq := rest
	for n, k := range moved {
		from := insertAt
		if n > 0 {
			from = slices.Index(seq, moved[n-1]) + 1
		}
		if len(moved) == 1 {
			if to, legal := legalGapAt(g, seq, k, from); legal {
				seq = slices.Insert(seq, to, k)
				continue
			}
			return nil, "That move would put a row before something it depends on.", false
		}
		to, legal := earliestLegalGap(g, seq, k, min(from, len(seq)))
		if !legal {
			return nil, "That move would put a row before something it depends on; the list was left as it was.", false
		}
		seq = slices.Insert(seq, to, k)
	}
	if orderViolations(g, seq) {
		return nil, "That move would put a row before something it depends on; the list was left as it was.", false
	}
	return seq, "", true
}

// subsetOrdered reports whether moved is a repeat-free subsequence of
// current: the rows the list holds, dragged in the order the list has
// them (which is what a drag of one or more selected rows sends).
func subsetOrdered(current, moved []int64) bool {
	seen := make(map[int64]bool, len(moved))
	for _, k := range moved {
		if seen[k] {
			return false // repeats
		}
		seen[k] = true
	}
	at := 0
	for _, k := range current {
		if at < len(moved) && moved[at] == k {
			at++
		}
	}
	return at == len(moved)
}

// legalGapAt checks only the requested gap (clamped): a single move
// is allowed exactly where it is legal, never relocated. At gap `at`
// the row lands before every row from `at` on, so its own
// prerequisites must all sit before `at`, and no row that needs it
// may sit before `at` either.
func legalGapAt(g skillplan.Graph, seq []int64, key int64, at int) (int, bool) {
	at = min(at, len(seq))
	for _, req := range rowReqs(g, rowFromKey(key)) {
		if p := slices.Index(seq, req); p >= at {
			return 0, false // a prerequisite would sit at or after it
		}
	}
	for i := 0; i < at; i++ {
		if seq[i] == key {
			continue
		}
		for _, req := range rowReqs(g, rowFromKey(seq[i])) {
			if req == key {
				return 0, false // a row before the drop needs it, so it must stay after
			}
		}
	}
	return at, true
}

// earliestLegalGap finds the first gap at or after `from` where the
// row sits after every prerequisite in the list and before every row
// of the list that still needs it.
func earliestLegalGap(g skillplan.Graph, seq []int64, key int64, from int) (int, bool) {
	lo := 0
	for _, req := range rowReqs(g, rowFromKey(key)) {
		if p := slices.Index(seq, req); p >= 0 {
			lo = max(lo, p+1)
		}
	}
	hi := len(seq)
	for i, other := range seq {
		if other == key {
			continue
		}
		for _, req := range rowReqs(g, rowFromKey(other)) {
			if req == key {
				hi = min(hi, i)
				break
			}
		}
	}
	at := max(lo, min(from, len(seq)))
	if at > hi {
		return 0, false
	}
	return at, true
}

// ---------------------------------------------------------------------------
// Import and export text.
// ---------------------------------------------------------------------------

// importEntry is one parsed import line: the skill name as written,
// its level and the line it came from (1-based, for reporting).
type importEntry struct {
	Line  int
	Name  string // trimmed, original case
	Level int
}

// parseImportText reads the shared plain-text skill list. The Default
// and Condensed formats use "Skill Name 4"; EVEMon writes the level
// in Roman numerals ("Skill Name IV"). The level is the last
// whitespace token; the rest of the line is the skill's name. Blank
// lines (and CRLF endings) pass unnoticed; everything else must carry
// a level, so a skill spelled without one fails with its line number
// rather than silently landing at some default.
func parseImportText(text string) ([]importEntry, []string) {
	var entries []importEntry
	var problems []string
	for i, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		at := strings.LastIndexFunc(line, func(r rune) bool { return r == ' ' || r == '\t' })
		if at <= 0 {
			problems = append(problems, fmt.Sprintf("line %d: %q should name a skill and a level, like “Gunnery 4”", i+1, line))
			continue
		}
		name := strings.TrimSpace(line[:at])
		level, ok := parseImportLevel(line[at+1:])
		if name == "" || !ok {
			problems = append(problems, fmt.Sprintf("line %d: %q should name a skill and a level from 1 to 5 (or I to V)", i+1, line))
			continue
		}
		entries = append(entries, importEntry{Line: i + 1, Name: name, Level: level})
	}
	return entries, problems
}

// parseImportLevel reads a trailing level token: 1–5 or I–V, either
// case. Anything else is not a level (the name stays whole and the
// caller reports the line).
func parseImportLevel(tok string) (int, bool) {
	switch tok {
	case "1", "I", "i":
		return 1, true
	case "2", "II", "ii":
		return 2, true
	case "3", "III", "iii":
		return 3, true
	case "4", "IV", "iv":
		return 4, true
	case "5", "V", "v":
		return 5, true
	}
	return 0, false
}

// Export formats. Default writes the digits the plain format reads;
// EVEMon reads and writes Roman numerals. Both spell out every level
// the list trains, one line per row, which is what the in-game
// planner's own export looks like. The Condensed format drops the
// implied lower levels and prerequisite rows, so no Condensed export
// is offered — importing it adds the dropped rows back.
const (
	exportDefault = "default"
	exportEVEMon  = "evemon"
)

// exportText writes the saved list in display order, one line per
// row at its level, as re-import input. names resolves the display
// names (the caller supplies them from the caches).
func exportText(rows []tmplRow, nameOf func(int64) string, format string) string {
	var b strings.Builder
	for _, r := range rows {
		name := nameOf(r.SkillID)
		if format == exportEVEMon {
			b.WriteString(name + " " + esi.RomanLevel(r.Level))
		} else {
			b.WriteString(name + " " + strconv.Itoa(r.Level))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// resolveImportNames maps parsed lines to skills by case-insensitive
// exact name. exact answers each lower-cased name with the skill type
// IDs that carry it; an unknown or ambiguous line is reported with
// its line number and nothing is written until every line resolves.
func resolveImportNames(exact func(lowers []string) map[string][]int64, entries []importEntry) ([]tmplRow, []string) {
	lowers := make([]string, 0, len(entries))
	seen := map[string]bool{}
	for _, e := range entries {
		l := strings.ToLower(e.Name)
		if !seen[l] {
			seen[l] = true
			lowers = append(lowers, l)
		}
	}
	byName := exact(lowers)
	var problems []string
	var seeds []tmplRow
	for _, e := range entries {
		ids := byName[strings.ToLower(e.Name)]
		switch len(ids) {
		case 0:
			problems = append(problems, fmt.Sprintf("line %d: no skill is named “%s”", e.Line, e.Name))
		case 1:
			seeds = append(seeds, tmplRow{SkillID: ids[0], Level: e.Level})
		default:
			problems = append(problems, fmt.Sprintf("line %d: “%s” matches %d skills; add it with the search box instead", e.Line, e.Name, len(ids)))
		}
	}
	return seeds, problems
}
