package industryrules

import (
	"math"
	"testing"
)

func TestValidateRigFit(t *testing.T) {
	hull := RigFitHull{TypeID: 35825, GroupID: 1404, Slots: 3, Size: 2, Calibration: 400}
	rig := RigFitItem{Slot: 0, TypeID: 37154, GroupID: 1, Size: 2, Calibration: 100, MaxGroupFitted: 1, AllowedGroups: map[int64]bool{1404: true}}
	if err := ValidateRigFit(hull, []RigFitItem{rig}); err != nil {
		t.Fatal(err)
	}
	duplicateGroup := rig
	duplicateGroup.Slot, duplicateGroup.TypeID = 1, 43855
	wrongSize := rig
	wrongSize.Size = 3
	overCalibration := rig
	overCalibration.Calibration = 401
	invalidSlot := rig
	invalidSlot.Slot = 3
	badValue := rig
	badValue.Calibration = math.NaN()
	wrongHull := rig
	wrongHull.AllowedGroups = map[int64]bool{999: true}
	for _, fit := range [][]RigFitItem{
		{rig, duplicateGroup}, {wrongSize}, {overCalibration}, {invalidSlot}, {badValue}, {wrongHull}, {rig, rig},
	} {
		if err := ValidateRigFit(hull, fit); err == nil {
			t.Fatalf("invalid fit accepted: %+v", fit)
		}
	}
}
