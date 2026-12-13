package app

// A short-lived cache for anonymous views that are pure functions of
// their query parameters over stored data (the market browser, the
// Trends screen, LP store, Sovereignty tracker). Their underlying rows
// change at sweep cadence, so a view built seconds ago is still the
// truth; caching it with singleflight turns a burst or scripted loop
// over the expensive ranking queries into memory reads. Entries are
// shared pointers: builders and templates only ever read a built view
// (or clone before attaching per-user state).

import (
	"time"

	"evesynapse/internal/app/module"
)

type viewCache[T any] struct {
	*module.ViewCache[T]
}

func newViewCache[T any](ttl time.Duration, max int) *viewCache[T] {
	return &viewCache[T]{ViewCache: module.NewViewCache[T](ttl, max)}
}

func (c *viewCache[T]) get(key string) (*T, bool) {
	return c.ViewCache.Get(key)
}

func (c *viewCache[T]) put(key string, view *T) {
	c.ViewCache.Put(key, view)
}

func (c *viewCache[T]) getOrBuild(key string, build func() (*T, bool)) *T {
	return c.ViewCache.GetOrBuild(key, build)
}
