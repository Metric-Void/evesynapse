package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestMyJobsIncludesCorporationInstallers(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := seedCharacter(t, q, user.ID, fixtureCharA, "Installer")
	b := seedCharacter(t, q, user.ID, fixtureCharB, "Factory manager")
	a.Scopes = "esi-industry.read_character_jobs.v1"
	b.Scopes = "esi-industry.read_corporation_jobs.v1"
	for _, ch := range []db.Character{a, b} {
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
			CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		seedSnapshot(t, q, ch.CharacterID, esi.SnapSkills, esi.Skills{})
	}
	seedSnapshot(t, q, b.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Factory_Manager"}})
	job := func(id, installer int64, status string, cost float64) esi.IndustryJob {
		return esi.IndustryJob{
			JobID: id, InstallerID: installer, ActivityID: 1, Status: status, Cost: cost,
			FacilityID: 60003760, BlueprintTypeID: 587, ProductTypeID: 587,
			StartDate: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
			EndDate:   time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		}
	}
	seedSnapshot(t, q, a.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		job(1, a.CharacterID, "active", 10),
		job(2, a.CharacterID, "active", 20), // Also in the corporation list.
	})
	seedSnapshot(t, q, b.CharacterID, esi.SnapIndustryJobs, `[]`)
	corpJob := job(3, a.CharacterID, "active", 30)
	corpJob.FacilityID, corpJob.LocationID = 12345, 60003760
	seedVerifiedCorpJobs(t, q, b.CharacterID, fixtureCorpA, esi.IndustryJobs{
		job(2, a.CharacterID, "delivered", 20),
		corpJob,
		job(4, b.CharacterID, "active", 40),
		job(5, fixtureMember, "active", 50), // Never show a coworker's jobs.
	})

	// Selecting A may read through linked B, even though B is outside the
	// selected installer scope. A's missing corporation scope is not a gap.
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/industry/jobs/?scope=%d&job=3", a.CharacterID), nil)
	view := app.buildJobsView(ctx, req, []db.Character{a, b})
	if len(view.Rows) != 3 || view.Tiles[0].Value != "2" || len(view.Notes) != 0 {
		t.Fatalf("merged jobs: rows %d running %q notes %v", len(view.Rows), view.Tiles[0].Value, view.Notes)
	}
	byID := map[int64]jobListRow{}
	for _, row := range view.Rows {
		byID[row.JobID] = row
	}
	if byID[1].Corporation || !byID[2].Corporation || byID[2].State != "delivered" || !byID[3].Corporation {
		t.Fatalf("deduplication/source/state: %+v", byID)
	}
	if len(view.Pilots) != 1 || view.Pilots[0].Slots[0].Used != 2 {
		t.Fatalf("corporation jobs not counted against installer slots: %+v", view.Pilots)
	}
	if len(view.Facilities) != 1 || view.Facilities[0].ID != 60003760 || view.Insp == nil || !view.Insp.Row.Corporation {
		t.Fatalf("corporation location/inspector: facilities %+v inspector %+v", view.Facilities, view.Insp)
	}
	view = app.buildJobsView(ctx, httptest.NewRequest(http.MethodGet, "/industry/jobs/?scope=all", nil), []db.Character{a, b})
	if len(view.Rows) != 4 {
		t.Fatalf("all linked installers: got %d jobs, want 4", len(view.Rows))
	}
	cookie := sessionCookie(t, app, user.ID, a.CharacterID, a.Name)
	code, body := getPage(t, app, cookie, fmt.Sprintf("/industry/jobs/?scope=%d&job=3", a.CharacterID))
	if code != http.StatusOK {
		t.Fatalf("render merged jobs: status %d", code)
	}
	mustContain(t, "corporation job page", body, "Corporation</small>", "Installed for", "My Jobs")

	// Revoking the reader's role must hide its old cached corporation data.
	seedSnapshot(t, q, b.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{})
	view = app.buildJobsView(ctx, req, []db.Character{a, b})
	if len(view.Rows) != 2 || len(view.Notes) == 0 {
		t.Fatalf("revoked access resurrected cached jobs: rows %d notes %v", len(view.Rows), view.Notes)
	}
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("page made %d outbound calls", got)
	}
}

func TestMyCorporationJobsAccessStates(t *testing.T) {
	for _, tc := range []struct {
		name, scopes, state, detail, note string
	}{
		{"missing-scope", "esi-industry.read_character_jobs.v1", "", "", "esi-industry.read_corporation_jobs.v1"},
		{"role-refused", "esi-industry.read_corporation_jobs.v1", fetchStateRoleMissing, "Factory Manager or Director", "Factory Manager"},
		{"login-refused", "esi-industry.read_corporation_jobs.v1", fetchStateError, unauthorizedDetailPrefix + ": sign in again", unauthorizedDetailPrefix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _, q := buildCorpTestApp(t, &countingTransport{})
			ctx := context.Background()
			user, err := q.CreateUser(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ch := seedCharacter(t, q, user.ID, fixtureCharA, "Installer")
			ch.Scopes = tc.scopes
			if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
			seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{{JobID: 1, InstallerID: ch.CharacterID}})
			if tc.state != "" {
				app.recordCorpFetchState(ctx, ch.CharacterID, esi.SnapCorpIndustryJobs, tc.state, tc.detail)
			}
			jobs, notes := app.myCorporationJobs(ctx, []db.Character{ch}, map[int64]db.Character{ch.CharacterID: ch})
			if len(jobs) != 0 || len(notes) != 1 || !strings.Contains(notes[0], tc.note) {
				t.Fatalf("access state: jobs %v notes %v", jobs, notes)
			}
		})
	}
}

type industryCorpTransport struct {
	calls atomic.Int64
}

func (s *industryCorpTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Path, "/industry/jobs/") || req.URL.Query().Get("include_completed") != "true" {
		return nil, fmt.Errorf("unexpected ESI request: %s", req.URL)
	}
	s.calls.Add(1)
	id := 1
	if req.URL.Query().Get("page") == "2" {
		id = 2
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": {"application/json"}, "X-Pages": {"2"},
			"Expires": {time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)},
		},
		Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`[{"job_id":%d,"installer_id":90000001,"location_id":60003760,"status":"active"}]`, id))),
	}, nil
}

func TestCorporationJobsWorkerPaginationAndRoles(t *testing.T) {
	for _, role := range []string{"Factory_Manager", "Director", ""} {
		t.Run("role="+role, func(t *testing.T) {
			transport := &industryCorpTransport{}
			app, _, q := buildCorpTestApp(t, transport)
			ctx := context.Background()
			user, err := q.CreateUser(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ch := seedCharacter(t, q, user.ID, fixtureCharA, "Installer")
			if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			roles := []string{}
			if role != "" {
				roles = append(roles, role)
			}
			seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: roles})
			got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs)
			if role == "" {
				if got != corpFetchRoleMissing || transport.calls.Load() != 0 {
					t.Fatalf("missing role: outcome %v calls %d", got, transport.calls.Load())
				}
				return
			}
			var jobs esi.IndustryJobs
			if got != corpFetchOK || !app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapCorpIndustryJobs, &jobs) || len(jobs) != 2 || jobs[1].LocationID != 60003760 {
				t.Fatalf("paginated snapshot: outcome %v jobs %+v", got, jobs)
			}
			before := transport.calls.Load()
			if before != 2 {
				t.Fatalf("pagination made %d requests, want 2", before)
			}
			app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs)
			if transport.calls.Load() != before {
				t.Fatal("fresh corporation jobs were fetched again")
			}
		})
	}
}

func TestMyJobDeduplicationUsesNewestSnapshot(t *testing.T) {
	now := time.Now()
	old := scopedJob{IndustryJob: esi.IndustryJob{JobID: 1, Status: "active", Cost: 10}, fetchedAt: now}
	newer := scopedJob{IndustryJob: esi.IndustryJob{JobID: 1, Status: "delivered", Cost: 20}, fetchedAt: now.Add(time.Minute)}
	old.corporation = true
	for _, order := range [][]scopedJob{{old, newer}, {newer, old}} {
		var jobs []scopedJob
		seen := map[int64]int{}
		for _, job := range order {
			jobs = appendMyJob(jobs, seen, job)
		}
		if len(jobs) != 1 || jobs[0].Status != "delivered" || jobs[0].Cost != 20 || !jobs[0].corporation {
			t.Fatalf("duplicate jobs: %+v", jobs)
		}
	}
}

func TestMyCorporationJobsDoesNotBorrowAnotherAccountsAccess(t *testing.T) {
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
	reader := seedCharacter(t, q, otherUser.ID, fixtureCharB, "Unrelated director")
	installer.Scopes = "esi-industry.read_corporation_jobs.v1"
	for _, ch := range []db.Character{installer, reader} {
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
			CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedSnapshot(t, q, installer.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{})
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedVerifiedCorpJobs(t, q, reader.CharacterID, fixtureCorpA, esi.IndustryJobs{{JobID: 1, InstallerID: installer.CharacterID}})
	jobs, notes := app.myCorporationJobs(ctx, []db.Character{installer}, map[int64]db.Character{installer.CharacterID: installer})
	if len(jobs) != 0 || len(notes) != 1 {
		t.Fatalf("another account supplied private corporation data: jobs %v notes %v", jobs, notes)
	}
}

func TestMyCorporationJobsRequiresCurrentProvenance(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Reader")
	ch.Scopes = "esi-industry.read_corporation_jobs.v1"
	setCorp := func(id int64) {
		t.Helper()
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
			CharacterID: ch.CharacterID, CorporationID: id, UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []scopedJob {
		t.Helper()
		jobs, _ := app.myCorporationJobs(ctx, []db.Character{ch}, map[int64]db.Character{ch.CharacterID: ch})
		return jobs
	}
	setCorp(fixtureCorpA)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpIndustryJobs, esi.IndustryJobs{{JobID: 1, InstallerID: ch.CharacterID}})
	if len(read()) != 0 {
		t.Fatal("unscoped legacy snapshot was accepted")
	}
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{{JobID: 2, InstallerID: ch.CharacterID}})
	if len(read()) != 1 {
		t.Fatal("verified snapshot was not accepted")
	}
	mapping, err := q.GetCharacterCorporation(ctx, ch.CharacterID)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, MembershipGeneration: mapping.MembershipGeneration,
		Kind: esi.SnapCorpIndustryJobs, Allowed: false, CheckedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if len(read()) != 0 {
		t.Fatal("denied access resurrected a verified snapshot")
	}
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{{JobID: 3, InstallerID: ch.CharacterID}})
	if len(read()) != 1 {
		t.Fatal("newly verified access was not restored")
	}
	setCorp(fixtureCorpA + 1)
	if len(read()) != 0 {
		t.Fatal("snapshot survived corporation move")
	}
	setCorp(fixtureCorpA)
	if len(read()) != 0 {
		t.Fatal("snapshot survived leaving and returning")
	}
}

func TestPipelineCorporationJobsIncludesAuthorizedCoworker(t *testing.T) {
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
	reader := seedCharacter(t, q, user.ID, fixtureCharA, "Factory manager")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`,
		"esi-industry.read_corporation_jobs.v1", reader.CharacterID); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: reader.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Factory_Manager"}})
	seedVerifiedCorpJobs(t, q, reader.CharacterID, fixtureCorpA, esi.IndustryJobs{
		{JobID: 17, InstallerID: fixtureMember, ActivityID: 1, Status: "active"},
		{JobID: 18, InstallerID: fixtureMember, ActivityID: 1, Status: "active"},
	})
	jobs, _, ok, err := app.pipelineCorporationJobs(ctx, user.ID, fixtureCorpA)
	if err != nil || !ok || len(jobs) != 2 || jobs[0].InstallerID != fixtureMember {
		t.Fatalf("authorized book: %+v %v %v", jobs, ok, err)
	}
	if jobs, _, ok, err := app.pipelineCorporationJobs(ctx, other.ID, fixtureCorpA); err != nil || ok || len(jobs) != 0 {
		t.Fatalf("foreign account read: %+v %v %v", jobs, ok, err)
	}
	cookie := sessionCookie(t, app, user.ID, reader.CharacterID, reader.Name)
	code, body := getPage(t, app, cookie, "/industry/pipelines/hangars/")
	if code != http.StatusOK || !strings.Contains(body, fmt.Sprintf("Pilot #%d", fixtureMember)) {
		t.Fatalf("corporate installer choices %d %s", code, body)
	}
	form := url.Values{"source": {"jobs"}, "revision": {"1"}, "owner_kind": {"corporation"},
		"owner_id": {fmt.Sprint(fixtureCorpA)}, "installer": {fmt.Sprint(fixtureMember)},
		"visible_job": {"17", "18"}, "included_job": {"17"}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/hangars/", form); code != http.StatusSeeOther {
		t.Fatalf("select coworker %d %s", code, body)
	}
	selected, err := app.pipelineSelectedJobs(ctx, user.ID)
	if err != nil || !selected.Complete || len(selected.Jobs) != 1 || selected.Jobs[0].JobID != 17 || selected.Jobs[0].InstallerID != fixtureMember ||
		!selected.Jobs[0].Corporate || !selected.Jobs[0].SnapshotCorporate {
		t.Fatalf("selected coworker jobs %+v: %v", selected, err)
	}
	form.Set("revision", "2")
	form.Set("installer", "99999999")
	if code, _ := postForm(t, app, cookie, "/industry/pipelines/hangars/", form); code != http.StatusBadRequest {
		t.Fatalf("unseen coworker accepted: %d", code)
	}
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{})
	selected, err = app.pipelineSelectedJobs(ctx, user.ID)
	if err != nil || selected.Complete || len(selected.Jobs) != 0 {
		t.Fatalf("revoked corporate source %+v: %v", selected, err)
	}
}

func TestPipelineSelectedJobsDeduplicatesSelectedSources(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-industry.read_character_jobs.v1 esi-industry.read_corporation_jobs.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{{JobID: 1, InstallerID: ch.CharacterID, Status: "active"}})
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{{JobID: 1, InstallerID: ch.CharacterID, Status: "ready"}})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2),($1,'corporation',$3,$2)`, user.ID, ch.CharacterID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedJobs(ctx, user.ID)
	if err != nil || !got.Complete || len(got.Jobs) != 1 || got.Jobs[0].Status != "ready" ||
		!got.Jobs[0].Corporate || !got.Jobs[0].SnapshotCorporate || got.Jobs[0].OwnerID != fixtureCorpA {
		t.Fatalf("deduplicated jobs %+v: %v", got, err)
	}
}
