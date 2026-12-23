package sidebar

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/andyrewlee/amux/internal/ui/common"
)

// renderTabBar renders the tab bar
func (m *TabbedSidebar) renderTabBar() string {
	m.tabHits = m.tabHits[:0]

	// Tab styles
	inactiveStyle := m.styles.Tab
	activeTabStyle := lipgloss.NewStyle().
		Padding(0, 1).
		Foreground(common.ColorForeground()).
		Background(common.ColorSurface2())

	var tabs []string
	x := 0

	for _, def := range sidebarTabDefs {
		var rendered string
		if m.activeTab == def.tab {
			rendered = activeTabStyle.Render(def.label)
		} else {
			rendered = inactiveStyle.Render(m.styles.Muted.Render(def.label))
		}
		w := lipgloss.Width(rendered)
		m.tabHits = append(m.tabHits, tabHit{
			tab: def.tab,
			region: common.HitRegion{
				X:      x,
				Y:      0,
				Width:  w,
				Height: 1,
			},
		})
		tabs = append(tabs, rendered)
		x += w
	}

	return lipgloss.JoinHorizontal(lipgloss.Bottom, tabs...)
}

// View renders the tabbed sidebar
func (m *TabbedSidebar) View() string {
	if m.height <= 0 {
		return ""
	}
	// Tab bar
	tabBar := m.renderTabBar()

	// Content based on active tab
	contentHeight := m.height - 1 // -1 for tab bar
	if contentHeight <= 0 {
		return tabBar
	}

	var b strings.Builder
	b.WriteString(tabBar)
	b.WriteString("\n")
	b.WriteString(m.viewContent(contentHeight))
	return b.String()
}

// viewContent sizes and renders the active tab's content. The children's
// concrete types differ, so this is the one place the per-tab view dispatch
// lives.
func (m *TabbedSidebar) viewContent(contentHeight int) string {
	switch m.activeTab {
	case TabChanges:
		m.changes.SetSize(m.width, contentHeight)
		return m.changes.View()
	case TabProject:
		m.projectTree.SetSize(m.width, contentHeight)
		return m.projectTree.View()
	}
	return ""
}

// TabBarView returns only the tab bar view (for compositor)
func (m *TabbedSidebar) TabBarView() string {
	m.tabBarBuilds++
	return m.renderTabBar()
}

// TabBarVersion returns the monotonic version of the inputs to TabBarView.
// The compose layer in internal/app skips rebuilding the tab bar string
// while this version and the compose geometry are unchanged.
func (m *TabbedSidebar) TabBarVersion() uint64 {
	return m.tabBarVersion
}

// markTabBarDirty bumps tabBarVersion. It MUST be called by every update
// path that changes renderTabBar output; see the tabBarVersion field
// invariant.
func (m *TabbedSidebar) markTabBarDirty() {
	m.tabBarVersion++
}

// TabBarBuildCount reports how many times TabBarView has been invoked. Test
// instrumentation for the compose-time skip gate; not for production use.
func (m *TabbedSidebar) TabBarBuildCount() uint64 {
	return m.tabBarBuilds
}

// ContentView returns only the content view without tab bar (for compositor)
func (m *TabbedSidebar) ContentView() string {
	m.contentBuilds++
	contentHeight := m.height - 1
	if contentHeight <= 0 {
		return ""
	}
	return m.viewContent(contentHeight)
}

// ContentVersion folds the versions of every input to ContentView: the
// active tab (tabBarVersion bumps on every activeTab write) and each child
// model's own content version, which cover their mutation surfaces (see the
// contentVersion invariants on ChangesModel and ProjectTree).
func (m *TabbedSidebar) ContentVersion() uint64 {
	fp := common.FoldFingerprint(0, m.tabBarVersion)
	fp = common.FoldFingerprint(fp, m.changes.ContentVersion())
	fp = common.FoldFingerprint(fp, m.projectTree.ContentVersion())
	return fp
}

// ContentBuildCount reports how many times ContentView has been invoked.
// Test instrumentation for the compose-time skip gate; not for production use.
func (m *TabbedSidebar) ContentBuildCount() uint64 {
	return m.contentBuilds
}
