package app

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/common"
	"github.com/andyrewlee/amux/internal/ui/compositor"
)

// composeCenterPane draws the center agent pane, using a direct VTerm layer when
// a terminal tab owns the pane and falling back to string rendering otherwise.
func (a *App) composeCenterPane(canvas *lipgloss.Canvas, leftGutter, topGutter, dashWidth int, blockingOverlayVisible bool, setTerminalCursor func(x, y int)) {
	centerX := leftGutter + dashWidth + a.layout.GapX()
	centerWidth := a.layout.CenterWidth()
	centerHeight := a.layout.Height()

	// Check if we can use VTermLayer for direct cell rendering
	centerOwnsCursor := a.focusedPane == messages.PaneCenter && !blockingOverlayVisible
	termLayer := a.center.TerminalLayerWithCursorOwner(centerOwnsCursor)
	if termLayer != nil && a.center.HasTabs() && !a.center.HasDiffViewer() {
		a.composeCenterTerminalLayer(canvas, centerX, topGutter, centerWidth, centerHeight, termLayer, centerOwnsCursor, setTerminalCursor)
		return
	}
	// Fallback to string-based rendering with borders. The content string still
	// has to be rebuilt each frame (it can change — e.g. the diff viewer while
	// scrolling), but it is content-keyed through drawableCache so a stable
	// pane (the common case: unfocused/no-tab center pane renders byte-identical
	// content every frame) reuses the same *StringDrawable and amortizes its
	// one-time cell parse across frames instead of re-parsing on every compose.
	a.renderCache.centerChrome.Invalidate()

	// Diff tabs take the string path every frame; gate the whole build —
	// center.View() (tab bar + diff + help + padding), the bordered-pane wrap,
	// and the clamp — so a stable diff reuses the recorded drawable. The
	// version folds every input the build reads: the diff content fingerprint
	// (all of updateDiffViewer's mutable state), the center chrome versions,
	// the pane focus the border color and SetFocused sync read, and the theme
	// paneBorderColor reads.
	if diffVer, ok := a.center.ActiveDiffContentVersion(); ok {
		diffGate := &a.renderCache.centerDiffGate
		diffGeom := [4]int{centerX, topGutter, centerWidth, centerHeight}
		centerFocused := a.focusedPane == messages.PaneCenter
		version := common.FoldFingerprint(diffVer, a.center.TabBarVersion())
		version = common.FoldFingerprint(version, a.center.HelpVersion())
		version = common.FoldFingerprintBool(version, centerFocused)
		version = common.FoldFingerprintString(version, string(common.GetCurrentTheme().ID))
		if !diffGate.clean(version, diffGeom) {
			diffContent := a.center.View()
			diffView := buildBorderedPane(diffContent, centerWidth, centerHeight, centerFocused)
			rendered := a.renderCache.centerDiffContent.get(clampPane(diffView, centerWidth, centerHeight), centerX, topGutter) != nil
			diffGate.record(version, diffGeom, rendered)
		}
		if diffGate.rendered {
			if diffDrawable := a.renderCache.centerDiffContent.drawable; diffDrawable != nil {
				canvas.Compose(diffDrawable)
			}
		}
		return
	}

	if a.center.HasTabs() {
		centerView := buildBorderedPane(a.center.View(), centerWidth, centerHeight, a.focusedPane == messages.PaneCenter)
		if centerDrawable := a.renderCache.centerContent.get(clampPane(centerView, centerWidth, centerHeight), centerX, topGutter); centerDrawable != nil {
			canvas.Compose(centerDrawable)
		}
		return
	}

	// No-tabs center (welcome / workspace info / "Select a workspace"): the
	// whole string build + border render + clamp is gated on a fingerprint of
	// its inputs, like the diff gate above — a stable empty-center pane (the
	// common dashboard state) reuses the recorded drawable instead of paying
	// lipgloss border composition every frame.
	staticGate := &a.renderCache.centerStaticGate
	staticGeom := [4]int{centerX, topGutter, centerWidth, centerHeight}
	if version := a.centerStaticContentVersion(); !staticGate.clean(version, staticGeom) {
		a.centerStaticBuilds++
		centerView := buildBorderedPane(a.renderCenterPaneContent(), centerWidth, centerHeight, a.focusedPane == messages.PaneCenter)
		rendered := a.renderCache.centerStaticContent.get(clampPane(centerView, centerWidth, centerHeight), centerX, topGutter) != nil
		staticGate.record(version, staticGeom, rendered)
	}
	if staticGate.rendered {
		if centerDrawable := a.renderCache.centerStaticContent.drawable; centerDrawable != nil {
			canvas.Compose(centerDrawable)
		}
	}
}

// centerStaticContentVersion fingerprints every input the no-tabs center
// string path reads: which content variant renders (showWelcome), the fields
// renderWorkspaceInfo draws, button focus/index, keymap hints, the theme the
// styles/border color resolve through, and pane focus for the border. Any
// change lands as a new fingerprint, so the gate self-invalidates without
// bump discipline.
func (a *App) centerStaticContentVersion() uint64 {
	version := common.FoldFingerprintBool(0, a.showWelcome)
	if ws := a.activeWorkspace; ws != nil {
		version = common.FoldFingerprintString(version, ws.Name)
		version = common.FoldFingerprintString(version, ws.Branch)
		version = common.FoldFingerprintString(version, ws.Root)
	}
	if p := a.activeProject; p != nil {
		version = common.FoldFingerprintString(version, p.Name)
	}
	version = common.FoldFingerprintBool(version, a.centerBtnFocused)
	version = common.FoldFingerprint(version, uint64(int64(a.centerBtnIndex)))
	version = common.FoldFingerprintBool(version, a.config.UI.ShowKeymapHints)
	version = common.FoldFingerprintString(version, string(common.GetCurrentTheme().ID))
	version = common.FoldFingerprintBool(version, a.focusedPane == messages.PaneCenter)
	return version
}

// composeCenterTerminalLayer draws the center pane's direct VTerm layer plus its
// chrome (borders, tab bar, status line, help lines).
func (a *App) composeCenterTerminalLayer(canvas *lipgloss.Canvas, centerX, topGutter, centerWidth, centerHeight int, termLayer *compositor.VTermLayer, centerOwnsCursor bool, setTerminalCursor func(x, y int)) {
	// Get terminal viewport from center model (accounts for borders, tab bar, help lines)
	termOffsetX, termOffsetY, termW, termH := a.center.TerminalViewport()
	termX := centerX + termOffsetX
	termY := topGutter + termOffsetY
	if centerOwnsCursor {
		termLayer = delegateTerminalCursor(termLayer, termX, termY, termW, termH, setTerminalCursor)
	}

	// Compose terminal layer first; chrome is drawn on top without clearing the content area.
	positionedTermLayer := &compositor.PositionedVTermLayer{
		VTermLayer: termLayer,
		PosX:       termX,
		PosY:       termY,
		Width:      termW,
		Height:     termH,
	}
	canvas.Compose(positionedTermLayer)

	// Draw borders without touching the content area.
	for _, border := range a.renderCache.centerBorders.get(centerX, topGutter, centerWidth, centerHeight, a.focusedPane == messages.PaneCenter) {
		canvas.Compose(border)
	}

	contentWidth := a.center.ContentWidth()
	if contentWidth < 1 {
		contentWidth = 1
	}

	// Tab bar (top of content area). The gate skips the string build while
	// the center reports the same tab bar fingerprint at the same geometry;
	// see Model.TabBarVersion. tabHits refresh only on a build, which is
	// what the user last saw — every mutation bumps the fingerprint.
	tabBarGate := &a.renderCache.centerTabBarGate
	tabBarGeom := [4]int{termX, topGutter + 1, contentWidth, termOffsetY - 1}
	if version := a.center.TabBarVersion(); !tabBarGate.clean(version, tabBarGeom) {
		tabBar := clampLines(a.center.TabBarView(), contentWidth, termOffsetY-1)
		rendered := a.renderCache.centerTabBar.get(tabBar, termX, topGutter+1) != nil
		tabBarGate.record(version, tabBarGeom, rendered)
	}
	if tabBarGate.rendered {
		if tabBarDrawable := a.renderCache.centerTabBar.drawable; tabBarDrawable != nil {
			canvas.Compose(tabBarDrawable)
		}
	}

	// Status line (directly below terminal content); see Model.StatusLineVersion.
	statusGate := &a.renderCache.centerStatusGate
	statusGeom := [4]int{termX, termY + termH, contentWidth, 1}
	if version := a.center.StatusLineVersion(); !statusGate.clean(version, statusGeom) {
		rendered := false
		if status := clampLines(a.center.ActiveTerminalStatusLine(), contentWidth, 1); status != "" {
			rendered = a.renderCache.centerStatus.get(status, termX, termY+termH) != nil
		}
		statusGate.record(version, statusGeom, rendered)
	}
	if statusGate.rendered {
		if statusDrawable := a.renderCache.centerStatus.drawable; statusDrawable != nil {
			canvas.Compose(statusDrawable)
		}
	}

	// Help lines at bottom of pane. The gate skips the help string build
	// entirely while the center model reports the same help version at the
	// same compose geometry; see Model.helpVersion for the dirtiness
	// invariant. helpY depends on topGutter+centerHeight only through their
	// sum, so the sum is what the geometry key carries.
	helpGate := &a.renderCache.centerHelpGate
	helpGeom := [4]int{termX, termY, contentWidth, topGutter + centerHeight}
	if version := a.center.HelpVersion(); !helpGate.clean(version, helpGeom) {
		rendered := false
		if helpLines := a.center.HelpLines(contentWidth); len(helpLines) > 0 {
			helpContent := clampLines(strings.Join(helpLines, "\n"), contentWidth, len(helpLines))
			helpY := topGutter + centerHeight - 1 - len(helpLines)
			if helpY > termY {
				rendered = a.renderCache.centerHelp.get(helpContent, termX, helpY) != nil
			}
		}
		helpGate.record(version, helpGeom, rendered)
	}
	if helpGate.rendered {
		if helpDrawable := a.renderCache.centerHelp.drawable; helpDrawable != nil {
			canvas.Compose(helpDrawable)
		}
	}
}
