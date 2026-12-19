package industryfac

import (
	"context"
	"fmt"
	"math"
	"strings"

	"evesynapse/internal/industryrules"
	"github.com/jackc/pgx/v5"
)

// FittedRig names a physical rig slot; empty slots are omitted.
type FittedRig struct {
	Slot   int64
	TypeID int64
}

type RigOption struct {
	TypeID int64
	Name   string
}

// SearchRigOptions lists published structure rigs matching hull size and
// explicit SDE hull/group restrictions.
// Full slot, calibration and group validation remains necessary on save.
func SearchRigOptions(ctx context.Context, tx pgx.Tx, hullID int64, term string) ([]RigOption, error) {
	term = strings.TrimSpace(term)
	if hullID <= 0 || len(term) < 2 || len(term) > 120 {
		return nil, fmt.Errorf("invalid rig search")
	}
	rows, err := tx.Query(ctx, `SELECT rig.type_id,rig.name
		FROM sde_types hull JOIN sde_groups hg ON hg.group_id=hull.group_id AND hg.category_id=65
		JOIN sde_type_attributes hs ON hs.type_id=hull.type_id AND hs.attribute_id=1547 AND hs.value>0
		JOIN sde_type_attributes rs ON rs.attribute_id=1547 AND rs.value=hs.value
		JOIN sde_types rig ON rig.type_id=rs.type_id AND rig.published=1
		JOIN sde_groups rg ON rg.group_id=rig.group_id AND rg.category_id=66
		JOIN sde_type_effects e ON e.type_id=rig.type_id AND e.effect_id=2663
		WHERE hull.type_id=$1 AND hull.published=1 AND strpos(lower(rig.name),lower($2))>0
		AND EXISTS(SELECT 1 FROM sde_type_attributes fit
			JOIN sde_attribute_types attr ON attr.attribute_id=fit.attribute_id
			WHERE fit.type_id=rig.type_id AND
			((attr.name LIKE 'canFitShipType%' AND fit.value=hull.type_id)
			 OR (attr.name LIKE 'canFitShipGroup%' AND fit.value=hull.group_id)))
		ORDER BY rig.name,rig.type_id LIMIT 40`, hullID, term)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RigOption
	for rows.Next() {
		var item RigOption
		if err := rows.Scan(&item.TypeID, &item.Name); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ValidateExactRigFit validates stored SDE fitting facts in the caller's
// transaction. It does not infer a fit from old tier-only facility settings.
func ValidateExactRigFit(ctx context.Context, tx pgx.Tx, hullID int64, rigs []FittedRig) error {
	var hull industryrules.RigFitHull
	var slots, hullSize float64
	hull.TypeID = hullID
	err := tx.QueryRow(ctx, `SELECT t.group_id,
		COALESCE((SELECT value FROM sde_type_attributes WHERE type_id=t.type_id AND attribute_id=1137),0),
		COALESCE((SELECT value FROM sde_type_attributes WHERE type_id=t.type_id AND attribute_id=1547),0),
		COALESCE((SELECT value FROM sde_type_attributes WHERE type_id=t.type_id AND attribute_id=1132),0)
		FROM sde_types t JOIN sde_groups g ON g.group_id=t.group_id
		WHERE t.type_id=$1 AND t.published=1 AND g.category_id=65`, hullID).Scan(&hull.GroupID, &slots, &hullSize, &hull.Calibration)
	if err != nil {
		return fmt.Errorf("hull fitting data unavailable: %w", err)
	}
	whole := func(value float64) bool {
		return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 1000 && value == math.Trunc(value)
	}
	if !whole(slots) || !whole(hullSize) {
		return fmt.Errorf("invalid hull fitting attributes")
	}
	hull.Slots, hull.Size = int64(slots), int64(hullSize)
	var ids []int64
	for _, rig := range rigs {
		ids = append(ids, rig.TypeID)
	}
	rows, err := tx.Query(ctx, `SELECT t.type_id,t.group_id,
		COALESCE((SELECT value FROM sde_type_attributes WHERE type_id=t.type_id AND attribute_id=1547),0),
		COALESCE((SELECT value FROM sde_type_attributes WHERE type_id=t.type_id AND attribute_id=1153),0),
		COALESCE((SELECT value FROM sde_type_attributes WHERE type_id=t.type_id AND attribute_id=1544),0)
		FROM sde_types t JOIN sde_groups g ON g.group_id=t.group_id
		WHERE t.type_id=ANY($1::bigint[]) AND t.published=1 AND g.category_id=66
		AND EXISTS(SELECT 1 FROM sde_type_effects e WHERE e.type_id=t.type_id AND e.effect_id=2663)
		AND EXISTS(SELECT 1 FROM sde_type_attributes a WHERE a.type_id=t.type_id AND a.attribute_id=1153)
		AND EXISTS(SELECT 1 FROM sde_type_attributes a WHERE a.type_id=t.type_id AND a.attribute_id=1547)`, ids)
	if err != nil {
		return err
	}
	facts := map[int64]industryrules.RigFitItem{}
	for rows.Next() {
		var item industryrules.RigFitItem
		var size, maximum float64
		if err := rows.Scan(&item.TypeID, &item.GroupID, &size, &item.Calibration, &maximum); err != nil {
			rows.Close()
			return err
		}
		if !whole(size) || !whole(maximum) {
			rows.Close()
			return fmt.Errorf("invalid rig fitting attributes")
		}
		item.Size, item.MaxGroupFitted = int64(size), int64(maximum)
		facts[item.TypeID] = item
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT a.type_id,at.name,a.value FROM sde_type_attributes a
		JOIN sde_attribute_types at ON at.attribute_id=a.attribute_id
		WHERE a.type_id=ANY($1::bigint[]) AND
		(at.name LIKE 'canFitShipType%' OR at.name LIKE 'canFitShipGroup%' OR a.attribute_id=2431)`, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var name string
		var value float64
		if err = rows.Scan(&id, &name, &value); err != nil {
			break
		}
		item, ok := facts[id]
		if !ok {
			continue
		}
		if !wholeServiceValue(value) {
			err = fmt.Errorf("invalid rig hull restriction")
			break
		}
		if item.AllowedTypes == nil {
			item.AllowedTypes = map[int64]bool{}
			item.AllowedGroups = map[int64]bool{}
		}
		switch {
		case strings.HasPrefix(name, "canFitShipType") && value > 0:
			item.AllowedTypes[int64(value)] = true
		case strings.HasPrefix(name, "canFitShipGroup") && value > 0:
			item.AllowedGroups[int64(value)] = true
		case name == "maxTypeFitted":
			item.MaxTypeFitted = int64(value)
		}
		facts[id] = item
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	items := make([]industryrules.RigFitItem, 0, len(rigs))
	for _, rig := range rigs {
		item, ok := facts[rig.TypeID]
		if !ok {
			return fmt.Errorf("rig %d fitting data unavailable", rig.TypeID)
		}
		item.Slot = rig.Slot
		items = append(items, item)
	}
	return industryrules.ValidateRigFit(hull, items)
}

// SaveExactRigFit replaces only a facility owned by userID. Validation and
// replacement happen in the same caller-owned transaction; legacy ME/TE
// tiers remain untouched for existing consumers.
func SaveExactRigFit(ctx context.Context, tx pgx.Tx, userID, facilityID int64, rigs []FittedRig) error {
	if userID <= 0 || facilityID <= 0 {
		return fmt.Errorf("invalid facility owner")
	}
	var hullID int64
	if err := tx.QueryRow(ctx, `SELECT hull_type_id FROM user_industry_facilities
		WHERE id=$1 AND user_id=$2 FOR UPDATE`, facilityID, userID).Scan(&hullID); err != nil {
		return fmt.Errorf("facility unavailable: %w", err)
	}
	if err := ValidateExactRigFit(ctx, tx, hullID, rigs); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM industry_facility_rigs WHERE facility_id=$1`, facilityID); err != nil {
		return err
	}
	for _, rig := range rigs {
		if _, err := tx.Exec(ctx, `INSERT INTO industry_facility_rigs(facility_id,slot,rig_type_id) VALUES($1,$2,$3)`,
			facilityID, rig.Slot, rig.TypeID); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE user_industry_facilities SET rig_fit_mode='exact',updated_at=now() WHERE id=$1 AND user_id=$2`, facilityID, userID)
	return err
}
