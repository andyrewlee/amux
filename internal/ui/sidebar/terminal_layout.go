package sidebar

import (
	"github.com/andyrewlee/amux/internal/pty"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// tabBarHeight is the height of the terminal tab bar (single line, no borders).
// It aliases the shared common.TabBarHeight so the center and sidebar panes
// stay in lockstep.
const tabBarHeight = common.TabBarHeight

// statusLineReserve keeps space for the status line even when hidden.
const statusLineReserve = 1

func (m *TerminalModel) helpLinesForLayout(width int) []string {
	if !m.showKeymapHints {
		return nil
	}
	if width < 1 {
		width = 1
	}
	helpLines := m.helpLines(width)
	maxHelpHeight := m.height - tabBarHeight - statusLineReserve
	if maxHelpHeight < 0 {
		maxHelpHeight = 0
	}
	if len(helpLines) > maxHelpHeight {
		helpLines = helpLines[:maxHelpHeight]
	}
	return helpLines
}

func (m *TerminalModel) terminalViewportSize() (int, int) {
	width := m.width
	if width < 1 {
		width = 1
	}
	height := m.height - tabBarHeight - statusLineReserve - len(m.helpLinesForLayout(width))
	if height < 1 {
		height = 1
	}
	return width, height
}

func (m *TerminalModel) refreshTerminalSize() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	m.SetSize(m.width, m.height)
}

// TerminalOrigin returns the absolute origin for terminal rendering.
func (m *TerminalModel) TerminalOrigin() (int, int) {
	// Offset Y by tab bar height (tab bar always renders when terminal exists).
	return m.offsetX, m.offsetY + tabBarHeight
}

// TerminalSize returns the terminal render size.
func (m *TerminalModel) TerminalSize() (int, int) {
	width, height := m.terminalViewportSize()
	return width, height
}

// SetSize sets the terminal section size
func (m *TerminalModel) SetSize(width, height int) {
	m.width = width
	m.height = height

	// Calculate actual terminal dimensions (accounting for tab bar, help lines, status reserve)
	termWidth, termHeight := m.terminalContentSize()

	// Resize all terminal vtems across all workspaces only if size changed.
	// The vterm resize happens under ts.mu; the winsize ioctl is collected
	// and run after the lock releases — a syscall must not sit inside the
	// render lock the reader path also contends on.
	var resized []*pty.Terminal
	for _, tabs := range m.tabs.ByWorkspace {
		for _, tab := range tabs {
			if tab.State == nil {
				continue
			}
			ts := tab.State
			withMu(&ts.mu, func() {
				if ts.VTerm != nil && (ts.lastWidth != termWidth || ts.lastHeight != termHeight) {
					ts.lastWidth = termWidth
					ts.lastHeight = termHeight
					ts.VTerm.Resize(termWidth, termHeight)
					if ts.Terminal != nil {
						resized = append(resized, ts.Terminal)
					}
				}
			})
		}
	}
	if len(resized) > 0 {
		if ptyRows, ptyCols, ok := pty.WinsizeFromInts(termHeight, termWidth); ok {
			for _, term := range resized {
				_ = setTerminalSizeFn(term, ptyRows, ptyCols)
			}
		}
	}
}
