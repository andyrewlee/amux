package center

import (
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/ui/compositor"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
)

const tabActiveWindow = 2 * time.Second

// HasRunningAgents returns whether any tab has an active agent across workspaces.
func (m *Model) HasRunningAgents() bool {
	for _, tabs := range m.tabs.ByWorkspace {
		for _, tab := range tabs {
			if tab.isClosed() {
				continue
			}
			if !m.isChatTab(tab) {
				continue
			}
			running := withMuVal(&tab.mu, func() bool { return tab.Running })
			if running {
				return true
			}
		}
	}
	return false
}

// HasActiveAgents returns whether any tab has emitted output recently.
// This is used to drive UI activity indicators without relying on process liveness alone.
func (m *Model) HasActiveAgents() bool {
	for _, tabs := range m.tabs.ByWorkspace {
		for _, tab := range tabs {
			if m.IsTabActive(tab) {
				return true
			}
		}
	}
	return false
}

// IsTabActive returns whether a specific tab has emitted output recently.
// This is used for the tab bar spinner animation (shows activity, not just running state).
func (m *Model) IsTabActive(tab *Tab) bool {
	return m.isTabActiveAt(tab, time.Now())
}

// isTabActiveAt evaluates the whole predicate under one lock. ActivityVersion
// calls it for every tab on every frame, so the probe must never queue behind
// an actor write: TryLock plus the last-published bit keeps the predicate
// lock-free under contention (a contended tab is mid-output — the cached bit
// already reports exactly that).
func (m *Model) isTabActiveAt(tab *Tab, now time.Time) bool {
	if tab == nil || tab.isClosed() {
		return false
	}
	if !tab.mu.TryLock() {
		return atomic.LoadUint32(&tab.activeBit) == 1
	}
	// TryLock already holds the mutex; the deferred unlock keeps a panic in
	// the predicate from wedging the tab.
	active := func() bool {
		defer tab.mu.Unlock()
		return m.isChatTabLocked(tab) && isTabVisiblyActiveLocked(tab, now)
	}()
	if active {
		atomic.StoreUint32(&tab.activeBit, 1)
	} else {
		atomic.StoreUint32(&tab.activeBit, 0)
	}
	return active
}

// isTabCursorOutputActiveAt is the chat-cursor half of the same question: it
// reports the window TerminalLayerWithCursorOwner consults when deciding whether
// to trust the live cursor. See isTabCursorOutputActiveLocked. Same TryLock
// discipline as isTabActiveAt — cursor trust must not block a frame either.
func (m *Model) isTabCursorOutputActiveAt(tab *Tab, now time.Time) bool {
	if tab == nil || tab.isClosed() {
		return false
	}
	if !tab.mu.TryLock() {
		return atomic.LoadUint32(&tab.cursorActiveBit) == 1
	}
	active := func() bool {
		defer tab.mu.Unlock()
		return m.isChatTabLocked(tab) && isTabCursorOutputActiveLocked(tab, now)
	}()
	if active {
		atomic.StoreUint32(&tab.cursorActiveBit, 1)
	} else {
		atomic.StoreUint32(&tab.cursorActiveBit, 0)
	}
	return active
}

// isTabRecentLocalInputAt is the local-input half of the cursor-policy probe:
// the exact composite TerminalLayerWithCursorOwner consults, with the same
// TryLock discipline — a contended tab is mid-mutation, so the last-published
// bit is the honest answer.
func (m *Model) isTabRecentLocalInputAt(tab *Tab, now time.Time) bool {
	if tab == nil || tab.isClosed() {
		return false
	}
	if !tab.mu.TryLock() {
		return atomic.LoadUint32(&tab.recentInputBit) == 1
	}
	recent := func() bool {
		defer tab.mu.Unlock()
		return m.isChatTabLocked(tab) && recentLocalChatInputLocked(tab, now)
	}()
	if recent {
		atomic.StoreUint32(&tab.recentInputBit, 1)
	} else {
		atomic.StoreUint32(&tab.recentInputBit, 0)
	}
	return recent
}

// recentLocalChatInputLocked computes the local-input predicate exactly as
// TerminalLayerWithCursorOwner uses it: recent prompt editing or a recent
// submit whose echo the assistant has not visibly consumed yet. Caller holds
// tab.mu.
func recentLocalChatInputLocked(tab *Tab, now time.Time) bool {
	recent := isRecentPromptEditInput(tab.lastPromptInputAt, tab.lastPromptSubmitAt, now) ||
		isRecentSubmitPromptBeforeOutput(tab.lastPromptSubmitAt, tab.lastVisibleOutput, now)
	if !recent &&
		tab.Terminal != nil &&
		isRecentLocalChatInput(tab.lastPromptSubmitAt, now) &&
		(!tab.stableCursorSet ||
			isNearbySubmitPromptCursor(
				tab.stableCursorX,
				tab.stableCursorY,
				tab.Terminal.CursorX,
				tab.Terminal.CursorY,
			)) {
		recent = true
	}
	return recent
}

func isTabVisiblyActiveLocked(tab *Tab, now time.Time) bool {
	if tab == nil || tab.Detached || !tab.Running {
		return false
	}
	return !tab.lastVisibleOutput.IsZero() && now.Sub(tab.lastVisibleOutput) < tabActiveWindow
}

// isTabCursorOutputActiveLocked reports whether recent PTY output should keep
// chat cursor trust constrained even when that output did not mutate visible
// screen content (for example cursor-move or DECTCEM-only sequences).
func isTabCursorOutputActiveLocked(tab *Tab, now time.Time) bool {
	if tab == nil || tab.Detached || !tab.Running || tab.bootstrapActivity {
		return false
	}
	if tab.LastOutputAt.IsZero() || now.Sub(tab.LastOutputAt) >= tabActiveWindow {
		return false
	}
	// Ignore output that is still attributable to the user's own recent edit.
	// That prevents wrapped multiline prompts from becoming cursor-restricted
	// after the short local-input window expires.
	if !tab.lastUserInputAt.IsZero() &&
		!tab.LastOutputAt.Before(tab.lastUserInputAt) &&
		tab.LastOutputAt.Sub(tab.lastUserInputAt) <= localInputEchoSuppressWindow &&
		(tab.lastVisibleOutput.IsZero() || !tab.lastVisibleOutput.After(tab.lastUserInputAt)) {
		return false
	}
	return true
}

// HasActiveAgentsInWorkspace returns whether any tab in a workspace is actively outputting.
func (m *Model) HasActiveAgentsInWorkspace(wsID string) bool {
	for _, tab := range m.tabs.ByWorkspace[wsID] {
		if m.IsTabActive(tab) {
			return true
		}
	}
	return false
}

// GetActiveWorkspaceRoots returns all workspace root paths with active agents.
func (m *Model) GetActiveWorkspaceRoots() []string {
	var active []string
	for wsID, tabs := range m.tabs.ByWorkspace {
		if m.HasActiveAgentsInWorkspace(wsID) {
			// Get the root path from one of the tabs
			for _, tab := range tabs {
				if tab.Workspace != nil {
					active = append(active, tab.Workspace.Root)
					break
				}
			}
		}
	}
	return active
}

// GetActiveWorkspaceIDs returns all workspace IDs with active agents.
func (m *Model) GetActiveWorkspaceIDs() []string {
	var active []string
	for wsID := range m.tabs.ByWorkspace {
		if m.HasActiveAgentsInWorkspace(wsID) {
			active = append(active, wsID)
		}
	}
	return active
}

// GetRunningWorkspaceRoots returns all workspace root paths with running agents.
// This includes agents that are running but idle (waiting at prompt).
func (m *Model) GetRunningWorkspaceRoots() []string {
	var running []string
	for _, tabs := range m.tabs.ByWorkspace {
		for _, tab := range tabs {
			if !m.isChatTab(tab) {
				continue
			}
			var isRunning bool
			var root string
			withMu(&tab.mu, func() {
				isRunning = tab.Running
				if tab.Workspace != nil {
					root = tab.Workspace.Root
				}
			})
			if isRunning && root != "" {
				running = append(running, root)
				break // Only need one per workspace
			}
		}
	}
	return running
}

// FocusedAgentTitle returns the OSC-reported window title of the currently
// displayed agent tab, or "" when there is none. Reads the tab's VTerm under
// tab.mu (the VTerm has no internal lock).
func (m *Model) FocusedAgentTitle() string {
	tabs := m.getTabs()
	idx := m.getActiveTabIdx()
	if idx < 0 || idx >= len(tabs) {
		return ""
	}
	tab := tabs[idx]
	if tab == nil {
		return ""
	}
	tab.mu.Lock()
	defer tab.mu.Unlock()
	if tab.Terminal == nil {
		return ""
	}
	return tab.Terminal.Title()
}

// StartPTYReaders starts reading from all PTYs across all workspaces
func (m *Model) StartPTYReaders() tea.Cmd {
	for wtID, tabs := range m.tabs.ByWorkspace {
		for _, tab := range tabs {
			if tab == nil || tab.isClosed() {
				continue
			}
			if tab.ReaderStalled(&tab.mu, ptyio.PtyReaderStallTimeout) {
				logging.Warn("PTY reader stalled for tab %s; restarting", tab.ID)
				m.stopPTYReader(tab)
			}
			_ = m.startPTYReader(wtID, tab)
		}
	}
	return nil
}

// TerminalLayer returns a VTermLayer for the active terminal, if any.
// It snapshots terminal state under lock and reuses cached snapshots when valid.
func (m *Model) TerminalLayer() *compositor.VTermLayer {
	return m.TerminalLayerWithCursorOwner(true)
}
