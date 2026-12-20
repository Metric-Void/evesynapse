package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

const (
	provScopeAssets = "esi-assets.read_corporation_assets.v1"
	provScopeJobs   = "esi-industry.read_corporation_jobs.v1"
	provScopeChar   = "esi-industry.read_character_jobs.v1"
)

type provPage struct {
	status  int
	body    string
	etag    string
	expires time.Time
}

type provRequest struct {
	path        string
	rawQuery    string
	ifNoneMatch string
	page        int
}

type provEndpoint struct {
	mu       sync.Mutex
	pages    map[int]provPage
	xPages   int
	hook     func(req *http.Request, page int)
	requests []provRequest
}

func (e *provEndpoint) setPages(pages map[int]provPage, xPages int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pages = pages
	e.xPages = xPages
}

func (e *provEndpoint) setHook(hook func(req *http.Request, page int)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hook = hook
}

func (e *provEndpoint) recorded() []provRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]provRequest(nil), e.requests...)
}

func (e *provEndpoint) respond(req *http.Request, page int) (*http.Response, error) {
	e.mu.Lock()
	hook := e.hook
	e.mu.Unlock()
	if hook != nil {
		hook(req, page)
	}
	e.mu.Lock()
	e.requests = append(e.requests, provRequest{
		path: req.URL.Path, rawQuery: req.URL.RawQuery,
		ifNoneMatch: req.Header.Get("If-None-Match"), page: page,
	})
	pg, ok := e.pages[page]
	if !ok {
		pg = provPage{body: "[]"}
	}
	xPages := e.xPages
	e.mu.Unlock()

	status := pg.status
	if status == 0 {
		status = http.StatusOK
	}
	body := pg.body
	if status == http.StatusOK && pg.etag != "" && req.Header.Get("If-None-Match") == pg.etag {
		status, body = http.StatusNotModified, ""
	}
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	exp := pg.expires
	if exp.IsZero() {
		exp = time.Now().UTC().Add(time.Hour)
	}
	h.Set("Expires", exp.UTC().Format(http.TimeFormat))
	if pg.etag != "" {
		h.Set("ETag", pg.etag)
	}
	if xPages > 0 {
		h.Set("X-Pages", strconv.Itoa(xPages))
	}
	return &http.Response{
		StatusCode: status, Header: h,
		Body: io.NopCloser(strings.NewReader(body)), Request: req,
	}, nil
}

type provTransport struct {
	assets       *provEndpoint
	jobs         *provEndpoint
	personalJobs *provEndpoint
}

func (s *provTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	path := req.URL.Path
	page := 1
	if p := req.URL.Query().Get("page"); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			page = n
		}
	}
	switch {
	case strings.HasPrefix(path, "/corporations/") && strings.HasSuffix(path, "/assets/") && s.assets != nil:
		return s.assets.respond(req, page)
	case strings.HasPrefix(path, "/corporations/") && strings.HasSuffix(path, "/industry/jobs/") && s.jobs != nil:
		return s.jobs.respond(req, page)
	case strings.HasPrefix(path, "/characters/") && strings.HasSuffix(path, "/industry/jobs/") && s.personalJobs != nil:
		return s.personalJobs.respond(req, page)
	default:
		return nil, fmt.Errorf("unexpected ESI request: %s?%s", path, req.URL.RawQuery)
	}
}

func provAssetsBody(ids ...int64) string {
	items := make([]esi.Asset, 0, len(ids))
	for _, id := range ids {
		items = append(items, esi.Asset{
			ItemID: id, TypeID: 34, Quantity: 1,
			LocationID: 60003760, LocationType: "station", LocationFlag: "CorpSAG1",
		})
	}
	raw, _ := json.Marshal(items)
	return string(raw)
}

func provJobsBody(ids ...int64) string {
	jobs := make(esi.IndustryJobs, 0, len(ids))
	for _, id := range ids {
		jobs = append(jobs, esi.IndustryJob{
			JobID: id, InstallerID: fixtureCharA, ActivityID: 1, Status: "active",
			LocationID: 60003760, BlueprintTypeID: 587, ProductTypeID: 587, Runs: 1,
		})
	}
	raw, _ := json.Marshal(jobs)
	return string(raw)
}

func provSeedChar(t *testing.T, app *Application, q *db.Queries, userID, charID, corpID int64, roles, scopes string) db.Character {
	t.Helper()
	ctx := context.Background()
	ch := seedCharacter(t, q, userID, charID, fmt.Sprintf("Pilot %d", charID))
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`, scopes, charID); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: charID, CorporationID: corpID, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	var roleList []string
	if strings.TrimSpace(roles) != "" {
		roleList = strings.Fields(roles)
	}
	seedSnapshot(t, q, charID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: roleList})
	ch, err := q.GetCharacter(ctx, charID)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func provExpire(t *testing.T, app *Application, charID int64, kind string) {
	t.Helper()
	tag, err := app.pool.Exec(context.Background(),
		`UPDATE character_snapshots SET cached_until = now() - interval '1 minute' WHERE character_id=$1 AND kind=$2`,
		charID, kind)
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("expire %s for %d: updated %d rows", kind, charID, tag.RowsAffected())
	}
}

func provVerified(t *testing.T, q *db.Queries, charID, corpID int64, kind string) db.GetVerifiedCorpSnapshotRow {
	t.Helper()
	snap, err := q.GetVerifiedCorpSnapshot(context.Background(), db.GetVerifiedCorpSnapshotParams{
		CharacterID: charID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true}, Kind: kind,
	})
	if err != nil {
		t.Fatalf("verified %s snapshot for %d: %v", kind, charID, err)
	}
	return snap
}

func provAccess(t *testing.T, q *db.Queries, charID, corpID int64, kind string) db.GetCorpSnapshotAccessRow {
	t.Helper()
	row, err := q.GetCorpSnapshotAccess(context.Background(), db.GetCorpSnapshotAccessParams{
		CharacterID: charID, CorporationID: corpID, Kind: kind,
	})
	if err != nil {
		t.Fatalf("access %s for %d: %v", kind, charID, err)
	}
	return row
}

func provCount(t *testing.T, app *Application, query string, args ...any) int {
	t.Helper()
	var n int
	if err := app.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query: %v", err)
	}
	return n
}

func provSeedVerified(t *testing.T, q *db.Queries, charID, corpID int64, kind, payload string, allowed bool) {
	t.Helper()
	ctx := context.Background()
	mapping, err := q.GetCharacterCorporation(ctx, charID)
	if err != nil || mapping.CorporationID != corpID {
		t.Fatalf("mapping for %d: %+v %v", charID, mapping, err)
	}
	now := time.Now().UTC()
	n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: charID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true},
		MembershipGeneration: mapping.MembershipGeneration, Kind: kind, Payload: payload,
		FetchedAt: now, CachedUntil: sql.NullTime{Time: now.Add(24 * time.Hour), Valid: true},
	})
	if err != nil || n != 1 {
		t.Fatalf("seed verified %s: n=%d err=%v", kind, n, err)
	}
	if allowed {
		if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
			CharacterID: charID, CorporationID: corpID, MembershipGeneration: mapping.MembershipGeneration,
			Kind: kind, Allowed: true, CheckedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCorpProvenancePagedFetch304AndEmpty(t *testing.T) {
	assets, jobs := &provEndpoint{}, &provEndpoint{}
	transport := &provTransport{assets: assets, jobs: jobs}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets+" "+provScopeJobs)

	assets.setPages(map[int]provPage{
		1: {body: provAssetsBody(1), etag: `"a1"`},
		2: {body: provAssetsBody(2), etag: `"a2"`},
	}, 2)
	jobs.setPages(map[int]provPage{
		1: {body: provJobsBody(101), etag: `"j1"`},
		2: {body: provJobsBody(102), etag: `"j2"`},
	}, 2)

	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
		t.Fatalf("assets fetch = %v, want ok", got)
	}
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("jobs fetch = %v, want ok", got)
	}
	assetReqs := assets.recorded()
	if len(assetReqs) != 2 || assetReqs[0].page != 1 || assetReqs[1].page != 2 ||
		assetReqs[0].path != fmt.Sprintf("/corporations/%d/assets/", fixtureCorpA) {
		t.Fatalf("paged asset requests: %+v", assetReqs)
	}
	jobReqs := jobs.recorded()
	if len(jobReqs) != 2 {
		t.Fatalf("paged job requests: %+v", jobReqs)
	}
	for i, r := range jobReqs {
		if r.path != fmt.Sprintf("/corporations/%d/industry/jobs/", fixtureCorpA) ||
			!strings.Contains(r.rawQuery, "include_completed=true") {
			t.Fatalf("job request %d: %+v", i, r)
		}
	}
	if jobReqs[1].page != 2 {
		t.Fatalf("second job page request: %+v", jobReqs[1])
	}

	var gotAssets []esi.Asset
	if err := json.Unmarshal([]byte(provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets).Payload), &gotAssets); err != nil ||
		len(gotAssets) != 2 || gotAssets[0].ItemID != 1 || gotAssets[1].ItemID != 2 {
		t.Fatalf("merged assets = %+v err=%v", gotAssets, err)
	}
	var gotJobs esi.IndustryJobs
	if err := json.Unmarshal([]byte(provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpIndustryJobs).Payload), &gotJobs); err != nil ||
		len(gotJobs) != 2 || gotJobs[0].JobID != 101 || gotJobs[1].JobID != 102 {
		t.Fatalf("merged jobs = %+v err=%v", gotJobs, err)
	}
	if a := provAccess(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets); !a.Allowed {
		t.Fatal("assets access not granted after successful fetch")
	}
	if a := provAccess(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpIndustryJobs); !a.Allowed {
		t.Fatal("jobs access not granted after successful fetch")
	}

	beforeAssets, beforeJobs := len(assets.recorded()), len(jobs.recorded())
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchSkipped {
		t.Fatalf("fresh assets fetch = %v, want skipped", got)
	}
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchSkipped {
		t.Fatalf("fresh jobs fetch = %v, want skipped", got)
	}
	if len(assets.recorded()) != beforeAssets || len(jobs.recorded()) != beforeJobs {
		t.Fatal("fresh verified snapshots were fetched again")
	}

	oldAssets := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets)
	oldJobs := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpIndustryJobs)
	provExpire(t, app, fixtureCharA, esi.SnapCorpAssets)
	provExpire(t, app, fixtureCharA, esi.SnapCorpIndustryJobs)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
		t.Fatalf("304 assets fetch = %v, want ok", got)
	}
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("304 jobs fetch = %v, want ok", got)
	}
	assetReqs = assets.recorded()
	if len(assetReqs) != 4 || assetReqs[2].ifNoneMatch != `"a1"` || assetReqs[3].ifNoneMatch != `"a2"` {
		t.Fatalf("assets 304 conditional requests: %+v", assetReqs[2:])
	}
	jobReqs = jobs.recorded()
	if len(jobReqs) != 4 || jobReqs[2].ifNoneMatch != `"j1"` || jobReqs[3].ifNoneMatch != `"j2"` {
		t.Fatalf("jobs 304 conditional requests: %+v", jobReqs[2:])
	}
	keptAssets := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets)
	if keptAssets.Payload != oldAssets.Payload || keptAssets.Etag != oldAssets.Etag ||
		!keptAssets.FetchedAt.After(oldAssets.FetchedAt) ||
		keptAssets.CachedUntil.Time.Before(oldAssets.CachedUntil.Time) {
		t.Fatalf("304 changed assets: before=%+v after=%+v", oldAssets, keptAssets)
	}
	keptJobs := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpIndustryJobs)
	if keptJobs.Payload != oldJobs.Payload || keptJobs.Etag != oldJobs.Etag ||
		!keptJobs.FetchedAt.After(oldJobs.FetchedAt) ||
		keptJobs.CachedUntil.Time.Before(oldJobs.CachedUntil.Time) {
		t.Fatalf("304 changed jobs: before=%+v after=%+v", oldJobs, keptJobs)
	}

	provExpire(t, app, fixtureCharA, esi.SnapCorpAssets)
	assets.setPages(map[int]provPage{1: {body: `[]`, etag: `"a3"`}}, 1)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
		t.Fatalf("empty assets fetch = %v, want ok", got)
	}
	emptyAssets := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets)
	if strings.TrimSpace(emptyAssets.Payload) != "[]" {
		t.Fatalf("empty assets payload = %q", emptyAssets.Payload)
	}
	if snap, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpAssets); err != nil || !ok || strings.TrimSpace(string(snap.Payload)) != "[]" {
		t.Fatalf("reader after empty assets: ok=%v payload=%q err=%v", ok, snap.Payload, err)
	}

	provExpire(t, app, fixtureCharA, esi.SnapCorpIndustryJobs)
	jobs.setPages(map[int]provPage{1: {body: `[]`, etag: `"j3"`}}, 1)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("empty jobs fetch = %v, want ok", got)
	}
	emptyJobs := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpIndustryJobs)
	if strings.TrimSpace(emptyJobs.Payload) != "[]" {
		t.Fatalf("empty jobs payload = %q", emptyJobs.Payload)
	}
	if got, _, ok, err := app.pipelineCorporationJobs(ctx, user.ID, fixtureCorpA); err != nil || !ok || len(got) != 0 {
		t.Fatalf("pipeline after empty jobs: %+v ok=%v err=%v", got, ok, err)
	}
	if rows, notes := app.myCorporationJobs(ctx, []db.Character{ch}, map[int64]db.Character{ch.CharacterID: ch}); len(rows) != 0 || len(notes) != 0 {
		t.Fatalf("my jobs after empty jobs: rows=%v notes=%v", rows, notes)
	}
}

func TestCorpProvenanceFailedPagePreservesGeneration(t *testing.T) {
	for _, tc := range []struct {
		name, kind, first, second string
	}{
		{"assets", esi.SnapCorpAssets, provAssetsBody(1), provAssetsBody(2)},
		{"jobs", esi.SnapCorpIndustryJobs, provJobsBody(1), provJobsBody(2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ep := &provEndpoint{}
			transport := &provTransport{}
			if tc.kind == esi.SnapCorpAssets {
				transport.assets = ep
			} else {
				transport.jobs = ep
			}
			app, _, q := buildCorpTestApp(t, transport)
			ctx := context.Background()
			user, err := q.CreateUser(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets+" "+provScopeJobs)
			ep.setPages(map[int]provPage{
				1: {body: tc.first, etag: `"e1"`},
				2: {body: tc.second, etag: `"e2"`},
			}, 2)
			if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, tc.kind); got != corpFetchOK {
				t.Fatalf("initial fetch = %v, want ok", got)
			}
			provExpire(t, app, fixtureCharA, tc.kind)
			before := provVerified(t, q, fixtureCharA, fixtureCorpA, tc.kind)
			ep.setPages(map[int]provPage{
				1: {body: tc.second, etag: `"e1b"`},
				2: {status: http.StatusInternalServerError, body: `{"error":"boom"}`, etag: `"e2b"`},
			}, 2)
			if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, tc.kind); got != corpFetchFailed {
				t.Fatalf("failed page fetch = %v, want failed", got)
			}
			after := provVerified(t, q, fixtureCharA, fixtureCorpA, tc.kind)
			if after.Payload != before.Payload || after.Etag != before.Etag ||
				!after.FetchedAt.Equal(before.FetchedAt) || !after.CachedUntil.Time.Equal(before.CachedUntil.Time) {
				t.Fatalf("failed page overwrote generation: before=%+v after=%+v", before, after)
			}
			if access := provAccess(t, q, fixtureCharA, fixtureCorpA, tc.kind); !access.Allowed {
				t.Fatal("transient page failure removed the existing access grant")
			}
		})
	}
}

func TestCorpProvenanceRefusalRevokesAndPreservesPayload(t *testing.T) {
	t.Run("login-refusal", func(t *testing.T) {
		jobs := &provEndpoint{}
		app, _, q := buildCorpTestApp(t, &provTransport{jobs: jobs})
		ctx := context.Background()
		user, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeJobs)
		jobs.setPages(map[int]provPage{1: {body: provJobsBody(1), etag: `"j1"`}}, 1)
		if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
			t.Fatalf("initial fetch = %v", got)
		}
		provExpire(t, app, fixtureCharA, esi.SnapCorpIndustryJobs)
		jobs.setPages(map[int]provPage{1: {
			status: http.StatusUnauthorized,
			body:   `{"error":"Unauthorized - Token is not valid for any required scope: esi-industry.read_corporation_jobs.v1"}`,
		}}, 1)
		if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchFailed {
			t.Fatalf("refused fetch = %v, want failed", got)
		}
		snap := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpIndustryJobs)
		if snap.Payload != provJobsBody(1) {
			t.Fatalf("refusal overwrote payload: %q", snap.Payload)
		}
		if access := provAccess(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpIndustryJobs); access.Allowed {
			t.Fatal("refusal left access allowed")
		}
		if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpIndustryJobs); err != nil || ok {
			t.Fatalf("reader accepted refused snapshot: ok=%v err=%v", ok, err)
		}
		if _, _, ok, err := app.pipelineCorporationJobs(ctx, user.ID, fixtureCorpA); err != nil || ok {
			t.Fatalf("pipeline accepted refused snapshot: ok=%v err=%v", ok, err)
		}
		rows, notes := app.myCorporationJobs(ctx, []db.Character{ch}, map[int64]db.Character{ch.CharacterID: ch})
		if len(rows) != 0 || len(notes) != 1 || !strings.Contains(notes[0], unauthorizedDetailPrefix) {
			t.Fatalf("my jobs after refusal: rows=%d notes=%v", len(rows), notes)
		}
		before := len(jobs.recorded())
		if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchSkipped {
			t.Fatalf("settled refusal fetch = %v, want skipped", got)
		}
		if len(jobs.recorded()) != before {
			t.Fatal("settled refusal spent another ESI call")
		}
	})

	t.Run("role-refusal", func(t *testing.T) {
		assets := &provEndpoint{}
		app, _, q := buildCorpTestApp(t, &provTransport{assets: assets})
		ctx := context.Background()
		user, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets)
		assets.setPages(map[int]provPage{1: {body: provAssetsBody(1), etag: `"a1"`}}, 1)
		if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
			t.Fatalf("initial fetch = %v", got)
		}
		provExpire(t, app, fixtureCharA, esi.SnapCorpAssets)
		assets.setPages(map[int]provPage{1: {status: http.StatusForbidden, body: `{"error":"forbidden"}`}}, 1)
		if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchRoleMissing {
			t.Fatalf("role refusal fetch = %v, want role missing", got)
		}
		snap := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets)
		if snap.Payload != provAssetsBody(1) {
			t.Fatalf("role refusal overwrote payload: %q", snap.Payload)
		}
		if access := provAccess(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets); access.Allowed {
			t.Fatal("role refusal left access allowed")
		}
		state, detail, _ := app.corpKindState(ctx, fixtureCharA, esi.SnapCorpAssets)
		if state != fetchStateRoleMissing || detail != "Director" {
			t.Fatalf("role refusal state = %q/%q", state, detail)
		}
		if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpAssets); err != nil || ok {
			t.Fatalf("reader accepted role-refused snapshot: ok=%v err=%v", ok, err)
		}
		before := len(assets.recorded())
		seedSnapshot(t, q, fixtureCharA, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Factory_Manager"}})
		if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchRoleMissing {
			t.Fatalf("asset fetch under factory manager = %v, want role missing", got)
		}
		if len(assets.recorded()) != before {
			t.Fatal("asset fetch called ESI for a character lacking Director")
		}
	})
}

func TestCorpRolesFactoryManagerVersusDirector(t *testing.T) {
	for _, tc := range []struct {
		name           string
		roles          string
		wantJobs       bool
		wantAssets     bool
		wantAssetCalls int
	}{
		{"factory-manager", "Factory_Manager", true, false, 0},
		{"director", "Director", true, true, 1},
		{"accountant", "Accountant", false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assets, jobs := &provEndpoint{}, &provEndpoint{}
			app, _, q := buildCorpTestApp(t, &provTransport{assets: assets, jobs: jobs})
			ctx := context.Background()
			user, err := q.CreateUser(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, tc.roles, provScopeAssets+" "+provScopeJobs)
			assets.setPages(map[int]provPage{1: {body: provAssetsBody(1), etag: `"a1"`}}, 1)
			jobs.setPages(map[int]provPage{1: {body: provJobsBody(1), etag: `"j1"`}}, 1)

			jobsOutcome := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs)
			assetsOutcome := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets)
			if tc.wantJobs {
				if jobsOutcome != corpFetchOK || len(jobs.recorded()) != 1 {
					t.Fatalf("jobs outcome %v calls %d, want ok/1", jobsOutcome, len(jobs.recorded()))
				}
			} else if jobsOutcome != corpFetchRoleMissing || len(jobs.recorded()) != 0 {
				t.Fatalf("jobs outcome %v calls %d, want role missing/0", jobsOutcome, len(jobs.recorded()))
			}
			if tc.wantAssets {
				if assetsOutcome != corpFetchOK || len(assets.recorded()) != tc.wantAssetCalls {
					t.Fatalf("assets outcome %v calls %d, want ok/%d", assetsOutcome, len(assets.recorded()), tc.wantAssetCalls)
				}
			} else if assetsOutcome != corpFetchRoleMissing || len(assets.recorded()) != tc.wantAssetCalls {
				t.Fatalf("assets outcome %v calls %d, want role missing/%d", assetsOutcome, len(assets.recorded()), tc.wantAssetCalls)
			}

			_, jobsOK, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpIndustryJobs)
			if err != nil || jobsOK != tc.wantJobs {
				t.Fatalf("jobs reader ok=%v err=%v, want %v", jobsOK, err, tc.wantJobs)
			}
			_, assetsOK, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpAssets)
			if err != nil || assetsOK != tc.wantAssets {
				t.Fatalf("assets reader ok=%v err=%v, want %v", assetsOK, err, tc.wantAssets)
			}
			if rows, _ := app.myCorporationJobs(ctx, []db.Character{ch}, map[int64]db.Character{ch.CharacterID: ch}); (len(rows) > 0) != tc.wantJobs {
				t.Fatalf("my jobs rows=%d wantJobs=%v", len(rows), tc.wantJobs)
			}
		})
	}
}

func TestCorpRoleLossRevokesEvenWithFreshSnapshot(t *testing.T) {
	assets, jobs := &provEndpoint{}, &provEndpoint{}
	app, _, q := buildCorpTestApp(t, &provTransport{assets: assets, jobs: jobs})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets+" "+provScopeJobs)
	assets.setPages(map[int]provPage{1: {body: provAssetsBody(1), etag: `"a1"`}}, 1)
	jobs.setPages(map[int]provPage{1: {body: provJobsBody(1), etag: `"j1"`}}, 1)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
		t.Fatalf("assets fetch = %v", got)
	}
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("jobs fetch = %v", got)
	}
	calls := len(assets.recorded()) + len(jobs.recorded())

	seedSnapshot(t, q, fixtureCharA, esi.SnapCorpRoles, esi.CharacterRoles{Roles: nil})
	for _, kind := range []string{esi.SnapCorpAssets, esi.SnapCorpIndustryJobs} {
		if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, kind); err != nil || ok {
			t.Fatalf("%s reader accepted role-lost snapshot: ok=%v err=%v", kind, ok, err)
		}
		if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, kind); got != corpFetchRoleMissing {
			t.Fatalf("%s refresh after role loss = %v, want role missing", kind, got)
		}
		if access := provAccess(t, q, fixtureCharA, fixtureCorpA, kind); access.Allowed {
			t.Fatalf("%s access remained allowed after role loss", kind)
		}
	}
	if got := len(assets.recorded()) + len(jobs.recorded()); got != calls {
		t.Fatalf("role loss spent %d ESI calls, want 0", got-calls)
	}
	if rows, notes := app.myCorporationJobs(ctx, []db.Character{ch}, map[int64]db.Character{ch.CharacterID: ch}); len(rows) != 0 || len(notes) != 1 {
		t.Fatalf("my jobs after role loss: rows=%d notes=%v", len(rows), notes)
	}
	if _, _, ok, err := app.pipelineCorporationJobs(ctx, user.ID, fixtureCorpA); err != nil || ok {
		t.Fatalf("pipeline accepted role-lost snapshot: ok=%v err=%v", ok, err)
	}
}

func TestCorpMembershipChangeDuringFetchRejectsStaleWrite(t *testing.T) {
	for _, kind := range []string{esi.SnapCorpAssets, esi.SnapCorpIndustryJobs} {
		for _, tc := range []struct {
			name          string
			returnToCorpA bool
		}{
			{"moved", false},
			{"moved-and-returned", true},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				ep := &provEndpoint{}
				transport := &provTransport{}
				if kind == esi.SnapCorpAssets {
					transport.assets = ep
				} else {
					transport.jobs = ep
				}
				app, _, q := buildCorpTestApp(t, transport)
				ctx := context.Background()
				user, err := q.CreateUser(ctx)
				if err != nil {
					t.Fatal(err)
				}
				ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets+" "+provScopeJobs)
				ep.setPages(map[int]provPage{1: {
					body: func() string {
						if kind == esi.SnapCorpAssets {
							return provAssetsBody(1)
						}
						return provJobsBody(1)
					}(),
					etag: `"v1"`,
				}}, 1)
				var once sync.Once
				ep.setHook(func(req *http.Request, page int) {
					once.Do(func() {
						if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
							CharacterID: fixtureCharA, CorporationID: fixtureCorpB, UpdatedAt: time.Now().UTC(),
						}); err != nil {
							t.Errorf("move corporation: %v", err)
							return
						}
						if tc.returnToCorpA {
							if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
								CharacterID: fixtureCharA, CorporationID: fixtureCorpA, UpdatedAt: time.Now().UTC(),
							}); err != nil {
								t.Errorf("return corporation: %v", err)
							}
						}
					})
				})
				if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, kind); got != corpFetchFailed {
					t.Fatalf("fetch across membership change = %v, want failed", got)
				}
				if n := provCount(t, app, `SELECT count(*) FROM character_snapshots WHERE character_id=$1 AND kind=$2`, fixtureCharA, kind); n != 0 {
					t.Fatalf("stale snapshot rows persisted: %d", n)
				}
				if n := provCount(t, app, `SELECT count(*) FROM corp_snapshot_access WHERE character_id=$1`, fixtureCharA); n != 0 {
					t.Fatalf("stale access rows persisted: %d", n)
				}
				if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, kind); err != nil || ok {
					t.Fatalf("reader accepted stale corp snapshot: ok=%v err=%v", ok, err)
				}
				if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpB, kind); err != nil || ok {
					t.Fatalf("reader accepted wrong corp snapshot: ok=%v err=%v", ok, err)
				}
				if len(ep.recorded()) != 1 {
					t.Fatalf("membership change test made %d requests, want 1", len(ep.recorded()))
				}
			})
		}
	}
}

func TestCorpMembershipChangeDuring304DoesNotRenew(t *testing.T) {
	assets := &provEndpoint{}
	app, _, q := buildCorpTestApp(t, &provTransport{assets: assets})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets)
	assets.setPages(map[int]provPage{1: {body: provAssetsBody(1), etag: `"a1"`}}, 1)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
		t.Fatalf("initial fetch = %v", got)
	}
	before := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets)
	provExpire(t, app, fixtureCharA, esi.SnapCorpAssets)
	assets.setHook(func(req *http.Request, page int) {
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
			CharacterID: fixtureCharA, CorporationID: fixtureCorpB, UpdatedAt: time.Now().UTC(),
		}); err != nil {
			t.Errorf("move corporation: %v", err)
		}
	})
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchFailed {
		t.Fatalf("304 fetch across membership change = %v, want failed", got)
	}
	if _, err := q.GetVerifiedCorpSnapshot(ctx, db.GetVerifiedCorpSnapshotParams{
		CharacterID: fixtureCharA, CorporationID: sql.NullInt64{Int64: fixtureCorpA, Valid: true}, Kind: esi.SnapCorpAssets,
	}); err == nil {
		t.Fatal("stale 304 renewal kept a verified snapshot from the old corporation")
	}
	if n := provCount(t, app, `SELECT count(*) FROM corp_snapshot_access WHERE character_id=$1 AND kind=$2`, fixtureCharA, esi.SnapCorpAssets); n != 0 {
		t.Fatalf("304 renewal left access rows after move: %d", n)
	}
	if n := provCount(t, app, `SELECT count(*) FROM character_snapshots WHERE character_id=$1 AND kind=$2 AND corporation_id=$3`,
		fixtureCharA, esi.SnapCorpAssets, fixtureCorpA); n != 0 {
		t.Fatalf("old corporation id survived 304 move: %d", n)
	}
	if snap, _ := q.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: fixtureCharA, Kind: esi.SnapCorpAssets}); snap.Payload != before.Payload ||
		!snap.FetchedAt.Equal(before.FetchedAt) {
		t.Fatalf("304 move rewrote legacy payload/time: before=%+v after=%+v", before, snap)
	}
}

func TestCorpUnlinkRemovesProvenanceAndInFlightWrites(t *testing.T) {
	t.Run("after-unlink", func(t *testing.T) {
		app, _, q := buildCorpTestApp(t, &countingTransport{})
		ctx := context.Background()
		user, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		a := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeJobs)
		b := provSeedChar(t, app, q, user.ID, fixtureCharB, fixtureCorpA, "Director", provScopeJobs)
		seedVerifiedCorpJobs(t, q, a.CharacterID, fixtureCorpA, esi.IndustryJobs{{JobID: 1, InstallerID: a.CharacterID}})
		seedVerifiedCorpJobs(t, q, b.CharacterID, fixtureCorpA, esi.IndustryJobs{{JobID: 2, InstallerID: b.CharacterID}})
		if err := q.DeleteCharacter(ctx, db.DeleteCharacterParams{CharacterID: a.CharacterID, UserID: user.ID}); err != nil {
			t.Fatal(err)
		}
		if n := provCount(t, app, `SELECT count(*) FROM character_snapshots WHERE character_id=$1`, a.CharacterID); n != 0 {
			t.Fatalf("unlinked character snapshots persisted: %d", n)
		}
		if n := provCount(t, app, `SELECT count(*) FROM corp_snapshot_access WHERE character_id=$1`, a.CharacterID); n != 0 {
			t.Fatalf("unlinked character access persisted: %d", n)
		}
		if n := provCount(t, app, `SELECT count(*) FROM character_corporations WHERE character_id=$1`, a.CharacterID); n != 0 {
			t.Fatalf("unlinked character mapping persisted: %d", n)
		}
		if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpIndustryJobs); err != nil || !ok {
			t.Fatalf("other reader lost access after sibling unlink: ok=%v err=%v", ok, err)
		}
		rows, _ := app.myCorporationJobs(ctx, []db.Character{b}, map[int64]db.Character{b.CharacterID: b})
		if len(rows) != 1 || rows[0].JobID != 2 {
			t.Fatalf("other reader jobs after unlink: %+v", rows)
		}
		if err := q.DeleteCharacter(ctx, db.DeleteCharacterParams{CharacterID: b.CharacterID, UserID: user.ID}); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpIndustryJobs); err != nil || ok {
			t.Fatalf("last reader data survived unlink: ok=%v err=%v", ok, err)
		}
		chars, err := q.ListCharactersByUser(ctx, user.ID)
		if err != nil || len(chars) != 0 {
			t.Fatalf("characters after unlink: %v err=%v", chars, err)
		}
	})

	t.Run("during-fetch", func(t *testing.T) {
		assets := &provEndpoint{}
		app, _, q := buildCorpTestApp(t, &provTransport{assets: assets})
		ctx := context.Background()
		user, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets)
		assets.setPages(map[int]provPage{1: {body: provAssetsBody(1), etag: `"a1"`}}, 1)
		assets.setHook(func(req *http.Request, page int) {
			if err := q.DeleteCharacter(context.Background(), db.DeleteCharacterParams{CharacterID: ch.CharacterID, UserID: user.ID}); err != nil {
				t.Errorf("unlink during fetch: %v", err)
			}
		})
		if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchFailed {
			t.Fatalf("fetch after unlink = %v, want failed", got)
		}
		for _, query := range []string{
			`SELECT count(*) FROM character_snapshots WHERE character_id=$1`,
			`SELECT count(*) FROM corp_snapshot_access WHERE character_id=$1`,
			`SELECT count(*) FROM character_corporations WHERE character_id=$1`,
		} {
			if n := provCount(t, app, query, ch.CharacterID); n != 0 {
				t.Fatalf("unlink during fetch left %d rows (%s)", n, query)
			}
		}
	})
}

func TestCorpSiblingCopyRequiresCurrentAccessAndValidPayload(t *testing.T) {
	jobs := &provEndpoint{}
	app, _, q := buildCorpTestApp(t, &provTransport{jobs: jobs})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeJobs)
	b := provSeedChar(t, app, q, user.ID, fixtureCharB, fixtureCorpA, "Director", provScopeJobs)
	jobs.setPages(map[int]provPage{1: {body: provJobsBody(1), etag: `"j1"`}}, 1)
	if got := app.fetchCorpKind(ctx, a, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("A initial fetch = %v", got)
	}
	if got := app.fetchCorpKind(ctx, b, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("B initial fetch = %v", got)
	}
	if len(jobs.recorded()) != 2 {
		t.Fatalf("initial requests = %d, want 2", len(jobs.recorded()))
	}
	oldB := provVerified(t, q, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs)
	provExpire(t, app, b.CharacterID, esi.SnapCorpIndustryJobs)
	provExpire(t, app, a.CharacterID, esi.SnapCorpIndustryJobs)
	jobs.setPages(map[int]provPage{1: {body: provJobsBody(2), etag: `"j2"`}}, 1)
	if got := app.fetchCorpKind(ctx, a, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("A refresh = %v", got)
	}
	if len(jobs.recorded()) != 3 {
		t.Fatalf("A refresh requests = %d, want 3", len(jobs.recorded()))
	}
	aSnap := provVerified(t, q, a.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs)
	if got := app.fetchCorpKind(ctx, b, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("B copy = %v", got)
	}
	if len(jobs.recorded()) != 3 {
		t.Fatal("B spent an ESI call instead of copying A's fresh snapshot")
	}
	bSnap := provVerified(t, q, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs)
	if bSnap.Payload != aSnap.Payload || bSnap.Etag != aSnap.Etag || !bSnap.FetchedAt.After(oldB.FetchedAt) {
		t.Fatalf("B copied snapshot = %+v, want A's payload/etag and newer fetched_at (%+v)", bSnap, oldB)
	}
	if access := provAccess(t, q, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs); !access.Allowed {
		t.Fatal("copy revoked B's existing access")
	}

	// B cannot copy when its own recorded grant is denied; it must ask ESI.
	provExpire(t, app, b.CharacterID, esi.SnapCorpIndustryJobs)
	if _, err := app.pool.Exec(ctx, `UPDATE corp_snapshot_access SET allowed=false
		WHERE character_id=$1 AND corporation_id=$2 AND kind=$3`, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs); err != nil {
		t.Fatal(err)
	}
	jobs.setPages(map[int]provPage{1: {body: provJobsBody(3), etag: `"j3"`}}, 1)
	if got := app.fetchCorpKind(ctx, b, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("B denied-copy fetch = %v", got)
	}
	if len(jobs.recorded()) != 4 {
		t.Fatal("B copied from A despite its own denied access")
	}

	// B cannot copy once its own successful fetch is older than the copy bound.
	provExpire(t, app, b.CharacterID, esi.SnapCorpIndustryJobs)
	if _, err := app.pool.Exec(ctx, `UPDATE snapshot_fetch_state SET attempted_at=now() - interval '2 hours'
		WHERE character_id=$1 AND kind=$2`, b.CharacterID, esi.SnapCorpIndustryJobs); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE corp_snapshot_access SET allowed=true, checked_at=now() - interval '2 hours'
		WHERE character_id=$1 AND corporation_id=$2 AND kind=$3`, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs); err != nil {
		t.Fatal(err)
	}
	jobs.setPages(map[int]provPage{1: {body: provJobsBody(4), etag: `"j4"`}}, 1)
	if got := app.fetchCorpKind(ctx, b, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("B stale-own-fetch copy = %v", got)
	}
	if len(jobs.recorded()) != 5 {
		t.Fatal("B copied after its own fetch/access bound expired")
	}

	// A malformed sibling payload must not be copied into B.
	if _, err := app.pool.Exec(ctx, `UPDATE character_snapshots
		SET payload='null', fetched_at=now(), cached_until=now() + interval '1 hour'
		WHERE character_id=$1 AND kind=$2`, a.CharacterID, esi.SnapCorpIndustryJobs); err != nil {
		t.Fatal(err)
	}
	provExpire(t, app, b.CharacterID, esi.SnapCorpIndustryJobs)
	if _, err := app.pool.Exec(ctx, `UPDATE snapshot_fetch_state SET attempted_at=now()
		WHERE character_id=$1 AND kind=$2`, b.CharacterID, esi.SnapCorpIndustryJobs); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE corp_snapshot_access SET allowed=true, checked_at=now()
		WHERE character_id=$1 AND corporation_id=$2 AND kind=$3`, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs); err != nil {
		t.Fatal(err)
	}
	jobs.setPages(map[int]provPage{1: {body: provJobsBody(5), etag: `"j5"`}}, 1)
	if got := app.fetchCorpKind(ctx, b, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("B invalid-sibling fetch = %v", got)
	}
	if len(jobs.recorded()) != 6 {
		t.Fatal("B copied a malformed sibling payload")
	}
	if snap := provVerified(t, q, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs); snap.Payload != provJobsBody(5) {
		t.Fatalf("B stored payload after invalid sibling: %q", snap.Payload)
	}

	// An unscoped legacy sibling row is never copied either.
	seedSnapshot(t, q, a.CharacterID, esi.SnapCorpIndustryJobs, esi.IndustryJobs{{JobID: 77, InstallerID: a.CharacterID}})
	provExpire(t, app, b.CharacterID, esi.SnapCorpIndustryJobs)
	if _, err := app.pool.Exec(ctx, `UPDATE snapshot_fetch_state SET attempted_at=now()
		WHERE character_id=$1 AND kind=$2`, b.CharacterID, esi.SnapCorpIndustryJobs); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE corp_snapshot_access SET allowed=true, checked_at=now()
		WHERE character_id=$1 AND corporation_id=$2 AND kind=$3`, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs); err != nil {
		t.Fatal(err)
	}
	jobs.setPages(map[int]provPage{1: {body: provJobsBody(6), etag: `"j6"`}}, 1)
	if got := app.fetchCorpKind(ctx, b, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("B legacy-sibling fetch = %v", got)
	}
	if len(jobs.recorded()) != 7 {
		t.Fatal("B copied an unscoped legacy sibling snapshot")
	}
	if snap := provVerified(t, q, b.CharacterID, fixtureCorpA, esi.SnapCorpIndustryJobs); snap.Payload != provJobsBody(6) {
		t.Fatalf("B stored payload after legacy sibling: %q", snap.Payload)
	}
}

func TestCorpUnscopedLegacyRowsRejectedAndRefetched(t *testing.T) {
	assets, jobs := &provEndpoint{}, &provEndpoint{}
	app, _, q := buildCorpTestApp(t, &provTransport{assets: assets, jobs: jobs})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets+" "+provScopeJobs)

	// Legacy unscoped: UpsertSnapshot leaves corporation_id NULL while fresh.
	seedSnapshot(t, q, fixtureCharA, esi.SnapCorpIndustryJobs, esi.IndustryJobs{{JobID: 1, InstallerID: fixtureCharA}})
	// Verified row without any access record must also be rejected.
	provSeedVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets, provAssetsBody(1), false)

	for _, kind := range []string{esi.SnapCorpAssets, esi.SnapCorpIndustryJobs} {
		if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, kind); err != nil || ok {
			t.Fatalf("reader accepted unproven %s: ok=%v err=%v", kind, ok, err)
		}
	}
	if _, _, ok, err := app.pipelineCorporationJobs(ctx, user.ID, fixtureCorpA); err != nil || ok {
		t.Fatalf("pipeline accepted unproven legacy jobs: ok=%v err=%v", ok, err)
	}
	if rows, notes := app.myCorporationJobs(ctx, []db.Character{ch}, map[int64]db.Character{ch.CharacterID: ch}); len(rows) != 0 || len(notes) != 1 {
		t.Fatalf("my jobs accepted unproven legacy jobs: rows=%d notes=%v", len(rows), notes)
	}

	jobs.setPages(map[int]provPage{1: {body: provJobsBody(2), etag: `"j2"`}}, 1)
	assets.setPages(map[int]provPage{1: {body: provAssetsBody(2), etag: `"a2"`}}, 1)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("legacy jobs refetch = %v", got)
	}
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
		t.Fatalf("missing-access assets refetch = %v", got)
	}
	if len(jobs.recorded()) != 1 || len(assets.recorded()) != 1 {
		t.Fatalf("legacy/missing-access requests: jobs=%d assets=%d", len(jobs.recorded()), len(assets.recorded()))
	}
	if snap := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpIndustryJobs); snap.Payload != provJobsBody(2) {
		t.Fatalf("verified jobs payload = %q", snap.Payload)
	}
	if snap := provVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets); snap.Payload != provAssetsBody(2) {
		t.Fatalf("verified assets payload = %q", snap.Payload)
	}
	for _, kind := range []string{esi.SnapCorpAssets, esi.SnapCorpIndustryJobs} {
		if access := provAccess(t, q, fixtureCharA, fixtureCorpA, kind); !access.Allowed {
			t.Fatalf("refetch did not grant %s access", kind)
		}
	}
	if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpAssets); err != nil || !ok {
		t.Fatalf("reader after verified refetch: ok=%v err=%v", ok, err)
	}
}

func TestPersonalJobsNonPagedGrantAndRefusal(t *testing.T) {
	personal := &provEndpoint{}
	app, _, q := buildCorpTestApp(t, &provTransport{personalJobs: personal})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "", provScopeChar)
	personal.setPages(map[int]provPage{1: {body: provJobsBody(11), etag: `"p1"`}}, 1)

	if got := app.fetchCharKind(ctx, ch, esi.SnapIndustryJobs); got != corpFetchOK {
		t.Fatalf("personal jobs fetch = %v", got)
	}
	reqs := personal.recorded()
	if len(reqs) != 1 || reqs[0].path != fmt.Sprintf("/characters/%d/industry/jobs/", fixtureCharA) ||
		!strings.Contains(reqs[0].rawQuery, "include_completed=true") || strings.Contains(reqs[0].rawQuery, "page=") {
		t.Fatalf("personal jobs request: %+v", reqs)
	}
	snap, err := q.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: fixtureCharA, Kind: esi.SnapIndustryJobs})
	if err != nil || snap.Payload != provJobsBody(11) || snap.Etag != `"p1"` {
		t.Fatalf("personal jobs snapshot: %+v err=%v", snap, err)
	}
	beforeCalls := len(personal.recorded())
	if got := app.fetchCharKind(ctx, ch, esi.SnapIndustryJobs); got != corpFetchSkipped {
		t.Fatalf("fresh personal jobs fetch = %v, want skipped", got)
	}
	if len(personal.recorded()) != beforeCalls {
		t.Fatal("fresh personal jobs snapshot was fetched again")
	}

	provExpire(t, app, fixtureCharA, esi.SnapIndustryJobs)
	if got := app.fetchCharKind(ctx, ch, esi.SnapIndustryJobs); got != corpFetchOK {
		t.Fatalf("personal jobs 304 fetch = %v", got)
	}
	reqs = personal.recorded()
	if len(reqs) != 2 || reqs[1].ifNoneMatch != `"p1"` || strings.Contains(reqs[1].rawQuery, "page=") {
		t.Fatalf("personal jobs conditional request: %+v", reqs)
	}
	kept, _ := q.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: fixtureCharA, Kind: esi.SnapIndustryJobs})
	if kept.Payload != snap.Payload || kept.Etag != snap.Etag || !kept.FetchedAt.After(snap.FetchedAt) {
		t.Fatalf("personal jobs 304 changed snapshot: before=%+v after=%+v", snap, kept)
	}

	provExpire(t, app, fixtureCharA, esi.SnapIndustryJobs)
	personal.setPages(map[int]provPage{1: {body: `[]`, etag: `"p2"`}}, 1)
	if got := app.fetchCharKind(ctx, ch, esi.SnapIndustryJobs); got != corpFetchOK {
		t.Fatalf("personal empty jobs fetch = %v", got)
	}
	if _, jobs, _, ok := app.pipelinePersonalJobs(ctx, user.ID, fixtureCharA); !ok || len(jobs) != 0 {
		t.Fatalf("pipeline personal empty jobs: ok=%v jobs=%+v", ok, jobs)
	}
	if _, _, _, ok := app.pipelinePersonalJobs(ctx, other.ID, fixtureCharA); ok {
		t.Fatal("foreign account read personal jobs")
	}
	installers, ready, err := app.PipelineJobInstallers(ctx, user.ID, false, fixtureCharA)
	if err != nil || !ready || len(installers) != 1 || len(installers[0].Jobs) != 0 {
		t.Fatalf("personal installer after empty jobs: %+v ready=%v err=%v", installers, ready, err)
	}
	noCallCount := len(personal.recorded())
	if _, _, _, ok := app.pipelinePersonalJobs(ctx, user.ID, fixtureCharA); !ok {
		t.Fatal("granted personal jobs unreadable")
	}
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := app.pipelinePersonalJobs(ctx, user.ID, fixtureCharA); ok {
		t.Fatal("personal jobs readable without grants")
	}
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`, provScopeChar, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET link_state='token_dead' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := app.pipelinePersonalJobs(ctx, user.ID, fixtureCharA); ok {
		t.Fatal("parked character personal jobs readable")
	}
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET link_state='ok' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if len(personal.recorded()) != noCallCount {
		t.Fatal("pipeline personal readers made an ESI call")
	}

	provExpire(t, app, fixtureCharA, esi.SnapIndustryJobs)
	personal.setPages(map[int]provPage{1: {
		status: http.StatusUnauthorized,
		body:   `{"error":"Unauthorized - Token is not valid for any required scope: esi-industry.read_character_jobs.v1"}`,
	}}, 1)
	if got := app.fetchCharKind(ctx, ch, esi.SnapIndustryJobs); got != corpFetchFailed {
		t.Fatalf("personal refused fetch = %v, want failed", got)
	}
	state, detail, _ := app.corpKindState(ctx, fixtureCharA, esi.SnapIndustryJobs)
	if state != fetchStateError || !strings.HasPrefix(detail, unauthorizedDetailPrefix) {
		t.Fatalf("personal refusal state = %q/%q", state, detail)
	}
	if _, _, _, ok := app.pipelinePersonalJobs(ctx, user.ID, fixtureCharA); ok {
		t.Fatal("refused personal jobs snapshot readable")
	}
	if _, ready, err := app.PipelineJobInstallers(ctx, user.ID, false, fixtureCharA); err != nil || ready {
		t.Fatalf("refused personal jobs presented as ready: ready=%v err=%v", ready, err)
	}
	if len(personal.recorded()) != noCallCount+1 {
		t.Fatalf("personal job requests = %d, want the refresh plus one refusal", len(personal.recorded()))
	}
}

func TestCorpProvenanceReadersAndPagesDoNotCallESI(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets+" "+provScopeJobs)
	seedSnapshot(t, q, fixtureCharA, esi.SnapIndustryJobs, esi.IndustryJobs{{JobID: 9, InstallerID: fixtureCharA}})
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`, provScopeAssets+" "+provScopeJobs+" "+provScopeChar, fixtureCharA); err != nil {
		t.Fatal(err)
	}
	seedVerifiedCorpJobs(t, q, fixtureCharA, fixtureCorpA, esi.IndustryJobs{
		{JobID: 21, InstallerID: fixtureCharA, ActivityID: 1, Status: "active"},
	})
	provSeedVerified(t, q, fixtureCharA, fixtureCorpA, esi.SnapCorpAssets, provAssetsBody(31), true)
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'corporation',$2,60003760,1)`, user.ID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'corporation',$2,$3)`, user.ID, fixtureCorpA, fixtureCharA); err != nil {
		t.Fatal(err)
	}

	if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpAssets); err != nil || !ok {
		t.Fatalf("assets read: ok=%v err=%v", ok, err)
	}
	if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, fixtureCorpA, esi.SnapCorpIndustryJobs); err != nil || !ok {
		t.Fatalf("jobs read: ok=%v err=%v", ok, err)
	}
	if jobs, _, ok, err := app.pipelineCorporationJobs(ctx, user.ID, fixtureCorpA); err != nil || !ok || len(jobs) != 1 || jobs[0].InstallerID != fixtureCharA {
		t.Fatalf("pipeline jobs read: %+v ok=%v err=%v", jobs, ok, err)
	}
	if rows, _ := app.myCorporationJobs(ctx, []db.Character{ch}, map[int64]db.Character{ch.CharacterID: ch}); len(rows) != 1 {
		t.Fatalf("my jobs read: %+v", rows)
	}
	if stock, err := app.pipelineSelectedStock(ctx, user.ID, map[int64]bool{34: true}); err != nil || !stock.Complete || len(stock.Lots) != 1 {
		t.Fatalf("pipeline stock read: %+v err=%v", stock, err)
	}
	if installers, ready, err := app.PipelineJobInstallers(ctx, user.ID, true, fixtureCorpA); err != nil || !ready || len(installers) != 1 {
		t.Fatalf("pipeline installers: %+v ready=%v err=%v", installers, ready, err)
	}
	if _, ready, err := app.PipelineJobInstallers(ctx, user.ID, false, fixtureCharA); err != nil || !ready {
		t.Fatalf("personal installers: ready=%v err=%v", ready, err)
	}
	if selected, err := app.pipelineSelectedJobs(ctx, user.ID); err != nil || !selected.Complete || len(selected.Jobs) != 1 {
		t.Fatalf("selected jobs: %+v err=%v", selected, err)
	}

	cookie := sessionCookie(t, app, user.ID, fixtureCharA, ch.Name)
	if code, body := getPage(t, app, cookie, "/industry/jobs/"); code != http.StatusOK {
		t.Fatalf("my jobs page status %d body %s", code, body)
	}
	if code, body := getPage(t, app, cookie, "/industry/pipelines/hangars/"); code != http.StatusOK {
		t.Fatalf("hangars page status %d body %s", code, body)
	}
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("readers/pages made %d outbound ESI calls, want 0", got)
	}
}
