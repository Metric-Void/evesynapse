package industryfac

import (
	"context"
	"fmt"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/industryrules"
	"github.com/jackc/pgx/v5"
)

// RigCatalog resolves SDE source filters, dogma effect percentages and
// security multipliers for exact fitted rig IDs. The transaction must provide
// a consistent SDE snapshot; the result does not validate the fitting.
func RigCatalog(ctx context.Context, tx pgx.Tx, rigIDs []int64, band string) ([]industryrules.Modifier, error) {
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
	q := db.New(tx)
	sdeSources, err := q.ListSDEIndustryModifiersForTypes(ctx, rigIDs)
	if err != nil {
		return nil, err
	}
	sdeEffects, err := q.ListSDEIndustryEffectBonusesForTypes(ctx, rigIDs)
	if err != nil {
		return nil, err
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
			return nil, fmt.Errorf("industry filter member has no filter")
		}
		switch member.MemberKind {
		case "group":
			filter.Groups[member.MemberID] = true
		case "category":
			filter.Categories[member.MemberID] = true
		default:
			return nil, fmt.Errorf("unsupported industry filter member")
		}
	}
	sources := make([]industryrules.Source, 0, len(sdeSources))
	found := make(map[int64]bool)
	for _, s := range sdeSources {
		found[s.TypeID] = true
		sources = append(sources, industryrules.Source{RigID: s.TypeID, Activity: s.Activity, Dimension: s.Dimension, AttributeID: s.AttributeID, FilterID: s.FilterID})
	}
	for id := range requested {
		if !found[id] {
			return nil, fmt.Errorf("rig %d has no SDE modifier sources", id)
		}
	}
	effects := make([]industryrules.Effect, 0, len(sdeEffects))
	for _, e := range sdeEffects {
		effects = append(effects, industryrules.Effect{
			Source:   industryrules.Source{RigID: e.TypeID, Activity: e.Activity, Dimension: e.Dimension, AttributeID: e.AttributeID, FilterID: e.FilterID},
			EffectID: e.EffectID, ModifyingAttr: e.ModifyingAttr, Function: e.Func, Operation: e.Operation, Percent: e.Value,
		})
	}
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(a.value, t.default_value)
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
