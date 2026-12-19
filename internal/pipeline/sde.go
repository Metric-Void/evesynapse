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
	for _, id := range productIDs {
		if id <= 0 {
			return nil, fmt.Errorf("invalid product ID")
		}
	}
	rows, err := tx.Query(ctx, `SELECT product_id,kind,recipe_id FROM (
		SELECT b.product_type_id AS product_id,CASE WHEN b.is_reaction THEN 'reaction' ELSE 'blueprint' END AS kind,b.blueprint_type_id AS recipe_id
		FROM sde_blueprints b
		JOIN sde_types bp ON bp.type_id=b.blueprint_type_id AND bp.published=1
		JOIN sde_types product ON product.type_id=b.product_type_id AND product.published=1
		WHERE b.product_type_id=ANY($1::bigint[])
		UNION ALL
		SELECT st.type_id,'planetary',st.schematic_id FROM sde_schematic_types st
		JOIN sde_types product ON product.type_id=st.type_id AND product.published=1
		WHERE NOT st.is_input AND st.type_id=ANY($1::bigint[])
	) recipes ORDER BY product_id,kind,recipe_id`, productIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Route
	for rows.Next() {
		var route Route
		if err := rows.Scan(&route.ProductID, &route.Kind, &route.RecipeID); err != nil {
			return nil, err
		}
		out = append(out, route)
	}
	return out, rows.Err()
}

// ResolveRoutes reads selected recipes in bulk from a caller-owned consistent
// read transaction. A route must match its product and activity; unpublished
// blueprint/formula types cannot be selected. No snapshot, price or ESI call
// occurs here.
func ResolveRoutes(ctx context.Context, tx pgx.Tx, routes []Route) ([]Recipe, error) {
	selected := make(map[int64]Route, len(routes))
	var blueprints, schematics []int64
	blueSeen, schematicSeen := map[int64]bool{}, map[int64]bool{}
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
			schematics = append(schematics, r.RecipeID)
		} else if !blueSeen[r.RecipeID] {
			blueSeen[r.RecipeID] = true
			blueprints = append(blueprints, r.RecipeID)
		}
	}
	resolved := make(map[int64]*Recipe, len(routes))
	rows, err := tx.Query(ctx, `SELECT b.blueprint_type_id,b.product_type_id,b.product_quantity,b.is_reaction
		FROM sde_blueprints b JOIN sde_types t ON t.type_id=b.blueprint_type_id AND t.published=1
		WHERE b.blueprint_type_id=ANY($1::bigint[])`, blueprints)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, product, output int64
		var reaction bool
		if err := rows.Scan(&id, &product, &output, &reaction); err != nil {
			rows.Close()
			return nil, err
		}
		r, ok := selected[product]
		if ok && r.RecipeID == id && ((r.Kind == "reaction") == reaction) && r.Kind != "planetary" && output > 0 {
			resolved[product] = &Recipe{ProductID: product, Output: output}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT schematic_id,type_id,quantity FROM sde_schematic_types
		WHERE schematic_id=ANY($1::bigint[]) AND NOT is_input`, schematics)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, product, output int64
		if err := rows.Scan(&id, &product, &output); err != nil {
			rows.Close()
			return nil, err
		}
		if r, ok := selected[product]; ok && r.Kind == "planetary" && r.RecipeID == id && output > 0 {
			resolved[product] = &Recipe{ProductID: product, Output: output}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for product := range selected {
		if resolved[product] == nil {
			return nil, fmt.Errorf("selected recipe for product %d is unavailable or mismatched", product)
		}
	}
	// A route can be selected by at most one product for a blueprint, while
	// a schematic may yield multiple products. Add its inputs to each route.
	rows, err = tx.Query(ctx, `SELECT blueprint_type_id,material_type_id,quantity FROM sde_blueprint_materials
		WHERE blueprint_type_id=ANY($1::bigint[]) ORDER BY blueprint_type_id,material_type_id`, blueprints)
	if err != nil {
		return nil, err
	}
	byBlueprint := map[int64]int64{}
	bySchematic := map[int64][]int64{}
	for product, route := range selected {
		if route.Kind == "planetary" {
			bySchematic[route.RecipeID] = append(bySchematic[route.RecipeID], product)
		} else {
			byBlueprint[route.RecipeID] = product
		}
	}
	for rows.Next() {
		var id, material, quantity int64
		if err := rows.Scan(&id, &material, &quantity); err != nil {
			rows.Close()
			return nil, err
		}
		if product, ok := byBlueprint[id]; ok {
			resolved[product].Inputs = append(resolved[product].Inputs, Ingredient{TypeID: material, Quantity: quantity})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT schematic_id,type_id,quantity FROM sde_schematic_types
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
		for _, product := range bySchematic[id] {
			resolved[product].Inputs = append(resolved[product].Inputs, Ingredient{TypeID: material, Quantity: quantity})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	out := make([]Recipe, 0, len(resolved))
	for _, recipe := range resolved {
		if len(recipe.Inputs) == 0 {
			return nil, fmt.Errorf("selected recipe for product %d has no stored inputs", recipe.ProductID)
		}
		out = append(out, *recipe)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProductID < out[j].ProductID })
	return out, nil
}
