package sidebar

import (
	"fmt"

	"github.com/andyrewlee/amux/internal/ui/ptyio"
)

// getTabs returns the tabs for the current workspace
func (m *TerminalModel) getTabs() []*TerminalTab {
	return m.tabs.Tabs(m.workspaceID())
}

// getActiveTabIdx returns the active tab index for the current workspace
func (m *TerminalModel) getActiveTabIdx() int {
	return m.tabs.ActiveIdx(m.workspaceID())
}

// setActiveTabIdx sets the active tab index for the current workspace
func (m *TerminalModel) setActiveTabIdx(idx int) {
	m.tabs.SetActiveIdx(m.workspaceID(), idx)
}

// getActiveTab returns the active tab for the current workspace
func (m *TerminalModel) getActiveTab() *TerminalTab {
	tabs := m.getTabs()
	idx := m.getActiveTabIdx()
	if idx >= 0 && idx < len(tabs) {
		return tabs[idx]
	}
	return nil
}

// getTerminal returns the terminal state for the current workspace's active tab
func (m *TerminalModel) getTerminal() *TerminalState {
	tab := m.getActiveTab()
	if tab != nil {
		return tab.State
	}
	return nil
}

// getTabByID returns the tab with the given ID, or nil if not found
func (m *TerminalModel) getTabByID(wsID string, tabID TerminalTabID) *TerminalTab {
	for _, tab := range m.tabs.ByWorkspace[wsID] {
		if tab.ID == tabID {
			return tab
		}
	}
	return nil
}

// resolveTabForResult finds the tab an async attach result belongs to,
// preferring the workspace the result was stamped with and falling back to an
// ID-only scan. It returns the key the tab is actually filed under, which is
// the one follow-up work must use.
//
// Unlike the center resolver there is no closed-tab filter: TerminalTab has
// no closed state — closed terminals leave the map entirely.
func (m *TerminalModel) resolveTabForResult(wsID string, tabID TerminalTabID, context string) (*TerminalTab, string) {
	return ptyio.ResolveKeyedTab(m.tabs.ByWorkspace, wsID, tabID,
		func(t *TerminalTab) TerminalTabID { return t.ID },
		func(t *TerminalTab) bool { return t != nil },
		context, "terminal tab")
}

// nextTerminalName returns the next available terminal name
func nextTerminalName(tabs []*TerminalTab) string {
	maxNum := 0
	for _, tab := range tabs {
		var num int
		if _, err := fmt.Sscanf(tab.Name, "Terminal %d", &num); err == nil {
			if num > maxNum {
				maxNum = num
			}
		}
	}
	return fmt.Sprintf("Terminal %d", maxNum+1)
}

// NextTab switches to the next terminal tab (circular)
func (m *TerminalModel) NextTab() {
	if len(m.getTabs()) <= 1 {
		return
	}
	if _, ok := m.tabs.NextIdx(m.workspaceID()); ok {
		m.refreshTerminalSize()
	}
}

// PrevTab switches to the previous terminal tab (circular)
func (m *TerminalModel) PrevTab() {
	if len(m.getTabs()) <= 1 {
		return
	}
	if _, ok := m.tabs.PrevIdx(m.workspaceID()); ok {
		m.refreshTerminalSize()
	}
}

// SelectTab selects a tab by index
func (m *TerminalModel) SelectTab(idx int) {
	if m.tabs.SelectIdx(m.workspaceID(), idx) {
		m.refreshTerminalSize()
	}
}

// HasMultipleTabs returns true if there are multiple tabs for the current workspace
func (m *TerminalModel) HasMultipleTabs() bool {
	return len(m.getTabs()) > 1
}
