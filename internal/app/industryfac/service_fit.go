package industryfac

import (
	"context"
	"fmt"
	"math"
	"strings"

	"evesynapse/internal/industryrules"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
)

type ServiceOption struct {
	TypeID int64
	Name   string
}

// ListServiceOptions lists published industry services whose explicit hull
// or group restriction matches. Security and combined fitting limits still
// require validation before saving.
func ListServiceOptions(ctx context.Context, tx pgx.Tx, hullID int64) ([]ServiceOption, error) {
	if hullID <= 0 {
		return nil, fmt.Errorf("invalid hull")
	}
	rows, err := tx.Query(ctx, `SELECT s.type_id,s.name FROM sde_types hull
		JOIN sde_groups hg ON hg.group_id=hull.group_id AND hg.category_id=65
		JOIN sde_types s ON s.published=1
		JOIN sde_groups sg ON sg.group_id=s.group_id AND sg.category_id=66
		JOIN sde_type_effects e ON e.type_id=s.type_id AND e.effect_id=6306
		WHERE hull.type_id=$1 AND hull.published=1
		AND EXISTS(SELECT 1 FROM sde_industry_installation_lines i WHERE i.type_id=s.type_id)
		AND EXISTS(SELECT 1 FROM sde_type_attributes a JOIN sde_attribute_types at ON at.attribute_id=a.attribute_id
			WHERE a.type_id=s.type_id AND ((at.name LIKE 'canFitShipType%' AND a.value=hull.type_id)
			OR (at.name LIKE 'canFitShipGroup%' AND a.value=hull.group_id)))
		ORDER BY s.name,s.type_id`, hullID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ServiceOption
	for rows.Next() {
		var option ServiceOption
		if err := rows.Scan(&option.TypeID, &option.Name); err != nil {
			return nil, err
		}
		out = append(out, option)
	}
	return out, rows.Err()
}

// ServiceFitFacts loads declared structure and service-module fitting facts.
// An unresolved online-security class is intentionally represented by nil.
// Services requiring IHub/SovHub sovereignty upgrades (1595/5688) are allowed
// only in null-security sites; the upgrade is an assumption for configured
// null sites, never verified evidence, and wormholes are not treated as null.
// These facts describe assumptions, not observed or online services.
func ServiceFitFacts(ctx context.Context, tx pgx.Tx, hullID int64, serviceIDs []int64, band string) (industryrules.ServiceFitHull, []industryrules.ServiceFitItem, error) {
	return SessionFor(ctx, tx).serviceFitFacts(ctx, hullID, serviceIDs, band)
}

func (s *SelectionSession) serviceFitFacts(ctx context.Context, hullID int64, serviceIDs []int64, band string) (industryrules.ServiceFitHull, []industryrules.ServiceFitItem, error) {
	var hull industryrules.ServiceFitHull
	canonicalBand, bandOK := canonicalSecurityBand(band)
	if hullID <= 0 || !bandOK {
		return hull, nil, fmt.Errorf("invalid hull or security band")
	}
	band = canonicalBand
	key := serviceFitKey{hullID: hullID, band: band, services: joinInt64s(serviceIDs)}
	if entry, ok := s.serviceFits[key]; ok {
		clonedHull, clonedItems := cloneServiceFitItems(entry.hull, entry.items)
		return clonedHull, clonedItems, entry.err
	}
	hull, items, err := s.computeServiceFitFacts(ctx, hullID, serviceIDs, band)
	s.serviceFits[key] = serviceFitCacheEntry{hull: hull, items: items, err: err}
	clonedHull, clonedItems := cloneServiceFitItems(hull, items)
	return clonedHull, clonedItems, err
}

func (s *SelectionSession) computeServiceFitFacts(ctx context.Context, hullID int64, serviceIDs []int64, band string) (industryrules.ServiceFitHull, []industryrules.ServiceFitItem, error) {
	var hull industryrules.ServiceFitHull
	var slots float64
	err := s.tx.QueryRow(ctx, `SELECT t.type_id,t.group_id,slots.value,cpu.value,power.value
		FROM sde_types t JOIN sde_groups g ON g.group_id=t.group_id AND g.category_id=65
		JOIN sde_type_attributes slots ON slots.type_id=t.type_id AND slots.attribute_id=2056
		JOIN sde_type_attributes cpu ON cpu.type_id=t.type_id AND cpu.attribute_id=48
		JOIN sde_type_attributes power ON power.type_id=t.type_id AND power.attribute_id=11
		WHERE t.type_id=$1 AND t.published=1`, hullID).
		Scan(&hull.TypeID, &hull.GroupID, &slots, &hull.CPU, &hull.Power)
	if err != nil {
		return hull, nil, fmt.Errorf("hull service fitting facts unavailable: %w", err)
	}
	if !wholeServiceValue(slots) || slots > 100 {
		return hull, nil, fmt.Errorf("invalid service slot count")
	}
	hull.Slots = int64(slots)
	if len(serviceIDs) == 0 {
		return hull, nil, nil
	}
	rows, err := s.tx.Query(ctx, `SELECT t.type_id,a.attribute_id,at.name,a.value FROM sde_types t
		JOIN sde_groups g ON g.group_id=t.group_id AND g.category_id=66
		JOIN sde_type_effects e ON e.type_id=t.type_id AND e.effect_id=6306
		JOIN sde_type_attributes a ON a.type_id=t.type_id
		JOIN sde_attribute_types at ON at.attribute_id=a.attribute_id
		WHERE t.published=1 AND t.type_id=ANY($1::bigint[])
		ORDER BY t.type_id,a.attribute_id`, serviceIDs)
	if err != nil {
		return hull, nil, err
	}
	defer rows.Close()
	type facts struct {
		item                  industryrules.ServiceFitItem
		cpu, power            bool
		securityUnknown, deny bool
		maxSecurityClass      int
		hasMaxSecurityClass   bool
		requiresSovereignty   bool
	}
	byID := map[int64]*facts{}
	for rows.Next() {
		var id, attrID int64
		var name string
		var value float64
		if err := rows.Scan(&id, &attrID, &name, &value); err != nil {
			return hull, nil, err
		}
		f := byID[id]
		if f == nil {
			f = &facts{item: industryrules.ServiceFitItem{TypeID: id, AllowedTypes: map[int64]bool{}, AllowedGroups: map[int64]bool{}}}
			byID[id] = f
		}
		switch {
		case strings.HasPrefix(name, "canFitShipType"):
			if !wholeServiceValue(value) || value <= 0 {
				return hull, nil, fmt.Errorf("invalid service hull type")
			}
			f.item.AllowedTypes[int64(value)] = true
		case strings.HasPrefix(name, "canFitShipGroup"):
			if !wholeServiceValue(value) || value <= 0 {
				return hull, nil, fmt.Errorf("invalid service hull group")
			}
			f.item.AllowedGroups[int64(value)] = true
		case attrID == 50:
			f.item.CPU, f.cpu = value, true
		case attrID == 30:
			f.item.Power, f.power = value, true
		case attrID == 2431:
			if !wholeServiceValue(value) {
				return hull, nil, fmt.Errorf("invalid service type limit")
			}
			f.item.MaxTypeFitted = int64(value)
		case attrID == 1970 && value != 0:
			f.deny = f.deny || band == "high"
		case attrID == 1074 && value != 0:
			f.deny = f.deny || band == "high" || band == "low"
		case attrID == 2581:
			// SDE attribute 2581 onlineMaxSecurityClass is verified as
			// 0=nullsec, 1=lowsec, 2=highsec. Unknown or malformed values
			// stay unresolved (fail closed) instead of being guessed.
			if !wholeServiceValue(value) || value < 0 || value > 2 {
				f.securityUnknown = true
				continue
			}
			class := int(value)
			if f.hasMaxSecurityClass && f.maxSecurityClass != class {
				f.securityUnknown = true
				continue
			}
			f.maxSecurityClass, f.hasMaxSecurityClass = class, true
		case attrID == 1595 || attrID == 5688:
			// requiresIHubUpgrade / requiresSovHubUpgrade: such services are
			// valid only at a configured null-security site where the
			// sovereignty upgrades are assumed present. Wormholes do not
			// carry empire/sovereignty upgrades and must not be treated as
			// nullsec for this restriction.
			if value != 0 {
				f.requiresSovereignty = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return hull, nil, err
	}
	requiredClass, _ := securityClassForBand(band)
	items := make([]industryrules.ServiceFitItem, 0, len(serviceIDs))
	for _, id := range serviceIDs {
		f := byID[id]
		if f == nil || !f.cpu || !f.power {
			return hull, nil, fmt.Errorf("service %d fitting facts unavailable", id)
		}
		sovereigntyDenied := f.requiresSovereignty && band != "null"
		if f.deny || sovereigntyDenied || (f.hasMaxSecurityClass && !f.securityUnknown && f.maxSecurityClass < requiredClass) {
			allowed := false
			f.item.SecurityAllowed = &allowed
		} else if !f.securityUnknown {
			allowed := true
			f.item.SecurityAllowed = &allowed
		}
		items = append(items, f.item)
	}
	return hull, items, nil
}

// ServiceRequiresSovereigntyUpgrade reports whether a service has SDE
// attribute 1595 requiresIHubUpgrade or 5688 requiresSovHubUpgrade set. Such
// a service can only be assumed to run at a configured null-security site
// where the sovereignty upgrades are assumed present; the upgrade itself is
// an assumption, not verified evidence and not valid in wormhole space.
func ServiceRequiresSovereigntyUpgrade(ctx context.Context, tx pgx.Tx, serviceID int64) (bool, error) {
	return SessionFor(ctx, tx).serviceRequiresSovereigntyUpgrade(ctx, serviceID)
}

func (s *SelectionSession) serviceRequiresSovereigntyUpgrade(ctx context.Context, serviceID int64) (bool, error) {
	if serviceID <= 0 {
		return false, fmt.Errorf("invalid service ID")
	}
	if entry, ok := s.sovereignties[serviceID]; ok {
		return entry.required, entry.err
	}
	var required bool
	err := s.tx.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM sde_type_attributes
		WHERE type_id=$1 AND attribute_id IN (1595,5688) AND value <> 0)`, serviceID).Scan(&required)
	s.sovereignties[serviceID] = sovereigntyCacheEntry{required: required, err: err}
	if err != nil {
		return false, err
	}
	return required, nil
}

// SaveAssumedServices replaces a user's hypothetical service fit after
// validating the entire proposal. It never asserts ESI observation or online
// state. The caller owns the transaction.
func SaveAssumedServices(ctx context.Context, tx pgx.Tx, userID, facilityID int64, serviceIDs []int64) error {
	if userID <= 0 || facilityID <= 0 || len(serviceIDs) > 8 {
		return fmt.Errorf("invalid facility or service slots")
	}
	var hullID, systemID int64
	var security float64
	err := tx.QueryRow(ctx, `SELECT f.hull_type_id,f.system_id,s.security
		FROM user_industry_facilities f JOIN sde_systems s ON s.system_id=f.system_id
		WHERE f.id=$1 AND f.user_id=$2 FOR UPDATE OF f`, facilityID, userID).
		Scan(&hullID, &systemID, &security)
	if err != nil {
		return fmt.Errorf("facility unavailable: %w", err)
	}
	band := string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(systemID)))
	hull, services, err := ServiceFitFacts(ctx, tx, hullID, serviceIDs, band)
	if err != nil {
		return err
	}
	if err := industryrules.ValidateServiceFit(hull, services); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM industry_facility_services WHERE facility_id=$1`, facilityID); err != nil {
		return err
	}
	for slot, id := range serviceIDs {
		if _, err := tx.Exec(ctx, `INSERT INTO industry_facility_services(facility_id,slot,service_type_id) VALUES($1,$2,$3)`,
			facilityID, slot, id); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE user_industry_facilities SET service_fit_mode='assumed',updated_at=now() WHERE id=$1 AND user_id=$2`, facilityID, userID)
	return err
}

func wholeServiceValue(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v < 1e12 && v == math.Trunc(v)
}
