package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"
)

type jobTarget struct {
	ID                 int64
	ProductID          int64
	RecipeKind         string
	RecipeID           int64
	RunsPerLine        int64
	Lines              int64
	RemainderRuns      int64
	MaterialEfficiency *int32
	TimeEfficiency     *int32
	FacilityID         *int64
	DecryptorOverride  *int64
	OriginID           *int64
	ScienceMode        string
}

type routeChoice struct {
	route       Route
	makeProduct bool
}

type overrideKey struct {
	TargetID  int64
	ProductID int64
}

type intermediateSelection struct {
	route  Route
	source string
}

func defaultKey(kind string, recipeID int64) string {
	return fmt.Sprintf("%s:%d", kind, recipeID)
}

// BuildJobLayout loads and expands one owned job using the store's standard
// site resolver. It is kept as a function for the existing tests and helpers.
func BuildJobLayout(ctx context.Context, tx pgx.Tx, userID, jobID int64) (Layout, error) {
	return (Store{}).BuildJobLayout(ctx, tx, userID, jobID)
}

// jobPlanSpec is the loaded, adapters-resolved configuration for one owned
// job. It contains no supply state, so gross, stock-only and live passes can
// re-expand the same definition through the pure graph engine.
type jobPlanSpec struct {
	jobID               int64
	mode                string
	roots               []planRoot
	resolveIntermediate planIntermediateFunc
}

// BuildJobLayout expands one owned job using the store's saved-facility
// resolver. It keeps all plan calculation in the pure graph engine; this
// method only loads the consistent snapshot, resolves sites and adapts the
// stored SDE and setting rows.
func (s Store) BuildJobLayout(ctx context.Context, tx pgx.Tx, userID, jobID int64) (Layout, error) {
	return buildJobLayout(ctx, tx, userID, jobID, s.ResolveSite)
}

func buildJobLayout(ctx context.Context, tx pgx.Tx, userID, jobID int64, resolveSiteFn func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error)) (Layout, error) {
	spec, err := loadJobPlanSpec(ctx, tx, userID, jobID, "", resolveSiteFn)
	if err != nil {
		return Layout{}, err
	}
	layout, err := expandPlanGraph(planGraphInput{Roots: spec.roots, ResolveIntermediate: spec.resolveIntermediate})
	if err != nil {
		return Layout{}, err
	}
	if err := attachScience(ctx, tx, &layout); err != nil {
		return Layout{}, err
	}
	return layout, nil
}

func loadJobPlanSpec(ctx context.Context, tx pgx.Tx, userID, jobID int64, mode string, resolveSiteFn func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error)) (jobPlanSpec, error) {
	if userID <= 0 || jobID <= 0 {
		return jobPlanSpec{}, ErrNotFound
	}
	rows, err := tx.Query(ctx, `SELECT t.id,t.product_type_id,t.recipe_kind,t.recipe_id,t.runs_per_line,t.line_count,t.remainder_runs,
		t.material_efficiency_override,t.time_efficiency_override,t.facility_override,t.decryptor_override,t.origin_override,t.science_mode
		FROM pipeline_targets t JOIN pipeline_jobs j ON j.id=t.job_id
		WHERE j.id=$1 AND j.user_id=$2 ORDER BY t.position,t.id`, jobID, userID)
	if err != nil {
		return jobPlanSpec{}, err
	}
	var targets []jobTarget
	for rows.Next() {
		var target jobTarget
		if err := rows.Scan(&target.ID, &target.ProductID, &target.RecipeKind, &target.RecipeID,
			&target.RunsPerLine, &target.Lines, &target.RemainderRuns, &target.MaterialEfficiency, &target.TimeEfficiency,
			&target.FacilityID, &target.DecryptorOverride, &target.OriginID, &target.ScienceMode); err != nil {
			rows.Close()
			return jobPlanSpec{}, err
		}
		if target.ID <= 0 {
			rows.Close()
			return jobPlanSpec{}, fmt.Errorf("invalid target identity")
		}
		targets = append(targets, target)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return jobPlanSpec{}, err
	}
	if len(targets) == 0 {
		return jobPlanSpec{}, ErrNotFound
	}

	var rawDefaults []byte
	if err := tx.QueryRow(ctx, `SELECT copied_defaults FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, jobID, userID).Scan(&rawDefaults); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return jobPlanSpec{}, ErrNotFound
		}
		return jobPlanSpec{}, err
	}
	snapshot, err := parseCopiedDefaults(rawDefaults)
	if err != nil {
		return jobPlanSpec{}, fmt.Errorf("invalid copied blueprint defaults: %w", err)
	}
	defaultResolver, err := newBlueprintDefaultResolver(ctx, tx, userID, snapshot)
	if err != nil {
		return jobPlanSpec{}, err
	}
	// Reaction routes and scrap yield are account-global for every job,
	// including legacy jobs with historical reaction keys in copied_defaults.
	// Read them in the caller's transaction so the layout sees one snapshot.
	reactions, err := loadReactionSettings(ctx, tx, userID)
	if err != nil {
		return jobPlanSpec{}, err
	}

	choices := map[int64]routeChoice{}
	rows, err = tx.Query(ctx, `SELECT c.product_type_id,c.recipe_kind,c.recipe_id,c.make_product FROM pipeline_recipe_choices c
		JOIN pipeline_jobs j ON j.id=c.job_id WHERE j.id=$1 AND j.user_id=$2 ORDER BY c.product_type_id`, jobID, userID)
	if err != nil {
		return jobPlanSpec{}, err
	}
	for rows.Next() {
		var productID int64
		var choice routeChoice
		if err := rows.Scan(&productID, &choice.route.Kind, &choice.route.RecipeID, &choice.makeProduct); err != nil {
			rows.Close()
			return jobPlanSpec{}, err
		}
		choice.route.ProductID = productID
		choices[productID] = choice
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return jobPlanSpec{}, err
	}

	overrideList, err := ReadOverrides(ctx, tx, userID, jobID)
	if err != nil {
		return jobPlanSpec{}, err
	}
	overrides := make(map[overrideKey]Override, len(overrideList))
	for _, override := range overrideList {
		overrides[overrideKey{TargetID: override.TargetID, ProductID: override.ProductID}] = override
	}

	discovery, err := discoverJobRoutesWithResolver(ctx, tx, defaultResolver, choices, targets, reactions)
	if err != nil {
		return jobPlanSpec{}, err
	}
	var prefetchRoutes []Route
	seenPrefetchProduct := map[int64]bool{}
	addPrefetchRoute := func(route Route) {
		if route.Kind != "blueprint" && route.Kind != "reaction" {
			return
		}
		siteRoute := planRouteSiteRoute(route, discovery.unrefined[route])
		if siteRoute.ProductID <= 0 || seenPrefetchProduct[siteRoute.ProductID] {
			return
		}
		seenPrefetchProduct[siteRoute.ProductID] = true
		prefetchRoutes = append(prefetchRoutes, siteRoute)
	}
	for _, route := range discovery.targetRoutes {
		addPrefetchRoute(route)
	}
	for _, selection := range discovery.intermediate {
		addPrefetchRoute(selection.route)
	}
	sort.Slice(prefetchRoutes, func(i, j int) bool {
		if prefetchRoutes[i].ProductID != prefetchRoutes[j].ProductID {
			return prefetchRoutes[i].ProductID < prefetchRoutes[j].ProductID
		}
		return prefetchRoutes[i].Kind < prefetchRoutes[j].Kind
	})
	if resolveSiteFn != nil {
		if err := prefetchRouteProducts(ctx, tx, userID, prefetchRoutes); err != nil {
			return jobPlanSpec{}, err
		}
	}
	originIDs := make([]int64, 0)
	originSeen := map[int64]bool{}
	for route := range discovery.details {
		if route.Kind == "blueprint" && !originSeen[route.RecipeID] {
			originSeen[route.RecipeID] = true
			originIDs = append(originIDs, route.RecipeID)
		}
	}
	sort.Slice(originIDs, func(i, j int) bool { return originIDs[i] < originIDs[j] })
	originRecords, err := loadPublishedInventionOrigins(ctx, tx, originIDs)
	if err != nil {
		return jobPlanSpec{}, err
	}
	origins := make(map[int64][]InventionOrigin, len(originRecords))
	for blueprintID, records := range originRecords {
		list := make([]InventionOrigin, 0, len(records))
		for _, record := range records {
			list = append(list, record.InventionOrigin)
		}
		origins[blueprintID] = list
	}

	siteCache := map[struct {
		route            Route
		explicit, copied int64
	}]Site{}
	lookupSite := func(route Route, explicitID, copiedID int64) (Site, error) {
		key := struct {
			route            Route
			explicit, copied int64
		}{route, explicitID, copiedID}
		if site, ok := siteCache[key]; ok {
			return site, nil
		}
		var site Site
		var err error
		if resolveSiteFn != nil {
			site, err = resolveSiteFn(ctx, tx, userID, route, explicitID, copiedID)
		} else {
			site = Site{Material: 1, Time: 1, Cost: 1}
		}
		if err != nil {
			return Site{}, err
		}
		siteCache[key] = site
		return site, nil
	}

	decryptorIDs := make([]int64, 0)
	for _, target := range targets {
		if target.DecryptorOverride != nil && *target.DecryptorOverride > 0 {
			decryptorIDs = append(decryptorIDs, *target.DecryptorOverride)
		}
	}
	for _, d := range snapshot.Blueprints {
		if d.DecryptorTypeID != nil && *d.DecryptorTypeID > 0 {
			decryptorIDs = append(decryptorIDs, *d.DecryptorTypeID)
		}
	}
	for _, rule := range snapshot.Rules {
		if rule.Default.DecryptorTypeID != nil && *rule.Default.DecryptorTypeID > 0 {
			decryptorIDs = append(decryptorIDs, *rule.Default.DecryptorTypeID)
		}
	}
	for _, override := range overrideList {
		if override.DecryptorTypeID != nil && *override.DecryptorTypeID > 0 {
			decryptorIDs = append(decryptorIDs, *override.DecryptorTypeID)
		}
	}
	decryptors, err := loadInventionDecryptors(ctx, tx, decryptorIDs)
	if err != nil {
		return jobPlanSpec{}, err
	}
	decryptorModifiers := func(id int64) (int64, int64, int64, error) {
		if id <= 0 {
			return 0, 0, 0, nil
		}
		d, ok := decryptors[id]
		if !ok {
			return 0, 0, 0, fmt.Errorf("selected decryptor unavailable")
		}
		return d.MaterialDelta, d.TimeDelta, d.RunsDelta, nil
	}

	roots := make([]planRoot, 0, len(targets))
	for _, target := range targets {
		route := discovery.targetRouteByID[target.ID]
		detail, ok := discovery.details[route]
		if !ok {
			return jobPlanSpec{}, fmt.Errorf("selected recipe for product %d is unavailable or mismatched", route.ProductID)
		}
		cfg, err := targetPlanConfigWithResolver(target, route, detail, defaultResolver, origins, decryptorModifiers, lookupSite, discovery.unrefined[route])
		if err != nil {
			return jobPlanSpec{}, err
		}
		roots = append(roots, planRoot{TargetID: target.ID, RunsPerLine: target.RunsPerLine, Lines: target.Lines, RemainderRuns: target.RemainderRuns, Config: cfg})
	}

	intermediateResolver := func(productID, _ int64) (planConfig, bool, error) {
		selection, ok := discovery.intermediate[productID]
		if !ok {
			return planConfig{}, false, nil
		}
		detail, ok := discovery.details[selection.route]
		if !ok {
			return planConfig{}, false, fmt.Errorf("selected recipe for product %d is unavailable or mismatched", productID)
		}
		cfg, err := intermediatePlanConfigWithResolver(productID, selection, detail, defaultResolver, overrides, origins, decryptorModifiers, lookupSite, discovery.unrefined[selection.route])
		if err != nil {
			return planConfig{}, false, err
		}
		return cfg, true, nil
	}
	return jobPlanSpec{jobID: jobID, mode: mode, roots: roots, resolveIntermediate: intermediateResolver}, nil
}

// resolvePlanOrigin respects explicit/copied selections even when stale, and
// automatically resolves only a unique stored origin. Multiple origins
// without a selection remain unresolved instead of silently switching.
func resolvePlanOrigin(recipeID int64, kind string, originID int64, originSource string, origins map[int64][]InventionOrigin) (int64, string) {
	if kind != "blueprint" {
		return originID, originSource
	}
	if originID > 0 {
		return originID, originSource
	}
	candidates := origins[recipeID]
	switch len(candidates) {
	case 0:
		return 0, "none"
	case 1:
		return candidates[0].BlueprintID, "automatic"
	default:
		return 0, "unresolved"
	}
}

// discoverJobRoutes resolves the target routes and then recursively decides
// each ingredient product's make/buy state from the global job choices and
// copied Make defaults. A root product consumed as an ingredient is decided
// independently and never inherits the target route implicitly.
func discoverJobRoutes(ctx context.Context, tx pgx.Tx, defaults map[string]BlueprintDefault, choices map[int64]routeChoice, targets []jobTarget, settings ...reactionSettings) (struct {
	targetRoutes    []Route
	targetRouteByID map[int64]Route
	intermediate    map[int64]intermediateSelection
	details         map[Route]resolvedRecipe
	unrefined       map[Route]*UnrefinedRecipe
}, error) {
	return discoverJobRoutesWithResolver(ctx, tx, blueprintDefaultResolverFromExact(defaults), choices, targets, settings...)
}

func discoverJobRoutesWithResolver(ctx context.Context, tx pgx.Tx, resolver blueprintDefaultResolver, choices map[int64]routeChoice, targets []jobTarget, settings ...reactionSettings) (struct {
	targetRoutes    []Route
	targetRouteByID map[int64]Route
	intermediate    map[int64]intermediateSelection
	details         map[Route]resolvedRecipe
	unrefined       map[Route]*UnrefinedRecipe
}, error) {
	result := struct {
		targetRoutes    []Route
		targetRouteByID map[int64]Route
		intermediate    map[int64]intermediateSelection
		details         map[Route]resolvedRecipe
		unrefined       map[Route]*UnrefinedRecipe
	}{
		targetRouteByID: make(map[int64]Route, len(targets)),
		intermediate:    make(map[int64]intermediateSelection),
		details:         make(map[Route]resolvedRecipe),
		unrefined:       make(map[Route]*UnrefinedRecipe),
	}
	var reactions reactionSettings
	if len(settings) > 0 {
		reactions = settings[0]
	}
	var catalogIndex reactionCatalogIndex
	var catalogLoaded bool
	loadCatalog := func() (reactionCatalogIndex, error) {
		if catalogLoaded {
			return catalogIndex, nil
		}
		index, err := loadReactionCatalogIndex(ctx, tx)
		if err != nil {
			return nil, err
		}
		catalogIndex = index
		catalogLoaded = true
		return catalogIndex, nil
	}
	seenTargetRoute := map[Route]bool{}
	seenNodes := map[int64]bool{}
	for _, target := range targets {
		route := Route{ProductID: target.ProductID, Kind: target.RecipeKind, RecipeID: target.RecipeID}
		result.targetRouteByID[target.ID] = route
		if !seenTargetRoute[route] {
			seenTargetRoute[route] = true
			result.targetRoutes = append(result.targetRoutes, route)
		}
		if !seenNodes[target.ProductID] {
			if len(seenNodes) >= MaxGrossNodes {
				return result, fmt.Errorf("too many plan nodes (limit %d)", MaxGrossNodes)
			}
			seenNodes[target.ProductID] = true
		}
	}
	decided := map[int64]bool{}
	pendingRoutes := append([]Route(nil), result.targetRoutes...)
	seenResolved := map[Route]bool{}
	for len(pendingRoutes) > 0 {
		batch := make([]Route, 0, len(pendingRoutes))
		seenBatch := map[Route]bool{}
		for _, route := range pendingRoutes {
			if seenBatch[route] || seenResolved[route] {
				continue
			}
			seenBatch[route] = true
			batch = append(batch, route)
		}
		if len(batch) == 0 {
			break
		}
		details, err := resolveRoutesDetailed(ctx, tx, batch)
		if err != nil {
			return result, err
		}
		for route, detail := range details {
			result.details[route] = detail
			seenResolved[route] = true
		}
		type rawCandidate struct {
			route  Route
			detail resolvedRecipe
			entry  ReactionCatalogEntry
		}
		var rawCandidates []rawCandidate
		for _, route := range batch {
			choice, ok := rawRouteChoice(route, reactions)
			if !ok {
				continue
			}
			index, err := loadCatalog()
			if err != nil {
				return result, err
			}
			detail := result.details[route]
			entry, err := selectUnrefinedReaction(route, detail, choice, index, reactions)
			if err != nil {
				return result, err
			}
			rawCandidates = append(rawCandidates, rawCandidate{route: route, detail: detail, entry: entry})
		}
		if len(rawCandidates) > 0 {
			formulaIDs := make([]int64, 0, len(rawCandidates))
			for _, candidate := range rawCandidates {
				formulaIDs = append(formulaIDs, candidate.entry.Pair.RawFormula)
			}
			records, err := resolveRawReactionFormulas(ctx, tx, formulaIDs)
			if err != nil {
				return result, err
			}
			for _, candidate := range rawCandidates {
				pair := candidate.entry.Pair
				record, ok := records[pair.RawFormula]
				if err := validateRawReactionFormula(candidate.entry, record, ok); err != nil {
					return result, err
				}
				result.details[candidate.route] = resolvedRecipe{
					Recipe: Recipe{
						ProductID: candidate.route.ProductID,
						Output:    candidate.detail.Recipe.Output,
						Inputs:    append([]Ingredient(nil), candidate.entry.RawInputs...),
					},
					BaseSeconds: record.BaseSeconds,
				}
				result.unrefined[candidate.route] = &UnrefinedRecipe{
					Entry:      candidate.entry,
					ScrapYield: reactions.scrapYield,
				}
			}
		}
		ingredientSet := map[int64]bool{}
		for _, route := range batch {
			for _, input := range result.details[route].Inputs {
				if !decided[input.TypeID] {
					ingredientSet[input.TypeID] = true
				}
			}
		}
		if len(ingredientSet) == 0 {
			break
		}
		ingredientIDs := make([]int64, 0, len(ingredientSet))
		for id := range ingredientSet {
			ingredientIDs = append(ingredientIDs, id)
		}
		sort.Slice(ingredientIDs, func(i, j int) bool { return ingredientIDs[i] < ingredientIDs[j] })
		for _, id := range ingredientIDs {
			if !seenNodes[id] {
				if len(seenNodes) >= MaxGrossNodes {
					return result, fmt.Errorf("too many plan nodes (limit %d)", MaxGrossNodes)
				}
				seenNodes[id] = true
			}
		}
		available, routeGroups, err := discoverRoutesWithGroups(ctx, tx, ingredientIDs)
		if err != nil {
			return result, err
		}
		byProduct := make(map[int64][]Route)
		for _, candidate := range available {
			byProduct[candidate.ProductID] = append(byProduct[candidate.ProductID], candidate)
		}
		var nextRoutes []Route
		for _, productID := range ingredientIDs {
			decided[productID] = true
			if choice, ok := choices[productID]; ok {
				if !choice.makeProduct {
					continue
				}
				valid := false
				for _, candidate := range byProduct[productID] {
					if candidate == choice.route {
						valid = true
						break
					}
				}
				if !valid {
					return result, fmt.Errorf("selected recipe for product %d is unavailable", productID)
				}
				result.intermediate[productID] = intermediateSelection{route: choice.route, source: "choice"}
				nextRoutes = append(nextRoutes, choice.route)
				continue
			}
			var picked *Route
			ambiguous := false
			for _, candidate := range byProduct[productID] {
				d, ok := resolver.resolve(candidate, nil, routeGroups[candidate], nil)
				if !ok || !d.MakeProduct {
					continue
				}
				if picked != nil {
					ambiguous = true
					break
				}
				c := candidate
				picked = &c
			}
			// No silent route preference when multiple defaults match.
			if picked != nil && !ambiguous {
				result.intermediate[productID] = intermediateSelection{route: *picked, source: "default"}
				nextRoutes = append(nextRoutes, *picked)
			}
		}
		pendingRoutes = nextRoutes
	}
	return result, nil
}

func decryptorSelection(kind string, explicit *int64, explicitSource string, hasDefault bool, d BlueprintDefault) (*int64, int64, string) {
	if explicit != nil {
		return explicit, *explicit, explicitSource
	}
	if kind == "blueprint" && hasDefault && d.DecryptorTypeID != nil {
		return d.DecryptorTypeID, *d.DecryptorTypeID, "copied"
	}
	return nil, 0, "none"
}

// inventionAssumptionsActive follows the selected origin/decryptor settings.
// An origin chosen without a decryptor (nil or explicit zero) still starts at
// invented ME 2 / TE 4. Without an origin, an explicit zero only stays in the
// invention context when a copied decryptor already configured that recipe;
// otherwise copied ME/TE remain effective. BPC run deltas remain Step 6 and
// never alter the user's explicit requested target runs.
func inventionAssumptionsActive(kind, scienceMode string, decryptor *int64, originID int64, hasDefault bool, d BlueprintDefault) bool {
	if kind != "blueprint" || scienceMode == "existing" {
		return false
	}
	if originID > 0 {
		return true
	}
	if decryptor == nil {
		return false
	}
	if *decryptor > 0 {
		return true
	}
	return *decryptor == 0 && hasDefault && d.DecryptorTypeID != nil
}

func effectiveMaterialEfficiency(kind string, override *int32, overrideSource string, invention bool, decryptorID int64, hasDefault bool, d BlueprintDefault, decryptorModifiers func(int64) (int64, int64, int64, error)) (int64, string, error) {
	if kind != "blueprint" {
		return 0, "fixed", nil
	}
	if override != nil {
		me := int64(*override)
		if me < 0 || me > 10 {
			return 0, "", fmt.Errorf("invalid copied material efficiency")
		}
		return me, overrideSource, nil
	}
	if invention {
		me := int64(2)
		if decryptorID > 0 {
			materialDelta, _, _, err := decryptorModifiers(decryptorID)
			if err != nil {
				return 0, "", err
			}
			me += materialDelta
		}
		if me < 0 || me > 10 {
			return 0, "", fmt.Errorf("invalid invention material efficiency")
		}
		return me, "invention", nil
	}
	if hasDefault {
		me := int64(d.MaterialEfficiency)
		if me < 0 || me > 10 {
			return 0, "", fmt.Errorf("invalid copied material efficiency")
		}
		return me, "copied", nil
	}
	return 0, "fallback", nil
}

func effectiveTimeEfficiency(kind string, override *int32, overrideSource string, invention bool, decryptorID int64, hasDefault bool, d BlueprintDefault, decryptorModifiers func(int64) (int64, int64, int64, error)) (int64, string, error) {
	if kind != "blueprint" {
		return 0, "fixed", nil
	}
	if override != nil {
		te := int64(*override)
		if te < 0 || te > 20 {
			return 0, "", fmt.Errorf("invalid copied time efficiency")
		}
		return te, overrideSource, nil
	}
	if invention {
		te := int64(4)
		if decryptorID > 0 {
			_, timeDelta, _, err := decryptorModifiers(decryptorID)
			if err != nil {
				return 0, "", err
			}
			te += timeDelta
		}
		if te < 0 || te > 20 {
			return 0, "", fmt.Errorf("invalid invention time efficiency")
		}
		return te, "invention", nil
	}
	if hasDefault {
		te := int64(d.TimeEfficiency)
		if te < 0 || te > 20 {
			return 0, "", fmt.Errorf("invalid copied time efficiency")
		}
		return te, "copied", nil
	}
	return 0, "fallback", nil
}

func effectiveCap(override *int64, hasDefault bool, d BlueprintDefault, inventionFallback ...int64) (int64, string, error) {
	if override != nil {
		if *override <= 0 {
			return 0, "", fmt.Errorf("invalid maximum runs override")
		}
		return *override, "override", nil
	}
	if hasDefault && d.MaxRunsPerLine > 0 {
		return d.MaxRunsPerLine, "copied", nil
	}
	if hasDefault && d.MaxRunsPerLine < 0 {
		return 0, "", fmt.Errorf("invalid copied maximum runs")
	}
	if len(inventionFallback) > 0 && inventionFallback[0] > 0 {
		return inventionFallback[0], "invention", nil
	}
	return math.MaxInt64, "fallback", nil
}

// inventionOriginRuns returns the licensed manufacturing runs of one invented
// blueprint copy. A resolved origin wins; otherwise every published origin
// must agree on the same positive count rather than guessing between them.
func inventionOriginRuns(recipeID, originID int64, origins map[int64][]InventionOrigin) (int64, bool) {
	records := origins[recipeID]
	if len(records) == 0 {
		return 0, false
	}
	if originID > 0 {
		for _, record := range records {
			if record.BlueprintID == originID && record.Runs > 0 {
				return record.Runs, true
			}
		}
		return 0, false
	}
	var runs int64
	for i, record := range records {
		if record.Runs <= 0 {
			return 0, false
		}
		if i == 0 {
			runs = record.Runs
		} else if record.Runs != runs {
			return 0, false
		}
	}
	return runs, true
}

// inventionLicensedRuns adds the selected decryptor's run modifier to the
// resolved origin's licensed runs per copy. Explicit copied or override caps
// bypass this helper so saved settings always remain authoritative.
func inventionLicensedRuns(recipeID, originID, decryptorID int64, origins map[int64][]InventionOrigin, decryptorModifiers func(int64) (int64, int64, int64, error)) (int64, error) {
	runs, ok := inventionOriginRuns(recipeID, originID, origins)
	if !ok {
		return 0, nil
	}
	if decryptorID > 0 {
		_, _, delta, err := decryptorModifiers(decryptorID)
		if err != nil {
			return 0, err
		}
		if delta > 0 && runs > math.MaxInt64-delta {
			return 0, fmt.Errorf("invalid invention runs per copy")
		}
		if delta < 0 && runs < math.MinInt64-delta {
			return 0, fmt.Errorf("invalid invention runs per copy")
		}
		runs += delta
		if runs <= 0 {
			return 0, fmt.Errorf("invalid invention runs per copy")
		}
	}
	return runs, nil
}

func effectiveOrigin(override *int64, overrideSource string, hasDefault bool, d BlueprintDefault) (int64, string, error) {
	if override != nil {
		if *override <= 0 {
			return 0, "", fmt.Errorf("invalid invention origin override")
		}
		return *override, overrideSource, nil
	}
	if hasDefault && d.OriginID != nil {
		if *d.OriginID <= 0 {
			return 0, "", fmt.Errorf("invalid copied invention origin")
		}
		return *d.OriginID, "copied", nil
	}
	return 0, "none", nil
}

func facilityResolutionIDs(explicit *int64, copied *int64) (int64, int64, error) {
	copiedID := int64(0)
	if copied != nil {
		if *copied < 0 {
			return 0, 0, fmt.Errorf("invalid copied facility")
		}
		copiedID = *copied
	}
	if explicit != nil {
		if *explicit < 0 {
			return 0, 0, fmt.Errorf("invalid facility override")
		}
		if *explicit == 0 {
			return 0, 0, nil // explicit automatic selection bypasses copied site
		}
		return *explicit, copiedID, nil
	}
	return 0, copiedID, nil
}

func targetPlanConfig(target jobTarget, route Route, detail resolvedRecipe, defaults map[string]BlueprintDefault, origins map[int64][]InventionOrigin, decryptorModifiers func(int64) (int64, int64, int64, error), lookupSite func(Route, int64, int64) (Site, error), unrefined ...*UnrefinedRecipe) (planConfig, error) {
	return targetPlanConfigWithResolver(target, route, detail, blueprintDefaultResolverFromExact(defaults),
		origins, decryptorModifiers, lookupSite, unrefined...)
}

func targetPlanConfigWithResolver(target jobTarget, route Route, detail resolvedRecipe, resolver blueprintDefaultResolver, origins map[int64][]InventionOrigin, decryptorModifiers func(int64) (int64, int64, int64, error), lookupSite func(Route, int64, int64) (Site, error), unrefined ...*UnrefinedRecipe) (planConfig, error) {
	if !validScienceMode(target.ScienceMode) {
		return planConfig{}, fmt.Errorf("invalid science mode")
	}
	var raw *UnrefinedRecipe
	if len(unrefined) > 0 {
		raw = unrefined[0]
	}
	d, hasDefault := resolver.resolve(route, raw, detail.ProductGroupID, origins)
	decryptor, decryptorID, decryptorSource := decryptorSelection(route.Kind, target.DecryptorOverride, "target", hasDefault, d)
	originID, originSource, err := effectiveOrigin(target.OriginID, "target", hasDefault, d)
	if err != nil {
		return planConfig{}, err
	}
	originID, originSource = resolvePlanOrigin(route.RecipeID, route.Kind, originID, originSource, origins)
	invention := inventionAssumptionsActive(route.Kind, target.ScienceMode, decryptor, originID, hasDefault, d)
	me, meSource, err := effectiveMaterialEfficiency(route.Kind, target.MaterialEfficiency, "target", invention, decryptorID, hasDefault, d, decryptorModifiers)
	if err != nil {
		return planConfig{}, err
	}
	te, teSource, err := effectiveTimeEfficiency(route.Kind, target.TimeEfficiency, "target", invention, decryptorID, hasDefault, d, decryptorModifiers)
	if err != nil {
		return planConfig{}, err
	}
	var copiedFacility *int64
	if hasDefault {
		copiedFacility = d.FacilityID
	}
	explicitID, copiedID, err := facilityResolutionIDs(target.FacilityID, copiedFacility)
	if err != nil {
		return planConfig{}, err
	}
	site, err := lookupSite(planRouteSiteRoute(route, raw), explicitID, copiedID)
	if err != nil {
		return planConfig{}, err
	}
	maxRuns := target.RunsPerLine
	capSource := "explicit"
	if raw != nil {
		// A raw root still uses the selected copied raw cap (or the normal
		// copied fallback) when one is configured; without one the engine
		// derives its split suggestion from the requested parallel lines.
		maxRuns, capSource, err = effectiveCap(nil, hasDefault, d)
		if err != nil {
			return planConfig{}, err
		}
	}
	return planConfig{
		Route:           route,
		Recipe:          detail.Recipe,
		BaseSeconds:     detail.BaseSeconds,
		ME:              me,
		TE:              te,
		MaxRunsPerLine:  maxRuns,
		DecryptorID:     decryptorID,
		OriginID:        originID,
		ScienceMode:     target.ScienceMode,
		Site:            site,
		Source:          "target",
		MESource:        meSource,
		TESource:        teSource,
		CapSource:       capSource,
		DecryptorSource: decryptorSource,
		OriginSource:    originSource,
		Unrefined:       raw,
	}, nil
}

func intermediatePlanConfig(productID int64, selection intermediateSelection, detail resolvedRecipe, defaults map[string]BlueprintDefault, overrides map[overrideKey]Override, origins map[int64][]InventionOrigin, decryptorModifiers func(int64) (int64, int64, int64, error), lookupSite func(Route, int64, int64) (Site, error), unrefined ...*UnrefinedRecipe) (planConfig, error) {
	return intermediatePlanConfigWithResolver(productID, selection, detail, blueprintDefaultResolverFromExact(defaults),
		overrides, origins, decryptorModifiers, lookupSite, unrefined...)
}

func intermediatePlanConfigWithResolver(productID int64, selection intermediateSelection, detail resolvedRecipe, resolver blueprintDefaultResolver, overrides map[overrideKey]Override, origins map[int64][]InventionOrigin, decryptorModifiers func(int64) (int64, int64, int64, error), lookupSite func(Route, int64, int64) (Site, error), unrefined ...*UnrefinedRecipe) (planConfig, error) {
	route := selection.route
	var raw *UnrefinedRecipe
	if len(unrefined) > 0 {
		raw = unrefined[0]
	}
	d, hasDefault := resolver.resolve(route, raw, detail.ProductGroupID, origins)
	var override *Override
	if o, ok := overrides[overrideKey{TargetID: 0, ProductID: productID}]; ok {
		override = &o
	}
	var explicitDecryptor *int64
	if override != nil {
		explicitDecryptor = override.DecryptorTypeID
	}
	decryptor, decryptorID, decryptorSource := decryptorSelection(route.Kind, explicitDecryptor, "override", hasDefault, d)
	var explicitOrigin *int64
	if override != nil {
		explicitOrigin = override.OriginID
	}
	originID, originSource, err := effectiveOrigin(explicitOrigin, "override", hasDefault, d)
	if err != nil {
		return planConfig{}, err
	}
	originID, originSource = resolvePlanOrigin(route.RecipeID, route.Kind, originID, originSource, origins)
	scienceMode := ""
	if override != nil {
		scienceMode = override.ScienceMode
	}
	if !validScienceMode(scienceMode) {
		return planConfig{}, fmt.Errorf("invalid science mode")
	}
	invention := inventionAssumptionsActive(route.Kind, scienceMode, decryptor, originID, hasDefault, d)
	var explicitME *int32
	if override != nil {
		explicitME = override.MaterialEfficiency
	}
	me, meSource, err := effectiveMaterialEfficiency(route.Kind, explicitME, "override", invention, decryptorID, hasDefault, d, decryptorModifiers)
	if err != nil {
		return planConfig{}, err
	}
	var explicitTE *int32
	if override != nil {
		explicitTE = override.TimeEfficiency
	}
	te, teSource, err := effectiveTimeEfficiency(route.Kind, explicitTE, "override", invention, decryptorID, hasDefault, d, decryptorModifiers)
	if err != nil {
		return planConfig{}, err
	}
	var explicitCap *int64
	if override != nil {
		explicitCap = override.MaxRunsPerLine
	}
	// An invented blueprint with no explicit/copied line cap defaults to the
	// licensed runs of one invented copy from the SDE (plus the selected
	// decryptor's run modifier). This is a calculation default only: stored
	// defaults, targets and overrides are never rewritten.
	var inventionCap int64
	if explicitCap == nil && !(hasDefault && d.MaxRunsPerLine > 0) && invention {
		inventionCap, err = inventionLicensedRuns(route.RecipeID, originID, decryptorID, origins, decryptorModifiers)
		if err != nil {
			return planConfig{}, err
		}
	}
	capRuns, capSource, err := effectiveCap(explicitCap, hasDefault, d, inventionCap)
	if err != nil {
		return planConfig{}, err
	}
	var explicitFacility *int64
	if override != nil {
		explicitFacility = override.FacilityID
	}
	var copiedFacility *int64
	if hasDefault {
		copiedFacility = d.FacilityID
	}
	explicitID, copiedID, err := facilityResolutionIDs(explicitFacility, copiedFacility)
	if err != nil {
		return planConfig{}, err
	}
	site, err := lookupSite(planRouteSiteRoute(route, raw), explicitID, copiedID)
	if err != nil {
		return planConfig{}, err
	}
	return planConfig{
		Route:           route,
		Recipe:          detail.Recipe,
		BaseSeconds:     detail.BaseSeconds,
		ME:              me,
		TE:              te,
		MaxRunsPerLine:  capRuns,
		DecryptorID:     decryptorID,
		OriginID:        originID,
		ScienceMode:     scienceMode,
		Site:            site,
		Source:          selection.source,
		MESource:        meSource,
		TESource:        teSource,
		CapSource:       capSource,
		DecryptorSource: decryptorSource,
		OriginSource:    originSource,
		Unrefined:       raw,
	}, nil
}

// BuildJobGross returns the aggregate rows and selected routes from the same
// layout engine used by BuildJobLayout.
func BuildJobGross(ctx context.Context, tx pgx.Tx, userID, jobID int64) ([]Requirement, []Route, error) {
	layout, err := BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		return nil, nil, err
	}
	return layout.Rows, layout.Routes, nil
}

// IntermediateChoice is one explicit make/buy decision for an existing
// intermediate product in a job. A nil Route means Buy.
type IntermediateChoice struct {
	ProductID int64
	Route     *Route
}

func validRouteKind(kind string) bool {
	return kind == "blueprint" || kind == "reaction" || kind == "planetary"
}

func routeDiscovered(routes []Route, target Route) bool {
	for _, candidate := range routes {
		if candidate == target {
			return true
		}
	}
	return false
}

// SaveIntermediateChoices applies several Make/Buy choices atomically. Every
// product must already be an intermediate in the initial graph, every Make
// recipe must be discoverable for its product, and the complete resulting
// graph is validated once before commit. Duplicate products, stale revisions
// and foreign jobs roll back without partial writes; the queue and job
// revisions advance exactly once.
func (s Store) SaveIntermediateChoices(ctx context.Context, userID, expectedRevision, jobID int64, choices []IntermediateChoice) error {
	return mapQueueConflict(s.saveIntermediateChoices(ctx, userID, expectedRevision, jobID, choices))
}

func (s Store) saveIntermediateChoices(ctx context.Context, userID, expectedRevision, jobID int64, choices []IntermediateChoice) error {
	if userID <= 0 || jobID <= 0 {
		return ErrNotFound
	}
	if len(choices) == 0 || len(choices) > MaxGrossNodes {
		return fmt.Errorf("invalid make/buy choices")
	}
	seen := make(map[int64]bool, len(choices))
	for _, choice := range choices {
		if choice.ProductID <= 0 {
			return fmt.Errorf("invalid make/buy choice")
		}
		if seen[choice.ProductID] {
			return fmt.Errorf("%w: duplicate make/buy choice for product %d", ErrConflict, choice.ProductID)
		}
		seen[choice.ProductID] = true
		if choice.Route != nil && (choice.Route.ProductID != choice.ProductID ||
			choice.Route.RecipeID <= 0 || !validRouteKind(choice.Route.Kind)) {
			return fmt.Errorf("invalid make/buy choice")
		}
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, expectedRevision); err != nil {
		return err
	}
	if err := checkOwnedJob(ctx, tx, userID, jobID); err != nil {
		return err
	}
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	intermediates := make(map[int64]bool)
	for _, row := range layout.Rows {
		if row.TypeID > 0 && row.Intermediate > 0 {
			intermediates[row.TypeID] = true
		}
	}
	productIDs := make([]int64, 0, len(choices))
	for _, choice := range choices {
		if !intermediates[choice.ProductID] {
			return ErrNotFound
		}
		productIDs = append(productIDs, choice.ProductID)
	}
	sort.Slice(productIDs, func(i, j int) bool { return productIDs[i] < productIDs[j] })
	discovered, err := DiscoverRoutes(ctx, tx, productIDs)
	if err != nil {
		return err
	}
	byProduct := make(map[int64][]Route, len(productIDs))
	for _, route := range discovered {
		byProduct[route.ProductID] = append(byProduct[route.ProductID], route)
	}
	currentRoutes := make(map[int64]Route, len(layout.IntermediateRoutes))
	for _, route := range layout.IntermediateRoutes {
		if _, exists := currentRoutes[route.ProductID]; !exists {
			currentRoutes[route.ProductID] = route
		}
	}
	existingRoutes := make(map[int64]Route, len(choices))
	rows, err := tx.Query(ctx, `SELECT product_type_id,recipe_kind,recipe_id FROM pipeline_recipe_choices
		WHERE job_id=$1 AND product_type_id=ANY($2::bigint[])`, jobID, productIDs)
	if err != nil {
		return err
	}
	for rows.Next() {
		var productID int64
		var route Route
		if err := rows.Scan(&productID, &route.Kind, &route.RecipeID); err != nil {
			rows.Close()
			return err
		}
		route.ProductID = productID
		existingRoutes[productID] = route
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	type resolvedChoice struct {
		ProductID int64
		Route     Route
		Make      bool
	}
	resolved := make([]resolvedChoice, 0, len(choices))
	for _, choice := range choices {
		available := byProduct[choice.ProductID]
		if len(available) == 0 {
			return fmt.Errorf("selected intermediate recipe unavailable")
		}
		if choice.Route != nil {
			if !routeDiscovered(available, *choice.Route) {
				return fmt.Errorf("selected intermediate recipe unavailable")
			}
			resolved = append(resolved, resolvedChoice{ProductID: choice.ProductID, Route: *choice.Route, Make: true})
			continue
		}
		// An explicit Buy keeps the currently made recipe when one exists,
		// then an existing saved recipe, and otherwise any discovered route
		// supplies the required row identity because a bought choice never
		// expands through its recipe.
		route, ok := currentRoutes[choice.ProductID]
		if !ok || !routeDiscovered(available, route) {
			route, ok = existingRoutes[choice.ProductID]
			if !ok || !routeDiscovered(available, route) {
				route = available[0]
			}
		}
		resolved = append(resolved, resolvedChoice{ProductID: choice.ProductID, Route: route, Make: false})
	}
	for _, choice := range resolved {
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id,make_product)
			VALUES($1,$2,$3,$4,$5) ON CONFLICT(job_id,product_type_id) DO UPDATE
			SET recipe_kind=EXCLUDED.recipe_kind,recipe_id=EXCLUDED.recipe_id,make_product=EXCLUDED.make_product`,
			jobID, choice.ProductID, choice.Route.Kind, choice.Route.RecipeID, choice.Make); err != nil {
			return err
		}
	}
	// Validate the complete proposed graph once, after every row is staged.
	if _, err := s.BuildJobLayout(ctx, tx, userID, jobID); err != nil {
		return err
	}
	return s.finishQueueMutation(ctx, tx, userID, jobID)
}

// SetIntermediateRoute changes an existing ingredient's explicit make/buy
// choice, including a product that is also a root target. The server derives
// membership from the current graph under the queue lock and validates the
// resulting graph before committing.
// Repeatable-read serialization and deadlock failures surface as ErrConflict
// just like the other queue writes.
func (s Store) SetIntermediateRoute(ctx context.Context, userID, expectedRevision, jobID, productID int64, route *Route) error {
	return mapQueueConflict(s.setIntermediateRoute(ctx, userID, expectedRevision, jobID, productID, route))
}

func (s Store) setIntermediateRoute(ctx context.Context, userID, expectedRevision, jobID, productID int64, route *Route) error {
	if jobID <= 0 || productID <= 0 || (route != nil && route.ProductID != productID) {
		return ErrNotFound
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, expectedRevision); err != nil {
		return err
	}
	layout, err := BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	found := false
	for _, row := range layout.Rows {
		if row.TypeID == productID && row.Intermediate > 0 {
			found = true
			break
		}
	}
	if !found {
		return ErrNotFound
	}
	currentRoutes := layout.IntermediateRoutes
	if route == nil {
		var selected *Route
		for _, candidate := range currentRoutes {
			if candidate.ProductID == productID {
				c := candidate
				selected = &c
				break
			}
		}
		if selected == nil {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id,make_product)
			VALUES($1,$2,$3,$4,FALSE) ON CONFLICT(job_id,product_type_id) DO UPDATE
			SET recipe_kind=EXCLUDED.recipe_kind,recipe_id=EXCLUDED.recipe_id,make_product=FALSE`,
			jobID, productID, selected.Kind, selected.RecipeID)
	} else {
		available, queryErr := DiscoverRoutes(ctx, tx, []int64{productID})
		if queryErr != nil {
			return queryErr
		}
		found = false
		for _, candidate := range available {
			if candidate == *route {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("selected intermediate recipe unavailable")
		}
		_, err = tx.Exec(ctx, `INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id,make_product)
			VALUES($1,$2,$3,$4,TRUE) ON CONFLICT(job_id,product_type_id) DO UPDATE
			SET recipe_kind=EXCLUDED.recipe_kind,recipe_id=EXCLUDED.recipe_id,make_product=TRUE`, jobID, productID, route.Kind, route.RecipeID)
	}
	if err != nil {
		return err
	}
	// Cycle and SDE validation occurs after the proposed change, before commit.
	if _, err := BuildJobLayout(ctx, tx, userID, jobID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET revision=revision+1,updated_at=now() WHERE id=$1 AND user_id=$2`, jobID, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
