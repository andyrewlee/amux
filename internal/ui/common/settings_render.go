package common

import (
	"charm.land/lipgloss/v2"
)

func (s *SettingsDialog) dialogFrame() (frameX, frameY, offsetX, offsetY int) {
	return dialogFrameOffsets(s.dialogStyle())
}

func (s *SettingsDialog) dialogBounds(contentHeight int) (x, y, w, h int) {
	return centerDialogBounds(s.width, s.height, s.dialogStyle(), contentHeight)
}

// innerWidth is the cells one settings row may occupy before the dialog style
// would wrap it.
func (s *SettingsDialog) innerWidth() int {
	return dialogInnerWidth(s.dialogContentWidth())
}

// fieldText composes a `name: value` row that fits beside the two-cell cursor
// prefix. Fields are append-only, so while one is focused its tail stays
// visible (that is where typing lands); otherwise the start identifies the
// value. A long name gives way before the value disappears entirely.
func (s *SettingsDialog) fieldText(name, value string, focused bool) string {
	name = SanitizeDisplayText(name, len(name))
	value = SanitizeDisplayText(value, len(value))
	const sep = ": "
	avail := max(2, s.innerWidth()-settingsRowPrefixWidth-len(sep))
	valueWidth := lipgloss.Width(value)
	if lipgloss.Width(name)+valueWidth <= avail {
		return name + sep + value
	}
	name = TruncateRightCells(name, avail-min(valueWidth, avail/2), "…", 0)
	budget := avail - lipgloss.Width(name)
	if focused {
		return name + sep + TruncateLeftCells(value, budget, "…", 0)
	}
	return name + sep + TruncateRightCells(value, budget, "…", 0)
}

// settingsRowPrefixWidth is the cursor gutter every focusable row starts with.
const settingsRowPrefixWidth = 2

func (s *SettingsDialog) addHit(item settingsItem, index, y int) {
	s.hitRegions = append(s.hitRegions, settingsHitRegion{
		item: item, index: index,
		region: HitRegion{X: 0, Y: y, Width: s.innerWidth(), Height: 1},
	})
}

func (s *SettingsDialog) renderLines() []string {
	s.hitRegions = s.hitRegions[:0]
	s.assistantAddBodyIndex = -1
	var lines []string

	title := lipgloss.NewStyle().Bold(true).Foreground(ColorPrimary())
	label := lipgloss.NewStyle().Foreground(ColorMuted())
	muted := lipgloss.NewStyle().Foreground(ColorMuted())

	lines = append(lines, title.Render("Settings"), "")

	lines = append(lines, label.Render("Theme"))
	for i, t := range s.themes {
		style, prefix := muted, "  "
		if i == s.themeCursor {
			style = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			prefix = Icons.Cursor + " "
		}
		y := len(lines)
		lines = append(lines, prefix+style.Render(t.Name))
		s.addHit(settingsItemTheme, i, y)
	}
	lines = append(lines, "")

	// Tmux section. These persist to config and are read at launch, so the
	// header carries a restart hint. Each field is an editable, focusable row.
	lines = append(lines, label.Render("Tmux ")+muted.Render("(restart to apply)"))
	tmuxFields := []struct {
		item  settingsItem
		name  string
		value string
	}{
		{settingsItemTmuxServer, "Server", s.tmuxServer},
		{settingsItemTmuxConfig, "Config", s.tmuxConfigPath},
		{settingsItemTmuxSync, "Sync interval", s.tmuxSyncInterval},
	}
	for _, f := range tmuxFields {
		style, prefix := muted, "  "
		if s.focusedItem == f.item {
			style = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			prefix = Icons.Cursor + " "
		}
		y := len(lines)
		lines = append(lines, prefix+style.Render(s.fieldText(f.name, f.value, s.focusedItem == f.item)))
		s.addHit(f.item, -1, y)
	}
	lines = append(lines, "")

	// Interface section — ui.* keys that used to be JSON-only. The two
	// toggles flip with enter/space and apply immediately on close; the
	// viewer command is a text field and lands on the next viewer tab.
	lines = append(lines, label.Render("Interface"))
	uiRows := []struct {
		item  settingsItem
		name  string
		value string
	}{
		{settingsItemKeymapHints, "Keybinding hints", checkValue(s.keymapHints)},
		{settingsItemNotifyOnDone, "Bell when agent finishes", checkValue(s.notifyOnDone)},
		{settingsItemViewerCmd, "Viewer command", s.viewerCmd},
	}
	for _, f := range uiRows {
		style, prefix := muted, "  "
		if s.focusedItem == f.item {
			style = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			prefix = Icons.Cursor + " "
		}
		y := len(lines)
		lines = append(lines, prefix+style.Render(s.fieldText(f.name, f.value, s.focusedItem == f.item)))
		s.addHit(f.item, -1, y)
	}
	lines = append(lines, "")

	lines = s.renderAssistantLines(lines, label, muted)

	lines = append(lines, label.Render("Version"))
	if s.currentVersion == "" || s.currentVersion == "dev" {
		lines = append(lines, muted.Render("  Development build"))
	} else {
		lines = append(lines, muted.Render("  "+s.currentVersion))
	}
	if s.updateHint != "" {
		// The hint carries the upgrade command, so it wraps instead of
		// losing its end to an ellipsis.
		lines = s.appendWrapped(lines, muted, s.updateHint)
	}

	if s.updateAvailable {
		style := lipgloss.NewStyle().Foreground(ColorSuccess())
		if s.focusedItem == settingsItemUpdate {
			style = style.Bold(true)
		}
		y := len(lines)
		lines = append(lines, style.Render("  [Update to "+s.latestVersion+"]"))
		s.addHit(settingsItemUpdate, -1, y)
	}
	lines = append(lines, "")

	style := muted
	if s.focusedItem == settingsItemClose {
		style = lipgloss.NewStyle().Foreground(ColorPrimary())
	}
	y := len(lines)
	lines = append(lines, style.Render("[Close]"))
	s.addHit(settingsItemClose, -1, y)

	return fitDialogRows(lines, s.innerWidth())
}

// appendWrapped appends indented prose as however many rows it needs.
func (s *SettingsDialog) appendWrapped(lines []string, style lipgloss.Style, text string) []string {
	for _, row := range wrapDialogText(text, s.innerWidth()-settingsRowPrefixWidth) {
		lines = append(lines, style.Render("  "+row))
	}
	return lines
}

// checkValue renders a bool row's value in the same `name: value` idiom the
// text rows use — no checkbox glyph, just on/off.
func checkValue(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// renderAssistantLines appends the Assistants section: one row per roster
// entry (name + editable command). Rendered whenever a roster was set via
// SetAssistants (production always sets one; dialogs built directly in tests
// without it show no section, matching how an empty theme/update list would
// render). An empty roster still shows the header plus a hint so the ctrl+a
// first-add affordance is discoverable. The add input and post-add notice
// render inline.
func (s *SettingsDialog) renderAssistantLines(lines []string, label, muted lipgloss.Style) []string {
	if !s.assistantsSet && !s.assistantAdding {
		return lines
	}
	lines = append(lines, label.Render("Assistants"))
	if len(s.assistantNames) == 0 && !s.assistantAdding {
		style, prefix := muted, "  "
		if s.focusedItem == settingsItemAssistants {
			style = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			prefix = Icons.Cursor + " "
		}
		lines = append(lines, prefix+style.Render("(none — ctrl+a to add)"))
	}
	for i, name := range s.assistantNames {
		style, prefix := muted, "  "
		if s.focusedItem == settingsItemAssistants && i == s.assistantCursor && !s.assistantAdding {
			style = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			prefix = Icons.Cursor + " "
		}
		y := len(lines)
		focused := s.focusedItem == settingsItemAssistants && i == s.assistantCursor
		lines = append(lines, prefix+style.Render(s.fieldText(name, s.assistantCommands[name], focused)))
		s.addHit(settingsItemAssistants, i, y)
	}
	if s.assistantAdding {
		lines = s.renderAssistantAddLines(lines, muted)
	} else if s.assistantNotice != "" {
		lines = s.appendWrapped(lines, muted, s.assistantNotice)
	}
	return append(lines, "")
}

// renderAssistantAddLines renders the two-field add input under the roster
// rows, highlighting whichever field is active while the section is focused.
func (s *SettingsDialog) renderAssistantAddLines(lines []string, muted lipgloss.Style) []string {
	nameStyle, cmdStyle := muted, muted
	namePrefix, cmdPrefix := "  ", "  "
	if s.focusedItem == settingsItemAssistants {
		if s.assistantAddField == 0 {
			nameStyle = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			namePrefix = Icons.Cursor + " "
		} else {
			cmdStyle = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			cmdPrefix = Icons.Cursor + " "
		}
	}
	lines = append(lines,
		muted.Render("  New assistant"))
	// The add block registers no hit regions; record the name row's
	// body-relative index so focusedBodyIndex can anchor the scroll window
	// on the field being edited instead of on the roster rows above it.
	s.assistantAddBodyIndex = len(lines) - settingsHeaderLines
	lines = append(lines,
		namePrefix+nameStyle.Render(s.fieldText("name", "   "+s.assistantAddName, true)),
		cmdPrefix+cmdStyle.Render(s.fieldText("command", s.assistantAddCmd, true)))
	if s.assistantAddError != "" {
		lines = s.appendWrapped(lines, lipgloss.NewStyle().Foreground(ColorError()), s.assistantAddError)
	}
	return lines
}
