package pipeline

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// blueprintDefaultResolver resolves the copied job snapshot's exact defaults
// and scoped rules without per-node SQL. Classification metadata is either
// supplied by batched route resolution or preloaded once per job.
type blueprintDefaultResolver struct {
	exact               map[string]BlueprintDefault
	rules               map[string]BlueprintDefault
	rawReactionFormulas map[int64]bool
	facilityActivity    map[int64]string
}

func blueprintDefaultResolverFromExact(defaults map[string]BlueprintDefault) blueprintDefaultResolver {
	exact := make(map[string]BlueprintDefault, len(defaults))
	for key, value := range defaults {
		exact[key] = value
	}
	return blueprintDefaultResolver{exact: exact}
}

func resolverHasReactionScopeRules(rules map[string]BlueprintDefault) bool {
	for scope := range rules {
		if info, ok := blueprintDefaultScopeByKey(scope); ok && info.Kind == "reaction" {
			return true
		}
	}
	return false
}

func resolverFacilityIDs(rules map[string]BlueprintDefault) []int64 {
	seen := make(map[int64]bool)
	var ids []int64
	for _, d := range rules {
		if d.FacilityID == nil || *d.FacilityID <= 0 || seen[*d.FacilityID] {
			continue
		}
		seen[*d.FacilityID] = true
		ids = append(ids, *d.FacilityID)
	}
	return ids
}

func newBlueprintDefaultResolver(ctx context.Context, tx pgx.Tx, userID int64, snapshot copiedDefaultsSnapshot) (blueprintDefaultResolver, error) {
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
		pairs, err := DiscoverReactionPairs(ctx, tx)
		if err != nil {
			return blueprintDefaultResolver{}, err
		}
		resolver.rawReactionFormulas = make(map[int64]bool, len(pairs))
		for _, pair := range pairs {
			resolver.rawReactionFormulas[pair.RawFormula] = true
		}
	}
	if ids := resolverFacilityIDs(resolver.rules); len(ids) > 0 && userID > 0 {
		rows, err := tx.Query(ctx, `SELECT id,activity FROM user_industry_facilities
			WHERE user_id=$1 AND id=ANY($2::bigint[])`, userID, ids)
		if err != nil {
			return blueprintDefaultResolver{}, err
		}
		resolver.facilityActivity = make(map[int64]string, len(ids))
		for rows.Next() {
			var id int64
			var activity string
			if err := rows.Scan(&id, &activity); err != nil {
				rows.Close()
				return blueprintDefaultResolver{}, err
			}
			resolver.facilityActivity[id] = activity
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return blueprintDefaultResolver{}, err
		}
	}
	return resolver, nil
}

func exactRouteDefault(defaults map[string]BlueprintDefault, route Route, raw *UnrefinedRecipe) (BlueprintDefault, bool) {
	if raw != nil {
		if d, ok := defaults[defaultKey("reaction", raw.Entry.Pair.RawFormula)]; ok {
			return d, true
		}
	}
	d, ok := defaults[defaultKey(route.Kind, route.RecipeID)]
	return d, ok
}

func effectiveRouteIdentity(route Route, raw *UnrefinedRecipe) (kind string, recipeID, productID int64) {
	if raw != nil {
		return "reaction", raw.Entry.Pair.RawFormula, raw.Entry.Pair.RawProductID
	}
	return route.Kind, route.RecipeID, route.ProductID
}

func isFuelProductType(typeID int64) bool {
	switch typeID {
	case 4312, 4247, 4246, 4051:
		return true
	}
	return false
}

func isComponentProductGroup(groupID int64) bool {
	switch groupID {
	case 334, 913, 873, 2183:
		return true
	}
	return false
}

// scopeKeyForRoute classifies the actual recipe after SDE evidence. Unrefined
// reaction pairs take precedence over the normal reaction product group.
func (r blueprintDefaultResolver) scopeKeyForRoute(route Route, raw *UnrefinedRecipe, productGroupID int64) string {
	if raw != nil {
		return blueprintDefaultScopeUnrefinedReaction
	}
	switch route.Kind {
	case "reaction":
		if r.rawReactionFormulas[route.RecipeID] {
			return blueprintDefaultScopeUnrefinedReaction
		}
		switch productGroupID {
		case 428:
			return blueprintDefaultScopeBasicReaction
		case 429:
			return blueprintDefaultScopeAdvancedReaction
		case 974, 4096:
			return blueprintDefaultScopeGas
		}
		return ""
	case "blueprint":
		if isFuelProductType(route.ProductID) {
			return blueprintDefaultScopeFuel
		}
		if isComponentProductGroup(productGroupID) {
			return blueprintDefaultScopeComponents
		}
		return blueprintDefaultScopeManufacturing
	}
	return ""
}

// sanitizeScopedBlueprintDefault prevents broad rules from inheriting fields
// that the actual recipe cannot use. Exact recipe defaults were already
// validated against that recipe and are never passed through here.
func sanitizeScopedBlueprintDefault(d BlueprintDefault, route Route, raw *UnrefinedRecipe,
	origins map[int64][]InventionOrigin, facilityActivity map[int64]string) BlueprintDefault {
	kind, recipeID, _ := effectiveRouteIdentity(route, raw)
	switch kind {
	case "reaction":
		d.MaterialEfficiency = 0
		d.TimeEfficiency = 0
		d.DecryptorTypeID = nil
		d.OriginID = nil
	case "blueprint":
		candidates := origins[recipeID]
		if len(candidates) == 0 {
			// Blueprint-only invention fields never apply to non-inventable
			// blueprints through a broad rule.
			d.DecryptorTypeID = nil
			d.OriginID = nil
		} else if d.OriginID != nil {
			validOrigin := false
			for _, origin := range candidates {
				if origin.BlueprintID == *d.OriginID {
					validOrigin = true
					break
				}
			}
			if !validOrigin {
				d.OriginID = nil
			}
		}
	default:
		return BlueprintDefault{}
	}
	if d.FacilityID != nil {
		want := "manufacturing"
		if kind == "reaction" {
			want = "reaction"
		}
		if facilityActivity == nil || facilityActivity[*d.FacilityID] != want {
			d.FacilityID = nil
		}
	}
	return d
}

func (r blueprintDefaultResolver) resolve(route Route, raw *UnrefinedRecipe, productGroupID int64,
	origins map[int64][]InventionOrigin) (BlueprintDefault, bool) {
	if d, ok := exactRouteDefault(r.exact, route, raw); ok {
		return d, true
	}
	if scopeKey := r.scopeKeyForRoute(route, raw, productGroupID); scopeKey != "" {
		if d, ok := r.rules[scopeKey]; ok {
			return sanitizeScopedBlueprintDefault(d, route, raw, origins, r.facilityActivity), true
		}
	}
	if d, ok := r.rules[blueprintDefaultScopeAll]; ok {
		return sanitizeScopedBlueprintDefault(d, route, raw, origins, r.facilityActivity), true
	}
	return BlueprintDefault{}, false
}

func inventionOriginMap(records map[int64][]inventionOriginRecord) map[int64][]InventionOrigin {
	out := make(map[int64][]InventionOrigin, len(records))
	for blueprintID, list := range records {
		origins := make([]InventionOrigin, 0, len(list))
		for _, record := range list {
			origins = append(origins, record.InventionOrigin)
		}
		out[blueprintID] = origins
	}
	return out
}

func loadProductTypeGroup(ctx context.Context, tx pgx.Tx, productID int64) (int64, error) {
	if productID <= 0 {
		return 0, nil
	}
	var groupID int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(group_id,0) FROM sde_types WHERE type_id=$1`, productID).Scan(&groupID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return groupID, nil
}

// resolveCopiedDefaultOriginForRoute computes the copied default invention
// origin for one route, including sanitized scoped rules. It is used by
// one-off validation and edit paths rather than the per-job plan snapshot.
func resolveCopiedDefaultOriginForRoute(ctx context.Context, tx pgx.Tx, userID int64,
	snapshot copiedDefaultsSnapshot, route Route, raw *UnrefinedRecipe) (int64, error) {
	if route.Kind != "blueprint" {
		for _, d := range snapshot.Blueprints {
			if d.RecipeKind == route.Kind && d.RecipeID == route.RecipeID && d.OriginID != nil {
				return *d.OriginID, nil
			}
		}
		return 0, nil
	}
	resolver, err := newBlueprintDefaultResolver(ctx, tx, userID, snapshot)
	if err != nil {
		return 0, err
	}
	productGroupID, err := loadProductTypeGroup(ctx, tx, route.ProductID)
	if err != nil {
		return 0, err
	}
	var origins map[int64][]InventionOrigin
	if len(resolver.rules) > 0 {
		records, err := loadPublishedInventionOrigins(ctx, tx, []int64{route.RecipeID})
		if err != nil {
			return 0, err
		}
		origins = inventionOriginMap(records)
	}
	d, ok := resolver.resolve(route, raw, productGroupID, origins)
	if !ok || d.OriginID == nil {
		return 0, nil
	}
	return *d.OriginID, nil
}

func snapshotBlueprintDefaultChanges(snapshot copiedDefaultsSnapshot) []BlueprintDefaultChange {
	out := make([]BlueprintDefaultChange, 0, len(snapshot.Blueprints)+len(snapshot.Rules))
	for i := range snapshot.Blueprints {
		d := snapshot.Blueprints[i]
		out = append(out, BlueprintDefaultChange{Default: d, Token: BlueprintDefaultToken(&d)})
	}
	for _, rule := range normalizeBlueprintDefaultRules(snapshot.Rules) {
		d := normalizeScopedBlueprintDefault(rule.Default)
		out = append(out, BlueprintDefaultChange{
			Scope: rule.Scope, Default: d, Token: BlueprintDefaultToken(&d),
		})
	}
	return out
}
