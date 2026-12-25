package data

import (
	"path/filepath"
	"testing"
)

func TestWorkspaceStore_SaveRejectsNilWorkspace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	if err := store.Save(nil); err == nil {
		t.Fatalf("expected Save to reject nil workspace")
	}
}

func TestWorkspaceStore_SaveRejectsWorkspaceWithMissingIdentity(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	if err := store.Save(&Workspace{Name: "missing-repo", Root: "/root"}); err == nil {
		t.Fatalf("expected Save to reject workspace with empty repo")
	}
	if err := store.Save(&Workspace{Name: "missing-root", Repo: "/repo"}); err == nil {
		t.Fatalf("expected Save to reject workspace with empty root")
	}
}

func TestWorkspaceStore_LoadMetadataForRejectsNilWorkspace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	found, err := store.LoadMetadataFor(nil)
	if err == nil {
		t.Fatalf("expected LoadMetadataFor to reject nil workspace")
	}
	if found {
		t.Fatalf("expected found=false when workspace is nil")
	}
}

func TestWorkspaceStore_LockFileIsOutsideWorkspaceDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)
	id := WorkspaceID("abc123")

	lockPath := filepath.Clean(store.workspaceLockPath(id))
	workspaceDir := filepath.Clean(filepath.Join(root, string(id)))
	legacyLockPath := filepath.Clean(filepath.Join(workspaceDir, ".lock"))

	if filepath.Clean(filepath.Dir(lockPath)) != filepath.Clean(root) {
		t.Fatalf("expected lock file parent to be metadata root, got %s", filepath.Dir(lockPath))
	}
	if lockPath == legacyLockPath {
		t.Fatalf("lock path should not be inside workspace directory: %s", lockPath)
	}
}
