package center

import (
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	appPty "github.com/andyrewlee/amux/internal/pty"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
	"github.com/andyrewlee/amux/internal/vterm"
)

// createdTabSize is the geometry a created tab's terminal is built and
// restored at: the snapshot's own size first, then the live pane size.
type createdTabSize struct {
	initialCols, initialRows int
	cols, rows               int
}

func (m *Model) handlePtyTabCreated(msg ptyTabCreateResult) tea.Cmd {
	if msg.Workspace == nil || msg.Agent == nil {
		return func() tea.Msg {
			return messages.Error{Err: errors.New("missing workspace or agent"), Context: "creating terminal tab"}
		}
	}
	if msg.TabID == "" {
		return func() tea.Msg {
			return messages.Error{Err: errors.New("missing tab id"), Context: "creating terminal tab"}
		}
	}
	wsID, ok := m.createdTabWorkspaceID(msg)
	if !ok {
		return nil
	}
	var size createdTabSize
	size.cols, size.rows = m.sessionRestoreLiveSize(msg.CaptureFullPane, msg.Cols, msg.Rows)
	size.initialCols, size.initialRows = ptyio.SessionSnapshotSize(msg.CaptureFullPane, msg.SnapshotCols, msg.SnapshotRows, size.cols, size.rows)

	for i, tab := range m.tabs.ByWorkspace[wsID] {
		if tab != nil && !tab.isClosed() && tab.ID == msg.TabID {
			return m.rebindCreatedTab(tab, i, wsID, msg, size)
		}
	}
	return m.addCreatedTab(wsID, msg, size)
}

// createdTabWorkspaceID returns the workspace key to file a created tab under,
// or false when its workspace was deleted while the create was in flight.
func (m *Model) createdTabWorkspaceID(msg ptyTabCreateResult) (string, bool) {
	wsID := string(msg.Workspace.ID())
	if _, known := m.tabs.ByWorkspace[wsID]; known {
		return wsID, true
	}
	// The workspace object was captured at dispatch; a rebind or delete
	// may have invalidated the stamped key since.
	sameWorkspace := m.workspace != nil &&
		data.SamePath(m.workspace.Root, msg.Workspace.Root) &&
		data.SamePath(m.workspace.Repo, msg.Workspace.Repo)
	_, deleted := m.deletedWorkspaceIDs[wsID]
	switch {
	case deleted:
		// Deleted while the create was in flight — drop rather than
		// resurrect a dead bucket with an invisible running agent.
		logging.Warn("dropping pty tab create result for deleted workspace %s", wsID)
		_ = m.agentManager.CloseAgent(msg.Agent)
		return "", false
	case sameWorkspace:
		// A rebind moved the same physical workspace to a new ID — file
		// under the live key.
		if resolved := m.workspaceID(); resolved != "" && resolved != wsID {
			logging.Warn("pty tab create result stamped with stale workspace %s; filing under %s", wsID, resolved)
			wsID = resolved
		}
	}
	// Otherwise the workspace exists but isn't current (create-then-switch):
	// file under the stamped key as before.
	return wsID, true
}

// rebindCreatedTab gives an already-open tab the newly created agent.
func (m *Model) rebindCreatedTab(tab *Tab, idx int, wsID string, msg ptyTabCreateResult, size createdTabSize) tea.Cmd {
	now := time.Now()
	displayName := strings.TrimSpace(msg.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(msg.Assistant)
		if displayName == "" {
			displayName = "Terminal"
		}
	}
	m.stopPTYReader(tab)
	var oldAgent *appPty.Agent
	var inputGen uint64
	withMu(&tab.mu, func() {
		oldAgent = tab.Agent
		createdTerminal := false
		if tab.Terminal == nil {
			tab.Terminal = vterm.New(size.initialCols, size.initialRows)
			createdTerminal = true
		}
		tab.Assistant = msg.Assistant
		// Do not reset parser state when reusing an existing terminal here.
		// pendingOutput may still contain continuation bytes queued under the
		// current parser carry, and recreate must preserve that continuity until
		// buffered output is explicitly reconciled.
		m.applyTerminalCursorPolicyLocked(tab)
		if msg.CaptureFullPane {
			// A full tmux pane snapshot supersedes any preserved local PTY
			// backlog for this terminal state.
			tab.PendingOutput = nil
			ptyio.RestorePaneCapture(tab.Terminal, msg.SessionRestoreCapture, size.cols, size.rows)
			if msg.SessionRestoreCapture.SnapshotModeState.HasState {
				tab.markPaneStateFreshLocked()
			}
		} else if createdTerminal || len(tab.Terminal.Scrollback) == 0 {
			ptyio.RestoreScrollbackCapture(tab.Terminal, msg.ScrollbackCapture, msg.Cols, msg.Rows, size.cols, size.rows)
		} else if m.width > 0 && m.height > 0 {
			ptyio.ResizeTerminalForSessionRestore(tab.Terminal, size.cols, size.rows)
		}
		if tab.Name == "" {
			tab.Name = displayName
		}
		tab.Workspace = msg.Workspace
		tab.Agent = msg.Agent
		tab.SessionName = msg.Agent.Session
		tab.markAttachedLocked()
		tab.resetActorWriteStateLocked()
		// Queue the launch task for the post-readiness send — assigned after
		// the actor-state reset, which clears it on reattach.
		if msg.Task != "" {
			tab.pendingInitialTask = msg.Task
		}
		m.applyTerminalCursorPolicyLocked(tab)
		if tab.createdAt == 0 {
			tab.createdAt = now.Unix()
		}
		if tab.lastFocusedAt.IsZero() {
			tab.lastFocusedAt = now
		}
		resetChatCursorActivityStateLocked(tab)
		inputGen = tab.inputGenLocked()
	})
	tab.resetActivityANSIState()
	if oldAgent != nil && oldAgent != msg.Agent {
		// Closing the terminal unblocks the retired writer's in-flight
		// send before its join below.
		_ = m.agentManager.CloseAgent(oldAgent)
	}
	tab.joinRetiredInputWriters()

	m.installResponseWriter(tab, msg.Agent.Terminal, wsID, inputGen)

	// Set PTY size to match
	if msg.Agent.Terminal != nil {
		m.resizePTY(tab, size.rows, size.cols)
	}
	_ = m.startPTYReader(wsID, tab)

	if msg.Activate && idx >= 0 {
		m.setActiveTabIdxForWorkspace(wsID, idx)
	}
	m.noteTabsChanged()

	return func() tea.Msg {
		return messages.TabCreated{Index: idx, Name: tab.Name}
	}
}

// addCreatedTab opens a new tab for the created agent.
func (m *Model) addCreatedTab(wsID string, msg ptyTabCreateResult, size createdTabSize) tea.Cmd {
	now := time.Now()
	displayName := strings.TrimSpace(msg.DisplayName)
	if displayName == "" {
		displayName = nextAssistantName(msg.Assistant, m.tabs.ByWorkspace[wsID])
	}
	if displayName == "" {
		displayName = "Terminal"
	}

	// Create virtual terminal emulator with scrollback
	term := vterm.New(size.initialCols, size.initialRows)

	// Create tab with the caller-provided stable ID so tmux/session reconciliation
	// cannot silently drift onto a different tab.
	tab := &Tab{
		ID:            msg.TabID,
		Name:          displayName,
		Assistant:     msg.Assistant,
		Workspace:     msg.Workspace,
		Agent:         msg.Agent,
		SessionName:   msg.Agent.Session,
		Terminal:      term,
		Running:       true, // Agent/viewer starts running
		DetachOnly:    msg.DetachOnly,
		createdAt:     now.Unix(),
		lastFocusedAt: now,
	}
	// Queue the launch task for the post-readiness send, same as the reuse
	// branch — a fresh tab's actor-write state starts empty, so assigning here
	// (before the tab is registered) is safe.
	if msg.Task != "" {
		tab.pendingInitialTask = msg.Task
	}
	// A binding installed by construction (rather than markAttachedLocked)
	// still occupies an input generation so gen 0 always means "never bound" —
	// generation-stamped failures/refreshes from a replaced binding can then
	// never alias the unfenced sentinel.
	tab.tabInput.gen = 1
	isChat := m.isChatTab(tab)
	term.IgnoreCursorVisibilityControls = false
	term.TreatLFAsCRLF = isChat
	term.CaptureNormalScreenOnClear = isChat
	if msg.CaptureFullPane {
		ptyio.RestorePaneCapture(term, msg.SessionRestoreCapture, size.cols, size.rows)
		if msg.SessionRestoreCapture.SnapshotModeState.HasState {
			tab.markPaneStateFreshLocked()
		}
	} else {
		ptyio.RestoreScrollbackCapture(term, msg.ScrollbackCapture, msg.Cols, msg.Rows, size.cols, size.rows)
	}

	m.installResponseWriter(tab, msg.Agent.Terminal, wsID, tab.inputGenLocked())

	// Set PTY size to match
	if msg.Agent.Terminal != nil {
		m.resizePTY(tab, size.rows, size.cols)
	}

	// Add tab to the workspace's tab list
	m.tabs.ByWorkspace[wsID] = append(m.tabs.ByWorkspace[wsID], tab)
	createdIdx := len(m.tabs.ByWorkspace[wsID]) - 1
	if msg.Activate {
		m.setActiveTabIdxForWorkspace(wsID, createdIdx)
	}
	m.noteTabsChanged()

	return func() tea.Msg {
		return messages.TabCreated{Index: createdIdx, Name: displayName}
	}
}

// installResponseWriter routes the tab terminal's query replies (DSR, DA,
// etc.) to its agent. gen stamps failures so a replaced binding's late error
// is recognized as stale.
func (m *Model) installResponseWriter(tab *Tab, agentTerm *appPty.Terminal, wsID string, gen uint64) {
	if tab.Terminal == nil || agentTerm == nil {
		return
	}
	tabID := tab.ID
	tab.Terminal.SetResponseWriter(func(data []byte) {
		if len(data) == 0 {
			return
		}
		if err := agentTerm.SendString(string(data)); err != nil {
			logging.Error("Response write failed for tab %s: %v", tabID, err)
			if m.msgSink != nil {
				m.msgSink(TabInputFailed{TabID: tabID, WorkspaceID: wsID, Err: err, Gen: gen})
			}
		}
	})
}
