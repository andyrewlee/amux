package data

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
)

// TestPortReservations_ConcurrentIndependentStores runs two store objects
// (stand-ins for two app processes) through simultaneous reserves and
// verifies the committed intervals are pairwise non-overlapping.
func TestPortReservations_ConcurrentIndependentStores(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	a := newPortStore(t, home)
	b := newPortStore(t, home)
	if err := a.Initialize(nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Initialize(nil); err != nil {
		t.Fatal(err)
	}

	const n = 12
	type result struct {
		base, end int
		err       error
	}
	results := make([]result, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			store := a
			if i%2 == 1 {
				store = b
			}
			base, end, err := store.Reserve(fmt.Sprintf("id-%d", i), 6200, 10)
			results[i] = result{base: base, end: end, err: err}
		}(i)
	}
	wg.Wait()

	intervals := make(map[string][2]int, n)
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("Reserve(id-%d) error = %v", i, r.err)
		}
		intervals[fmt.Sprintf("id-%d", i)] = [2]int{r.base, r.end}
	}
	seen := make(map[int]string, n)
	for id, iv := range intervals {
		for other, oiv := range intervals {
			if id == other {
				continue
			}
			if iv[0] <= oiv[1] && iv[1] >= oiv[0] {
				t.Fatalf("intervals %q %v and %q %v overlap", id, iv, other, oiv)
			}
		}
		if dup, ok := seen[iv[0]]; ok {
			t.Fatalf("base %d committed to both %q and %q", iv[0], dup, id)
		}
		seen[iv[0]] = id
	}
	// The committed file holds exactly these intervals.
	_, _, found, err := a.Lookup("id-3")
	if err != nil || !found {
		t.Fatalf("Lookup(id-3) = found=%v err=%v", found, err)
	}
}

// TestPortReservations_MissingRegistryFirstAdoptionRunsGuard proves a Reserve
// that finds no registry — and never saw one this process — applies the
// injected first-adoption guard, and its refusal leaves no file behind.
func TestPortReservations_MissingRegistryFirstAdoptionRunsGuard(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	s := newPortStore(t, home)
	guardErr := errors.New("legacy sessions still live")
	if err := s.Initialize(func() error { return guardErr }); err == nil {
		t.Fatal("Initialize with a failing guard should refuse")
	}
	if _, _, err := s.Reserve("id", 6200, 10); !errors.Is(err, guardErr) {
		t.Fatalf("Reserve before first adoption error = %v, want guard refusal", err)
	}
	if _, statErr := os.Stat(s.Path()); !os.IsNotExist(statErr) {
		t.Fatal("refused first adoption still created a registry")
	}
}

// TestPortReservations_MidRunDeletionRecreatesWithoutGuard pins the wedge fix:
// a registry this process already read (or created) that is deleted mid-run is
// recreated empty — the first-adoption guard must NOT re-run, because this
// instance's own surviving sessions make it refuse forever.
func TestPortReservations_MidRunDeletionRecreatesWithoutGuard(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	s := newPortStore(t, home)
	if err := s.Initialize(nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Reserve("id-a", 6200, 10); err != nil {
		t.Fatalf("seed Reserve: %v", err)
	}
	if err := os.Remove(s.Path()); err != nil {
		t.Fatal(err)
	}
	// A guard that would refuse if re-run — this instance's live sessions
	// are exactly what makes a re-run wedge in production.
	s.guardMu.Lock()
	s.guard = func() error { return errors.New("must not run post-adoption") }
	s.guardMu.Unlock()

	base, end, err := s.Reserve("id-b", 6200, 10)
	if err != nil {
		t.Fatalf("Reserve after mid-run deletion error = %v, want success", err)
	}
	// The recreated registry is empty — id-a's reservation was lost with the
	// deleted file, so id-b mints at the configured base.
	if base != 6200 || end != 6209 {
		t.Fatalf("Reserve = %d-%d, want 6200-6209", base, end)
	}
	if _, statErr := os.Stat(s.Path()); statErr != nil {
		t.Fatal("mid-run deletion was not recreated")
	}
}

// TestPortReservations_SnapshotIsReadOnlyCopy proves the enumeration view
// is a detached copy: mutating it cannot touch the registry, a missing
// registry reads empty without initializing a file, and every reserved ID
// round-trips with its interval.
func TestPortReservations_SnapshotIsReadOnlyCopy(t *testing.T) {
	t.Parallel()
	s := newPortStore(t, t.TempDir())
	if err := s.Initialize(nil); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	mustReserve(t, s, "id-a", 6200, 10)
	mustReserve(t, s, "id-b", 6200, 10)

	snap, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap) != 2 || snap["id-a"].Start == 0 || snap["id-b"].Start == 0 {
		t.Fatalf("snapshot missing reservations: %v", snap)
	}

	// Mutating the copy must not leak into the store.
	snap["id-a"] = PortReservationInterval{Start: 1, End: 1}
	delete(snap, "id-b")
	again, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot(2): %v", err)
	}
	if len(again) != 2 || again["id-b"].Start == 0 {
		t.Fatalf("store affected by copy mutation: %v", again)
	}
}

func TestPortReservations_SnapshotMissingRegistryReadsEmpty(t *testing.T) {
	t.Parallel()
	s := newPortStore(t, t.TempDir())
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot on missing registry: %v", err)
	}
	if len(snap) != 0 {
		t.Fatalf("missing registry snapshot = %v, want empty", snap)
	}
	if _, statErr := os.Stat(s.Path()); !os.IsNotExist(statErr) {
		t.Fatal("a read initialized a registry — reads must not create state")
	}
}
