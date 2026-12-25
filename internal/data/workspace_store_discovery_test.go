package data

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspaceStore_UpsertFromDiscovery_PreservesDiscoveredAssistantWhenStoredEmpty(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	stored := &Workspace{
		Name:      "test-ws",
		Branch:    "test",
		Repo:      "/repo",
		Root:      "/root",
		Assistant: "",
	}
	if err := store.Save(stored); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	discovered := &Workspace{
		Name:      "test-ws",
		Branch:    "test",
		Repo:      "/repo",
		Root:      "/root",
		Assistant: "codex",
	}
	if err := store.UpsertFromDiscovery(discovered); err != nil {
		t.Fatalf("UpsertFromDiscovery() error = %v", err)
	}

	loaded, err := store.Load(stored.ID())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.Assistant != "codex" {
		t.Errorf("Assistant = %v, want 'codex'", loaded.Assistant)
	}
}

func TestWorkspaceStore_UpsertFromDiscovery_StoreWinsAndClearsArchived(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	// Stored workspace carries user-owned metadata and is archived.
	stored := &Workspace{
		Name:       "kept-name",
		Branch:     "old-branch",
		Repo:       "/repo",
		Root:       "/root",
		Assistant:  "codex",
		Scripts:    ScriptsConfig{Setup: "npm install", Run: "npm start", Archive: "cleanup.sh"},
		ScriptMode: "concurrent",
		Env:        map[string]string{"API_KEY": "secret123"},
		OpenTabs: []TabInfo{
			{Assistant: "codex", Name: "codex", SessionName: "session-x", Status: "running"},
		},
		Archived:   true,
		ArchivedAt: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := store.Save(stored); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	// Discovery re-finds the same workspace (same Repo/Root → same ID) but with
	// a new Branch and no metadata.
	discovered := &Workspace{
		Name:   "discovered-name",
		Branch: "new-branch",
		Repo:   "/repo",
		Root:   "/root",
	}
	if err := store.UpsertFromDiscovery(discovered); err != nil {
		t.Fatalf("UpsertFromDiscovery() error = %v", err)
	}

	loaded, err := store.Load(stored.ID())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	// Store-owned fields survive the rescan.
	if loaded.Scripts.Setup != "npm install" || loaded.Scripts.Run != "npm start" || loaded.Scripts.Archive != "cleanup.sh" {
		t.Errorf("Scripts = %#v, want stored scripts preserved", loaded.Scripts)
	}
	if loaded.ScriptMode != "concurrent" {
		t.Errorf("ScriptMode = %q, want concurrent (store-owned)", loaded.ScriptMode)
	}
	if loaded.Env["API_KEY"] != "secret123" {
		t.Errorf("Env[API_KEY] = %q, want secret123 (store-owned)", loaded.Env["API_KEY"])
	}
	if len(loaded.OpenTabs) != 1 || loaded.OpenTabs[0].SessionName != "session-x" {
		t.Errorf("OpenTabs = %#v, want stored tab preserved", loaded.OpenTabs)
	}
	if loaded.Assistant != "codex" {
		t.Errorf("Assistant = %q, want codex (store-owned)", loaded.Assistant)
	}
	if loaded.Name != "kept-name" {
		t.Errorf("Name = %q, want kept-name (store-owned when non-empty)", loaded.Name)
	}

	// Discovery updates Branch and clears Archived.
	if loaded.Branch != "new-branch" {
		t.Errorf("Branch = %q, want new-branch (discovery-updated)", loaded.Branch)
	}
	if loaded.Archived {
		t.Errorf("Archived = true, want cleared by discovery")
	}
	if !loaded.ArchivedAt.IsZero() {
		t.Errorf("ArchivedAt = %v, want zero after un-archive", loaded.ArchivedAt)
	}
}

// TestWorkspaceStore_UpsertFromDiscovery_ReflectsStoreID pins the merge path's
// identity contract: the caller's `discovered` object must come back carrying
// the live store key, or downstream consumers (durable port reservations,
// env building) see a workspace with no persisted identity at all.
func TestWorkspaceStore_UpsertFromDiscovery_ReflectsStoreID(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	stored := &Workspace{Name: "ws", Branch: "b", Repo: "/repo", Root: "/root"}
	if err := store.Save(stored); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	storedID, ok := stored.StoredID()
	if !ok {
		t.Fatal("saved workspace lacks StoredID")
	}

	// Merge path: the stored record exists, so discovery reconciles rather
	// than saving a fresh record — and must still stamp the caller's object.
	discovered := &Workspace{Name: "ws", Branch: "b2", Repo: "/repo", Root: "/root"}
	if err := store.UpsertFromDiscovery(discovered); err != nil {
		t.Fatalf("UpsertFromDiscovery() error = %v", err)
	}
	if id, ok := discovered.StoredID(); !ok || id != storedID {
		t.Fatalf("discovered StoredID = (%q, %v), want (%q, true)", id, ok, storedID)
	}

	// Fresh-record path: no stored workspace — Save mints the ID directly.
	fresh := &Workspace{Name: "new", Branch: "b", Repo: "/repo2", Root: "/root2"}
	if err := store.UpsertFromDiscovery(fresh); err != nil {
		t.Fatalf("UpsertFromDiscovery(fresh) error = %v", err)
	}
	if _, ok := fresh.StoredID(); !ok {
		t.Fatal("fresh discovered workspace lacks StoredID after upsert")
	}
}

func TestWorkspaceStore_UpsertFromDiscovery_LegacyKeySurvivesRebind(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)

	// Plant stored metadata under a legacy directory whose name is NOT the
	// canonical Repo+Root hash, so discovery is found via the fallback scan.
	// The persisted store key IS the identity — discovery merges in
	// place rather than rebinding the record to the path-derived key.
	legacyID := WorkspaceID("legacy_rebind_id")
	dir := filepath.Join(root, string(legacyID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	legacyMetadata := `{
		"name": "rebind-ws",
		"branch": "old-branch",
		"repo": "/repo",
		"root": "/root",
		"assistant": "codex",
		"env": {"API_KEY": "secret123"}
	}`
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(legacyMetadata), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	discovered := &Workspace{
		Name:   "rebind-ws",
		Branch: "new-branch",
		Repo:   "/repo",
		Root:   "/root",
	}
	if err := store.UpsertFromDiscovery(discovered); err != nil {
		t.Fatalf("UpsertFromDiscovery() error = %v", err)
	}

	// The computed path-hash ID differs from the legacy key.
	computedID := (Workspace{Repo: "/repo", Root: "/root"}).ComputedID()
	if computedID == legacyID {
		t.Fatalf("test setup: legacy and computed IDs must differ")
	}

	// Exactly one workspace remains — still under its persisted legacy key;
	// no canonical-keyed record is created.
	ids, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(ids) != 1 {
		t.Fatalf("List() = %v, want exactly one workspace after rebind", ids)
	}
	if ids[0] != legacyID {
		t.Fatalf("remaining id = %s, want persisted key %s", ids[0], legacyID)
	}

	// Store-owned metadata survives the merge; Branch is discovery-updated.
	loaded, err := store.Load(legacyID)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.Env["API_KEY"] != "secret123" {
		t.Errorf("Env[API_KEY] = %q, want secret123 preserved across merge", loaded.Env["API_KEY"])
	}
	if loaded.Branch != "new-branch" {
		t.Errorf("Branch = %q, want new-branch", loaded.Branch)
	}
}

// TestWorkspaceStore_UpsertFromDiscovery_KeepsBranchWhenDetached: a rebase or
// bisect detaches the worktree and git reports no branch for it. The stored
// name is the only record of which branch the workspace is on.
func TestWorkspaceStore_UpsertFromDiscovery_KeepsBranchWhenDetached(t *testing.T) {
	t.Parallel()
	store := NewWorkspaceStore(t.TempDir())
	stored := &Workspace{Name: "feat", Branch: "feat", Repo: "/repo", Root: "/root"}
	if err := store.Save(stored); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if err := store.UpsertFromDiscovery(&Workspace{Name: "feat", Repo: "/repo", Root: "/root"}); err != nil {
		t.Fatalf("UpsertFromDiscovery() error = %v", err)
	}
	loaded, err := store.Load(stored.ID())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.Branch != "feat" {
		t.Fatalf("Branch = %q, want the stored feat", loaded.Branch)
	}
}
