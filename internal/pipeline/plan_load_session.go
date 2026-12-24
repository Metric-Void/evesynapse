package pipeline

import (
	"context"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
)

// planLoadSession holds transaction-local caches for loading one or more job
// plan specifications from a single read snapshot. It shares immutable SDE
// reference data and account-global settings across jobs; it never caches job
// choices, overrides or copied defaults across different jobs. Callers create
// one session per ProjectQueuePage render (or one per loadJobPlanSpec wrapper
// call) and must not retain it beyond the owning transaction.
type planLoadSession struct {
	ctx           context.Context
	tx            pgx.Tx
	userID        int64
	resolveSiteFn func(context.Context, pgx.Tx, int64, Route, int64, int64) (Site, error)

	reactionsLoaded bool
	reactions       reactionSettings
	reactionsErr    error

	reactionPairsLoaded bool
	reactionRawFormulas map[int64]bool
	reactionPairsErr    error

	facilityActivityLoaded map[int64]bool
	facilityActivity       map[int64]string

	catalogLoaded bool
	catalog       reactionCatalogIndex
	catalogErr    error

	resolvedRecipes   map[Route]resolvedRecipe
	discoveredRoutes  map[int64]discoveredProductRoutes
	rawReactionLoaded map[int64]bool
	rawReactionRows   map[int64]rawReactionFormula

	origins                   map[int64][]inventionOriginRecord
	originsLoaded             map[int64]bool
	blueprintDetails          map[int64]inventionBlueprintDetail
	blueprintDetailsLoaded    map[int64]bool
	activities                map[int64]map[string]int64
	activitiesLoaded          map[int64]bool
	inventionMaterials        map[int64][]Ingredient
	inventionMaterialsInvalid map[int64]bool
	inventionMaterialsLoaded  map[int64]bool
	decryptors                map[int64]Decryptor
	decryptorsLoaded          map[int64]bool

	sites map[planSiteCacheKey]Site
}

type planSiteCacheKey struct {
	route                Route
	explicitID, copiedID int64
}

type discoveredProductRoutes struct {
	routes []Route
	groups map[Route]int64
}

func newPlanLoadSession(ctx context.Context, tx pgx.Tx, userID int64,
	resolveSiteFn func(context.Context, pgx.Tx, int64, Route, int64, int64) (Site, error)) *planLoadSession {
	return &planLoadSession{
		ctx: ctx, tx: tx, userID: userID, resolveSiteFn: resolveSiteFn,
		reactionRawFormulas:       make(map[int64]bool),
		facilityActivityLoaded:    make(map[int64]bool),
		facilityActivity:          make(map[int64]string),
		resolvedRecipes:           make(map[Route]resolvedRecipe),
		discoveredRoutes:          make(map[int64]discoveredProductRoutes),
		rawReactionLoaded:         make(map[int64]bool),
		rawReactionRows:           make(map[int64]rawReactionFormula),
		origins:                   make(map[int64][]inventionOriginRecord),
		originsLoaded:             make(map[int64]bool),
		blueprintDetails:          make(map[int64]inventionBlueprintDetail),
		blueprintDetailsLoaded:    make(map[int64]bool),
		activities:                make(map[int64]map[string]int64),
		activitiesLoaded:          make(map[int64]bool),
		inventionMaterials:        make(map[int64][]Ingredient),
		inventionMaterialsInvalid: make(map[int64]bool),
		inventionMaterialsLoaded:  make(map[int64]bool),
		decryptors:                make(map[int64]Decryptor),
		decryptorsLoaded:          make(map[int64]bool),
		sites:                     make(map[planSiteCacheKey]Site),
	}
}

func (s *planLoadSession) reactionSettingsForJob() (reactionSettings, error) {
	if s.reactionsLoaded {
		return s.reactions, s.reactionsErr
	}
	s.reactionsLoaded = true
	s.reactions, s.reactionsErr = loadReactionSettings(s.ctx, s.tx, s.userID)
	return s.reactions, s.reactionsErr
}

func (s *planLoadSession) reactionPairRawFormulas() (map[int64]bool, error) {
	if s.reactionPairsLoaded {
		return s.reactionRawFormulas, s.reactionPairsErr
	}
	s.reactionPairsLoaded = true
	pairs, err := DiscoverReactionPairs(s.ctx, s.tx)
	if err != nil {
		s.reactionPairsErr = err
		return nil, err
	}
	raw := make(map[int64]bool, len(pairs))
	for _, pair := range pairs {
		raw[pair.RawFormula] = true
	}
	s.reactionRawFormulas = raw
	return raw, nil
}

func (s *planLoadSession) facilityActivityFor(ids []int64) (map[int64]string, error) {
	var missing []int64
	for _, id := range ids {
		if id > 0 && !s.facilityActivityLoaded[id] {
			s.facilityActivityLoaded[id] = true
			missing = append(missing, id)
		}
	}
	// Mark as loaded only after the query succeeds so a later job retries a
	// transient failure instead of silently treating facilities as absent.
	if len(missing) > 0 {
		rows, err := s.tx.Query(s.ctx, `SELECT id,activity FROM user_industry_facilities
			WHERE user_id=$1 AND id=ANY($2::bigint[])`, s.userID, missing)
		if err != nil {
			for _, id := range missing {
				delete(s.facilityActivityLoaded, id)
			}
			return nil, err
		}
		for rows.Next() {
			var id int64
			var activity string
			if err := rows.Scan(&id, &activity); err != nil {
				rows.Close()
				for _, id := range missing {
					delete(s.facilityActivityLoaded, id)
				}
				return nil, err
			}
			s.facilityActivity[id] = activity
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			for _, id := range missing {
				delete(s.facilityActivityLoaded, id)
			}
			return nil, err
		}
	}
	out := make(map[int64]string, len(ids))
	for _, id := range ids {
		if activity, ok := s.facilityActivity[id]; ok {
			out[id] = activity
		}
	}
	return out, nil
}

// newBlueprintDefaultResolver mirrors newBlueprintDefaultResolver while
// sharing its SDE reaction-pair and saved-facility activity reads.
func (s *planLoadSession) newBlueprintDefaultResolver(snapshot copiedDefaultsSnapshot) (blueprintDefaultResolver, error) {
	resolver := blueprintDefaultResolver{
		exact: make(map[string]BlueprintDefault, len(snapshot.Blueprints)),
		rules: make(map[string]BlueprintDefault, len(snapshot.Rules)),
	}
	for _, d := range snapshot.Blueprints {
		resolver.exact[defaultKey(d.RecipeKind, d.RecipeID)] = d
	}
	for _, rule := range normalizeBlueprintDefaultRules(snapshot.Rules) {
		resolver.rules[rule.Scope] = normalizeScopedBlueprintDefault(rule.Default)
	}
	if resolverHasReactionScopeRules(resolver.rules) {
		raw, err := s.reactionPairRawFormulas()
		if err != nil {
			return blueprintDefaultResolver{}, err
		}
		resolver.rawReactionFormulas = raw
	}
	if ids := resolverFacilityIDs(resolver.rules); len(ids) > 0 && s.userID > 0 {
		activity, err := s.facilityActivityFor(ids)
		if err != nil {
			return blueprintDefaultResolver{}, err
		}
		resolver.facilityActivity = activity
	}
	return resolver, nil
}

func (s *planLoadSession) reactionCatalogIndex() (reactionCatalogIndex, error) {
	if s.catalogLoaded {
		return s.catalog, s.catalogErr
	}
	s.catalogLoaded = true
	s.catalog, s.catalogErr = loadReactionCatalogIndex(s.ctx, s.tx)
	return s.catalog, s.catalogErr
}

func cloneResolvedRecipe(recipe resolvedRecipe) resolvedRecipe {
	recipe.Recipe.Inputs = append([]Ingredient(nil), recipe.Recipe.Inputs...)
	return recipe
}

func (s *planLoadSession) resolvedRoutesFor(routes []Route) (map[Route]resolvedRecipe, error) {
	seen := make(map[Route]bool, len(routes))
	blueSeen := map[int64]bool{}
	schematicProduct := map[int64]int64{}
	uniqueRoutes := make([]Route, 0, len(routes))
	for _, r := range routes {
		if r.ProductID <= 0 || r.RecipeID <= 0 || (r.Kind != "blueprint" && r.Kind != "reaction" && r.Kind != "planetary") {
			return nil, fmt.Errorf("invalid route")
		}
		if seen[r] {
			continue
		}
		seen[r] = true
		if r.Kind == "planetary" {
			if productID, ok := schematicProduct[r.RecipeID]; ok {
				if productID != r.ProductID {
					return nil, fmt.Errorf("multiple selected outputs of schematic %d are not yet supported", r.RecipeID)
				}
			} else {
				schematicProduct[r.RecipeID] = r.ProductID
			}
		} else if !blueSeen[r.RecipeID] {
			blueSeen[r.RecipeID] = true
		}
		uniqueRoutes = append(uniqueRoutes, r)
	}
	out := make(map[Route]resolvedRecipe, len(uniqueRoutes))
	var missing []Route
	for _, route := range uniqueRoutes {
		if recipe, ok := s.resolvedRecipes[route]; ok {
			out[route] = cloneResolvedRecipe(recipe)
			continue
		}
		missing = append(missing, route)
	}
	if len(missing) > 0 {
		resolved, err := resolveRoutesDetailed(s.ctx, s.tx, missing)
		if err != nil {
			return nil, err
		}
		for route, recipe := range resolved {
			s.resolvedRecipes[route] = cloneResolvedRecipe(recipe)
			out[route] = recipe
		}
	}
	for _, route := range uniqueRoutes {
		recipe, ok := out[route]
		if !ok || len(recipe.Inputs) == 0 {
			return nil, fmt.Errorf("selected recipe for product %d is unavailable or mismatched", route.ProductID)
		}
	}
	return out, nil
}

func (s *planLoadSession) discoveredRoutesFor(productIDs []int64) ([]Route, map[Route]int64, error) {
	for _, id := range productIDs {
		if id <= 0 {
			return nil, nil, fmt.Errorf("invalid product ID")
		}
	}
	seen := make(map[int64]bool, len(productIDs))
	ids := make([]int64, 0, len(productIDs))
	for _, id := range productIDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var missing []int64
	for _, id := range ids {
		if _, ok := s.discoveredRoutes[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		routes, groups, err := discoverRoutesWithGroups(s.ctx, s.tx, missing)
		if err != nil {
			return nil, nil, err
		}
		for _, id := range missing {
			s.discoveredRoutes[id] = discoveredProductRoutes{}
		}
		for _, route := range routes {
			entry := s.discoveredRoutes[route.ProductID]
			entry.routes = append(entry.routes, route)
			if entry.groups == nil {
				entry.groups = make(map[Route]int64)
			}
			entry.groups[route] = groups[route]
			s.discoveredRoutes[route.ProductID] = entry
		}
	}
	var out []Route
	routeGroups := make(map[Route]int64)
	for _, id := range ids {
		entry := s.discoveredRoutes[id]
		out = append(out, entry.routes...)
		for route, group := range entry.groups {
			routeGroups[route] = group
		}
	}
	return out, routeGroups, nil
}

func (s *planLoadSession) rawReactionFormulasFor(formulaIDs []int64) (map[int64]rawReactionFormula, error) {
	out := make(map[int64]rawReactionFormula, len(formulaIDs))
	if len(formulaIDs) == 0 {
		return out, nil
	}
	ids := append([]int64(nil), formulaIDs...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	unique := ids[:0]
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("invalid raw reaction formula ID")
		}
		if len(unique) == 0 || unique[len(unique)-1] != id {
			unique = append(unique, id)
		}
	}
	var missing []int64
	for _, id := range unique {
		if !s.rawReactionLoaded[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		rows, err := resolveRawReactionFormulas(s.ctx, s.tx, missing)
		if err != nil {
			return nil, err
		}
		for _, id := range missing {
			s.rawReactionLoaded[id] = true
		}
		for id, record := range rows {
			s.rawReactionRows[id] = record
		}
	}
	for _, id := range unique {
		if record, ok := s.rawReactionRows[id]; ok {
			out[id] = record
		}
	}
	return out, nil
}

func (s *planLoadSession) publishedInventionOriginsFor(blueprintIDs []int64) (map[int64][]inventionOriginRecord, error) {
	ids := uniquePositiveIDs(blueprintIDs)
	out := make(map[int64][]inventionOriginRecord)
	if len(ids) == 0 {
		return out, nil
	}
	var missing []int64
	for _, id := range ids {
		if !s.originsLoaded[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		records, err := loadPublishedInventionOrigins(s.ctx, s.tx, missing)
		if err != nil {
			return nil, err
		}
		for _, id := range missing {
			s.originsLoaded[id] = true
		}
		for destinationID, list := range records {
			s.origins[destinationID] = append([]inventionOriginRecord(nil), list...)
		}
	}
	for _, id := range ids {
		if list := s.origins[id]; len(list) > 0 {
			out[id] = append([]inventionOriginRecord(nil), list...)
		}
	}
	return out, nil
}

func (s *planLoadSession) inventionBlueprintDetailsFor(originIDs []int64) (map[int64]inventionBlueprintDetail, error) {
	ids := uniquePositiveIDs(originIDs)
	out := make(map[int64]inventionBlueprintDetail)
	if len(ids) == 0 {
		return out, nil
	}
	var missing []int64
	for _, id := range ids {
		if !s.blueprintDetailsLoaded[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		details, err := loadInventionBlueprintDetails(s.ctx, s.tx, missing)
		if err != nil {
			return nil, err
		}
		for _, id := range missing {
			s.blueprintDetailsLoaded[id] = true
		}
		for id, detail := range details {
			s.blueprintDetails[id] = detail
		}
	}
	for _, id := range ids {
		if detail, ok := s.blueprintDetails[id]; ok {
			out[id] = detail
		}
	}
	return out, nil
}

func (s *planLoadSession) inventionActivitiesFor(originIDs []int64) (map[int64]map[string]int64, error) {
	ids := uniquePositiveIDs(originIDs)
	out := make(map[int64]map[string]int64)
	if len(ids) == 0 {
		return out, nil
	}
	var missing []int64
	for _, id := range ids {
		if !s.activitiesLoaded[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		activities, err := loadInventionActivities(s.ctx, s.tx, missing)
		if err != nil {
			return nil, err
		}
		for _, id := range missing {
			s.activitiesLoaded[id] = true
		}
		for id, activity := range activities {
			copied := make(map[string]int64, len(activity))
			for key, seconds := range activity {
				copied[key] = seconds
			}
			s.activities[id] = copied
		}
	}
	for _, id := range ids {
		if activity := s.activities[id]; len(activity) > 0 {
			copied := make(map[string]int64, len(activity))
			for key, seconds := range activity {
				copied[key] = seconds
			}
			out[id] = copied
		}
	}
	return out, nil
}

func (s *planLoadSession) inventionMaterialsFor(originIDs []int64) (map[int64][]Ingredient, map[int64]bool, error) {
	ids := uniquePositiveIDs(originIDs)
	out := make(map[int64][]Ingredient)
	invalid := make(map[int64]bool)
	if len(ids) == 0 {
		return out, invalid, nil
	}
	var missing []int64
	for _, id := range ids {
		if !s.inventionMaterialsLoaded[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		materials, invalidMaterials, err := loadInventionMaterialBatch(s.ctx, s.tx, missing)
		if err != nil {
			return nil, nil, err
		}
		for _, id := range missing {
			s.inventionMaterialsLoaded[id] = true
		}
		for id, list := range materials {
			s.inventionMaterials[id] = append([]Ingredient(nil), list...)
		}
		for id, isInvalid := range invalidMaterials {
			if isInvalid {
				s.inventionMaterialsInvalid[id] = true
			}
		}
	}
	for _, id := range ids {
		if list := s.inventionMaterials[id]; len(list) > 0 {
			out[id] = append([]Ingredient(nil), list...)
		}
		if s.inventionMaterialsInvalid[id] {
			invalid[id] = true
		}
	}
	return out, invalid, nil
}

func (s *planLoadSession) inventionDecryptorsFor(decryptorIDs []int64) (map[int64]Decryptor, error) {
	ids := uniquePositiveIDs(decryptorIDs)
	out := make(map[int64]Decryptor)
	if len(ids) == 0 {
		return out, nil
	}
	var missing []int64
	for _, id := range ids {
		if !s.decryptorsLoaded[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		decryptors, err := loadInventionDecryptors(s.ctx, s.tx, missing)
		if err != nil {
			return nil, err
		}
		for _, id := range missing {
			s.decryptorsLoaded[id] = true
		}
		for id, decryptor := range decryptors {
			s.decryptors[id] = decryptor
		}
	}
	for _, id := range ids {
		if decryptor, ok := s.decryptors[id]; ok {
			out[id] = decryptor
		}
	}
	return out, nil
}

// scienceReferenceFactsFor mirrors loadScienceReferenceFacts while reusing the
// session's immutable SDE caches across jobs and across the plan-spec and
// science phases of the selected job.
func (s *planLoadSession) scienceReferenceFactsFor(layout *Layout) (*scienceReferenceFacts, error) {
	if layout == nil {
		return nil, fmt.Errorf("invalid plan layout")
	}
	facts := &scienceReferenceFacts{
		originsByBlueprint: make(map[int64][]inventionOriginRecord),
		decryptors:         make(map[int64]Decryptor),
		destinations:       make(map[int64]bool),
		decryptorIDs:       make(map[int64]bool),
	}
	blueprintSteps, destinationIDs := scienceBlueprintSteps(layout)
	if len(blueprintSteps) == 0 {
		return facts, nil
	}
	for _, step := range blueprintSteps {
		facts.destinations[step.RecipeID] = true
	}

	originsByBlueprint, err := s.publishedInventionOriginsFor(destinationIDs)
	if err != nil {
		return nil, err
	}
	originIDs := make([]int64, 0)
	for _, origins := range originsByBlueprint {
		for _, origin := range origins {
			originIDs = append(originIDs, origin.BlueprintID)
		}
	}
	details, err := s.inventionBlueprintDetailsFor(originIDs)
	if err != nil {
		return nil, err
	}
	activities, err := s.inventionActivitiesFor(originIDs)
	if err != nil {
		return nil, err
	}
	materialsByOrigin, invalidMaterials, err := s.inventionMaterialsFor(originIDs)
	if err != nil {
		return nil, err
	}
	decryptorIDs := make([]int64, 0, len(blueprintSteps))
	for _, step := range blueprintSteps {
		if step.DecryptorID > 0 {
			decryptorIDs = append(decryptorIDs, step.DecryptorID)
			facts.decryptorIDs[step.DecryptorID] = true
		}
	}
	decryptors, err := s.inventionDecryptorsFor(decryptorIDs)
	if err != nil {
		return nil, err
	}

	for blueprintID, origins := range originsByBlueprint {
		for i := range origins {
			record := &origins[i]
			if detail, ok := details[record.BlueprintID]; ok {
				record.HasBlueprint = true
				record.IsReaction = detail.IsReaction
				record.MaxProductionLimit = detail.MaxProductionLimit
				record.CopyingTimeSeconds = detail.CopyingSeconds
				record.BlueprintInventionSeconds = detail.InventionSeconds
			}
			if activity, ok := activities[record.BlueprintID]; ok {
				if seconds, ok := activity["invention"]; ok {
					record.HasInventionActivity = true
					record.InventionActivitySeconds = seconds
				}
				if seconds, ok := activity["copying"]; ok {
					record.HasCopyingActivity = true
					record.CopyingActivitySeconds = seconds
				}
			}
			record.Materials = materialsByOrigin[record.BlueprintID]
			record.MaterialsInvalid = invalidMaterials[record.BlueprintID]
		}
		originsByBlueprint[blueprintID] = origins
	}
	facts.originsByBlueprint = originsByBlueprint
	facts.decryptors = decryptors
	return facts, nil
}

func (s *planLoadSession) lookupPlanSite(route Route, explicitID, copiedID int64) (Site, error) {
	key := planSiteCacheKey{route: route, explicitID: explicitID, copiedID: copiedID}
	if site, ok := s.sites[key]; ok {
		return site, nil
	}
	var site Site
	var err error
	if s.resolveSiteFn != nil {
		site, err = s.resolveSiteFn(s.ctx, s.tx, s.userID, route, explicitID, copiedID)
	} else {
		site = Site{Material: 1, Time: 1, Cost: 1}
	}
	if err != nil {
		return Site{}, err
	}
	s.sites[key] = site
	return site, nil
}
