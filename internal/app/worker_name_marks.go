package app

import (
	"sync"
	"time"
)

// nameHarvestRefresh is how long an unchanged snapshot may go without
// being harvested again. A full pass that ends inside its budget can
// still leave a name unresolved (an ESI error on one lookup), so every
// snapshot is read again at least this often.
const nameHarvestRefresh = 6 * time.Hour

// nameHarvestMarks records, per character and snapshot kind, the fetch
// time of the snapshot the last complete name warm-up harvested and
// when, so an unchanged snapshot is neither read nor decoded again
// (warmCharacterNames). A few timestamps per active character; pruned
// to the linked characters each cycle.
type nameHarvestMarks struct {
	mu sync.Mutex
	m  map[int64]map[string]nameHarvestMark
}

type nameHarvestMark struct {
	fetched time.Time // the snapshot's fetched_at when harvested
	at      time.Time // when it was harvested
}

// fresh reports whether a snapshot fetched at fetched was harvested in
// a complete pass within nameHarvestRefresh of now.
func (n *nameHarvestMarks) fresh(characterID int64, kind string, fetched, now time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	mark, ok := n.m[characterID][kind]
	return ok && mark.fetched.Equal(fetched) && now.Sub(mark.at) < nameHarvestRefresh
}

// record replaces a character's marks after a complete pass: the kinds
// it harvested now get their fetch time, the kinds it skipped keep
// theirs, and kinds the character no longer has drop out.
func (n *nameHarvestMarks) record(characterID int64, present map[string]time.Time, harvested map[string]bool, now time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.m == nil {
		n.m = make(map[int64]map[string]nameHarvestMark)
	}
	old := n.m[characterID]
	next := make(map[string]nameHarvestMark, len(present))
	for kind, fetched := range present {
		if harvested[kind] {
			next[kind] = nameHarvestMark{fetched: fetched, at: now}
		} else if mark, ok := old[kind]; ok {
			next[kind] = mark
		}
	}
	n.m[characterID] = next
}

// prune drops characters no longer linked.
func (n *nameHarvestMarks) prune(ids []int64) {
	keep := make(map[int64]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for id := range n.m {
		if !keep[id] {
			delete(n.m, id)
		}
	}
}
