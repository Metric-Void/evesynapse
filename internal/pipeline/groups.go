package pipeline

// StepGroup is a display category, not a dependency or production rule.
type StepGroup string

const (
	GroupPlanetary        StepGroup = "planetary"
	GroupFuel             StepGroup = "fuel"
	GroupGas              StepGroup = "gas"
	GroupBasicReaction    StepGroup = "basic_reaction"
	GroupAdvancedReaction StepGroup = "advanced_reaction"
	GroupComponents       StepGroup = "components"
	GroupManufacturing    StepGroup = "manufacturing"
	GroupFinal            StepGroup = "final"
)

// ClassifyStep follows CEVE ProfitHelper.generatePipelineGroups. The fuel
// type IDs and category group IDs below are deliberately hardcoded game data;
// they classify rows only, never authorize a recipe or change a quantity.
// PI uses its explicit recipe kind instead of CEVE's synthetic blueprint ID.
func ClassifyStep(typeID, groupID int64, recipeKind string, final bool) StepGroup {
	if final {
		return GroupFinal
	}
	switch typeID {
	case 4312, 4247, 4246, 4051:
		return GroupFuel
	}
	switch groupID {
	case 428:
		return GroupBasicReaction
	case 429:
		return GroupAdvancedReaction
	case 974, 4096:
		return GroupGas
	case 334, 913, 873, 2183:
		return GroupComponents
	}
	if recipeKind == "planetary" {
		return GroupPlanetary
	}
	return GroupManufacturing
}
