package common

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/andyrewlee/amux/internal/logging"
)

func TestDialogCursorHiddenWhenNotVisible(t *testing.T) {
	d := NewInputDialog("id", "Title", "Placeholder")
	if c := d.Cursor(); c != nil {
		t.Fatalf("expected nil cursor when dialog is hidden, got %+v", c)
	}
}

func TestDialogCursorPositionInput(t *testing.T) {
	d := NewInputDialog("id", "Title", "Placeholder")
	d.Show()
	d.input.SetValue("abc")
	d.input.SetCursor(3)

	inputCursor := d.input.Cursor()
	if inputCursor == nil {
		t.Fatalf("expected input cursor, got nil")
	}

	c := d.Cursor()
	if c == nil {
		t.Fatalf("expected dialog cursor, got nil")
	}

	titleStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(ColorPrimary()).
		MarginBottom(1)
	prefix := titleStyle.Render(d.title) + "\n\n"

	expectedX := inputCursor.X + 3
	expectedY := inputCursor.Y + lipgloss.Height(prefix) + 1

	if c.X != expectedX || c.Y != expectedY {
		t.Fatalf("unexpected cursor position: got (%d,%d), want (%d,%d)", c.X, c.Y, expectedX, expectedY)
	}
}

func TestDialogCursorPositionFilter(t *testing.T) {
	d := NewAgentPicker([]string{"claude", "codex"})
	d.Show()
	d.filterInput.SetValue("c")
	d.filterInput.SetCursor(1)

	inputCursor := d.filterInput.Cursor()
	if inputCursor == nil {
		t.Fatalf("expected filter input cursor, got nil")
	}

	c := d.Cursor()
	if c == nil {
		t.Fatalf("expected dialog cursor, got nil")
	}

	titleStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(ColorPrimary()).
		MarginBottom(1)
	prefix := titleStyle.Render(d.title) + "\n\n"
	if d.message != "" {
		prefix += d.message + "\n\n"
	}

	expectedX := inputCursor.X + 3
	expectedY := inputCursor.Y + lipgloss.Height(prefix) + 1

	if c.X != expectedX || c.Y != expectedY {
		t.Fatalf("unexpected cursor position: got (%d,%d), want (%d,%d)", c.X, c.Y, expectedX, expectedY)
	}
}

func TestDialogInputLogsDoNotIncludeRawValue(t *testing.T) {
	logPath := initDialogTestLogger(t)
	const secret = "secret-dialog-value-123"

	d := NewInputDialog("create_workspace", "Create Workspace", "Enter workspace name...")
	d.Show()
	d.input.SetValue(secret)

	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected Enter to produce a DialogResult command")
	}
	msg := cmd()
	result, ok := msg.(DialogResult)
	if !ok {
		t.Fatalf("expected DialogResult, got %T", msg)
	}
	if result.Value != secret {
		t.Fatalf("DialogResult.Value = %q, want original secret", result.Value)
	}

	content := readDialogTestLog(t, logPath)
	if strings.Contains(content, secret) {
		t.Fatalf("dialog log leaked raw value %q: %s", secret, content)
	}
	if !strings.Contains(content, "value_len=") {
		t.Fatalf("expected dialog log to keep value length metadata, got: %s", content)
	}
}

func initDialogTestLogger(t *testing.T) string {
	t.Helper()

	if err := logging.Initialize(t.TempDir(), logging.LevelDebug); err != nil {
		t.Fatalf("logging.Initialize: %v", err)
	}
	t.Cleanup(func() { _ = logging.Close() })
	return logging.GetLogPath()
}

func readDialogTestLog(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", path, err)
	}
	return string(data)
}

func TestDialogSetInputValuePrefills(t *testing.T) {
	d := NewInputDialog("rename", "Rename workspace", "Enter new name...")
	// Show() resets the input to empty, so the prefill must land after it —
	// mirroring how the rename dialog is wired (present, then prefill).
	d.Show()
	d.SetInputValue("existing-name")

	if got := d.input.Value(); got != "existing-name" {
		t.Fatalf("SetInputValue prefill = %q, want %q", got, "existing-name")
	}

	// Confirming emits the prefilled value as the DialogResult value.
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected a command from confirming the input dialog")
	}
	result, ok := cmd().(DialogResult)
	if !ok {
		t.Fatalf("expected DialogResult, got %T", cmd())
	}
	if result.Value != "existing-name" {
		t.Fatalf("DialogResult.Value = %q, want %q", result.Value, "existing-name")
	}
}

func TestDialogSetInputValueIgnoredForNonInput(t *testing.T) {
	// A no-op on confirm dialogs: it must not panic or mutate anything.
	d := NewConfirmDialog("confirm", "Title", "Message")
	d.SetInputValue("ignored")
	if got := d.input.Value(); got != "" {
		t.Fatalf("confirm dialog input value = %q, want empty", got)
	}
}
