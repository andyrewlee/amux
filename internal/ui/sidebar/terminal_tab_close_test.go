package sidebar

import (
	"testing"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/tmux"
)

func TestCloseActiveTabNoTabs(t *testing.T) {
	m := NewTerminalModel()
	m.setWorkspace(&data.Workspace{Repo: "/repo", Root: "/repo/ws"})

	if cmd := m.CloseActiveTab(); cmd != nil {
		t.Fatal("expected nil command when there are no tabs to close")
	}
}

func TestCloseActiveTabOutOfRangeActiveIndex(t *testing.T) {
	m := NewTerminalModel()
	m.setWorkspace(&data.Workspace{Repo: "/repo", Root: "/repo/ws"})
	seedTabs(t, m, newWorkspaceTab(t, "Terminal 1"))
	// Corrupt the active index past the end; CloseActiveTab must bail out and
	// leave the tab list untouched.
	m.setActiveTabIdx(7)

	if cmd := m.CloseActiveTab(); cmd != nil {
		t.Fatal("expected nil command for out-of-range active index")
	}
	if got := len(m.getTabs()); got != 1 {
		t.Fatalf("expected tab list untouched, got %d tabs", got)
	}
}

func TestCloseActiveTabRemovesTabAndStopsRunning(t *testing.T) {
	m := NewTerminalModel()
	m.setWorkspace(&data.Workspace{Repo: "/repo", Root: "/repo/ws"})
	first := newWorkspaceTab(t, "Terminal 1")
	second := newWorkspaceTab(t, "Terminal 2")
	first.State.tab = tabRunning
	first.State.RestartBackoff = 3
	seedTabs(t, m, first, second)
	m.setActiveTabIdx(0)

	cmd := m.CloseActiveTab()

	// No SessionName was set on the closed tab, so there is no session to GC.
	if cmd != nil {
		t.Fatal("expected nil command when the closed tab has no session name")
	}
	tabs := m.getTabs()
	if len(tabs) != 1 {
		t.Fatalf("expected 1 remaining tab, got %d", len(tabs))
	}
	if tabs[0] != second {
		t.Fatal("expected the second tab to survive as the only remaining tab")
	}
	// The closed tab's state must have been torn down.
	first.State.mu.Lock()
	running := first.State.tab == tabRunning
	backoff := first.State.RestartBackoff
	first.State.mu.Unlock()
	if running {
		t.Fatal("expected closed tab Running flag cleared")
	}
	if backoff != 0 {
		t.Fatalf("expected closed tab RestartBackoff reset to 0, got %d", backoff)
	}
}

func TestCloseActiveTabClampsActiveIndexToLast(t *testing.T) {
	m := NewTerminalModel()
	m.setWorkspace(&data.Workspace{Repo: "/repo", Root: "/repo/ws"})
	seedTabs(t, m,
		newWorkspaceTab(t, "Terminal 1"),
		newWorkspaceTab(t, "Terminal 2"),
	)
	// Closing the last tab while it is active must clamp the active index to the
	// new final index rather than dangling past the end.
	m.setActiveTabIdx(1)

	m.CloseActiveTab()

	if got := len(m.getTabs()); got != 1 {
		t.Fatalf("expected 1 remaining tab, got %d", got)
	}
	if got := m.getActiveTabIdx(); got != 0 {
		t.Fatalf("expected active index clamped to 0, got %d", got)
	}
}

func TestCloseActiveTabLastTabResetsActiveIndex(t *testing.T) {
	m := NewTerminalModel()
	m.setWorkspace(&data.Workspace{Repo: "/repo", Root: "/repo/ws"})
	seedTabs(t, m, newWorkspaceTab(t, "Terminal 1"))
	m.setActiveTabIdx(0)

	m.CloseActiveTab()

	if got := len(m.getTabs()); got != 0 {
		t.Fatalf("expected no tabs after closing the only tab, got %d", got)
	}
	if got := m.getActiveTabIdx(); got != 0 {
		t.Fatalf("expected active index reset to 0, got %d", got)
	}
}

func TestCloseActiveTabWithSessionNameReturnsCleanupCommand(t *testing.T) {
	m := NewTerminalModel()
	m.setWorkspace(&data.Workspace{Repo: "/repo", Root: "/repo/ws"})
	tab := newWorkspaceTab(t, "Terminal 1")
	tab.State.SessionName = "amux-session-abc"
	seedTabs(t, m, tab)
	m.setActiveTabIdx(0)

	// A non-empty session name yields a GC command (the tmux call only happens
	// if the returned command is later executed by the runtime, which we do not
	// do here).
	if cmd := m.CloseActiveTab(); cmd == nil {
		t.Fatal("expected a cleanup command for a tab with a session name")
	}
	if got := len(m.getTabs()); got != 0 {
		t.Fatalf("expected the tab removed, got %d tabs", got)
	}
}

func TestCloseSessionIfUnattachedEmptySessionIsNoop(t *testing.T) {
	// The closure short-circuits on an empty session name before any tmux exec,
	// so it is safe to invoke directly here.
	cmd := closeSessionIfUnattached("", tmux.DefaultOptions())
	if cmd == nil {
		t.Fatal("expected a non-nil command")
	}
	if msg := cmd(); msg != nil {
		t.Fatalf("expected nil message for empty session, got %#v", msg)
	}
}
