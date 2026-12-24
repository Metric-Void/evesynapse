package pipelines

import (
	"container/list"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Corporation industry-job snapshots are copied to every authorized reader
// character. On accounts with many readers the same corporation jobs appear
// in dozens of stored snapshots, so pipeline_job_outputs expands tens of
// thousands of duplicate rows for every Plan GET. Plan card clicks and other
// repeat GETs usually see exactly the same authorized inputs, so keep a
// bounded cleaned cache of the raw corp observations and recompute stale flags
// for the current transaction.
//
// The cache key is a fingerprint of every base-table fact consumed by
// pipeline_job_outputs for this user and the requested installer set. The
// transaction's clock is carried alongside the fingerprint only to recompute
// stale: it is excluded from the digest so an entry can be reused while
// cached_until ages past the current time, and stale is derived from
// cached_until on every read, matching the SQL <= now() rule. Include payload
// content so replacing a snapshot with unchanged bounds invalidates it too.

type pilotCorpCacheIdentity struct {
	dbName    string
	dbOID     int64
	now       time.Time
	digest    string
	cacheable bool
}

type pilotCorpObservation struct {
	jobID          int64
	installer      int64
	activityID     int64
	sourceID       int64
	fetchedAt      time.Time
	cachedUntil    time.Time
	hasCachedUntil bool
	status         string
}

type pilotCorpCacheEntry struct {
	key          string
	elem         *list.Element
	observations []pilotCorpObservation
	bytes        int64
	storedAt     time.Time
}

type pilotCorpCache struct {
	mu          sync.Mutex
	entries     map[string]*pilotCorpCacheEntry
	lru         *list.List
	bytes       int64
	maxEntries  int
	maxBytes    int64
	ttl         time.Duration
	clock       func() time.Time
	hits        int64
	misses      int64
	evictions   int64
	expirations int64
}

type pilotCorpCacheStats struct {
	Entries     int
	Bytes       int64
	Hits        int64
	Misses      int64
	Evictions   int64
	Expirations int64
}

const (
	pilotCorpCacheMaxEntries = 8
	pilotCorpCacheMaxBytes   = 32 << 20
	pilotCorpCacheTTL        = 5 * time.Minute
	// Approximate retained bytes per observation (job fields, timestamps and
	// slice overhead). The status string length is added separately.
	pilotCorpObservationSize = 112
)

var pilotCorpObservationsCache = newPilotCorpCache(
	pilotCorpCacheMaxEntries, pilotCorpCacheMaxBytes, pilotCorpCacheTTL)

func newPilotCorpCache(maxEntries int, maxBytes int64, ttl time.Duration) *pilotCorpCache {
	return &pilotCorpCache{
		entries:    map[string]*pilotCorpCacheEntry{},
		lru:        list.New(),
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
		clock:      time.Now,
	}
}

func (c *pilotCorpCache) now() time.Time {
	if c == nil || c.clock == nil {
		return time.Now()
	}
	return c.clock()
}

func (c *pilotCorpCache) cleanupLocked(now time.Time) {
	if c.ttl <= 0 {
		return
	}
	for _, entry := range c.entries {
		if now.Sub(entry.storedAt) > c.ttl {
			c.removeLocked(entry)
			c.expirations++
		}
	}
}

func (c *pilotCorpCache) removeLocked(entry *pilotCorpCacheEntry) {
	if entry == nil {
		return
	}
	delete(c.entries, entry.key)
	if entry.elem != nil {
		c.lru.Remove(entry.elem)
		entry.elem = nil
	}
	c.bytes -= entry.bytes
	if c.bytes < 0 {
		c.bytes = 0
	}
}

func (c *pilotCorpCache) get(key string) ([]pilotCorpObservation, bool) {
	if c == nil {
		return nil, false
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleanupLocked(now)
	entry, ok := c.entries[key]
	if !ok {
		c.misses++
		return nil, false
	}
	c.lru.MoveToFront(entry.elem)
	c.hits++
	return entry.observations, true
}

func (c *pilotCorpCache) put(key string, observations []pilotCorpObservation) {
	if c == nil || c.maxEntries <= 0 || c.maxBytes <= 0 {
		return
	}
	size := int64(len(key)) + 256 + int64(cap(observations))*pilotCorpObservationSize
	for _, obs := range observations {
		size += int64(len(obs.status))
	}
	if size > c.maxBytes {
		return
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleanupLocked(now)
	if old, ok := c.entries[key]; ok {
		c.removeLocked(old)
	}
	entry := &pilotCorpCacheEntry{
		key:          key,
		observations: observations,
		bytes:        size,
		storedAt:     now,
	}
	entry.elem = c.lru.PushFront(entry)
	c.entries[key] = entry
	c.bytes += size
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		back := c.lru.Back()
		if back == nil {
			break
		}
		old := back.Value.(*pilotCorpCacheEntry)
		c.removeLocked(old)
		c.evictions++
	}
}

func (c *pilotCorpCache) stats() pilotCorpCacheStats {
	if c == nil {
		return pilotCorpCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return pilotCorpCacheStats{
		Entries:     len(c.entries),
		Bytes:       c.bytes,
		Hits:        c.hits,
		Misses:      c.misses,
		Evictions:   c.evictions,
		Expirations: c.expirations,
	}
}

func (c *pilotCorpCache) reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*pilotCorpCacheEntry{}
	c.lru.Init()
	c.bytes = 0
	c.hits = 0
	c.misses = 0
	c.evictions = 0
	c.expirations = 0
}

func pilotCorpCacheKey(fp pilotCorpCacheIdentity, userID int64, pilotIDs []int64) string {
	ids := slices.Clone(pilotIDs)
	slices.Sort(ids)
	key, _ := json.Marshal([]any{fp.dbName, fp.dbOID, userID, slices.Compact(ids), fp.digest})
	return fmt.Sprintf("%x", sha256.Sum256(key))
}

func pilotCorpObservationToJob(obs pilotCorpObservation, now time.Time) pilotJobObservation {
	return pilotJobObservation{
		jobID:      obs.jobID,
		ownerID:    obs.installer,
		installer:  obs.installer,
		activityID: obs.activityID,
		status:     obs.status,
		fetchedAt:  obs.fetchedAt,
		sourceID:   obs.sourceID,
		stale:      obs.hasCachedUntil && !obs.cachedUntil.After(now),
	}
}

func pilotCorpObservationsToJobs(observations []pilotCorpObservation, now time.Time) []pilotJobObservation {
	if len(observations) == 0 {
		return nil
	}
	out := make([]pilotJobObservation, len(observations))
	for i, obs := range observations {
		out[i] = pilotCorpObservationToJob(obs, now)
	}
	return out
}

const pilotCorpFingerprintSQL = `
WITH chars AS (
    SELECT c.character_id, c.link_state, c.scopes
    FROM characters c
    WHERE c.user_id=$1
),
fp_rows AS (
    SELECT jsonb_build_array('character', c.character_id, c.link_state, c.scopes)::text AS row
    FROM chars c
    UNION ALL
    SELECT jsonb_build_array('snapshot', s.character_id, s.kind,
        sha256(convert_to(s.payload, 'UTF8')), s.corporation_id,
        s.fetched_at AT TIME ZONE 'UTC', s.cached_until AT TIME ZONE 'UTC'
    )::text AS row
    FROM character_snapshots s
    JOIN chars c ON c.character_id=s.character_id
    WHERE s.kind IN ('corp_industry_jobs','corp_roles')
    UNION ALL
    SELECT jsonb_build_array('membership', m.character_id, m.corporation_id, m.membership_generation)::text
    FROM character_corporations m
    JOIN chars c ON c.character_id=m.character_id
    UNION ALL
    SELECT jsonb_build_array('access', a.character_id, a.corporation_id, a.kind, a.allowed)::text
    FROM corp_snapshot_access a
    JOIN chars c ON c.character_id=a.character_id
    UNION ALL
    SELECT jsonb_build_array('fetch', f.character_id, f.kind, f.state, f.detail)::text
    FROM snapshot_fetch_state f
    JOIN chars c ON c.character_id=f.character_id
    WHERE f.kind='corp_industry_jobs'
)
    SELECT
        current_database()::text AS db_name,
        (SELECT oid::bigint FROM pg_database WHERE datname=current_database()) AS db_oid,
        now() AS now_ts,
        encode(sha256(convert_to(COALESCE(string_agg(row, E'\n' ORDER BY row), ''),'UTF8')),'hex'),
        current_setting('transaction_read_only')='on' AND
        current_setting('transaction_isolation') IN ('repeatable read','serializable')
    FROM fp_rows`

const pilotCorpQuery = `
SELECT v.job_id,v.installer_id,COALESCE(v.activity_id,0),v.status,
    v.source_fetched_at,v.source_cached_until,v.source_character_id
FROM pipeline_job_outputs v
LEFT JOIN snapshot_fetch_state f
  ON f.character_id=v.source_character_id AND f.kind='corp_industry_jobs'
WHERE v.account_user_id=$1
  AND v.owner_kind='corporation'
  AND v.job_id>0
  AND v.installer_id = ANY($2::bigint[])
  AND NOT pipeline_fetch_refused(f.state,f.detail)
ORDER BY v.job_id,v.source_fetched_at DESC,v.source_character_id`

func loadPilotCorpFingerprint(ctx context.Context, tx pgx.Tx, userID int64) (pilotCorpCacheIdentity, error) {
	var fp pilotCorpCacheIdentity
	err := tx.QueryRow(ctx, pilotCorpFingerprintSQL, userID).Scan(
		&fp.dbName, &fp.dbOID, &fp.now, &fp.digest, &fp.cacheable)
	return fp, err
}

func queryPilotCorpJobObservations(ctx context.Context, tx pgx.Tx,
	userID int64, pilotIDs []int64) ([]pilotCorpObservation, error) {
	rows, err := tx.Query(ctx, pilotCorpQuery, userID, pilotIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []pilotCorpObservation
	for rows.Next() {
		var obs pilotCorpObservation
		var cachedUntil sql.NullTime
		if err := rows.Scan(&obs.jobID, &obs.installer, &obs.activityID, &obs.status,
			&obs.fetchedAt, &cachedUntil, &obs.sourceID); err != nil {
			return nil, err
		}
		obs.cachedUntil = cachedUntil.Time
		obs.hasCachedUntil = cachedUntil.Valid
		out = append(out, obs)
	}
	return out, rows.Err()
}
