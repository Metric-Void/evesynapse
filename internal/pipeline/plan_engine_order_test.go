package pipeline

import (
	"reflect"
	"sort"
	"testing"
)

func TestSortAllocationDemandsMatchesStableReference(t *testing.T) {
	tieStepKeys := map[string]string{
		"a": "final-z",
		"b": "final-a",
		"c": "final-m",
	}
	demands := []planAllocationDemand{
		{ConsumerKey: "a", TargetOrder: 1, DestinationSiteID: 10},
		{ConsumerKey: "b", TargetOrder: 0, DestinationSiteID: 20},
		{ConsumerKey: "c", TargetOrder: 1, DestinationSiteID: 5},
		{ConsumerKey: "a", TargetOrder: 1, DestinationSiteID: 10},
		{ConsumerKey: "d", TargetOrder: 1, DestinationSiteID: 7},
		{ConsumerKey: "b", TargetOrder: 0, DestinationSiteID: 20},
		{ConsumerKey: "d", TargetOrder: 1, DestinationSiteID: 3},
	}
	reference := append([]planAllocationDemand(nil), demands...)
	sort.SliceStable(reference, func(i, j int) bool {
		if reference[i].TargetOrder != reference[j].TargetOrder {
			return reference[i].TargetOrder < reference[j].TargetOrder
		}
		ka, kb := reference[i].ConsumerKey, reference[j].ConsumerKey
		if final, ok := tieStepKeys[ka]; ok {
			ka = final
		}
		if final, ok := tieStepKeys[kb]; ok {
			kb = final
		}
		if ka != kb {
			return ka < kb
		}
		return reference[i].DestinationSiteID < reference[j].DestinationSiteID
	})
	got := append([]planAllocationDemand(nil), demands...)
	sortAllocationDemands(got, tieStepKeys)
	if !reflect.DeepEqual(got, reference) {
		t.Fatalf("sortAllocationDemands differs from stable reference:\ngot  %+v\nwant %+v", got, reference)
	}
}
