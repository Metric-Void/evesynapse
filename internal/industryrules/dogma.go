package industryrules

import (
	"fmt"
	"math"
)

// Source identifies the target attribute and product filter advertised by SDE.
type Source struct {
	RigID       int64
	Activity    string
	Dimension   string
	AttributeID int64
	FilterID    int64
}

// Effect is a dogma effect matching a source's modified attribute. Operation
// 6 is a post-percent modifier in the SDE's dogma operation vocabulary.
type Effect struct {
	Source
	EffectID      int64
	ModifyingAttr int64
	Function      string
	Operation     int64
	Percent       float64
}

// ResolveDogma associates each SDE source with exactly one supported effect.
// Missing filters or effects, ambiguity and unsupported operations are
// errors, not zero bonuses. The caller supplies security multipliers already
// resolved from rig attributes or the SDE attribute's default.
func ResolveDogma(sources []Source, effects []Effect, filters map[int64]*Filter, security map[int64]float64) ([]Modifier, error) {
	bySource := make(map[Source][]Effect)
	for _, effect := range effects {
		bySource[effect.Source] = append(bySource[effect.Source], effect)
	}
	out := make([]Modifier, 0, len(sources))
	seen := make(map[Source]bool)
	for _, source := range sources {
		if source.RigID <= 0 || source.AttributeID <= 0 || source.FilterID < 0 || source.Activity == "" ||
			(source.Dimension != "material" && source.Dimension != "time" && source.Dimension != "cost") || seen[source] {
			return nil, fmt.Errorf("invalid or duplicate rig modifier source")
		}
		seen[source] = true
		matches := bySource[source]
		if len(matches) != 1 || matches[0].Function != "ItemModifier" || matches[0].Operation != 6 || matches[0].EffectID <= 0 || matches[0].ModifyingAttr <= 0 ||
			math.IsNaN(matches[0].Percent) || math.IsInf(matches[0].Percent, 0) {
			return nil, fmt.Errorf("unresolved dogma effect for rig %d attribute %d", source.RigID, source.AttributeID)
		}
		mult, ok := security[source.RigID]
		if !ok || mult <= 0 || math.IsNaN(mult) || math.IsInf(mult, 0) {
			return nil, fmt.Errorf("unresolved security multiplier for rig %d", source.RigID)
		}
		var filter *Filter
		if source.FilterID != 0 {
			filter, ok = filters[source.FilterID]
			if !ok || filter == nil {
				return nil, fmt.Errorf("missing industry filter %d", source.FilterID)
			}
		}
		out = append(out, Modifier{
			RigID: source.RigID, Activity: source.Activity, Dimension: source.Dimension,
			Filter: filter, Percent: matches[0].Percent, SecurityMult: mult,
		})
	}
	return out, nil
}
