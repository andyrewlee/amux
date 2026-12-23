package app

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/compositor"
)

// composeDashboardPane draws the leftmost dashboard pane (content + borders).
func (a *App) composeDashboardPane(canvas *lipgloss.Canvas, leftGutter, topGutter int) {
	dashWidth := a.layout.DashboardWidth()
	dashHeight := a.layout.Height()
	dashContentWidth := dashWidth - 3
	dashContentHeight := dashHeight - 2
	if dashContentWidth < 1 {
		dashContentWidth = 1
	}
	if dashContentHeight < 1 {
		dashContentHeight = 1
	}
	// The gate skips the content string build entirely while the dashboard
	// reports the same content version at the same compose geometry; see
	// Model.contentVersion for the dirtiness invariant. Render-time
	// bookkeeping (scrollOffset, toolbarY, deleteIconX) is only refreshed on
	// a build, but a build happens after every mutation that could move it,
	// so hit-testing always sees the geometry of the last composed frame.
	dashGate := &a.renderCache.dashboardGate
	dashGeom := [4]int{leftGutter, topGutter, dashWidth, dashHeight}
	if version := a.dashboard.ContentVersion(); !dashGate.clean(version, dashGeom) {
		dashContent := clampLines(a.dashboard.View(), dashContentWidth, dashContentHeight)
		rendered := a.renderCache.dashboardContent.get(dashContent, leftGutter+1, topGutter+1) != nil
		dashGate.record(version, dashGeom, rendered)
	}
	if dashGate.rendered {
		if dashDrawable := a.renderCache.dashboardContent.drawable; dashDrawable != nil {
			canvas.Compose(dashDrawable)
		}
	}
	for _, border := range a.renderCache.dashboardBorders.get(leftGutter, topGutter, dashWidth, dashHeight, a.focusedPane == messages.PaneDashboard) {
		canvas.Compose(border)
	}
}

// composeSidebarPane draws the rightmost sidebar (top changes/project pane and
// the bottom terminal pane), delegating the bottom terminal content to
// composeSidebarTerminalPane.
func (a *App) composeSidebarPane(canvas *lipgloss.Canvas, leftGutter, topGutter int, blockingOverlayVisible bool, setTerminalCursor func(x, y int)) {
	sidebarX := leftGutter + a.layout.DashboardWidth()
	if a.layout.ShowCenter() {
		sidebarX += a.layout.GapX() + a.layout.CenterWidth()
	}
	if a.layout.ShowSidebar() {
		sidebarX += a.layout.GapX()
	}
	sidebarWidth := a.layout.SidebarWidth()
	sidebarHeight := a.layout.Height()
	topPaneHeight, bottomPaneHeight := sidebarPaneHeights(sidebarHeight)
	if bottomPaneHeight <= 0 {
		return
	}
	contentWidth := sidebarWidth - 4
	if contentWidth < 1 {
		contentWidth = 1
	}

	if topPaneHeight > 0 {
		a.composeSidebarTopPane(canvas, sidebarX, topGutter, sidebarWidth, topPaneHeight, contentWidth)
	}

	bottomY := topGutter + topPaneHeight
	bottomContentHeight := bottomPaneHeight - 2
	if bottomContentHeight < 1 {
		bottomContentHeight = 1
	}

	a.composeSidebarTerminalPane(canvas, sidebarX, bottomY, contentWidth, bottomContentHeight, blockingOverlayVisible, setTerminalCursor)
	for _, border := range a.renderCache.sidebarBottomBorders.get(sidebarX, bottomY, sidebarWidth, bottomPaneHeight, a.focusedPane == messages.PaneSidebarTerminal) {
		canvas.Compose(border)
	}
}

// composeSidebarTopPane draws the sidebar's top changes/project pane (tab bar,
// content, and borders).
func (a *App) composeSidebarTopPane(canvas *lipgloss.Canvas, sidebarX, topGutter, sidebarWidth, topPaneHeight, contentWidth int) {
	topContentHeight := topPaneHeight - 2
	if topContentHeight < 1 {
		topContentHeight = 1
	}

	// Sidebar tab bar (Changes/Project tabs). The gate skips the tab bar
	// string build entirely while the sidebar reports the same tab bar
	// version at the same compose geometry; see TabbedSidebar.tabBarVersion
	// for the dirtiness invariant.
	tabBarY := topGutter + 1 // Inside the border
	tabBarGate := &a.renderCache.sidebarTopTabBarGate
	tabBarGeom := [4]int{sidebarX + 2, tabBarY, contentWidth, 1}
	if version := a.sidebar.TabBarVersion(); !tabBarGate.clean(version, tabBarGeom) {
		rendered := false
		if tabBar := a.sidebar.TabBarView(); tabBar != "" {
			tabBarContent := clampLines(tabBar, contentWidth, 1)
			rendered = a.renderCache.sidebarTopTabBar.get(tabBarContent, sidebarX+2, tabBarY) != nil
		}
		tabBarGate.record(version, tabBarGeom, rendered)
	}
	tabBarHeight := 0
	if tabBarGate.rendered {
		tabBarHeight = 1
		if tabBarDrawable := a.renderCache.sidebarTopTabBar.drawable; tabBarDrawable != nil {
			canvas.Compose(tabBarDrawable)
		}
	}

	// Sidebar content (below tab bar). The gate skips the content string
	// build while the sidebar reports the same content version at the same
	// geometry; see TabbedSidebar.ContentVersion.
	sidebarContentHeight := topContentHeight - tabBarHeight
	if sidebarContentHeight < 1 {
		sidebarContentHeight = 1
	}
	contentGate := &a.renderCache.sidebarTopContentGate
	contentGeom := [4]int{sidebarX, topGutter, contentWidth, topPaneHeight}
	if version := a.sidebar.ContentVersion(); !contentGate.clean(version, contentGeom) {
		topContent := clampLines(a.sidebar.ContentView(), contentWidth, sidebarContentHeight)
		rendered := a.renderCache.sidebarTopContent.get(topContent, sidebarX+2, topGutter+1+tabBarHeight) != nil
		contentGate.record(version, contentGeom, rendered)
	}
	if contentGate.rendered {
		if topDrawable := a.renderCache.sidebarTopContent.drawable; topDrawable != nil {
			canvas.Compose(topDrawable)
		}
	}
	for _, border := range a.renderCache.sidebarTopBorders.get(sidebarX, topGutter, sidebarWidth, topPaneHeight, a.focusedPane == messages.PaneSidebar) {
		canvas.Compose(border)
	}
}

// composeSidebarTerminalPane draws the sidebar's bottom terminal pane content
// (tab bar, terminal layer or string fallback, status, and help lines).
func (a *App) composeSidebarTerminalPane(canvas *lipgloss.Canvas, sidebarX, bottomY, contentWidth, bottomContentHeight int, blockingOverlayVisible bool, setTerminalCursor func(x, y int)) {
	sidebarOwnsCursor := a.focusedPane == messages.PaneSidebarTerminal && !blockingOverlayVisible
	termLayer := a.sidebarTerminal.TerminalLayerWithCursorOwner(sidebarOwnsCursor)
	if termLayer == nil {
		bottomContent := clampLines(a.sidebarTerminal.View(), contentWidth, bottomContentHeight)
		if bottomDrawable := a.renderCache.sidebarBottomContent.get(bottomContent, sidebarX+2, bottomY+1); bottomDrawable != nil {
			canvas.Compose(bottomDrawable)
		}
		return
	}
	originX, originY := a.sidebarTerminal.TerminalOrigin()
	termW, termH := a.sidebarTerminal.TerminalSize()
	termW = min(termW, contentWidth)

	// The three chrome builders are version-gated (see the model's
	// TabBarVersion/StatusLineVersion/HelpVersion fingerprints). Gate
	// evaluation must run before the layout math below — status emptiness and
	// the help-line count feed termH — while the status/help drawables can
	// only be materialized after it. So each gate first produces just its
	// string on a dirty frame; positions are applied afterwards.

	tabBarHeight := a.composeSidebarTerminalTabBar(canvas, originX, bottomY, contentWidth, bottomContentHeight)

	statusGate := &a.renderCache.sidebarBottomStatusGate
	statusGeom := [4]int{originX, originY, contentWidth, bottomContentHeight}
	status := ""
	statusDirty := false
	if version := a.sidebarTerminal.StatusLineVersion(); !statusGate.clean(version, statusGeom) {
		statusDirty = true
		status = clampLines(a.sidebarTerminal.StatusLine(), contentWidth, 1)
		statusGate.record(version, statusGeom, status != "")
	}
	statusLines := 0
	if statusGate.rendered {
		statusLines = 1
	}

	helpGate := &a.renderCache.sidebarBottomHelpGate
	helpGeom := [4]int{originX, originY, contentWidth, bottomContentHeight}
	helpDirty := false
	helpContent := ""
	helpCount := helpGate.count
	maxHelpHeight := max(bottomContentHeight-statusLines-tabBarHeight, 0)
	helpVersion := a.sidebarTerminal.HelpVersion()
	if !helpGate.clean(helpVersion, helpGeom) {
		helpDirty = true
		helpLines := a.sidebarTerminal.HelpLines(contentWidth)
		if len(helpLines) > maxHelpHeight {
			helpLines = helpLines[:maxHelpHeight]
		}
		helpCount = len(helpLines)
		if helpCount > 0 {
			helpContent = clampLines(strings.Join(helpLines, "\n"), contentWidth, helpCount)
		}
	}

	termH = min(termH, max(bottomContentHeight-statusLines-helpCount-tabBarHeight, 0))
	if sidebarOwnsCursor {
		termLayer = delegateTerminalCursor(termLayer, originX, originY, termW, termH, setTerminalCursor)
	}

	positioned := &compositor.PositionedVTermLayer{
		VTermLayer: termLayer,
		PosX:       originX,
		PosY:       originY,
		Width:      termW,
		Height:     termH,
	}
	canvas.Compose(positioned)

	if statusGate.rendered {
		statusDrawable := a.renderCache.sidebarBottomStatus.drawable
		if statusDirty {
			statusDrawable = a.renderCache.sidebarBottomStatus.get(status, originX, originY+termH)
		}
		if statusDrawable != nil {
			canvas.Compose(statusDrawable)
		}
	}

	if helpDirty {
		rendered := false
		if helpCount > 0 {
			helpY := originY + bottomContentHeight - helpCount - tabBarHeight
			rendered = a.renderCache.sidebarBottomHelp.get(helpContent, originX, helpY) != nil
		} else if !statusGate.rendered && bottomContentHeight > termH+tabBarHeight {
			blank := strings.Repeat(" ", contentWidth)
			rendered = a.renderCache.sidebarBottomHelp.get(blank, originX, originY+bottomContentHeight-1-tabBarHeight) != nil
		}
		helpGate.recordCount(helpVersion, helpGeom, rendered, helpCount)
	}
	if helpGate.rendered {
		if helpDrawable := a.renderCache.sidebarBottomHelp.drawable; helpDrawable != nil {
			canvas.Compose(helpDrawable)
		}
	}
}

// composeSidebarTerminalTabBar draws the single-line tab bar above the sidebar
// terminal and returns the rows it occupies (0 when there is no tab bar).
func (a *App) composeSidebarTerminalTabBar(canvas *lipgloss.Canvas, originX, bottomY, contentWidth, bottomContentHeight int) int {
	tabBarGate := &a.renderCache.sidebarBottomTabBarGate
	tabBarGeom := [4]int{originX, bottomY, contentWidth, bottomContentHeight}
	if version := a.sidebarTerminal.TabBarVersion(); !tabBarGate.clean(version, tabBarGeom) {
		rendered := false
		if tabBar := a.sidebarTerminal.TabBarView(); tabBar != "" {
			tabBarContent := clampLines(tabBar, contentWidth, 1)
			rendered = a.renderCache.sidebarBottomTabBar.get(tabBarContent, originX, bottomY+1) != nil
		}
		tabBarGate.record(version, tabBarGeom, rendered)
	}
	if !tabBarGate.rendered {
		return 0
	}
	if tabBarDrawable := a.renderCache.sidebarBottomTabBar.drawable; tabBarDrawable != nil {
		canvas.Compose(tabBarDrawable)
	}
	return 1
}

// delegateTerminalCursor moves a terminal pane's in-snapshot cursor onto the
// hardware cursor (via setCursor) when it is visible and in bounds, returning a
// layer whose snapshot has ShowCursor=false so exactly one cursor renders. The
// shallow snapshot copy is intentional: only ShowCursor changes; the screen data
// stays read-only for rendering. Returns termLayer unchanged when there is no
// visible cursor to delegate.
func delegateTerminalCursor(termLayer *compositor.VTermLayer, originX, originY, termW, termH int, setCursor func(x, y int)) *compositor.VTermLayer {
	if termLayer == nil || termLayer.Snap == nil {
		return termLayer
	}
	snap := termLayer.Snap
	cursorX := snap.CursorRenderX()
	if snap.ShowCursor && !snap.CursorHidden && snap.ViewOffset == 0 &&
		cursorX >= 0 && snap.CursorY >= 0 &&
		cursorX < termW && snap.CursorY < termH {
		setCursor(originX+cursorX, originY+snap.CursorY)
		snapCopy := *snap
		snapCopy.ShowCursor = false
		termLayer = compositor.NewVTermLayer(&snapCopy)
	}
	return termLayer
}
