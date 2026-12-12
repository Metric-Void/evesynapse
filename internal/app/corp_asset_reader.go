package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"github.com/jackc/pgx/v5"
)

type accountCorpSnapshot struct {
	CharacterID int64
	Payload     []byte
	FetchedAt   time.Time
}

// accountCorpSnapshotFor picks one verified snapshot for a corporation, not
// one per linked character. A different character may feed each kind.
func (app *Application) accountCorpSnapshotFor(ctx context.Context, userID, corpID int64, kind string) (accountCorpSnapshot, bool, error) {
	if !esi.CorpSnapshotNeedsProvenance(kind) || userID <= 0 || corpID <= 0 {
		return accountCorpSnapshot{}, false, nil
	}
	links, err := app.queries.ListWorkingCharacterCorporationsByUser(ctx, userID)
	if err != nil {
		return accountCorpSnapshot{}, false, err
	}
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		return accountCorpSnapshot{}, false, err
	}
	byID := make(map[int64]db.Character, len(characters))
	for _, ch := range characters {
		byID[ch.CharacterID] = ch
	}
	var best accountCorpSnapshot
	for _, link := range links {
		if link.CorporationID != corpID {
			continue
		}
		ch, ok := byID[link.CharacterID]
		if !ok {
			continue
		}
		if scope, known := kindRequiredScope(kind); known && scope != "" && !characterHasScope(ch, scope) {
			continue
		}
		if permitted, known := app.corpKindRolePermitted(ctx, ch.CharacterID, corpID, kind); known && !permitted {
			continue
		}
		access, err := app.queries.GetCorpSnapshotAccess(ctx, db.GetCorpSnapshotAccessParams{
			CharacterID: ch.CharacterID, CorporationID: corpID, Kind: kind,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return accountCorpSnapshot{}, false, err
		}
		if !access.Allowed {
			continue
		}
		snap, err := app.queries.GetVerifiedCorpSnapshot(ctx, db.GetVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true}, Kind: kind,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return accountCorpSnapshot{}, false, err
		}
		if !validAccountCorpPayload(kind, []byte(snap.Payload)) {
			continue
		}
		if best.CharacterID == 0 || snap.FetchedAt.After(best.FetchedAt) ||
			(snap.FetchedAt.Equal(best.FetchedAt) && ch.CharacterID < best.CharacterID) {
			best = accountCorpSnapshot{CharacterID: ch.CharacterID, Payload: []byte(snap.Payload), FetchedAt: snap.FetchedAt}
		}
	}
	return best, best.CharacterID != 0, nil
}

func validAccountCorpPayload(kind string, payload []byte) bool {
	var out any
	switch kind {
	case esi.SnapCorpAssets:
		out = new([]esi.Asset)
	case esi.SnapCorpWallets:
		out = new(esi.CorpWallets)
	case esi.SnapCorpDivisions:
		out = new(esi.CorpDivisions)
	case esi.SnapCorpStructures:
		out = new(esi.CorpStructures)
	case esi.SnapCorpInfo:
		out = new(esi.Corporation)
	default:
		return false
	}
	return !bytes.Equal(bytes.TrimSpace(payload), []byte("null")) && json.Unmarshal(payload, out) == nil
}
