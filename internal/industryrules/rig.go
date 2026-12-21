// Package industryrules resolves product-specific industry modifiers.
// It never infers rig applicability from names or legacy tier labels.
package industryrules

import (
	"fmt"
	"math"
)

type Product struct {
	TypeID     int64
	GroupID    int64
	CategoryID int64
}

// Filter matches the product's group OR category. A nil filter is an
// activity-wide modifier; a non-nil empty filter matches nothing.
type Filter struct {
	Groups     map[int64]bool
	Categories map[int64]bool
}

type Modifier struct {
	RigID        int64
	Activity     string
	Dimension    string // material, time or cost
	Filter       *Filter
	Percent      float64 // dogma's signed percentage, e.g. -2
	SecurityMult float64 // resolved from this rig's actual dogma attributes
}

type Factors struct {
	Material float64
	Time     float64
	Cost     float64
}

func matches(f *Filter, p Product) bool {
	return f == nil || f.Groups[p.GroupID] || f.Categories[p.CategoryID]
}

// RigFactors applies matching product and activity modifiers. Overlapping
// modifiers in a dimension are rejected until their stacking semantics and
// fitting validity have been established; silently picking the largest bonus
// would produce unjustified quantities. Hull factors are not included.
func RigFactors(product Product, activity string, modifiers []Modifier) (Factors, error) {
	factors := Factors{Material: 1, Time: 1, Cost: 1}
	if product.TypeID <= 0 || product.GroupID <= 0 || product.CategoryID <= 0 || activity == "" {
		return factors, fmt.Errorf("incomplete product or activity")
	}
	applied := map[string]bool{}
	for _, mod := range modifiers {
		if mod.RigID <= 0 || mod.Activity == "" ||
			(mod.Dimension != "material" && mod.Dimension != "time" && mod.Dimension != "cost") ||
			math.IsNaN(mod.Percent) || math.IsInf(mod.Percent, 0) ||
			math.IsNaN(mod.SecurityMult) || math.IsInf(mod.SecurityMult, 0) || mod.SecurityMult <= 0 {
			return factors, fmt.Errorf("unsupported or incomplete rig modifier")
		}
		if mod.Activity != activity || !matches(mod.Filter, product) {
			continue
		}
		if applied[mod.Dimension] {
			return factors, fmt.Errorf("overlapping %s rig modifiers", mod.Dimension)
		}
		factor := 1 + mod.Percent*mod.SecurityMult/100
		if factor <= 0 || math.IsInf(factor, 0) || math.IsNaN(factor) {
			return factors, fmt.Errorf("invalid %s factor", mod.Dimension)
		}
		applied[mod.Dimension] = true
		switch mod.Dimension {
		case "material":
			factors.Material = factor
		case "time":
			factors.Time = factor
		case "cost":
			factors.Cost = factor
		}
	}
	return factors, nil
}

// ActivityFactors applies product-wide (filterless) modifiers for one
// activity when there is no product to evaluate product filters against.
// A product-filtered modifier for the activity cannot be shown to apply
// without a product and is rejected rather than ignored or applied blindly.
// Overlapping modifiers in one dimension are rejected as in RigFactors.
// Hull factors are not included.
func ActivityFactors(activity string, modifiers []Modifier) (Factors, error) {
	factors := Factors{Material: 1, Time: 1, Cost: 1}
	if activity == "" {
		return factors, fmt.Errorf("missing activity")
	}
	applied := map[string]bool{}
	for _, mod := range modifiers {
		if mod.RigID <= 0 || mod.Activity == "" ||
			(mod.Dimension != "material" && mod.Dimension != "time" && mod.Dimension != "cost") ||
			math.IsNaN(mod.Percent) || math.IsInf(mod.Percent, 0) ||
			math.IsNaN(mod.SecurityMult) || math.IsInf(mod.SecurityMult, 0) || mod.SecurityMult <= 0 {
			return factors, fmt.Errorf("unsupported or incomplete rig modifier")
		}
		if mod.Activity != activity {
			continue
		}
		if mod.Filter != nil {
			return factors, fmt.Errorf("product-specific %s modifier cannot be applied without a product", activity)
		}
		if applied[mod.Dimension] {
			return factors, fmt.Errorf("overlapping %s rig modifiers", mod.Dimension)
		}
		factor := 1 + mod.Percent*mod.SecurityMult/100
		if factor <= 0 || math.IsInf(factor, 0) || math.IsNaN(factor) {
			return factors, fmt.Errorf("invalid %s factor", mod.Dimension)
		}
		applied[mod.Dimension] = true
		switch mod.Dimension {
		case "material":
			factors.Material = factor
		case "time":
			factors.Time = factor
		case "cost":
			factors.Cost = factor
		}
	}
	return factors, nil
}
