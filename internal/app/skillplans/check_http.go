package skillplans

// The Skill Check page (/skills/check, Epic 1): pick a requirement
// source — a saved template, an item or ship type, or one blueprint
// activity — and judge every pilot on the account against it from
// the stored snapshots. Nothing here calls ESI; a pilot without a
// skills snapshot reads as unknown, and missing attributes leave an
// estimate untimed rather than invented.

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

// activityLabels names the SDE's activity keys the way players do.
var activityLabels = map[string]string{
	"manufacturing":     "Manufacturing",
	"copying":           "Copying (inverse)",
	"research_material": "ME research",
	"research_time":     "TE research",
	"invention":         "Invention",
	"reaction":          "Reaction",
}

// PageDataCheck is skillcheck.html's data.
type PageDataCheck struct {
	module.ShellData
	Check *skillCheckView
	Error string
}

// Shell returns the embedded ShellData pointer for render.
func (p *PageDataCheck) Shell() *module.ShellData { return &p.ShellData }

// tmplActivityView is one blueprint activity choice.
type tmplActivityView struct {
	Key      string
	Label    string
	Selected bool
}

// checkRowView is one pilot's line on the results table.
type checkRowView struct {
	CharacterID int64
	Name        string
	State       string // checkState, for the row class
	StateLabel  string
	Time        string // "Ready now", a duration, or an em dash
	Gaps        []string
	MoreGaps    int
}

// skillCheckView carries the picker state, the resolved subject, and
// the verdict rows.
type skillCheckView struct {
	Source        string // template | item | ship | blueprint, "" until chosen
	Templates     []tmplSummaryView
	TemplateID    int64
	ItemID        int64
	ItemName      string
	ShipID        int64
	ShipName      string
	BlueprintID   int64
	BlueprintName string
	Activity      string
	Activities    []tmplActivityView
	Subject       string // what was measured, one line
	Note          string // an explanation (unsupported activity, no requirements)
	Rows          []checkRowView
	Asked         bool // a source resolved; Rows are the answer
	NoPilots      bool
	// Type search (the item/ship/blueprint pickers work without
	// JavaScript: the search renders a result table whose Check links
	// carry the chosen id).
	SearchQuery   string
	SearchResults []tmplSearchView
}

func (app *plans) handleSkillCheck(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageDataCheck{ShellData: app.deps.PageShell(ctx)}
	data.Check = app.skillCheckView(ctx, r)
	app.deps.Render(ctx, w, http.StatusOK, "skillcheck.html", data)
}

// skillCheckView resolves the requested source and the verdicts.
// Every unresolved or mid-pick state comes back as a picker state
// with a Note, so the page always renders.
func (app *plans) skillCheckView(ctx context.Context, r *http.Request) *skillCheckView {
	view := &skillCheckView{}
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		return view
	}
	templates, err := app.queries.ListSkillTemplates(ctx, userID)
	if err != nil {
		logging.Errorf("skill check: list templates for user %d: %v", userID, err)
		view.Note = "Could not load your templates; check the server log."
		return view
	}
	for _, t := range templates {
		view.Templates = append(view.Templates, tmplSummaryView{ID: t.ID, Name: t.Name, Items: t.Items})
	}

	q := r.URL.Query()
	source := q.Get("source")
	view.Source = source
	var targets []checkTarget
	var subject string
	switch source {
	case "template":
		targets, subject, view.Note = app.checkFromTemplate(ctx, userID, q, view)
	case "item", "ship":
		targets, subject, view.Note = app.checkFromItemType(ctx, q, view)
	case "blueprint":
		targets, subject, view.Note = app.checkFromBlueprint(ctx, q, view)
	default:
		view.Source = ""
	}
	if view.Source == "" {
		return view
	}
	view.Subject = subject
	// A resolved-but-empty requirement set (a blueprint activity or a
	// type with no listed requirements) is still an answer: everyone
	// passes it, with the note saying so.
	if !view.Asked {
		return view
	}

	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		logging.Errorf("skill check: list characters for user %d: %v", userID, err)
		view.Note = "Could not load your pilots; check the server log."
		return view
	}
	if len(chars) == 0 {
		view.NoPilots = true
		return view
	}
	g := module.NewSDESkillGraph(ctx, app.queries, "skill check")
	pilots := make([]checkPilot, 0, len(chars))
	for _, ch := range chars {
		pilots = append(pilots, app.checkPilotState(ctx, ch))
	}
	verdicts := checkRoster(g, targets, pilots)

	// Names for the targets and for every skill the verdicts say is
	// missing: a prerequisite pulled in by the engine is not a target
	// itself, and its row must still carry a name.
	ids := targetSkillIDs(targets)
	for _, v := range verdicts {
		for _, g := range v.Gaps {
			ids = append(ids, g.SkillID)
		}
	}
	names := app.typeNamesResolved(ctx, ids)
	view.Rows = make([]checkRowView, 0, len(verdicts))
	for _, v := range verdicts {
		row := checkRowView{CharacterID: v.Pilot.CharacterID, Name: v.Pilot.Name, State: string(v.State)}
		switch v.State {
		case checkReady:
			row.StateLabel = "Ready"
			row.Time = "Ready now"
		case checkTrain:
			row.StateLabel = "Needs training"
			row.Time = humanize.Duration(time.Duration(v.Seconds * float64(time.Second)))
		case checkUntimed:
			row.StateLabel = "Needs training (no estimate)"
			row.Time = "—"
		case checkInactive:
			row.StateLabel = "Trained, not active"
			row.Time = "—"
		default:
			row.StateLabel = "No skills snapshot yet"
			row.Time = "—"
		}
		for i, gap := range v.Gaps {
			if i >= 3 {
				row.MoreGaps = len(v.Gaps) - 3
				break
			}
			row.Gaps = append(row.Gaps, checkGapText(gap, names))
		}
		view.Rows = append(view.Rows, row)
	}
	return view
}

// checkGapText words one gap for the results table.
func checkGapText(g checkGap, names map[int64]string) string {
	name := nameOrID(names, g.SkillID)
	if g.Trained {
		return fmt.Sprintf("%s %s — trained, not active", name, esi.RomanLevel(g.Level))
	}
	if g.Have > 0 {
		return fmt.Sprintf("%s to %s (now %d)", name, esi.RomanLevel(g.Level), g.Have)
	}
	return fmt.Sprintf("%s to %s", name, esi.RomanLevel(g.Level))
}

func targetSkillIDs(targets []checkTarget) []int64 {
	ids := make([]int64, 0, len(targets))
	for _, t := range targets {
		ids = append(ids, t.SkillID)
	}
	return ids
}

// checkPilotState assembles one pilot's stored state.
func (app *plans) checkPilotState(ctx context.Context, ch db.Character) checkPilot {
	p := checkPilot{
		CharacterID: ch.CharacterID,
		Name:        ch.Name,
		Active:      map[int64]int{},
		Trained:     map[int64]int{},
		SP:          map[int64]int64{},
	}
	var skills esi.Skills
	if !app.deps.LoadCorpSnapshot(ctx, ch.CharacterID, esi.SnapSkills, &skills) {
		return p // Known stays false: the verdict is unknown
	}
	p.Known = true
	for _, s := range skills.Skills {
		p.Active[s.SkillID] = s.ActiveSkillLevel
		p.Trained[s.SkillID] = s.TrainedSkillLevel
		p.SP[s.SkillID] = s.SkillpointsInSkill
	}
	var raw esi.Attributes
	loaded := app.deps.LoadCorpSnapshot(ctx, ch.CharacterID, esi.SnapAttributes, &raw)
	p.Attrs, p.AttrsKnown = module.SkillAttrs(raw, loaded)
	return p
}

// ---------------------------------------------------------------------------
// Requirement sources.
// ---------------------------------------------------------------------------

func (app *plans) checkFromTemplate(ctx context.Context, userID int64, q map[string][]string, view *skillCheckView) ([]checkTarget, string, string) {
	id, _ := strconv.ParseInt(firstVal(q["template"]), 10, 64)
	t, err := app.queries.GetSkillTemplate(ctx, db.GetSkillTemplateParams{ID: id, UserID: userID})
	if err != nil {
		view.Asked = false
		return nil, "", "Pick one of your templates (or create one on the Skill Templates page)."
	}
	items, err := app.queries.ListSkillTemplateItems(ctx, t.ID)
	if err != nil {
		logging.Errorf("skill check: template %d items: %v", t.ID, err)
		view.Asked = false
		return nil, "", "Could not read that template; check the server log."
	}
	targets := make([]checkTarget, 0, len(items))
	for _, it := range items {
		targets = append(targets, checkTarget{SkillID: it.SkillTypeID, Level: int(it.TargetLevel)})
	}
	view.TemplateID = t.ID
	view.Asked = true
	if len(targets) == 0 {
		return nil, fmt.Sprintf("Template “%s”", t.Name), "That template lists no skills, so every pilot meets it."
	}
	return targets, fmt.Sprintf("Template “%s” — %d skills", t.Name, len(targets)), ""
}

func (app *plans) checkFromItemType(ctx context.Context, q map[string][]string, view *skillCheckView) ([]checkTarget, string, string) {
	field := "item"
	if view.Source == "ship" {
		field = "ship"
	}
	id, _ := strconv.ParseInt(firstVal(q[field]), 10, 64)
	if id <= 0 {
		view.SearchQuery = firstVal(q["sq"])
		if view.SearchQuery != "" {
			view.SearchResults = app.tmplTypeSearch(ctx, view.SearchQuery, "items")
		}
		view.Asked = false
		if view.SearchQuery == "" {
			return nil, "", "Type an item or ship name and pick it from the list."
		}
		return nil, "", ""
	}
	names := app.typeNamesResolved(ctx, []int64{id})
	label := nameOrID(names, id)
	reqs, err := app.queries.ListSDERequirementsByType(ctx, id)
	if err != nil {
		logging.Errorf("skill check: requirements for type %d: %v", id, err)
		view.Asked = false
		return nil, "", "Could not read that type's requirements; check the server log."
	}
	if view.Source == "ship" {
		view.ShipID = id
		view.ShipName = label
	} else {
		view.ItemID = id
		view.ItemName = label
	}
	view.Asked = true
	targets := make([]checkTarget, 0, len(reqs))
	for _, r := range reqs {
		targets = append(targets, checkTarget{SkillID: r.SkillTypeID, Level: int(r.Level)})
	}
	if len(targets) == 0 {
		return nil, label, "That type lists no skill requirements, so every pilot meets it."
	}
	return targets, fmt.Sprintf("%s — %d requirements", label, len(targets)), ""
}

func (app *plans) checkFromBlueprint(ctx context.Context, q map[string][]string, view *skillCheckView) ([]checkTarget, string, string) {
	id, _ := strconv.ParseInt(firstVal(q["blueprint"]), 10, 64)
	if id <= 0 {
		view.SearchQuery = firstVal(q["sq"])
		if view.SearchQuery != "" {
			view.SearchResults = app.tmplTypeSearch(ctx, view.SearchQuery, "blueprints")
		}
		view.Asked = false
		if view.SearchQuery == "" {
			return nil, "", "Type a blueprint or reaction formula name and pick it from the list."
		}
		return nil, "", ""
	}
	names := app.typeNamesResolved(ctx, []int64{id})
	label := nameOrID(names, id)
	view.BlueprintID = id
	view.BlueprintName = label
	acts, err := app.queries.ListSDEBlueprintActivities(ctx, id)
	if err != nil {
		logging.Errorf("skill check: activities for blueprint %d: %v", id, err)
		view.Asked = false
		return nil, "", "Could not read that blueprint's operations; check the server log."
	}
	if len(acts) == 0 {
		view.Asked = false
		return nil, label, "That type is not a blueprint or reaction formula in the static data, so it has no operations to check."
	}
	want := firstVal(q["activity"])
	view.Activity = want
	view.Activities = make([]tmplActivityView, 0, len(acts))
	found := false
	for _, a := range acts {
		if want == "" {
			want = a.Activity // the first supported operation
		}
		view.Activities = append(view.Activities, tmplActivityView{Key: a.Activity, Label: activityTitle(a.Activity), Selected: a.Activity == want})
		found = found || a.Activity == want
	}
	view.Activity = want
	if !found {
		view.Asked = false
		return nil, label, fmt.Sprintf("That blueprint does not support the %s operation.", activityTitle(want))
	}
	skills, err := app.queries.ListSDEBlueprintActivitySkills(ctx, db.ListSDEBlueprintActivitySkillsParams{BlueprintTypeID: id, Activity: want})
	if err != nil {
		logging.Errorf("skill check: activity skills for blueprint %d (%s): %v", id, want, err)
		view.Asked = false
		return nil, "", "Could not read that operation's skill requirements; check the server log."
	}
	targets := make([]checkTarget, 0, len(skills))
	for _, s := range skills {
		targets = append(targets, checkTarget{SkillID: s.SkillTypeID, Level: int(s.Level)})
	}
	view.Asked = true
	subject := fmt.Sprintf("%s — %s", label, activityTitle(want))
	if len(targets) == 0 {
		return nil, subject, "This operation lists no skill requirements, so every pilot can run it."
	}
	return targets, fmt.Sprintf("%s — %d requirements", subject, len(targets)), ""
}

// activityTitle words one activity key; unknown keys read as-is with
// underscores spaced.
func activityTitle(key string) string {
	if l, ok := activityLabels[key]; ok {
		return l
	}
	spaced := strings.ReplaceAll(key, "_", " ")
	if spaced == "" {
		return spaced
	}
	return strings.ToUpper(spaced[:1]) + spaced[1:]
}

// tmplTypeSearch answers a picker search on the shared feed: items
// (with ships) or blueprint-backed types, labelled by category and
// group so the two pools tell the picker apart.
func (app *plans) tmplTypeSearch(ctx context.Context, q, pool string) []tmplSearchView {
	hits := app.deps.SuggestTypes(ctx, q, pool, 25)
	if len(hits) == 0 {
		return nil
	}
	out := make([]tmplSearchView, 0, len(hits))
	for _, hit := range hits {
		out = append(out, tmplSearchView{SkillID: hit.ID, Name: hit.Name, RankLabel: hit.Label})
	}
	return out
}

// firstVal reads one query parameter's first value.
func firstVal(vals []string) string {
	if len(vals) > 0 {
		return vals[0]
	}
	return ""
}
