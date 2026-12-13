package fitview

import (
	"strings"
	"testing"

	"evesynapse/internal/fit"
)

func TestFitFighterDeckViewIncludesSpeedAndRecallMode(t *testing.T) {
	const (
		carrierID int64 = 23757
		fighterID int64 = 23055
	)
	snap := &fit.Snapshot{
		Attrs: map[int64]map[int64]float64{
			carrierID: {
				fit.AttrFighterTubes:      2,
				fit.AttrFighterLightSlots: 2,
				fit.AttrFighterCapacity:   50000,
			},
			fighterID: {
				fit.AttrFighterSquadronMaxSize:       9,
				fit.AttrFighterSquadronIsLight:       1,
				fit.AttrMaxVelocity:                  1500,
				fit.AttrSignatureRadius:              25,
				fit.AttrFighterMWDSpeedBonus:         100,
				fit.AttrFighterMWDDuration:           15000,
				fit.AttrFighterAttackMissileMult:     1,
				fit.AttrFighterAttackMissileDuration: 4000,
			},
		},
		TypeEffects: map[int64][]int64{
			fighterID: {
				fit.EffectFighterMWD,
				fit.EffectFighterMissiles,
			},
		},
		Physics: map[int64]fit.Physics{
			fighterID: {Volume: 1000},
		},
	}

	// Auto mode: both tubes fill, and each armed tube carries Speed + MWD stats in Sub.
	items := []fit.ItemInput{{TypeID: fighterID, Quantity: 18}}
	res := fit.Compute(snap, carrierID, items, nil, nil, nil)
	deck := FitFighterDeckView(res, snap, func(int64) string { return "Templar II" }, false)
	if deck == nil || deck.Launched != 2 || len(deck.Tubes) != 2 {
		t.Fatalf("deck = %+v, want 2 launched tubes", deck)
	}
	var gotLabels []string
	for _, sub := range deck.Tubes[0].Sub {
		gotLabels = append(gotLabels, sub.Label+":"+sub.Value)
	}
	joined := strings.Join(gotLabels, " | ")
	if !strings.Contains(joined, "Speed:1,500 m/s") || !strings.Contains(joined, "Microwarpdrive:3,000 m/s") {
		t.Fatalf("tube 1 Sub = %q, want Speed and Microwarpdrive figures", joined)
	}

	// Explicit recall of tube 1 ([0, fighterID]) keeps tube 1 empty.
	itemsOne := []fit.ItemInput{{TypeID: fighterID, Quantity: 18}}
	ApplyFighterTubes(itemsOne, snap, []int64{0, fighterID})
	resOne := fit.Compute(snap, carrierID, itemsOne, nil, nil, nil)
	if resOne.SquadronsLaunched != 1 || resOne.FighterTubesList[0].TypeID != 0 || resOne.FighterTubesList[1].TypeID != fighterID {
		t.Fatalf("partial recall tubes = %+v, want [0, %d]", resOne.FighterTubesList, fighterID)
	}

	// Explicit recall-all ([0, 0]) keeps all tubes empty.
	itemsEmpty := []fit.ItemInput{{TypeID: fighterID, Quantity: 18}}
	ApplyFighterTubes(itemsEmpty, snap, []int64{0, 0})
	resEmpty := fit.Compute(snap, carrierID, itemsEmpty, nil, nil, nil)
	if resEmpty.SquadronsLaunched != 0 {
		t.Fatalf("recall-all launched = %d, want 0", resEmpty.SquadronsLaunched)
	}
}
