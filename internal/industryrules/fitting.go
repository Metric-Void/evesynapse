package industryrules

import (
	"fmt"
	"math"
)

// RigFitHull and RigFitItem contain explicit fitting facts, not inferred tier
// bonuses. Callers must obtain them from one validated SDE snapshot.
type RigFitHull struct {
	TypeID      int64
	GroupID     int64
	Slots       int64
	Size        int64
	Calibration float64
}

type RigFitItem struct {
	Slot           int64
	TypeID         int64
	GroupID        int64
	Size           int64
	Calibration    float64
	MaxGroupFitted int64
	MaxTypeFitted  int64
	AllowedTypes   map[int64]bool
	AllowedGroups  map[int64]bool
}

// ValidateRigFit rejects incomplete facts and invalid fits. Group limits are
// checked for every installed rig, so conflicting SDE facts cannot weaken a
// stricter limit. Activity and structure service restrictions are separate.
func ValidateRigFit(hull RigFitHull, rigs []RigFitItem) error {
	if hull.TypeID <= 0 || hull.GroupID <= 0 || hull.Slots <= 0 || hull.Slots > 3 || hull.Size <= 0 ||
		math.IsNaN(hull.Calibration) || math.IsInf(hull.Calibration, 0) || hull.Calibration <= 0 {
		return fmt.Errorf("incomplete rig fitting facts for hull")
	}
	groups := map[int64]int64{}
	types := map[int64]int64{}
	slots := map[int64]bool{}
	total := float64(0)
	for _, rig := range rigs {
		if rig.Slot < 0 || rig.Slot >= hull.Slots || slots[rig.Slot] ||
			rig.TypeID <= 0 || rig.GroupID <= 0 || rig.Size != hull.Size ||
			math.IsNaN(rig.Calibration) || math.IsInf(rig.Calibration, 0) || rig.Calibration < 0 ||
			rig.MaxGroupFitted < 0 || rig.MaxTypeFitted < 0 ||
			(len(rig.AllowedTypes) == 0 && len(rig.AllowedGroups) == 0) ||
			(!rig.AllowedTypes[hull.TypeID] && !rig.AllowedGroups[hull.GroupID]) {
			return fmt.Errorf("invalid rig fit or incomplete rig facts")
		}
		slots[rig.Slot] = true
		groups[rig.GroupID]++
		types[rig.TypeID]++
		total += rig.Calibration
		if math.IsInf(total, 0) || total > hull.Calibration {
			return fmt.Errorf("rig calibration exceeds hull capacity")
		}
	}
	for _, rig := range rigs {
		if rig.MaxGroupFitted > 0 && groups[rig.GroupID] > rig.MaxGroupFitted {
			return fmt.Errorf("rig group fitting limit exceeded")
		}
		if rig.MaxTypeFitted > 0 && types[rig.TypeID] > rig.MaxTypeFitted {
			return fmt.Errorf("rig type fitting limit exceeded")
		}
	}
	return nil
}
