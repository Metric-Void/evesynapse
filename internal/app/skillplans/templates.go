package skillplans

// Skill templates: account-owned, ordered lists of skills at target
// levels (Epic 1). The order is the account's own, not a computed
// training order, but it is kept dependency-legal: every skill's
// prerequisites sit earlier in the list at a sufficient level. The
// functions here are pure over a skillplan.Graph; the handlers load
// the graph, apply the result, and name the skills through the
// regular caches.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"evesynapse/internal/esi"
	"evesynapse/internal/skillplan"
)

// tmplRow is one saved template row: a skill at its target level.
type tmplRow struct {
	SkillID int64
	Level   int
}

// closureLevels is the level every skill must reach for the seeds to
// be trainable: each seed's own target level and, recursively, every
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
// levels merge to the maximum anyone needs, a missing seed is appended
// and every prerequisite it pulls in is inserted (or moved) before the
// skill that needs it, and rows the edit does not touch keep their
// relative order. added names the skills newly in the list.
func mergeTemplate(g skillplan.Graph, order []tmplRow, seeds []tmplRow) (merged []tmplRow, added []int64, err error) {
	for _, s := range seeds {
		if s.Level < 1 || s.Level > 5 {
			return nil, nil, fmt.Errorf("target levels run from I to V")
		}
		if _, ok := g.Meta(s.SkillID); !ok {
			return nil, nil, fmt.Errorf("that is not a known skill")
		}
	}
	// The closure spans the existing rows too: an SDE update that
	// added a prerequisite repairs the list on the next edit.
	need, err := closureLevels(g, append(slices.Clone(order), seeds...))
	if err != nil {
		return nil, nil, err
	}
	levels := make(map[int64]int, len(need))
	for id, lvl := range need {
		levels[id] = lvl
	}
	for _, r := range order {
		if r.Level > levels[r.SkillID] {
			levels[r.SkillID] = r.Level
		}
	}
	for _, s := range seeds {
		if s.Level > levels[s.SkillID] {
			levels[s.SkillID] = s.Level
		}
	}

	inList := make(map[int64]bool, len(order))
	seq := make([]int64, 0, len(order)+len(need))
	for _, r := range order {
		if !inList[r.SkillID] {
			inList[r.SkillID] = true
			seq = append(seq, r.SkillID)
		}
	}
	var addedNew []int64
	for _, s := range seeds {
		if !inList[s.SkillID] {
			inList[s.SkillID] = true
			addedNew = append(addedNew, s.SkillID)
			seq = append(seq, s.SkillID)
		}
	}

	// Place every prerequisite before the rows that need it. A missing
	// prerequisite is inserted directly before the row that needs it;
	// one that sits too late is picked up and moved. Each pass only
	// moves rows that are provably too late, and the closure proved no
	// loop exists, so this settles.
	for pass := 0; pass <= len(need)+1; pass++ {
		changed := false
		for i := 0; i < len(seq); i++ {
			s := seq[i]
			for _, r := range g.Requirements(s) {
				p := slices.Index(seq, r.SkillID)
				switch {
				case p == i: // impossible: a skill requiring itself
					return nil, nil, fmt.Errorf("the skill data has a prerequisite loop through skill %d; it cannot be listed", s)
				case p < 0:
					seq = slices.Insert(seq, i, r.SkillID)
					addedNew = append(addedNew, r.SkillID)
					changed = true
					// continue scanning after the inserted prerequisite
					i = slices.Index(seq, s)
				case p > i:
					seq = slices.Insert(slices.Delete(seq, p, p+1), i, r.SkillID)
					changed = true
					i = slices.Index(seq, s)
				}
			}
		}
		if !changed {
			rows := make([]tmplRow, 0, len(seq))
			for _, id := range seq {
				rows = append(rows, tmplRow{SkillID: id, Level: levels[id]})
			}
			return rows, addedNew, nil
		}
	}
	return nil, nil, fmt.Errorf("the skill data has a prerequisite loop; the list cannot be ordered")
}

// removalBlockers names the rows that still need the skill: removing
// it would leave them untrainable. Removal is allowed once the
// naming rows are gone.
func removalBlockers(g skillplan.Graph, order []tmplRow, skillID int64) []int64 {
	var blockers []int64
	for _, r := range order {
		if r.SkillID == skillID {
			continue
		}
		for _, req := range g.Requirements(r.SkillID) {
			if req.SkillID == skillID {
				blockers = append(blockers, r.SkillID)
				break
			}
		}
	}
	return blockers
}

// orderViolations checks a candidate order: every skill's
// prerequisites inside the list must precede it.
func orderViolations(g skillplan.Graph, ids []int64) bool {
	pos := make(map[int64]int, len(ids))
	for i, id := range ids {
		pos[id] = i
	}
	for i, id := range ids {
		for _, r := range g.Requirements(id) {
			if p, ok := pos[r.SkillID]; ok && p >= i {
				return true
			}
		}
	}
	return false
}

// dropOrder places the dragged skills at the requested gap of the
// current order and repairs what the drag cannot satisfy: the first
// skill takes the earliest legal gap at or after the requested one
// when its own gap would break a dependency, and every later dragged
// skill takes the earliest legal gap at or after the preceding placed
// one — after its prerequisites and before any row that still needs
// it. A single dragged skill is never relocated: a move that breaks a
// dependency is refused outright, as the live insertion line warned.
// ok is false (with the reason) when no legal list exists and the
// whole edit must be refused.
func dropOrder(g skillplan.Graph, current []int64, moved []int64, gap int) (placed []int64, whyNot string, ok bool) {
	if len(moved) == 0 || len(moved) > len(current) || !subsetOrdered(current, moved) {
		return nil, "That move no longer matches the list; reload the page and try again.", false
	}
	movedSet := make(map[int64]bool, len(moved))
	for _, id := range moved {
		movedSet[id] = true
	}
	// The rest keep their order. The gap counts the rows of the
	// current list before the drop point; the dragged rows lift out
	// first, so the insertion index in the rest is the gap minus the
	// dragged rows it spans.
	insertAt := -1
	var rest []int64
	for i, id := range current {
		if movedSet[id] {
			continue
		}
		if insertAt < 0 && i >= gap {
			insertAt = len(rest)
		}
		rest = append(rest, id)
	}
	if insertAt < 0 {
		insertAt = len(rest)
	}
	seq := rest
	for k, id := range moved {
		from := insertAt
		if k > 0 {
			from = slices.Index(seq, moved[k-1]) + 1
		}
		if len(moved) == 1 {
			if to, legal := legalGapAt(g, seq, id, from); legal {
				seq = slices.Insert(seq, to, id)
				continue
			}
			return nil, "That move would put a skill before something it depends on.", false
		}
		to, legal := earliestLegalGap(g, seq, id, min(from, len(seq)))
		if !legal {
			return nil, "That move would put a skill before something it depends on; the list was left as it was.", false
		}
		seq = slices.Insert(seq, to, id)
	}
	if orderViolations(g, seq) {
		return nil, "That move would put a skill before something it depends on; the list was left as it was.", false
	}
	return seq, "", true
}

// subsetOrdered reports whether moved is a repeat-free subsequence of
// current: the rows the list holds, dragged in the order the list has
// them (which is what a drag of one or more selected rows sends).
func subsetOrdered(current, moved []int64) bool {
	seen := make(map[int64]bool, len(moved))
	for _, id := range moved {
		if seen[id] {
			return false // repeats
		}
		seen[id] = true
	}
	at := 0
	for _, id := range current {
		if at < len(moved) && moved[at] == id {
			at++
		}
	}
	return at == len(moved)
}

// legalGapAt checks only the requested gap (clamped): a single move
// is allowed exactly where it is legal, never relocated. At gap `at`
// the skill lands before every row from `at` on, so its own
// prerequisites must all sit before `at`, and no row that needs it
// may sit before `at` either.
func legalGapAt(g skillplan.Graph, seq []int64, id int64, at int) (int, bool) {
	at = min(at, len(seq))
	for _, r := range g.Requirements(id) {
		if p := slices.Index(seq, r.SkillID); p >= at {
			return 0, false // a prerequisite would sit at or after it
		}
	}
	for i := 0; i < at; i++ {
		if seq[i] == id {
			continue
		}
		for _, r := range g.Requirements(seq[i]) {
			if r.SkillID == id {
				return 0, false // a row before the drop needs the skill, so it must stay after
			}
		}
	}
	return at, true
}

// earliestLegalGap finds the first gap at or after `from` where id
// sits after every prerequisite in the list and before every row of
// the list that still needs it.
func earliestLegalGap(g skillplan.Graph, seq []int64, id int64, from int) (int, bool) {
	lo := 0
	for _, r := range g.Requirements(id) {
		if p := slices.Index(seq, r.SkillID); p >= 0 {
			lo = max(lo, p+1)
		}
	}
	hi := len(seq)
	for i, other := range seq {
		if other == id {
			continue
		}
		for _, r := range g.Requirements(other) {
			if r.SkillID == id {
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
// its target level and the line it came from (1-based, for reporting).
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
// EVEMon reads and writes Roman numerals. The Condensed format is the
// Default one minus rows, so exporting Default covers it: the
// prerequisite resolver adds the omitted rows back on import.
const (
	exportDefault = "default"
	exportEVEMon  = "evemon"
)

// exportText writes the saved list in display order, one line per
// skill at its target level, as re-import input. names resolves the
// display names (the caller supplies them from the caches).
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
