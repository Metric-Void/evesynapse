package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const defaultsPath = "/industry/blueprints/"

type originOption struct {
	ID      int64
	Name    string
	CanCopy bool
}

const maxDefaultBatchRows = 1000

// defaultEditRow is one saved rule shown in the staged editor table. Exact
// recipe rows have Scope==""; scoped rule rows have Scope set to a key from
// pipeline.BlueprintDefaultScopes().
type defaultEditRow struct {
	RecipeName  string
	ProductName string
	Scope       string
	Token       string
	Default     pipeline.BlueprintDefault
	Inventable  bool
	Origins     []originOption
}

type defaultsView struct {
	module.ShellData
	NewToken       string
	Rows           []defaultEditRow
	Scopes         []pipeline.BlueprintDefaultScope
	Defaults       []pipeline.BlueprintDefault
	Facilities     []db.UserIndustryFacility
	Selected       pipeline.BlueprintDefault
	FacilityID     int64
	Editing        bool
	Notice         string
	Search         string
	Matches        []recipeMatch
	RecipeNames    map[int64]string
	ProductNames   map[int64]string
	Origins        []originOption
	Decryptors     []pipeline.Decryptor
	OriginID       int64
	DecryptorID    int64
	Inventable     bool
	RecipeSelected bool
	Token          string
	Tokens         map[int64]string
}

func (v *defaultsView) Shell() *module.ShellData { return &v.ShellData }

func (p page) showDefaults(w http.ResponseWriter, r *http.Request) {
	p.renderDefaults(w, r, "", http.StatusOK)
}

type recipeDisplayInfo struct {
	ProductID   int64
	RecipeName  string
	ProductName string
	IsReaction  bool
}

func loadRecipeDisplayInfo(ctx context.Context, q recipeQuerier, ids []int64) (map[int64]recipeDisplayInfo, error) {
	out := make(map[int64]recipeDisplayInfo, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT b.blueprint_type_id,b.product_type_id,COALESCE(rt.name,''),COALESCE(pt.name,''),b.is_reaction
		FROM sde_blueprints b
		LEFT JOIN sde_types rt ON rt.type_id=b.blueprint_type_id
		LEFT JOIN sde_types pt ON pt.type_id=b.product_type_id
		WHERE b.blueprint_type_id=ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var info recipeDisplayInfo
		if err := rows.Scan(&id, &info.ProductID, &info.RecipeName, &info.ProductName, &info.IsReaction); err != nil {
			return nil, err
		}
		out[id] = info
	}
	return out, rows.Err()
}

func recipeFallbackName(kind string, id int64) string {
	if kind == "reaction" {
		return fmt.Sprintf("Formula #%d", id)
	}
	return fmt.Sprintf("Blueprint #%d", id)
}

func productFallbackName(id int64) string {
	if id > 0 {
		return fmt.Sprintf("Product #%d", id)
	}
	return "Unknown product"
}

// searchBlueprintRecipes searches stored product, blueprint and formula names.
// Planetary schematics are not blueprint defaults and are intentionally not
// offered here. Only published stored types are returned.
func searchBlueprintRecipes(ctx context.Context, q recipeQuerier, term string) ([]recipeMatch, error) {
	rows, err := q.Query(ctx, `SELECT b.product_type_id,pt.name,
		CASE WHEN b.is_reaction THEN 'reaction' ELSE 'blueprint' END AS kind,
		b.blueprint_type_id,
		NOT b.is_reaction AND EXISTS(SELECT 1 FROM sde_invention i
			JOIN sde_types origin ON origin.type_id=i.blueprint_type_id AND origin.published=1
			WHERE i.product_type_id=b.blueprint_type_id)
		FROM sde_blueprints b
		JOIN sde_types pt ON pt.type_id=b.product_type_id AND pt.published=1
		JOIN sde_types rt ON rt.type_id=b.blueprint_type_id AND rt.published=1
		WHERE strpos(lower(pt.name),lower($1))>0 OR strpos(lower(rt.name),lower($1))>0
		ORDER BY pt.name,b.product_type_id,b.is_reaction,b.blueprint_type_id LIMIT 30`, term)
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

func loadOriginTypeNames(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]string, error) {
	names := map[int64]string{}
	if len(ids) == 0 {
		return names, nil
	}
	rows, err := tx.Query(ctx, `SELECT type_id,name FROM sde_types WHERE type_id=ANY($1::bigint[])`, ids)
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
		names[id] = name
	}
	return names, rows.Err()
}

// loadOriginOptionsBatch resolves origin options for every requested recipe in
// one batched origins query plus one shared name/copyability lookup across all
// displayed origins. Per-recipe results and origin order match calling
// loadOriginOptions for each recipe.
func loadOriginOptionsBatch(ctx context.Context, tx pgx.Tx, recipeIDs []int64) (map[int64][]originOption, error) {
	out := make(map[int64][]originOption, len(recipeIDs))
	ids := make([]int64, 0, len(recipeIDs))
	seenRecipe := make(map[int64]bool, len(recipeIDs))
	for _, recipeID := range recipeIDs {
		if recipeID <= 0 {
			return nil, fmt.Errorf("invalid invented blueprint")
		}
		if seenRecipe[recipeID] {
			continue
		}
		seenRecipe[recipeID] = true
		ids = append(ids, recipeID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	originsByRecipe, err := pipeline.InventionOriginsBatch(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	originIDs := make([]int64, 0)
	seenOrigin := map[int64]bool{}
	for _, recipeID := range ids {
		for _, origin := range originsByRecipe[recipeID] {
			if !seenOrigin[origin.BlueprintID] {
				seenOrigin[origin.BlueprintID] = true
				originIDs = append(originIDs, origin.BlueprintID)
			}
		}
	}
	names, err := loadOriginTypeNames(ctx, tx, originIDs)
	if err != nil {
		return nil, err
	}
	copyable, err := loadOriginCopyable(ctx, tx, originIDs)
	if err != nil {
		return nil, err
	}
	for _, recipeID := range ids {
		origins := originsByRecipe[recipeID]
		if len(origins) == 0 {
			out[recipeID] = nil
			continue
		}
		options := make([]originOption, 0, len(origins))
		for _, origin := range origins {
			name := strings.TrimSpace(names[origin.BlueprintID])
			if name == "" {
				name = fmt.Sprintf("Blueprint #%d", origin.BlueprintID)
			}
			options = append(options, originOption{ID: origin.BlueprintID, Name: name, CanCopy: copyable[origin.BlueprintID]})
		}
		out[recipeID] = options
	}
	return out, nil
}

func loadOriginOptions(ctx context.Context, tx pgx.Tx, recipeID int64) ([]originOption, error) {
	options, err := loadOriginOptionsBatch(ctx, tx, []int64{recipeID})
	if err != nil {
		return nil, err
	}
	return options[recipeID], nil
}

// loadOriginCopyable reports whether each origin source is a non-relic
// blueprint with positive stored copying activity.
func loadOriginCopyable(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT t.type_id,
		COALESCE(t.group_id,0) <> 997 AND (
			EXISTS(SELECT 1 FROM sde_blueprints b WHERE b.blueprint_type_id=t.type_id AND NOT b.is_reaction AND b.copying_time_seconds > 0)
			OR EXISTS(SELECT 1 FROM sde_blueprint_activities a WHERE a.blueprint_type_id=t.type_id AND a.activity='copying' AND a.time > 0)
		)
		FROM sde_types t WHERE t.type_id=ANY($1::bigint[]) AND t.published=1`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var canCopy bool
		if err := rows.Scan(&id, &canCopy); err != nil {
			return nil, err
		}
		out[id] = canCopy
	}
	return out, rows.Err()
}

type defaultSearchOrigin struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	CanCopy bool   `json:"can_copy"`
}

type defaultSearchMatch struct {
	RecipeID    int64                 `json:"recipe_id"`
	Kind        string                `json:"kind"`
	ProductID   int64                 `json:"product_id"`
	ProductName string                `json:"product_name"`
	RecipeName  string                `json:"recipe_name"`
	Inventable  bool                  `json:"inventable"`
	Origins     []defaultSearchOrigin `json:"origins"`
	Saved       bool                  `json:"saved"`
	Token       string                `json:"token"`
}

type defaultSearchResponse struct {
	Query    string               `json:"query"`
	NewToken string               `json:"new_token"`
	Matches  []defaultSearchMatch `json:"matches"`
}

func defaultRuleKey(kind string, recipeID int64) string {
	return kind + "\x00" + strconv.FormatInt(recipeID, 10)
}

func defaultScopeMap() map[string]pipeline.BlueprintDefaultScope {
	scopes := pipeline.BlueprintDefaultScopes()
	out := make(map[string]pipeline.BlueprintDefaultScope, len(scopes))
	for _, scope := range scopes {
		if scope.Key != "" {
			out[scope.Key] = scope
		}
	}
	return out
}

// exactDefaultTokens reads the saved exact-recipe rules and returns their
// per-recipe optimistic tokens keyed by kind and recipe ID.
func (p page) exactDefaultTokens(ctx context.Context, user int64) (map[string]string, error) {
	rules, err := p.store.ListBlueprintDefaultRules(ctx, user)
	if err != nil {
		return nil, err
	}
	tokens := make(map[string]string, len(rules))
	for _, rule := range rules {
		if rule.Scope != "" {
			continue
		}
		d := rule.Default
		token := rule.Token
		if token == "" {
			token = pipeline.BlueprintDefaultToken(&d)
		}
		tokens[defaultRuleKey(d.RecipeKind, d.RecipeID)] = token
	}
	return tokens, nil
}

// searchDefaultsJSON serves the stored published blueprint/formula search as
// JSON for multi-add without a page reload. It never queries ESI.
func (p page) searchDefaultsJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := p.UserID(ctx)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(struct {
			Error string `json:"error"`
		}{Error: message})
	}
	if user <= 0 {
		fail(http.StatusUnauthorized, "Sign in required.")
		return
	}
	term := strings.TrimSpace(r.URL.Query().Get("find"))
	if len(term) < 2 || len(term) > 120 {
		fail(http.StatusBadRequest, "Enter 2–120 characters.")
		return
	}
	savedTokens, err := p.exactDefaultTokens(ctx, user)
	if err != nil {
		logging.Errorf("pipeline blueprint search tokens: %v", err)
		fail(http.StatusInternalServerError, "Could not search blueprints.")
		return
	}
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("pipeline blueprint search snapshot: %v", err)
		fail(http.StatusInternalServerError, "Could not search blueprints.")
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	found, err := searchBlueprintRecipes(ctx, tx, term)
	if err != nil {
		logging.Errorf("pipeline blueprint search: %v", err)
		fail(http.StatusInternalServerError, "Could not search blueprints.")
		return
	}
	ids := make([]int64, 0, len(found))
	for _, match := range found {
		ids = append(ids, match.RecipeID)
	}
	display, err := loadRecipeDisplayInfo(ctx, tx, ids)
	if err != nil {
		logging.Errorf("pipeline blueprint search names: %v", err)
		fail(http.StatusInternalServerError, "Could not search blueprints.")
		return
	}
	originRecipeIDs := make([]int64, 0)
	for _, match := range found {
		if match.Kind == "blueprint" && match.Inventable {
			originRecipeIDs = append(originRecipeIDs, match.RecipeID)
		}
	}
	originsByRecipe, err := loadOriginOptionsBatch(ctx, tx, originRecipeIDs)
	if err != nil {
		logging.Errorf("pipeline blueprint search origins: %v", err)
		fail(http.StatusInternalServerError, "Could not search blueprints.")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipeline blueprint search commit: %v", err)
		fail(http.StatusInternalServerError, "Could not search blueprints.")
		return
	}
	newToken := pipeline.BlueprintDefaultToken(nil)
	response := defaultSearchResponse{Query: term, NewToken: newToken, Matches: make([]defaultSearchMatch, 0, len(found))}
	for _, match := range found {
		info := display[match.RecipeID]
		recipeName := strings.TrimSpace(info.RecipeName)
		if recipeName == "" {
			recipeName = recipeFallbackName(match.Kind, match.RecipeID)
		}
		productName := strings.TrimSpace(match.Name)
		if productName == "" {
			productName = strings.TrimSpace(info.ProductName)
		}
		if productName == "" {
			productName = productFallbackName(info.ProductID)
		}
		origins := make([]defaultSearchOrigin, 0)
		if match.Kind == "blueprint" && match.Inventable {
			for _, origin := range originsByRecipe[match.RecipeID] {
				origins = append(origins, defaultSearchOrigin{ID: origin.ID, Name: origin.Name, CanCopy: origin.CanCopy})
			}
		}
		token, saved := savedTokens[defaultRuleKey(match.Kind, match.RecipeID)]
		if !saved {
			token = newToken
		}
		response.Matches = append(response.Matches, defaultSearchMatch{
			RecipeID: match.RecipeID, Kind: match.Kind, ProductID: match.ProductID,
			ProductName: productName, RecipeName: recipeName, Inventable: match.Inventable,
			Origins: origins, Saved: saved, Token: token,
		})
	}
	_ = json.NewEncoder(w).Encode(response)
}

func (p page) renderDefaults(w http.ResponseWriter, r *http.Request, notice string, status int) {
	ctx := r.Context()
	user := p.UserID(ctx)
	query := r.URL.Query()
	if strings.EqualFold(strings.TrimSpace(query.Get("format")), "json") {
		p.searchDefaultsJSON(w, r)
		return
	}
	if user <= 0 {
		http.Error(w, "Sign in required.", http.StatusUnauthorized)
		return
	}
	rules, err := p.store.ListBlueprintDefaultRules(ctx, user)
	if err != nil {
		logging.Errorf("pipeline blueprint settings: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
	defaults := make([]pipeline.BlueprintDefault, 0, len(rules))
	exactTokens := make(map[string]string, len(rules))
	for _, rule := range rules {
		if rule.Scope != "" {
			continue
		}
		d := rule.Default
		defaults = append(defaults, d)
		token := rule.Token
		if token == "" {
			token = pipeline.BlueprintDefaultToken(&d)
		}
		exactTokens[defaultRuleKey(d.RecipeKind, d.RecipeID)] = token
	}
	sort.SliceStable(defaults, func(i, j int) bool {
		if defaults[i].RecipeKind != defaults[j].RecipeKind {
			return defaults[i].RecipeKind < defaults[j].RecipeKind
		}
		return defaults[i].RecipeID < defaults[j].RecipeID
	})
	facilities, err := p.DB().ListUserIndustryFacilities(ctx, user)
	if err != nil {
		logging.Errorf("pipeline blueprint facilities: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("pipeline blueprint settings snapshot: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	v := defaultsView{
		ShellData: p.PageShell(ctx), Defaults: defaults, Facilities: facilities, Notice: notice,
		NewToken:    pipeline.BlueprintDefaultToken(nil),
		Scopes:      pipeline.BlueprintDefaultScopes(),
		Selected:    pipeline.BlueprintDefault{RecipeKind: "blueprint", MakeProduct: true, MaxRunsPerLine: 1},
		RecipeNames: map[int64]string{}, ProductNames: map[int64]string{}, Tokens: map[int64]string{},
	}
	for i := range defaults {
		v.Tokens[defaults[i].RecipeID] = exactTokens[defaultRuleKey(defaults[i].RecipeKind, defaults[i].RecipeID)]
	}
	reRender := notice != "" && r.PostForm.Get("action") == "save"
	selectionQuery := query.Has("kind") || query.Has("recipe")
	if selectionQuery && !reRender {
		if len(query["kind"]) != 1 || len(query["recipe"]) != 1 {
			http.NotFound(w, r)
			return
		}
		kind := strings.TrimSpace(query.Get("kind"))
		id := positive(query.Get("recipe"))
		if id == 0 || (kind != "blueprint" && kind != "reaction") {
			http.NotFound(w, r)
			return
		}
		found := false
		for _, d := range defaults {
			if d.RecipeID == id && d.RecipeKind == kind {
				v.Selected, v.Editing, found = d, true, true
				break
			}
		}
		if !found {
			var isReaction bool
			err := tx.QueryRow(ctx, `SELECT b.is_reaction FROM sde_blueprints b
				JOIN sde_types rt ON rt.type_id=b.blueprint_type_id AND rt.published=1
				WHERE b.blueprint_type_id=$1`, id).Scan(&isReaction)
			if errors.Is(err, pgx.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				logging.Errorf("pipeline blueprint selection: %v", err)
				http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
				return
			}
			if (kind == "reaction") != isReaction {
				http.NotFound(w, r)
				return
			}
			v.Selected = pipeline.BlueprintDefault{RecipeKind: kind, RecipeID: id, MakeProduct: true, MaxRunsPerLine: 1}
		}
		v.RecipeSelected = true
	}
	if reRender {
		v.Selected.RecipeKind = r.PostForm.Get("kind")
		v.Selected.RecipeID = positive(r.PostForm.Get("recipe_id"))
		v.Selected.MakeProduct = r.PostForm.Get("make") == "make"
		if n, err := strconv.ParseInt(r.PostForm.Get("me"), 10, 32); err == nil {
			v.Selected.MaterialEfficiency = int32(n)
		}
		if n, err := strconv.ParseInt(r.PostForm.Get("te"), 10, 32); err == nil {
			v.Selected.TimeEfficiency = int32(n)
		}
		v.Selected.MaxRunsPerLine = positive(r.PostForm.Get("max_runs"))
		v.Selected.FacilityID, _ = optionalID(r.PostForm.Get("facility"))
		v.Selected.DecryptorTypeID, _ = optionalID(r.PostForm.Get("decryptor"))
		v.Selected.OriginID, _ = optionalID(r.PostForm.Get("origin"))
	}
	if v.Selected.FacilityID != nil {
		v.FacilityID = *v.Selected.FacilityID
	}
	if v.Selected.DecryptorTypeID != nil {
		v.DecryptorID = *v.Selected.DecryptorTypeID
	}
	if v.Selected.OriginID != nil {
		v.OriginID = *v.Selected.OriginID
	}
	v.Token = pipeline.BlueprintDefaultToken(nil)
	if token, ok := exactTokens[defaultRuleKey(v.Selected.RecipeKind, v.Selected.RecipeID)]; ok {
		v.Token = token
	}

	v.Search = strings.TrimSpace(query.Get("find"))
	if len(v.Search) >= 2 && len(v.Search) <= 120 {
		v.Matches, err = searchBlueprintRecipes(ctx, tx, v.Search)
		if err != nil {
			logging.Errorf("pipeline blueprint search: %v", err)
			http.Error(w, "Could not search blueprints.", http.StatusInternalServerError)
			return
		}
	}

	// Resolve stored names once for every recipe shown in the list, the
	// selected form recipe and search matches.
	ids := make([]int64, 0, len(defaults)+len(v.Matches)+1)
	seen := map[int64]bool{}
	kinds := map[int64]string{}
	addID := func(id int64, kind string) {
		if id <= 0 {
			return
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
		if kinds[id] == "" {
			kinds[id] = kind
		}
	}
	for _, d := range defaults {
		addID(d.RecipeID, d.RecipeKind)
	}
	if v.Selected.RecipeID > 0 && (v.Selected.RecipeKind == "blueprint" || v.Selected.RecipeKind == "reaction") {
		addID(v.Selected.RecipeID, v.Selected.RecipeKind)
	}
	for _, match := range v.Matches {
		addID(match.RecipeID, match.Kind)
	}
	display, err := loadRecipeDisplayInfo(ctx, tx, ids)
	if err != nil {
		logging.Errorf("pipeline blueprint names: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
	for _, id := range ids {
		info, ok := display[id]
		kind := kinds[id]
		if ok && strings.TrimSpace(info.RecipeName) != "" {
			v.RecipeNames[id] = info.RecipeName
		} else if kind != "" {
			v.RecipeNames[id] = recipeFallbackName(kind, id)
		}
		switch {
		case ok && strings.TrimSpace(info.ProductName) != "":
			v.ProductNames[id] = info.ProductName
		case ok && info.ProductID > 0:
			v.ProductNames[id] = productFallbackName(info.ProductID)
		default:
			v.ProductNames[id] = productFallbackName(0)
		}
	}
	for _, match := range v.Matches {
		if strings.TrimSpace(match.Name) != "" {
			v.ProductNames[match.RecipeID] = match.Name
		}
	}

	// Load invention origins for every displayed blueprint row in one batch
	// (no per-row SQL): saved default rows and the selected form recipe.
	originRecipes := make([]int64, 0, len(defaults)+1)
	seenOriginRecipe := make(map[int64]bool, len(defaults)+1)
	addOriginRecipe := func(kind string, id int64) {
		if kind != "blueprint" || id <= 0 || seenOriginRecipe[id] {
			return
		}
		seenOriginRecipe[id] = true
		originRecipes = append(originRecipes, id)
	}
	for _, d := range defaults {
		addOriginRecipe(d.RecipeKind, d.RecipeID)
	}
	if v.Selected.RecipeID > 0 && v.Selected.RecipeKind == "blueprint" {
		addOriginRecipe(v.Selected.RecipeKind, v.Selected.RecipeID)
	}
	originsByRecipe, err := loadOriginOptionsBatch(ctx, tx, originRecipes)
	if err != nil {
		logging.Errorf("pipeline blueprint origins: %v", err)
		http.Error(w, "Could not load invention settings.", http.StatusInternalServerError)
		return
	}

	selectedID := v.Selected.RecipeID
	selectedKind := v.Selected.RecipeKind
	if selectedID > 0 && (selectedKind == "blueprint" || selectedKind == "reaction") {
		if info, ok := display[selectedID]; ok && (selectedKind == "reaction") == info.IsReaction {
			v.RecipeSelected = true
			if selectedKind == "blueprint" {
				v.Origins = originsByRecipe[selectedID]
				v.Inventable = len(v.Origins) > 0
			}
		}
	}
	// Origin source names are useful on saved-default list rows that are not
	// the selected recipe as well as in the selected invention form.
	originIDs := map[int64]bool{}
	for _, origins := range originsByRecipe {
		for _, origin := range origins {
			if origin.ID <= 0 {
				continue
			}
			originIDs[origin.ID] = true
			name := strings.TrimSpace(origin.Name)
			if name == "" {
				name = fmt.Sprintf("Blueprint #%d", origin.ID)
			}
			v.RecipeNames[origin.ID] = name
		}
	}
	for _, d := range defaults {
		if d.OriginID != nil && *d.OriginID > 0 {
			originIDs[*d.OriginID] = true
		}
	}
	var missingOrigins []int64
	for id := range originIDs {
		if strings.TrimSpace(v.RecipeNames[id]) == "" {
			missingOrigins = append(missingOrigins, id)
		}
	}
	if len(missingOrigins) > 0 {
		names, err := loadOriginTypeNames(ctx, tx, missingOrigins)
		if err != nil {
			logging.Errorf("pipeline blueprint origin names: %v", err)
			http.Error(w, "Could not load invention settings.", http.StatusInternalServerError)
			return
		}
		for _, id := range missingOrigins {
			name := strings.TrimSpace(names[id])
			if name == "" {
				name = fmt.Sprintf("Blueprint #%d", id)
			}
			v.RecipeNames[id] = name
		}
	}

	// Load every published decryptor even when the page has no saved defaults
	// or inventable selection, so staged new rows and group defaults can offer
	// the full decryptor list without another request.
	decryptors, err := pipeline.Decryptors(ctx, tx)
	if err != nil {
		logging.Errorf("pipeline blueprint decryptors: %v", err)
	} else {
		v.Decryptors = decryptors
	}

	// Build the staged-edit rows for every saved rule. Exact rows carry
	// display names and batched invention origin choices; scoped rules keep
	// their scope key and backend token for removal/update.
	v.Rows = make([]defaultEditRow, 0, len(rules))
	for _, rule := range rules {
		row := defaultEditRow{Scope: rule.Scope, Token: rule.Token, Default: rule.Default}
		if rule.Scope == "" {
			d := rule.Default
			if row.Token == "" {
				row.Token = exactTokens[defaultRuleKey(d.RecipeKind, d.RecipeID)]
			}
			row.RecipeName = v.RecipeNames[d.RecipeID]
			row.ProductName = v.ProductNames[d.RecipeID]
			if d.RecipeKind == "blueprint" {
				row.Origins = originsByRecipe[d.RecipeID]
				row.Inventable = len(row.Origins) > 0
			}
		}
		v.Rows = append(v.Rows, row)
	}
	scopeRank := make(map[string]int, len(v.Scopes))
	for i, scope := range v.Scopes {
		scopeRank[scope.Key] = i
	}
	sort.SliceStable(v.Rows, func(i, j int) bool {
		left, right := v.Rows[i], v.Rows[j]
		leftExact, rightExact := left.Scope == "", right.Scope == ""
		if leftExact != rightExact {
			return leftExact
		}
		if leftExact {
			if left.Default.RecipeKind != right.Default.RecipeKind {
				return left.Default.RecipeKind < right.Default.RecipeKind
			}
			return left.Default.RecipeID < right.Default.RecipeID
		}
		leftRank, leftKnown := scopeRank[left.Scope]
		rightRank, rightKnown := scopeRank[right.Scope]
		if !leftKnown {
			leftRank = len(v.Scopes)
		}
		if !rightKnown {
			rightRank = len(v.Scopes)
		}
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		return left.Scope < right.Scope
	})

	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipeline blueprint settings commit: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
	p.Render(ctx, w, status, "pipeline_blueprints.html", &v)
}

// parseDefaultBatch parses one staged defaults batch form using indexed
// row.<N>.<field> names. Indices must be non-negative integers with no
// duplicate fields or duplicate targets.
func parseDefaultBatch(values url.Values) ([]pipeline.BlueprintDefaultChange, error) {
	type rowFields map[string]string
	rowsByIndex := map[int]rowFields{}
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
		if field == "" || strings.Contains(field, ".") {
			return nil, fmt.Errorf("invalid batch row field")
		}
		index, err := strconv.Atoi(indexText)
		if err != nil || index < 0 || strconv.Itoa(index) != indexText {
			return nil, fmt.Errorf("invalid batch row index")
		}
		if rowsByIndex[index] == nil {
			rowsByIndex[index] = rowFields{}
		}
		if _, exists := rowsByIndex[index][field]; exists || len(vals) != 1 {
			return nil, fmt.Errorf("duplicate batch field")
		}
		rowsByIndex[index][field] = strings.TrimSpace(vals[0])
	}
	if len(rowsByIndex) == 0 || len(rowsByIndex) > maxDefaultBatchRows {
		return nil, fmt.Errorf("invalid batch size")
	}
	indices := make([]int, 0, len(rowsByIndex))
	for index := range rowsByIndex {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	scopes := defaultScopeMap()
	changes := make([]pipeline.BlueprintDefaultChange, 0, len(indices))
	seen := make(map[string]bool, len(indices))
	for _, index := range indices {
		fields := rowsByIndex[index]
		scope := fields["scope"]
		kind := fields["kind"]
		var recipeID int64
		if raw := fields["recipe_id"]; raw != "" {
			parsed, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || parsed < 0 {
				return nil, fmt.Errorf("invalid recipe ID")
			}
			recipeID = parsed
		}
		effectiveKind := kind
		scoped := scope != ""
		if !scoped {
			if kind != "blueprint" && kind != "reaction" {
				return nil, fmt.Errorf("invalid recipe kind")
			}
			if recipeID <= 0 {
				return nil, fmt.Errorf("invalid recipe ID")
			}
		} else {
			scopeRule, ok := scopes[scope]
			if !ok {
				return nil, fmt.Errorf("invalid default scope")
			}
			// Scoped rules are stored without a recipe kind or ID; the
			// template may submit the scope's kind or an empty kind.
			if kind != "" && kind != scopeRule.Kind {
				return nil, fmt.Errorf("default scope kind mismatch")
			}
			if recipeID != 0 {
				return nil, fmt.Errorf("scoped default must not name a recipe")
			}
			effectiveKind = scopeRule.Kind
		}
		token := fields["settings_token"]
		if token == "" {
			token = pipeline.BlueprintDefaultToken(nil)
		}
		if len(token) > 256 {
			return nil, fmt.Errorf("invalid settings token")
		}
		remove := false
		if raw, ok := fields["remove"]; ok {
			switch strings.ToLower(raw) {
			case "", "0", "false", "off":
			case "1", "true", "on", "yes":
				remove = true
			default:
				return nil, fmt.Errorf("invalid row action")
			}
		}
		key := scope + "\x00" + kind + "\x00" + strconv.FormatInt(recipeID, 10)
		if scoped {
			key = scope
		}
		if seen[key] {
			return nil, fmt.Errorf("duplicate default row")
		}
		seen[key] = true
		defaultKind, defaultRecipeID := kind, recipeID
		if scoped {
			// Match the backend's normalized scoped rule shape so tokens
			// computed over the stored Default stay consistent.
			defaultKind, defaultRecipeID = "", 0
		}
		if remove {
			changes = append(changes, pipeline.BlueprintDefaultChange{
				Default: pipeline.BlueprintDefault{RecipeKind: defaultKind, RecipeID: defaultRecipeID},
				Scope:   scope, Token: token, Remove: true,
			})
			continue
		}
		makeChoice := fields["make"]
		if makeChoice != "make" && makeChoice != "buy" {
			return nil, fmt.Errorf("invalid make/buy")
		}
		me, err := strconv.ParseInt(fields["me"], 10, 32)
		if err != nil || me < 0 || me > 10 {
			return nil, fmt.Errorf("invalid material efficiency")
		}
		te, err := strconv.ParseInt(fields["te"], 10, 32)
		if err != nil || te < 0 || te > 20 {
			return nil, fmt.Errorf("invalid time efficiency")
		}
		if effectiveKind == "reaction" && (me != 0 || te != 0) {
			return nil, fmt.Errorf("reaction efficiency must be zero")
		}
		maxRuns := positive(fields["max_runs"])
		if maxRuns <= 0 {
			return nil, fmt.Errorf("invalid maximum runs")
		}
		facility, err := optionalID(fields["facility"])
		if err != nil {
			return nil, err
		}
		origin, err := optionalID(fields["origin"])
		if err != nil {
			return nil, err
		}
		decryptor, err := optionalID(fields["decryptor"])
		if err != nil {
			return nil, err
		}
		if effectiveKind == "reaction" && (origin != nil || decryptor != nil) {
			return nil, fmt.Errorf("reaction invention choices do not apply")
		}
		changes = append(changes, pipeline.BlueprintDefaultChange{
			Default: pipeline.BlueprintDefault{
				RecipeKind: defaultKind, RecipeID: defaultRecipeID, MakeProduct: makeChoice == "make",
				MaterialEfficiency: int32(me), TimeEfficiency: int32(te), MaxRunsPerLine: maxRuns,
				FacilityID: facility, DecryptorTypeID: decryptor, OriginID: origin,
			},
			Scope: scope, Token: token,
		})
	}
	return changes, nil
}

func optionalID(raw string) (*int64, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	id := positive(raw)
	if id == 0 {
		return nil, fmt.Errorf("invalid ID")
	}
	return &id, nil
}

func (p page) saveDefaults(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ctx, user := r.Context(), p.UserID(r.Context())
	if user <= 0 {
		http.Error(w, "Sign in required.", http.StatusUnauthorized)
		return
	}
	id, kind := positive(r.PostForm.Get("recipe_id")), r.PostForm.Get("kind")
	token := strings.TrimSpace(r.PostForm.Get("settings_token"))
	var err error
	switch r.PostForm.Get("action") {
	case "batch":
		var changes []pipeline.BlueprintDefaultChange
		changes, err = parseDefaultBatch(r.PostForm)
		if err == nil {
			if len(changes) == 0 {
				err = fmt.Errorf("empty defaults batch")
			} else {
				err = p.store.SaveBlueprintDefaults(ctx, user, changes)
			}
		}
	case "save":
		var me, te int64
		me, err = strconv.ParseInt(r.PostForm.Get("me"), 10, 32)
		if err != nil {
			break
		}
		te, err = strconv.ParseInt(r.PostForm.Get("te"), 10, 32)
		if err != nil {
			break
		}
		var facility, decryptor, origin *int64
		facility, err = optionalID(r.PostForm.Get("facility"))
		if err != nil {
			break
		}
		decryptor, err = optionalID(r.PostForm.Get("decryptor"))
		if err != nil {
			break
		}
		origin, err = optionalID(r.PostForm.Get("origin"))
		if err != nil {
			break
		}
		makeChoice := r.PostForm.Get("make")
		if makeChoice != "make" && makeChoice != "buy" {
			err = fmt.Errorf("invalid make/buy")
			break
		}
		err = p.store.SaveBlueprintDefaultWithToken(ctx, user, pipeline.BlueprintDefault{
			RecipeKind: kind, RecipeID: id, MakeProduct: makeChoice == "make",
			MaterialEfficiency: int32(me), TimeEfficiency: int32(te), MaxRunsPerLine: positive(r.PostForm.Get("max_runs")),
			FacilityID: facility, DecryptorTypeID: decryptor, OriginID: origin,
		}, token)
	case "delete":
		err = p.store.DeleteBlueprintDefaultWithToken(ctx, user, kind, id, token)
	default:
		http.Error(w, "Invalid action.", http.StatusBadRequest)
		return
	}
	if err != nil {
		notice := "Could not save these settings. Check the recipe, values, invention choices, facility ownership and eligibility."
		if errors.Is(err, pipeline.ErrConflict) {
			notice = "Settings conflict: these settings changed in another tab. Review them and try again."
		}
		p.renderDefaults(w, r, notice, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, defaultsPath, http.StatusSeeOther)
}
