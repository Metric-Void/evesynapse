package pipeline

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"
)

// reactionSettings are the account-global unrefined-reaction preferences read
// from the same transaction as a job layout. Every job, including legacy jobs
// whose copied_defaults JSON still contains historical reaction keys, uses
// these current account settings.
type reactionSettings struct {
	routes     map[int64]ReactionChoice
	scrapYield float64
}

func loadReactionSettings(ctx context.Context, tx pgx.Tx, userID int64) (reactionSettings, error) {
	choices, err := loadReactionChoices(ctx, tx, userID)
	if err != nil {
		return reactionSettings{}, err
	}
	settings, err := loadReprocessingSettings(ctx, tx, userID)
	if err != nil {
		return reactionSettings{}, err
	}
	out := reactionSettings{
		routes:     make(map[int64]ReactionChoice, len(choices)),
		scrapYield: settings.ScrapYield,
	}
	for _, choice := range choices {
		out.routes[choice.ProductID] = choice
	}
	return out, nil
}

type reactionCatalogIndex map[int64][]ReactionCatalogEntry

func indexReactionCatalog(entries []ReactionCatalogEntry) reactionCatalogIndex {
	index := make(reactionCatalogIndex)
	for _, entry := range entries {
		index[entry.Pair.ProductID] = append(index[entry.Pair.ProductID], entry)
	}
	return index
}

func loadReactionCatalogIndex(ctx context.Context, tx pgx.Tx) (reactionCatalogIndex, error) {
	entries, err := ReactionCatalog(ctx, tx)
	if err != nil {
		return nil, err
	}
	return indexReactionCatalog(entries), nil
}

func rawRouteChoice(route Route, settings reactionSettings) (ReactionChoice, bool) {
	if route.Kind != "reaction" || len(settings.routes) == 0 {
		return ReactionChoice{}, false
	}
	choice, ok := settings.routes[route.ProductID]
	if !ok || !choice.UseRaw {
		return ReactionChoice{}, false
	}
	return choice, true
}

func validScrapYield(yield float64) bool {
	return !math.IsNaN(yield) && !math.IsInf(yield, 0) && yield > 0 && yield <= 1
}

// selectUnrefinedReaction revalidates the account-global raw preference
// against the authentic published pair catalog. A stale formula, duplicate
// pair or zero yield is an explicit diagnostic; it never falls back to the
// normal formula or to a different pair.
func selectUnrefinedReaction(route Route, detail resolvedRecipe, choice ReactionChoice,
	index reactionCatalogIndex, settings reactionSettings) (ReactionCatalogEntry, error) {
	entries := index[route.ProductID]
	if len(entries) == 0 {
		return ReactionCatalogEntry{}, fmt.Errorf("selected unrefined reaction route for product %d is stale: reaction pair unavailable", route.ProductID)
	}
	if len(entries) > 1 {
		return ReactionCatalogEntry{}, fmt.Errorf("selected unrefined reaction route for product %d is ambiguous: multiple reaction pairs", route.ProductID)
	}
	entry := entries[0]
	pair := entry.Pair
	if choice.NormalFormula != pair.NormalFormula || choice.RawFormula != pair.RawFormula ||
		route.RecipeID != pair.NormalFormula || detail.Recipe.ProductID != pair.ProductID ||
		detail.Recipe.Output != pair.NormalOutput {
		return ReactionCatalogEntry{}, fmt.Errorf("selected unrefined reaction formula for product %d is stale", route.ProductID)
	}
	if !validScrapYield(settings.scrapYield) {
		return ReactionCatalogEntry{}, fmt.Errorf("selected unrefined reaction route for product %d has invalid or zero scrap yield", route.ProductID)
	}
	return entry, nil
}

type rawReactionFormula struct {
	ProductID   int64
	Output      int64
	BaseSeconds int64
}

// resolveRawReactionFormulas reads raw reaction formula outputs and durations
// in one batch. The caller validates each selected pair against these rows.
func resolveRawReactionFormulas(ctx context.Context, tx pgx.Tx, formulaIDs []int64) (map[int64]rawReactionFormula, error) {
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
	rows, err := tx.Query(ctx, `SELECT b.blueprint_type_id,b.product_type_id,b.product_quantity,
		COALESCE(NULLIF(b.manufacturing_time_seconds,0),
			(SELECT a.time FROM sde_blueprint_activities a
			 WHERE a.blueprint_type_id=b.blueprint_type_id AND a.activity='reaction'),0)
		FROM sde_blueprints b
		JOIN sde_types t ON t.type_id=b.blueprint_type_id AND t.published=1
		JOIN sde_types product ON product.type_id=b.product_type_id AND product.published=1
		WHERE b.blueprint_type_id=ANY($1::bigint[]) AND b.is_reaction`, unique)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var record rawReactionFormula
		if err := rows.Scan(&id, &record.ProductID, &record.Output, &record.BaseSeconds); err != nil {
			return nil, err
		}
		out[id] = record
	}
	return out, rows.Err()
}

func validateRawReactionFormula(entry ReactionCatalogEntry, record rawReactionFormula, ok bool) error {
	pair := entry.Pair
	if !ok {
		return fmt.Errorf("selected unrefined reaction formula %d for product %d is unavailable", pair.RawFormula, pair.ProductID)
	}
	if record.ProductID != pair.RawProductID || record.Output != pair.RawOutput {
		return fmt.Errorf("selected unrefined reaction formula %d for product %d is stale", pair.RawFormula, pair.ProductID)
	}
	return validateRecipeDuration("reaction", record.BaseSeconds, pair.RawProductID, pair.RawFormula)
}

// planRouteDefault applies the copied blueprint settings for the actual route.
// An unrefined route uses the raw formula's copied default when present and
// otherwise inherits the normal formula's copied settings.
func planRouteDefault(defaults map[string]BlueprintDefault, route Route, raw *UnrefinedRecipe) (BlueprintDefault, bool) {
	if raw != nil {
		if d, ok := defaults[defaultKey("reaction", raw.Entry.Pair.RawFormula)]; ok {
			return d, true
		}
	}
	d, ok := defaults[defaultKey(route.Kind, route.RecipeID)]
	return d, ok
}

// planRouteSiteRoute resolves facility eligibility and factors for the actual
// recipe being run. An unrefined route runs its raw formula producing the raw
// intermediate, not the logical normal formula.
func planRouteSiteRoute(route Route, raw *UnrefinedRecipe) Route {
	if raw == nil {
		return route
	}
	return Route{
		ProductID: raw.Entry.Pair.RawProductID,
		Kind:      "reaction",
		RecipeID:  raw.Entry.Pair.RawFormula,
	}
}
