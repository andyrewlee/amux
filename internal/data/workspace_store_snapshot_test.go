package data

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWorkspaceRecordSet_ByRepoUsesCanonicalPathsFromSnapshot proves ByRepo
// answers from the paths ListAll resolved: once the symlink the records were
// stored under is gone, only a snapshot-time resolution can still match and
// dedup them.
func TestWorkspaceRecordSet_ByRepoUsesCanonicalPathsFromSnapshot(t *testing.T) {
	t.Parallel()
	base := NormalizePath(t.TempDir())
	realDir := filepath.Join(base, "real")
	repo := filepath.Join(realDir, "repo")
	wsRoot := filepath.Join(realDir, "ws")
	for _, path := range []string{repo, wsRoot} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	store := NewWorkspaceStore(filepath.Join(base, "metadata"))
	// Two records of one worktree under different keys, one spelled through the
	// link, plus an unreadable record whose repo hint is spelled through it.
	seed := func(id WorkspaceID, ws *Workspace) {
		t.Helper()
		if err := store.saveWorkspaceLocked(id, ws); err != nil {
			t.Fatal(err)
		}
	}
	seed("a-linked", &Workspace{Name: "linked", Repo: filepath.Join(link, "repo"), Root: filepath.Join(link, "ws"), Archived: true})
	seed("b-real", &Workspace{Name: "real", Repo: repo, Root: wsRoot})
	seed("c-linked-only", &Workspace{Name: "other", Repo: filepath.Join(link, "repo"), Root: filepath.Join(link, "other")})

	set, err := store.ListAll()
	if err != nil {
		t.Fatalf("ListAll() error = %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	got, err := set.ByRepo(repo, true)
	if err != nil {
		t.Fatalf("ByRepo() error = %v", err)
	}
	// The live record wins the dedup but keeps the first-seen position.
	if len(got) != 2 || got[0].Name != "real" || got[1].Name != "other" {
		names := make([]string, len(got))
		for i, ws := range got {
			names[i] = ws.Name
		}
		t.Fatalf("ByRepo() = %v, want [real other]", names)
	}
}

// TestWorkspaceRecordSet_ByRepoAttributesUnreadableRecordByHint: an unreadable
// record is still charged to the repo its raw JSON names, through a symlink,
// and to no other.
func TestWorkspaceRecordSet_ByRepoAttributesUnreadableRecordByHint(t *testing.T) {
	t.Parallel()
	base := NormalizePath(t.TempDir())
	repo := filepath.Join(base, "repo")
	other := filepath.Join(base, "other")
	for _, path := range []string{repo, other} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	store := NewWorkspaceStore(filepath.Join(base, "metadata"))
	if err := store.saveWorkspaceLocked("a-live", &Workspace{Name: "live", Repo: other, Root: other}); err != nil {
		t.Fatal(err)
	}
	bad := store.workspacePath("b-bad")
	if err := os.MkdirAll(filepath.Dir(bad), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte(`{"repo": "`+link+`", "name": `), 0o600); err != nil {
		t.Fatal(err)
	}

	set, err := store.ListAll()
	if err != nil {
		t.Fatalf("ListAll() error = %v", err)
	}
	if _, err := set.ByRepo(repo, true); err == nil {
		t.Fatal("the unreadable record's repo must report the failure")
	}
	if got, err := set.ByRepo(other, true); err != nil || len(got) != 1 {
		t.Fatalf("unrelated repo = %v, %v; want its one record", got, err)
	}
}
