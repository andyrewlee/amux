package data

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/testutil/testwait"
)

func TestWorkspaceStore_NormalizesRuntime(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	// Create workspace with empty runtime
	ws := &Workspace{
		Name:    "test",
		Repo:    "/repo",
		Root:    "/root",
		Runtime: "",
	}

	if err := store.Save(ws); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	loaded, err := store.Load(ws.ID())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	// Runtime should be normalized to local-worktree
	if loaded.Runtime != RuntimeLocalWorktree {
		t.Errorf("Runtime = %v, want %v", loaded.Runtime, RuntimeLocalWorktree)
	}
}

func TestWorkspaceStore_InitializesNilEnv(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	ws := &Workspace{
		Name: "test",
		Repo: "/repo",
		Root: "/root",
		Env:  nil, // explicitly nil
	}

	if err := store.Save(ws); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	loaded, err := store.Load(ws.ID())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	// Env should not be nil after loading
	if loaded.Env == nil {
		t.Error("Env should not be nil after loading")
	}
}

func TestWorkspaceStore_LoadLegacyCreatedFormat(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	// Create a workspace with old format (Created as RFC3339 string)
	ws := &Workspace{
		Name: "legacy-test",
		Repo: "/repo",
		Root: "/root",
	}
	id := ws.ID()

	// Manually write old-format JSON with Created as string
	dir := filepath.Join(root, string(id))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	oldFormat := `{
		"name": "legacy-test",
		"repo": "/repo",
		"root": "/root",
		"created": "2024-01-15T10:30:00Z"
	}`
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(oldFormat), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	// Load should work with old format
	loaded, err := store.Load(id)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	// Verify Created was parsed correctly
	expectedTime := time.Date(2024, 1, 15, 10, 30, 0, 0, time.UTC)
	if !loaded.Created.Equal(expectedTime) {
		t.Errorf("Created = %v, want %v", loaded.Created, expectedTime)
	}
}

func TestWorkspaceStore_LoadAppliesDefaults(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	// Create a minimal workspace JSON (missing Assistant, ScriptMode, Env)
	ws := &Workspace{
		Name: "minimal-test",
		Repo: "/repo",
		Root: "/root",
	}
	id := ws.ID()

	dir := filepath.Join(root, string(id))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	minimalJSON := `{
		"name": "minimal-test",
		"repo": "/repo",
		"root": "/root",
		"branch": "main"
	}`
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(minimalJSON), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	// Load should apply defaults
	loaded, err := store.Load(id)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	// Verify defaults were applied
	if loaded.Assistant != "claude" {
		t.Errorf("Assistant = %v, want 'claude'", loaded.Assistant)
	}
	if loaded.ScriptMode != "nonconcurrent" {
		t.Errorf("ScriptMode = %v, want 'nonconcurrent'", loaded.ScriptMode)
	}
	if loaded.Env == nil {
		t.Error("Env should not be nil")
	}
	if loaded.Runtime != RuntimeLocalWorktree {
		t.Errorf("Runtime = %v, want %v", loaded.Runtime, RuntimeLocalWorktree)
	}
}

func TestWorkspaceStore_LoadAppliesConfiguredDefaultAssistant(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)
	store.SetDefaultAssistant("codex")

	ws := &Workspace{
		Name: "configured-default-test",
		Repo: "/repo",
		Root: "/root",
	}
	id := ws.ID()

	dir := filepath.Join(root, string(id))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	legacyJSON := `{
		"name": "configured-default-test",
		"repo": "/repo",
		"root": "/root",
		"branch": "main",
		"assistant": ""
	}`
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(legacyJSON), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	loaded, err := store.Load(id)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.Assistant != "codex" {
		t.Errorf("Assistant = %v, want %v", loaded.Assistant, "codex")
	}
}

func TestWorkspaceStore_ListByRepo_NormalizesSymlinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	base := t.TempDir()
	repoReal := filepath.Join(base, "repo")
	if err := os.MkdirAll(repoReal, 0o755); err != nil {
		t.Fatalf("MkdirAll(repo) error = %v", err)
	}
	repoLink := filepath.Join(base, "repo-link")
	if err := os.Symlink(repoReal, repoLink); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}

	rootReal := filepath.Join(repoReal, ".amux", "workspaces", "feature")
	if err := os.MkdirAll(rootReal, 0o755); err != nil {
		t.Fatalf("MkdirAll(rootReal) error = %v", err)
	}
	rootLink := filepath.Join(repoLink, ".amux", "workspaces", "feature")

	wsReal := &Workspace{Name: "feature", Repo: repoReal, Root: rootReal}
	wsLink := &Workspace{Name: "feature", Repo: repoLink, Root: rootLink}

	if err := store.Save(wsReal); err != nil {
		t.Fatalf("Save(wsReal) error = %v", err)
	}
	if err := store.Save(wsLink); err != nil {
		t.Fatalf("Save(wsLink) error = %v", err)
	}

	workspaces, err := store.ListByRepo(repoReal)
	if err != nil {
		t.Fatalf("ListByRepo() error = %v", err)
	}
	if len(workspaces) != 1 {
		t.Fatalf("expected 1 workspace after symlink normalization, got %d", len(workspaces))
	}
}

// TestWorkspaceStore_ListByRepoIncludingArchived_IncludesArchived asserts the
// inverse of TestWorkspaceStore_ListByRepo_SkipsArchived: ListByRepo excludes
// archived workspaces, but ListByRepoIncludingArchived (used by the
// load/reattach path) returns both live and archived workspaces for the repo.
func TestWorkspaceStore_ListByRepoIncludingArchived_IncludesArchived(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	repo := "/home/user/repo"

	active := &Workspace{Name: "active", Repo: repo, Root: "/path/to/active"}
	archived := &Workspace{Name: "old", Repo: repo, Root: "/path/to/old", Archived: true}

	if err := store.Save(active); err != nil {
		t.Fatalf("Save(active) error = %v", err)
	}
	if err := store.Save(archived); err != nil {
		t.Fatalf("Save(archived) error = %v", err)
	}

	liveOnly, err := store.ListByRepo(repo)
	if err != nil {
		t.Fatalf("ListByRepo() error = %v", err)
	}
	if len(liveOnly) != 1 {
		t.Fatalf("expected 1 workspace from ListByRepo, got %d", len(liveOnly))
	}
	if liveOnly[0].Name != "active" {
		t.Errorf("ListByRepo() returned %s, want active", liveOnly[0].Name)
	}

	both, err := store.ListByRepoIncludingArchived(repo)
	if err != nil {
		t.Fatalf("ListByRepoIncludingArchived() error = %v", err)
	}
	if len(both) != 2 {
		t.Fatalf("expected 2 workspaces from ListByRepoIncludingArchived, got %d", len(both))
	}
	names := map[string]bool{}
	for _, ws := range both {
		names[ws.Name] = true
	}
	if !names["active"] || !names["old"] {
		t.Errorf("ListByRepoIncludingArchived() = %v, want both active and old", names)
	}
}

func TestWorkspaceStore_LoadRejectsInvalidWorkspaceID(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	if _, err := store.Load(""); err == nil {
		t.Fatalf("expected Load to reject empty workspace id")
	}
	if _, err := store.Load(WorkspaceID("../escape")); err == nil {
		t.Fatalf("expected Load to reject traversal workspace id")
	}
}

func TestWorkspaceStore_DeleteWaitsForWorkspaceLock(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("windows lock implementation is best-effort")
	}
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	ws := &Workspace{
		Name: "locked-delete",
		Repo: "/home/user/repo",
		Root: "/home/user/.amux/workspaces/locked-delete",
	}
	if err := store.Save(ws); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	id := ws.ID()
	lockFile, err := lockRegistryFile(store.workspaceLockPath(id), false)
	if err != nil {
		t.Fatalf("lockRegistryFile() error = %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- store.Delete(id)
	}()

	select {
	case err := <-done:
		t.Fatalf("Delete() should block on held lock, got %v", err)
	case <-time.After(100 * time.Millisecond):
		// Expected: delete blocks until lock is released.
	}

	unlockRegistryFile(lockFile)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
	case <-time.After(testwait.FinishTimeout):
		t.Fatal("Delete() did not complete after lock release")
	}

	if _, err := os.Stat(filepath.Join(root, string(id))); !os.IsNotExist(err) {
		t.Fatalf("expected workspace directory removed, stat err=%v", err)
	}
}

func TestWorkspaceStore_DeleteRejectsInvalidWorkspaceID(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)
	marker := filepath.Join(root, "marker.txt")
	if err := os.WriteFile(marker, []byte("ok"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	if err := store.Delete(""); err == nil {
		t.Fatalf("expected Delete to reject empty workspace id")
	}
	if err := store.Delete(WorkspaceID("../escape")); err == nil {
		t.Fatalf("expected Delete to reject traversal workspace id")
	}

	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected metadata root to remain intact, stat err=%v", err)
	}
}

// TestWorkspaceStore_ListAll_ByRepoMatchesListByRepo pins the snapshot
// contract: one ListAll round serves every repo filter with results identical
// to the per-repo path for a mixed store (live + archived + other-repo).
func TestWorkspaceStore_ListAll_ByRepoMatchesListByRepo(t *testing.T) {
	t.Parallel()
	store := NewWorkspaceStore(t.TempDir())
	repo := "/home/user/repo"
	other := "/home/user/other"

	fixtures := []*Workspace{
		{Name: "live-a", Repo: repo, Root: "/path/a"},
		{Name: "live-b", Repo: repo, Root: "/path/b"},
		{Name: "archived", Repo: repo, Root: "/path/c", Archived: true},
		{Name: "foreign", Repo: other, Root: "/path/d"},
	}
	for _, ws := range fixtures {
		if err := store.Save(ws); err != nil {
			t.Fatalf("Save(%s) error = %v", ws.Name, err)
		}
	}

	set, err := store.ListAll()
	if err != nil {
		t.Fatalf("ListAll() error = %v", err)
	}
	for _, includeArchived := range []bool{false, true} {
		for _, repoPath := range []string{repo, other, "/nonexistent"} {
			var want []*Workspace
			var wantErr error
			if includeArchived {
				want, wantErr = store.ListByRepoIncludingArchived(repoPath)
			} else {
				want, wantErr = store.ListByRepo(repoPath)
			}
			got, gotErr := set.ByRepo(repoPath, includeArchived)
			if (wantErr == nil) != (gotErr == nil) {
				t.Fatalf("ByRepo(%s, %v) err mismatch: want %v got %v", repoPath, includeArchived, wantErr, gotErr)
			}
			if len(got) != len(want) {
				t.Fatalf("ByRepo(%s, %v) = %d workspaces, want %d", repoPath, includeArchived, len(got), len(want))
			}
			for i := range want {
				if got[i].Name != want[i].Name || got[i].Root != want[i].Root {
					t.Fatalf("ByRepo(%s, %v)[%d] = %s@%s, want %s@%s",
						repoPath, includeArchived, i, got[i].Name, got[i].Root, want[i].Name, want[i].Root)
				}
			}
		}
	}
}

// TestWorkspaceStore_LoadNormalizesUnknownScriptMode pins the safety
// invariant: any unrecognized persisted script_mode (a forward-versioned
// mode, a hand-edited file, corruption) loads as nonconcurrent — the
// permissive direction (concurrent runs) must never be reached through an
// unknown value.
func TestWorkspaceStore_LoadNormalizesUnknownScriptMode(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	for _, tc := range []struct {
		name   string
		stored string
		want   ScriptMode
	}{
		{"bogus value", `"bogus"`, ScriptModeNonconcurrent},
		{"forward-versioned mode", `"ask"`, ScriptModeNonconcurrent},
		{"empty string", `""`, ScriptModeNonconcurrent},
		{"missing key", ``, ScriptModeNonconcurrent},
		{"concurrent survives", `"concurrent"`, ScriptModeConcurrent},
		{"nonconcurrent survives", `"nonconcurrent"`, ScriptModeNonconcurrent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := &Workspace{Name: "ws-" + tc.name, Repo: "/repo", Root: "/root/" + tc.name}
			id := ws.ID()
			dir := filepath.Join(root, string(id))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("MkdirAll() error = %v", err)
			}
			modeLine := ""
			if tc.stored != "" {
				modeLine = `, "script_mode": ` + tc.stored
			}
			doc := `{"name": "` + ws.Name + `", "repo": "/repo", "root": "/root/x", "branch": "main"` + modeLine + `}`
			if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(doc), 0o644); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}
			loaded, err := store.Load(id)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if loaded.ScriptMode != tc.want {
				t.Fatalf("stored %s loaded as %q, want %q", tc.stored, loaded.ScriptMode, tc.want)
			}
		})
	}
}
