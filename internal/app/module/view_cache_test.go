package module

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestViewCacheBoundedOldestEviction(t *testing.T) {
	c := NewViewCache[int](time.Minute, 2)
	v1, v2, v3 := 1, 2, 3
	c.Put("k1", &v1)
	time.Sleep(2 * time.Millisecond)
	c.Put("k2", &v2)
	time.Sleep(2 * time.Millisecond)
	// Capacity is 2: inserting k3 should evict oldest (k1) and keep k2.
	c.Put("k3", &v3)

	if _, ok := c.Get("k1"); ok {
		t.Fatalf("expected oldest key k1 to be evicted")
	}
	if got, ok := c.Get("k2"); !ok || *got != 2 {
		t.Fatalf("expected k2=2 to remain cached, got %v %v", got, ok)
	}
	if got, ok := c.Get("k3"); !ok || *got != 3 {
		t.Fatalf("expected k3=3 to be cached, got %v %v", got, ok)
	}
}

func TestViewCacheSingleflight(t *testing.T) {
	c := NewViewCache[int](time.Minute, 8)
	var builds atomic.Int32
	gate := make(chan struct{})
	const callers = 8
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			got := c.GetOrBuild("same", func() (*int, bool) {
				builds.Add(1)
				<-gate
				v := 42
				return &v, true
			})
			if got == nil || *got != 42 {
				t.Errorf("unexpected value: %v", got)
			}
		}()
	}
	time.Sleep(10 * time.Millisecond)
	close(gate)
	wg.Wait()
	if n := builds.Load(); n != 1 {
		t.Fatalf("expected 1 singleflight build, got %d", n)
	}
}
