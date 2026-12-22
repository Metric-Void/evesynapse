package pipelines

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const materialsPath = pagePath + "materials/"

// materialSources is the fixed option order shown by the Materials editor.
var materialSources = []string{"sell", "buy", "estimated", "fixed"}

func validMaterialSource(source string) bool {
	for _, candidate := range materialSources {
		if source == candidate {
			return true
		}
	}
	return false
}

type materialRuleView struct {
	TypeID    int64
	Name      string
	IsDefault bool
	Saved     bool
	Removed   bool
	Source    string
	Fixed     string
	Percent   string
	Courier   bool
}

type materialsView struct {
	module.ShellData
	Revision int64
	Rows     []materialRuleView
	Notice   string
	Search   string
}

func (v *materialsView) Shell() *module.ShellData { return &v.ShellData }

func formatMaterialNumber(value float64) string {
	if value == 0 {
		return "0"
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func materialRuleViewOf(typeID int64, name string, rule pipeline.MaterialRule, saved bool) materialRuleView {
	source := rule.Source
	if !validMaterialSource(source) {
		source = "sell"
	}
	fixed := ""
	if source == "fixed" {
		fixed = formatMaterialNumber(rule.Fixed)
	}
	row := materialRuleView{
		TypeID:  typeID,
		Name:    name,
		Saved:   saved,
		Source:  source,
		Fixed:   fixed,
		Percent: formatMaterialNumber(rule.Percent),
		Courier: rule.Courier,
	}
	if typeID == 0 {
		row.IsDefault, row.Saved = true, true
		row.Name = "Default"
	}
	return row
}

func (p page) loadMaterialsView(ctx context.Context, tx pgx.Tx, user int64) (*materialsView, error) {
	settings, err := p.store.LoadMaterialSettings(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	return p.materialsViewFromSettings(ctx, tx, settings)
}

func (p page) materialsViewFromSettings(ctx context.Context, tx pgx.Tx, settings pipeline.MaterialSettings) (*materialsView, error) {
	ids := make([]int64, 0, len(settings.Overrides))
	for id := range settings.Overrides {
		ids = append(ids, id)
	}
	names, err := loadTypeNames(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := strings.ToLower(strings.TrimSpace(names[ids[i]])), strings.ToLower(strings.TrimSpace(names[ids[j]]))
		if a != b {
			return a < b
		}
		return ids[i] < ids[j]
	})
	rows := make([]materialRuleView, 0, len(ids)+1)
	rows = append(rows, materialRuleViewOf(0, "Default", settings.Default, true))
	for _, id := range ids {
		name := strings.TrimSpace(names[id])
		if name == "" {
			name = "Unavailable material"
		}
		rows = append(rows, materialRuleViewOf(id, name, settings.Overrides[id], true))
	}
	return &materialsView{ShellData: p.PageShell(ctx), Revision: settings.Revision, Rows: rows}, nil
}

func applyMaterialDraft(view *materialsView, draft *materialRuleView) {
	if draft == nil || len(view.Rows) == 0 {
		return
	}
	if draft.TypeID == 0 {
		defaultRow := view.Rows[0]
		draft.Name, draft.IsDefault, draft.Saved = "Default", true, true
		if !validMaterialSource(draft.Source) {
			draft.Source = defaultRow.Source
		}
		view.Rows[0] = *draft
		return
	}
	for i := 1; i < len(view.Rows); i++ {
		if view.Rows[i].TypeID != draft.TypeID {
			continue
		}
		existing := view.Rows[i]
		draft.Name, draft.Saved = existing.Name, existing.Saved
		if !validMaterialSource(draft.Source) {
			draft.Source = existing.Source
		}
		view.Rows[i] = *draft
		return
	}
	if !draft.Saved {
		if strings.TrimSpace(draft.Name) == "" {
			draft.Name = "Unavailable material"
		}
		rows := make([]materialRuleView, 0, len(view.Rows)+1)
		rows = append(rows, view.Rows[0], *draft)
		rows = append(rows, view.Rows[1:]...)
		view.Rows = rows
	}
}

func (p page) renderMaterials(w http.ResponseWriter, r *http.Request, notice string, status int,
	draft *materialRuleView, search string,
) {
	ctx := r.Context()
	user := p.UserID(ctx)
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("pipeline materials settings snapshot: %v", err)
		http.Error(w, "Could not load material settings.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	view, err := p.loadMaterialsView(ctx, tx, user)
	if err != nil {
		logging.Errorf("pipeline materials settings: %v", err)
		http.Error(w, "Could not load material settings.", http.StatusInternalServerError)
		return
	}
	applyMaterialDraft(view, draft)
	view.Notice, view.Search = notice, search
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipeline materials settings commit: %v", err)
		http.Error(w, "Could not load material settings.", http.StatusInternalServerError)
		return
	}
	p.Render(ctx, w, status, "pipeline_materials.html", view)
}

func (p page) showMaterials(w http.ResponseWriter, r *http.Request) {
	if p.UserID(r.Context()) <= 0 {
		http.Error(w, "Sign in required.", http.StatusUnauthorized)
		return
	}
	p.renderMaterials(w, r, "", http.StatusOK, nil, "")
}

func parseMaterialRevision(values url.Values) (int64, error) {
	raw, err := singleFormValue(values, "revision")
	if err != nil {
		return 0, err
	}
	revision := positive(raw)
	if revision <= 0 {
		return 0, fmt.Errorf("invalid revision")
	}
	return revision, nil
}

func parseMaterialNumber(raw string) (float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, fmt.Errorf("missing number")
	}
	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, fmt.Errorf("invalid number")
	}
	if value == 0 {
		return 0, nil // avoid negative zero
	}
	return value, nil
}

func parseMaterialRuleForm(values url.Values) (pipeline.MaterialRule, error) {
	sourceRaw, err := singleFormValue(values, "source")
	if err != nil {
		return pipeline.MaterialRule{}, fmt.Errorf("invalid price source")
	}
	source := strings.TrimSpace(sourceRaw)
	if !validMaterialSource(source) {
		return pipeline.MaterialRule{}, fmt.Errorf("invalid price source")
	}
	percentRaw, err := singleFormValue(values, "percentage")
	if err != nil {
		return pipeline.MaterialRule{}, fmt.Errorf("invalid percentage")
	}
	percent, err := parseMaterialNumber(percentRaw)
	if err != nil {
		return pipeline.MaterialRule{}, fmt.Errorf("invalid percentage")
	}
	var fixed float64
	if rawList, ok := values["fixed"]; ok {
		if len(rawList) != 1 {
			return pipeline.MaterialRule{}, fmt.Errorf("invalid fixed price")
		}
		raw := strings.TrimSpace(rawList[0])
		if raw != "" || source == "fixed" {
			if raw == "" {
				return pipeline.MaterialRule{}, fmt.Errorf("fixed price requires an explicit amount")
			}
			fixed, err = parseMaterialNumber(raw)
			if err != nil {
				return pipeline.MaterialRule{}, fmt.Errorf("invalid fixed price")
			}
		}
	} else if source == "fixed" {
		return pipeline.MaterialRule{}, fmt.Errorf("fixed price requires an explicit amount")
	}
	if source != "fixed" {
		fixed = 0
	}
	courier, err := optionalSwitch(values, "courier")
	if err != nil {
		return pipeline.MaterialRule{}, fmt.Errorf("invalid courier choice")
	}
	return pipeline.MaterialRule{Source: source, Fixed: fixed, Percent: percent, Courier: courier}, nil
}

func materialFormDraft(values url.Values, typeID int64) *materialRuleView {
	row := &materialRuleView{
		TypeID:  typeID,
		Source:  strings.TrimSpace(values.Get("source")),
		Fixed:   values.Get("fixed"),
		Percent: values.Get("percentage"),
	}
	if courier, err := optionalSwitch(values, "courier"); err == nil {
		row.Courier = courier
	}
	return row
}

func materialPublishedType(ctx context.Context, tx pgx.Tx, typeID int64) (string, bool, error) {
	if typeID <= 0 {
		return "", false, nil
	}
	var name string
	err := tx.QueryRow(ctx, `SELECT COALESCE(name,'') FROM sde_types
		WHERE type_id=$1 AND published=1`, typeID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return name, true, nil
}

func resolveMaterialType(ctx context.Context, tx pgx.Tx, rawID, rawSearch string) (int64, string, error) {
	if rawID = strings.TrimSpace(rawID); rawID != "" {
		id := positive(rawID)
		if id == 0 {
			return 0, "", fmt.Errorf("invalid material type")
		}
		name, ok, err := materialPublishedType(ctx, tx, id)
		if err != nil {
			return 0, "", err
		}
		if ok {
			return id, name, nil
		}
		return 0, "", fmt.Errorf("material type is unavailable")
	}
	search := strings.TrimSpace(rawSearch)
	if len(search) < 1 || len(search) > 120 {
		return 0, "", fmt.Errorf("invalid material search")
	}
	if id := positive(search); id > 0 {
		name, ok, err := materialPublishedType(ctx, tx, id)
		if err != nil {
			return 0, "", err
		}
		if ok {
			return id, name, nil
		}
	}
	for _, pattern := range []struct {
		sql  string
		args []any
	}{
		{`SELECT type_id,COALESCE(name,'') FROM sde_types
			WHERE published=1 AND lower(name)=lower($1) ORDER BY type_id LIMIT 2`, []any{search}},
		{`SELECT type_id,COALESCE(name,'') FROM sde_types
			WHERE published=1 AND strpos(lower(name),lower($1))>0
			ORDER BY length(name),type_id LIMIT 2`, []any{search}},
	} {
		rows, err := tx.Query(ctx, pattern.sql, pattern.args...)
		if err != nil {
			return 0, "", err
		}
		var ids []int64
		var names []string
		for rows.Next() {
			var id int64
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				rows.Close()
				return 0, "", err
			}
			ids, names = append(ids, id), append(names, name)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return 0, "", err
		}
		if len(ids) == 1 {
			return ids[0], names[0], nil
		}
		if len(ids) > 1 {
			return 0, "", fmt.Errorf("material search is ambiguous")
		}
	}
	return 0, "", fmt.Errorf("material type is unavailable")
}

func (p page) addMaterialOverride(w http.ResponseWriter, r *http.Request, user int64) {
	ctx := r.Context()
	rawTypeID := r.PostForm.Get("type_id")
	if len(r.PostForm["type_id"]) > 1 {
		p.renderMaterials(w, r, "Choose a published material type.", http.StatusBadRequest, nil, r.PostForm.Get("material"))
		return
	}
	search := strings.TrimSpace(r.PostForm.Get("material"))
	if len(r.PostForm["material"]) > 1 {
		p.renderMaterials(w, r, "Choose a published material type.", http.StatusBadRequest, nil, "")
		return
	}
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("pipeline materials add snapshot: %v", err)
		http.Error(w, "Could not load material settings.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	settings, err := p.store.LoadMaterialSettings(ctx, tx, user)
	if err != nil {
		logging.Errorf("pipeline materials add settings: %v", err)
		http.Error(w, "Could not load material settings.", http.StatusInternalServerError)
		return
	}
	typeID, name, err := resolveMaterialType(ctx, tx, rawTypeID, search)
	if err != nil {
		_ = tx.Commit(ctx)
		p.renderMaterials(w, r, "Choose a published material type.", http.StatusBadRequest, nil, search)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipeline materials add commit: %v", err)
		http.Error(w, "Could not load material settings.", http.StatusInternalServerError)
		return
	}
	if _, exists := settings.Overrides[typeID]; exists {
		p.renderMaterials(w, r, "This material already has an override.", http.StatusBadRequest, nil, search)
		return
	}
	draft := materialRuleViewOf(typeID, name, settings.Default, false)
	draft.Fixed = ""
	if draft.Source == "fixed" {
		draft.Fixed = formatMaterialNumber(settings.Default.Fixed)
	}
	p.renderMaterials(w, r, "", http.StatusOK, &draft, "")
}

const maxMaterialBatchRows = 1000

type materialBatchRaw struct {
	Index  int
	TypeID int64
	Remove bool
	Fields map[string]string
}

func parseMaterialBatchSwitch(raw string, present bool) (bool, error) {
	if !present {
		return false, nil
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false", "off":
		return false, nil
	case "1", "true", "on", "yes":
		return true, nil
	default:
		return false, fmt.Errorf("invalid row switch")
	}
}

// parseMaterialBatch reads the indexed row.* form fields posted by the
// Materials inline editor. Structural problems reject the whole batch; rule
// values are parsed and validated afterwards so a validation error can still
// preserve every posted draft row.
func parseMaterialBatch(values url.Values) ([]materialBatchRaw, error) {
	rowsByIndex := map[int]map[string]string{}
	allowed := map[string]bool{
		"type_id": true, "source": true, "fixed": true, "percentage": true,
		"courier": true, "remove": true,
	}
	for key, vals := range values {
		if !strings.HasPrefix(key, "row.") {
			continue
		}
		rest := strings.TrimPrefix(key, "row.")
		dot := strings.IndexByte(rest, '.')
		if dot <= 0 || dot == len(rest)-1 {
			return nil, fmt.Errorf("invalid batch row field")
		}
		indexText, field := rest[:dot], rest[dot+1:]
		if !allowed[field] || strings.Contains(field, ".") {
			return nil, fmt.Errorf("invalid batch row field")
		}
		index, err := strconv.Atoi(indexText)
		if err != nil || index < 0 || strconv.Itoa(index) != indexText {
			return nil, fmt.Errorf("invalid batch row index")
		}
		fields := rowsByIndex[index]
		if fields == nil {
			fields = map[string]string{}
			rowsByIndex[index] = fields
		}
		if _, exists := fields[field]; exists || len(vals) != 1 {
			return nil, fmt.Errorf("duplicate batch field")
		}
		fields[field] = vals[0]
	}
	if len(rowsByIndex) == 0 || len(rowsByIndex) > maxMaterialBatchRows {
		return nil, fmt.Errorf("invalid batch size")
	}
	indices := make([]int, 0, len(rowsByIndex))
	for index := range rowsByIndex {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	out := make([]materialBatchRaw, 0, len(indices))
	seen := make(map[int64]bool, len(indices))
	for _, index := range indices {
		fields := rowsByIndex[index]
		typeRaw, ok := fields["type_id"]
		if !ok {
			return nil, fmt.Errorf("missing batch row type")
		}
		typeText := strings.TrimSpace(typeRaw)
		typeID, err := strconv.ParseInt(typeText, 10, 64)
		if err != nil || typeID < 0 || strconv.FormatInt(typeID, 10) != typeText {
			return nil, fmt.Errorf("invalid batch row type")
		}
		remove, err := parseMaterialBatchSwitch(fields["remove"], func() bool { _, ok := fields["remove"]; return ok }())
		if err != nil {
			return nil, fmt.Errorf("invalid batch row action")
		}
		if remove && typeID == 0 {
			return nil, fmt.Errorf("default rule cannot be removed")
		}
		if seen[typeID] {
			return nil, fmt.Errorf("duplicate batch row type")
		}
		seen[typeID] = true
		out = append(out, materialBatchRaw{Index: index, TypeID: typeID, Remove: remove, Fields: fields})
	}
	return out, nil
}

func materialBatchRule(raw materialBatchRaw) (pipeline.MaterialRule, error) {
	vals := url.Values{}
	for _, field := range []string{"source", "fixed", "percentage", "courier"} {
		if value, ok := raw.Fields[field]; ok {
			vals.Set(field, value)
		}
	}
	return parseMaterialRuleForm(vals)
}

func loadPublishedMaterialNames(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	seen := make(map[int64]bool, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT type_id,COALESCE(name,'') FROM sde_types
		WHERE published=1 AND type_id=ANY($1::bigint[])`, unique)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

func materialBatchDraft(raw materialBatchRaw, existing *materialRuleView, publishedName string) materialRuleView {
	var draft materialRuleView
	if existing != nil {
		draft = *existing
		draft.Removed = raw.Remove
	} else {
		draft = materialRuleView{
			TypeID: raw.TypeID, Removed: raw.Remove,
			IsDefault: raw.TypeID == 0, Saved: raw.TypeID == 0,
		}
		if raw.TypeID == 0 {
			draft.Name = "Default"
		} else {
			draft.Name = strings.TrimSpace(publishedName)
		}
	}
	if !raw.Remove || existing == nil {
		source := strings.TrimSpace(raw.Fields["source"])
		if !validMaterialSource(source) {
			if existing != nil {
				source = existing.Source
			} else {
				source = "sell"
			}
		}
		draft.Source = source
		draft.Fixed = raw.Fields["fixed"]
		draft.Percent = raw.Fields["percentage"]
		if rawCourier, ok := raw.Fields["courier"]; ok {
			if courier, err := parseMaterialBatchSwitch(rawCourier, true); err == nil {
				draft.Courier = courier
			} else {
				draft.Courier = strings.TrimSpace(rawCourier) != "" && strings.TrimSpace(rawCourier) != "0"
			}
		} else {
			draft.Courier = false
		}
	}
	if strings.TrimSpace(draft.Name) == "" {
		draft.Name = "Unavailable material"
	}
	return draft
}

func applyMaterialDrafts(view *materialsView, drafts []materialRuleView) {
	if view == nil || len(drafts) == 0 || len(view.Rows) == 0 {
		return
	}
	byID := make(map[int64]materialRuleView, len(drafts))
	for _, draft := range drafts {
		byID[draft.TypeID] = draft
	}
	out := make([]materialRuleView, 0, len(view.Rows)+len(drafts))
	for _, existing := range view.Rows {
		draft, ok := byID[existing.TypeID]
		if !ok {
			out = append(out, existing)
			continue
		}
		if strings.TrimSpace(draft.Name) == "" || draft.Name == "Unavailable material" {
			draft.Name = existing.Name
		}
		if !validMaterialSource(draft.Source) {
			draft.Source = existing.Source
		}
		draft.IsDefault, draft.Saved = existing.IsDefault, existing.Saved
		out = append(out, draft)
		delete(byID, existing.TypeID)
	}
	for _, draft := range drafts {
		if _, ok := byID[draft.TypeID]; !ok || draft.TypeID == 0 {
			continue
		}
		if !validMaterialSource(draft.Source) {
			draft.Source = "sell"
		}
		if strings.TrimSpace(draft.Name) == "" {
			draft.Name = "Unavailable material"
		}
		draft.IsDefault, draft.Saved = false, false
		out = append(out, draft)
		delete(byID, draft.TypeID)
	}
	view.Rows = out
}

func (p page) saveMaterialBatch(w http.ResponseWriter, r *http.Request, user int64) {
	ctx := r.Context()
	revision, err := parseMaterialRevision(r.PostForm)
	if err != nil {
		p.renderMaterials(w, r, "Refresh the page and try again.", http.StatusBadRequest, nil, "")
		return
	}
	raws, err := parseMaterialBatch(r.PostForm)
	if err != nil {
		p.renderMaterials(w, r, "Could not read these material changes. Reload the page and try again.", http.StatusBadRequest, nil, "")
		return
	}
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("pipeline materials batch snapshot: %v", err)
		http.Error(w, "Could not save material settings.", http.StatusInternalServerError)
		return
	}
	settings, err := p.store.LoadMaterialSettings(ctx, tx, user)
	if err != nil {
		_ = tx.Rollback(ctx)
		logging.Errorf("pipeline materials batch settings: %v", err)
		http.Error(w, "Could not save material settings.", http.StatusInternalServerError)
		return
	}
	view, err := p.materialsViewFromSettings(ctx, tx, settings)
	if err != nil {
		_ = tx.Rollback(ctx)
		logging.Errorf("pipeline materials batch view: %v", err)
		http.Error(w, "Could not save material settings.", http.StatusInternalServerError)
		return
	}
	ids := make([]int64, 0, len(raws))
	for _, raw := range raws {
		if raw.TypeID > 0 {
			ids = append(ids, raw.TypeID)
		}
	}
	publishedNames, err := loadPublishedMaterialNames(ctx, tx, ids)
	if err != nil {
		_ = tx.Rollback(ctx)
		logging.Errorf("pipeline materials batch types: %v", err)
		http.Error(w, "Could not save material settings.", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipeline materials batch commit: %v", err)
		http.Error(w, "Could not save material settings.", http.StatusInternalServerError)
		return
	}
	existingById := make(map[int64]materialRuleView, len(view.Rows))
	for _, row := range view.Rows {
		existingById[row.TypeID] = row
	}
	drafts := make([]materialRuleView, 0, len(raws))
	rules := make(map[int64]*pipeline.MaterialRule)
	var validationErr error
	for _, raw := range raws {
		var existing *materialRuleView
		if current, ok := existingById[raw.TypeID]; ok {
			copy := current
			existing = &copy
		}
		drafts = append(drafts, materialBatchDraft(raw, existing, publishedNames[raw.TypeID]))
		if validationErr != nil {
			continue
		}
		if raw.Remove {
			rules[raw.TypeID] = nil
			continue
		}
		rule, err := materialBatchRule(raw)
		if err != nil {
			validationErr = err
			continue
		}
		if raw.TypeID > 0 {
			if _, ok := publishedNames[raw.TypeID]; !ok {
				validationErr = fmt.Errorf("material type is unavailable")
				continue
			}
			current, ok := settings.Overrides[raw.TypeID]
			if !ok || rule != current {
				copy := rule
				rules[raw.TypeID] = &copy
			}
		} else if rule != settings.Default {
			copy := rule
			rules[0] = &copy
		}
	}
	if validationErr != nil {
		applyMaterialDrafts(view, drafts)
		view.Notice = "Check the material types, price sources, fixed prices and percentages."
		view.Search = ""
		p.Render(ctx, w, http.StatusBadRequest, "pipeline_materials.html", view)
		return
	}
	if len(rules) == 0 {
		http.Redirect(w, r, materialsPath, http.StatusSeeOther)
		return
	}
	if err := p.store.SaveMaterialRules(ctx, user, revision, rules); err != nil {
		switch {
		case errors.Is(err, pipeline.ErrConflict):
			p.renderMaterials(w, r, "Material settings changed. Review them and try again.", http.StatusConflict, nil, "")
		case errors.Is(err, pipeline.ErrNotFound):
			p.renderMaterials(w, r, "Sign in again to save material settings.", http.StatusUnauthorized, nil, "")
		default:
			logging.Errorf("pipeline materials batch save: %v", err)
			applyMaterialDrafts(view, drafts)
			view.Notice = "Check the material types, price sources, fixed prices and percentages."
			view.Search = ""
			p.Render(ctx, w, http.StatusBadRequest, "pipeline_materials.html", view)
		}
		return
	}
	http.Redirect(w, r, materialsPath, http.StatusSeeOther)
}

func (p page) saveMaterial(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ctx, user := r.Context(), p.UserID(r.Context())
	if user <= 0 {
		http.Error(w, "Sign in required.", http.StatusUnauthorized)
		return
	}
	action, err := singleFormValue(r.PostForm, "action")
	if err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	switch strings.TrimSpace(action) {
	case "batch":
		p.saveMaterialBatch(w, r, user)
		return
	case "add":
		p.addMaterialOverride(w, r, user)
		return
	}
	if action != "save" && action != "remove" {
		http.Error(w, "Invalid action.", http.StatusBadRequest)
		return
	}
	revision, err := parseMaterialRevision(r.PostForm)
	if err != nil {
		p.renderMaterials(w, r, "Refresh the page and try again.", http.StatusBadRequest, nil, "")
		return
	}
	rawTypeID, err := singleFormValue(r.PostForm, "type_id")
	if err != nil {
		p.renderMaterials(w, r, "Choose a valid material type.", http.StatusBadRequest, nil, "")
		return
	}
	typeID := positive(strings.TrimSpace(rawTypeID))
	if typeID == 0 && strings.TrimSpace(rawTypeID) != "0" {
		p.renderMaterials(w, r, "Choose a valid material type.", http.StatusBadRequest, nil, "")
		return
	}

	// Validate saved material overrides against the published SDE in the
	// request's read snapshot. Removal only needs the positive stored type
	// ID so an override for a type later removed from the SDE can still be
	// cleared to inherit Default again.
	typeName := ""
	if typeID > 0 && action == "save" {
		tx, txErr := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if txErr != nil {
			logging.Errorf("pipeline materials type snapshot: %v", txErr)
			http.Error(w, "Could not save material settings.", http.StatusInternalServerError)
			return
		}
		var available bool
		typeName, available, err = materialPublishedType(ctx, tx, typeID)
		_ = tx.Rollback(ctx)
		if err != nil {
			logging.Errorf("pipeline materials type lookup: %v", err)
			http.Error(w, "Could not save material settings.", http.StatusInternalServerError)
			return
		}
		if !available {
			p.renderMaterials(w, r, "Choose a published material type.", http.StatusBadRequest, nil, "")
			return
		}
	}

	var rule *pipeline.MaterialRule
	draft := materialFormDraft(r.PostForm, typeID)
	draft.Name = typeName
	if action == "remove" {
		if typeID <= 0 {
			p.renderMaterials(w, r, "Choose a valid material type.", http.StatusBadRequest, nil, "")
			return
		}
	} else {
		parsed, parseErr := parseMaterialRuleForm(r.PostForm)
		if parseErr != nil {
			p.renderMaterials(w, r, "Check the price source, fixed price and percentage.", http.StatusBadRequest, draft, "")
			return
		}
		rule = &parsed
	}

	err = p.store.SaveMaterialRule(ctx, user, revision, typeID, rule)
	if err != nil {
		switch {
		case errors.Is(err, pipeline.ErrConflict):
			p.renderMaterials(w, r, "Material settings changed. Review them and try again.", http.StatusConflict, nil, "")
		case errors.Is(err, pipeline.ErrNotFound):
			p.renderMaterials(w, r, "Sign in again to save material settings.", http.StatusUnauthorized, nil, "")
		default:
			logging.Errorf("pipeline materials save: %v", err)
			if rule != nil {
				p.renderMaterials(w, r, "Check the price source, fixed price and percentage.", http.StatusBadRequest, draft, "")
			} else {
				p.renderMaterials(w, r, "Could not remove this override. Review the material settings and try again.", http.StatusBadRequest, nil, "")
			}
		}
		return
	}
	http.Redirect(w, r, materialsPath, http.StatusSeeOther)
}
