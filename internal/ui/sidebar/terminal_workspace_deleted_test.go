package sidebar

import (
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	appPty "github.com/andyrewlee/amux/internal/pty"
)

// --- handleWorkspaceDeleted ---------------------------------------------

func TestHandleWorkspaceDeletedNilWorkspaceIsNoop(t *testing.T) {
	// A delete message with a nil Workspace must short-circuit to a nil command
	// and must not touch any tracking maps.
	ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
	wsID := string(ws.ID())
	m := NewTerminalModel()
	m.tabs.ByWorkspace[wsID] = []*TerminalTab{{ID: generateTerminalTabID(), State: &TerminalState{}}}
	m.markPendingCreation(wsID)

	cmd := m.handleWorkspaceDeleted(messages.WorkspaceDeleted{Workspace: nil})

	if cmd != nil {
		t.Fatalf("expected nil command for a nil workspace, got %T", cmd())
	}
	if _, ok := m.tabs.ByWorkspace[wsID]; !ok {
		t.Fatal("expected existing tabs to be left untouched for a nil-workspace message")
	}
	if _, ok := m.pendingCreation[wsID]; !ok {
		t.Fatal("expected pending-creation marker untouched for a nil-workspace message")
	}
}

func TestHandleWorkspaceDeletedTearsDownTabs(t *testing.T) {
	// Deleting a workspace must close each tab's terminal, clear Running, reset
	// the restart backoff, and drop the workspace from both tracking maps.
	ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
	wsID := string(ws.ID())

	state1 := &TerminalState{Terminal: &appPty.Terminal{}, tab: tabRunning}
	state1.RestartBackoff = 5 * time.Second
	state2 := &TerminalState{Terminal: &appPty.Terminal{}, tab: tabRunning}
	state2.RestartBackoff = 9 * time.Second

	m := NewTerminalModel()
	m.tabs.ByWorkspace[wsID] = []*TerminalTab{
		{ID: generateTerminalTabID(), Name: "Terminal 1", State: state1},
		{ID: generateTerminalTabID(), Name: "Terminal 2", State: state2},
	}
	m.tabs.ActiveByWorkspace[wsID] = 1
	m.markPendingCreation(wsID)

	cmd := m.handleWorkspaceDeleted(messages.WorkspaceDeleted{Workspace: ws})

	if cmd != nil {
		t.Fatalf("expected nil command after teardown, got %T", cmd())
	}

	for i, st := range []*TerminalState{state1, state2} {
		st.mu.Lock()
		running := st.tab == tabRunning
		backoff := st.RestartBackoff
		term := st.Terminal
		st.mu.Unlock()
		if running {
			t.Fatalf("tab %d: expected Running cleared after workspace delete", i)
		}
		if backoff != 0 {
			t.Fatalf("tab %d: expected RestartBackoff reset to 0, got %d", i, backoff)
		}
		// Close() nils out the underlying pty file but the wrapper pointer is
		// retained; assert the wrapper reports itself closed instead.
		if term == nil {
			t.Fatalf("tab %d: expected the Terminal wrapper to remain set", i)
		}
		if !term.IsClosed() {
			t.Fatalf("tab %d: expected the closed terminal to report not running", i)
		}
	}

	if _, ok := m.tabs.ByWorkspace[wsID]; ok {
		t.Fatal("expected the workspace dropped from the tabs map")
	}
	if _, ok := m.tabs.ActiveByWorkspace[wsID]; ok {
		t.Fatal("expected the workspace dropped from the active-index map")
	}
	if _, ok := m.pendingCreation[wsID]; ok {
		t.Fatal("expected the pending-creation marker cleared")
	}
}

func TestHandleWorkspaceDeletedHandlesNilStateAndTerminal(t *testing.T) {
	// Tabs with a nil State, or a non-nil State without a live Terminal, must be
	// torn down without panicking on the nil guards.
	ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
	wsID := string(ws.ID())

	stateNoTerm := &TerminalState{tab: tabRunning}
	stateNoTerm.RestartBackoff = 3 * time.Second

	m := NewTerminalModel()
	m.tabs.ByWorkspace[wsID] = []*TerminalTab{
		{ID: generateTerminalTabID(), Name: "nil state", State: nil},
		{ID: generateTerminalTabID(), Name: "no terminal", State: stateNoTerm},
	}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.markPendingCreation(wsID)

	cmd := m.handleWorkspaceDeleted(messages.WorkspaceDeleted{Workspace: ws})

	if cmd != nil {
		t.Fatalf("expected nil command, got %T", cmd())
	}
	stateNoTerm.mu.Lock()
	running := stateNoTerm.tab == tabRunning
	backoff := stateNoTerm.RestartBackoff
	stateNoTerm.mu.Unlock()
	if running {
		t.Fatal("expected Running cleared on the terminal-less tab")
	}
	if backoff != 0 {
		t.Fatalf("expected RestartBackoff reset on the terminal-less tab, got %d", backoff)
	}
	if _, ok := m.tabs.ByWorkspace[wsID]; ok {
		t.Fatal("expected the workspace dropped from the tabs map")
	}
}

func TestHandleWorkspaceDeletedUnknownWorkspaceIsSafe(t *testing.T) {
	// Deleting a workspace that has no tracked tabs must not panic and must leave
	// other workspaces' tabs intact while still clearing any (absent) pending
	// marker.
	tracked := data.NewWorkspace("keep", "main", "main", "/repo/keep", "/repo/keep")
	keepID := string(tracked.ID())
	gone := data.NewWorkspace("gone", "main", "main", "/repo/gone", "/repo/gone")

	keepState := &TerminalState{tab: tabRunning}
	m := NewTerminalModel()
	m.tabs.ByWorkspace[keepID] = []*TerminalTab{{ID: generateTerminalTabID(), State: keepState}}
	m.tabs.ActiveByWorkspace[keepID] = 0

	cmd := m.handleWorkspaceDeleted(messages.WorkspaceDeleted{Workspace: gone})

	if cmd != nil {
		t.Fatalf("expected nil command for an untracked workspace, got %T", cmd())
	}
	if _, ok := m.tabs.ByWorkspace[keepID]; !ok {
		t.Fatal("expected an unrelated workspace's tabs to be preserved")
	}
	keepState.mu.Lock()
	running := keepState.tab == tabRunning
	keepState.mu.Unlock()
	if !running {
		t.Fatal("expected an unrelated tab's Running flag left untouched")
	}
}
