package pipelines

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/esi"
)

func pilotCorpCacheTestRoles(list string) string {
	return `{"roles":[` + list + `]}`
}

func pilotCorpCacheTestCorpPtr(id int64) *int64 { return &id }

func pilotCorpCacheTestLoadTx(t *testing.T, pool *pgxpool.Pool, userID int64, pilotIDs []int64) []pilotJobObservation {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	out, err := loadPilotCorpJobObservations(ctx, tx, userID, pilotIDs)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func pilotCorpCacheTestSeedBase(t *testing.T, pool *pgxpool.Pool, userID, pilotID, readerID, corpID int64,
	fetchedAt, cachedUntil time.Time, jobsPayload string) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	corpScopes := pilotScopeSkills + " " + pilotScopeJobs + " esi-industry.read_corporation_jobs.v1"
	seedPilotPreviewCharacter(t, tx, userID, pilotID, "Pilot", "ok", pilotScopeSkills+" "+pilotScopeJobs, nil, nil)
	seedPilotPreviewCharacter(t, tx, userID, readerID, "Reader", "ok", corpScopes, nil, nil)
	pilotTestCorpMapping(t, tx, readerID, corpID)
	pilotTestCorpSnapshot(t, tx, readerID, esi.SnapCorpRoles,
		pilotCorpCacheTestRoles(`"Director"`), fetchedAt, cachedUntil, nil)
	pilotTestCorpSnapshot(t, tx, readerID, esi.SnapCorpIndustryJobs,
		jobsPayload, fetchedAt, cachedUntil, pilotCorpCacheTestCorpPtr(corpID))
	pilotTestCorpAccess(t, tx, readerID, corpID, esi.SnapCorpIndustryJobs, true)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPilotCorpJobObservationsCacheReusesAcrossTransactions(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	pilotCorpObservationsCache.reset()
	t.Cleanup(pilotCorpObservationsCache.reset)

	seedTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	user := pilotTestUser(t, seedTx)
	if err := seedTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	payload := pilotTestJobs(esi.IndustryJobs{
		{JobID: 901, InstallerID: 85000001, ActivityID: 1, Status: "active"},
		{JobID: 902, InstallerID: 85000001, ActivityID: 1, Status: "delivered"},
		{JobID: 903, InstallerID: 85000099, ActivityID: 1, Status: "active"},
	})
	pilotCorpCacheTestSeedBase(t, pool, user, 85000001, 85000002, 98500001,
		now.Add(-time.Hour), now.Add(time.Hour), payload)

	first := pilotCorpCacheTestLoadTx(t, pool, user, []int64{85000001})
	if len(first) != 2 {
		t.Fatalf("first corp observations = %+v, want 2 rows for the pilot", first)
	}
	stats := pilotCorpObservationsCache.stats()
	if stats.Misses != 1 || stats.Hits != 0 || stats.Entries != 1 {
		t.Fatalf("cache stats after first load = %+v", stats)
	}

	second := pilotCorpCacheTestLoadTx(t, pool, user, []int64{85000001})
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("cached observations differ:\nfirst=%+v\nsecond=%+v", first, second)
	}
	stats = pilotCorpObservationsCache.stats()
	if stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("cache stats after second load = %+v", stats)
	}

	// The same installer set listed in another order reuses the same entry.
	third := pilotCorpCacheTestLoadTx(t, pool, user, []int64{85000001, 85000001})
	if !reflect.DeepEqual(first, third) {
		t.Fatalf("duplicate pilot list changed observations: %+v", third)
	}
	stats = pilotCorpObservationsCache.stats()
	if stats.Hits != 2 {
		t.Fatalf("cache stats after duplicate-order load = %+v", stats)
	}
}

func TestPilotCorpJobObservationsCacheInvalidatesOnInputChanges(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	pilotCorpObservationsCache.reset()
	t.Cleanup(pilotCorpObservationsCache.reset)

	baseNow := time.Now().UTC()
	readerIDBase := int64(86000002)
	pilotIDBase := int64(86000001)
	corpIDBase := int64(98600001)

	type scenario struct {
		name   string
		mutate func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64)
	}
	scenarios := []scenario{
		{"access revoked", func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64) {
			if _, err := tx.Exec(ctx, `UPDATE corp_snapshot_access SET allowed=false
				WHERE character_id=$1 AND corporation_id=$2 AND kind=$3`,
				readerID, corpID, esi.SnapCorpIndustryJobs); err != nil {
				t.Fatal(err)
			}
		}},
		{"fetch refused", func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64) {
			if _, err := tx.Exec(ctx, `INSERT INTO snapshot_fetch_state(character_id,kind,state,detail,attempted_at)
				VALUES($1,$2,'error','ESI refused (403): forbidden',now())`,
				readerID, esi.SnapCorpIndustryJobs); err != nil {
				t.Fatal(err)
			}
		}},
		{"reader link dead", func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64) {
			if _, err := tx.Exec(ctx, `UPDATE characters SET link_state='token_dead' WHERE character_id=$1`,
				readerID); err != nil {
				t.Fatal(err)
			}
		}},
		{"scope removed", func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64) {
			if _, err := tx.Exec(ctx, `UPDATE characters SET scopes=$2 WHERE character_id=$1`,
				readerID, pilotScopeSkills+" "+pilotScopeJobs); err != nil {
				t.Fatal(err)
			}
		}},
		{"roles denied", func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64) {
			if _, err := tx.Exec(ctx, `UPDATE character_snapshots SET payload=$2
				WHERE character_id=$1 AND kind=$3`,
				readerID, pilotCorpCacheTestRoles(`"Member"`), esi.SnapCorpRoles); err != nil {
				t.Fatal(err)
			}
		}},
		{"membership moved", func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64) {
			if _, err := tx.Exec(ctx, `UPDATE character_corporations SET corporation_id=$2,updated_at=now()
				WHERE character_id=$1`, readerID, corpID+1); err != nil {
				t.Fatal(err)
			}
		}},
		{"content changed same bounds", func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64) {
			if _, err := tx.Exec(ctx, `UPDATE character_snapshots SET payload='[]'
				WHERE character_id=$1 AND kind=$2`,
				readerID, esi.SnapCorpIndustryJobs); err != nil {
				t.Fatal(err)
			}
		}},
		{"malformed content same bounds", func(t *testing.T, tx pgx.Tx, user, pilotID, readerID, corpID int64) {
			if _, err := tx.Exec(ctx, `UPDATE character_snapshots SET payload='not json'
				WHERE character_id=$1 AND kind=$2`,
				readerID, esi.SnapCorpIndustryJobs); err != nil {
				t.Fatal(err)
			}
		}},
	}

	for i, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			pilotCorpObservationsCache.reset()
			pilotID := pilotIDBase + int64(i*10)
			readerID := readerIDBase + int64(i*10)
			corpID := corpIDBase + int64(i)

			seedTx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			user := pilotTestUser(t, seedTx)
			if err := seedTx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			now := baseNow.Add(time.Duration(i) * time.Second)
			payload := pilotTestJobs(esi.IndustryJobs{
				{JobID: 9100 + int64(i), InstallerID: pilotID, ActivityID: 1, Status: "active"},
			})
			pilotCorpCacheTestSeedBase(t, pool, user, pilotID, readerID, corpID,
				now.Add(-time.Hour), now.Add(time.Hour), payload)

			first := pilotCorpCacheTestLoadTx(t, pool, user, []int64{pilotID})
			if len(first) != 1 {
				t.Fatalf("initial observations = %+v, want 1", first)
			}
			second := pilotCorpCacheTestLoadTx(t, pool, user, []int64{pilotID})
			if len(second) != 1 {
				t.Fatalf("cached observations = %+v, want 1", second)
			}
			if stats := pilotCorpObservationsCache.stats(); stats.Hits != 1 || stats.Misses != 1 {
				t.Fatalf("pre-mutation cache stats = %+v", stats)
			}

			mutateTx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			sc.mutate(t, mutateTx, user, pilotID, readerID, corpID)
			if err := mutateTx.Commit(ctx); err != nil {
				t.Fatal(err)
			}

			after := pilotCorpCacheTestLoadTx(t, pool, user, []int64{pilotID})
			if len(after) != 0 {
				t.Fatalf("observations after %s = %+v, want none", sc.name, after)
			}
			if stats := pilotCorpObservationsCache.stats(); stats.Misses != 2 || stats.Hits != 1 {
				t.Fatalf("post-mutation cache stats = %+v", stats)
			}
		})
	}
}

func TestPilotCorpJobObservationsCacheStaleTimingOnHit(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	pilotCorpObservationsCache.reset()
	t.Cleanup(pilotCorpObservationsCache.reset)

	seedTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	user := pilotTestUser(t, seedTx)
	if err := seedTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	payload := pilotTestJobs(esi.IndustryJobs{
		{JobID: 9201, InstallerID: 87000001, ActivityID: 1, Status: "active"},
	})
	pilotCorpCacheTestSeedBase(t, pool, user, 87000001, 87000002, 98700001,
		now.Add(-time.Hour), now.Add(600*time.Millisecond), payload)

	before := pilotCorpCacheTestLoadTx(t, pool, user, []int64{87000001})
	if len(before) != 1 || before[0].stale {
		t.Fatalf("fresh observation = %+v, want one non-stale row", before)
	}
	if stats := pilotCorpObservationsCache.stats(); stats.Misses != 1 || stats.Hits != 0 {
		t.Fatalf("fresh cache stats = %+v", stats)
	}

	time.Sleep(750 * time.Millisecond)

	after := pilotCorpCacheTestLoadTx(t, pool, user, []int64{87000001})
	if len(after) != 1 || !after[0].stale {
		t.Fatalf("aged observation = %+v, want one stale row", after)
	}
	stats := pilotCorpObservationsCache.stats()
	if stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("aged cache stats = %+v, want a cache hit with recomputed stale", stats)
	}
}

func TestPilotCorpJobObservationsCacheMatchesDirectMalformedRows(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	pilotCorpObservationsCache.reset()
	t.Cleanup(pilotCorpObservationsCache.reset)

	seedTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	user := pilotTestUser(t, seedTx)
	if err := seedTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pilotID := int64(88000001)
	readerID := int64(88000002)
	corpID := int64(98800001)
	corpScopes := pilotScopeSkills + " " + pilotScopeJobs + " esi-industry.read_corporation_jobs.v1"

	seedTx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedPilotPreviewCharacter(t, seedTx, user, pilotID, "Pilot", "ok", pilotScopeSkills+" "+pilotScopeJobs, nil, nil)
	seedPilotPreviewCharacter(t, seedTx, user, readerID, "Reader", "ok", corpScopes, nil, nil)
	pilotTestCorpMapping(t, seedTx, readerID, corpID)
	pilotTestCorpSnapshot(t, seedTx, readerID, esi.SnapCorpRoles,
		pilotCorpCacheTestRoles(`"Director"`), now.Add(-2*time.Hour), now.Add(time.Hour), nil)
	pilotTestCorpAccess(t, seedTx, readerID, corpID, esi.SnapCorpIndustryJobs, true)
	// Includes malformed elements, wrong-typed fields, ignored statuses and
	// duplicate job IDs in one payload.
	malformedPayload := `[` +
		`{"job_id":9301,"installer_id":88000001,"activity_id":1,"status":"active"},` +
		`"not an object",` +
		`{"job_id":"bad","installer_id":88000001,"activity_id":1,"status":"active"},` +
		`{"job_id":9302,"installer_id":88000001,"activity_id":"bad","status":"ready"},` +
		`{"job_id":9303,"installer_id":88000001,"activity_id":1,"status":"weird"},` +
		`{"job_id":9304,"installer_id":"bad","activity_id":1,"status":"active"},` +
		`{"job_id":9301,"installer_id":88000001,"activity_id":1,"status":"delivered"}` +
		`]`
	pilotTestCorpSnapshot(t, seedTx, readerID, esi.SnapCorpIndustryJobs,
		malformedPayload, now.Add(-time.Hour), now.Add(time.Hour), pilotCorpCacheTestCorpPtr(corpID))
	if err := seedTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	cached, err := loadPilotCorpJobObservations(ctx, tx, user, []int64{pilotID})
	if err != nil {
		t.Fatal(err)
	}
	uncached, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer uncached.Rollback(ctx) //nolint:errcheck
	direct, err := loadPilotCorpJobObservations(ctx, uncached, user, []int64{pilotID})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pilotCorpCacheTestCanonical(cached), pilotCorpCacheTestCanonical(direct)) {
		t.Fatalf("cached observations differ from direct view:\ncached=%+v\ndirect=%+v", cached, direct)
	}
	if len(cached) != 3 {
		t.Fatalf("malformed payload observations = %+v, want 3 valid rows (including both 9301 entries)", cached)
	}
	// A second call in a new transaction reuses the cache and still matches.
	tx2, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx) //nolint:errcheck
	reused, err := loadPilotCorpJobObservations(ctx, tx2, user, []int64{pilotID})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pilotCorpCacheTestCanonical(cached), pilotCorpCacheTestCanonical(reused)) {
		t.Fatalf("cache hit observations differ:\ncached=%+v\nreused=%+v", cached, reused)
	}
	if stats := pilotCorpObservationsCache.stats(); stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("cache stats = %+v, want one miss then one hit", stats)
	}
}

func pilotCorpCacheTestCanonical(in []pilotJobObservation) []pilotJobObservation {
	out := append([]pilotJobObservation(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.jobID != b.jobID {
			return a.jobID < b.jobID
		}
		if !a.fetchedAt.Equal(b.fetchedAt) {
			return a.fetchedAt.After(b.fetchedAt)
		}
		if a.sourceID != b.sourceID {
			return a.sourceID < b.sourceID
		}
		if a.activityID != b.activityID {
			return a.activityID < b.activityID
		}
		if a.status != b.status {
			return a.status < b.status
		}
		return a.stale
	})
	return out
}

func TestPilotCorpCacheBoundedCleanupAndLRU(t *testing.T) {
	now := time.Unix(1000, 0)
	cache := newPilotCorpCache(2, 1<<20, time.Minute)
	cache.clock = func() time.Time { return now }

	obs := []pilotCorpObservation{{jobID: 1, installer: 1, status: "active"}}
	cache.put("a", obs)
	cache.put("b", obs)
	if _, ok := cache.get("a"); !ok {
		t.Fatal("expected cache hit for a")
	}
	cache.put("c", obs)
	if _, ok := cache.get("b"); ok {
		t.Fatal("expected LRU entry b to be evicted")
	}
	stats := cache.stats()
	if stats.Entries != 2 || stats.Evictions != 1 || stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("bounded cache stats = %+v", stats)
	}

	now = now.Add(2 * time.Minute)
	if _, ok := cache.get("c"); ok {
		t.Fatal("expected expired entry c to miss")
	}
	stats = cache.stats()
	if stats.Entries != 0 || stats.Expirations != 2 || stats.Misses != 2 {
		t.Fatalf("cleaned cache stats = %+v", stats)
	}

	tiny := newPilotCorpCache(4, 300, time.Minute)
	tiny.put("too-big", []pilotCorpObservation{
		{jobID: 1, status: "active"},
		{jobID: 2, status: "active"},
	})
	if stats := tiny.stats(); stats.Entries != 0 || stats.Bytes != 0 {
		t.Fatalf("oversized entry was cached: %+v", stats)
	}
}

func TestPilotCorpCacheKeyAndStaleBoundaries(t *testing.T) {
	fp := pilotCorpCacheIdentity{dbName: "db", dbOID: 1, digest: "digest"}
	keyA := pilotCorpCacheKey(fp, 7, []int64{3, 1, 2})
	keyB := pilotCorpCacheKey(fp, 7, []int64{1, 2, 3})
	if keyA != keyB {
		t.Fatalf("pilot ID order changed cache key: %q != %q", keyA, keyB)
	}
	for name, other := range map[string]string{
		"digest": pilotCorpCacheKey(pilotCorpCacheIdentity{dbName: "db", dbOID: 1, digest: "other"}, 7, []int64{1, 2, 3}),
		"db":     pilotCorpCacheKey(pilotCorpCacheIdentity{dbName: "other", dbOID: 1, digest: "digest"}, 7, []int64{1, 2, 3}),
		"oid":    pilotCorpCacheKey(pilotCorpCacheIdentity{dbName: "db", dbOID: 2, digest: "digest"}, 7, []int64{1, 2, 3}),
		"user":   pilotCorpCacheKey(fp, 8, []int64{1, 2, 3}),
		"pilots": pilotCorpCacheKey(fp, 7, []int64{1, 2, 4}),
	} {
		if other == keyA {
			t.Fatalf("%s change left the cache key unchanged", name)
		}
	}

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Second)
	past := now.Add(-time.Second)
	cases := []struct {
		name           string
		cachedUntil    time.Time
		hasCachedUntil bool
		wantStale      bool
	}{
		{"null", time.Time{}, false, false},
		{"exact now", now, true, true},
		{"future", future, true, false},
		{"past", past, true, true},
	}
	for _, tc := range cases {
		obs := pilotCorpObservation{
			jobID: 9, installer: 11, activityID: 1, status: "active",
			fetchedAt: past, cachedUntil: tc.cachedUntil, hasCachedUntil: tc.hasCachedUntil,
		}
		got := pilotCorpObservationToJob(obs, now)
		if got.stale != tc.wantStale {
			t.Fatalf("%s stale = %v, want %v", tc.name, got.stale, tc.wantStale)
		}
		if got.jobID != 9 || got.ownerID != 11 || got.installer != 11 || got.sourceID != 0 {
			t.Fatalf("%s mapped fields = %+v", tc.name, got)
		}
	}
	if got := pilotCorpObservationsToJobs(nil, now); got != nil {
		t.Fatalf("empty observations converted to %#v, want nil", got)
	}
}
