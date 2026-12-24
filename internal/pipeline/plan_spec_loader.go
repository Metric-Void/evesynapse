package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
)

func jobTargetsFromTargets(targets []Target) []jobTarget {
	if len(targets) == 0 {
		return nil
	}
	out := make([]jobTarget, len(targets))
	for i, target := range targets {
		out[i] = jobTarget{
			ID:                 target.ID,
			ProductID:          target.ProductID,
			RecipeKind:         target.RecipeKind,
			RecipeID:           target.RecipeID,
			RunsPerLine:        target.RunsPerLine,
			Lines:              target.Lines,
			RemainderRuns:      target.RemainderRuns,
			MaterialEfficiency: target.MaterialEfficiency,
			TimeEfficiency:     target.TimeEfficiency,
			FacilityID:         target.FacilityID,
			DecryptorOverride:  target.DecryptorOverride,
			OriginID:           target.OriginID,
			ScienceMode:        target.ScienceMode,
		}
	}
	return out
}

// buildJobPlanSpec adapts already-loaded job-owned inputs to the graph engine.
// All reads it performs are immutable SDE reference reads or account-global
// settings shared by the session.
func (s *planLoadSession) buildJobPlanSpec(jobID int64, mode string, targets []jobTarget,
	snapshot copiedDefaultsSnapshot, choices map[int64]routeChoice, overrideList []Override) (jobPlanSpec, error) {
	defaultResolver, err := s.newBlueprintDefaultResolver(snapshot)
	if err != nil {
		return jobPlanSpec{}, err
	}
	// Reaction routes and scrap yield are account-global for every job,
	// including legacy jobs with historical reaction keys in copied_defaults.
	// Read them in the caller's transaction so the layout sees one snapshot.
	reactions, err := s.reactionSettingsForJob()
	if err != nil {
		return jobPlanSpec{}, err
	}

	overrides := make(map[overrideKey]Override, len(overrideList))
	for _, override := range overrideList {
		overrides[overrideKey{TargetID: override.TargetID, ProductID: override.ProductID}] = override
	}

	discovery, err := discoverJobRoutesWithSDE(s.ctx, s.tx, s, defaultResolver, choices, targets, reactions)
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
	if s.resolveSiteFn != nil {
		if err := prefetchRouteProducts(s.ctx, s.tx, s.userID, prefetchRoutes); err != nil {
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
	originRecords, err := s.publishedInventionOriginsFor(originIDs)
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
	decryptors, err := s.inventionDecryptorsFor(decryptorIDs)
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
		cfg, err := targetPlanConfigWithResolver(target, route, detail, defaultResolver, origins, decryptorModifiers, s.lookupPlanSite, discovery.unrefined[route])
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
		cfg, err := intermediatePlanConfigWithResolver(productID, selection, detail, defaultResolver, overrides, origins, decryptorModifiers, s.lookupPlanSite, discovery.unrefined[selection.route])
		if err != nil {
			return planConfig{}, false, err
		}
		return cfg, true, nil
	}
	return jobPlanSpec{jobID: jobID, mode: mode, roots: roots, resolveIntermediate: intermediateResolver}, nil
}

// queuePlanLoader loads job-owned plan inputs for a whole queue once and
// shares the session's immutable SDE caches across jobs. Callers supply the
// Job values from ListJobs; when a caller supplies only partial Job values
// (empty Targets or nil Defaults), the missing pieces are loaded in one batch
// for those jobs.
type queuePlanLoader struct {
	session *planLoadSession
	jobs    []Job

	prepared   bool
	prepareErr error

	targets   map[int64][]jobTarget
	defaults  map[int64][]byte
	choices   map[int64]map[int64]routeChoice
	overrides map[int64][]Override
	owned     map[int64]bool
}

func newQueuePlanLoader(session *planLoadSession, jobs []Job) *queuePlanLoader {
	return &queuePlanLoader{session: session, jobs: jobs}
}

func (l *queuePlanLoader) load(job Job) (jobPlanSpec, error) {
	if err := l.prepare(); err != nil {
		return jobPlanSpec{}, err
	}
	if !l.owned[job.ID] {
		return jobPlanSpec{}, ErrNotFound
	}
	targets := l.targets[job.ID]
	if len(targets) == 0 {
		return jobPlanSpec{}, ErrNotFound
	}
	for _, target := range targets {
		if target.ID <= 0 {
			return jobPlanSpec{}, fmt.Errorf("invalid target identity")
		}
	}
	snapshot, err := parseCopiedDefaults(l.defaults[job.ID])
	if err != nil {
		return jobPlanSpec{}, fmt.Errorf("invalid copied blueprint defaults: %w", err)
	}
	choices := l.choices[job.ID]
	if choices == nil {
		choices = map[int64]routeChoice{}
	}
	return l.session.buildJobPlanSpec(job.ID, job.Mode, targets, snapshot, choices, l.overrides[job.ID])
}

func (l *queuePlanLoader) prepare() error {
	if l.prepared {
		return l.prepareErr
	}
	l.prepared = true
	l.prepareErr = l.prepareBatch()
	return l.prepareErr
}

func (l *queuePlanLoader) prepareBatch() error {
	if len(l.jobs) == 0 {
		return nil
	}
	ctx, tx, userID := l.session.ctx, l.session.tx, l.session.userID
	ids := make([]int64, 0, len(l.jobs))
	seen := make(map[int64]bool, len(l.jobs))
	for _, job := range l.jobs {
		if !seen[job.ID] {
			seen[job.ID] = true
			ids = append(ids, job.ID)
		}
	}
	// One ownership read preserves loadJobPlanSpec's ErrNotFound for missing
	// or foreign jobs while avoiding a per-job job lookup.
	rows, err := tx.Query(ctx, `SELECT id FROM pipeline_jobs WHERE user_id=$1 AND id=ANY($2::bigint[])`, userID, ids)
	if err != nil {
		return err
	}
	l.owned = make(map[int64]bool, len(ids))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		l.owned[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	l.targets = make(map[int64][]jobTarget, len(ids))
	l.defaults = make(map[int64][]byte, len(ids))
	var fallbackTargets, fallbackDefaults []int64
	for _, job := range l.jobs {
		if _, done := l.targets[job.ID]; done {
			continue
		}
		if len(job.Targets) > 0 {
			l.targets[job.ID] = jobTargetsFromTargets(job.Targets)
		} else {
			fallbackTargets = append(fallbackTargets, job.ID)
		}
		if job.Defaults != nil {
			l.defaults[job.ID] = append([]byte(nil), job.Defaults...)
		} else {
			fallbackDefaults = append(fallbackDefaults, job.ID)
		}
	}
	if len(fallbackTargets) > 0 {
		rows, err := tx.Query(ctx, `SELECT t.job_id,t.id,t.product_type_id,t.recipe_kind,t.recipe_id,t.runs_per_line,t.line_count,t.remainder_runs,
			t.material_efficiency_override,t.time_efficiency_override,t.facility_override,t.decryptor_override,t.origin_override,t.science_mode
			FROM pipeline_targets t JOIN pipeline_jobs j ON j.id=t.job_id
			WHERE j.user_id=$1 AND t.job_id=ANY($2::bigint[])
			ORDER BY t.job_id,t.position,t.id`, userID, fallbackTargets)
		if err != nil {
			return err
		}
		for rows.Next() {
			var jobID int64
			var target jobTarget
			if err := rows.Scan(&jobID, &target.ID, &target.ProductID, &target.RecipeKind, &target.RecipeID,
				&target.RunsPerLine, &target.Lines, &target.RemainderRuns, &target.MaterialEfficiency,
				&target.TimeEfficiency, &target.FacilityID, &target.DecryptorOverride, &target.OriginID,
				&target.ScienceMode); err != nil {
				rows.Close()
				return err
			}
			l.targets[jobID] = append(l.targets[jobID], target)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	if len(fallbackDefaults) > 0 {
		rows, err := tx.Query(ctx, `SELECT id,copied_defaults FROM pipeline_jobs
			WHERE user_id=$1 AND id=ANY($2::bigint[])`, userID, fallbackDefaults)
		if err != nil {
			return err
		}
		for rows.Next() {
			var jobID int64
			var raw []byte
			if err := rows.Scan(&jobID, &raw); err != nil {
				rows.Close()
				return err
			}
			l.defaults[jobID] = append([]byte(nil), raw...)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}

	l.choices = make(map[int64]map[int64]routeChoice, len(ids))
	rows, err = tx.Query(ctx, `SELECT c.job_id,c.product_type_id,c.recipe_kind,c.recipe_id,c.make_product
		FROM pipeline_recipe_choices c JOIN pipeline_jobs j ON j.id=c.job_id
		WHERE c.job_id=ANY($1::bigint[]) AND j.user_id=$2
		ORDER BY c.job_id,c.product_type_id`, ids, userID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var jobID, productID int64
		var choice routeChoice
		if err := rows.Scan(&jobID, &productID, &choice.route.Kind, &choice.route.RecipeID, &choice.makeProduct); err != nil {
			rows.Close()
			return err
		}
		choice.route.ProductID = productID
		if l.choices[jobID] == nil {
			l.choices[jobID] = make(map[int64]routeChoice)
		}
		l.choices[jobID][productID] = choice
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	l.overrides = make(map[int64][]Override, len(ids))
	rows, err = tx.Query(ctx, `SELECT o.job_id,o.target_id,o.product_type_id,o.material_efficiency,o.time_efficiency,
		o.max_runs_per_line,o.facility_id,o.decryptor_type_id,o.origin_id,o.science_mode
		FROM pipeline_overrides o
		WHERE o.job_id=ANY($1::bigint[]) AND o.target_id=0
		ORDER BY o.job_id,o.product_type_id`, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var jobID int64
		var o Override
		if err := rows.Scan(&jobID, &o.TargetID, &o.ProductID, &o.MaterialEfficiency, &o.TimeEfficiency,
			&o.MaxRunsPerLine, &o.FacilityID, &o.DecryptorTypeID, &o.OriginID, &o.ScienceMode); err != nil {
			rows.Close()
			return err
		}
		l.overrides[jobID] = append(l.overrides[jobID], o)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	return nil
}

// loadSingleJobPlanSpec is shared by loadJobPlanSpec for callers that only
// have a job ID. It keeps the original per-job query sequence and uses a fresh
// transaction-local session.
func loadSingleJobPlanSpec(ctx context.Context, tx pgx.Tx, userID, jobID int64, mode string,
	resolveSiteFn func(context.Context, pgx.Tx, int64, Route, int64, int64) (Site, error)) (jobPlanSpec, error) {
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
	session := newPlanLoadSession(ctx, tx, userID, resolveSiteFn)
	return session.buildJobPlanSpec(jobID, mode, targets, snapshot, choices, overrideList)
}
