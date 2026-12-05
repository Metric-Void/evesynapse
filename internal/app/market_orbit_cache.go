package app

import "sync"

// orbitTypeCache holds each character's orbit coverage types
// (orbitCharacterTypes) under the stamp of the snapshots and contract
// lists they came from (orbitStamps), so a cycle re-reads and
// re-decodes only characters whose data changed. One sorted type list
// per active character; characters that leave are pruned each pass.
// Not filled under LOW_RAM_MODE=1.
type orbitTypeCache struct {
	mu      sync.Mutex
	entries map[int64]orbitTypeEntry
}

type orbitTypeEntry struct {
	stamp string
	types []int64
}

// get returns a character's cached types when its stamp still matches.
func (c *orbitTypeCache) get(characterID int64, stamp string) ([]int64, bool) {
	if stamp == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[characterID]
	if !ok || e.stamp != stamp {
		return nil, false
	}
	return e.types, true
}

func (c *orbitTypeCache) put(characterID int64, stamp string, types []int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[int64]orbitTypeEntry)
	}
	c.entries[characterID] = orbitTypeEntry{stamp: stamp, types: types}
}

// prune drops characters no longer in ids.
func (c *orbitTypeCache) prune(ids []int64) {
	keep := make(map[int64]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.entries {
		if !keep[id] {
			delete(c.entries, id)
		}
	}
}
