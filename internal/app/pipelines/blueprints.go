package pipelines

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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

type defaultsView struct {
	module.ShellData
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

func (p page) renderDefaults(w http.ResponseWriter, r *http.Request, notice string, status int) {
	ctx := r.Context()
	user := p.UserID(ctx)
	defaults, err := p.store.ListBlueprintDefaults(ctx, user)
	if err != nil {
		logging.Errorf("pipeline blueprint settings: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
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
		Selected:    pipeline.BlueprintDefault{RecipeKind: "blueprint", MakeProduct: true, MaxRunsPerLine: 1},
		RecipeNames: map[int64]string{}, ProductNames: map[int64]string{}, Tokens: map[int64]string{},
	}
	for i := range defaults {
		v.Tokens[defaults[i].RecipeID] = pipeline.BlueprintDefaultToken(&defaults[i])
	}
	query := r.URL.Query()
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
	for i := range defaults {
		if defaults[i].RecipeKind == v.Selected.RecipeKind && defaults[i].RecipeID == v.Selected.RecipeID {
			v.Token = pipeline.BlueprintDefaultToken(&defaults[i])
			break
		}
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

	selectedID := v.Selected.RecipeID
	selectedKind := v.Selected.RecipeKind
	if selectedID > 0 && (selectedKind == "blueprint" || selectedKind == "reaction") {
		if info, ok := display[selectedID]; ok && (selectedKind == "reaction") == info.IsReaction {
			v.RecipeSelected = true
			if selectedKind == "blueprint" {
				origins, err := loadOriginOptions(ctx, tx, selectedID)
				if err != nil {
					logging.Errorf("pipeline blueprint origins: %v", err)
					http.Error(w, "Could not load invention settings.", http.StatusInternalServerError)
					return
				}
				v.Origins = origins
				v.Inventable = len(origins) > 0
			}
		}
	}
	// Origin source names are useful on saved-default list rows that are not
	// the selected recipe as well as in the selected invention form.
	originIDs := map[int64]bool{}
	for _, origin := range v.Origins {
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

	needDecryptors := v.Inventable
	for _, d := range defaults {
		if d.DecryptorTypeID != nil && *d.DecryptorTypeID > 0 {
			needDecryptors = true
			break
		}
	}
	if needDecryptors {
		decryptors, err := pipeline.Decryptors(ctx, tx)
		if err != nil {
			logging.Errorf("pipeline blueprint decryptors: %v", err)
		} else {
			v.Decryptors = decryptors
		}
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipeline blueprint settings commit: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
	p.Render(ctx, w, status, "pipeline_blueprints.html", &v)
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
	id, kind := positive(r.PostForm.Get("recipe_id")), r.PostForm.Get("kind")
	token := strings.TrimSpace(r.PostForm.Get("settings_token"))
	var err error
	switch r.PostForm.Get("action") {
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
