package app

import (
	"context"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestIndustryJobsContractIsAccountScoped(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	otherUser, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	installer := seedCharacter(t, q, user.ID, fixtureCharA, "Installer")
	reader := seedCharacter(t, q, user.ID, fixtureCharB, "Linked director")
	foreign := seedCharacter(t, q, otherUser.ID, fixtureMember, "Other account")
	for _, ch := range []db.Character{installer, reader, foreign} {
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
			CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedSnapshot(t, q, installer.CharacterID, esi.SnapIndustryJobs, `[]`)
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpIndustryJobs, esi.IndustryJobs{
		{JobID: 1, InstallerID: installer.CharacterID, ActivityID: 11, Status: "active"},
		{JobID: 2, InstallerID: foreign.CharacterID, ActivityID: 11, Status: "active"},
	})
	seedSnapshot(t, q, foreign.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 3, InstallerID: foreign.CharacterID, ActivityID: 11, Status: "active"},
	})
	cookie := sessionCookie(t, app, user.ID, installer.CharacterID, installer.Name)
	authed, err := app.sessions.Load(ctx, cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	jobs := app.IndustryJobs(authed, []int64{installer.CharacterID, foreign.CharacterID})
	if len(jobs.ByCharacter[installer.CharacterID]) != 1 || !jobs.Loaded[installer.CharacterID] {
		t.Fatalf("linked out-of-scope reader's jobs missing: %+v", jobs)
	}
	if _, ok := jobs.ByCharacter[foreign.CharacterID]; ok {
		t.Fatal("caller selected an installer belonging to another account")
	}
	anon, err := app.sessions.Load(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if jobs := app.IndustryJobs(anon, []int64{installer.CharacterID}); len(jobs.ByCharacter) != 0 {
		t.Fatal("anonymous caller read private jobs")
	}
}
