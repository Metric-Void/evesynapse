package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const pagePath = "/industry/pipelines/"
const pageTemplate = "pipelines.html"

var Module = module.Module{
	ID: "pipelines", Title: "Pipelines",
	Requires: []string{}, Scopes: []module.Scope{},
	EnhanceScopes: []module.Scope{
		{Scope: "esi-assets.read_assets.v1", Unlocks: "Use selected personal hangars in pipeline stock and production."},
		{Scope: "esi-assets.read_corporation_assets.v1", Unlocks: "Use selected corporation hangars in pipeline stock and production."},
		{Scope: "esi-industry.read_character_jobs.v1", Unlocks: "Use selected personal industry jobs as pipeline production input."},
		{Scope: "esi-industry.read_corporation_jobs.v1", Unlocks: "Use selected corporation jobs as pipeline production input."},
	},
	Activities: []string{"industry"},
	Nav: []module.NavSection{{Section: "industry", Entries: []module.NavEntry{
		{Href: pagePath, Label: "Pipelines", After: "/industry/stock-watch/", Pages: []string{pageTemplate}},
		{Href: hangarsPath, Label: "Hangars", After: pagePath, Pages: []string{"pipeline_hangars.html"}},
		{Href: materialsPath, Label: "Materials", After: hangarsPath, Pages: []string{"pipeline_materials.html"}},
		{Href: gasPath, Label: "Gas", After: materialsPath, Pages: []string{"pipeline_gas.html"}},
		{Href: defaultsPath, Label: "Blueprints", After: gasPath, Pages: []string{"pipeline_blueprints.html"}},
		{Href: reprocessingPath, Label: "Reprocessing Settings", After: defaultsPath, Pages: []string{"pipeline_reprocessing.html"}},
		{Href: reactionsPath, Label: "Unrefined Reactions", After: reprocessingPath, Pages: []string{"pipeline_reactions.html"}},
	}}},
	Pages: []module.Page{
		{Template: pageTemplate, Section: "industry"},
		{Template: "pipeline_blueprints.html", Section: "industry"},
		{Template: "pipeline_reprocessing.html", Section: "industry"},
		{Template: "pipeline_reactions.html", Section: "industry"},
		{Template: "pipeline_hangars.html", Section: "industry"},
		{Template: "pipeline_materials.html", Section: "industry"},
		{Template: "pipeline_gas.html", Section: "industry"},
	},
	Routes: func(r chi.Router, d module.Deps) {
		p := page{Deps: d, store: pipeline.Store{Pool: d.PGPool(), ResolveSite: ResolveSite, ResolveInventionSite: ResolveInventionSite}}
		p.reservations = module.NewViewCache[pipeline.SavedPlanPool](time.Minute, 4)
		p.layouts = &pipeline.GrossLayoutCache{}
		auth := r.With(d.RequireAuth())
		auth.Get(pagePath, p.show)
		auth.Post(pagePath, p.save)
		auth.Post(pagePath+"optimize", p.optimize)
		auth.Get(materialsPath, p.showMaterials)
		auth.Post(materialsPath, p.saveMaterial)
		auth.Get(gasPath, p.showGas)
		auth.Post(gasPath, p.saveGas)
		auth.Get(defaultsPath, p.showDefaults)
		auth.Post(defaultsPath, p.saveDefaults)
		auth.Get(pagePath+"blueprints/", p.showDefaults)
		auth.Post(pagePath+"blueprints/", p.saveDefaults)
		auth.Get(reprocessingPath, p.showReprocessing)
		auth.Post(reprocessingPath, p.saveReprocessing)
		auth.Get(legacyReprocessingPath, p.showReprocessing)
		auth.Post(legacyReprocessingPath, p.saveReprocessing)
		auth.Get(reactionsPath, p.showReactions)
		auth.Post(reactionsPath, p.saveReaction)
		auth.Get(legacyReactionsPath, p.showReactions)
		auth.Post(legacyReactionsPath, p.saveReaction)
		auth.Get(pagePath+"search", p.searchRecipes)
		auth.Get(hangarsPath, p.showHangars)
		auth.Post(hangarsPath, p.saveHangars)
		auth.Get(legacyHangarsPath, p.showHangars)
		auth.Post(legacyHangarsPath, p.saveHangars)
	},
}

func (p page) searchRecipes(w http.ResponseWriter, r *http.Request) {
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(term) < 2 || len(term) > 120 {
		http.Error(w, "Enter 2–120 characters.", http.StatusBadRequest)
		return
	}
	query := r.URL.Query()
	var jobID int64
	if query.Has("job") {
		if len(query["job"]) != 1 {
			http.NotFound(w, r)
			return
		}
		jobID = positive(query["job"][0])
		if jobID == 0 {
			http.NotFound(w, r)
			return
		}
	}
	ctx, user := r.Context(), p.UserID(r.Context())
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("pipelines: search snapshot: %v", err)
		http.Error(w, "Could not search recipes.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var defaults []pipeline.BlueprintDefault
	if jobID > 0 {
		defaults, err = loadCopiedDefaults(ctx, tx, user, jobID)
		if errors.Is(err, pipeline.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
	} else {
		defaults, err = loadCurrentDefaults(ctx, tx, user)
	}
	if err != nil {
		logging.Errorf("pipelines: search defaults: %v", err)
		http.Error(w, "Could not search recipes.", http.StatusInternalServerError)
		return
	}
	matches, err := p.findRecipes(ctx, tx, term, defaultsByKey(defaults))
	if err != nil {
		logging.Errorf("pipelines: search recipes: %v", err)
		http.Error(w, "Could not search recipes.", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipelines: search commit: %v", err)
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
	store        pipeline.Store
	reservations *module.ViewCache[pipeline.SavedPlanPool]
	layouts      *pipeline.GrossLayoutCache
}

type view struct {
	module.ShellData
	Revision     int64
	Jobs         []pipeline.Job
	Selected     pipeline.Job
	View         string
	Progress     map[int64]progressSummary
	Lines        []lineView
	LineGroups   []lineGroup
	Steps        []stepView
	Name         string
	Mode         string
	JobNote      string
	Search       string
	Matches      []recipeMatch
	Edit         bool
	TargetRows   []targetFormRow
	PlanRows     []planRow
	PlanError    string
	Decryptors   []pipeline.Decryptor
	Facilities   []db.UserIndustryFacility
	Origins      []originOption
	ReapplyToken string
	Science      scienceView
	InventionOps []inventionOpView
	Profit       profitView
	SupplyNotes  []string
	PlanGroup    string
	PlanSort     string
	Preparation  preparationView
	Breakdown    breakdownView

	selectedLayout *pipeline.Layout
	supply         []pipeline.SupplyLot
}

type targetFormRow struct {
	ID                                     string
	ProductID, Kind, RecipeID, Runs, Lines string
	ProductName                            string
	MaterialEfficiency                     string
	TimeEfficiency                         string
	FacilityID                             string
	Decryptor                              string
	OriginID                               string
	ScienceMode                            string
	Origins                                []originOption
	Inventable                             bool
	InventionSummary                       string
	DecryptorMissing                       bool
	Card                                   targetCardView
}

type recipeMatch struct {
	ProductID  int64
	Name       string
	Kind       string
	RecipeID   int64
	Inventable bool
	MaxRuns    int64
	Origins    []originOption
}

func (v *view) Shell() *module.ShellData { return &v.ShellData }

func positive(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func validRecipeKind(kind string) bool {
	return kind == "blueprint" || kind == "reaction" || kind == "planetary"
}

func parseSiteRequest(values map[string][]string) (int64, int64, error) {
	if rawTargets, ok := values["target_id"]; ok {
		if len(rawTargets) != 1 {
			return 0, 0, fmt.Errorf("invalid site request")
		}
		trimmed := strings.TrimSpace(rawTargets[0])
		if trimmed != "" && trimmed != "0" {
			return 0, 0, fmt.Errorf("target-specific site override is not supported")
		}
	}
	products, facilities := values["product_id"], values["facility"]
	if len(products) != 1 || len(facilities) != 1 {
		return 0, 0, fmt.Errorf("invalid site request")
	}
	productID := positive(products[0])
	if productID == 0 {
		return 0, 0, fmt.Errorf("invalid site request")
	}
	rawFacility := strings.TrimSpace(facilities[0])
	if rawFacility == "" {
		return 0, 0, fmt.Errorf("invalid site request")
	}
	facilityID, err := strconv.ParseInt(rawFacility, 10, 64)
	if err != nil || facilityID < 0 {
		return 0, 0, fmt.Errorf("invalid site request")
	}
	return productID, facilityID, nil
}

func creatingJob(action string) bool {
	return action == "create" || action == "create_plan"
}

func parseQueueRequest(values map[string][]string) (int64, int64, string, error) {
	if len(values["revision"]) != 1 || len(values["action"]) != 1 {
		return 0, 0, "", fmt.Errorf("invalid queue request")
	}
	revision := positive(values["revision"][0])
	action := values["action"][0]
	if revision == 0 {
		return 0, 0, "", fmt.Errorf("invalid queue request")
	}
	if creatingJob(action) {
		// The editor form always includes a hidden job_id input; a new job or
		// plan must leave it empty and must never carry a saved job's ID.
		if ids := values["job_id"]; len(ids) > 1 || (len(ids) == 1 && strings.TrimSpace(ids[0]) != "") {
			return 0, 0, "", fmt.Errorf("invalid queue request")
		}
		return revision, 0, action, nil
	}
	if len(values["job_id"]) != 1 {
		return 0, 0, "", fmt.Errorf("invalid queue request")
	}
	jobID := positive(values["job_id"][0])
	if jobID == 0 {
		return 0, 0, "", fmt.Errorf("invalid queue request")
	}
	return revision, jobID, action, nil
}

// parseSelectedID reads the optional detail selection posted with queue
// mutations. An absent, empty or zero value means no explicit selection; any
// other value must be a single positive integer.
func parseSelectedID(values map[string][]string) (int64, error) {
	raw, ok := values["selected_id"]
	if !ok || len(raw) == 0 {
		return 0, nil
	}
	if len(raw) != 1 {
		return 0, fmt.Errorf("invalid selected job")
	}
	text := raw[0]
	if text == "" || text == "0" {
		return 0, nil
	}
	id, ok := strictPositive(text)
	if !ok {
		return 0, fmt.Errorf("invalid selected job")
	}
	return id, nil
}

func strictPositive(text string) (int64, bool) {
	if text == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != text {
		return 0, false
	}
	return n, true
}

// parseReorderPosition parses the one-based final queue index for a drag
// reorder. Repeated, non-positive, non-canonical or oversized values are
// rejected before any store lookup or write.
func parseReorderPosition(values map[string][]string) (int, error) {
	raw := values["position"]
	if len(raw) != 1 {
		return 0, fmt.Errorf("invalid queue position")
	}
	position, ok := strictPositive(raw[0])
	if !ok || position > math.MaxInt32 {
		return 0, fmt.Errorf("invalid queue position")
	}
	return int(position), nil
}

// ownedJob reports whether a job ID belongs to the account's loaded job list
// (queued or saved). It is used to validate optional detail selections before
// they can influence a redirect.
func ownedJob(jobs []pipeline.Job, id int64) bool {
	if id <= 0 {
		return false
	}
	for _, job := range jobs {
		if job.ID == id {
			return true
		}
	}
	return false
}

// reorderJobAtPosition moves id to the one-based final position among the
// exact queued IDs, after checking the queue revision. Out-of-range positions
// and IDs that are not queued for this account are rejected without changing
// the slice.
func reorderJobAtPosition(ids []int64, id int64, position int, currentRevision, expectedRevision int64) error {
	if currentRevision != expectedRevision {
		return pipeline.ErrConflict
	}
	index := slices.Index(ids, id)
	if index < 0 {
		return pipeline.ErrNotFound
	}
	target := position - 1
	if target < 0 || target >= len(ids) {
		return fmt.Errorf("invalid queue position")
	}
	moveQueueIndex(ids, index, target)
	return nil
}

// reorderJobs checks the posted queue revision before deciding whether the
// requested move is a boundary no-op. A stale move must report a conflict
// rather than an unavailable job just because the newer queue put it at the
// edge.
func reorderJobs(ids []int64, id int64, action string, currentRevision, expectedRevision int64) error {
	if currentRevision != expectedRevision {
		return pipeline.ErrConflict
	}
	if !moveJob(ids, id, action) {
		return pipeline.ErrNotFound
	}
	return nil
}

func moveJob(ids []int64, id int64, action string) bool {
	index := slices.Index(ids, id)
	if index < 0 {
		return false
	}
	next := index
	switch action {
	case "up":
		next = index - 1
	case "down":
		next = index + 1
	case "top":
		next = 0
	case "bottom":
		next = len(ids) - 1
	default:
		return false
	}
	if next < 0 || next >= len(ids) || next == index {
		return false
	}
	moveQueueIndex(ids, index, next)
	return true
}

func moveQueueIndex(ids []int64, index, next int) {
	id := ids[index]
	if next < index {
		copy(ids[next+1:index+1], ids[next:index])
	} else if next > index {
		copy(ids[index:next], ids[index+1:next+1])
	}
	ids[next] = id
}

func draftedTargetRows(values map[string][]string) []targetFormRow {
	products := values["product_id"]
	if len(products) == 0 || len(products) > 100 {
		return nil
	}
	at := func(name string, i int) string {
		if list := values[name]; i < len(list) {
			return list[i]
		}
		return ""
	}
	rows := make([]targetFormRow, 0, len(products))
	for i, product := range products {
		rows = append(rows, targetFormRow{
			ID: at("target_id", i), ProductID: product, Kind: at("recipe_kind", i), RecipeID: at("recipe_id", i),
			Runs: at("runs", i), Lines: at("lines", i), MaterialEfficiency: at("target_me", i),
			TimeEfficiency: at("target_te", i), FacilityID: at("target_facility", i),
			Decryptor: at("target_decryptor", i), OriginID: at("target_origin", i),
			ScienceMode: at("target_science_mode", i),
		})
	}
	return rows
}

// parseSaveChoices parses repeated choice fields for a batch Make/Buy save.
// Each value is either "productID:buy" or
// "productID:make:recipeKind:recipeID". Duplicate products and malformed
// values are rejected before any store write is attempted.
func parseSaveChoices(raw []string) ([]pipeline.IntermediateChoice, error) {
	if len(raw) == 0 || len(raw) > pipeline.MaxGrossNodes {
		return nil, fmt.Errorf("invalid make/buy choices")
	}
	seen := make(map[int64]bool, len(raw))
	choices := make([]pipeline.IntermediateChoice, 0, len(raw))
	for _, value := range raw {
		fields := strings.Split(strings.TrimSpace(value), ":")
		productID := positive(fields[0])
		if productID == 0 || seen[productID] {
			return nil, fmt.Errorf("invalid or duplicate make/buy choice")
		}
		seen[productID] = true
		switch {
		case len(fields) == 2 && strings.TrimSpace(fields[1]) == "buy":
			choices = append(choices, pipeline.IntermediateChoice{ProductID: productID})
		case len(fields) == 4 && strings.TrimSpace(fields[1]) == "make":
			kind := strings.TrimSpace(fields[2])
			recipeID := positive(fields[3])
			if !validRecipeKind(kind) || recipeID == 0 {
				return nil, fmt.Errorf("invalid recipe selection")
			}
			choices = append(choices, pipeline.IntermediateChoice{
				ProductID: productID,
				Route:     &pipeline.Route{ProductID: productID, Kind: kind, RecipeID: recipeID},
			})
		default:
			return nil, fmt.Errorf("invalid make/buy choice")
		}
	}
	return choices, nil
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
			target.RunsPerLine > math.MaxInt64/target.Lines || !validRecipeKind(target.RecipeKind) {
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
	ids := values["target_id"]
	if len(ids) != 0 && len(ids) != len(products) {
		return nil, fmt.Errorf("invalid target IDs")
	}
	efficiencies := values["target_me"]
	times := values["target_te"]
	facilities := values["target_facility"]
	decryptors := values["target_decryptor"]
	origins := values["target_origin"]
	scienceModes := values["target_science_mode"]
	if len(efficiencies) != 0 && len(efficiencies) != len(products) {
		return nil, fmt.Errorf("invalid material efficiency rows")
	}
	if len(times) != 0 && len(times) != len(products) {
		return nil, fmt.Errorf("invalid time efficiency rows")
	}
	if len(facilities) != 0 && len(facilities) != len(products) {
		return nil, fmt.Errorf("invalid facility rows")
	}
	if len(decryptors) != 0 && len(decryptors) != len(products) {
		return nil, fmt.Errorf("invalid decryptor rows")
	}
	if len(origins) != 0 && len(origins) != len(products) {
		return nil, fmt.Errorf("invalid origin rows")
	}
	if len(scienceModes) != 0 && len(scienceModes) != len(products) {
		return nil, fmt.Errorf("invalid science mode rows")
	}
	var targets []pipeline.Target
	seenIDs := make(map[int64]bool)
	for i := range products {
		var target pipeline.Target
		if len(ids) > 0 && strings.TrimSpace(ids[i]) != "" {
			target.ID = positive(ids[i])
			if target.ID == 0 {
				return nil, fmt.Errorf("invalid target ID")
			}
		}
		if strings.TrimSpace(products[i]) == "" && strings.TrimSpace(recipes[i]) == "" {
			if target.ID != 0 {
				return nil, fmt.Errorf("empty saved target")
			}
			continue
		}
		target.ProductID, target.RecipeKind, target.RecipeID = positive(products[i]), strings.TrimSpace(kinds[i]), positive(recipes[i])
		target.RunsPerLine, target.Lines = positive(runs[i]), positive(lines[i])
		if target.ProductID == 0 || target.RecipeID == 0 || target.RunsPerLine == 0 || target.Lines == 0 ||
			target.RunsPerLine > math.MaxInt64/target.Lines || !validRecipeKind(target.RecipeKind) {
			return nil, fmt.Errorf("invalid target row")
		}
		if target.ID != 0 {
			if seenIDs[target.ID] {
				return nil, fmt.Errorf("duplicate target ID")
			}
			seenIDs[target.ID] = true
		}
		if len(efficiencies) > 0 {
			me, err := parseOptionalInt32(efficiencies[i], 0, 10)
			if err != nil || (me != nil && target.RecipeKind != "blueprint") {
				return nil, fmt.Errorf("invalid target material efficiency")
			}
			target.MaterialEfficiency = me
		}
		if len(times) > 0 {
			te, err := parseOptionalInt32(times[i], 0, 20)
			if err != nil || (te != nil && target.RecipeKind != "blueprint") {
				return nil, fmt.Errorf("invalid target time efficiency")
			}
			target.TimeEfficiency = te
		}
		if len(facilities) > 0 {
			facility, err := parseOptionalInt64(facilities[i], 0)
			if err != nil || (facility != nil && target.RecipeKind == "planetary") {
				return nil, fmt.Errorf("invalid target facility")
			}
			target.FacilityID = facility
		}
		if len(decryptors) > 0 {
			decryptor, err := parseOptionalInt64(decryptors[i], 0)
			if err != nil || (decryptor != nil && target.RecipeKind != "blueprint") {
				return nil, fmt.Errorf("invalid target decryptor")
			}
			target.DecryptorOverride = decryptor
		}
		if len(origins) > 0 {
			origin, err := parseOptionalInt64(origins[i], 1)
			if err != nil || (origin != nil && target.RecipeKind != "blueprint") {
				return nil, fmt.Errorf("invalid target origin")
			}
			target.OriginID = origin
		}
		if len(scienceModes) > 0 {
			mode := strings.TrimSpace(scienceModes[i])
			if !validScienceMode(mode) || (mode != "" && target.RecipeKind != "blueprint") {
				return nil, fmt.Errorf("invalid target science mode")
			}
			target.ScienceMode = mode
		}
		targets = append(targets, target)
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("add at least one target")
	}
	return targets, nil
}

func (p page) show(w http.ResponseWriter, r *http.Request) {
	// The swap already has the prefetched HTML. This authenticated request
	// records view activity only; no plan or supply data is consumed.
	if r.Header.Get("X-Swap-Commit") == "1" {
		w.Header().Set("Cache-Control", "private, no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	p.render(w, r, "", http.StatusOK)
}

type pipelineQueueSupply interface {
	PipelineQueueSupply(ctx context.Context, userID int64) ([]pipeline.SupplyLot, []string, error)
}

// queueSupply reads the account's selected, converted stock and incoming pool
// through the optional app dependency. Unit-test deps without it simply run
// the queue with no supply, so gross/live behaviour stays deterministic.
func (p page) queueSupply(ctx context.Context, userID int64) ([]pipeline.SupplyLot, []string) {
	supplier, ok := p.Deps.(pipelineQueueSupply)
	if !ok || supplier == nil || userID <= 0 {
		return nil, nil
	}
	lots, notes, err := supplier.PipelineQueueSupply(ctx, userID)
	if err != nil {
		logging.Errorf("pipelines: load queue supply: %v", err)
		return nil, []string{"Could not load selected stock and incoming production; showing gross work."}
	}
	return append([]pipeline.SupplyLot(nil), lots...), append([]string(nil), notes...)
}

func (p page) render(w http.ResponseWriter, r *http.Request, notice string, status int) {
	w.Header().Set("Cache-Control", "private, no-store")
	p.store = memoizedStore(p.store)
	ctx := r.Context()
	supply, supplyNotes := p.queueSupply(ctx, p.UserID(ctx))
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		http.Error(w, "Could not load Pipelines.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// One request/transaction-local selection cache for the whole render:
	// queue projections, Plan/Breakdown plans and site pickers share preloaded
	// saved facilities, product classifications and SDE facts.
	ctx = industryfac.WithSelectionSession(ctx, industryfac.NewSelectionSession(tx))
	ctx = pipeline.WithGrossLayoutCache(ctx, p.layouts)
	ctx = pipeline.WithRouteProductPrefetcher(ctx, prefetchPipelineRouteProducts)
	revision, jobs, err := pipeline.ListJobs(ctx, tx, p.UserID(ctx))
	if err != nil {
		logging.Errorf("pipelines: load queue: %v", err)
		http.Error(w, "Could not load Pipelines.", http.StatusInternalServerError)
		return
	}
	shell := p.PageShell(ctx)
	if notice != "" {
		shell.Notice = notice
	}
	v := view{ShellData: shell, Revision: revision, Jobs: jobs, View: requestedView(r), Mode: "build_new",
		SupplyNotes: supplyNotes, PlanGroup: requestedPlanGroup(r), PlanSort: requestedPlanSort(r), supply: supply}
	id := positive(r.URL.Query().Get("job"))
	if r.URL.Query().Has("job") && (id == 0 || len(r.URL.Query()["job"]) != 1) {
		http.NotFound(w, r)
		return
	}
	if notice != "" && r.PostForm != nil && r.Method == http.MethodPost && !creatingJob(r.PostForm.Get("action")) {
		// Re-render the job a failed mutation targeted, so its plan and
		// draft stay in view instead of jumping to a new-job form. Queue
		// reorders and deletes carry the currently viewed job separately so a
		// failed mutation on a different row keeps the detail selection.
		if selected, parseErr := parseSelectedID(r.PostForm); parseErr == nil && selected > 0 {
			id = selected
		} else {
			id = positive(r.PostForm.Get("job_id"))
		}
	}
	if id == 0 && r.URL.Query().Get("new") != "1" && len(jobs) > 0 && notice == "" {
		id = jobs[0].ID
	}
	for _, job := range jobs {
		if job.ID == id {
			v.Selected = job
			v.Name, v.Mode = job.Name, job.Mode
			break
		}
	}
	if id != 0 && v.Selected.ID == 0 {
		if notice == "" {
			http.NotFound(w, r)
			return
		}
		// A forged or stale POST job ID must not reveal another account's
		// job or replace the draft with it.
		id = 0
	}
	if v.Selected.ID != 0 {
		v.JobNote = v.Selected.Note
	}
	if notice != "" {
		switch action := r.PostForm.Get("action"); {
		case creatingJob(action) || action == "update":
			v.Name, v.Mode = r.PostForm.Get("name"), r.PostForm.Get("mode")
			if note, ok := jobNoteFormValue(r.PostForm); ok {
				v.JobNote = note
			}
		case action == "job_note":
			if note, ok := jobNoteFormValue(r.PostForm); ok {
				v.JobNote = note
			}
		}
	}
	v.Edit = v.Selected.ID == 0 || r.URL.Query().Get("edit") == "1" || notice != ""
	for _, t := range v.Selected.Targets {
		row := targetFormRow{
			ID:        strconv.FormatInt(t.ID, 10),
			ProductID: strconv.FormatInt(t.ProductID, 10), Kind: t.RecipeKind, RecipeID: strconv.FormatInt(t.RecipeID, 10),
			Runs: strconv.FormatInt(t.RunsPerLine, 10), Lines: strconv.FormatInt(t.Lines, 10),
		}
		if t.MaterialEfficiency != nil {
			row.MaterialEfficiency = strconv.FormatInt(int64(*t.MaterialEfficiency), 10)
		}
		if t.TimeEfficiency != nil {
			row.TimeEfficiency = strconv.FormatInt(int64(*t.TimeEfficiency), 10)
		}
		if t.FacilityID != nil {
			row.FacilityID = strconv.FormatInt(*t.FacilityID, 10)
		}
		if t.DecryptorOverride != nil {
			row.Decryptor = strconv.FormatInt(*t.DecryptorOverride, 10)
		}
		if t.OriginID != nil {
			row.OriginID = strconv.FormatInt(*t.OriginID, 10)
		}
		row.ScienceMode = t.ScienceMode
		v.TargetRows = append(v.TargetRows, row)
	}
	if notice != "" && (creatingJob(r.PostForm.Get("action")) || r.PostForm.Get("action") == "update") {
		if draft := draftedTargetRows(r.PostForm); draft != nil {
			v.TargetRows = draft
		}
	}
	v.Facilities, err = db.New(tx).ListUserIndustryFacilities(ctx, p.UserID(ctx))
	if err != nil {
		logging.Errorf("pipelines: load facilities: %v", err)
		http.Error(w, "Could not load facilities.", http.StatusInternalServerError)
		return
	}
	var productIDs []int64
	for _, row := range v.TargetRows {
		if id := positive(row.ProductID); id > 0 {
			productIDs = append(productIDs, id)
		}
	}
	if len(productIDs) > 0 {
		typeRows, err := tx.Query(ctx, `SELECT type_id,name FROM sde_types WHERE type_id=ANY($1::bigint[])`, productIDs)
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
	v.Decryptors, err = pipeline.Decryptors(ctx, tx)
	if err != nil {
		logging.Errorf("pipeline decryptors: %v", err)
		v.Decryptors = nil
	}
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
	}
	v.Origins, err = loadTargetRowOrigins(ctx, tx, v.TargetRows)
	if err != nil {
		logging.Errorf("pipelines: target origins: %v", err)
		http.Error(w, "Could not load invention settings.", http.StatusInternalServerError)
		return
	}
	for len(v.TargetRows) < 3 {
		v.TargetRows = append(v.TargetRows, targetFormRow{Kind: "blueprint", Runs: "1", Lines: "1"})
	}
	v.Search = strings.TrimSpace(r.URL.Query().Get("find"))
	if len(v.Search) >= 2 && len(v.Search) <= 120 {
		var defaults []pipeline.BlueprintDefault
		if r.URL.Query().Has("job") {
			if parsed, parseErr := decodeCopiedDefaults(v.Selected.Defaults); parseErr == nil {
				defaults = parsed
			}
		} else {
			defaults, err = loadCurrentDefaults(ctx, tx, p.UserID(ctx))
			if err != nil {
				logging.Errorf("pipelines: search defaults: %v", err)
				http.Error(w, "Could not search recipes.", http.StatusInternalServerError)
				return
			}
		}
		v.Matches, err = p.findRecipes(ctx, tx, v.Search, defaultsByKey(defaults))
		if err != nil {
			logging.Errorf("pipelines: search recipes: %v", err)
			http.Error(w, "Could not search recipes.", http.StatusInternalServerError)
			return
		}
	}
	if err := p.loadPlans(ctx, tx, &v); err != nil {
		logging.Errorf("pipelines: load plans: %v", err)
		http.Error(w, "Could not load production plans.", http.StatusInternalServerError)
		return
	}
	if v.Selected.ID != 0 {
		token, tokenErr := pipeline.CurrentDefaultsToken(ctx, tx, p.UserID(ctx))
		if tokenErr != nil {
			logging.Errorf("pipelines: defaults token job %d: %v", v.Selected.ID, tokenErr)
			if v.ShellData.Notice == "" {
				v.ShellData.Notice = "Could not load the saved defaults. Reload before reapplying defaults."
			}
		} else {
			v.ReapplyToken = token
		}
	}
	if err := tx.Commit(ctx); err != nil {
		http.Error(w, "Could not load Pipelines.", http.StatusInternalServerError)
		return
	}
	p.Render(r.Context(), w, status, pageTemplate, &v)
}

type recipeQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// loadTargetRowOrigins resolves origin options for every displayed blueprint
// target row in one batch and returns unique options in first-seen row order.
func loadTargetRowOrigins(ctx context.Context, tx pgx.Tx, rows []targetFormRow) ([]originOption, error) {
	var recipeIDs []int64
	seenRecipe := make(map[int64]bool, len(rows))
	for i := range rows {
		if rows[i].Kind != "blueprint" {
			continue
		}
		id := positive(rows[i].RecipeID)
		if id == 0 || seenRecipe[id] {
			continue
		}
		seenRecipe[id] = true
		recipeIDs = append(recipeIDs, id)
	}
	optionsByRecipe, err := loadOriginOptionsBatch(ctx, tx, recipeIDs)
	if err != nil {
		return nil, err
	}
	var all []originOption
	seenOrigin := map[int64]bool{}
	for i := range rows {
		if rows[i].Kind != "blueprint" {
			continue
		}
		id := positive(rows[i].RecipeID)
		if id == 0 {
			continue
		}
		options := optionsByRecipe[id]
		rows[i].Inventable = len(options) > 0
		if len(options) == 0 {
			continue
		}
		rows[i].Origins = options
		for _, option := range options {
			if !seenOrigin[option.ID] {
				seenOrigin[option.ID] = true
				all = append(all, option)
			}
		}
	}
	return all, nil
}

func (p page) findRecipes(ctx context.Context, tx pgx.Tx, term string, defaults map[string]pipeline.BlueprintDefault) ([]recipeMatch, error) {
	var productID int64
	if parsed, err := strconv.ParseInt(strings.TrimSpace(term), 10, 64); err == nil && parsed > 0 {
		productID = parsed
	}
	rows, err := tx.Query(ctx, `SELECT product_id,name,kind,recipe_id,
		kind='blueprint' AND EXISTS(SELECT 1 FROM sde_invention i
			JOIN sde_types origin ON origin.type_id=i.blueprint_type_id AND origin.published=1
			WHERE i.product_type_id=recipe_id) FROM (
		SELECT b.product_type_id AS product_id,t.name,
		       CASE WHEN b.is_reaction THEN 'reaction' ELSE 'blueprint' END AS kind,
		       b.blueprint_type_id AS recipe_id
		FROM sde_blueprints b
		JOIN sde_types t ON t.type_id=b.product_type_id AND t.published=1
		JOIN sde_types bp ON bp.type_id=b.blueprint_type_id AND bp.published=1
		WHERE strpos(lower(t.name),lower($1))>0 OR strpos(lower(bp.name),lower($1))>0
		   OR ($2::bigint > 0 AND b.product_type_id = $2::bigint)
		UNION ALL
		SELECT st.type_id,t.name,'planetary',st.schematic_id
		FROM sde_schematic_types st JOIN sde_types t ON t.type_id=st.type_id AND t.published=1
		WHERE NOT st.is_input AND (strpos(lower(t.name),lower($1))>0 OR ($2::bigint > 0 AND st.type_id = $2::bigint))
	) matches
	ORDER BY CASE WHEN $2::bigint > 0 AND product_id = $2::bigint THEN 0 ELSE 1 END,
		name,product_id,kind,recipe_id LIMIT 30`, term, productID)
	if err != nil {
		return nil, err
	}
	var matches []recipeMatch
	for rows.Next() {
		var match recipeMatch
		if err := rows.Scan(&match.ProductID, &match.Name, &match.Kind, &match.RecipeID, &match.Inventable); err != nil {
			rows.Close()
			return nil, err
		}
		matches = append(matches, match)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var originRecipeIDs []int64
	seenOriginRecipe := make(map[int64]bool)
	for i := range matches {
		if d, ok := defaults[matches[i].Kind+":"+strconv.FormatInt(matches[i].RecipeID, 10)]; ok {
			matches[i].MaxRuns = d.MaxRunsPerLine
		}
		if matches[i].Kind == "blueprint" && matches[i].Inventable && !seenOriginRecipe[matches[i].RecipeID] {
			seenOriginRecipe[matches[i].RecipeID] = true
			originRecipeIDs = append(originRecipeIDs, matches[i].RecipeID)
		}
	}
	optionsByRecipe, err := loadOriginOptionsBatch(ctx, tx, originRecipeIDs)
	if err != nil {
		return nil, err
	}
	for i := range matches {
		if matches[i].Kind == "blueprint" && matches[i].Inventable {
			matches[i].Origins = optionsByRecipe[matches[i].RecipeID]
		}
	}
	return matches, nil
}

func (p page) save(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	user := p.UserID(ctx)
	revision, id, action, err := parseQueueRequest(r.PostForm)
	if err != nil {
		http.Error(w, "Invalid queue request.", http.StatusBadRequest)
		return
	}
	switch action {
	case "site", "line", "finish_covered", "finish_group", "finish_stock":
		// These operations only write job definitions or progress. Reuse
		// facility inputs within the store's repeatable-read transaction.
		ctx = industryfac.WithLazySelectionSession(ctx)
		ctx = pipeline.WithGrossLayoutCache(ctx, p.layouts)
		ctx = pipeline.WithRouteProductPrefetcher(ctx, prefetchPipelineRouteProducts)
	}
	selectedID, err := parseSelectedID(r.PostForm)
	if err != nil {
		http.Error(w, "Invalid queue request.", http.StatusBadRequest)
		return
	}
	var reorderPosition int
	if action == "reorder" {
		reorderPosition, err = parseReorderPosition(r.PostForm)
		if err != nil {
			http.Error(w, "Invalid queue request.", http.StatusBadRequest)
			return
		}
	}
	finishNotice := ""
	switch action {
	case "create", "create_plan", "update":
		var targets []pipeline.Target
		if len(r.PostForm["product_id"]) > 0 {
			targets, err = parseTargetFields(r.PostForm)
		} else {
			targets, err = parseTargets(r.PostForm.Get("targets"))
		}
		if err != nil {
			break
		}
		note := ""
		noteValue, hasNote := formValue(r.PostForm, "job_note")
		if hasNote {
			note = noteValue
		} else if action == "update" {
			if err = p.PGPool().QueryRow(ctx, `SELECT note FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, id, user).Scan(&note); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					err = pipeline.ErrNotFound
				}
				break
			}
		}
		if err = validateJobNote(note); err != nil {
			break
		}
		d := pipeline.Definition{Name: r.PostForm.Get("name"), Note: note, Mode: r.PostForm.Get("mode"), Targets: targets}
		if creatingJob(action) {
			for _, target := range targets {
				if target.ID != 0 {
					err = fmt.Errorf("invalid target ID")
					break
				}
			}
			if err == nil {
				if action == "create_plan" {
					id, err = p.store.CreatePlanValidated(ctx, user, revision, d)
				} else {
					id, err = p.store.CreateValidated(ctx, user, revision, d)
				}
			}
		} else {
			err = p.store.UpdateValidated(ctx, user, revision, id, d)
		}
	case "job_note":
		note, ok := jobNoteFormValue(r.PostForm)
		if !ok {
			err = fmt.Errorf("invalid job note")
			break
		}
		if err = validateJobNote(note); err != nil {
			break
		}
		err = p.store.SetJobNote(ctx, user, revision, id, note)
	case "save_plan":
		err = p.store.SetJobQueued(ctx, user, revision, id, false)
	case "enqueue":
		err = p.store.SetJobQueued(ctx, user, revision, id, true)
	case "override":
		var override pipeline.Override
		if override, err = parseOverrideForm(r.PostForm); err == nil {
			err = p.store.SetOverride(ctx, user, revision, id, override)
		}
	case "site":
		var productID, facilityID int64
		if productID, facilityID, err = parseSiteRequest(r.PostForm); err == nil {
			err = p.store.SetProductSite(ctx, user, revision, id, productID, facilityID)
		}
	case "reapply":
		token := strings.TrimSpace(r.PostForm.Get("token"))
		if token == "" || len(token) > 256 {
			err = fmt.Errorf("invalid preview token")
			break
		}
		err = p.store.ReapplyDefaults(ctx, user, revision, id, token, r.PostForm.Get("clear_overrides") == "1")
	case "reset_choice":
		product := positive(r.PostForm.Get("product_id"))
		if product == 0 {
			err = fmt.Errorf("invalid product")
			break
		}
		err = p.store.ResetChoice(ctx, user, revision, id, product)
	case "line":
		stepKey, signature, lineAction, parseErr := parseStepLineAction(r.PostForm)
		if parseErr != nil {
			err = parseErr
			break
		}
		var mark pipeline.Progress
		mark, err = p.store.SetStepStateResult(ctx, user, revision, id, stepKey, signature, lineAction)
		if err == nil && r.PostForm.Get("progress_response") == "1" && r.Header.Get("Accept") == "application/json" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "private, no-store")
			_ = json.NewEncoder(w).Encode(struct {
				Revision   int64      `json:"revision,string"`
				JobID      int64      `json:"job_id,string"`
				StepKey    string     `json:"step_key"`
				Status     string     `json:"status"`
				StartedAt  *time.Time `json:"started_at"`
				FinishedAt *time.Time `json:"finished_at"`
			}{revision + 1, id, mark.StepKey, mark.Status, mark.StartedAt, mark.FinishedAt})
			return
		}
	case "invention_status":
		operationKey, status, parseErr := parseInventionStatus(r.PostForm)
		if parseErr != nil {
			err = parseErr
			break
		}
		err = p.store.SetInventionStatus(ctx, user, revision, id, operationKey, status)
	case "edit_plan_step":
		var edit pipeline.PlanStepEdit
		if edit, err = parseEditPlanStepForm(r.PostForm); err == nil {
			err = p.store.EditPlanStep(ctx, user, revision, id, edit)
		}
	case "finish_covered", "finish_group", "finish_stock":
		group := strings.TrimSpace(r.PostForm.Get("group"))
		if group == "" {
			group = strings.TrimSpace(r.PostForm.Get("group_key"))
		}
		if group == "" || len(group) > 128 {
			err = fmt.Errorf("invalid pipeline group")
			break
		}
		finishNotice, err = p.finishStock(ctx, user, revision, id, group)
	case "delete":
		if selectedID > 0 && selectedID != id {
			var jobs []pipeline.Job
			var listErr error
			_, jobs, listErr = p.store.List(ctx, user)
			if listErr != nil {
				err = listErr
				break
			}
			if !ownedJob(jobs, selectedID) {
				err = fmt.Errorf("invalid selected job")
				break
			}
		}
		err = p.store.Delete(ctx, user, revision, id)
		if err == nil {
			if selectedID > 0 && selectedID != id {
				// Deleting another row keeps the currently viewed job and its
				// view/group/sort settings. Deleting the selected job keeps
				// the existing fallback to the default selection.
				id = selectedID
			} else {
				id = 0
			}
		}
	case "save_choices":
		var choices []pipeline.IntermediateChoice
		if choices, err = parseSaveChoices(r.PostForm["choice"]); err == nil {
			err = p.store.SaveIntermediateChoices(ctx, user, revision, id, choices)
		}
	case "make", "buy":
		product := positive(r.PostForm.Get("product_id"))
		if product == 0 {
			err = fmt.Errorf("invalid product")
			break
		}
		var route *pipeline.Route
		if action == "make" {
			kind, value, ok := strings.Cut(r.PostForm.Get("recipe"), ":")
			recipeID := positive(value)
			if !ok || recipeID == 0 || !validRecipeKind(kind) {
				err = fmt.Errorf("invalid recipe selection")
				break
			}
			route = &pipeline.Route{ProductID: product, Kind: kind, RecipeID: recipeID}
		}
		err = p.store.SetIntermediateRoute(ctx, user, revision, id, product, route)
	case "reorder", "up", "down", "top", "bottom":
		var jobs []pipeline.Job
		var currentRevision int64
		currentRevision, jobs, err = p.store.List(ctx, user)
		if err != nil {
			break
		}
		if selectedID > 0 && !ownedJob(jobs, selectedID) {
			err = fmt.Errorf("invalid selected job")
			break
		}
		ids := make([]int64, 0, len(jobs))
		for _, job := range jobs {
			if !job.Saved {
				ids = append(ids, job.ID)
			}
		}
		unchanged := reorderPosition > 0 && reorderPosition <= len(ids) && ids[reorderPosition-1] == id
		if action == "reorder" {
			err = reorderJobAtPosition(ids, id, reorderPosition, currentRevision, revision)
		} else {
			err = reorderJobs(ids, id, action, currentRevision, revision)
		}
		if err != nil {
			break
		}
		if selectedID > 0 {
			id = selectedID
		}
		if !unchanged {
			err = p.store.Reorder(ctx, user, revision, ids)
		}
	default:
		http.Error(w, "Invalid action.", http.StatusBadRequest)
		return
	}
	if err != nil {
		notice := fmt.Sprintf("Could not save the job. Check the fields, recipes and quantities (maximum %d production lines).", pipeline.MaxGrossLines)
		switch action {
		case "line":
			notice = "Could not update this line. Check the current plan and try again."
		case "invention_status":
			notice = "Could not update this invention operation. Check the current plan and try again."
		case "edit_plan_step":
			notice = "Could not save this plan step. Check the runs and efficiency values, then try again."
		case "finish_covered", "finish_group", "finish_stock":
			notice = "Could not finish steps. Check the current plan and try again."
		case "job_note":
			notice = "Could not save the job note. Check the note length and try again."
		case "save_plan", "enqueue":
			notice = "Could not move the job between the production queue and plans. Review the queue and try again."
		case "reorder":
			notice = "Could not reorder the queue. Review it and try again."
		case "override":
			notice = "Could not save this override. Check the values, facility and invention choices, then try again."
		case "site":
			notice = "Could not save this site. Check the selected facility and try again."
		case "reapply":
			notice = "Could not reapply defaults. Reload the job and try again."
		case "reset_choice":
			notice = "Could not reset this choice. Check the current plan and try again."
		case "save_choices":
			notice = "Could not save these choices. Check the current plan and try again."
		}
		if errors.Is(err, pipeline.ErrNotFound) {
			notice = "That job is not available."
		} else if errors.Is(err, pipeline.ErrConflict) && action != "line" && action != "invention_status" {
			notice = "The queue changed. Review it and try again."
		} else if action == "finish_covered" || action == "finish_group" || action == "finish_stock" {
			if strings.Contains(err.Error(), "invalid pipeline group") {
				notice = "Choose a valid group to finish steps."
			}
		} else if diagnostic, ok := planFailureDiagnostic(err); ok {
			notice = diagnostic
		}
		p.render(w, r, notice, http.StatusBadRequest)
		return
	}
	if (action == "make" || action == "buy" || action == "save_choices") && r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(struct {
			Revision int64 `json:"revision"`
		}{Revision: revision + 1})
		return
	}
	redirectURL := pagePath
	fragment := ""
	if id > 0 {
		redirectURL += "?job=" + strconv.FormatInt(id, 10)
		view := requestedView(r)
		if view == "breakdown" || view == "purchase" || view == "preparation" {
			redirectURL += "&view=" + view
		} else if action == "line" || action == "invention_status" || action == "edit_plan_step" || r.PostForm.Get("view") != "" || r.URL.Query().Get("view") != "" {
			redirectURL += "&view=plan"
			if action == "line" || action == "edit_plan_step" {
				fragment = "#pipeline-plan"
			}
		}
		if mode := strings.TrimSpace(r.PostForm.Get("group_mode")); mode == "grouped" || mode == "merged" {
			redirectURL += "&group=" + mode
		}
		if sortMode := strings.TrimSpace(r.PostForm.Get("plan_sort")); sortMode == "actionable" || sortMode == "blocked" || sortMode == "running" || sortMode == "finished" {
			redirectURL += "&sort=" + sortMode
		}
		redirectURL += fragment
	}
	if finishNotice != "" && p.Deps != nil {
		p.Flash(ctx, finishNotice)
	}
	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}
