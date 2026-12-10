package fitview

import (
	"context"
	"slices"

	"evesynapse/internal/fit"
	"evesynapse/internal/logging"
)

// FitProjected is one kind of module other ships run on the fit (a
// fleet effect: remote repair, a web, a neutralizer) and how many.
type FitProjected struct {
	Type  int64 `json:"type"`
	Count int   `json:"count"`
}

// FitMaxProjected bounds a fit document's fleet effect lines.
const FitMaxProjected = 12

// sanitizeProjected bounds a document's fleet effects: positive types,
// duplicate types folded, counts 1 to fit.MaxProjectedCount, at most
// FitMaxProjected lines. Whether a type is a fleet effect at all is
// checked against the snapshot (fitProjectedInputs).
func sanitizeProjected(doc *FitDoc) {
	out := make([]FitProjected, 0, len(doc.Projected))
	for _, p := range doc.Projected {
		if p.Type <= 0 {
			continue
		}
		if i := slices.IndexFunc(out, func(o FitProjected) bool { return o.Type == p.Type }); i >= 0 {
			out[i].Count = min(out[i].Count+max(p.Count, 1), fit.MaxProjectedCount)
			continue
		}
		if len(out) >= FitMaxProjected {
			continue
		}
		out = append(out, FitProjected{Type: p.Type, Count: min(max(p.Count, 1), fit.MaxProjectedCount)})
	}
	if len(out) == 0 {
		out = nil
	}
	doc.Projected = out
}

// fitProjectedInputs drops the document's lines that are not fleet
// effects and returns the rest as engine inputs.
func fitProjectedInputs(snap *fit.Snapshot, doc *FitDoc) []fit.ProjectedInput {
	var in []fit.ProjectedInput
	kept := doc.Projected[:0]
	for _, p := range doc.Projected {
		if fit.ProjectedKind(snap, p.Type) == "" {
			continue
		}
		kept = append(kept, p)
		in = append(in, fit.ProjectedInput{TypeID: p.Type, Count: p.Count})
	}
	if len(kept) == 0 {
		kept = nil
	}
	doc.Projected = kept
	return in
}

// FitProjectedRow is one fleet effect as the workbench shows it.
type FitProjectedRow struct {
	Index   int
	TypeID  int64
	Name    string
	Count   int
	Hostile bool
	Effect  string // what it does, in words
}

// FitProjectedRows builds the fleet effect rows, names from nameOf.
func FitProjectedRows(snap *fit.Snapshot, doc *FitDoc, nameOf func(int64) string) []FitProjectedRow {
	rows := make([]FitProjectedRow, 0, len(doc.Projected))
	for i, p := range doc.Projected {
		kind := fit.ProjectedKind(snap, p.Type)
		rows = append(rows, FitProjectedRow{
			Index: i, TypeID: p.Type, Name: nameOf(p.Type), Count: p.Count,
			Hostile: fit.ProjectedHostile(kind),
			Effect:  fit.ProjectedWords(snap, p.Type, p.Count),
		})
	}
	return rows
}

// FitProjectedChoice is one module the fleet effect picker offers.
type FitProjectedChoice struct {
	ID   int64
	Name string
}

// FitProjectedGroup is one optgroup of the fleet effect picker.
type FitProjectedGroup struct {
	Name    string
	Choices []FitProjectedChoice
}

// fitProjectedPresets is what the picker offers: the Tech II module of
// each fleet effect, friendly first.
var fitProjectedPresets = []struct {
	group string
	names []string
}{
	{"Remote repair", []string{
		"Small Remote Shield Booster II", "Medium Remote Shield Booster II", "Large Remote Shield Booster II", "Capital Remote Shield Booster II",
		"Small Remote Armor Repairer II", "Medium Remote Armor Repairer II", "Large Remote Armor Repairer II", "Capital Remote Armor Repairer II",
		"Large Remote Hull Repairer II",
	}},
	{"Friendly support", []string{
		"Small Remote Capacitor Transmitter II", "Medium Remote Capacitor Transmitter II", "Large Remote Capacitor Transmitter II",
		"Remote Sensor Booster II", "Remote Tracking Computer II",
	}},
	{"Hostile", []string{
		"Stasis Webifier II", "Target Painter II", "Remote Sensor Dampener II", "Tracking Disruptor II", "Guidance Disruptor II",
		"Small Energy Neutralizer II", "Medium Energy Neutralizer II", "Heavy Energy Neutralizer II",
		"Small Energy Nosferatu II", "Medium Energy Nosferatu II", "Heavy Energy Nosferatu II",
	}},
}

// FitProjectedChoices resolves the picker's presets to types, in
// their listed order; a name the static data lacks is left out.
func (app *Builder) FitProjectedChoices(ctx context.Context) []FitProjectedGroup {
	var names []string
	for _, g := range fitProjectedPresets {
		names = append(names, g.names...)
	}
	rows, err := app.queries.ListSDETypesByNames(ctx, names)
	if err != nil {
		logging.Errorf("fittings: fleet effect presets: %v", err)
		return nil
	}
	idOf := make(map[string]int64, len(rows))
	for _, r := range rows {
		idOf[r.Name] = r.TypeID
	}
	var out []FitProjectedGroup
	for _, g := range fitProjectedPresets {
		grp := FitProjectedGroup{Name: g.group}
		for _, n := range g.names {
			if id := idOf[n]; id > 0 {
				grp.Choices = append(grp.Choices, FitProjectedChoice{ID: id, Name: n})
			}
		}
		if len(grp.Choices) > 0 {
			out = append(out, grp)
		}
	}
	return out
}
