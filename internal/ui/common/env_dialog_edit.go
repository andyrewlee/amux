package common

import (
	"sort"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

// handlePaste appends the first pasted line to the focused field through the
// same printable-rune filter typed input uses. Paste is text, never a
// shortcut: it cannot submit, cancel, or toggle add mode.
func (d *EnvDialog) handlePaste(msg tea.PasteMsg) *EnvDialog {
	d.notice = ""
	txt := PasteFirstLine(msg.Content)
	if !d.adding {
		d.appendFocusedText(txt)
		return d
	}
	if d.addField == 0 {
		d.addName += keepRunes(txt, isPrintableFieldRune)
	} else {
		d.addValue += keepRunes(txt, isPrintableFieldRune)
	}
	return d
}

// updateAddMode handles input while the two-field add input is open: Tab
// toggles between name and value, Enter advances name->value (when the name
// is valid) and commits from the value field, Esc cancels just the add
// (list edits are untouched). Structural list keys are inert here.
func (d *EnvDialog) updateAddMode(keyMsg tea.KeyPressMsg) (*EnvDialog, tea.Cmd) {
	switch {
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("esc"))):
		d.cancelAdd("add canceled")
		return d, nil

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("tab", "shift+tab"))):
		d.addField = 1 - d.addField
		return d, nil

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("enter"))):
		if d.addField == 0 {
			if err := d.validateAddName(); err != "" {
				d.addError = err
				return d, nil
			}
			d.addError = ""
			d.addField = 1
			return d, nil
		}
		d.commitAdd()
		return d, nil

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("backspace"))):
		if d.addField == 0 {
			d.addName = TrimLastRune(d.addName)
		} else {
			d.addValue = TrimLastRune(d.addValue)
		}
		return d, nil
	}

	if keyMsg.Text != "" {
		txt := keepRunes(keyMsg.Text, isPrintableFieldRune)
		if d.addField == 0 {
			d.addName += txt
		} else {
			d.addValue += txt
		}
	}
	return d, nil
}

// startAdd opens the two-field add input.
func (d *EnvDialog) startAdd() {
	d.adding = true
	d.addField = 0
	d.addName = ""
	d.addValue = ""
	d.addError = ""
}

// cancelAdd closes the add input without committing, leaving a footer note.
func (d *EnvDialog) cancelAdd(note string) {
	d.adding = false
	d.addError = ""
	if note != "" {
		d.notice = note
	}
}

// validateAddName enforces the generic name rules plus the optional domain
// validator; it returns "" for a usable name or the error text to display.
func (d *EnvDialog) validateAddName() string {
	name := strings.TrimSpace(d.addName)
	if name == "" {
		return "name required"
	}
	if strings.ContainsAny(name, " \t\n\r=") {
		return "name must not contain whitespace or '='"
	}
	for _, r := range name {
		if !isPrintableFieldRune(r) {
			return "name must be printable"
		}
	}
	if d.keyValidator != nil {
		if err := d.keyValidator(name); err != "" {
			return err
		}
	}
	return ""
}

// commitAdd applies the add: a duplicate name cancels the add and focuses
// the existing row (never silently overwrite); a new name is inserted at
// its sorted position so the display order stays sorted.
func (d *EnvDialog) commitAdd() {
	name := strings.TrimSpace(d.addName)
	if err := d.validateAddName(); err != "" {
		d.addError = err
		return
	}
	if _, exists := d.values[name]; exists {
		for i, k := range d.keys {
			if k == name {
				d.cursor = i
				break
			}
		}
		d.cancelAdd(name + " already exists")
		return
	}
	idx := sort.SearchStrings(d.keys, name)
	d.keys = append(d.keys, "")
	copy(d.keys[idx+1:], d.keys[idx:])
	d.keys[idx] = name
	d.values[name] = d.addValue
	d.cursor = idx
	d.cancelAdd("added " + name)
}

// moveCursor moves the row cursor by delta, wrapping within the row list
// (mirroring moveAssistantCursor's theme-cursor-style wraparound).
func (d *EnvDialog) moveCursor(delta int) {
	n := len(d.keys)
	if n == 0 {
		return
	}
	d.cursor = ((d.cursor+delta)%n + n) % n
}

// focusedKey returns the key at cursor, or "" if the row list is empty or the
// cursor is out of range.
func (d *EnvDialog) focusedKey() (string, bool) {
	if d.cursor < 0 || d.cursor >= len(d.keys) {
		return "", false
	}
	return d.keys[d.cursor], true
}

// appendFocusedText appends filtered text to the focused row's value, reusing
// the same printable-rune filter as the tmux fields and assistant commands.
func (d *EnvDialog) appendFocusedText(txt string) {
	k, ok := d.focusedKey()
	if !ok {
		return
	}
	d.values[k] += keepRunes(txt, isPrintableFieldRune)
}

// deleteFocusedRune removes the last rune from the focused row's value.
func (d *EnvDialog) deleteFocusedRune() {
	k, ok := d.focusedKey()
	if !ok {
		return
	}
	d.values[k] = TrimLastRune(d.values[k])
}

// deleteFocusedPair removes the focused key/value pair outright (not just its
// value) and clamps the cursor to stay within the now-shorter row list.
func (d *EnvDialog) deleteFocusedPair() {
	k, ok := d.focusedKey()
	if !ok {
		return
	}
	delete(d.values, k)
	d.keys = append(d.keys[:d.cursor], d.keys[d.cursor+1:]...)
	if d.cursor >= len(d.keys) {
		d.cursor = len(d.keys) - 1
	}
	if d.cursor < 0 {
		d.cursor = 0
	}
}
