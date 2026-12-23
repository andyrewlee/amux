package common

import (
	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
)

// handlePaste appends the first pasted line to the focused text field. Theme,
// update, and close rows are not text fields, so they ignore paste; the field
// filters (printable / duration runes) are the same ones typed input uses.
func (s *SettingsDialog) handlePaste(msg tea.PasteMsg) (*SettingsDialog, tea.Cmd) {
	txt := PasteFirstLine(msg.Content)
	switch {
	case isTextField(s.focusedItem):
		s.appendFocusedText(txt)
	case isAssistantsField(s.focusedItem):
		s.assistantNotice = ""
		if s.assistantAdding {
			if s.assistantAddField == 0 {
				s.assistantAddName += keepRunes(txt, isPrintableFieldRune)
			} else {
				s.assistantAddCmd += keepRunes(txt, isPrintableFieldRune)
			}
		} else {
			s.appendFocusedAssistantText(txt)
		}
	}
	return s, nil
}

func (s *SettingsDialog) handleSelect() (*SettingsDialog, tea.Cmd) {
	switch s.focusedItem {
	case settingsItemKeymapHints:
		s.keymapHints = !s.keymapHints
		return s, nil
	case settingsItemNotifyOnDone:
		s.notifyOnDone = !s.notifyOnDone
		return s, nil

	case settingsItemTheme:
		if s.themeCursor >= 0 && s.themeCursor < len(s.themes) {
			s.theme = s.themes[s.themeCursor].ID
		}
		return s, func() tea.Msg { return ThemePreview{Theme: s.theme, Session: s.session} }

	case settingsItemUpdate:
		if s.updateAvailable {
			s.visible = false
			return s, func() tea.Msg { return messages.TriggerUpgrade{} }
		}

	case settingsItemClose:
		s.visible = false
		return s, func() tea.Msg { return SettingsResult{} }
	}
	return s, nil
}

// handleNextSection moves focus to the next section (Tab key).
func (s *SettingsDialog) handleNextSection() (*SettingsDialog, tea.Cmd) {
	s.focusedItem++
	// Skip update item if no update available
	if s.focusedItem == settingsItemUpdate && !s.updateAvailable {
		s.focusedItem = settingsItemClose
	}
	if s.focusedItem > settingsItemClose {
		s.focusedItem = settingsItemTheme
	}
	return s, nil
}

// handlePrevSection moves focus to the previous section (Shift+Tab key).
func (s *SettingsDialog) handlePrevSection() (*SettingsDialog, tea.Cmd) {
	s.focusedItem--
	// Skip update item if no update available, landing on the item before it.
	if s.focusedItem == settingsItemUpdate && !s.updateAvailable {
		s.focusedItem = settingsItemAssistants
	}
	if s.focusedItem < 0 {
		s.focusedItem = settingsItemClose
	}
	return s, nil
}

// handleNext cycles within the current section (down/j keys).
// For theme section, cycles through themes. For others, moves to next section.
func (s *SettingsDialog) handleNext() (*SettingsDialog, tea.Cmd) {
	if s.focusedItem == settingsItemTheme {
		s.themeCursor = (s.themeCursor + 1) % len(s.themes)
		s.theme = s.themes[s.themeCursor].ID
		return s, func() tea.Msg { return ThemePreview{Theme: s.theme, Session: s.session} }
	}
	return s.handleNextSection()
}

// handlePrev cycles within the current section (up/k keys).
// For theme section, cycles through themes. For others, moves to previous section.
func (s *SettingsDialog) handlePrev() (*SettingsDialog, tea.Cmd) {
	if s.focusedItem == settingsItemTheme {
		s.themeCursor--
		if s.themeCursor < 0 {
			s.themeCursor = len(s.themes) - 1
		}
		s.theme = s.themes[s.themeCursor].ID
		return s, func() tea.Msg { return ThemePreview{Theme: s.theme, Session: s.session} }
	}
	return s.handlePrevSection()
}

func (s *SettingsDialog) handleClick(msg tea.MouseClickMsg) tea.Cmd {
	// composeVisibleLines is what View() actually renders (a height-clamped,
	// scroll-offset window of the body plus the always-visible footer), and
	// it remaps s.hitRegions to match those on-screen coordinates. Using the
	// raw, unclamped renderLines() here would let clicks resolve against
	// rows that are currently scrolled out of view.
	lines := s.composeVisibleLines()
	contentHeight := len(lines)
	if contentHeight == 0 {
		return nil
	}

	dialogX, dialogY, dialogW, dialogH := s.dialogBounds(contentHeight)
	if msg.X < dialogX || msg.X >= dialogX+dialogW || msg.Y < dialogY || msg.Y >= dialogY+dialogH {
		return nil
	}

	_, _, contentOffsetX, contentOffsetY := s.dialogFrame()
	localX := msg.X - dialogX - contentOffsetX
	localY := msg.Y - dialogY - contentOffsetY
	if localX < 0 || localY < 0 {
		return nil
	}

	for _, hit := range s.hitRegions {
		if hit.region.Contains(localX, localY) {
			s.focusedItem = hit.item
			if hit.item == settingsItemTheme && hit.index >= 0 {
				s.themeCursor = hit.index
			}
			if hit.item == settingsItemAssistants && hit.index >= 0 {
				s.assistantCursor = hit.index
			}
			_, cmd := s.handleSelect()
			return cmd
		}
	}
	return nil
}
