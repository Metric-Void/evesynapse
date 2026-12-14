package module

// ViewCache is a short-lived, bounded, singleflight-protected cache for
// read-only views that are pure functions of their query parameters over
// stored data. Callers must treat returned pointers as immutable (or copy
// before mutating).

import (
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type viewCacheEntry[T any] struct {
	at   time.Time
	view *T
}

// ViewCache caches pointers to T with a fixed TTL, bounded capacity with
// expired-then-oldest eviction, and in-flight request deduplication.
type ViewCache[T any] struct {
	mu      sync.Mutex
	ttl     time.Duration
	max     int
	entries map[string]viewCacheEntry[T]
	sf      singleflight.Group
}

// NewViewCache creates a ViewCache with the given TTL and maximum entry count.
func NewViewCache[T any](ttl time.Duration, max int) *ViewCache[T] {
	if max < 1 {
		max = 1
	}
	return &ViewCache[T]{
		ttl:     ttl,
		max:     max,
		entries: make(map[string]viewCacheEntry[T]),
	}
}

// Get returns the cached value for key if present and unexpired.
func (c *ViewCache[T]) Get(key string) (*T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Since(e.at) >= c.ttl {
		if ok {
			delete(c.entries, key)
		}
		return nil, false
	}
	return e.view, true
}

// Put stores view under key, evicting expired entries first and then the
// oldest remaining entries if capacity is still reached.
func (c *ViewCache[T]) Put(key string, view *T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.max {
		for k, e := range c.entries {
			if now.Sub(e.at) >= c.ttl {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= c.max {
			var oldestKey string
			var oldestAt time.Time
			first := true
			for k, e := range c.entries {
				if first || e.at.Before(oldestAt) {
					oldestKey = k
					oldestAt = e.at
					first = false
				}
			}
			if first {
				break
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = viewCacheEntry[T]{at: now, view: view}
}

// GetOrBuild returns a cached value for key or invokes build under a
// singleflight group keyed by key. If build returns store=true and a non-nil
// view, the result is cached.
func (c *ViewCache[T]) GetOrBuild(key string, build func() (*T, bool)) *T {
	if v, ok := c.Get(key); ok {
		return v
	}
	res, _, _ := c.sf.Do(key, func() (any, error) {
		if v, ok := c.Get(key); ok {
			return v, nil
		}
		v, store := build()
		if store && v != nil {
			c.Put(key, v)
		}
		return v, nil
	})
	if res == nil {
		return nil
	}
	return res.(*T)
}
