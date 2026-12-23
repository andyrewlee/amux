package app

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/andyrewlee/amux/internal/app/workspacesvc"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/testutil"
	"github.com/andyrewlee/amux/internal/ui/center"
	"github.com/andyrewlee/amux/internal/ui/common"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
)

func TestHandlePersistDebounceSkipsWhenPersistenceDependenciesMissing(t *testing.T) {
	// nil center
	app := &App{
		center:           nil,
		workspaceService: workspacesvc.New(nil, nil, nil, ""),
		lifecycle: workspaceLifecycleState{
			persistToken: 1,
			dirty:        map[string]bool{"ws": true},
		},
	}
	cmd := app.handlePersistDebounce(persistDebounceMsg{token: 1})
	if cmd != nil {
		t.Fatal("expected nil cmd when center is nil")
	}

	// nil workspaceService
	app2 := &App{
		center:           center.New(nil),
		workspaceService: nil,
		lifecycle: workspaceLifecycleState{
			persistToken: 1,
			dirty:        map[string]bool{"ws": true},
		},
	}
	cmd2 := app2.handlePersistDebounce(persistDebounceMsg{token: 1})
	if cmd2 != nil {
		t.Fatal("expected nil cmd when workspaceService is nil")
	}
}

func TestHandlePersistDebounceSkipsMutationInFlightWorkspace(t *testing.T) {
	ws := data.NewWorkspace("feature", "feature", "main", "/repo", "/repo/feature")
	wsID := string(ws.ID())

	storeRoot := t.TempDir()
	store := data.NewWorkspaceStore(storeRoot)
	svc := workspacesvc.New(nil, store, nil, "")

	app := &App{
		center:           center.New(nil),
		workspaceService: svc,
		projects:         []data.Project{{Name: "repo", Path: "/repo", Workspaces: []data.Workspace{*ws}}},
		lifecycle: workspaceLifecycleState{
			persistToken: 1,
			dirty:        map[string]bool{wsID: true},
			phases:       map[string]lifecyclePhase{wsID: lifecycleMutating},
			localSavesAt: make(map[string]localWorkspaceSaveMarker),
		},
	}

	cmd := app.handlePersistDebounce(persistDebounceMsg{token: 1})
	if cmd != nil {
		t.Fatal("expected nil cmd when only dirty workspace is mutation-in-flight")
	}
	if !app.lifecycle.dirty[wsID] {
		t.Fatal("expected dirty marker to remain while workspace delete is in-flight")
	}
	if _, err := store.Load(ws.ID()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected workspace metadata to remain absent, err=%v", err)
	}
}

func TestDeleteFailureRequeuesAndDebouncedPersistSavesWorkspace(t *testing.T) {
	ws := data.NewWorkspace("feature", "feature", "main", "/repo", "/repo/feature")
	wsID := string(ws.ID())

	storeRoot := t.TempDir()
	store := data.NewWorkspaceStore(storeRoot)
	svc := workspacesvc.New(nil, store, nil, "")

	c := center.New(nil)
	c.SetWorkspace(ws)
	c.AddTab(&center.Tab{
		Name:      "agent",
		Assistant: "claude",
		Workspace: ws,
	})

	app := &App{
		center:           c,
		dashboard:        dashboard.New(),
		workspaceService: svc,
		projects:         []data.Project{{Name: "repo", Path: "/repo", Workspaces: []data.Workspace{*ws}}},
		lifecycle: workspaceLifecycleState{
			persistToken: 1,
			dirty:        map[string]bool{wsID: true},
			phases:       map[string]lifecyclePhase{wsID: lifecycleMutating},
			localSavesAt: make(map[string]localWorkspaceSaveMarker),
		},
	}

	if cmd := app.handlePersistDebounce(persistDebounceMsg{token: 1}); cmd != nil {
		t.Fatal("expected nil cmd while workspace delete is in-flight")
	}
	if !app.lifecycle.dirty[wsID] {
		t.Fatal("expected dirty marker to remain while delete is in-flight")
	}

	if cmd := app.handleWorkspaceDeleteFailed(messages.WorkspaceDeleteFailed{
		Workspace: ws,
		Err:       errors.New("delete failed"),
	}); cmd == nil {
		t.Fatal("expected non-nil command on delete failure")
	}
	if app.isWorkspaceMutationInFlight(wsID) {
		t.Fatal("expected mutation-in-flight marker to be cleared on delete failure")
	}

	persistCmd := app.handlePersistDebounce(persistDebounceMsg{token: app.lifecycle.persistToken})
	if persistCmd == nil {
		t.Fatal("expected debounced persistence command after delete failure requeue")
	}
	if msg := persistCmd(); msg != nil {
		t.Fatalf("expected nil tea.Msg from persistence command, got %T", msg)
	}

	loaded, err := store.Load(ws.ID())
	if err != nil {
		t.Fatalf("load after persistence: %v", err)
	}
	if len(loaded.OpenTabs) == 0 {
		t.Fatal("expected workspace tabs to be persisted after delete failure requeue")
	}
	if app.lifecycle.dirty[wsID] {
		t.Fatal("expected workspace to be cleared from dirty set after save")
	}
}

// TestHandlePersistDebounceReDirtiesWorkspaceOnSaveFailure proves a failed
// debounced Save is not silently dropped: the save goroutine reports the
// failure via persistSaveFailedMsg (it must not touch a.lifecycle.dirty
// itself — that's App state, single-writer on the Update loop), and
// handlePersistSaveFailed — the Update-loop handler for that message —
// re-dirties the workspace so a later debounce or clean shutdown retries it.
func TestHandlePersistDebounceReDirtiesWorkspaceOnSaveFailure(t *testing.T) {
	ws := data.NewWorkspace("feature", "feature", "main", "/repo", "/repo/feature")
	wsID := string(ws.ID())

	store := &testutil.FakeWorkspaceStore{SaveFunc: func(*data.Workspace) error { return errors.New("disk full") }}
	svc := workspacesvc.New(nil, store, nil, "")

	c := center.New(nil)
	c.SetWorkspace(ws)
	c.AddTab(&center.Tab{
		Name:      "agent",
		Assistant: "claude",
		Workspace: ws,
	})

	app := &App{
		center:           c,
		workspaceService: svc,
		projects:         []data.Project{{Name: "repo", Path: "/repo", Workspaces: []data.Workspace{*ws}}},
		lifecycle: workspaceLifecycleState{
			persistToken: 1,
			dirty:        map[string]bool{wsID: true},
			localSavesAt: make(map[string]localWorkspaceSaveMarker),
		},
	}

	cmd := app.handlePersistDebounce(persistDebounceMsg{token: 1})
	if cmd == nil {
		t.Fatal("expected a save command for the dirty workspace")
	}
	// handlePersistDebounce clears the dirty marker synchronously at
	// snapshot-collection time; the save itself (and any re-dirty on
	// failure) happens later, when the returned Cmd runs.
	if app.lifecycle.dirty[wsID] {
		t.Fatal("expected dirty marker cleared at snapshot time, before save runs")
	}

	msg := cmd()
	if store.LastSaved() == nil {
		t.Fatal("expected Save to have been called")
	}
	failMsg, ok := msg.(persistSaveFailedMsg)
	if !ok {
		t.Fatalf("expected persistSaveFailedMsg on save failure, got %T", msg)
	}
	if len(failMsg.workspaceIDs) != 1 || failMsg.workspaceIDs[0] != wsID {
		t.Fatalf("expected failed workspace IDs to be [%s], got %v", wsID, failMsg.workspaceIDs)
	}

	// The Update loop (not the save goroutine) performs the re-dirty.
	reDirtyCmd := app.handlePersistSaveFailed(failMsg)
	if reDirtyCmd == nil {
		t.Fatal("expected a rescheduled debounce command after save failure")
	}
	if !app.lifecycle.dirty[wsID] {
		t.Fatal("expected workspace to be re-dirtied after save failure")
	}
}

// TestHandlePersistDebounceSuccessDoesNotReDirty is the control case for
// TestHandlePersistDebounceReDirtiesWorkspaceOnSaveFailure: a successful save
// must not emit persistSaveFailedMsg and must leave the workspace clean.
func TestHandlePersistDebounceSuccessDoesNotReDirty(t *testing.T) {
	ws := data.NewWorkspace("feature", "feature", "main", "/repo", "/repo/feature")
	wsID := string(ws.ID())

	storeRoot := t.TempDir()
	store := data.NewWorkspaceStore(storeRoot)
	svc := workspacesvc.New(nil, store, nil, "")

	c := center.New(nil)
	c.SetWorkspace(ws)
	c.AddTab(&center.Tab{
		Name:      "agent",
		Assistant: "claude",
		Workspace: ws,
	})

	app := &App{
		center:           c,
		workspaceService: svc,
		projects:         []data.Project{{Name: "repo", Path: "/repo", Workspaces: []data.Workspace{*ws}}},
		lifecycle: workspaceLifecycleState{
			persistToken: 1,
			dirty:        map[string]bool{wsID: true},
			localSavesAt: make(map[string]localWorkspaceSaveMarker),
		},
	}

	cmd := app.handlePersistDebounce(persistDebounceMsg{token: 1})
	if cmd == nil {
		t.Fatal("expected a save command for the dirty workspace")
	}

	msg := cmd()
	if msg != nil {
		t.Fatalf("expected nil tea.Msg on successful save, got %T", msg)
	}
	if app.lifecycle.dirty[wsID] {
		t.Fatal("expected workspace to remain clean after a successful save")
	}

	loaded, err := store.Load(ws.ID())
	if err != nil {
		t.Fatalf("load after persistence: %v", err)
	}
	if len(loaded.OpenTabs) == 0 {
		t.Fatal("expected workspace tabs to be persisted")
	}
}

// TestPersistDebounce_MidFlightSkip_RequeuedOnShelveFailure covers the gap
// between collect-time retention and cmd-time skip: the dirty marker is
// cleared when the snapshot is collected, but the save cmd skips while the
// workspace is mid-shelve — so the shelve-failure path must re-dirty it,
// matching what handleWorkspaceDeleteFailed already does.
func TestPersistDebounce_MidFlightSkip_RequeuedOnShelveFailure(t *testing.T) {
	ws := data.NewWorkspace("feature", "feature", "main", "/repo", "/repo/feature")
	wsID := string(ws.ID())

	storeRoot := t.TempDir()
	store := data.NewWorkspaceStore(storeRoot)
	svc := workspacesvc.New(nil, store, nil, "")

	c := center.New(nil)
	c.SetWorkspace(ws)
	c.AddTab(&center.Tab{
		Name:      "agent",
		Assistant: "claude",
		Workspace: ws,
	})

	app := &App{
		center:           c,
		dashboard:        dashboard.New(),
		toast:            common.NewToastModel(),
		workspaceService: svc,
		projects:         []data.Project{{Name: "repo", Path: "/repo", Workspaces: []data.Workspace{*ws}}},
		lifecycle: workspaceLifecycleState{
			persistToken: 1,
			dirty:        map[string]bool{wsID: true},
			phases:       map[string]lifecyclePhase{},
			localSavesAt: make(map[string]localWorkspaceSaveMarker),
		},
	}
	// The service owns the cmd-time guard: the mark below lands between
	// snapshot collection and execution, and only the service's atomic
	// guard can skip the write then.
	svc.Configure(workspacesvc.Deps{
		MutationInFlight:      app.isWorkspaceMutationInFlightWS,
		MutationInFlightGuard: app.runUnlessWorkspaceMutationInFlightWS,
	})

	// Collect while clean: marker cleared, save cmd returned.
	cmd := app.handlePersistDebounce(persistDebounceMsg{token: 1})
	if cmd == nil {
		t.Fatal("expected a save command for the dirty workspace")
	}
	if app.lifecycle.dirty[wsID] {
		t.Fatal("expected dirty marker cleared at snapshot time")
	}

	// The shelve starts before the cmd runs — the save is skipped mid-flight.
	app.markWorkspaceMutationInFlight(ws, true)
	if msg := cmd(); msg != nil {
		t.Fatalf("expected nil msg (no save, no failure) from skipped save, got %T", msg)
	}
	if _, err := store.Load(ws.ID()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected the mid-flight skip to have saved nothing, err=%v", err)
	}

	// The shelve fails: the pending tab state must be requeued, not lost.
	if cmd := app.handleWorkspaceShelveFailed(messages.WorkspaceShelveFailed{
		Workspace: ws,
		Err:       errors.New("shelve failed"),
	}); cmd == nil {
		t.Fatal("expected non-nil command on shelve failure")
	}
	if app.isWorkspaceMutationInFlight(wsID) {
		t.Fatal("expected in-flight marker cleared on shelve failure")
	}
	if !app.lifecycle.dirty[wsID] {
		t.Fatal("expected shelve failure to re-dirty the skipped workspace")
	}

	persistCmd := app.handlePersistDebounce(persistDebounceMsg{token: app.lifecycle.persistToken})
	if persistCmd == nil {
		t.Fatal("expected debounced persistence command after shelve-failure requeue")
	}
	if msg := persistCmd(); msg != nil {
		t.Fatalf("expected nil tea.Msg from persistence command, got %T", msg)
	}
	loaded, err := store.Load(ws.ID())
	if err != nil {
		t.Fatalf("load after persistence: %v", err)
	}
	if len(loaded.OpenTabs) == 0 {
		t.Fatal("expected workspace tabs persisted after shelve-failure requeue")
	}
}
