package industryfac

import (
	"context"
	"fmt"

	"evesynapse/internal/industryrules"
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
	session := SessionFor(ctx, tx)
	product, err := session.selectionProduct(ctx, productID)
	if err != nil {
		return ServiceCompatibility{}, fmt.Errorf("product data unavailable: %w", err)
	}
	return session.checkServiceProductFor(ctx, serviceID, product, activityID)
}

func (s *SelectionSession) checkServiceProductFor(ctx context.Context, serviceID int64, product industryrules.Product, activityID int64) (ServiceCompatibility, error) {
	if serviceID <= 0 || product.TypeID <= 0 || activityID <= 0 {
		return ServiceCompatibility{}, fmt.Errorf("invalid service compatibility request")
	}
	details, err := s.serviceLineDetails(ctx, serviceID, activityID)
	if err != nil {
		return ServiceCompatibility{}, err
	}
	groupID, categoryID := product.GroupID, product.CategoryID
	type line struct{ matched, uncertain bool }
	lines := map[int64]*line{}
	var order []int64
	for _, detail := range details {
		if lines[detail.lineID] == nil {
			lines[detail.lineID] = &line{}
			order = append(order, detail.lineID)
		}
		if detail.kind == nil || detail.member == nil {
			lines[detail.lineID].uncertain = true
			continue
		}
		switch *detail.kind {
		case "group":
			lines[detail.lineID].matched = lines[detail.lineID].matched || *detail.member == groupID
		case "category":
			lines[detail.lineID].matched = lines[detail.lineID].matched || *detail.member == categoryID
		default:
			lines[detail.lineID].uncertain = true
		}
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

func (s *SelectionSession) serviceLineDetails(ctx context.Context, serviceID, activityID int64) ([]serviceLineDetail, error) {
	key := serviceLineKey{serviceID: serviceID, activityID: activityID}
	if entry, ok := s.serviceLines[key]; ok {
		return entry.details, entry.err
	}
	rows, err := s.tx.Query(ctx, `SELECT l.line_id,d.member_kind,d.member_id
		FROM sde_industry_installation_lines i
		JOIN sde_industry_lines l ON l.line_id=i.line_id
		LEFT JOIN sde_industry_line_details d ON d.line_id=l.line_id
		WHERE i.type_id=$1 AND l.activity_id=$2
		ORDER BY l.line_id,d.member_kind,d.member_id`, serviceID, activityID)
	if err != nil {
		s.serviceLines[key] = serviceLineCacheEntry{err: err}
		return nil, err
	}
	defer rows.Close()
	var details []serviceLineDetail
	for rows.Next() {
		var id int64
		var kind *string
		var member *int64
		if err := rows.Scan(&id, &kind, &member); err != nil {
			s.serviceLines[key] = serviceLineCacheEntry{err: err}
			return nil, err
		}
		detail := serviceLineDetail{lineID: id}
		if kind != nil {
			value := *kind
			detail.kind = &value
		}
		if member != nil {
			value := *member
			detail.member = &value
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		s.serviceLines[key] = serviceLineCacheEntry{err: err}
		return nil, err
	}
	s.serviceLines[key] = serviceLineCacheEntry{details: details}
	return details, nil
}
