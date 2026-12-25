package data

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspaceStorePruneStaleReconcilesOwnedState(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(filepath.Join(root, "metadata"))
	managedRoot := filepath.Join(root, "workspaces")
	registeredRepo := filepath.Join(root, "registered")
	unregisteredRepo := filepath.Join(root, "removed")
	for _, path := range []string{managedRoot, registeredRepo, unregisteredRepo} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	keepRoot := filepath.Join(managedRoot, "repo", "keep")
	orphanRoot := filepath.Join(managedRoot, "repo", "orphan-files-stay")
	archivedRoot := filepath.Join(managedRoot, "repo", "archived")
	for _, path := range []string{keepRoot, orphanRoot, archivedRoot} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	keep := NewWorkspace("keep", "keep", "main", registeredRepo, keepRoot)
	orphanOld := NewWorkspace("orphan-old", "old", "main", unregisteredRepo, orphanRoot)
	orphanFresh := NewWorkspace("orphan-fresh", "fresh", "main", unregisteredRepo, filepath.Join(orphanRoot, "fresh"))
	missing := NewWorkspace("missing", "missing", "main", registeredRepo, filepath.Join(managedRoot, "repo", "missing"))
	missing.OpenTabs = []TabInfo{{SessionName: "legacy-missing-session"}}
	archived := NewWorkspace("archived", "archived", "main", registeredRepo, archivedRoot)
	archived.Archived = true
	archived.ArchivedAt = now.Add(-8 * 24 * time.Hour)

	for _, ws := range []*Workspace{keep, orphanOld, orphanFresh, missing, archived} {
		if err := store.Save(ws); err != nil {
			t.Fatalf("Save(%s): %v", ws.Name, err)
		}
		mtime := now.Add(-2 * time.Hour)
		if ws == orphanFresh {
			mtime = now.Add(-30 * time.Minute)
		}
		if err := os.Chtimes(store.workspacePath(ws.ID()), mtime, mtime); err != nil {
			t.Fatalf("Chtimes(%s): %v", ws.Name, err)
		}
	}

	orphanLockID := WorkspaceID("orphan-lock")
	locks, err := store.lockWorkspaceIDs(orphanLockID)
	if err != nil {
		t.Fatalf("lockWorkspaceIDs: %v", err)
	}
	unlockRegistryFiles(locks)

	var cleanups []WorkspacePruneCleanup
	result, err := store.PruneStale(WorkspacePruneOptions{
		RegisteredRepos:   []string{registeredRepo},
		ManagedRoot:       managedRoot,
		Now:               now,
		OrphanGracePeriod: time.Hour,
		ArchivedRetention: 7 * 24 * time.Hour,
		BeforeWorkspaceMetadataRemove: func(cleanup WorkspacePruneCleanup) error {
			cleanups = append(cleanups, cleanup)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("PruneStale: %v", err)
	}
	if result.UnregisteredRemoved != 1 || result.MissingRootRemoved != 1 || result.ArchivedRemoved != 1 {
		t.Fatalf("unexpected prune result: %+v", result)
	}
	if result.OrphanLocksRemoved != 1 {
		t.Fatalf("orphan locks removed = %d, want 1", result.OrphanLocksRemoved)
	}
	// The cleanup callback fires for the dead-worktree removals —
	// missing_root and archived — whose sessions are orphaned dead work.
	// unregistered stays exempt: its tagged sessions may belong to another
	// live instance's workspace, so pruning must not kill them.
	cleanupByID := map[WorkspaceID]WorkspacePruneCleanup{}
	for _, c := range cleanups {
		cleanupByID[c.WorkspaceIDs[0]] = c
	}
	missingCleanup, ok := cleanupByID[missing.ID()]
	if !ok || len(missingCleanup.WorkspaceIDs) != 1 {
		t.Fatalf("missing-root cleanup = %+v, want IDs [%s]", missingCleanup, missing.ID())
	}
	if len(missingCleanup.SessionNames) != 1 || missingCleanup.SessionNames[0] != "legacy-missing-session" {
		t.Fatalf("missing-root session names = %v, want [legacy-missing-session]", missingCleanup.SessionNames)
	}
	if _, ok := cleanupByID[archived.ID()]; !ok {
		t.Fatalf("archived workspace pruned without its session cleanup (cleanups=%v)", cleanupByID)
	}
	if _, ok := cleanupByID[orphanOld.ID()]; ok {
		t.Fatalf("unregistered workspace got session cleanup — its sessions may be foreign-owned (cleanups=%v)", cleanupByID)
	}

	for _, ws := range []*Workspace{orphanOld, missing, archived} {
		if _, err := store.Load(ws.ID()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Load(%s) error = %v, want not exist", ws.Name, err)
		}
	}
	for _, ws := range []*Workspace{keep, orphanFresh} {
		if _, err := store.Load(ws.ID()); err != nil {
			t.Fatalf("Load(%s): %v", ws.Name, err)
		}
	}
	if _, err := os.Stat(orphanRoot); err != nil {
		t.Fatalf("pruning metadata removed workspace files: %v", err)
	}
	if _, err := os.Stat(store.workspaceLockPath(orphanLockID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan lock still exists, stat err = %v", err)
	}
}

func TestWorkspaceStorePruneStaleRetainsMissingRootWhenCleanupFails(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	managedRoot := filepath.Join(root, "workspaces")
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	populateManagedRoot(t, managedRoot)
	store := NewWorkspaceStore(filepath.Join(root, "metadata"))
	ws := NewWorkspace("missing", "missing", "main", repo, filepath.Join(managedRoot, "repo", "missing"))
	if err := store.Save(ws); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(store.workspacePath(ws.ID()), old, old); err != nil {
		t.Fatal(err)
	}

	result, err := store.PruneStale(WorkspacePruneOptions{
		RegisteredRepos:   []string{repo},
		ManagedRoot:       managedRoot,
		Now:               time.Now(),
		OrphanGracePeriod: time.Hour,
		BeforeWorkspaceMetadataRemove: func(WorkspacePruneCleanup) error {
			return errors.New("tmux busy")
		},
	})
	if err == nil {
		t.Fatal("expected cleanup failure")
	}
	if result.MissingRootRemoved != 0 {
		t.Fatalf("missing-root removed = %d, want 0", result.MissingRootRemoved)
	}
	if _, err := store.Load(ws.ID()); err != nil {
		t.Fatalf("metadata must remain for a later cleanup retry: %v", err)
	}
}

func TestWorkspaceStorePruneStaleCleanupIncludesComputedAlias(t *testing.T) {
	t.Parallel()
	// A record stored under a legacy key still represents the same worktree:
	// its ComputedID is the path-derived alias sessions minted before the
	// stable-ID era may carry. The missing-root cleanup must receive both
	// forms so tmux teardown can reach tags from either era.
	root := t.TempDir()
	store := NewWorkspaceStore(filepath.Join(root, "metadata"))
	managedRoot := filepath.Join(root, "workspaces")
	repo := filepath.Join(root, "repo")
	for _, path := range []string{managedRoot, repo} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	populateManagedRoot(t, managedRoot)

	ws := NewWorkspace("missing", "missing", "main", repo, filepath.Join(managedRoot, "repo", "missing"))
	if err := store.Save(ws); err != nil {
		t.Fatal(err)
	}
	computedID := ws.ComputedID()
	legacyID := WorkspaceID("legacy-record-id")
	if computedID == legacyID {
		t.Fatal("fixture must produce distinct computed and store keys")
	}
	if err := os.Rename(
		filepath.Join(store.root, string(ws.ID())),
		filepath.Join(store.root, string(legacyID)),
	); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(store.workspacePath(legacyID), old, old); err != nil {
		t.Fatal(err)
	}

	var cleanup WorkspacePruneCleanup
	called := false
	result, err := store.PruneStale(WorkspacePruneOptions{
		RegisteredRepos:   []string{repo},
		ManagedRoot:       managedRoot,
		Now:               time.Now(),
		OrphanGracePeriod: time.Hour,
		BeforeWorkspaceMetadataRemove: func(c WorkspacePruneCleanup) error {
			called = true
			cleanup = c
			return nil
		},
	})
	if err != nil {
		t.Fatalf("PruneStale: %v", err)
	}
	if !called || result.MissingRootRemoved != 1 {
		t.Fatalf("expected the missing-root cleanup, called=%v result=%+v", called, result)
	}
	got := map[WorkspaceID]bool{}
	for _, id := range cleanup.WorkspaceIDs {
		got[id] = true
	}
	if !got[legacyID] || !got[computedID] {
		t.Fatalf("cleanup IDs = %v, want both %s and %s", cleanup.WorkspaceIDs, legacyID, computedID)
	}
}

func TestWorkspaceStoreDeleteByRepoLeavesWorkspaceRoots(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(filepath.Join(root, "metadata"))
	dropRepo := filepath.Join(root, "drop")
	keepRepo := filepath.Join(root, "keep")
	dropRootA := filepath.Join(root, "workspaces", "drop", "a")
	dropRootB := filepath.Join(root, "workspaces", "drop", "b")
	for _, path := range []string{dropRootA, dropRootB} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dropA := NewWorkspace("a", "a", "main", dropRepo, dropRootA)
	dropB := NewWorkspace("b", "b", "main", dropRepo, dropRootB)
	keep := NewWorkspace("keep", "keep", "main", keepRepo, keepRepo)
	for _, ws := range []*Workspace{dropA, dropB, keep} {
		if err := store.Save(ws); err != nil {
			t.Fatal(err)
		}
	}

	removed, err := store.DeleteByRepo(dropRepo)
	if err != nil {
		t.Fatalf("DeleteByRepo: %v", err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed IDs = %v, want 2", removed)
	}
	if _, err := store.Load(keep.ID()); err != nil {
		t.Fatalf("unrelated metadata removed: %v", err)
	}
	for _, path := range []string{dropRootA, dropRootB} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("workspace root %s was removed: %v", path, err)
		}
	}
}

func TestWorkspaceStoreDeleteByRepoReturnsLegacyAndCanonicalSessionIDs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(filepath.Join(root, "metadata"))
	repo := filepath.Join(root, "repo")
	workspaceRoot := filepath.Join(root, "workspaces", "repo", "feature")
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	ws := NewWorkspace("feature", "feature", "main", repo, workspaceRoot)
	if err := store.Save(ws); err != nil {
		t.Fatal(err)
	}
	canonicalID := ws.ID()
	legacyID := WorkspaceID("legacy-record-id")
	if err := os.Rename(
		filepath.Join(store.root, string(canonicalID)),
		filepath.Join(store.root, string(legacyID)),
	); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(store.workspaceLockPath(canonicalID), store.workspaceLockPath(legacyID)); err != nil {
		t.Fatal(err)
	}

	removed, err := store.DeleteByRepo(repo)
	if err != nil {
		t.Fatal(err)
	}
	want := map[WorkspaceID]bool{legacyID: true, canonicalID: true}
	if len(removed) != len(want) {
		t.Fatalf("removed IDs = %v, want legacy and canonical IDs", removed)
	}
	for _, id := range removed {
		if !want[id] {
			t.Fatalf("unexpected removed ID %s in %v", id, removed)
		}
	}
	if _, err := os.Stat(workspaceRoot); err != nil {
		t.Fatalf("DeleteByRepo removed workspace files: %v", err)
	}
}
