package data

import (
	"os"
	"testing"
	"time"
)

// TestWorkspaceStore_DeleteTombstone covers the tombstone lifecycle: MarkDeleting
// makes IsDeleting true, ClearDeleting removes the marker without touching
// metadata, and Delete removes the marker along with the whole metadata dir.
func TestWorkspaceStore_DeleteTombstone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	ws := &Workspace{Name: "tomb", Repo: "/repo", Root: "/repo/tomb"}
	if err := store.Save(ws); err != nil {
		t.Fatalf("Save: %v", err)
	}
	id := ws.ID()

	if store.IsDeleting(id) {
		t.Fatal("a fresh workspace must not be marked deleting")
	}

	if err := store.MarkDeleting(id); err != nil {
		t.Fatalf("MarkDeleting: %v", err)
	}
	if !store.IsDeleting(id) {
		t.Fatal("expected IsDeleting true after MarkDeleting")
	}

	// ClearDeleting removes only the marker; the metadata survives.
	if err := store.ClearDeleting(id); err != nil {
		t.Fatalf("ClearDeleting: %v", err)
	}
	if store.IsDeleting(id) {
		t.Fatal("expected marker cleared after ClearDeleting")
	}
	if _, err := store.Load(id); err != nil {
		t.Fatalf("metadata must survive ClearDeleting: %v", err)
	}
	// Clearing an already-clear tombstone is not an error.
	if err := store.ClearDeleting(id); err != nil {
		t.Fatalf("ClearDeleting (idempotent): %v", err)
	}

	// A surviving tombstone (crash before metadata removal) is cleared by Delete
	// along with the whole directory.
	if err := store.MarkDeleting(id); err != nil {
		t.Fatalf("re-MarkDeleting: %v", err)
	}
	if err := store.Delete(id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if store.IsDeleting(id) {
		t.Fatal("Delete must clear the tombstone with the directory")
	}
	if _, err := store.Load(id); err == nil {
		t.Fatal("metadata must be gone after Delete")
	}
}

// TestWorkspaceStore_ClearDeletingOlderThan covers the age check: only a marker
// past the age goes, and a marker rewritten by a new delete is young again.
func TestWorkspaceStore_ClearDeletingOlderThan(t *testing.T) {
	t.Parallel()
	store := NewWorkspaceStore(t.TempDir())
	ws := &Workspace{Name: "tomb", Repo: "/repo", Root: "/repo/tomb"}
	if err := store.Save(ws); err != nil {
		t.Fatalf("Save: %v", err)
	}
	id := ws.ID()
	mark := func(age time.Duration) {
		t.Helper()
		if err := store.MarkDeleting(id); err != nil {
			t.Fatalf("MarkDeleting: %v", err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(store.deletingMarkerPath(id), at, at); err != nil {
			t.Fatal(err)
		}
	}
	expire := func(want bool) {
		t.Helper()
		cleared, err := store.ClearDeletingOlderThan(id, time.Hour)
		if err != nil {
			t.Fatalf("ClearDeletingOlderThan: %v", err)
		}
		if cleared != want {
			t.Fatalf("cleared = %v, want %v", cleared, want)
		}
	}

	expire(false) // no marker at all

	for _, young := range []time.Duration{0, 50 * time.Minute, -2 * time.Hour} {
		mark(young)
		expire(false)
		if !store.IsDeleting(id) {
			t.Fatalf("marker aged %s was cleared", young)
		}
	}

	mark(2 * time.Hour)
	if err := store.MarkDeleting(id); err != nil { // a new delete starts
		t.Fatalf("MarkDeleting: %v", err)
	}
	expire(false)

	mark(2 * time.Hour)
	expire(true)
	if store.IsDeleting(id) {
		t.Fatal("an old marker must be cleared")
	}
	if _, err := store.Load(id); err != nil {
		t.Fatalf("metadata must survive the clear: %v", err)
	}
}
