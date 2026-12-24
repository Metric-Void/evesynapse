package pipeline

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Gross layout caching.
//
// A cached entry is the pure gross expansion of one job: no supply, progress,
// pricing or live projection state is stored. The cache key is a content hash
// of every database input that can change that expansion (the job definition
// rows, account layout settings, saved facilities/services/rigs and the SDE
// import stamp). It is therefore rollback-safe and self-invalidating: a
// staged change seen inside a transaction hashes differently from the
// committed state after a rollback, and any later input change produces a new
// key instead of a stale hit.
//
// Caching is only enabled inside repeatable-read/serializable transactions
// with a non-empty SDE import stamp, so the fingerprint and the expansion it
// describes come from one database snapshot. Read-committed callers simply
// rebuild as before.
const (
	grossLayoutCacheDefaultMaxEntries = 128
	grossLayoutCacheDefaultMaxBytes   = int64(64 << 20)
	grossLayoutCacheMaxEntryBytes     = int64(8 << 20)
	grossLayoutCacheTTL               = 5 * time.Minute
)

// grossLayoutSnapshot is immutable once stored in the cache. layout never has
// Science attached (callers that need science clone it and attach facts).
// stats holds the gross no-supply step quantities produced by the same
// expansion; callers treat it as read-only.
type grossLayoutSnapshot struct {
	layout Layout
	stats  map[string]*stepSupplyStat
}

type grossLayoutCacheKey [sha256.Size]byte

type grossLayoutCacheEntry struct {
	key      grossLayoutCacheKey
	snapshot *grossLayoutSnapshot
	charge   int64
	expires  time.Time
}

// GrossLayoutCache is local to one application and facility resolver. The
// zero value is ready to use. Never share it with a hypothetical/optimizer
// resolver, which can produce different results from the same stored inputs.
type GrossLayoutCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	usedBytes  int64
	ll         *list.List
	entries    map[grossLayoutCacheKey]*list.Element
}

type grossCacheContextKey struct{}

func WithGrossLayoutCache(ctx context.Context, cache *GrossLayoutCache) context.Context {
	if cache == nil {
		return ctx
	}
	return context.WithValue(ctx, grossCacheContextKey{}, cache)
}

func (c *GrossLayoutCache) ensureLocked() {
	if c.ll == nil {
		c.ll = list.New()
	}
	if c.entries == nil {
		c.entries = make(map[grossLayoutCacheKey]*list.Element)
	}
	if c.maxEntries <= 0 {
		c.maxEntries = grossLayoutCacheDefaultMaxEntries
	}
	if c.maxBytes <= 0 {
		c.maxBytes = grossLayoutCacheDefaultMaxBytes
	}
}

func (c *GrossLayoutCache) removeLocked(el *list.Element) {
	entry := el.Value.(*grossLayoutCacheEntry)
	c.usedBytes -= entry.charge
	if c.usedBytes < 0 {
		c.usedBytes = 0
	}
	c.ll.Remove(el)
	delete(c.entries, entry.key)
}

func (c *GrossLayoutCache) get(key grossLayoutCacheKey) (*grossLayoutSnapshot, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()
	el, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	entry := el.Value.(*grossLayoutCacheEntry)
	if !time.Now().Before(entry.expires) {
		c.removeLocked(el)
		return nil, false
	}
	c.ll.MoveToFront(el)
	return entry.snapshot, true
}

func (c *GrossLayoutCache) put(key grossLayoutCacheKey, snapshot *grossLayoutSnapshot) {
	if c == nil || snapshot == nil {
		return
	}
	charge := grossLayoutSnapshotCharge(snapshot)
	if charge <= 0 || charge > grossLayoutCacheMaxEntryBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()
	if charge > c.maxBytes {
		return
	}
	if el, ok := c.entries[key]; ok {
		c.removeLocked(el)
	}
	now := time.Now()
	for _, el := range c.entries {
		if !now.Before(el.Value.(*grossLayoutCacheEntry).expires) {
			c.removeLocked(el)
		}
	}
	entry := &grossLayoutCacheEntry{key: key, snapshot: snapshot, charge: charge, expires: now.Add(grossLayoutCacheTTL)}
	el := c.ll.PushFront(entry)
	c.entries[key] = el
	c.usedBytes += charge
	for len(c.entries) > c.maxEntries || c.usedBytes > c.maxBytes {
		last := c.ll.Back()
		if last == nil {
			break
		}
		c.removeLocked(last)
	}
}

func (c *GrossLayoutCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.ll = nil
	c.usedBytes = 0
}

func (c *GrossLayoutCache) stats() (entries int, bytes int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.usedBytes
}

func grossLayoutSnapshotCharge(snapshot *grossLayoutSnapshot) int64 {
	if snapshot == nil {
		return 0
	}
	layout := snapshot.layout
	charge := int64(512)
	charge += int64(cap(layout.Rows)) * 40
	charge += int64(cap(layout.Routes)+cap(layout.IntermediateRoutes)) * 48
	charge += int64(cap(layout.Lines)) * 96
	for _, line := range layout.Lines {
		charge += int64(len(line.Signature) + len(line.LineKey) + len(line.StepKey))
	}
	charge += int64(cap(layout.Steps)) * 448
	for i := range layout.Steps {
		step := &layout.Steps[i]
		charge += int64(cap(step.TargetIDs))*8 + int64(len(step.Site.Name)+len(step.Site.Explanation)+len(step.Key))
		if layout.Steps[i].Unrefined != nil {
			charge += 160 + int64(len(layout.Steps[i].Unrefined.Byproducts))*16
		}
	}
	charge += int64(cap(layout.Edges)) * 88
	for i := range layout.Edges {
		charge += int64(cap(layout.Edges[i].LineQuantities)) * 8
	}
	charge += int64(len(layout.Science)) * 160
	for i := range layout.Science {
		charge += int64(len(layout.Science[i].Materials)) * 40
	}
	charge += int64(len(snapshot.stats)) * 192
	for _, stat := range snapshot.stats {
		if stat == nil {
			continue
		}
		charge += int64(cap(stat.LineRuns)) * 8
		charge += int64(cap(stat.Consumers)) * 128
		for i := range stat.Consumers {
			charge += int64(cap(stat.Consumers[i].TargetIDs)) * 8
		}
	}
	return charge
}

// cloneLayout returns a mutation-safe deep copy of a layout. Nested slices and
// the unrefined batch pointer are copied so callers can attach science or
// otherwise mutate the result without touching a cached snapshot.
func cloneLayout(layout Layout) Layout {
	out := layout
	out.Rows = slices.Clone(layout.Rows)
	out.Routes = slices.Clone(layout.Routes)
	out.IntermediateRoutes = slices.Clone(layout.IntermediateRoutes)
	out.Lines = slices.Clone(layout.Lines)
	out.Steps = slices.Clone(layout.Steps)
	for i := range out.Steps {
		out.Steps[i].TargetIDs = slices.Clone(out.Steps[i].TargetIDs)
		if layout.Steps[i].Unrefined != nil {
			batch := *layout.Steps[i].Unrefined
			batch.Byproducts = slices.Clone(batch.Byproducts)
			out.Steps[i].Unrefined = &batch
		}
	}
	out.Edges = slices.Clone(layout.Edges)
	for i := range out.Edges {
		out.Edges[i].LineQuantities = slices.Clone(out.Edges[i].LineQuantities)
	}
	out.Science = slices.Clone(layout.Science)
	for i := range out.Science {
		out.Science[i].Materials = slices.Clone(out.Science[i].Materials)
	}
	return out
}

type grossLayoutCacheBase struct {
	key   grossLayoutCacheKey
	cache *GrossLayoutCache
}

const grossLayoutCacheBaseQuery = `SELECT current_database(),
	current_setting('transaction_isolation'),
	COALESCE((SELECT value FROM sde_meta WHERE key='imported_at'),''),
	COALESCE((SELECT jsonb_agg(to_jsonb(m) ORDER BY m.key) FROM sde_meta m)::text,''),
	jsonb_build_array(
		(SELECT to_jsonb(r) FROM pipeline_reprocessing_settings r WHERE r.user_id=$1),
		(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.product_type_id) FROM pipeline_reaction_routes r WHERE r.user_id=$1),
		(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.recipe_kind,r.recipe_id) FROM pipeline_blueprint_defaults r WHERE r.user_id=$1),
		(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.scope) FROM pipeline_blueprint_default_rules r WHERE r.user_id=$1),
		(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.id) FROM user_industry_facilities r WHERE r.user_id=$1),
		(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.facility_id,r.slot)
		 FROM industry_facility_services r
		 WHERE r.facility_id IN (SELECT id FROM user_industry_facilities WHERE user_id=$1)),
		(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.facility_id,r.slot)
		 FROM industry_facility_rigs r
		 WHERE r.facility_id IN (SELECT id FROM user_industry_facilities WHERE user_id=$1)),
		(SELECT to_jsonb(r) FROM pipeline_material_settings r WHERE r.user_id=$1),
		(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.type_id) FROM pipeline_material_overrides r WHERE r.user_id=$1),
		(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.gas_type_id) FROM pipeline_gas_choices r WHERE r.user_id=$1),
		(SELECT to_jsonb(r) FROM pipeline_pi_fees r WHERE r.user_id=$1)
	)::text`

func grossLayoutCacheBaseFor(ctx context.Context, tx pgx.Tx, userID int64) grossLayoutCacheBase {
	cache, _ := ctx.Value(grossCacheContextKey{}).(*GrossLayoutCache)
	if cache == nil || userID <= 0 || tx == nil {
		return grossLayoutCacheBase{}
	}
	var database, isolation, stamp, sdeMeta, state string
	if err := tx.QueryRow(ctx, grossLayoutCacheBaseQuery, userID).Scan(&database, &isolation, &stamp, &sdeMeta, &state); err != nil {
		return grossLayoutCacheBase{}
	}
	if database == "" || stamp == "" || (isolation != "repeatable read" && isolation != "serializable") {
		return grossLayoutCacheBase{}
	}
	h := sha256.New()
	h.Write([]byte("gross-layout-base:v1"))
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(userID))
	h.Write(buf[:])
	for _, text := range []string{database, isolation, stamp, sdeMeta, state} {
		h.Write([]byte{0})
		h.Write([]byte(text))
	}
	var key grossLayoutCacheKey
	copy(key[:], h.Sum(nil))
	return grossLayoutCacheBase{key: key, cache: cache}
}

// Batch the fingerprints for a whole queue in one trip. The stored job ID
// participates in the digest; two identical recipes do not share step keys.
const grossLayoutCacheJobQuery = `SELECT j.id,
	sha256(convert_to(jsonb_build_array(
		to_jsonb(j) - 'name' - 'note' - 'position' - 'queued' - 'revision' - 'created_at' - 'updated_at',
		(SELECT jsonb_agg(to_jsonb(t) ORDER BY t.position,t.id)
		 FROM pipeline_targets t WHERE t.job_id=j.id),
		(SELECT jsonb_agg(to_jsonb(c) ORDER BY c.product_type_id)
		 FROM pipeline_recipe_choices c WHERE c.job_id=j.id),
		(SELECT jsonb_agg(to_jsonb(o) ORDER BY o.target_id,o.product_type_id)
		 FROM pipeline_overrides o WHERE o.job_id=j.id)
	)::text,'UTF8'))
	FROM pipeline_jobs j WHERE j.user_id=$1 AND j.id=ANY($2::bigint[])`

func (b grossLayoutCacheBase) keys(ctx context.Context, tx pgx.Tx, userID int64, ids []int64) (map[int64]grossLayoutCacheKey, error) {
	if b.cache == nil || len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, grossLayoutCacheJobQuery, userID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := make(map[int64]grossLayoutCacheKey, len(ids))
	for rows.Next() {
		var id int64
		var digest []byte
		if err := rows.Scan(&id, &digest); err != nil {
			return nil, err
		}
		keys[id] = sha256.Sum256(append(b.key[:], digest...))
	}
	return keys, rows.Err()
}

func buildGrossLayoutSnapshot(input planGraphInput, facilityLocations map[int64]int64) (*grossLayoutSnapshot, error) {
	policy := &planSupplyPolicy{siteLocations: facilityLocations}
	layout, err := expandPlanGraphWithSupply(input, policy)
	if err != nil {
		return nil, err
	}
	return &grossLayoutSnapshot{layout: layout, stats: policy.stats}, nil
}

func grossLayoutSnapshotForJob(ctx context.Context, tx pgx.Tx, userID, jobID int64,
	resolveSiteFn func(context.Context, pgx.Tx, int64, Route, int64, int64) (Site, error)) (*grossLayoutSnapshot, error) {
	base := grossLayoutCacheBaseFor(ctx, tx, userID)
	keys, err := base.keys(ctx, tx, userID, []int64{jobID})
	if err != nil {
		return nil, err
	}
	key, cacheable := keys[jobID]
	if cacheable {
		if snapshot, hit := base.cache.get(key); hit {
			return snapshot, nil
		}
	}
	spec, err := loadJobPlanSpec(ctx, tx, userID, jobID, "", resolveSiteFn)
	if err != nil {
		return nil, err
	}
	input := projectionInput(spec)
	if cacheable {
		facilityLocations, err := loadFacilityLocations(ctx, tx, userID)
		if err != nil {
			return nil, err
		}
		snapshot, err := buildGrossLayoutSnapshot(input, facilityLocations)
		if err != nil {
			return nil, err
		}
		base.cache.put(key, snapshot)
		return snapshot, nil
	}
	layout, err := expandPlanGraph(input)
	if err != nil {
		return nil, err
	}
	return &grossLayoutSnapshot{layout: layout}, nil
}

// grossLayoutLinesForJob returns the immutable gross line definitions for one
// owned job. Progress validation only needs these lines, so a cache hit skips
// both plan loading and science attachment.
func (s Store) grossLayoutLinesForJob(ctx context.Context, tx pgx.Tx, userID, jobID int64) ([]GrossLine, error) {
	snapshot, err := grossLayoutSnapshotForJob(ctx, tx, userID, jobID, s.ResolveSite)
	if err != nil {
		return nil, err
	}
	return snapshot.layout.Lines, nil
}
