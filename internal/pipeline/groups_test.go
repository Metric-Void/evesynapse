package pipeline

import "testing"

func TestClassifyStepUsesCEVEGroupingOnlyForDisplay(t *testing.T) {
	for _, tc := range []struct {
		typeID, groupID int64
		kind            string
		final           bool
		want            StepGroup
	}{
		{4312, 0, "", false, GroupFuel},
		{1, 428, "reaction", false, GroupBasicReaction},
		{1, 429, "reaction", false, GroupAdvancedReaction},
		{1, 974, "", false, GroupGas},
		{1, 334, "blueprint", false, GroupComponents},
		{1, 0, "planetary", false, GroupPlanetary},
		{4312, 428, "", true, GroupFinal},
		{1, 0, "", false, GroupManufacturing},
	} {
		if got := ClassifyStep(tc.typeID, tc.groupID, tc.kind, tc.final); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}
