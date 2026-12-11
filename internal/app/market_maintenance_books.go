package app

import (
	"context"
	"time"

	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// Publish the complete sell books for watched types only. A missing type in
// a completed sweep is a known empty book, not a missing snapshot.
func (app *Application) storeMaintenancePublicBooks(ctx context.Context, regionID int64, book *hubBook) error {
	types, err := app.queries.ListMarketMaintenanceRegionalTypes(ctx, regionID)
	if err != nil || len(types) == 0 {
		return err
	}
	payloads := make([]string, len(types))
	for i, typeID := range types {
		orders := make([]esi.MarketOrder, 0)
		if item := book.types[typeID]; item != nil {
			orders = make([]esi.MarketOrder, 0, len(item.sells))
			for _, order := range item.sells {
				orders = append(orders, order.viewOrder(typeID))
			}
		}
		body, err := json.Marshal(orders)
		if err != nil {
			return err
		}
		payloads[i] = string(body)
	}
	return app.queries.SaveMarketMaintenanceRegionalBooks(ctx, db.SaveMarketMaintenanceRegionalBooksParams{
		RegionID: regionID, TypeIds: types, Payloads: payloads, FetchedAt: book.sweptAt,
		NextFetch: book.sweptAt.Add(2*regionGate(regionID) + 5*time.Minute),
	})
}
