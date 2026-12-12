package app

import (
	"context"
	"encoding/json"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

type corpHomeAmounts struct {
	wallet, assets           float64
	walletKnown, assetsKnown bool
	priced, stacks           int
	asOf                     time.Time
	included, incomplete     bool
}

func (app *Application) corpHomeAmounts(ctx context.Context, userID int64) corpHomeAmounts {
	var out corpHomeAmounts
	rows, err := app.queries.ListUserCorpAssetSettings(ctx, userID)
	if err != nil {
		logging.Errorf("home: corporation asset settings for user %d: %v", userID, err)
		out.incomplete = true
		return out
	}
	mine := make(map[int64]bool)
	for _, corp := range app.playerCorps(ctx, userID) {
		mine[corp] = true
	}
	note := func(t time.Time) {
		if !t.IsZero() && (out.asOf.IsZero() || t.Before(out.asOf)) {
			out.asOf = t
		}
	}
	for _, row := range rows {
		if !row.Enabled || !mine[row.CorporationID] {
			continue
		}
		var settings corpAssetSettings
		if json.Unmarshal(row.Settings, &settings) != nil {
			out.incomplete = true
			continue
		}
		settings.Enabled = true
		wantsWallet := len(settings.Wallets) > 0
		wantsAssets := len(settings.Cells) > 0 || len(settings.AllLocations) > 0 || len(settings.AllDivisions) > 0
		out.included = out.included || wantsWallet || wantsAssets
		if wantsWallet {
			snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, row.CorporationID, esi.SnapCorpWallets)
			if err != nil || !ok {
				out.incomplete = true
			} else {
				var wallets esi.CorpWallets
				if json.Unmarshal(snap.Payload, &wallets) != nil {
					out.incomplete = true
				} else {
					seen := make(map[int64]bool)
					for _, wallet := range wallets {
						if settings.includesWallet(wallet.Division) && !seen[wallet.Division] {
							seen[wallet.Division] = true
							out.wallet += wallet.Balance
							out.walletKnown = true
						}
					}
					for division, selected := range settings.Wallets {
						if selected && !seen[division] {
							out.incomplete = true
						}
					}
					note(snap.FetchedAt)
				}
			}
		}
		if !wantsAssets {
			continue
		}
		snap, ok, err := app.accountCorpSnapshotStamp(ctx, userID, row.CorporationID, esi.SnapCorpAssets)
		if err != nil || !ok {
			out.incomplete = true
			continue
		}
		params := db.HasCurrentCorpAssetFoldParams{CharacterID: snap.CharacterID, CorporationID: row.CorporationID}
		current, err := app.queries.HasCurrentCorpAssetFold(ctx, params)
		if err != nil || !current {
			out.incomplete = true
			continue
		}
		values, err := app.queries.ListCurrentCorpAssetValues(ctx, db.ListCurrentCorpAssetValuesParams(params))
		if err != nil {
			out.incomplete = true
			continue
		}
		out.assetsKnown = true
		note(snap.FetchedAt)
		for _, value := range values {
			if settings.includesHangar(corpAssetPlace{LocationID: value.LocationID, LocationType: value.LocationType, Division: value.Division}) {
				out.assets += value.EstValue
				out.priced += int(value.PricedStacks)
				out.stacks += int(value.TotalStacks)
			}
		}
	}
	return out
}
