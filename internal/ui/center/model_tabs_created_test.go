package center

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	appPty "github.com/andyrewlee/amux/internal/pty"
)

// A create result stamped with a pre-rebind workspace files the tab under the
// live key; a failed terminal-query reply must be reported against that key
// too, or the app persists the wrong workspace's tabs.
func TestHandlePtyTabCreatedStaleWorkspaceResponseFailureUsesLiveKey(t *testing.T) {
	oldWS, newWS := centerRebindWorkspacePair(t)
	m := newTestModel()
	m.width = 20
	m.height = 9
	m.workspace = newWS
	var failures []TabInputFailed
	m.SetMsgSink(func(msg tea.Msg) {
		if failed, ok := msg.(TabInputFailed); ok {
			failures = append(failures, failed)
		}
	})

	m.handlePtyTabCreated(ptyTabCreateResult{
		Workspace: oldWS,
		Assistant: "codex",
		Agent:     &appPty.Agent{Session: "sess-stale-ws", Terminal: &appPty.Terminal{}},
		TabID:     TabID("tab-stale-ws"),
	})
	tabs := m.tabs.ByWorkspace[string(newWS.ID())]
	if len(tabs) != 1 {
		t.Fatalf("expected one tab under the live key, got %d", len(tabs))
	}

	// A cursor-position query makes the emulator reply through the agent
	// terminal, which has no PTY and so fails the write.
	tabs[0].Terminal.Write([]byte("\x1b[6n"))

	if len(failures) != 1 {
		t.Fatalf("expected one input failure, got %d", len(failures))
	}
	if got, want := failures[0].WorkspaceID, string(newWS.ID()); got != want {
		t.Fatalf("failure reported against workspace %q, want live key %q", got, want)
	}
}
