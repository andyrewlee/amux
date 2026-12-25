package sidebar

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/tmux"
)

// TestTerminalCommandsUseWorkspaceSnapshot is the sidebar half of center's
// TestLaunchCommandsUseWorkspaceSnapshot: these commands also run while the UI
// goroutine rewrites the live workspace's tab state.
func TestTerminalCommandsUseWorkspaceSnapshot(t *testing.T) {
	cases := []struct {
		name     string
		dispatch func(m *TerminalModel, ws *data.Workspace) tea.Cmd
	}{
		{"create", func(m *TerminalModel, ws *data.Workspace) tea.Cmd { return m.createTerminalTab(ws) }},
		{"reattach", func(m *TerminalModel, ws *data.Workspace) tea.Cmd {
			return m.attachToSession(ws, TerminalTabID("t1"), "session-1", "reattach", 1)
		}},
		{"restart", func(m *TerminalModel, ws *data.Workspace) tea.Cmd {
			return m.attachToSession(ws, TerminalTabID("t1"), "session-1", "restart", 1)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restoreAttachSeams(t)
			ensureTmuxAvailableFn = func() error { return nil }
			sessionStateForFn = func(string, tmux.Options) (tmux.SessionState, error) {
				return tmux.SessionState{Exists: true, HasLivePane: true}, nil
			}
			probeSeq(nil, eligibleAttachProbe())
			m := NewTerminalModel()
			var got *data.Workspace
			// The provider runs just before the spawn; failing it stops there.
			m.SetSessionEnvProvider(func(ws *data.Workspace) ([]string, error) {
				got = ws
				return nil, errors.New("stop before spawning")
			})
			ws := data.NewWorkspace("ws", "ws", "main", "/repo", "/repo/ws")

			cmd := tc.dispatch(m, ws)
			ws.OpenTabs = []data.TabInfo{{Name: "written after dispatch"}}
			msg := cmd()

			if got == nil {
				t.Fatalf("spawn was not reached: %+v", msg)
			}
			if got == ws || len(got.OpenTabs) != 0 {
				t.Fatal("terminal command used the live workspace, want a snapshot from dispatch")
			}
			if got.ID() != ws.ID() {
				t.Fatalf("snapshot ID = %s, want %s", got.ID(), ws.ID())
			}
		})
	}
}
