package common

import (
	"sort"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// EnvScope identifies which env editor emitted an EnvDialogResult — the
// workspace-scoped and project-scoped editors share this widget, and the
// scope (set at construction) is what routes the result, not which App
// pointer happens to be non-nil.
type EnvScope int

const (
	// EnvScopeWorkspace is the default: the workspace env editor.
	EnvScopeWorkspace EnvScope = iota
	// EnvScopeProject is the per-project env editor.
	EnvScopeProject
)

// EnvDialogResult is sent when an environment-variable dialog closes.
// Canceled is true when the user dismissed via Esc, in which case the
// caller must discard every edit (no mutation, no persist) -- the same
// cancel contract SettingsResult uses.
type EnvDialogResult struct {
	Canceled bool
	Scope    EnvScope
}

// EnvDialog is a modal dialog that edits a single workspace's
// environment-variable map. It mirrors SettingsDialog's Assistants section
// (handleAssistantFieldKey in settings_assistants.go): rows render as
// "key: value", Up/Down move a row cursor, printable runes edit the focused
// row's value, Backspace deletes the last rune of the focused value, and
// Ctrl+D removes the focused pair outright.
//
// This widget is domain-agnostic on purpose (internal/ui/common imports
// neither internal/data nor internal/process elsewhere): it just edits
// whatever map[string]string it is given. Excluding reserved keys
// (process.IsReservedScriptEnvKey) is the caller's job -- see
// internal/app's handleShowWorkspaceEnvDialog, which filters ws.Env before
// calling NewEnvDialog and filters again defensively before persisting.
// Callers that want domain validation surfaced inside the dialog wire
// SetKeyValidator (e.g. to reject reserved names) -- without one the dialog
// enforces only the generic name rules (non-empty, no whitespace/'=').
//
// Adding a new pair: ctrl+a opens a two-field input (name -> value, Tab
// switches fields, Enter commits, Esc cancels just the add). A duplicate
// name cancels the add and moves the cursor to the existing row instead of
// silently overwriting it.
type EnvDialog struct {
	visible bool
	width   int
	height  int
	title   string

	// scrollOffset is the first visible row of the scrollable body (the
	// env rows plus the add-entry block), evaluated fresh on every render so
	// the focused row stays inside the window — the same shape as
	// SettingsDialog.scrollOffset (settings_scroll.go).
	scrollOffset int

	// keys is the display order. It is built once at construction (sorted,
	// for a deterministic and testable row order); removes shrink it and adds
	// insert at the sorted position, so the order stays stable and sorted
	// without ever re-sorting.
	keys   []string
	values map[string]string
	cursor int

	// Add-mode state (see the doc comment above). The mode's transition
	// shape is the checked table addModeMachine (add_model.go); the fields
	// below are that machine's runtime projection ((adding, addField) ↔
	// browsing/name-entry/cmd-entry), which add_model_test.go asserts
	// step-for-step. notice is a transient footer line shown after an
	// add/cancel/duplicate outcome; it clears on the next keypress.
	// keyValidator is the optional domain hook from SetKeyValidator
	// ("" return = accept).
	adding       bool
	addField     int // 0 = name, 1 = value
	addName      string
	addValue     string
	addError     string
	notice       string
	keyValidator func(string) string
	scope        EnvScope
}

// NewEnvDialog seeds the dialog from env, which is copied so later edits in
// the dialog cannot alias the caller's map (mirroring SetAssistants).
func NewEnvDialog(env map[string]string) *EnvDialog {
	keys := make([]string, 0, len(env))
	values := make(map[string]string, len(env))
	for k, v := range env {
		keys = append(keys, k)
		values[k] = v
	}
	sort.Strings(keys)
	return &EnvDialog{keys: keys, values: values, title: "Workspace Environment"}
}

// SetTitle overrides the rendered heading — the project-level editor reuses
// this dialog but is not workspace-scoped, so it must not claim to be.
func (d *EnvDialog) SetTitle(title string) {
	if title != "" {
		d.title = title
	}
}

// SetScope marks which editor instance this dialog is; emitted
// EnvDialogResults carry it so dispatch routes on the result itself.
func (d *EnvDialog) SetScope(scope EnvScope) {
	d.scope = scope
}

// SetKeyValidator installs the optional domain check run on a new key name
// when the user commits an add ("" return = accept; anything else renders as
// the in-dialog error). The workspace editor wires this to
// process.IsReservedScriptEnvKey so a reserved name is rejected visibly, not
// just dropped at persist time by the caller-side filter.
func (d *EnvDialog) SetKeyValidator(fn func(string) string) {
	d.keyValidator = fn
}

func (d *EnvDialog) Show()            { d.visible = true }
func (d *EnvDialog) Hide()            { d.visible = false }
func (d *EnvDialog) Visible() bool    { return d.visible }
func (d *EnvDialog) SetSize(w, h int) { d.width, d.height = w, h }
func (d *EnvDialog) Cursor() *tea.Cursor {
	return nil
}

// Env returns the (possibly edited) map for read-back on close: a copy so the
// caller cannot mutate the dialog's internal state through the returned map.
// Removed pairs are simply absent (deleteFocusedPair drops them from both
// keys and values), so there is no separate "removed" set to reconcile.
func (d *EnvDialog) Env() map[string]string {
	out := make(map[string]string, len(d.values))
	for k, v := range d.values {
		out[k] = v
	}
	return out
}

// Update handles input. Like SettingsDialog, Esc always cancels. While a row
// is focused, only Up/Down/Ctrl+D/Backspace are structural; every other
// printable rune (including j/k and space) is typed into the focused row's
// value -- there is no "leave the field" key distinct from Enter here, since
// (unlike Settings) this dialog has only one section to route around.
func (d *EnvDialog) Update(msg tea.Msg) (*EnvDialog, tea.Cmd) {
	if !d.visible {
		return d, nil
	}
	if pasteMsg, ok := msg.(tea.PasteMsg); ok {
		return d.handlePaste(pasteMsg), nil
	}
	if wheel, ok := msg.(tea.MouseWheelMsg); ok {
		// Wheel scrolls the list, matching the file picker's convention. In
		// add mode the list cursor is inert (structural keys are), so the
		// wheel is too.
		if !d.adding {
			switch wheel.Button {
			case tea.MouseWheelUp:
				d.moveCursor(-1)
			case tea.MouseWheelDown:
				d.moveCursor(1)
			}
		}
		return d, nil
	}
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return d, nil
	}
	d.notice = ""

	if d.adding {
		return d.updateAddMode(keyMsg)
	}

	switch {
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("esc"))):
		d.visible = false
		return d, func() tea.Msg { return EnvDialogResult{Canceled: true, Scope: d.scope} }

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("enter"))):
		d.visible = false
		return d, func() tea.Msg { return EnvDialogResult{Scope: d.scope} }

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("down"))):
		d.moveCursor(1)
		return d, nil

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("up"))):
		d.moveCursor(-1)
		return d, nil

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("ctrl+d"))):
		d.deleteFocusedPair()
		return d, nil

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("ctrl+a"))):
		d.startAdd()
		return d, nil

	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("backspace"))):
		d.deleteFocusedRune()
		return d, nil
	}

	if keyMsg.Text != "" {
		d.appendFocusedText(keyMsg.Text)
	}
	return d, nil
}

func (d *EnvDialog) View() string {
	if !d.visible {
		return ""
	}
	return d.dialogStyle().Render(strings.Join(d.composeVisibleLines(), "\n"))
}

func (d *EnvDialog) dialogContentWidth() int {
	if d.width > 0 {
		return min(50, max(35, d.width-20))
	}
	return 40
}

func (d *EnvDialog) dialogStyle() lipgloss.Style {
	return dialogBorderStyle(d.dialogContentWidth())
}

// renderLines builds the full, unclamped line list. Every string derived
// from stored or typed env data (keys, values, add fields, the title, and
// notices/errors that embed a key name) is sanitized for display here —
// env values can carry SGR escapes or newlines that would otherwise land in
// the compositor raw. The stored map itself is never touched: Env() hands
// the caller the raw bytes.
func (d *EnvDialog) renderLines() []string {
	title := lipgloss.NewStyle().Bold(true).Foreground(ColorPrimary())
	muted := lipgloss.NewStyle().Foreground(ColorMuted())

	lines := []string{title.Render(SanitizeDisplayText(d.title, dialogMaxTitleRunes)), ""}

	if len(d.keys) == 0 && !d.adding {
		lines = append(lines, muted.Render("No editable environment variables."))
	}
	for i, k := range d.keys {
		style, prefix := muted, "  "
		if i == d.cursor {
			style = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			prefix = Icons.Cursor + " "
		}
		displayKey := SanitizeDisplayText(k, dialogMaxLineRunes)
		displayValue := SanitizeDisplayText(d.values[k], dialogMaxLineRunes)
		lines = append(lines, prefix+style.Render(displayKey+": "+displayValue))
	}

	if d.adding {
		lines = append(lines, "", muted.Render("New entry"))
		nameStyle, valueStyle := muted, muted
		namePrefix, valuePrefix := "  ", "  "
		if d.addField == 0 {
			nameStyle = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			namePrefix = Icons.Cursor + " "
		} else {
			valueStyle = lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
			valuePrefix = Icons.Cursor + " "
		}
		lines = append(lines,
			namePrefix+nameStyle.Render("name:  "+SanitizeDisplayText(d.addName, dialogMaxLineRunes)),
			valuePrefix+valueStyle.Render("value: "+SanitizeDisplayText(d.addValue, dialogMaxLineRunes)))
		if d.addError != "" {
			lines = append(lines, lipgloss.NewStyle().Foreground(ColorError()).Render("  "+SanitizeDisplayText(d.addError, dialogMaxLineRunes)))
		}
		lines = append(lines, "", muted.Render("tab switch field  enter next/commit  esc cancel"))
		return lines
	}

	if d.notice != "" {
		lines = append(lines, "", muted.Render(SanitizeDisplayText(d.notice, dialogMaxLineRunes)))
	}
	lines = append(lines, "", muted.Render("up/down move  ctrl+a add  ctrl+d remove  enter save  esc cancel"))
	return lines
}
