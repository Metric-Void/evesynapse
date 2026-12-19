package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const pagePath = "/industry/pipelines/"
const pageTemplate = "pipelines.html"

var Module = module.Module{
	ID: "pipelines", Title: "Pipelines",
	Requires: []string{}, Scopes: []module.Scope{},
	EnhanceScopes: []module.Scope{
		{Scope: "esi-assets.read_assets.v1", Unlocks: "Use selected personal hangars when stock integration is available."},
		{Scope: "esi-assets.read_corporation_assets.v1", Unlocks: "Use selected corporation hangars when stock integration is available."},
		{Scope: "esi-industry.read_character_jobs.v1", Unlocks: "Use selected personal industry jobs when production integration is available."},
		{Scope: "esi-industry.read_corporation_jobs.v1", Unlocks: "Use selected corporation jobs when production integration is available."},
	},
	Activities: []string{"industry"},
	Nav: []module.NavSection{{Section: "industry", Entries: []module.NavEntry{
		{Href: pagePath, Label: "Pipelines", After: "/industry/stock-watch/", Pages: []string{pageTemplate}},
		{Href: pagePath + "blueprints/", Label: "Blueprint Settings", After: "/industry/structures/", Pages: []string{"pipeline_blueprints.html"}},
		{Href: pagePath + "reprocessing/", Label: "Reprocessing Settings", After: pagePath + "blueprints/", Pages: []string{"pipeline_reprocessing.html"}},
		{Href: pagePath + "reactions/", Label: "Unrefined Reactions", After: pagePath + "reprocessing/", Pages: []string{"pipeline_reactions.html"}},
		{Href: pagePath + "hangars/", Label: "Pipeline Hangars", After: pagePath + "reactions/", Pages: []string{"pipeline_hangars.html"}},
	}}},
	Pages: []module.Page{{Template: pageTemplate, Section: "industry"}, {Template: "pipeline_blueprints.html", Section: "industry"}, {Template: "pipeline_reprocessing.html", Section: "industry"}, {Template: "pipeline_reactions.html", Section: "industry"}, {Template: "pipeline_hangars.html", Section: "industry"}},
	Routes: func(r chi.Router, d module.Deps) {
		p := page{Deps: d, store: pipeline.Store{Pool: d.PGPool()}}
		auth := r.With(d.RequireAuth())
		auth.Get(pagePath, p.show)
		auth.Post(pagePath, p.save)
		auth.Get(pagePath+"blueprints/", p.showDefaults)
		auth.Post(pagePath+"blueprints/", p.saveDefaults)
		auth.Get(pagePath+"reprocessing/", p.showReprocessing)
		auth.Post(pagePath+"reprocessing/", p.saveReprocessing)
		auth.Get(pagePath+"reactions/", p.showReactions)
		auth.Post(pagePath+"reactions/", p.saveReaction)
		auth.Get(pagePath+"search", p.searchRecipes)
		auth.Get(pagePath+"hangars/", p.showHangars)
		auth.Post(pagePath+"hangars/", p.saveHangars)
	},
}

func (p page) searchRecipes(w http.ResponseWriter, r *http.Request) {
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(term) < 2 || len(term) > 120 {
		http.Error(w, "Enter 2–120 characters.", http.StatusBadRequest)
		return
	}
	matches, err := p.findRecipes(r.Context(), term)
	if err != nil {
		logging.Errorf("pipelines: search recipes: %v", err)
		http.Error(w, "Could not search recipes.", http.StatusInternalServerError)
		return
	}
	if matches == nil {
		matches = []recipeMatch{}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(matches); err != nil {
		logging.Errorf("pipelines: write recipe search: %v", err)
	}
}

type page struct {
	module.Deps
	store pipeline.Store
}

type view struct {
	module.ShellData
	Revision   int64
	Jobs       []pipeline.Job
	Selected   pipeline.Job
	Targets    string
	Notice     string
	Name       string
	Mode       string
	Depth      string
	Search     string
	Matches    []recipeMatch
	Edit       bool
	TargetRows []targetFormRow
	PlanRows   []planRow
	PlanError  string
	Decryptors []pipeline.Decryptor
}

type targetFormRow struct {
	ProductID, Kind, RecipeID, Runs, Lines string
	ProductName                            string
	MaterialEfficiency                     string
	Decryptor                              string
	Inventable                             bool
	InventionSummary                       string
	DecryptorMissing                       bool
}

type recipeMatch struct {
	ProductID  int64
	Name       string
	Kind       string
	RecipeID   int64
	Inventable bool
}

func (v *view) Shell() *module.ShellData { return &v.ShellData }

func positive(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func targetText(targets []pipeline.Target) string {
	var lines []string
	for _, t := range targets {
		lines = append(lines, fmt.Sprintf("%d, %s, %d, %d, %d", t.ProductID, t.RecipeKind, t.RecipeID, t.RunsPerLine, t.Lines))
	}
	return strings.Join(lines, "\n")
}

func parseTargets(raw string) ([]pipeline.Target, error) {
	if len(raw) > 16000 {
		return nil, fmt.Errorf("target list is too long")
	}
	var targets []pipeline.Target
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) != 5 {
			return nil, fmt.Errorf("each target needs product ID, kind, recipe ID, runs and lines")
		}
		target := pipeline.Target{
			ProductID: positive(fields[0]), RecipeKind: strings.TrimSpace(fields[1]),
			RecipeID: positive(fields[2]), RunsPerLine: positive(fields[3]), Lines: positive(fields[4]),
		}
		if target.ProductID == 0 || target.RecipeID == 0 || target.RunsPerLine == 0 || target.Lines == 0 ||
			(target.RecipeKind != "blueprint" && target.RecipeKind != "reaction" && target.RecipeKind != "planetary") {
			return nil, fmt.Errorf("invalid target row")
		}
		targets = append(targets, target)
		if len(targets) > 100 {
			return nil, fmt.Errorf("at most 100 targets are allowed")
		}
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("add at least one target")
	}
	return targets, nil
}

func parseTargetFields(values map[string][]string) ([]pipeline.Target, error) {
	products, kinds, recipes := values["product_id"], values["recipe_kind"], values["recipe_id"]
	runs, lines := values["runs"], values["lines"]
	if len(products) != len(kinds) || len(products) != len(recipes) || len(products) != len(runs) || len(products) != len(lines) || len(products) > 100 {
		return nil, fmt.Errorf("invalid target rows")
	}
	var text []string
	for i := range products {
		if strings.TrimSpace(products[i]) == "" && strings.TrimSpace(recipes[i]) == "" {
			continue
		}
		text = append(text, strings.Join([]string{products[i], kinds[i], recipes[i], runs[i], lines[i]}, ","))
	}
	targets, err := parseTargets(strings.Join(text, "\n"))
	if err != nil {
		return nil, err
	}
	efficiencies := values["target_me"]
	decryptors := values["target_decryptor"]
	if len(efficiencies) != 0 && len(efficiencies) != len(products) {
		return nil, fmt.Errorf("invalid material efficiency rows")
	}
	if len(decryptors) != 0 && len(decryptors) != len(products) {
		return nil, fmt.Errorf("invalid decryptor rows")
	}
	targetIndex := 0
	for i := range products {
		if strings.TrimSpace(products[i]) == "" && strings.TrimSpace(recipes[i]) == "" {
			continue
		}
		if len(efficiencies) > 0 && strings.TrimSpace(efficiencies[i]) != "" {
			n, err := strconv.ParseInt(efficiencies[i], 10, 32)
			if err != nil || n < 0 || n > 10 || targets[targetIndex].RecipeKind != "blueprint" {
				return nil, fmt.Errorf("invalid target material efficiency")
			}
			me := int32(n)
			targets[targetIndex].MaterialEfficiency = &me
		}
		if len(decryptors) > 0 && strings.TrimSpace(decryptors[i]) != "" {
			n, err := strconv.ParseInt(decryptors[i], 10, 64)
			if err != nil || n < 0 || targets[targetIndex].RecipeKind != "blueprint" {
				return nil, fmt.Errorf("invalid target decryptor")
			}
			targets[targetIndex].DecryptorOverride = &n
		}
		targetIndex++
	}
	return targets, nil
}

func (p page) show(w http.ResponseWriter, r *http.Request) {
	p.render(w, r, "", http.StatusOK)
}

func (p page) render(w http.ResponseWriter, r *http.Request, notice string, status int) {
	revision, jobs, err := p.store.List(r.Context(), p.UserID(r.Context()))
	if err != nil {
		logging.Errorf("pipelines: load queue: %v", err)
		http.Error(w, "Could not load Pipelines.", http.StatusInternalServerError)
		return
	}
	v := view{ShellData: p.PageShell(r.Context()), Revision: revision, Jobs: jobs, Notice: notice, Mode: "build_new", Depth: "4"}
	id := positive(r.URL.Query().Get("job"))
	if id == 0 && r.URL.Query().Get("new") != "1" && len(jobs) > 0 && notice == "" {
		id = jobs[0].ID
	}
	if notice != "" && r.PostForm.Get("action") == "update" {
		id = positive(r.PostForm.Get("job_id"))
	}
	for _, job := range jobs {
		if job.ID == id {
			v.Selected = job
			v.Targets = targetText(job.Targets)
			v.Name, v.Mode, v.Depth = job.Name, job.Mode, strconv.Itoa(job.MaxDepth)
			break
		}
	}
	if id != 0 && v.Selected.ID == 0 {
		http.NotFound(w, r)
		return
	}
	if notice != "" && (r.PostForm.Get("action") == "create" || r.PostForm.Get("action") == "update") {
		v.Name, v.Mode, v.Depth = r.PostForm.Get("name"), r.PostForm.Get("mode"), r.PostForm.Get("depth")
		if len(r.PostForm.Get("targets")) <= 16000 {
			v.Targets = r.PostForm.Get("targets")
		}
	}
	v.Edit = v.Selected.ID == 0 || r.URL.Query().Get("edit") == "1" || notice != ""
	for _, t := range v.Selected.Targets {
		row := targetFormRow{
			ProductID: strconv.FormatInt(t.ProductID, 10), Kind: t.RecipeKind, RecipeID: strconv.FormatInt(t.RecipeID, 10),
			Runs: strconv.FormatInt(t.RunsPerLine, 10), Lines: strconv.FormatInt(t.Lines, 10),
		}
		if t.MaterialEfficiency != nil {
			row.MaterialEfficiency = strconv.FormatInt(int64(*t.MaterialEfficiency), 10)
		}
		if t.DecryptorOverride != nil {
			row.Decryptor = strconv.FormatInt(*t.DecryptorOverride, 10)
		}
		v.TargetRows = append(v.TargetRows, row)
	}
	if notice != "" && len(r.PostForm["product_id"]) > 0 {
		v.TargetRows = nil
		for i, product := range r.PostForm["product_id"] {
			if i >= len(r.PostForm["recipe_kind"]) || i >= len(r.PostForm["recipe_id"]) || i >= len(r.PostForm["runs"]) || i >= len(r.PostForm["lines"]) {
				break
			}
			row := targetFormRow{ProductID: product, Kind: r.PostForm["recipe_kind"][i], RecipeID: r.PostForm["recipe_id"][i], Runs: r.PostForm["runs"][i], Lines: r.PostForm["lines"][i]}
			if i < len(r.PostForm["target_me"]) {
				row.MaterialEfficiency = r.PostForm["target_me"][i]
			}
			if i < len(r.PostForm["target_decryptor"]) {
				row.Decryptor = r.PostForm["target_decryptor"][i]
			}
			v.TargetRows = append(v.TargetRows, row)
		}
	}
	var productIDs []int64
	for _, row := range v.TargetRows {
		if id := positive(row.ProductID); id > 0 {
			productIDs = append(productIDs, id)
		}
	}
	if len(productIDs) > 0 {
		typeRows, err := p.PGPool().Query(r.Context(), `SELECT type_id,name FROM sde_types WHERE type_id=ANY($1::bigint[])`, productIDs)
		if err != nil {
			http.Error(w, "Could not load target names.", http.StatusInternalServerError)
			return
		}
		names := map[int64]string{}
		for typeRows.Next() {
			var id int64
			var name string
			if err = typeRows.Scan(&id, &name); err != nil {
				break
			}
			names[id] = name
		}
		if err == nil {
			err = typeRows.Err()
		}
		typeRows.Close()
		if err != nil {
			http.Error(w, "Could not load target names.", http.StatusInternalServerError)
			return
		}
		for i := range v.TargetRows {
			v.TargetRows[i].ProductName = names[positive(v.TargetRows[i].ProductID)]
		}
	}
	tx, err := p.PGPool().BeginTx(r.Context(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		http.Error(w, "Could not load invention settings.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	v.Decryptors, err = pipeline.Decryptors(r.Context(), tx)
	if err != nil {
		logging.Errorf("pipeline decryptors: %v", err)
		v.Decryptors = nil
	}
	var copied struct {
		Blueprints []pipeline.BlueprintDefault `json:"blueprints"`
	}
	_ = json.Unmarshal(v.Selected.Defaults, &copied)
	for i := range v.TargetRows {
		if v.TargetRows[i].Decryptor != "" && v.TargetRows[i].Decryptor != "0" {
			v.TargetRows[i].DecryptorMissing = true
			for _, decryptor := range v.Decryptors {
				if strconv.FormatInt(decryptor.TypeID, 10) == v.TargetRows[i].Decryptor {
					v.TargetRows[i].DecryptorMissing = false
					break
				}
			}
		}
		id := positive(v.TargetRows[i].RecipeID)
		if id == 0 || v.TargetRows[i].Kind != "blueprint" {
			continue
		}
		origins, err := pipeline.InventionOrigins(r.Context(), tx, id)
		if err != nil {
			http.Error(w, "Could not load invention settings.", http.StatusInternalServerError)
			return
		}
		v.TargetRows[i].Inventable = len(origins) > 0
		if len(origins) == 0 || notice != "" || i >= len(v.Selected.Targets) {
			continue
		}
		if len(origins) != 1 {
			v.TargetRows[i].InventionSummary = "Multiple invention origins require selection; estimates are not yet available."
			continue
		}
		target := v.Selected.Targets[i]
		var chosen *int64
		if target.DecryptorOverride != nil {
			chosen = target.DecryptorOverride
		} else {
			for _, d := range copied.Blueprints {
				if d.RecipeKind == target.RecipeKind && d.RecipeID == target.RecipeID {
					chosen = d.DecryptorTypeID
					break
				}
			}
		}
		var decryptor *pipeline.Decryptor
		if chosen != nil && *chosen != 0 {
			for j := range v.Decryptors {
				if v.Decryptors[j].TypeID == *chosen {
					decryptor = &v.Decryptors[j]
					break
				}
			}
			if decryptor == nil {
				v.TargetRows[i].InventionSummary = "Saved decryptor data is unavailable."
				continue
			}
		}
		materials, err := pipeline.InventionMaterials(r.Context(), tx, origins[0].BlueprintID)
		if err != nil {
			v.TargetRows[i].InventionSummary = "Invention materials are unavailable."
			continue
		}
		plan, err := pipeline.PlanInvention(origins[0], decryptor, target.RunsPerLine*target.Lines, 1, materials)
		if err != nil {
			v.TargetRows[i].InventionSummary = "Invention estimate is unavailable."
			continue
		}
		v.TargetRows[i].InventionSummary = fmt.Sprintf("Estimated invention: %d attempts for %d copies (%d runs each), %.0f%% success per attempt before skills. Invention inputs are not yet included in the plan.",
			plan.Estimate.SuggestedAttempts, plan.Estimate.CopiesNeeded, plan.Estimate.RunsPerCopy, plan.Estimate.Probability*100)
	}
	for len(v.TargetRows) < 3 {
		v.TargetRows = append(v.TargetRows, targetFormRow{Kind: "blueprint", Runs: "1", Lines: "1"})
	}
	v.Search = strings.TrimSpace(r.URL.Query().Get("find"))
	if len(v.Search) >= 2 && len(v.Search) <= 120 {
		v.Matches, err = p.findRecipes(r.Context(), v.Search)
		if err != nil {
			logging.Errorf("pipelines: search recipes: %v", err)
			http.Error(w, "Could not search recipes.", http.StatusInternalServerError)
			return
		}
	}
	if v.Selected.ID != 0 {
		v.PlanRows, err = p.grossPlan(r.Context(), v.Selected)
		if err != nil {
			logging.Errorf("pipeline gross preview for job %d: %v", v.Selected.ID, err)
			v.PlanError = "Stored recipes are unavailable or incomplete. Review this job after the SDE finishes syncing."
		}
	}
	p.Render(r.Context(), w, status, pageTemplate, &v)
}

func (p page) findRecipes(ctx context.Context, term string) ([]recipeMatch, error) {
	rows, err := p.PGPool().Query(ctx, `SELECT product_id,name,kind,recipe_id,
		kind='blueprint' AND EXISTS(SELECT 1 FROM sde_invention i WHERE i.product_type_id=recipe_id) FROM (
		SELECT b.product_type_id AS product_id,t.name,
		       CASE WHEN b.is_reaction THEN 'reaction' ELSE 'blueprint' END AS kind,
		       b.blueprint_type_id AS recipe_id
		FROM sde_blueprints b
		JOIN sde_types t ON t.type_id=b.product_type_id AND t.published=1
		JOIN sde_types bp ON bp.type_id=b.blueprint_type_id AND bp.published=1
		WHERE strpos(lower(t.name),lower($1))>0
		UNION ALL
		SELECT st.type_id,t.name,'planetary',st.schematic_id
		FROM sde_schematic_types st JOIN sde_types t ON t.type_id=st.type_id AND t.published=1
		WHERE NOT st.is_input AND strpos(lower(t.name),lower($1))>0
	) matches ORDER BY name,product_id,kind,recipe_id LIMIT 30`, term)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var matches []recipeMatch
	for rows.Next() {
		var match recipeMatch
		if err := rows.Scan(&match.ProductID, &match.Name, &match.Kind, &match.RecipeID, &match.Inventable); err != nil {
			return nil, err
		}
		matches = append(matches, match)
	}
	return matches, rows.Err()
}

// validateRoutes reads every selected route from a single SDE snapshot. The
// persisted target definition still remains a user planning assumption.
func (p page) validateRoutes(ctx context.Context, targets []pipeline.Target) error {
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var routes []pipeline.Route
	for _, t := range targets {
		routes = append(routes, pipeline.Route{ProductID: t.ProductID, Kind: t.RecipeKind, RecipeID: t.RecipeID})
	}
	if _, err := pipeline.ResolveRoutes(ctx, tx, routes); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p page) save(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ctx, user := r.Context(), p.UserID(r.Context())
	revision, id := positive(r.PostForm.Get("revision")), positive(r.PostForm.Get("job_id"))
	action := r.PostForm.Get("action")
	var err error
	switch action {
	case "create", "update":
		var targets []pipeline.Target
		if len(r.PostForm["product_id"]) > 0 {
			targets, err = parseTargetFields(r.PostForm)
		} else {
			targets, err = parseTargets(r.PostForm.Get("targets"))
		}
		if err != nil {
			break
		}
		if err = p.validateRoutes(ctx, targets); err != nil {
			err = fmt.Errorf("could not validate the selected recipes against stored SDE data")
			break
		}
		// The legacy field is retained in storage for compatibility only.
		// Make/buy choices, not a depth limit, will control expansion.
		d := pipeline.Definition{Name: r.PostForm.Get("name"), Mode: r.PostForm.Get("mode"), MaxDepth: 32, Targets: targets}
		if action == "create" {
			id, err = p.store.Create(ctx, user, revision, d)
		} else {
			err = p.store.Update(ctx, user, revision, id, d)
		}
	case "delete":
		err = p.store.Delete(ctx, user, revision, id)
		id = 0
	case "make", "buy":
		product := positive(r.PostForm.Get("product_id"))
		var route *pipeline.Route
		if action == "make" {
			kind, value, ok := strings.Cut(r.PostForm.Get("recipe"), ":")
			if !ok || positive(value) == 0 {
				err = fmt.Errorf("invalid recipe selection")
				break
			}
			route = &pipeline.Route{ProductID: product, Kind: kind, RecipeID: positive(value)}
		}
		err = p.store.SetIntermediateRoute(ctx, user, revision, id, product, route)
	case "up", "down":
		var jobs []pipeline.Job
		_, jobs, err = p.store.List(ctx, user)
		if err != nil {
			break
		}
		ids := make([]int64, len(jobs))
		index := -1
		for i, job := range jobs {
			ids[i] = job.ID
			if job.ID == id {
				index = i
			}
		}
		next := index - 1
		if action == "down" {
			next = index + 1
		}
		if index < 0 || next < 0 || next >= len(ids) {
			err = pipeline.ErrNotFound
			break
		}
		ids[index], ids[next] = ids[next], ids[index]
		err = p.store.Reorder(ctx, user, revision, ids)
	default:
		http.Error(w, "Invalid action.", http.StatusBadRequest)
		return
	}
	if err != nil {
		notice := "Could not save the job. Check the fields and try again."
		if errors.Is(err, pipeline.ErrConflict) {
			notice = "The queue changed. Review it and try again."
		} else if errors.Is(err, pipeline.ErrNotFound) {
			notice = "That job is not available."
		}
		p.render(w, r, notice, http.StatusBadRequest)
		return
	}
	if (action == "make" || action == "buy") && r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(struct {
			Revision int64 `json:"revision"`
		}{Revision: revision + 1})
		return
	}
	url := pagePath
	if id > 0 {
		url += "?job=" + strconv.FormatInt(id, 10)
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}
