package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
)

// BuildJobGross expands target recipes and selected intermediate recipes.
// Explicit choices override copied defaults; unconfigured ingredients are
// bought. The caller owns
// the transaction so job definition, choices and SDE share one snapshot.
func BuildJobGross(ctx context.Context, tx pgx.Tx, userID, jobID int64) ([]Requirement, []Route, error) {
	rows, err := tx.Query(ctx, `SELECT t.product_type_id,t.recipe_kind,t.recipe_id,t.runs_per_line,t.line_count,t.material_efficiency_override,t.decryptor_override
		FROM pipeline_targets t JOIN pipeline_jobs j ON j.id=t.job_id
		WHERE j.id=$1 AND j.user_id=$2 ORDER BY t.position,t.id`, jobID, userID)
	if err != nil {
		return nil, nil, err
	}
	var targets []Target
	for rows.Next() {
		var target Target
		if err := rows.Scan(&target.ProductID, &target.RecipeKind, &target.RecipeID, &target.RunsPerLine, &target.Lines, &target.MaterialEfficiency, &target.DecryptorOverride); err != nil {
			rows.Close()
			return nil, nil, err
		}
		targets = append(targets, target)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	if len(targets) == 0 {
		return nil, nil, ErrNotFound
	}
	routes := make([]Route, 0, len(targets))
	for _, target := range targets {
		routes = append(routes, Route{ProductID: target.ProductID, Kind: target.RecipeKind, RecipeID: target.RecipeID})
	}
	var rawDefaults []byte
	if err := tx.QueryRow(ctx, `SELECT copied_defaults FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, jobID, userID).Scan(&rawDefaults); err != nil {
		return nil, nil, err
	}
	var snapshot struct {
		Blueprints []BlueprintDefault `json:"blueprints"`
	}
	if err := json.Unmarshal(rawDefaults, &snapshot); err != nil {
		return nil, nil, fmt.Errorf("invalid copied blueprint defaults")
	}
	defaults := map[string]BlueprintDefault{}
	for _, d := range snapshot.Blueprints {
		defaults[fmt.Sprintf("%s:%d", d.RecipeKind, d.RecipeID)] = d
	}
	type override struct {
		route       Route
		makeProduct bool
	}
	overrides := map[int64]override{}
	rows, err = tx.Query(ctx, `SELECT c.product_type_id,c.recipe_kind,c.recipe_id,c.make_product FROM pipeline_recipe_choices c
		JOIN pipeline_jobs j ON j.id=c.job_id WHERE j.id=$1 AND j.user_id=$2 ORDER BY c.product_type_id`, jobID, userID)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var choice override
		if err := rows.Scan(&choice.route.ProductID, &choice.route.Kind, &choice.route.RecipeID, &choice.makeProduct); err != nil {
			rows.Close()
			return nil, nil, err
		}
		overrides[choice.route.ProductID] = choice
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	recipes, err := ResolveRoutes(ctx, tx, routes)
	if err != nil {
		return nil, nil, err
	}
	outputs := make(map[int64]int64, len(recipes))
	for _, recipe := range recipes {
		outputs[recipe.ProductID] = recipe.Output
	}
	requests := make([]Ingredient, 0, len(targets))
	for _, target := range targets {
		output := outputs[target.ProductID]
		if output <= 0 || target.RunsPerLine <= 0 || target.Lines <= 0 ||
			target.RunsPerLine > math.MaxInt64/target.Lines ||
			target.RunsPerLine*target.Lines > math.MaxInt64/output {
			return nil, nil, fmt.Errorf("invalid target quantity")
		}
		requests = append(requests, Ingredient{TypeID: target.ProductID, Quantity: target.RunsPerLine * target.Lines * output})
	}
	// CEVE expands selected materials recursively. Discover candidate
	// recipes in batches and add only copied "make" defaults or explicit
	// make overrides; the next pass discovers their ingredients.
	for {
		gross, err := Gross(requests, recipes)
		if err != nil {
			return nil, nil, err
		}
		selected := map[int64]bool{}
		for _, route := range routes {
			selected[route.ProductID] = true
		}
		var unresolved []int64
		for _, row := range gross {
			if row.Final == 0 && row.Intermediate > 0 && !selected[row.TypeID] {
				unresolved = append(unresolved, row.TypeID)
			}
		}
		available, err := DiscoverRoutes(ctx, tx, unresolved)
		if err != nil {
			return nil, nil, err
		}
		byProduct := map[int64][]Route{}
		for _, candidate := range available {
			byProduct[candidate.ProductID] = append(byProduct[candidate.ProductID], candidate)
		}
		var additions []Route
		for _, product := range unresolved {
			if choice, ok := overrides[product]; ok {
				if !choice.makeProduct {
					continue
				}
				valid := false
				for _, candidate := range byProduct[product] {
					valid = valid || candidate == choice.route
				}
				if !valid {
					return nil, nil, fmt.Errorf("selected recipe for product %d is unavailable", product)
				}
				additions = append(additions, choice.route)
				continue
			}
			var picked *Route
			ambiguous := false
			for _, candidate := range byProduct[product] {
				d, ok := defaults[fmt.Sprintf("%s:%d", candidate.Kind, candidate.RecipeID)]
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
			// Leave the ingredient as Buy so the user can choose a route.
			if picked != nil && !ambiguous {
				additions = append(additions, *picked)
			}
		}
		if len(additions) == 0 {
			roots := make([]RootBatch, 0, len(targets))
			for _, target := range targets {
				roots = append(roots, RootBatch{ProductID: target.ProductID, RunsPerLine: target.RunsPerLine, Lines: target.Lines})
			}
			byProduct := make(map[int64]Route, len(routes))
			for _, route := range routes {
				byProduct[route.ProductID] = route
			}
			configs := make([]ConfiguredRecipe, 0, len(recipes))
			targetME := map[int64]int32{}
			targetDecryptors := map[int64]int64{}
			needsDecryptors := false
			for _, target := range targets {
				if target.MaterialEfficiency != nil {
					targetME[target.ProductID] = *target.MaterialEfficiency
					continue
				}
				chosen := target.DecryptorOverride
				if chosen == nil {
					d := defaults[fmt.Sprintf("%s:%d", target.RecipeKind, target.RecipeID)]
					chosen = d.DecryptorTypeID
				}
				if chosen != nil {
					targetDecryptors[target.ProductID] = *chosen
					needsDecryptors = true
				}
			}
			if needsDecryptors {
				decryptors, err := Decryptors(ctx, tx)
				if err != nil {
					return nil, nil, err
				}
				byID := map[int64]Decryptor{}
				for _, decryptor := range decryptors {
					byID[decryptor.TypeID] = decryptor
				}
				for _, target := range targets {
					chosen, ok := targetDecryptors[target.ProductID]
					if !ok {
						continue
					}
					me := int64(2)
					if chosen != 0 {
						decryptor, ok := byID[chosen]
						if !ok {
							return nil, nil, fmt.Errorf("selected decryptor unavailable")
						}
						me += decryptor.MaterialDelta
					}
					if me < 0 || me > 10 {
						return nil, nil, fmt.Errorf("invalid invention material efficiency")
					}
					targetME[target.ProductID] = int32(me)
				}
			}
			for _, recipe := range recipes {
				route := byProduct[recipe.ProductID]
				d := defaults[fmt.Sprintf("%s:%d", route.Kind, route.RecipeID)]
				me := int64(d.MaterialEfficiency)
				if override, ok := targetME[recipe.ProductID]; ok {
					me = int64(override)
				}
				if route.Kind != "blueprint" {
					me = 0 // Reactions and PI do not take blueprint ME.
				}
				if me < 0 || me > 10 {
					return nil, nil, fmt.Errorf("invalid copied material efficiency")
				}
				maxRuns := d.MaxRunsPerLine
				if maxRuns <= 0 {
					maxRuns = math.MaxInt64 // Unconfigured intermediates start as one line.
				}
				configs = append(configs, ConfiguredRecipe{
					Recipe: recipe, FactorNumerator: 100 - me, FactorDenominator: 100, MaxRunsPerLine: maxRuns,
				})
			}
			withLines, err := GrossLines(roots, configs)
			return withLines, routes, err
		}
		routes = append(routes, additions...)
		recipes, err = ResolveRoutes(ctx, tx, routes)
		if err != nil {
			return nil, nil, err
		}
	}
}

// SetIntermediateRoute changes an existing ingredient's explicit make/buy
// choice. The server derives membership from the current graph under the
// queue lock and validates the resulting graph before committing.
func (s Store) SetIntermediateRoute(ctx context.Context, userID, expectedRevision, jobID, productID int64, route *Route) error {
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
	gross, currentRoutes, err := BuildJobGross(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	found := false
	for _, row := range gross {
		if row.TypeID == productID && row.Intermediate > 0 && row.Final == 0 {
			found = true
			break
		}
	}
	if !found {
		return ErrNotFound
	}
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
	if _, _, err := BuildJobGross(ctx, tx, userID, jobID); err != nil {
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
