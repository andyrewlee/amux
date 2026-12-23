package sidebar

import (
	"errors"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
)

// reattachFailedModel returns a model with a single detached, reattach-in-flight
// tab for the given workspace. The tab carries a live (zero-value) Terminal so
// teardown paths that close it are exercised. No tmux/PTY process is involved.
func reattachFailedModel(t *testing.T) (*TerminalModel, *data.Workspace, TerminalTabID, *TerminalState) {
	t.Helper()
	ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
	wsID := string(ws.ID())
	tabID := generateTerminalTabID()
	state := &TerminalState{
		SessionName: "session-1",
		tab:         tabDetachedAuto,
	}
	beginAttachAttempt(t, state)
	m := NewTerminalModel()
	m.workspace = ws
	m.tabs.ByWorkspace[wsID] = []*TerminalTab{{ID: tabID, Name: "Terminal 1", State: state}}
	m.tabs.ActiveByWorkspace[wsID] = 0
	return m, ws, tabID, state
}

// --- handleReattachFailed -----------------------------------------------

func TestHandleReattachFailedClearsRunningAndInFlight(t *testing.T) {
	// A failed reattach must clear Running and reattachInFlight on the targeted
	// tab so the user can retry, regardless of the Stopped/Action fields.
	tests := []struct {
		name         string
		stopped      bool
		action       string
		wantDetached bool
		wantLabel    string
	}{
		{
			name:         "default reattach keeps detached set",
			stopped:      false,
			action:       "",
			wantDetached: true, // Detached only flips when Stopped is true.
			wantLabel:    "Reattach failed",
		},
		{
			name:         "explicit reattach action",
			stopped:      false,
			action:       "reattach",
			wantDetached: true,
			wantLabel:    "Reattach failed",
		},
		{
			name:         "restart action uses Restart label",
			stopped:      false,
			action:       "restart",
			wantDetached: true,
			wantLabel:    "Restart failed",
		},
		{
			name:         "stopped clears the detached flag",
			stopped:      true,
			action:       "reattach",
			wantDetached: false,
			wantLabel:    "Reattach failed",
		},
		{
			name:         "restart action while stopped",
			stopped:      true,
			action:       "restart",
			wantDetached: false,
			wantLabel:    "Restart failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, ws, tabID, state := reattachFailedModel(t)

			cmd := m.handleReattachFailed(SidebarTerminalReattachFailed{
				WorkspaceID: string(ws.ID()),
				TabID:       tabID,
				Epoch:       state.reattachEpoch,
				Err:         errors.New("boom"),
				Stopped:     tt.stopped,
				Action:      tt.action,
			})

			state.mu.Lock()
			running := state.tab == tabRunning
			inFlight := state.Reattach.InFlight
			detached := state.tab == tabDetachedAuto || state.tab == tabDetachedUser
			state.mu.Unlock()

			if running {
				t.Fatal("expected Running cleared after a failed reattach")
			}
			if inFlight {
				t.Fatal("expected reattachInFlight cleared after a failed reattach")
			}
			if detached != tt.wantDetached {
				t.Fatalf("expected Detached=%v, got %v", tt.wantDetached, detached)
			}

			if cmd == nil {
				t.Fatal("expected a toast command from a failed reattach")
			}
			toast, ok := cmd().(messages.Toast)
			if !ok {
				t.Fatalf("expected messages.Toast, got %T", cmd())
			}
			if toast.Level != messages.ToastWarning {
				t.Fatalf("expected warning-level toast, got %q", toast.Level)
			}
			if !strings.HasPrefix(toast.Message, tt.wantLabel) {
				t.Fatalf("expected toast to start with %q, got %q", tt.wantLabel, toast.Message)
			}
			if !strings.Contains(toast.Message, "boom") {
				t.Fatalf("expected toast to surface the underlying error, got %q", toast.Message)
			}
		})
	}
}

func TestHandleReattachFailedNilErrStillToasts(t *testing.T) {
	// A nil error must not panic; the toast still renders with the formatted
	// <nil> verb so the failure is never silently swallowed.
	m, ws, tabID, state := reattachFailedModel(t)

	cmd := m.handleReattachFailed(SidebarTerminalReattachFailed{
		WorkspaceID: string(ws.ID()),
		TabID:       tabID,
		Epoch:       state.reattachEpoch,
		Err:         nil,
	})

	if cmd == nil {
		t.Fatal("expected a toast command even with a nil error")
	}
	toast, ok := cmd().(messages.Toast)
	if !ok {
		t.Fatalf("expected messages.Toast, got %T", cmd())
	}
	if !strings.Contains(toast.Message, "<nil>") {
		t.Fatalf("expected nil error formatted into the toast, got %q", toast.Message)
	}
}

func TestHandleReattachFailedUnknownTabStillToasts(t *testing.T) {
	// When the targeted tab cannot be found (unknown workspace/tab, or nil
	// State), the state-mutation block must be skipped without panicking and a
	// toast must still be emitted so the user learns the operation failed.
	tests := []struct {
		name  string
		setup func(t *testing.T) (*TerminalModel, SidebarTerminalReattachFailed)
	}{
		{
			name: "unknown workspace",
			setup: func(t *testing.T) (*TerminalModel, SidebarTerminalReattachFailed) {
				m, _, _, _ := reattachFailedModel(t)
				// resolveTabForResult falls back to a tab-ID scan, so the
				// tabID must also miss for the tab to stay unresolved.
				return m, SidebarTerminalReattachFailed{
					WorkspaceID: "no-such-ws",
					TabID:       generateTerminalTabID(),
					Err:         errors.New("nope"),
				}
			},
		},
		{
			name: "unknown tab id",
			setup: func(t *testing.T) (*TerminalModel, SidebarTerminalReattachFailed) {
				m, ws, _, _ := reattachFailedModel(t)
				return m, SidebarTerminalReattachFailed{
					WorkspaceID: string(ws.ID()),
					TabID:       generateTerminalTabID(),
					Err:         errors.New("nope"),
				}
			},
		},
		{
			name: "tab with nil State",
			setup: func(t *testing.T) (*TerminalModel, SidebarTerminalReattachFailed) {
				ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
				wsID := string(ws.ID())
				tabID := generateTerminalTabID()
				m := NewTerminalModel()
				m.workspace = ws
				m.tabs.ByWorkspace[wsID] = []*TerminalTab{{ID: tabID, Name: "Terminal 1", State: nil}}
				m.tabs.ActiveByWorkspace[wsID] = 0
				return m, SidebarTerminalReattachFailed{
					WorkspaceID: wsID,
					TabID:       tabID,
					Err:         errors.New("nope"),
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, msg := tt.setup(t)
			cmd := m.handleReattachFailed(msg)
			if cmd == nil {
				t.Fatal("expected a toast command even when the tab is missing")
			}
			toast, ok := cmd().(messages.Toast)
			if !ok {
				t.Fatalf("expected messages.Toast, got %T", cmd())
			}
			if toast.Level != messages.ToastWarning {
				t.Fatalf("expected warning-level toast, got %q", toast.Level)
			}
			if !strings.Contains(toast.Message, "nope") {
				t.Fatalf("expected the error surfaced in the toast, got %q", toast.Message)
			}
		})
	}
}

func TestHandleReattachFailedRoutedThroughUpdate(t *testing.T) {
	// Update must dispatch SidebarTerminalReattachFailed to handleReattachFailed,
	// so routing the message clears the in-flight flag the same way a direct call
	// does.
	m, ws, tabID, state := reattachFailedModel(t)

	_, _ = m.Update(SidebarTerminalReattachFailed{
		WorkspaceID: string(ws.ID()),
		TabID:       tabID,
		Epoch:       state.reattachEpoch,
		Err:         errors.New("routed"),
		Stopped:     true,
	})

	state.mu.Lock()
	running := state.tab == tabRunning
	inFlight := state.Reattach.InFlight
	detached := state.tab == tabDetachedAuto || state.tab == tabDetachedUser
	state.mu.Unlock()

	if running || inFlight {
		t.Fatal("expected Update to route the failure and clear Running/in-flight")
	}
	if detached {
		t.Fatal("expected Stopped failure routed through Update to clear Detached")
	}
}

// --- handleCreateFailed -------------------------------------------------

func TestHandleCreateFailedClearsPendingCreation(t *testing.T) {
	// A create failure must drop the pending-creation marker so the user can
	// retry, and must surface the error (non-nil command) when an error is set.
	ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
	wsID := string(ws.ID())
	m := NewTerminalModel()
	m.markPendingCreation(wsID)

	cmd := m.handleCreateFailed(SidebarTerminalCreateFailed{
		WorkspaceID: wsID,
		Err:         errors.New("spawn failed"),
	})

	if _, pending := m.pendingCreation[wsID]; pending {
		t.Fatal("expected the pending-creation marker cleared on failure")
	}
	if cmd == nil {
		t.Fatal("expected a non-nil error-reporting command for a real error")
	}
}

func TestHandleCreateFailedNilErrReturnsNilCmd(t *testing.T) {
	// common.ReportError short-circuits to nil on a nil error, but the pending
	// flag must still be cleared so a no-op create result does not wedge the
	// workspace into a permanent "creating" state.
	ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
	wsID := string(ws.ID())
	m := NewTerminalModel()
	m.markPendingCreation(wsID)

	cmd := m.handleCreateFailed(SidebarTerminalCreateFailed{WorkspaceID: wsID, Err: nil})

	if _, pending := m.pendingCreation[wsID]; pending {
		t.Fatal("expected the pending-creation marker cleared even with a nil error")
	}
	if cmd != nil {
		t.Fatalf("expected nil command when there is no error to report, got %T", cmd())
	}
}

func TestHandleCreateFailedUnknownWorkspaceIsSafe(t *testing.T) {
	// Deleting a missing key is a no-op in Go; the handler must not panic and
	// must leave unrelated pending markers untouched while still reporting the
	// error.
	other := "other-ws"
	m := NewTerminalModel()
	m.markPendingCreation(other)

	cmd := m.handleCreateFailed(SidebarTerminalCreateFailed{
		WorkspaceID: "ghost-ws",
		Err:         errors.New("boom"),
	})

	if _, pending := m.pendingCreation[other]; !pending {
		t.Fatal("expected an unrelated pending marker to be preserved")
	}
	if cmd == nil {
		t.Fatal("expected an error-reporting command for a real error")
	}
}

func TestHandleCreateFailedRoutedThroughUpdate(t *testing.T) {
	// Update must dispatch SidebarTerminalCreateFailed to handleCreateFailed.
	ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
	wsID := string(ws.ID())
	m := NewTerminalModel()
	m.markPendingCreation(wsID)

	_, _ = m.Update(SidebarTerminalCreateFailed{WorkspaceID: wsID, Err: errors.New("routed")})

	if _, pending := m.pendingCreation[wsID]; pending {
		t.Fatal("expected Update to route the create failure and clear the pending marker")
	}
}
