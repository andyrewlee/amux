package center

import (
	"github.com/andyrewlee/amux/internal/ui/common"
)

// HelpLines returns the help lines for the given width, respecting visibility.
func (m *Model) HelpLines(width int) []string {
	m.helpBuilds++
	if !m.showKeymapHints {
		return nil
	}
	if width < 1 {
		width = 1
	}
	return m.helpLines(width)
}

// HelpVersion returns the monotonic version of the inputs to HelpLines. The
// compose layer in internal/app skips rebuilding the help string while this
// version and the compose geometry are unchanged.
func (m *Model) HelpVersion() uint64 {
	return m.helpVersion
}

// markHelpDirty bumps helpVersion. It MUST be called by every update path
// that changes HelpLines output; see the helpVersion field invariant.
func (m *Model) markHelpDirty() {
	m.helpVersion++
}

// HelpBuildCount reports how many times HelpLines has been invoked. Test
// instrumentation for the compose-time skip gate; not for production use.
func (m *Model) HelpBuildCount() uint64 {
	return m.helpBuilds
}

func (m *Model) helpItem(key, desc string) string {
	return common.RenderHelpItem(m.styles, key, desc)
}

// helpEntries is the single source of truth for the hint-bar items —
// helpLines renders them styled, helpLineCount wraps the plain text.
func (m *Model) helpEntries() [][2]string {
	var items [][2]string
	if m.workspace != nil {
		items = append(items, [2]string{"C-Spc t a", "new agent tab"})
	}
	if len(m.getTabs()) > 0 {
		items = append(items,
			[2]string{"C-Spc t x", "close"},
			[2]string{"C-Spc t d", "detach"},
			[2]string{"C-Spc t r", "reattach"},
			[2]string{"C-Spc t s", "restart"},
			[2]string{"C-Spc t p", "prev"},
			[2]string{"C-Spc t n", "next"},
			[2]string{"C-Spc 1-9", "jump tab"},
		)
		// On a pane-alternate tab the unmodified paging keys are forwarded to
		// the hosted app rather than scrolling local history, so the local
		// scroll hints would misstate them.
		if !m.activeTabPaneAlternate() {
			items = append(items,
				[2]string{"PgUp", "scroll up"},
				[2]string{"PgDn", "scroll down"},
			)
		}
	}
	return items
}

func (m *Model) helpLines(contentWidth int) []string {
	entries := m.helpEntries()
	items := make([]string, 0, len(entries))
	for _, e := range entries {
		items = append(items, m.helpItem(e[0], e[1]))
	}
	return common.WrapHelpItems(items, contentWidth)
}

// helpLineCount is the wrap count terminalMetrics needs, computed on the
// unstyled "key:desc" text — same widths (RenderHelpItem's printable output
// is exactly key+":"+desc and HelpKey/HelpDesc are foreground-only styles),
// but zero lipgloss renders. Callers needing the line count must use this
// rather than len(helpLines) — the styled render is the expensive part.
func (m *Model) helpLineCount(contentWidth int) int {
	entries := m.helpEntries()
	plain := make([]string, 0, len(entries))
	for _, e := range entries {
		plain = append(plain, e[0]+":"+e[1])
	}
	return len(common.WrapHelpItems(plain, contentWidth))
}
