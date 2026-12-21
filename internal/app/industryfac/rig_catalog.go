package industryfac

import (
	"context"
	"fmt"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/industryrules"
	"github.com/jackc/pgx/v5"
)

// knownNonIndustryRigEffect lists the SDE effect names of structure rigs that
// provide no manufacturing or reaction industry modifiers. These are real
// effect names from the stored SDE (combat, reprocessing, moon drilling,
// service fuel and conversion rigs). A rig is neutral only when every
// non-rigSlot effect it carries is positively identified here.
func knownNonIndustryRigEffect(name string) bool {
	switch name {
	case "structureRigAoeVelocityBonusSingleTargetMissiles",
		"structureRigVelocityBonusSingleTargetMissiles",
		"structureRigNeutralizerMaxRangeFalloffEffectiveness",
		"structureRigNeutralizerCapacitorNeed",
		"structureRigEWMaxRangeFalloff",
		"structureRigEWCapacitorNeed",
		"structureRigMaxTargets",
		"structureRigSensorResolution",
		"structureRigExplosionRadiusBonusAoEMissiles",
		"structureRigVelocityBonusAoeMissiles",
		"structureRigPDBmaxRange",
		"structureRigPDBCapacitorNeed",
		"structureRigDoomsdayDamageLoss",
		"structureRigDoomsdayTargetAmountBonus",
		"citadelServiceFuelBonus",
		"structureCombatRigSecurityModification",
		"structureReprocessingRigSecurityModification",
		"structureRigAsteroidOreYield",
		"structureRigMoonOreYield",
		"structureRigIceYield",
		"engComplexServiceFuelBonus",
		"rigMoonSpewVolBonus",
		"rigMoonSpewRadBonus",
		"rigMoonFractureDelay",
		"rigMoonAsteroidDecayBonus",
		"refineryServiceFuelBonus",
		"structureRigMaxTargetRange",
		"structureConversionRigBasicBonuses":
		return true
	}
	return false
}

// classifyNeutralRigs returns the rig IDs that are positively known to be
// valid non-industry rigs: they carry the rigSlot effect, have at least one
// non-rigSlot effect, every non-rigSlot effect is on the known non-industry
// allowlist, and each non-rigSlot effect has stored dogma modifier facts with
// both modified and modifying attributes. Missing SDE metadata fails closed,
// never neutral.
func classifyNeutralRigs(ctx context.Context, q RigFamilyQueryer, rigIDs []int64) (map[int64]bool, error) {
	neutral := make(map[int64]bool, len(rigIDs))
	if len(rigIDs) == 0 {
		return neutral, nil
	}
	rows, err := q.Query(ctx, `SELECT e.type_id,e.effect_id,COALESCE(ef.name,''),
		COUNT(CASE WHEN em.modified_attr > 0 AND em.modifying_attr > 0 THEN 1 END)
		FROM sde_type_effects e
		LEFT JOIN sde_effects ef ON ef.effect_id=e.effect_id
		LEFT JOIN sde_effect_modifiers em ON em.effect_id=e.effect_id
		WHERE e.type_id = ANY($1::bigint[])
		GROUP BY e.type_id,e.effect_id,ef.name
		ORDER BY e.type_id,e.effect_id`, rigIDs)
	if err != nil {
		return nil, err
	}
	type rigFacts struct {
		hasRigSlot   bool
		nonSlot      int
		allKnown     bool
		factsMissing bool
	}
	byRig := make(map[int64]*rigFacts, len(rigIDs))
	for rows.Next() {
		var id, effectID, facts int64
		var name string
		if err := rows.Scan(&id, &effectID, &name, &facts); err != nil {
			rows.Close()
			return nil, err
		}
		f := byRig[id]
		if f == nil {
			f = &rigFacts{allKnown: true}
			byRig[id] = f
		}
		if effectID == 2663 {
			f.hasRigSlot = true
			continue
		}
		f.nonSlot++
		if !knownNonIndustryRigEffect(name) {
			f.allKnown = false
		}
		if facts <= 0 {
			f.factsMissing = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, id := range rigIDs {
		if f := byRig[id]; f != nil && f.hasRigSlot && f.nonSlot > 0 && f.allKnown && !f.factsMissing {
			neutral[id] = true
		}
	}
	return neutral, nil
}

// RigCatalog resolves SDE source filters, dogma effect percentages and
// security multipliers for exact fitted rig IDs. The transaction must provide
// a consistent SDE snapshot; the result does not validate the fitting.
func RigCatalog(ctx context.Context, tx pgx.Tx, rigIDs []int64, band string) ([]industryrules.Modifier, error) {
	return SessionFor(ctx, tx).rigCatalog(ctx, rigIDs, band)
}

func (s *SelectionSession) rigCatalog(ctx context.Context, rigIDs []int64, band string) ([]industryrules.Modifier, error) {
	canonical, ok := canonicalSecurityBand(band)
	if !ok {
		return nil, fmt.Errorf("unknown security band")
	}
	var securityAttr int64
	switch canonical {
	case "high":
		securityAttr = 2355
	case "low":
		securityAttr = 2356
	case "null", "wh":
		securityAttr = 2357
	default:
		return nil, fmt.Errorf("unknown security band")
	}
	requested := make(map[int64]bool, len(rigIDs))
	for _, id := range rigIDs {
		if id <= 0 || requested[id] {
			return nil, fmt.Errorf("invalid or duplicate rig ID")
		}
		requested[id] = true
	}
	if len(rigIDs) == 0 {
		return nil, nil
	}
	key := rigCatalogKey{band: canonical, rigs: joinInt64s(rigIDs)}
	if entry, ok := s.rigCatalogs[key]; ok {
		if entry.modifiers == nil {
			return nil, entry.err
		}
		modifiers := make([]industryrules.Modifier, len(entry.modifiers))
		copy(modifiers, entry.modifiers)
		return modifiers, entry.err
	}
	modifiers, err := s.loadRigCatalog(ctx, rigIDs, securityAttr)
	s.rigCatalogs[key] = rigCatalogCacheEntry{modifiers: modifiers, err: err}
	return modifiers, err
}

func (s *SelectionSession) loadRigCatalog(ctx context.Context, rigIDs []int64, securityAttr int64) ([]industryrules.Modifier, error) {
	q := db.New(s.tx)
	sdeSources, err := q.ListSDEIndustryModifiersForTypes(ctx, rigIDs)
	if err != nil {
		return nil, err
	}
	sdeEffects, err := q.ListSDEIndustryEffectBonusesForTypes(ctx, rigIDs)
	if err != nil {
		return nil, err
	}
	filters, err := s.industryFilterMap(ctx, q)
	if err != nil {
		return nil, err
	}
	sources := make([]industryrules.Source, 0, len(sdeSources))
	found := make(map[int64]bool)
	for _, s := range sdeSources {
		found[s.TypeID] = true
		sources = append(sources, industryrules.Source{RigID: s.TypeID, Activity: s.Activity, Dimension: s.Dimension, AttributeID: s.AttributeID, FilterID: s.FilterID})
	}
	var missing []int64
	for _, id := range rigIDs {
		if !found[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		// A rig absent from sde_industry_modifiers may be a positively known
		// non-industry rig (for example a reprocessing or combat rig) that
		// contributes no industry modifiers. Unknown effects or missing dogma
		// facts fail closed; missing industry metadata (such as dropped
		// modifier rows for a reactor rig) is never treated as neutral.
		neutral, err := classifyNeutralRigs(ctx, s.tx, missing)
		if err != nil {
			return nil, err
		}
		for _, id := range missing {
			if !neutral[id] {
				return nil, fmt.Errorf("rig %d has no SDE modifier sources", id)
			}
		}
	}
	effects := make([]industryrules.Effect, 0, len(sdeEffects))
	for _, e := range sdeEffects {
		effects = append(effects, industryrules.Effect{
			Source:   industryrules.Source{RigID: e.TypeID, Activity: e.Activity, Dimension: e.Dimension, AttributeID: e.AttributeID, FilterID: e.FilterID},
			EffectID: e.EffectID, ModifyingAttr: e.ModifyingAttr, Function: e.Func, Operation: e.Operation, Percent: e.Value,
		})
	}
	rows, err := s.tx.Query(ctx, `SELECT id, COALESCE(a.value, t.default_value)
		FROM unnest($1::bigint[]) AS id
		JOIN sde_attribute_types t ON t.attribute_id=$2
		LEFT JOIN sde_type_attributes a ON a.type_id=id AND a.attribute_id=t.attribute_id`, rigIDs, securityAttr)
	if err != nil {
		return nil, err
	}
	security := make(map[int64]float64, len(rigIDs))
	for rows.Next() {
		var id int64
		var value float64
		if err := rows.Scan(&id, &value); err != nil {
			rows.Close()
			return nil, err
		}
		security[id] = value
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return industryrules.ResolveDogma(sources, effects, filters, security)
}

func (s *SelectionSession) industryFilterMap(ctx context.Context, q *db.Queries) (map[int64]*industryrules.Filter, error) {
	if s.industryFiltersLoaded {
		return s.industryFilters, s.industryFiltersErr
	}
	sdeFilters, err := q.ListSDEIndustryFilters(ctx)
	if err != nil {
		return nil, err
	}
	sdeMembers, err := q.ListSDEIndustryFilterMembers(ctx)
	if err != nil {
		return nil, err
	}
	filters := make(map[int64]*industryrules.Filter, len(sdeFilters))
	for _, f := range sdeFilters {
		filters[f.FilterID] = &industryrules.Filter{Groups: map[int64]bool{}, Categories: map[int64]bool{}}
	}
	for _, member := range sdeMembers {
		filter := filters[member.FilterID]
		if filter == nil {
			err := fmt.Errorf("industry filter member has no filter")
			s.industryFiltersErr = err
			s.industryFiltersLoaded = true
			return nil, err
		}
		switch member.MemberKind {
		case "group":
			filter.Groups[member.MemberID] = true
		case "category":
			filter.Categories[member.MemberID] = true
		default:
			err := fmt.Errorf("unsupported industry filter member")
			s.industryFiltersErr = err
			s.industryFiltersLoaded = true
			return nil, err
		}
	}
	s.industryFilters = filters
	s.industryFiltersLoaded = true
	return filters, nil
}
