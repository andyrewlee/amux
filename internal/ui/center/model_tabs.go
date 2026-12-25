package center

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/config"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	appPty "github.com/andyrewlee/amux/internal/pty"
	"github.com/andyrewlee/amux/internal/tmux"
	"github.com/andyrewlee/amux/internal/ui/common"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
)

func nextAssistantName(assistant string, tabs []*Tab) string {
	assistant = strings.TrimSpace(assistant)
	if assistant == "" {
		return ""
	}

	used := make(map[string]struct{})
	for _, tab := range tabs {
		if tab == nil || tab.Assistant != assistant {
			continue
		}
		name := strings.TrimSpace(tab.Name)
		if name == "" {
			name = assistant
		}
		used[name] = struct{}{}
	}

	if _, ok := used[assistant]; !ok {
		return assistant
	}

	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s %d", assistant, i)
		if _, ok := used[candidate]; !ok {
			return candidate
		}
	}
}

type ptyTabCreateResult struct {
	Workspace   *data.Workspace
	Assistant   string
	DisplayName string
	Agent       *appPty.Agent
	TabID       TabID
	Activate    bool
	// DetachOnly marks a tab whose tmux session it does not own (run-session
	// attach): close detaches the client but never kills the session.
	DetachOnly bool
	// Task is the optional initial task queued for post-readiness send.
	Task string
	Rows int
	Cols int
	ptyio.SessionRestoreCapture
}

type ptyTabReattachResult struct {
	WorkspaceID string
	TabID       TabID
	// Epoch is the reattach generation this result was dispatched under; a
	// result from a superseded attempt is dropped. See beginReattachLocked.
	Epoch uint64
	Agent *appPty.Agent
	Rows  int
	Cols  int
	ptyio.SessionRestoreCapture
}

type ptyTabReattachFailed struct {
	WorkspaceID string
	TabID       TabID
	Epoch       uint64
	Err         error
	Stopped     bool
	Action      string
}

func truncateDisplayName(name string) string {
	const maxWidth = 20
	return common.TruncateLeftCells(name, maxWidth, "...", 0)
}

// assistantConfigSnapshot copies the assistant's launch config on the calling
// (UI) goroutine. Every dispatched spawn command must close over this value —
// the AgentManager's convenience lookup reads a shared map that Settings
// writes on the UI goroutine, so resolving inside a tea.Cmd races it.
func assistantConfigSnapshot(cfg *config.Config, assistant string) (config.AssistantConfig, bool) {
	if cfg == nil {
		return config.AssistantConfig{}, false
	}
	c, ok := cfg.Assistants[assistant]
	return c, ok
}

// createAgentTab creates a new agent tab
func (m *Model) createAgentTab(assistant string, ws *data.Workspace) tea.Cmd {
	return m.createAgentTabWithSession(assistant, ws, "", "", "", true)
}

func (m *Model) createAgentTabWithSession(assistant string, ws *data.Workspace, sessionName, displayName, task string, activate bool) tea.Cmd {
	if ws == nil {
		return func() tea.Msg {
			return messages.Error{Err: errors.New("no workspace selected"), Context: "creating agent"}
		}
	}
	assistantCfg, ok := assistantConfigSnapshot(m.config, assistant)
	if !ok {
		err := fmt.Errorf("unknown agent type: %s", assistant)
		return func() tea.Msg {
			return messages.Error{Err: err, Context: "creating agent"}
		}
	}

	// Calculate terminal dimensions using the same metrics as render/layout.
	tm := m.terminalMetrics()
	termWidth := tm.Width
	termHeight := tm.Height
	tabID := generateTabID()
	if sessionName == "" {
		sessionName = tmux.SessionName("amux", string(ws.ID()), string(tabID))
	}

	snap := ws.Clone() // the UI goroutine keeps writing tab state to ws
	return func() tea.Msg {
		logging.Info("Creating agent tab: assistant=%s workspace=%s", assistant, snap.Name)
		now := time.Now()

		tags := tmux.SessionTags{
			WorkspaceID:   string(snap.ID()),
			TabID:         string(tabID),
			Type:          "agent",
			Assistant:     assistant,
			CreatedAt:     now.Unix(),
			InstanceID:    m.instanceID,
			SessionOwner:  m.instanceID,
			LeaseAtMS:     now.UnixMilli(),
			WorkspaceName: snap.Name,
			ProjectName:   data.ProjectDisplayName(&snap),
		}
		ptyRows, ptyCols, _ := appPty.WinsizeFromInts(termHeight, termWidth)
		// The minted tab ID names a brand-new session; the attach still never
		// passes -d (tmux.NewClientCommand policy) — another instance sharing
		// the workspace could already be adopting it.
		agent, err := createAgentWithConfigFn(m.agentManager, &snap, appPty.AgentType(assistant), sessionName, ptyRows, ptyCols, tags, assistantCfg)
		if err != nil {
			logging.Error("Failed to create agent: %v", err)
			return messages.Error{Err: err, Context: "creating agent"}
		}

		logging.Info("Agent created, Terminal=%v", agent.Terminal != nil)

		// Fresh tabs must only seed history. The attached PTY still has unread
		// startup bytes queued, so preloading the visible screen would replay the
		// same banner/prompt a second time when the reader drains.
		captureCols, captureRows := ptyio.DefaultBootstrap().HistoryCaptureSize(sessionName, termWidth, termHeight, m.tmuxOpts)
		scrollback, _ := tmux.CapturePane(sessionName, m.tmuxOpts)

		return ptyTabCreateResult{
			Workspace:   ws,
			Assistant:   assistant,
			Agent:       agent,
			TabID:       tabID,
			DisplayName: displayName,
			Task:        task,
			Activate:    activate,
			Rows:        captureRows,
			Cols:        captureCols,
			SessionRestoreCapture: ptyio.SessionRestoreCapture{
				ScrollbackCapture: scrollback,
				CaptureFullPane:   false,
				SnapshotCols:      termWidth,
				SnapshotRows:      termHeight,
			},
		}
	}
}
