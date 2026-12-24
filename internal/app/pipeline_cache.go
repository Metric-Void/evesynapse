package app

import (
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync"

	"evesynapse/internal/esi"
)

// The pipeline supply path decodes large stored asset snapshots and job feeds
// and builds the asset containment tree on every request. PipelineQueueSupply
// is read on every pipeline page calculation, so the parsed snapshots and the
// structural asset trees are cached across requests in a small bounded LRU.
//
// Safety properties:
//   - Entries are keyed by the account, owner kind/ID and snapshot kind, so a
//     cached snapshot is never visible to another user or owner.
//   - Each entry records the digest of the exact stored payload it was parsed
//     from. A changed snapshot payload (even with an unchanged fetched_at)
//     misses immediately and replaces the old entry.
//   - Cached slices/maps are immutable and are cloned before being returned to
//     callers, so request-local mutation cannot affect other requests.
//   - Only selection-independent data is cached: parsed items, the structural
//     containment tree and parsed job feeds. Source selection, authorization,
//     site verification and SDE type classification still run per request.
//   - Total memory is bounded by an entry count and a byte budget.

const (
	pipelineSnapshotCacheDefaultMaxEntries = 64
	pipelineSnapshotCacheDefaultMaxBytes   = int64(128 << 20)
	pipelineSnapshotCacheMaxEntryBytes     = int64(64 << 20)
	pipelineSnapshotCacheEntryOverhead     = int64(512)
	pipelineAssetSnapshotBytesPerItem      = int64(256)
	pipelineJobSnapshotBytesPerItem        = int64(256)
)

type pipelineSnapshotCacheKey struct {
	UserID    int64
	Corporate bool
	OwnerID   int64
	Kind      string
}

func (k pipelineSnapshotCacheKey) valid() bool {
	return k.UserID > 0 && k.OwnerID > 0 && k.Kind != ""
}

type pipelineCachedAssetSnapshot struct {
	items   []esi.Asset
	tree    *pipelineAssetTree
	treeErr error
}

type pipelineSnapshotCacheEntry struct {
	key     pipelineSnapshotCacheKey
	digest  [sha256.Size]byte
	asset   *pipelineCachedAssetSnapshot
	jobs    esi.IndustryJobs
	hasJobs bool
	charge  int64
}

type pipelineSnapshotCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	usedBytes  int64
	ll         *list.List
	entries    map[pipelineSnapshotCacheKey]*list.Element
}

func (c *pipelineSnapshotCache) ensureLocked() {
	if c.ll == nil {
		c.ll = list.New()
	}
	if c.entries == nil {
		c.entries = make(map[pipelineSnapshotCacheKey]*list.Element)
	}
	if c.maxEntries <= 0 {
		c.maxEntries = pipelineSnapshotCacheDefaultMaxEntries
	}
	if c.maxBytes <= 0 {
		c.maxBytes = pipelineSnapshotCacheDefaultMaxBytes
	}
}

func (c *pipelineSnapshotCache) removeLocked(el *list.Element) {
	entry := el.Value.(pipelineSnapshotCacheEntry)
	c.usedBytes -= entry.charge
	if c.usedBytes < 0 {
		c.usedBytes = 0
	}
	c.ll.Remove(el)
	delete(c.entries, entry.key)
}

func (c *pipelineSnapshotCache) lookupLocked(key pipelineSnapshotCacheKey, digest [sha256.Size]byte) (pipelineSnapshotCacheEntry, bool) {
	c.ensureLocked()
	el, ok := c.entries[key]
	if !ok {
		return pipelineSnapshotCacheEntry{}, false
	}
	entry := el.Value.(pipelineSnapshotCacheEntry)
	if entry.digest != digest {
		// Snapshot content changed: drop the old parsed form rather than
		// retaining stale data or growing the cache with old payloads.
		c.removeLocked(el)
		return pipelineSnapshotCacheEntry{}, false
	}
	c.ll.MoveToFront(el)
	return entry, true
}

func (c *pipelineSnapshotCache) getAsset(key pipelineSnapshotCacheKey, digest [sha256.Size]byte) (pipelineCachedAssetSnapshot, bool) {
	if !key.valid() {
		return pipelineCachedAssetSnapshot{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.lookupLocked(key, digest)
	if !ok || entry.asset == nil {
		return pipelineCachedAssetSnapshot{}, false
	}
	return *entry.asset, true
}

func (c *pipelineSnapshotCache) getJobs(key pipelineSnapshotCacheKey, digest [sha256.Size]byte) (esi.IndustryJobs, bool) {
	if !key.valid() {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.lookupLocked(key, digest)
	if !ok || !entry.hasJobs {
		return nil, false
	}
	return clonePipelineJobs(entry.jobs), true
}

func (c *pipelineSnapshotCache) storeLocked(entry pipelineSnapshotCacheEntry) {
	if !entry.key.valid() || entry.charge <= 0 {
		return
	}
	c.ensureLocked()
	if entry.charge > pipelineSnapshotCacheMaxEntryBytes || entry.charge > c.maxBytes {
		return
	}
	if el, ok := c.entries[entry.key]; ok {
		c.removeLocked(el)
	}
	el := c.ll.PushFront(entry)
	c.entries[entry.key] = el
	c.usedBytes += entry.charge
	for len(c.entries) > c.maxEntries || c.usedBytes > c.maxBytes {
		last := c.ll.Back()
		if last == nil {
			break
		}
		c.removeLocked(last)
	}
}

func (c *pipelineSnapshotCache) putAsset(key pipelineSnapshotCacheKey, digest [sha256.Size]byte, value pipelineCachedAssetSnapshot) {
	if !key.valid() {
		return
	}
	charge := pipelineSnapshotCacheEntryOverhead + int64(len(value.items))*pipelineAssetSnapshotBytesPerItem
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := pipelineSnapshotCacheEntry{
		key:    key,
		digest: digest,
		asset:  &value,
		charge: charge,
	}
	c.storeLocked(entry)
}

func (c *pipelineSnapshotCache) putJobs(key pipelineSnapshotCacheKey, digest [sha256.Size]byte, jobs esi.IndustryJobs) {
	if !key.valid() {
		return
	}
	charge := pipelineSnapshotCacheEntryOverhead + int64(len(jobs))*pipelineJobSnapshotBytesPerItem
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := pipelineSnapshotCacheEntry{
		key:     key,
		digest:  digest,
		jobs:    jobs,
		hasJobs: true,
		charge:  charge,
	}
	c.storeLocked(entry)
}

// stats returns the current entry count and charged bytes. Tests and memory
// diagnostics use it; the cache itself never exposes its entries.
func (c *pipelineSnapshotCache) stats() (entries int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.usedBytes
}

func (c *pipelineSnapshotCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.ll = nil
	c.usedBytes = 0
}

func clonePipelineAssets(items []esi.Asset) []esi.Asset {
	if items == nil {
		return nil
	}
	out := make([]esi.Asset, len(items))
	copy(out, items)
	return out
}

func clonePipelineJobs(jobs esi.IndustryJobs) esi.IndustryJobs {
	if jobs == nil {
		return nil
	}
	out := make(esi.IndustryJobs, len(jobs))
	copy(out, jobs)
	return out
}

func pipelineSnapshotDigest(payload []byte) [sha256.Size]byte {
	return sha256.Sum256(payload)
}

func (app *Application) pipelineSnapshotCacheEnabled() bool {
	return app != nil && !app.cfg.lowRAMMode
}

// pipelineAssetSnapshotFromPayload returns the parsed asset items and their
// structural containment tree for one authorized snapshot payload. The
// selection rules and SDE classification are deliberately not part of this
// cache; callers apply them to the returned content.
func (app *Application) pipelineAssetSnapshotFromPayload(userID int64, corporate bool, ownerID int64, kind string, payload []byte) (pipelineCachedAssetSnapshot, error) {
	key := pipelineSnapshotCacheKey{UserID: userID, Corporate: corporate, OwnerID: ownerID, Kind: kind}
	useCache := app.pipelineSnapshotCacheEnabled() && key.valid()
	var digest [sha256.Size]byte
	if useCache && len(payload) > 0 {
		digest = pipelineSnapshotDigest(payload)
		if cached, ok := app.pipelineCache.getAsset(key, digest); ok {
			return cached, nil
		}
	}
	if len(payload) == 0 {
		return pipelineCachedAssetSnapshot{}, fmt.Errorf("invalid asset snapshot")
	}
	items := []esi.Asset{}
	if err := json.Unmarshal(payload, &items); err != nil || items == nil {
		return pipelineCachedAssetSnapshot{}, fmt.Errorf("invalid asset snapshot")
	}
	tree, treeErr := newPipelineAssetTree(items)
	value := pipelineCachedAssetSnapshot{items: items, tree: tree, treeErr: treeErr}
	if useCache {
		app.pipelineCache.putAsset(key, digest, value)
	}
	return value, nil
}

// pipelineJobSnapshotFromPayload returns one parsed industry job feed. The
// returned slice is always a copy so callers cannot mutate cached entries.
func (app *Application) pipelineJobSnapshotFromPayload(userID int64, corporate bool, ownerID int64, kind string, payload []byte) (esi.IndustryJobs, error) {
	key := pipelineSnapshotCacheKey{UserID: userID, Corporate: corporate, OwnerID: ownerID, Kind: kind}
	useCache := app.pipelineSnapshotCacheEnabled() && key.valid()
	var digest [sha256.Size]byte
	if useCache {
		digest = pipelineSnapshotDigest(payload)
		if jobs, ok := app.pipelineCache.getJobs(key, digest); ok {
			return jobs, nil
		}
	}
	var jobs esi.IndustryJobs
	if err := json.Unmarshal(payload, &jobs); err != nil {
		return nil, err
	}
	if useCache {
		app.pipelineCache.putJobs(key, digest, clonePipelineJobs(jobs))
	}
	return clonePipelineJobs(jobs), nil
}
