package marketmaintenance

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const (
	bookRefresh = 5 * time.Minute
	bookStale   = 20 * time.Minute
)

func granted(ch db.Character, scope string) bool {
	return slices.Contains(strings.Fields(ch.Scopes), scope)
}

// One due source per worker pass keeps this optional work bounded. The ESI
// client shares cache windows, rate limits and the error budget with other jobs.
func refresh(ctx context.Context, deps module.Deps) {
	q := deps.DB()
	if err := q.PruneMarketMaintenanceBooks(ctx); err != nil {
		logging.Errorf("market maintenance: prune books: %v", err)
		return
	}
	source, err := q.NextMarketMaintenanceSource(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		logging.Errorf("market maintenance: next source: %v", err)
		return
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	book := fetchBook(fetchCtx, deps, source)
	if err := q.SaveMarketMaintenanceBook(ctx, book); err != nil {
		logging.Errorf("market maintenance: save book: %v", err)
	}
}

func fetchBook(ctx context.Context, deps module.Deps, source db.NextMarketMaintenanceSourceRow) db.SaveMarketMaintenanceBookParams {
	book := db.SaveMarketMaintenanceBookParams{
		UserID: source.SUserID, CharacterID: source.SCharacterID, MarketID: source.SMarketID, TypeID: source.STypeID,
		Orders: "[]", NextFetch: time.Now().Add(2 * time.Minute), FetchError: "refresh",
	}
	character, err := deps.DB().GetCharacter(ctx, book.CharacterID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return book
	}
	if err != nil || character.UserID != book.UserID || !pilotCanFetch(character) {
		book.FetchError, book.NextFetch = "access", time.Now().Add(30*time.Minute)
		return book
	}
	orders, expires, err := deps.FetchStructureSellOrders(ctx, character, book.MarketID)
	if err != nil {
		var status *esi.StatusError
		if errors.As(err, &status) &&
			(status.Code == http.StatusForbidden || status.Code == http.StatusUnauthorized || status.Code == http.StatusNotFound) {
			book.FetchError, book.NextFetch = "access", time.Now().Add(30*time.Minute)
		}
		logging.Warnf("market maintenance: structure %d: %v", book.MarketID, err)
		return book
	}
	payload, err := json.Marshal(orders)
	if err != nil {
		logging.Errorf("market maintenance: encode book: %v", err)
		return book
	}
	now := time.Now()
	book.Orders = string(payload)
	book.FetchedAt = sql.NullTime{Time: now, Valid: true}
	book.FetchError = ""
	book.NextFetch = now.Add(bookRefresh)
	if expires.After(book.NextFetch) {
		book.NextFetch = expires
	}
	if granted(character, structScope) {
		old, _ := deps.DB().GetMarketMaintenanceBook(ctx, db.GetMarketMaintenanceBookParams{
			UserID: book.UserID, CharacterID: book.CharacterID, MarketID: book.MarketID,
		})
		if old.SystemID == 0 {
			if info, err := deps.FetchStructure(ctx, character, book.MarketID); err == nil {
				book.SystemID, book.LocationName = info.SolarSystemID, info.Name
			}
		}
	}
	return book
}
