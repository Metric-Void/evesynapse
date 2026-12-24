package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// Optimization is an in-memory Make/Buy graph context for one owned job.
// LoadOptimization discovers every reachable intermediate through both made
// and bought branches, so an intermediate hidden below a currently bought
// product can still be toggled without a second database read. Layout rebuilds
// the normal gross plan graph and science annotations purely from this
// snapshot; it never reads the database, clock, prices or ESI.
type Optimization struct {
	userID  int64
	jobID   int64
	roots   []planRoot
	configs map[int64]planConfig
	routes  map[int64]Route
	current map[int64]bool
	facts   *scienceReferenceFacts
}

// LoadOptimization loads one owned job's complete reachable optimization graph
// from the caller's consistent transaction snapshot. Roots, fixed overrides,
// ME/TE/caps, sites, recipe kinds and science settings are resolved exactly as
// BuildJobLayout resolves them. Bought branches are traversed too, using the
// saved choice route or the unambiguous default route; an ambiguous or
// unavailable route is never guessed and remains non-changeable.
func (s Store) LoadOptimization(ctx context.Context, tx pgx.Tx, userID, jobID int64) (*Optimization, error) {
	if userID <= 0 || jobID <= 0 {
		return nil, ErrNotFound
	}
	session := newPlanLoadSession(ctx, tx, userID, s.ResolveSite)
	loader := newQueuePlanLoader(session, []Job{{ID: jobID}})
	if err := loader.prepare(); err != nil {
		return nil, err
	}
	if !loader.owned[jobID] {
		return nil, ErrNotFound
	}
	targets := loader.targets[jobID]
	if len(targets) == 0 {
		return nil, ErrNotFound
	}
	for _, target := range targets {
		if target.ID <= 0 {
			return nil, fmt.Errorf("invalid target identity")
		}
	}
	snapshot, err := parseCopiedDefaults(loader.defaults[jobID])
	if err != nil {
		return nil, fmt.Errorf("invalid copied blueprint defaults: %w", err)
	}
	choices := loader.choices[jobID]
	if choices == nil {
		choices = map[int64]routeChoice{}
	}
	overrideList := loader.overrides[jobID]
	overrides := make(map[overrideKey]Override, len(overrideList))
	for _, override := range overrideList {
		overrides[overrideKey{TargetID: override.TargetID, ProductID: override.ProductID}] = override
	}
	defaultResolver, err := session.newBlueprintDefaultResolver(snapshot)
	if err != nil {
		return nil, err
	}
	reactions, err := session.reactionSettingsForJob()
	if err != nil {
		return nil, err
	}
	discovery, err := discoverOptimizationRoutesWithSDE(ctx, tx, session, defaultResolver, choices, targets, reactions)
	if err != nil {
		return nil, err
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
	for _, productID := range sortedOptimizationProductIDs(discovery.intermediate) {
		addPrefetchRoute(discovery.intermediate[productID].route)
	}
	sort.Slice(prefetchRoutes, func(i, j int) bool {
		if prefetchRoutes[i].ProductID != prefetchRoutes[j].ProductID {
			return prefetchRoutes[i].ProductID < prefetchRoutes[j].ProductID
		}
		return prefetchRoutes[i].Kind < prefetchRoutes[j].Kind
	})
	if s.ResolveSite != nil {
		if err := prefetchRouteProducts(ctx, tx, userID, prefetchRoutes); err != nil {
			return nil, err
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
	originRecords, err := session.publishedInventionOriginsFor(originIDs)
	if err != nil {
		return nil, err
	}
	origins := make(map[int64][]InventionOrigin, len(originRecords))
	for blueprintID, records := range originRecords {
		list := make([]InventionOrigin, 0, len(records))
		for _, record := range records {
			list = append(list, record.InventionOrigin)
		}
		origins[blueprintID] = list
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
	decryptors, err := session.inventionDecryptorsFor(decryptorIDs)
	if err != nil {
		return nil, err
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
			return nil, fmt.Errorf("selected recipe for product %d is unavailable or mismatched", route.ProductID)
		}
		cfg, err := targetPlanConfigWithResolver(target, route, detail, defaultResolver, origins, decryptorModifiers, session.lookupPlanSite, discovery.unrefined[route])
		if err != nil {
			return nil, err
		}
		roots = append(roots, planRoot{TargetID: target.ID, RunsPerLine: target.RunsPerLine, Lines: target.Lines, RemainderRuns: target.RemainderRuns, Config: cfg})
	}

	configs := make(map[int64]planConfig, len(discovery.intermediate))
	routes := make(map[int64]Route, len(discovery.intermediate))
	current := make(map[int64]bool, len(discovery.intermediate))
	for _, productID := range sortedOptimizationProductIDs(discovery.intermediate) {
		selection := discovery.intermediate[productID]
		detail, ok := discovery.details[selection.route]
		if !ok {
			if discovery.made[productID] {
				return nil, fmt.Errorf("selected recipe for product %d is unavailable or mismatched", productID)
			}
			continue
		}
		cfg, err := intermediatePlanConfigWithResolver(productID, selection, detail, defaultResolver, overrides, origins, decryptorModifiers, session.lookupPlanSite, discovery.unrefined[selection.route])
		if err != nil {
			if discovery.made[productID] {
				return nil, err
			}
			// A hidden bought route with stale settings must not block loading
			// the rest of the graph; it simply stays non-changeable until fixed.
			continue
		}
		configs[productID] = cfg
		routes[productID] = selection.route
		current[productID] = discovery.made[productID]
	}

	scienceLayout := optimizationScienceLayout(roots, configs)
	facts, err := session.scienceReferenceFactsFor(scienceLayout)
	if err != nil {
		return nil, err
	}
	return &Optimization{
		userID:  userID,
		jobID:   jobID,
		roots:   roots,
		configs: configs,
		routes:  routes,
		current: current,
		facts:   facts,
	}, nil
}

func sortedOptimizationProductIDs(selections map[int64]intermediateSelection) []int64 {
	ids := make([]int64, 0, len(selections))
	for id := range selections {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func optimizationScienceLayout(roots []planRoot, configs map[int64]planConfig) *Layout {
	layout := &Layout{}
	for _, root := range roots {
		cfg := root.Config
		if cfg.Route.Kind != "blueprint" {
			continue
		}
		layout.Steps = append(layout.Steps, Step{
			Key:         "optimization:root:" + strconv.FormatInt(root.TargetID, 10),
			ProductID:   cfg.Recipe.ProductID,
			RecipeID:    cfg.Route.RecipeID,
			Kind:        cfg.Route.Kind,
			DecryptorID: cfg.DecryptorID,
		})
	}
	ids := make([]int64, 0, len(configs))
	for id := range configs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, productID := range ids {
		cfg := configs[productID]
		if cfg.Route.Kind != "blueprint" {
			continue
		}
		layout.Steps = append(layout.Steps, Step{
			Key:         "optimization:intermediate:" + strconv.FormatInt(productID, 10),
			ProductID:   cfg.Recipe.ProductID,
			RecipeID:    cfg.Route.RecipeID,
			Kind:        cfg.Route.Kind,
			DecryptorID: cfg.DecryptorID,
		})
	}
	return layout
}

// Current returns a copy of all changeable intermediate IDs mapped to their
// current Make (true) or Buy (false) state, including hidden intermediates
// below bought branches. Routes not eligible without guessing are omitted.
func (o *Optimization) Current() map[int64]bool {
	out := make(map[int64]bool, len(o.current))
	for id, made := range o.current {
		out[id] = made
	}
	return out
}

// Routes returns a copy of the preserved saved/default route for every
// changeable intermediate in Current.
func (o *Optimization) Routes() map[int64]Route {
	out := make(map[int64]Route, len(o.routes))
	for id, route := range o.routes {
		out[id] = route
	}
	return out
}

// Layout rebuilds the complete gross plan and science annotations in memory
// from makeByID. Entries override the loaded current state; an omitted
// changeable product keeps its current Make/Buy state. Unknown or
// non-changeable product IDs are rejected rather than silently ignored.
func (o *Optimization) Layout(makeByID map[int64]bool) (Layout, error) {
	if o == nil {
		return Layout{}, fmt.Errorf("invalid optimization")
	}
	for productID := range makeByID {
		if _, ok := o.routes[productID]; !ok {
			return Layout{}, fmt.Errorf("product %d is not a changeable intermediate", productID)
		}
	}
	resolve := func(productID, _ int64) (planConfig, bool, error) {
		cfg, ok := o.configs[productID]
		if !ok {
			return planConfig{}, false, nil
		}
		made := o.current[productID]
		if override, ok := makeByID[productID]; ok {
			made = override
		}
		if !made {
			return planConfig{}, false, nil
		}
		return cfg, true, nil
	}
	roots := append([]planRoot(nil), o.roots...)
	layout, err := expandPlanGraph(planGraphInput{Roots: roots, ResolveIntermediate: resolve})
	if err != nil {
		return Layout{}, err
	}
	if err := attachScienceFacts(&layout, o.facts); err != nil {
		return Layout{}, err
	}
	return layout, nil
}

// AllMakeLayout returns Layout with every changeable intermediate set to Make.
// It can fail when that combination is cyclic or exceeds the normal plan line
// limits; Coverage remains available as a non-expanding union for preloading.
func (o *Optimization) AllMakeLayout() (Layout, error) {
	if o == nil {
		return Layout{}, fmt.Errorf("invalid optimization")
	}
	makeByID := make(map[int64]bool, len(o.current))
	for id := range o.current {
		makeByID[id] = true
	}
	return o.Layout(makeByID)
}

// Coverage returns a synthetic layout describing the union of every priceable
// product, material and reachable route in the optimization graph across all
// Make/Buy combinations. It never expands quantities or enforces line limits,
// so it is suitable for preloading names and prices even when AllMakeLayout is
// cyclic or too large. Quantities are zero placeholders and must not be used
// for costing.
func (o *Optimization) Coverage() Layout {
	if o == nil {
		return Layout{}
	}
	layout := Layout{}
	ids := map[int64]bool{}
	add := func(id int64) {
		if id > 0 {
			ids[id] = true
		}
	}
	seenRoute := map[Route]bool{}
	seenIntermediate := map[Route]bool{}
	edgeSeen := map[struct {
		consumerKey string
		productID   int64
		science     bool
	}]bool{}
	coverageStep := func(key string, root bool, targetID int64, cfg planConfig) Step {
		site := effectivePlanSite(cfg)
		recipeID := cfg.Route.RecipeID
		if cfg.Unrefined != nil {
			recipeID = cfg.Unrefined.Entry.Pair.RawFormula
		}
		step := Step{
			Key:             key,
			TargetID:        targetID,
			ProductID:       cfg.Recipe.ProductID,
			RecipeID:        recipeID,
			MaxRunsPerLine:  cfg.MaxRunsPerLine,
			ME:              effectiveME(cfg),
			TE:              effectiveTE(cfg),
			DecryptorID:     cfg.DecryptorID,
			OriginID:        cfg.OriginID,
			Kind:            cfg.Route.Kind,
			Source:          cfg.Source,
			MESource:        cfg.MESource,
			TESource:        cfg.TESource,
			CapSource:       cfg.CapSource,
			DecryptorSource: cfg.DecryptorSource,
			OriginSource:    cfg.OriginSource,
			ScienceMode:     cfg.ScienceMode,
			Site:            site,
			Root:            root,
		}
		if root {
			step.TargetIDs = []int64{targetID}
		}
		layout.Steps = append(layout.Steps, step)
		for _, input := range cfg.Recipe.Inputs {
			key := struct {
				consumerKey string
				productID   int64
				science     bool
			}{consumerKey: step.Key, productID: input.TypeID}
			if edgeSeen[key] {
				continue
			}
			edgeSeen[key] = true
			layout.Edges = append(layout.Edges, Edge{
				ConsumerKey:   step.Key,
				ProductID:     input.TypeID,
				DestinationID: site.ID,
			})
		}
		return step
	}
	for _, root := range o.roots {
		cfg := root.Config
		add(cfg.Route.ProductID)
		add(cfg.Recipe.ProductID)
		for _, input := range cfg.Recipe.Inputs {
			add(input.TypeID)
		}
		key := "optimization:root:" + strconv.FormatInt(root.TargetID, 10)
		coverageStep(key, true, root.TargetID, cfg)
		if !seenRoute[cfg.Route] {
			seenRoute[cfg.Route] = true
			layout.Routes = append(layout.Routes, cfg.Route)
		}
	}
	productIDs := make([]int64, 0, len(o.configs))
	for id := range o.configs {
		productIDs = append(productIDs, id)
	}
	sort.Slice(productIDs, func(i, j int) bool { return productIDs[i] < productIDs[j] })
	for _, productID := range productIDs {
		cfg := o.configs[productID]
		add(cfg.Route.ProductID)
		add(cfg.Recipe.ProductID)
		for _, input := range cfg.Recipe.Inputs {
			add(input.TypeID)
		}
		key := "optimization:intermediate:" + strconv.FormatInt(productID, 10)
		coverageStep(key, false, 0, cfg)
		route := o.routes[productID]
		if !seenIntermediate[route] {
			seenIntermediate[route] = true
			layout.IntermediateRoutes = append(layout.IntermediateRoutes, route)
		}
		if !seenRoute[route] {
			seenRoute[route] = true
			layout.Routes = append(layout.Routes, route)
		}
	}
	type scienceCoverage struct {
		key       string
		productID int64
		cfg       planConfig
		step      Step
	}
	var scienceConfigs []scienceCoverage
	for _, root := range o.roots {
		if root.Config.Route.Kind != "blueprint" {
			continue
		}
		key := "optimization:root:" + strconv.FormatInt(root.TargetID, 10)
		var step Step
		for _, candidate := range layout.Steps {
			if candidate.Key == key {
				step = candidate
				break
			}
		}
		scienceConfigs = append(scienceConfigs, scienceCoverage{
			key:       key,
			productID: root.Config.Recipe.ProductID,
			cfg:       root.Config,
			step:      step,
		})
	}
	for _, productID := range productIDs {
		cfg := o.configs[productID]
		if cfg.Route.Kind != "blueprint" {
			continue
		}
		key := "optimization:intermediate:" + strconv.FormatInt(productID, 10)
		var step Step
		for _, candidate := range layout.Steps {
			if candidate.Key == key {
				step = candidate
				break
			}
		}
		scienceConfigs = append(scienceConfigs, scienceCoverage{
			key:       key,
			productID: productID,
			cfg:       cfg,
			step:      step,
		})
	}
	for _, item := range scienceConfigs {
		materials := map[int64]bool{}
		if o.facts != nil {
			for _, origin := range o.facts.originsByBlueprint[item.cfg.Route.RecipeID] {
				for _, material := range origin.Materials {
					if material.TypeID > 0 {
						materials[material.TypeID] = true
						add(material.TypeID)
					}
				}
			}
		}
		if len(materials) == 0 {
			continue
		}
		materialIDs := make([]int64, 0, len(materials))
		for id := range materials {
			materialIDs = append(materialIDs, id)
		}
		sort.Slice(materialIDs, func(i, j int) bool { return materialIDs[i] < materialIDs[j] })
		req := ScienceRequirement{
			StepKey:     item.key,
			Mode:        item.cfg.ScienceMode,
			ProductID:   item.productID,
			RecipeID:    item.cfg.Route.RecipeID,
			OriginID:    item.cfg.OriginID,
			DecryptorID: item.cfg.DecryptorID,
		}
		for _, materialID := range materialIDs {
			req.Materials = append(req.Materials, ScienceMaterial{TypeID: materialID})
			edgeKey := struct {
				consumerKey string
				productID   int64
				science     bool
			}{consumerKey: item.key, productID: materialID, science: true}
			if edgeSeen[edgeKey] {
				continue
			}
			edgeSeen[edgeKey] = true
			layout.Edges = append(layout.Edges, Edge{
				ConsumerKey:   item.key,
				ProductID:     materialID,
				DestinationID: item.step.Site.ID,
				Science:       true,
			})
		}
		layout.Science = append(layout.Science, req)
	}
	allIDs := make([]int64, 0, len(ids))
	for id := range ids {
		allIDs = append(allIDs, id)
	}
	sort.Slice(allIDs, func(i, j int) bool { return allIDs[i] < allIDs[j] })
	layout.Rows = make([]Requirement, 0, len(allIDs))
	for _, id := range allIDs {
		layout.Rows = append(layout.Rows, Requirement{TypeID: id})
	}
	return layout
}

type optimizationWrite struct {
	productID int64
	route     Route
	make      bool
}

// stageOptimizationChanges validates changes against the loaded graph, derives
// the next Make/Buy map and writes only rows that actually change. Overrides,
// targets and unrelated saved choices are never touched.
func stageOptimizationChanges(ctx context.Context, tx pgx.Tx, jobID int64, opt *Optimization,
	changes map[int64]bool) (map[int64]bool, bool, error) {
	current := opt.Current()
	routes := opt.Routes()
	next := make(map[int64]bool, len(current))
	for id, made := range current {
		next[id] = made
	}
	productIDs := make([]int64, 0, len(changes))
	for productID := range changes {
		productIDs = append(productIDs, productID)
	}
	sort.Slice(productIDs, func(i, j int) bool { return productIDs[i] < productIDs[j] })
	writes := make([]optimizationWrite, 0, len(productIDs))
	for _, productID := range productIDs {
		cur, ok := current[productID]
		if !ok {
			return nil, false, ErrNotFound
		}
		next[productID] = changes[productID]
		if changes[productID] == cur {
			continue
		}
		route, ok := routes[productID]
		if !ok {
			return nil, false, ErrNotFound
		}
		writes = append(writes, optimizationWrite{productID: productID, route: route, make: changes[productID]})
	}
	if len(writes) == 0 {
		return next, false, nil
	}
	for _, write := range writes {
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id,make_product)
			VALUES($1,$2,$3,$4,$5) ON CONFLICT(job_id,product_type_id) DO UPDATE
			SET recipe_kind=EXCLUDED.recipe_kind,recipe_id=EXCLUDED.recipe_id,make_product=EXCLUDED.make_product`,
			jobID, write.productID, write.route.Kind, write.route.RecipeID, write.make); err != nil {
			return nil, false, err
		}
	}
	return next, true, nil
}

func validOptimizationChanges(changes map[int64]bool) error {
	if len(changes) == 0 || len(changes) > MaxGrossNodes {
		return fmt.Errorf("invalid optimization changes")
	}
	for productID := range changes {
		if productID <= 0 {
			return fmt.Errorf("invalid optimization changes")
		}
	}
	return nil
}

// ApplyOptimization atomically applies Make/Buy toggles to one owned job after
// checking the queue revision. Eligible routes are rederived from the complete
// reachable graph (including hidden intermediates), only changed rows are
// written, the resulting persisted graph is validated once, and overrides are
// preserved. A request with no changed values validates ownership/revision but
// performs no write or revision bump.
func (s Store) ApplyOptimization(ctx context.Context, userID, revision, jobID int64, changes map[int64]bool) error {
	return mapQueueConflict(s.applyOptimization(ctx, userID, revision, jobID, changes))
}

func (s Store) applyOptimization(ctx context.Context, userID, revision, jobID int64, changes map[int64]bool) error {
	if userID <= 0 || jobID <= 0 {
		return ErrNotFound
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	if err := checkOwnedJob(ctx, tx, userID, jobID); err != nil {
		return err
	}
	opt, err := s.LoadOptimization(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	if err := s.applyOptimizationLocked(ctx, tx, userID, jobID, opt, changes, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// OptimizationValidateFunc optionally validates the persisted final layout
// inside ApplyOptimizationTx before revisions are advanced in the caller's
// transaction.
type OptimizationValidateFunc func(ctx context.Context, tx pgx.Tx, opt *Optimization, next map[int64]bool, layout Layout) error

// ApplyOptimizationTx applies optimization changes in a caller-owned
// transaction using an already loaded Optimization, avoiding a second graph
// load. It locks the queue, checks the revision and ownership, writes only
// changed Make/Buy rows, validates the persisted final graph with
// BuildJobLayout, runs validate when non-nil with that layout, and advances
// job/queue revisions without committing. The caller must commit on nil and
// roll back on error.
func (s Store) ApplyOptimizationTx(ctx context.Context, tx pgx.Tx, userID, revision, jobID int64,
	opt *Optimization, changes map[int64]bool, validate OptimizationValidateFunc) error {
	return mapQueueConflict(s.applyOptimizationTx(ctx, tx, userID, revision, jobID, opt, changes, validate))
}

func (s Store) applyOptimizationTx(ctx context.Context, tx pgx.Tx, userID, revision, jobID int64,
	opt *Optimization, changes map[int64]bool, validate OptimizationValidateFunc) error {
	if userID <= 0 || jobID <= 0 {
		return ErrNotFound
	}
	if opt == nil || opt.userID != userID || opt.jobID != jobID {
		return errors.New("optimization does not belong to this job")
	}
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	if err := checkOwnedJob(ctx, tx, userID, jobID); err != nil {
		return err
	}
	return s.applyOptimizationLocked(ctx, tx, userID, jobID, opt, changes, validate)
}

func (s Store) applyOptimizationLocked(ctx context.Context, tx pgx.Tx, userID, jobID int64,
	opt *Optimization, changes map[int64]bool, validate OptimizationValidateFunc) error {
	if err := validOptimizationChanges(changes); err != nil {
		return err
	}
	next, wrote, err := stageOptimizationChanges(ctx, tx, jobID, opt, changes)
	if err != nil {
		return err
	}
	if !wrote {
		return nil
	}
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	if validate != nil {
		if err := validate(ctx, tx, opt, next, layout); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET revision=revision+1,updated_at=now() WHERE id=$1 AND user_id=$2`,
		jobID, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return nil
}
