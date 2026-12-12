package skillplans

// HTTP layer for the skill template editor (Epic 1). Every edit is
// one transaction: lock the template row, check the revision the
// editor was rendered with, apply the dependency-safe operation over
// the SDE skill graph, rewrite the rows, bump the revision. The
// enhancement script posts with X-Requested-With and swaps the
// returned rows fragment into the page; a plain form post (no
// JavaScript) gets a redirect back with the outcome as a flash, so
// the editor works either way.

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/skillplan"

	"github.com/jackc/pgx/v5"
)

// maxTemplateName is schema 244's cap; the form input mirrors it.
const maxTemplateName = 80

// ---------------------------------------------------------------------------
// Views.
// ---------------------------------------------------------------------------

// tmplSummaryView is one line in the account's template list.
type tmplSummaryView struct {
	ID     int64
	Name   string
	Items  int32
	Active bool
}

// tmplPrereqView is one requirement line under a row.
type tmplPrereqView struct {
	Name  string
	Level string // Roman, as players read skill levels
}

// tmplRowView is one saved row as the editor shows it: one level of
// one skill. Prereqs holds what must sit earlier in the list (the
// same skill's previous level, or the level-1 prerequisites) with
// names resolved, and PreAttr the same list as "id:level" tokens —
// the enhancement script's preview data for dependency-aware drop
// lines.
type tmplRowView struct {
	SkillID    int64
	Name       string
	Rank       string // "Rank 2", blank without skill meta
	Level      int
	LevelRoman string
	LevelHTML  template.HTML
	Prereqs    []tmplPrereqView
	PreAttr    string
}

// skillTemplatesView is the editor's data: the account's list, the
// selected template's rows, and both export flavours ready for the
// dialog's copy boxes.
type skillTemplatesView struct {
	Templates  []tmplSummaryView
	ID         int64
	Name       string
	Revision   int64
	Rows       []tmplRowView
	HasRows    bool
	ExportText map[string]string // format key -> text, in render order
	Formats    []tmplExportFormat
	GraphReady bool
	Message    string
	// Add-search state (the page's GET form): the query as typed,
	// the spell-corrected query when nothing matched, and the hits.
	SearchQuery   string
	SearchFix     string
	SearchResults []tmplSearchView
	// Problems holds a refusal's lines (import reports one per bad
	// line); Message carries the same text joined for flashes.
	Problems []string
}

type tmplExportFormat struct {
	Key   string
	Label string
	Text  string
}

// tmplSearchView is one skill in the add-search results table.
type tmplSearchView struct {
	SkillID   int64
	Name      string
	RankLabel string
}

// PageDataTmpl is skilltemplates.html's data.
type PageDataTmpl struct {
	module.ShellData
	Templates *skillTemplatesView
	Error     string
}

// Shell returns the embedded ShellData pointer for render.
func (p *PageDataTmpl) Shell() *module.ShellData { return &p.ShellData }

// ---------------------------------------------------------------------------
// Page.
// ---------------------------------------------------------------------------

func (app *plans) handleSkillTemplates(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageDataTmpl{ShellData: app.deps.PageShell(ctx)}
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		app.deps.Render(ctx, w, http.StatusOK, "skilltemplates.html", data)
		return
	}
	view, err := app.templatesPageView(ctx, userID, requestedTemplateID(r))
	if err != nil {
		logging.Errorf("skill templates: page for user %d: %v", userID, err)
		data.Error = "Could not load skill templates; check the server log."
	}
	view.SearchQuery = r.URL.Query().Get("tq")
	if view.SearchQuery != "" && view.ID != 0 {
		view.SearchResults, view.SearchFix = app.tmplSkillSearch(ctx, view.SearchQuery)
	}
	data.Templates = view
	app.deps.Render(ctx, w, http.StatusOK, "skilltemplates.html", data)
}

// requestedTemplateID reads ?template=; 0 means "not given".
func requestedTemplateID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.URL.Query().Get("template"), 10, 64)
	return id
}

// templatesPageView loads the list and the selected template's rows.
// With no selection the newest template opens; with none at all the
// page shows the create form.
func (app *plans) templatesPageView(ctx context.Context, userID, want int64) (*skillTemplatesView, error) {
	view := &skillTemplatesView{ExportText: map[string]string{}}
	rows, err := app.queries.ListSkillTemplates(ctx, userID)
	if err != nil {
		return view, err
	}
	_, graphReady := sdeGraphReady(ctx, app.queries)
	view.GraphReady = graphReady
	if len(rows) == 0 {
		return view, nil
	}
	view.Templates = make([]tmplSummaryView, 0, len(rows))
	selected := rows[0]
	for _, row := range rows {
		if want != 0 && row.ID == want {
			selected = row
		}
		view.Templates = append(view.Templates, tmplSummaryView{ID: row.ID, Name: row.Name, Items: row.Items})
	}
	for i := range view.Templates {
		view.Templates[i].Active = view.Templates[i].ID == selected.ID
	}
	view.ID = selected.ID
	view.Name = selected.Name
	view.Revision = selected.Revision

	items, err := app.queries.ListSkillTemplateItems(ctx, selected.ID)
	if err != nil {
		return view, err
	}
	trs := make([]tmplRow, 0, len(items))
	for _, it := range items {
		trs = append(trs, tmplRow{SkillID: it.SkillTypeID, Level: int(it.TargetLevel)})
	}
	g := module.NewSDESkillGraph(ctx, app.queries, "skill templates")
	view.Rows = app.tmplRowViews(ctx, g, trs)
	view.HasRows = len(view.Rows) > 0
	rowNames := make(map[int64]string, len(view.Rows))
	for _, rv := range view.Rows {
		rowNames[rv.SkillID] = rv.Name
	}
	nameOf := func(id int64) string { return nameOrID(rowNames, id) }
	view.Formats = []tmplExportFormat{
		{Key: exportDefault, Label: "Default format", Text: exportText(trs, nameOf, exportDefault)},
		{Key: exportEVEMon, Label: "EVEMon format", Text: exportText(trs, nameOf, exportEVEMon)},
	}
	for _, f := range view.Formats {
		view.ExportText[f.Key] = f.Text
	}
	return view, nil
}

// sdeGraphReady reports whether the skill graph has data yet (the
// SDE import warms it).
func sdeGraphReady(ctx context.Context, q *db.Queries) (int64, bool) {
	n, err := q.CountSDESkillMeta(ctx)
	return n, err == nil && n > 0
}

// tmplSkillSearch answers the add box: the shared skills pool, with
// each hit's rank read from the skill graph. When nothing matches
// the query as typed but a spellfix does, the second result names
// the corrected query the rows answer.
func (app *plans) tmplSkillSearch(ctx context.Context, q string) ([]tmplSearchView, string) {
	hits := app.deps.SuggestTypes(ctx, q, "skills", 25)
	fix := ""
	if len(hits) == 0 {
		var ok bool
		fix, ok = app.deps.CorrectSearch(q)
		if !ok {
			return nil, ""
		}
		if hits = app.deps.SuggestTypes(ctx, fix, "skills", 25); len(hits) == 0 {
			return nil, ""
		}
	}
	g := module.NewSDESkillGraph(ctx, app.queries, "skill templates")
	out := make([]tmplSearchView, 0, len(hits))
	for _, hit := range hits {
		sv := tmplSearchView{SkillID: hit.ID, Name: hit.Name}
		if meta, ok := g.Meta(hit.ID); ok {
			sv.RankLabel = strconv.Itoa(int(meta.Rank))
		}
		out = append(out, sv)
	}
	return out, fix
}

// typeNamesResolved resolves display names from the shared name
// cache and fills any gap from the SDE type table: skill and type
// names are exactly what the static data carries, so a cold cache
// never leaves the page printing bare ids.
func (app *plans) typeNamesResolved(ctx context.Context, ids []int64) map[int64]string {
	names := app.deps.CachedTypeNames(ctx, ids)
	var missing []int64
	for _, id := range ids {
		if names[id] == "" {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		rows, err := app.queries.ListSDETypeNamesByIDs(ctx, missing)
		if err != nil {
			logging.Errorf("skill templates: sde names for %d types: %v", len(missing), err)
			return names
		}
		if names == nil {
			names = map[int64]string{}
		}
		for _, r := range rows {
			if names[r.TypeID] == "" {
				names[r.TypeID] = r.Name
			}
		}
	}
	return names
}

// tmplRowViews resolves names, ranks and requirement lines for a
// display order through the caches only.
func (app *plans) tmplRowViews(ctx context.Context, g skillplan.Graph, rows []tmplRow) []tmplRowView {
	ids := make([]int64, 0, len(rows)*2)
	for _, row := range rows {
		ids = append(ids, row.SkillID)
		for _, req := range rowReqs(g, row) {
			ids = append(ids, rowFromKey(req).SkillID)
		}
	}
	names := app.typeNamesResolved(ctx, ids)
	out := make([]tmplRowView, 0, len(rows))
	for _, row := range rows {
		rv := tmplRowView{
			SkillID:    row.SkillID,
			Name:       nameOrID(names, row.SkillID),
			Level:      row.Level,
			LevelRoman: esi.RomanLevel(row.Level),
			LevelHTML:  planLevels(0, row.Level),
		}
		if meta, ok := g.Meta(row.SkillID); ok {
			rv.Rank = fmt.Sprintf("Rank %d", int(meta.Rank))
		}
		var pre []string
		for _, req := range rowReqs(g, row) {
			need := rowFromKey(req)
			rv.Prereqs = append(rv.Prereqs, tmplPrereqView{Name: nameOrID(names, need.SkillID), Level: esi.RomanLevel(need.Level)})
			pre = append(pre, fmt.Sprintf("%d:%d", need.SkillID, need.Level))
		}
		rv.PreAttr = strings.Join(pre, " ")
		out = append(out, rv)
	}
	return out
}

// ---------------------------------------------------------------------------
// Create, rename, delete.
// ---------------------------------------------------------------------------

func (app *plans) handleSkillTemplateCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		app.deps.Flash(ctx, "Give the template a name first.")
		http.Redirect(w, r, "/skills/templates", http.StatusSeeOther)
		return
	}
	if len(name) > maxTemplateName {
		name = name[:maxTemplateName]
	}
	t, err := app.queries.CreateSkillTemplate(ctx, db.CreateSkillTemplateParams{UserID: userID, Name: name})
	if err != nil {
		logging.Errorf("skill templates: create for user %d: %v", userID, err)
		app.deps.Flash(ctx, "Could not create the template; check the server log.")
	} else {
		app.deps.Flash(ctx, fmt.Sprintf("Template “%s” created.", t.Name))
		http.Redirect(w, r, fmt.Sprintf("/skills/templates?template=%d", t.ID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/skills/templates", http.StatusSeeOther)
}

func (app *plans) handleSkillTemplateDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	id, _ := strconv.ParseInt(r.FormValue("template"), 10, 64)
	if err := app.queries.DeleteSkillTemplate(ctx, db.DeleteSkillTemplateParams{ID: id, UserID: userID}); err != nil {
		logging.Errorf("skill templates: delete %d for user %d: %v", id, userID, err)
		app.deps.Flash(ctx, "Could not delete the template; check the server log.")
	} else {
		app.deps.Flash(ctx, "Template deleted.")
	}
	http.Redirect(w, r, "/skills/templates", http.StatusSeeOther)
}

func (app *plans) handleSkillTemplateRename(w http.ResponseWriter, r *http.Request) {
	userID := app.deps.UserID(r.Context())
	id, _ := strconv.ParseInt(r.FormValue("template"), 10, 64)
	revision, _ := strconv.ParseInt(r.FormValue("revision"), 10, 64)
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len(name) > maxTemplateName {
		app.templateEdited(w, r, userID, id, revision, nil, "Give the template a name (80 characters at most).")
		return
	}
	apply := func(ctx context.Context, q *db.Queries, tmpl db.SkillTemplate, rows []tmplRow, g skillplan.Graph) (newRows []tmplRow, msg string, fail *tmplEditFailure) {
		if err := q.RenameSkillTemplate(ctx, db.RenameSkillTemplateParams{Name: name, ID: tmpl.ID, UserID: userID}); err != nil {
			return nil, "", &tmplEditFailure{http.StatusInternalServerError, "Could not rename the template; check the server log."}
		}
		return rows, fmt.Sprintf("Template renamed to “%s”.", name), nil
	}
	app.templateEdited(w, r, userID, id, revision, apply, "")
}

// ---------------------------------------------------------------------------
// The shared edit path.
// ---------------------------------------------------------------------------

// tmplEditFailure refuses an edit with an HTTP status and the reason
// to show the reader.
type tmplEditFailure struct {
	status int
	msg    string
}

// tmplApply is one editor operation: it reads the locked template
// and its rows and returns the rows the list should hold afterwards
// (nil keeps them as they are), a message for the reader, or a
// refusal. Refusal messages may carry "\n" to report one problem per
// line. It writes its own side effects (renames, deletes) through q,
// the transaction's queries.
type tmplApply func(ctx context.Context, q *db.Queries, tmpl db.SkillTemplate, rows []tmplRow, g skillplan.Graph) (newRows []tmplRow, msg string, fail *tmplEditFailure)

// templateEdited runs one edit and answers it: the fragment caller
// gets the refreshed rows (with the refusal inside, 409/422 when
// refused), the plain form post gets a redirect and a flash.
func (app *plans) templateEdited(w http.ResponseWriter, r *http.Request, userID, id, revision int64, apply tmplApply, preflight string) {
	ctx := r.Context()
	var (
		fail    *tmplEditFailure
		newRev  int64
		newRows []tmplRow
		msg     string
		tmpl    db.SkillTemplate
	)
	switch {
	case preflight != "":
		fail = &tmplEditFailure{http.StatusConflict, preflight}
	case id <= 0 || apply == nil:
		fail = &tmplEditFailure{http.StatusBadRequest, "No such template."}
	default:
		fail = app.runTemplateEdit(ctx, userID, id, revision, apply, &newRev, &newRows, &msg, &tmpl)
	}

	if fail == nil {
		fail = &tmplEditFailure{http.StatusOK, ""}
	}

	if !wantsFragment(r) {
		notice := msg
		if fail.status != http.StatusOK {
			notice = fail.msg
		}
		if notice != "" {
			app.deps.Flash(ctx, oneLine(notice))
		}
		back := "/skills/templates"
		if id > 0 {
			back = fmt.Sprintf("/skills/templates?template=%d", id)
		}
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	// The in-place caller: the refreshed rows fragment, carrying the
	// refusal when the edit was denied (and the current rows, so a
	// refused edit never blanks the list).
	view := &skillTemplatesView{ID: id, Name: tmpl.Name, Revision: newRev, Message: msg, Problems: problemsOf(fail, msg)}
	if newRows == nil {
		// Refused before the rows were read (preflight, a stale
		// revision on a foreign id): load what the template holds now.
		if t, err := app.queries.GetSkillTemplate(ctx, db.GetSkillTemplateParams{ID: id, UserID: userID}); err == nil {
			view.Name = t.Name
			if view.Revision == 0 {
				view.Revision = t.Revision
			}
			if items, err := app.queries.ListSkillTemplateItems(ctx, t.ID); err == nil {
				newRows = tmplRowsFromItems(items)
			}
		}
	}
	if newRows == nil {
		newRows = []tmplRow{}
	}
	g := module.NewSDESkillGraph(ctx, app.queries, "skill templates")
	view.Rows = app.tmplRowViews(ctx, g, newRows)
	view.HasRows = len(view.Rows) > 0
	app.deps.RenderFragmentStatus(w, fail.status, "skilltemplates.html", "template_rows", view)
}

// runTemplateEdit is the transaction: lock, revision-check, apply,
// rewrite, bump. It fills the out parameters on success (and on a
// revision mismatch, where it returns the current rows instead).
// runTemplateEdit is the transaction: lock, revision-check, apply,
// rewrite, bump, commit. It fills the out parameters on success (and
// on a revision mismatch, where it returns the current rows instead).
// Refusals roll the transaction back with it — nothing an apply
// touched may survive a denied edit.
func (app *plans) runTemplateEdit(ctx context.Context, userID, id, revision int64, apply tmplApply,
	newRev *int64, newRows *[]tmplRow, msg *string, tmpl *db.SkillTemplate) *tmplEditFailure {
	internal := &tmplEditFailure{http.StatusInternalServerError, "The edit did not save; check the server log."}
	tx, err := app.deps.PGPool().Begin(ctx)
	if err != nil {
		return &tmplEditFailure{http.StatusInternalServerError, "Could not open the template; try again."}
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a Commit above makes this a no-op
	q := app.queries.WithTx(tx)
	locked, err := q.LockSkillTemplate(ctx, db.LockSkillTemplateParams{ID: id, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return &tmplEditFailure{http.StatusNotFound, "No such template (or it belongs to another account). Reload the page."}
	}
	if err != nil {
		logging.Errorf("skill templates: lock template %d for user %d: %v", id, userID, err)
		return internal
	}
	*tmpl = locked
	items, err := q.ListSkillTemplateItems(ctx, locked.ID)
	if err != nil {
		logging.Errorf("skill templates: rows of template %d: %v", locked.ID, err)
		return internal
	}
	rows := tmplRowsFromItems(items)
	if revision != locked.Revision {
		*newRev = locked.Revision
		*newRows = rows
		return &tmplEditFailure{http.StatusConflict, "This template changed in another tab or by another edit; the list shown is the current one."}
	}
	g := module.NewSDESkillGraph(ctx, q, "skill templates")
	got, applyMsg, refusal := apply(ctx, q, locked, rows, g)
	if refusal != nil {
		*newRev = locked.Revision
		*newRows = rows
		return refusal
	}
	if got != nil {
		if err := writeTemplateRows(ctx, q, locked.ID, got); err != nil {
			logging.Errorf("skill templates: write rows of template %d: %v", locked.ID, err)
			return internal
		}
		*newRows = got
	} else {
		*newRows = rows
	}
	if err := q.BumpSkillTemplateRevision(ctx, locked.ID); err != nil {
		logging.Errorf("skill templates: bump revision of template %d: %v", locked.ID, err)
		return internal
	}
	*newRev = locked.Revision + 1
	*msg = applyMsg
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("skill templates: commit edit of template %d: %v", locked.ID, err)
		return internal
	}
	return nil
}

// problemsOf splits a refusal into display lines (empty for a
// success; the success message stays single-line).
func problemsOf(fail *tmplEditFailure, msg string) []string {
	if fail == nil || fail.status == http.StatusOK || fail.msg == "" {
		return nil
	}
	return strings.Split(fail.msg, "\n")
}

// oneLine folds a multi-line refusal for the flash channel.
func oneLine(msg string) string {
	return strings.Join(strings.Split(msg, "\n"), " ")
}

func tmplRowsFromItems(items []db.SkillTemplateItem) []tmplRow {
	rows := make([]tmplRow, 0, len(items))
	for _, it := range items {
		rows = append(rows, tmplRow{SkillID: it.SkillTypeID, Level: int(it.TargetLevel)})
	}
	return rows
}

// writeTemplateRows stores a complete list in display order: the
// template's rows are cleared and re-inserted with dense positions.
// The same skill's rows differ by level, so a pair-keyed upsert buys
// nothing a delete-and-insert does not.
func writeTemplateRows(ctx context.Context, q *db.Queries, templateID int64, rows []tmplRow) error {
	if err := q.DeleteSkillTemplateItemsAll(ctx, templateID); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	ids := make([]int64, len(rows))
	levels := make([]int64, len(rows))
	positions := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = row.SkillID
		levels[i] = int64(row.Level)
		positions[i] = int64(i)
	}
	return q.InsertSkillTemplateItems(ctx, db.InsertSkillTemplateItemsParams{
		TemplateID: templateID, SkillTypeIds: ids, TargetLevels: levels, Positions: positions,
	})
}

// formSkill reads a skill id field the suggestion box fills.
func formSkill(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.FormValue("skill"), 10, 64)
	return id
}

// formRow reads the (skill, level) pair one row's form carries.
func formRow(r *http.Request) (tmplRow, bool) {
	id, err := strconv.ParseInt(r.FormValue("skill"), 10, 64)
	level, err2 := strconv.Atoi(r.FormValue("level"))
	if err != nil || err2 != nil || id <= 0 || level < 1 || level > 5 {
		return tmplRow{}, false
	}
	return tmplRow{SkillID: id, Level: level}, true
}

func formRevision(r *http.Request) int64 {
	rev, _ := strconv.ParseInt(r.FormValue("revision"), 10, 64)
	return rev
}

// rowsByKeys maps a list back from row keys after a reorder, keeping
// each row's own level next to its name.
func rowsByKeys(keys []int64, byKey map[int64]tmplRow) []tmplRow {
	out := make([]tmplRow, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out
}

// ---------------------------------------------------------------------------
// Add and remove.
// ---------------------------------------------------------------------------

func (app *plans) handleSkillTemplateAdd(w http.ResponseWriter, r *http.Request) {
	userID := app.deps.UserID(r.Context())
	id, _ := strconv.ParseInt(r.FormValue("template"), 10, 64)
	skillID := formSkill(r)
	level, _ := strconv.Atoi(r.FormValue("level"))
	if level < 1 || level > 5 {
		level = 1
	}
	if skillID <= 0 {
		app.templateEdited(w, r, userID, id, formRevision(r), nil, "Pick a skill to add (start typing in the search box).")
		return
	}
	apply := func(ctx context.Context, q *db.Queries, tmpl db.SkillTemplate, rows []tmplRow, g skillplan.Graph) ([]tmplRow, string, *tmplEditFailure) {
		merged, added, err := mergeTemplate(g, rows, []tmplRow{{SkillID: skillID, Level: level}})
		if err != nil {
			return nil, "", &tmplEditFailure{http.StatusConflict, err.Error()}
		}
		msg := "Already in the list."
		if len(added) > 0 {
			msg = fmt.Sprintf("Added %d row%s (earlier levels and prerequisites included).", len(added), plural(len(added)))
		}
		return merged, msg, nil
	}
	app.templateEdited(w, r, userID, id, formRevision(r), apply, "")
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func (app *plans) handleSkillTemplateRemove(w http.ResponseWriter, r *http.Request) {
	userID := app.deps.UserID(r.Context())
	id, _ := strconv.ParseInt(r.FormValue("template"), 10, 64)
	victim, ok := formRow(r)
	if !ok {
		app.templateEdited(w, r, userID, id, formRevision(r), nil, "No row to remove.")
		return
	}
	apply := func(ctx context.Context, q *db.Queries, tmpl db.SkillTemplate, rows []tmplRow, g skillplan.Graph) ([]tmplRow, string, *tmplEditFailure) {
		blocked := removalBlockers(g, rows, victim)
		if len(blocked) > 0 {
			ids := make([]int64, 0, len(blocked))
			for _, b := range blocked {
				ids = append(ids, b.SkillID)
			}
			names := app.typeNamesResolved(ctx, ids)
			parts := make([]string, 0, len(blocked))
			for _, b := range blocked {
				parts = append(parts, fmt.Sprintf("%s %s", nameOrID(names, b.SkillID), esi.RomanLevel(b.Level)))
			}
			return nil, "", &tmplEditFailure{http.StatusConflict,
				fmt.Sprintf("Still needed by: %s. Remove those first.", strings.Join(parts, ", "))}
		}
		out := make([]tmplRow, 0, len(rows))
		for _, row := range rows {
			if rowKey(row) != rowKey(victim) {
				out = append(out, row)
			}
		}
		return out, "", nil
	}
	app.templateEdited(w, r, userID, id, formRevision(r), apply, "")
}

// ---------------------------------------------------------------------------
// Reorder (drag) and the no-JS arrow moves.
// ---------------------------------------------------------------------------

func (app *plans) handleSkillTemplateReorder(w http.ResponseWriter, r *http.Request) {
	userID := app.deps.UserID(r.Context())
	id, _ := strconv.ParseInt(r.FormValue("template"), 10, 64)

	// The no-JS arrows name one row (skill + level) and a direction;
	// the drag script names the dragged rows and the gap it lands at.
	var (
		moved []int64
		gap   int
		bad   string
	)
	if r.FormValue("skill") != "" {
		victim, ok := formRow(r)
		if !ok {
			bad = "No row to move."
		}
		dir := r.FormValue("dir")
		apply := func(ctx context.Context, q *db.Queries, tmpl db.SkillTemplate, rows []tmplRow, g skillplan.Graph) ([]tmplRow, string, *tmplEditFailure) {
			keys := rowKeys(rows)
			at := slices.Index(keys, rowKey(victim))
			if at < 0 {
				return nil, "", &tmplEditFailure{http.StatusConflict, "That row is no longer in the list."}
			}
			// Gap semantics (shared with the drag script): a gap
			// indexes every row, and the moved row lands after as
			// many rows as precede the gap. One earlier is the gap
			// just before its upper neighbour; one later is the gap
			// just past its lower one.
			gap := at - 1
			if gap < 0 {
				gap = 0
			}
			if dir == "down" {
				gap = at + 2
			}
			placed, why, ok := dropOrder(g, keys, []int64{rowKey(victim)}, gap)
			if !ok {
				return nil, "", &tmplEditFailure{http.StatusConflict, why}
			}
			return rowsByKeys(placed, rowsByKeyMap(rows)), "", nil
		}
		app.templateEdited(w, r, userID, id, formRevision(r), apply, bad)
		return
	}

	for _, part := range strings.Split(r.FormValue("moved"), ",") {
		skillTok, levelTok, has := strings.Cut(strings.TrimSpace(part), ":")
		if !has {
			bad = "That move arrived malformed; reload the page and try again."
			break
		}
		skillID, err := strconv.ParseInt(skillTok, 10, 64)
		level, err2 := strconv.Atoi(levelTok)
		if err != nil || err2 != nil || skillID <= 0 || level < 1 || level > 5 {
			bad = "That move arrived malformed; reload the page and try again."
			break
		}
		moved = append(moved, rowKey(tmplRow{SkillID: skillID, Level: level}))
	}
	if bad == "" {
		gap, _ = strconv.Atoi(r.FormValue("gap"))
		apply := func(ctx context.Context, q *db.Queries, tmpl db.SkillTemplate, rows []tmplRow, g skillplan.Graph) ([]tmplRow, string, *tmplEditFailure) {
			keys := rowKeys(rows)
			placed, why, ok := dropOrder(g, keys, moved, gap)
			if !ok {
				return nil, "", &tmplEditFailure{http.StatusConflict, why}
			}
			return rowsByKeys(placed, rowsByKeyMap(rows)), "", nil
		}
		app.templateEdited(w, r, userID, id, formRevision(r), apply, "")
		return
	}
	app.templateEdited(w, r, userID, id, formRevision(r), nil, bad)
}

func rowsByKeyMap(rows []tmplRow) map[int64]tmplRow {
	byKey := make(map[int64]tmplRow, len(rows))
	for _, row := range rows {
		byKey[rowKey(row)] = row
	}
	return byKey
}

// ---------------------------------------------------------------------------
// Import.
// ---------------------------------------------------------------------------

func (app *plans) handleSkillTemplateImport(w http.ResponseWriter, r *http.Request) {
	userID := app.deps.UserID(r.Context())
	id, _ := strconv.ParseInt(r.FormValue("template"), 10, 64)
	text := r.FormValue("text")
	apply := func(ctx context.Context, q *db.Queries, tmpl db.SkillTemplate, rows []tmplRow, g skillplan.Graph) ([]tmplRow, string, *tmplEditFailure) {
		entries, problems := parseImportText(text)
		if len(problems) > 0 {
			return nil, "", &tmplEditFailure{http.StatusUnprocessableEntity, strings.Join(problems, "\n")}
		}
		if len(entries) == 0 {
			return nil, "", &tmplEditFailure{http.StatusUnprocessableEntity, "There was nothing to import: each line names a skill and a level, like “Gunnery 4”."}
		}
		seeds, nameProblems := resolveImportNames(func(lowers []string) map[string][]int64 {
			rows, err := q.ListSDESkillsByExactNames(ctx, lowers)
			if err != nil {
				logging.Errorf("skill templates: import name lookup: %v", err)
				return nil
			}
			out := map[string][]int64{}
			for _, row := range rows {
				key := strings.ToLower(row.Name)
				out[key] = append(out[key], row.TypeID)
			}
			return out
		}, entries)
		if len(nameProblems) > 0 {
			return nil, "", &tmplEditFailure{http.StatusUnprocessableEntity, strings.Join(nameProblems, "\n")}
		}
		merged, added, err := mergeTemplate(g, rows, seeds)
		if err != nil {
			return nil, "", &tmplEditFailure{http.StatusConflict, err.Error()}
		}
		return merged, importSummary(len(entries), len(added)), nil
	}
	app.templateEdited(w, r, userID, id, formRevision(r), apply, "")
}

// importSummary words what an import did, count included: lines read
// and rows the list gained (a line spelling a level the list already
// had adds nothing; lower levels and prerequisites add rows of their
// own).
func importSummary(lines, addedRows int) string {
	switch {
	case addedRows == 0:
		return fmt.Sprintf("Imported %d lines; every row was already in the list.", lines)
	default:
		return fmt.Sprintf("Imported %d lines, adding %d row%s the list was missing (earlier levels and prerequisites).",
			lines, addedRows, plural(addedRows))
	}
}
