package app

import (
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHeapWatchdogSkipsBelowLimitAndUnsetLimit(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	w := newHeapWatchdog(dir)
	w.readInuse = func() int64 { return 4 << 30 }
	w.readLimit = func() int64 { return 8 << 30 }

	if path, err := w.check(now); err != nil || path != "" {
		t.Fatalf("below limit: got path=%q err=%v, want empty and nil", path, err)
	}

	w.readLimit = func() int64 { return math.MaxInt64 }
	if path, err := w.check(now); err != nil || path != "" {
		t.Fatalf("unset limit: got path=%q err=%v, want empty and nil", path, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no profiles written, got %d", len(entries))
	}
}

func TestHeapWatchdogWritesOnCrossAndHonorsCooldown(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	w := newHeapWatchdog(dir)
	w.readInuse = func() int64 { return 9 << 30 }
	w.readLimit = func() int64 { return 8 << 30 }

	first, err := w.check(base)
	if err != nil {
		t.Fatalf("first check: %v", err)
	}
	if first == "" {
		t.Fatal("expected first check to write a heap profile")
	}
	info, err := os.Stat(first)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty profile at %s: stat err=%v", first, err)
	}

	// Inside cooldown: no second dump.
	if second, err := w.check(base.Add(5 * time.Minute)); err != nil || second != "" {
		t.Fatalf("inside cooldown: got path=%q err=%v, want empty and nil", second, err)
	}

	// Past cooldown: writes a fresh timestamped profile.
	third, err := w.check(base.Add(heapDumpCooldown + time.Second))
	if err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
	if third == "" || third == first {
		t.Fatalf("expected new profile after cooldown, got %q (first was %q)", third, first)
	}
}

func TestHeapWatchdogPrunesOldProfilesBeyondKeep(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	w := newHeapWatchdog(dir)
	w.cooldown = 0
	w.keep = 3
	w.readInuse = func() int64 { return 9 << 30 }
	w.readLimit = func() int64 { return 8 << 30 }
	w.writeProf = func(dst io.Writer) error {
		_, err := dst.Write([]byte("profile"))
		return err
	}

	for i := range 5 {
		if _, err := w.check(base.Add(time.Duration(i) * time.Minute)); err != nil {
			t.Fatalf("dump %d: %v", i, err)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	var kept []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "heap-") && strings.HasSuffix(e.Name(), ".pprof") {
			kept = append(kept, e.Name())
		}
	}
	if len(kept) != 3 {
		t.Fatalf("expected 3 retained profiles, got %d: %v", len(kept), kept)
	}
	// Oldest two (12:00, 12:01) should be gone; newest three (12:02..12:04) kept.
	if _, err := os.Stat(filepath.Join(dir, "heap-20261207-120000.pprof")); !os.IsNotExist(err) {
		t.Fatalf("expected oldest profile pruned, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "heap-20261207-120400.pprof")); err != nil {
		t.Fatalf("expected newest profile kept, stat err=%v", err)
	}
}

func TestReadHeapInuseBytesPositive(t *testing.T) {
	if got := readHeapInuseBytes(); got <= 0 {
		t.Fatalf("expected positive HeapInuse from runtime/metrics, got %d", got)
	}
}
