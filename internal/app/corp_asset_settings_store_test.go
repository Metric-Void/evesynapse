package app

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestCorpAssetSettingsStore(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const corp int64 = 98000001
	initial, revision, err := app.loadCorpAssetSettings(ctx, user.ID, corp)
	if err != nil || revision != 0 || initial.Enabled {
		t.Fatalf("new settings = %+v revision %d, err %v", initial, revision, err)
	}
	settings := corpAssetSettings{
		Enabled: true, Wallets: map[int64]bool{2: true},
		AllDivisions: map[string]bool{"3": true},
		Cells:        map[int64]map[string]bool{60003760: {"1": true}},
	}
	revision, err = app.saveCorpAssetSettings(ctx, user.ID, corp, revision, settings)
	if err != nil || revision != 1 {
		t.Fatalf("create revision %d: %v", revision, err)
	}
	got, gotRevision, err := app.loadCorpAssetSettings(ctx, user.ID, corp)
	if err != nil || gotRevision != 1 || !got.includesWallet(2) ||
		!got.includesHangar(corpAssetPlace{LocationID: 60003760, Division: "1"}) ||
		!got.includesHangar(corpAssetPlace{LocationID: 60008494, Division: "3"}) {
		t.Fatalf("roundtrip = %+v revision %d, err %v", got, gotRevision, err)
	}
	isolated, isolatedRevision, err := app.loadCorpAssetSettings(ctx, other.ID, corp)
	if err != nil || isolated.Enabled || isolatedRevision != 0 {
		t.Fatalf("other account = %+v revision %d, err %v", isolated, isolatedRevision, err)
	}
	got.Enabled = false
	if revision, err = app.saveCorpAssetSettings(ctx, user.ID, corp, gotRevision, got); err != nil || revision != 2 {
		t.Fatalf("update revision %d: %v", revision, err)
	}
	if _, err = app.saveCorpAssetSettings(ctx, user.ID, corp, gotRevision, settings); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stale update: %v", err)
	}
	if _, err = app.saveCorpAssetSettings(ctx, user.ID, corp, 0, settings); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("duplicate create: %v", err)
	}
	got, _, err = app.loadCorpAssetSettings(ctx, user.ID, corp)
	if err != nil || got.Enabled || !got.Wallets[2] {
		t.Fatalf("disabled settings lost choices: %+v, %v", got, err)
	}
}
