package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	db "evesynapse/internal/db/sqlc"
	"github.com/jackc/pgx/v5"
)

// loadCorpAssetSettings returns a disabled default and revision zero when
// this account has never configured the corporation.
func (app *Application) loadCorpAssetSettings(ctx context.Context, userID, corpID int64) (corpAssetSettings, int64, error) {
	row, err := app.queries.GetUserCorpAssetSettings(ctx, db.GetUserCorpAssetSettingsParams{
		UserID: userID, CorporationID: corpID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return corpAssetSettings{}, 0, nil
	}
	if err != nil {
		return corpAssetSettings{}, 0, err
	}
	var settings corpAssetSettings
	if err := json.Unmarshal(row.Settings, &settings); err != nil {
		return corpAssetSettings{}, 0, fmt.Errorf("decode corporation asset settings: %w", err)
	}
	settings.Enabled = row.Enabled
	return settings, row.Revision, nil
}

// saveCorpAssetSettings performs an optimistic, atomic replacement. A
// pgx.ErrNoRows result means the form's revision was stale.
func (app *Application) saveCorpAssetSettings(ctx context.Context, userID, corpID, revision int64, settings corpAssetSettings) (int64, error) {
	raw, err := json.Marshal(settings)
	if err != nil {
		return 0, err
	}
	if revision == 0 {
		return app.queries.CreateUserCorpAssetSettings(ctx, db.CreateUserCorpAssetSettingsParams{
			UserID: userID, CorporationID: corpID, Enabled: settings.Enabled, Settings: raw,
		})
	}
	return app.queries.UpdateUserCorpAssetSettings(ctx, db.UpdateUserCorpAssetSettingsParams{
		UserID: userID, CorporationID: corpID, Enabled: settings.Enabled, Settings: raw, Revision: revision,
	})
}
