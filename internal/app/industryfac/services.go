package industryfac

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ServiceCompatibility reports SDE line coverage only. It does not establish
// whether a service is fitted, online, or allowed in the structure's hull.
type ServiceCompatibility struct {
	MatchingLines []int64
	Unresolved    bool
}

// CheckServiceProduct determines whether one service offers a matching
// activity/product line. Type-list entries are unresolved until their
// inclusion/exclusion semantics are established; a missing line catalog is
// likewise unknown rather than evidence of incompatibility.
func CheckServiceProduct(ctx context.Context, tx pgx.Tx, serviceID, productID, activityID int64) (ServiceCompatibility, error) {
	if serviceID <= 0 || productID <= 0 || activityID <= 0 {
		return ServiceCompatibility{}, fmt.Errorf("invalid service compatibility request")
	}
	var groupID, categoryID int64
	err := tx.QueryRow(ctx, `SELECT t.group_id,g.category_id FROM sde_types t
		JOIN sde_groups g ON g.group_id=t.group_id WHERE t.type_id=$1 AND t.published=1`, productID).
		Scan(&groupID, &categoryID)
	if err != nil {
		return ServiceCompatibility{}, fmt.Errorf("product data unavailable: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT l.line_id,d.member_kind,d.member_id
		FROM sde_industry_installation_lines i
		JOIN sde_industry_lines l ON l.line_id=i.line_id
		LEFT JOIN sde_industry_line_details d ON d.line_id=l.line_id
		WHERE i.type_id=$1 AND l.activity_id=$2
		ORDER BY l.line_id,d.member_kind,d.member_id`, serviceID, activityID)
	if err != nil {
		return ServiceCompatibility{}, err
	}
	defer rows.Close()
	type line struct{ matched, uncertain bool }
	lines := map[int64]*line{}
	var order []int64
	for rows.Next() {
		var id int64
		var kind *string
		var member *int64
		if err := rows.Scan(&id, &kind, &member); err != nil {
			return ServiceCompatibility{}, err
		}
		if lines[id] == nil {
			lines[id] = &line{}
			order = append(order, id)
		}
		if kind == nil || member == nil {
			lines[id].uncertain = true
			continue
		}
		switch *kind {
		case "group":
			lines[id].matched = lines[id].matched || *member == groupID
		case "category":
			lines[id].matched = lines[id].matched || *member == categoryID
		default:
			lines[id].uncertain = true
		}
	}
	if err := rows.Err(); err != nil {
		return ServiceCompatibility{}, err
	}
	result := ServiceCompatibility{Unresolved: len(lines) == 0}
	for _, id := range order {
		entry := lines[id]
		if entry.matched {
			result.MatchingLines = append(result.MatchingLines, id)
		}
		// Even a direct match cannot rule out an explicit type-list exclusion.
		result.Unresolved = result.Unresolved || entry.uncertain
	}
	return result, nil
}
