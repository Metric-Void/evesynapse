package pipeline

import "fmt"

// ConfiguredRecipe supplies the resolved per-line material factor and the
// maximum runs for intermediate lines. It does not infer facility support.
type ConfiguredRecipe struct {
	Recipe
	FactorNumerator, FactorDenominator int64
	MaxRunsPerLine                     int64
}

// RootBatch preserves the user's explicit final lines instead of pooling
// them with intermediate demand for the same product.
type RootBatch struct {
	ProductID, RunsPerLine, Lines int64
}

// GrossLines is the Step 3 compatibility helper. It now uses the same pure
// production engine as BuildJobLayout so grouping, line splitting, surplus and
// rounding cannot drift between the two paths.
func GrossLines(roots []RootBatch, configs []ConfiguredRecipe) ([]Requirement, error) {
	if len(configs) > MaxGrossNodes {
		return nil, fmt.Errorf("too many plan nodes (limit %d)", MaxGrossNodes)
	}
	byProduct := make(map[int64]ConfiguredRecipe, len(configs))
	recipes := make([]Recipe, 0, len(configs))
	for _, config := range configs {
		if config.FactorNumerator <= 0 || config.FactorDenominator <= 0 || config.MaxRunsPerLine <= 0 {
			return nil, fmt.Errorf("invalid recipe line settings")
		}
		if _, exists := byProduct[config.ProductID]; exists {
			return nil, fmt.Errorf("duplicate recipe for product %d", config.ProductID)
		}
		byProduct[config.ProductID] = config
		recipes = append(recipes, config.Recipe)
	}
	if _, err := Gross(nil, recipes); err != nil {
		return nil, err
	}
	toPlanConfig := func(config ConfiguredRecipe) planConfig {
		factor := float64(config.FactorNumerator) / float64(config.FactorDenominator)
		return planConfig{
			Route:           Route{ProductID: config.ProductID, Kind: "blueprint"},
			Recipe:          config.Recipe,
			MaxRunsPerLine:  config.MaxRunsPerLine,
			Site:            Site{Material: factor, Time: 1, Cost: 1},
			Source:          "legacy",
			MESource:        "fixed",
			TESource:        "fixed",
			CapSource:       "explicit",
			DecryptorSource: "none",
			OriginSource:    "none",
		}
	}
	layoutRoots := make([]planRoot, 0, len(roots))
	for i, root := range roots {
		config, ok := byProduct[root.ProductID]
		if !ok {
			return nil, fmt.Errorf("invalid root line")
		}
		layoutRoots = append(layoutRoots, planRoot{
			TargetID:    int64(i + 1),
			RunsPerLine: root.RunsPerLine,
			Lines:       root.Lines,
			Config:      toPlanConfig(config),
		})
	}
	intermediates := make(map[int64]planConfig, len(byProduct))
	for productID, config := range byProduct {
		intermediates[productID] = toPlanConfig(config)
	}
	layout, err := expandPlanGraph(planGraphInput{
		Roots: layoutRoots,
		ResolveIntermediate: func(productID, targetID int64) (planConfig, bool, error) {
			cfg, ok := intermediates[productID]
			return cfg, ok, nil
		},
	})
	if err != nil {
		return nil, err
	}
	return layout.Rows, nil
}
