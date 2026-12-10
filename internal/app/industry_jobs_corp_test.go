package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
	seedSnapshot(t, q, b.CharacterID, esi.SnapCorpIndustryJobs, esi.IndustryJobs{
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
			seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpIndustryJobs, esi.IndustryJobs{{JobID: 1, InstallerID: ch.CharacterID}})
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
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpIndustryJobs, esi.IndustryJobs{{JobID: 1, InstallerID: installer.CharacterID}})
	jobs, notes := app.myCorporationJobs(ctx, []db.Character{installer}, map[int64]db.Character{installer.CharacterID: installer})
	if len(jobs) != 0 || len(notes) != 1 {
		t.Fatalf("another account supplied private corporation data: jobs %v notes %v", jobs, notes)
	}
}
