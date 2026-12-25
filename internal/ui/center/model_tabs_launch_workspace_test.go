package center

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/config"
	"github.com/andyrewlee/amux/internal/data"
	appPty "github.com/andyrewlee/amux/internal/pty"
	"github.com/andyrewlee/amux/internal/tmux"
)

// TestLaunchCommandsUseWorkspaceSnapshot: launch commands run off the UI
// goroutine, which rewrites the live workspace's tab state on every persist.
// Even Workspace.ID() copies the whole struct, so any use of the live pointer
// is a data race. The new tab must still end up holding the live workspace.
func TestLaunchCommandsUseWorkspaceSnapshot(t *testing.T) {
	tabFor := func(m *Model, ws *data.Workspace, detached bool) {
		tab := detachedLaunchTab(ws, "tab-1")
		tab.Detached = detached
		wsID := string(ws.ID())
		m.tabs.ByWorkspace[wsID] = []*Tab{tab}
		m.tabs.ActiveByWorkspace[wsID] = 0
	}
	cases := []struct {
		name     string
		dispatch func(m *Model, ws *data.Workspace) tea.Cmd
	}{
		{"create", func(m *Model, ws *data.Workspace) tea.Cmd { return m.createAgentTab("claude", ws) }},
		{"restore", func(m *Model, ws *data.Workspace) tea.Cmd {
			return m.reattachToSession(ws, TabID("tab-1"), "claude", "session-1", 1)
		}},
		{"reattach", func(m *Model, ws *data.Workspace) tea.Cmd {
			tabFor(m, ws, true)
			return m.ReattachActiveTab()
		}},
		{"restart", func(m *Model, ws *data.Workspace) tea.Cmd {
			tabFor(m, ws, false)
			return m.RestartActiveTab()
		}},
		{"run viewer", func(m *Model, ws *data.Workspace) tea.Cmd { return m.CreateRunViewerTab(ws, "session-1") }},
		{"file viewer", func(m *Model, ws *data.Workspace) tea.Cmd { return m.createVimTab("a.txt", ws) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installLaunchSeams(t, &launchConfigCapture{})
			var got *data.Workspace
			createAgentWithConfigFn = func(_ *appPty.AgentManager, ws *data.Workspace, _ appPty.AgentType, session string, _, _ uint16, _ tmux.SessionTags, _ config.AssistantConfig) (*appPty.Agent, error) {
				got = ws
				return &appPty.Agent{Session: session}, nil
			}
			createRunAttachFn = func(_ *appPty.AgentManager, ws *data.Workspace, session string, _, _ uint16) (*appPty.Agent, error) {
				got = ws
				return &appPty.Agent{Session: session}, nil
			}
			m := newTestModel()
			setKnownViewport(m)
			m.config.Assistants["claude"] = launchCfgV1
			// The file viewer has no create seam; its env provider sees the
			// workspace just before the spawn, and failing it stops there.
			m.agentManager = appPty.NewAgentManager(m.config)
			m.agentManager.SetSessionEnvProvider(func(ws *data.Workspace) ([]string, error) {
				got = ws
				return nil, errors.New("stop before spawning")
			})
			ws := newTestWorkspace("ws", t.TempDir())
			m.workspace = ws

			cmd := tc.dispatch(m, ws)
			if cmd == nil {
				t.Fatal("dispatch returned nil command")
			}
			ws.OpenTabs = []data.TabInfo{{Name: "written after dispatch"}}
			msg := cmd()

			if got == nil {
				if tmux.EnsureAvailable() != nil {
					t.Skip("tmux not installed")
				}
				t.Fatalf("launch was not reached: %+v", msg)
			}
			if got == ws || len(got.OpenTabs) != 0 {
				t.Fatal("launch command used the live workspace, want a snapshot from dispatch")
			}
			if got.ID() != ws.ID() {
				t.Fatalf("snapshot ID = %s, want %s", got.ID(), ws.ID())
			}
			if created, ok := msg.(ptyTabCreateResult); ok && created.Workspace != ws {
				t.Fatal("created tab does not hold the live workspace")
			}
		})
	}
}
