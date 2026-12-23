package app

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/andyrewlee/amux/internal/app/workspacesvc"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/ui/center"
)

func TestPersistAllWorkspacesNowSavesExplicitlyEmptyTabs(t *testing.T) {
	ws := data.NewWorkspace("test-ws", "main", "main", "/repo", "/repo")
	wsID := string(ws.ID())

	storeRoot := t.TempDir()
	store := data.NewWorkspaceStore(storeRoot)

	// Save initial workspace with a tab so we can verify it gets updated to empty
	ws.OpenTabs = []data.TabInfo{{Name: "old-tab", Assistant: "claude"}}
	if err := store.Save(ws); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	c := center.New(nil)
	c.SetWorkspace(ws)
	// Add a tab then close it so the workspace has explicit empty state
	tab := &center.Tab{
		Name:      "agent",
		Assistant: "claude",
		Workspace: ws,
	}
	c.AddTab(tab)
	// Close the tab — tab has no session/agent so close is lightweight
	_ = c.CloseActiveTab()

	// After close: tabs list is empty but workspace state map entry exists
	tabs, _ := c.GetTabsInfoForWorkspace(wsID)
	if len(tabs) != 0 {
		t.Fatalf("expected 0 tabs after close, got %d", len(tabs))
	}
	if !c.HasWorkspaceState(wsID) {
		t.Fatal("expected HasWorkspaceState=true after close")
	}

	svc := workspacesvc.New(nil, store, nil, "")

	// Clear old tabs from in-memory workspace before persist
	ws.OpenTabs = nil
	app := &App{
		center:           c,
		workspaceService: svc,
		projects:         []data.Project{{Name: "p", Path: "/repo", Workspaces: []data.Workspace{*ws}}},
		lifecycle: workspaceLifecycleState{
			dirty: make(map[string]bool),
		},
	}

	app.persistAllWorkspacesNow()

	// Reload from store and verify the workspace was saved with empty tabs
	loaded, err := store.Load(ws.ID())
	if err != nil {
		t.Fatalf("load after persist: %v", err)
	}
	if len(loaded.OpenTabs) != 0 {
		t.Fatalf("expected 0 open tabs after persist, got %d", len(loaded.OpenTabs))
	}
}

func TestPersistAllWorkspacesNowSkipsMutationInFlightWorkspace(t *testing.T) {
	// Shutdown must not save a workspace while its delete is in flight. The delete
	// can remove the worktree and metadata while shutdown persistence is still
	// collecting state, and a later save would recreate dir-less metadata.
	wsRoot := t.TempDir()
	ws := data.NewWorkspace("test-ws", "feature", "main", "/repo", wsRoot)
	wsID := string(ws.ID())

	storeRoot := t.TempDir()
	store := data.NewWorkspaceStore(storeRoot)

	c := center.New(nil)
	c.SetWorkspace(ws)
	tab := &center.Tab{
		Name:      "agent",
		Assistant: "claude",
		Workspace: ws,
	}
	c.AddTab(tab)

	svc := workspacesvc.New(nil, store, nil, "")
	app := &App{
		center:           c,
		workspaceService: svc,
		projects:         []data.Project{{Name: "p", Path: "/repo", Workspaces: []data.Workspace{*ws}}},
		lifecycle: workspaceLifecycleState{
			dirty:  make(map[string]bool),
			phases: map[string]lifecyclePhase{wsID: lifecycleMutating},
		},
	}

	app.persistAllWorkspacesNow()

	if _, err := store.Load(ws.ID()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected mutation-in-flight workspace metadata to remain absent, err=%v", err)
	}
}

func TestPersistWorkspaceTabsInitializesDirtyMap(t *testing.T) {
	app := &App{
		lifecycle: workspaceLifecycleState{
			dirty: nil, // explicitly nil
		},
	}

	cmd := app.persistWorkspaceTabs("ws-123")
	if cmd == nil {
		t.Fatal("expected a debounce command, got nil")
	}
	if app.lifecycle.dirty == nil {
		t.Fatal("expected dirtyWorkspaces to be initialized")
	}
	if !app.lifecycle.dirty["ws-123"] {
		t.Fatal("expected ws-123 to be marked dirty")
	}
}

func TestPersistWorkspaceTabsSkipsMutationInFlightWorkspace(t *testing.T) {
	app := &App{
		lifecycle: workspaceLifecycleState{
			dirty:  make(map[string]bool),
			phases: map[string]lifecyclePhase{"ws-123": lifecycleMutating},
		},
	}

	cmd := app.persistWorkspaceTabs("ws-123")
	if cmd != nil {
		t.Fatal("expected no debounce command for mutating workspace")
	}
	if app.lifecycle.dirty["ws-123"] {
		t.Fatal("did not expect mutating workspace to be marked dirty")
	}
}
