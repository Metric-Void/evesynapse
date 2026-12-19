package industryrules

import "testing"

func TestResolveDogmaRejectsAmbiguousOrUnsupportedEffects(t *testing.T) {
	source := Source{RigID: 37154, Activity: "manufacturing", Dimension: "material", AttributeID: 2544, FilterID: 5}
	effect := Effect{Source: source, EffectID: 6812, ModifyingAttr: 2594, Function: "ItemModifier", Operation: 6, Percent: -2}
	filters := map[int64]*Filter{5: {Groups: map[int64]bool{25: true}}}
	security := map[int64]float64{37154: 1.9}
	got, err := ResolveDogma([]Source{source}, []Effect{effect}, filters, security)
	if err != nil || len(got) != 1 || got[0].Percent != -2 || got[0].SecurityMult != 1.9 {
		t.Fatalf("resolved %+v: %v", got, err)
	}
	for _, effects := range [][]Effect{nil, {effect, effect}, {{Source: source, EffectID: 6812, ModifyingAttr: 2594, Function: "ItemModifier", Operation: 2}},
		{{Source: source, EffectID: 6812, ModifyingAttr: 2594, Function: "Unsupported", Operation: 6}}} {
		if _, err := ResolveDogma([]Source{source}, effects, filters, security); err == nil {
			t.Fatalf("accepted unresolved effect %+v", effects)
		}
	}
	if _, err := ResolveDogma([]Source{source}, []Effect{effect}, nil, security); err == nil {
		t.Fatal("missing filter accepted")
	}
	if _, err := ResolveDogma([]Source{source}, []Effect{effect}, filters, nil); err == nil {
		t.Fatal("missing security accepted")
	}
}
