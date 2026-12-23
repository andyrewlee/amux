package sidebar

import (
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/pty"
)

func TestCloseTerminal(t *testing.T) {
	stubTerminalResize(t)
	m, wsID := newBoundModel(t)
	term := &pty.Terminal{}
	tab := &TerminalTab{
		ID:   generateTerminalTabID(),
		Name: "Terminal 1",
		State: &TerminalState{
			Terminal: term,
			tab:      tabRunning,
		},
	}
	// RestartBackoff is a promoted field of the embedded ptyio.State, so it
	// cannot be set in the composite literal above; seed it to prove the close
	// path resets it to zero.
	tab.State.RestartBackoff = 5 * time.Second
	// A second tab with a nil State must be tolerated.
	nilStateTab := &TerminalTab{ID: generateTerminalTabID(), Name: "Terminal 2", State: nil}
	m.tabs.ByWorkspace[wsID] = []*TerminalTab{tab, nilStateTab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.markPendingCreation(wsID)

	m.CloseTerminal(wsID)

	if !term.IsClosed() {
		t.Fatal("expected the live terminal closed")
	}
	tab.State.mu.Lock()
	running := tab.State.tab == tabRunning
	backoff := tab.State.RestartBackoff
	tab.State.mu.Unlock()
	if running {
		t.Fatal("expected Running cleared on close")
	}
	if backoff != 0 {
		t.Fatalf("expected RestartBackoff reset to 0, got %d", backoff)
	}
	if _, ok := m.tabs.ByWorkspace[wsID]; ok {
		t.Fatal("expected the workspace tab entry deleted")
	}
	if _, ok := m.pendingCreation[wsID]; ok {
		t.Fatal("expected pendingCreation cleared")
	}
}

func TestCloseTerminalUnknownWorkspaceIsNoop(t *testing.T) {
	m := NewTerminalModel()
	// No panic and no spurious map entries for an unknown workspace.
	m.CloseTerminal("does-not-exist")
	if len(m.tabs.ByWorkspace) != 0 {
		t.Fatalf("expected no workspace entries, got %d", len(m.tabs.ByWorkspace))
	}
}

func TestCloseAll(t *testing.T) {
	stubTerminalResize(t)
	m := NewTerminalModel()

	wsA := data.NewWorkspace("a", "main", "main", "/repo", "/repo/a")
	wsB := data.NewWorkspace("b", "main", "main", "/repo", "/repo/b")
	termA := &pty.Terminal{}
	termB := &pty.Terminal{}
	m.tabs.ByWorkspace[string(wsA.ID())] = []*TerminalTab{
		{ID: generateTerminalTabID(), Name: "Terminal 1", State: &TerminalState{Terminal: termA, tab: tabRunning}},
	}
	m.tabs.ByWorkspace[string(wsB.ID())] = []*TerminalTab{
		{ID: generateTerminalTabID(), Name: "Terminal 1", State: &TerminalState{Terminal: termB, tab: tabRunning}},
	}
	m.tabs.ActiveByWorkspace[string(wsA.ID())] = 0
	m.tabs.ActiveByWorkspace[string(wsB.ID())] = 0

	m.CloseAll()

	if len(m.tabs.ByWorkspace) != 0 {
		t.Fatalf("expected all workspaces removed, got %d", len(m.tabs.ByWorkspace))
	}
	if !termA.IsClosed() || !termB.IsClosed() {
		t.Fatal("expected every terminal closed by CloseAll")
	}
}

func TestCloseAllEmptyIsNoop(t *testing.T) {
	m := NewTerminalModel()
	m.CloseAll()
	if len(m.tabs.ByWorkspace) != 0 {
		t.Fatal("expected no workspaces after CloseAll on an empty model")
	}
}

func TestDetachState(t *testing.T) {
	tests := []struct {
		name          string
		userInitiated bool
	}{
		{name: "user-initiated detach", userInitiated: true},
		{name: "implicit detach", userInitiated: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewTerminalModel()
			term := &pty.Terminal{}
			ts := &TerminalState{
				Terminal: term,
				tab:      tabRunning,
			}
			// PendingOutput/NoiseTrailing are promoted fields of the embedded
			// ptyio.State; seed them so detach's nil-out is observable.
			ts.PendingOutput = []byte("queued")
			ts.NoiseTrailing = []byte("noise")

			m.detachState(ts, tt.userInitiated)

			ts.mu.Lock()
			defer ts.mu.Unlock()
			if ts.Terminal != nil {
				t.Fatal("expected Terminal cleared on detach")
			}
			want := tabDetachedAuto
			if tt.userInitiated {
				want = tabDetachedUser
			}
			if ts.tab != want {
				t.Fatalf("tab state = %v, want %v", ts.tab, want)
			}
			if ts.PendingOutput != nil {
				t.Fatal("expected PendingOutput cleared on detach")
			}
			if ts.NoiseTrailing != nil {
				t.Fatal("expected NoiseTrailing cleared on detach")
			}
			if !term.IsClosed() {
				t.Fatal("expected the underlying terminal closed on detach")
			}
		})
	}
}

func TestDetachStateNilIsNoop(t *testing.T) {
	m := NewTerminalModel()
	// Must not panic on a nil state.
	m.detachState(nil, true)
}

func TestDetachStateNilTerminalIsSafe(t *testing.T) {
	m := NewTerminalModel()
	ts := &TerminalState{Terminal: nil, tab: tabRunning}
	m.detachState(ts, false)
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.tab != tabDetachedAuto {
		t.Fatal("expected the automatic detach state applied even without a live terminal")
	}
}
