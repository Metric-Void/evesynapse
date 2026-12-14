package marketmaintenance

import (
	"context"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/multibuy"
	db "evesynapse/internal/db/sqlc"
)

const maxMultibuyBytes = multibuy.MaxBytes

type importError = multibuy.InputError

// Serialize target edits with imports, so the additions and the profile's
// target limit are checked against the latest committed quantities.
func (p *page) editTargets(ctx context.Context, profileID, userID int64, edit func(*db.Queries) error) error {
	return pgx.BeginFunc(ctx, p.deps.PGPool(), func(tx pgx.Tx) error {
		q := p.queries.WithTx(tx)
		if _, err := q.LockMarketMaintenanceProfile(ctx, db.LockMarketMaintenanceProfileParams{
			ID: profileID, UserID: userID,
		}); err != nil {
			return err
		}
		return edit(q)
	})
}

func (p *page) importMultibuy(ctx context.Context, profileID, userID int64, text string) error {
	types, additions, err := multibuy.Resolve(ctx, p.queries, text)
	if err != nil {
		return err
	}

	return p.editTargets(ctx, profileID, userID, func(q *db.Queries) error {
		targets, err := q.ListMarketMaintenanceTargets(ctx, db.ListMarketMaintenanceTargetsParams{ID: profileID, UserID: userID})
		if err != nil {
			return err
		}
		current := make(map[int64]int64, len(targets))
		for _, target := range targets {
			current[target.TypeID] = target.TargetQty
		}
		totalTypes := len(targets)
		for _, id := range types {
			existing, found := current[id]
			if !found {
				totalTypes++
			}
			if totalTypes > 100 {
				return importError("This import would put the profile over its 100 item type limit.")
			}
			if additions[id] > math.MaxInt64-existing {
				return importError("Adding these quantities would make a saved target too large.")
			}
			changed, err := q.SaveMarketMaintenanceTarget(ctx, db.SaveMarketMaintenanceTargetParams{
				ProfileID: profileID, UserID: userID, TypeID: id, TargetQty: existing + additions[id],
			})
			if err != nil {
				return err
			}
			if changed == 0 {
				return importError("An item is no longer available. No targets were changed.")
			}
		}
		return nil
	})
}

func (p *profileView) multibuyExports() {
	var targets, shortfalls strings.Builder
	for _, row := range p.Rows {
		if !row.ItemKnown {
			continue
		}
		if row.TargetQty > 0 {
			multibuy.WriteLine(&targets, row.Name, row.TargetQty)
			p.MissingShortfall = p.MissingShortfall || !row.MarketKnown
		}
		if row.ShortfallQty > 0 {
			multibuy.WriteLine(&shortfalls, row.Name, row.ShortfallQty)
			p.StaleShortfall = p.StaleShortfall || row.MarketPending
		}
	}
	p.MultibuyTargets = strings.TrimSuffix(targets.String(), "\n")
	p.MultibuyShortfall = strings.TrimSuffix(shortfalls.String(), "\n")
}
