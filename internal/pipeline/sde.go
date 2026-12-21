package pipeline

import (
	"context"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
)

// Route identifies a user-selected SDE recipe. There is no implicit switching
// between competing formulas or between make and buy.
type Route struct {
	ProductID int64
	Kind      string
	RecipeID  int64
}

// ProductionRecipes resolves observed job blueprint IDs without selecting a
// planner route. Unknown or invalid SDE entries are omitted so the caller can
// report the corresponding jobs as unavailable rather than inventing output.
func ProductionRecipes(ctx context.Context, tx pgx.Tx, blueprintIDs []int64) (map[int64]ProductionRecipe, error) {
	for _, id := range blueprintIDs {
		if id <= 0 {
			return nil, fmt.Errorf("invalid blueprint ID")
		}
	}
	rows, err := tx.Query(ctx, `SELECT blueprint_type_id,product_type_id,product_quantity,is_reaction
		FROM sde_blueprints WHERE blueprint_type_id=ANY($1::bigint[])`, blueprintIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]ProductionRecipe)
	for rows.Next() {
		var recipe ProductionRecipe
		if err := rows.Scan(&recipe.BlueprintID, &recipe.ProductID, &recipe.PerRun, &recipe.Reaction); err != nil {
			return nil, err
		}
		if recipe.BlueprintID > 0 && recipe.ProductID > 0 && recipe.PerRun > 0 {
			if _, exists := out[recipe.BlueprintID]; exists {
				return nil, fmt.Errorf("ambiguous production blueprint %d", recipe.BlueprintID)
			}
			out[recipe.BlueprintID] = recipe
		}
	}
	return out, rows.Err()
}

// DiscoverRoutes lists published blueprint/formula and PI routes for known
// ingredient types. It does not choose one or change a buy decision.
func DiscoverRoutes(ctx context.Context, tx pgx.Tx, productIDs []int64) ([]Route, error) {
	routes, _, err := discoverRoutesWithGroups(ctx, tx, productIDs)
	return routes, err
}

func discoverRoutesWithGroups(ctx context.Context, tx pgx.Tx, productIDs []int64) ([]Route, map[Route]int64, error) {
	for _, id := range productIDs {
		if id <= 0 {
			return nil, nil, fmt.Errorf("invalid product ID")
		}
	}
	rows, err := tx.Query(ctx, `SELECT product_id,kind,recipe_id,product_group_id FROM (
		SELECT b.product_type_id AS product_id,CASE WHEN b.is_reaction THEN 'reaction' ELSE 'blueprint' END AS kind,
			b.blueprint_type_id AS recipe_id,COALESCE(product.group_id,0) AS product_group_id
		FROM sde_blueprints b
		JOIN sde_types bp ON bp.type_id=b.blueprint_type_id AND bp.published=1
		JOIN sde_types product ON product.type_id=b.product_type_id AND product.published=1
		WHERE b.product_type_id=ANY($1::bigint[])
		UNION ALL
		SELECT st.type_id,'planetary',st.schematic_id,0
		FROM sde_schematic_types st
		JOIN sde_types product ON product.type_id=st.type_id AND product.published=1
		WHERE NOT st.is_input AND st.type_id=ANY($1::bigint[])
	) recipes ORDER BY product_id,kind,recipe_id`, productIDs)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []Route
	groups := make(map[Route]int64)
	for rows.Next() {
		var route Route
		var groupID int64
		if err := rows.Scan(&route.ProductID, &route.Kind, &route.RecipeID, &groupID); err != nil {
			return nil, nil, err
		}
		out = append(out, route)
		groups[route] = groupID
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return out, groups, nil
}

// resolvedRecipe is the SDE recipe plus its stored base duration for one
// activity run. Time stays internal so Recipe's existing shape is unchanged.
// ProductGroupID is the stored product type's group for default scoping.
type resolvedRecipe struct {
	Recipe
	BaseSeconds    int64
	ProductGroupID int64
}

// validateRecipeDuration preserves the legacy tolerance for zero blueprint
// durations in partial fixtures, but refuses to treat a selected reaction or
// PI step with no stored duration as free work.
func validateRecipeDuration(kind string, baseSeconds int64, productID, recipeID int64) error {
	if baseSeconds < 0 {
		return fmt.Errorf("invalid stored recipe time for product %d", productID)
	}
	switch kind {
	case "reaction":
		if baseSeconds == 0 {
			return fmt.Errorf("reaction recipe %d for product %d has no stored duration", recipeID, productID)
		}
	case "planetary":
		if baseSeconds == 0 {
			return fmt.Errorf("planetary recipe %d for product %d has no stored cycle time", recipeID, productID)
		}
	}
	return nil
}

// resolveRoutesDetailed resolves exact route tuples in bulk. Unlike the
// single-route-per-product ResolveRoutes helper, it also supports multiple
// target rows for the same product with different selected recipes.
func resolveRoutesDetailed(ctx context.Context, tx pgx.Tx, routes []Route) (map[Route]resolvedRecipe, error) {
	seen := make(map[Route]bool, len(routes))
	var blueprints, schematics []int64
	blueSeen := map[int64]bool{}
	schematicProduct := map[int64]int64{}
	uniqueRoutes := make([]Route, 0, len(routes))
	for _, r := range routes {
		if r.ProductID <= 0 || r.RecipeID <= 0 || (r.Kind != "blueprint" && r.Kind != "reaction" && r.Kind != "planetary") {
			return nil, fmt.Errorf("invalid route")
		}
		if seen[r] {
			continue // Duplicate identical target routes are the same selection.
		}
		seen[r] = true
		if r.Kind == "planetary" {
			if productID, ok := schematicProduct[r.RecipeID]; ok {
				if productID != r.ProductID {
					return nil, fmt.Errorf("multiple selected outputs of schematic %d are not yet supported", r.RecipeID)
				}
			} else {
				schematicProduct[r.RecipeID] = r.ProductID
				schematics = append(schematics, r.RecipeID)
			}
		} else if !blueSeen[r.RecipeID] {
			blueSeen[r.RecipeID] = true
			blueprints = append(blueprints, r.RecipeID)
		}
		uniqueRoutes = append(uniqueRoutes, r)
	}
	routes = uniqueRoutes
	resolved := make(map[Route]*resolvedRecipe, len(routes))
	if len(routes) == 0 {
		return map[Route]resolvedRecipe{}, nil
	}
	if len(blueprints) > 0 {
		// Prefer the established manufacturing/reaction duration, falling
		// back to the activity row when an older or partial fixture only
		// stored the activity table time.
		rows, err := tx.Query(ctx, `SELECT b.blueprint_type_id,b.product_type_id,b.product_quantity,b.is_reaction,
			COALESCE(NULLIF(b.manufacturing_time_seconds,0),
				(SELECT a.time FROM sde_blueprint_activities a
				 WHERE a.blueprint_type_id=b.blueprint_type_id
				   AND a.activity=CASE WHEN b.is_reaction THEN 'reaction' ELSE 'manufacturing' END),0),
			COALESCE(product.group_id,0)
			FROM sde_blueprints b
			JOIN sde_types t ON t.type_id=b.blueprint_type_id AND t.published=1
			JOIN sde_types product ON product.type_id=b.product_type_id AND product.published=1
			WHERE b.blueprint_type_id=ANY($1::bigint[])`, blueprints)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, product, output, baseSeconds, productGroupID int64
			var reaction bool
			if err := rows.Scan(&id, &product, &output, &reaction, &baseSeconds, &productGroupID); err != nil {
				rows.Close()
				return nil, err
			}
			kind := "blueprint"
			if reaction {
				kind = "reaction"
			}
			route := Route{ProductID: product, Kind: kind, RecipeID: id}
			if seen[route] && output > 0 {
				if err := validateRecipeDuration(kind, baseSeconds, product, id); err != nil {
					rows.Close()
					return nil, err
				}
				resolved[route] = &resolvedRecipe{
					Recipe:         Recipe{ProductID: product, Output: output},
					BaseSeconds:    baseSeconds,
					ProductGroupID: productGroupID,
				}
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	if len(schematics) > 0 {
		rows, err := tx.Query(ctx, `SELECT st.schematic_id,st.type_id,st.quantity,COALESCE(s.cycle_time,0)
			FROM sde_schematic_types st
			JOIN sde_types product ON product.type_id=st.type_id AND product.published=1
			LEFT JOIN sde_schematics s ON s.schematic_id=st.schematic_id
			WHERE st.schematic_id=ANY($1::bigint[]) AND NOT st.is_input`, schematics)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, product, output, baseSeconds int64
			if err := rows.Scan(&id, &product, &output, &baseSeconds); err != nil {
				rows.Close()
				return nil, err
			}
			route := Route{ProductID: product, Kind: "planetary", RecipeID: id}
			if seen[route] && output > 0 {
				if err := validateRecipeDuration("planetary", baseSeconds, product, id); err != nil {
					rows.Close()
					return nil, err
				}
				resolved[route] = &resolvedRecipe{
					Recipe:      Recipe{ProductID: product, Output: output},
					BaseSeconds: baseSeconds,
				}
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	for _, route := range routes {
		if resolved[route] == nil {
			return nil, fmt.Errorf("selected recipe for product %d is unavailable or mismatched", route.ProductID)
		}
	}
	byBlueprint := make(map[int64][]Route)
	bySchematic := make(map[int64][]Route)
	for _, route := range routes {
		if route.Kind == "planetary" {
			bySchematic[route.RecipeID] = append(bySchematic[route.RecipeID], route)
		} else {
			byBlueprint[route.RecipeID] = append(byBlueprint[route.RecipeID], route)
		}
	}
	if len(blueprints) > 0 {
		rows, err := tx.Query(ctx, `SELECT blueprint_type_id,material_type_id,quantity FROM sde_blueprint_materials
			WHERE blueprint_type_id=ANY($1::bigint[]) ORDER BY blueprint_type_id,material_type_id`, blueprints)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, material, quantity int64
			if err := rows.Scan(&id, &material, &quantity); err != nil {
				rows.Close()
				return nil, err
			}
			for _, route := range byBlueprint[id] {
				resolved[route].Inputs = append(resolved[route].Inputs, Ingredient{TypeID: material, Quantity: quantity})
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	if len(schematics) > 0 {
		rows, err := tx.Query(ctx, `SELECT schematic_id,type_id,quantity FROM sde_schematic_types
			WHERE schematic_id=ANY($1::bigint[]) AND is_input ORDER BY schematic_id,type_id`, schematics)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, material, quantity int64
			if err := rows.Scan(&id, &material, &quantity); err != nil {
				rows.Close()
				return nil, err
			}
			for _, route := range bySchematic[id] {
				resolved[route].Inputs = append(resolved[route].Inputs, Ingredient{TypeID: material, Quantity: quantity})
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	out := make(map[Route]resolvedRecipe, len(resolved))
	for _, route := range routes {
		recipe := resolved[route]
		if len(recipe.Inputs) == 0 {
			return nil, fmt.Errorf("selected recipe for product %d has no stored inputs", recipe.ProductID)
		}
		out[route] = *recipe
	}
	return out, nil
}

// ResolveRoutes reads selected recipes in bulk from a caller-owned consistent
// read transaction. A route must match its product and activity; unpublished
// blueprint/formula types cannot be selected. No snapshot, price or ESI call
// occurs here.
func ResolveRoutes(ctx context.Context, tx pgx.Tx, routes []Route) ([]Recipe, error) {
	selected := make(map[int64]Route, len(routes))
	schematicSeen := map[int64]bool{}
	for _, r := range routes {
		if r.ProductID <= 0 || r.RecipeID <= 0 || (r.Kind != "blueprint" && r.Kind != "reaction" && r.Kind != "planetary") {
			return nil, fmt.Errorf("invalid route")
		}
		if _, ok := selected[r.ProductID]; ok {
			return nil, fmt.Errorf("multiple routes for product %d", r.ProductID)
		}
		selected[r.ProductID] = r
		if r.Kind == "planetary" {
			if schematicSeen[r.RecipeID] {
				return nil, fmt.Errorf("multiple selected outputs of schematic %d are not yet supported", r.RecipeID)
			}
			schematicSeen[r.RecipeID] = true
		}
	}
	resolved, err := resolveRoutesDetailed(ctx, tx, routes)
	if err != nil {
		return nil, err
	}
	out := make([]Recipe, 0, len(routes))
	for _, route := range routes {
		out = append(out, resolved[route].Recipe)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProductID < out[j].ProductID })
	return out, nil
}
