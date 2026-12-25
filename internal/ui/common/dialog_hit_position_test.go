package common

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// These tests find a label in the rendered output and click the cells it
// occupies on screen. They deliberately do not use dialogBounds or the
// recorded hit regions: agreeing with the same arithmetic the handler uses
// proves nothing about where the user sees the button.

// labelCells returns the screen position of label's first cell and the column
// of its last cell, for a view centered on a w x h screen as the app does.
func labelCells(t *testing.T, view, label string, w, h int) (firstX, lastX, y int) {
	t.Helper()
	viewW, viewH := viewDimensions(view)
	originX, originY := max(0, (w-viewW)/2), max(0, (h-viewH)/2)
	for row, line := range strings.Split(ansi.Strip(view), "\n") {
		before, _, found := strings.Cut(line, label)
		if !found {
			continue
		}
		firstX = originX + ansi.StringWidth(before)
		return firstX, firstX + ansi.StringWidth(label) - 1, originY + row
	}
	t.Fatalf("label %q not rendered in:\n%s", label, ansi.Strip(view))
	return 0, 0, 0
}

func leftClick(x, y int) tea.MouseClickMsg {
	return tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y}
}

func assertRowsFit(t *testing.T, view string, wantRows int) {
	t.Helper()
	if _, h := viewDimensions(view); h != wantRows {
		t.Fatalf("view is %d rows, want %d — a row wrapped:\n%s", h, wantRows, ansi.Strip(view))
	}
}

const (
	hitScreenW = 121 // odd, so centering rounds
	hitScreenH = 41
)

func longPathPicker(t *testing.T) (*FilePicker, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), strings.Repeat("deep-directory-", 4))
	for _, name := range []string{"alpha", strings.Repeat("wide name-", 9)} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	fp := NewFilePicker("id", root, true)
	fp.SetSize(hitScreenW, hitScreenH)
	fp.Show()
	pumpPicker(fp)
	return fp, root
}

func TestFilePickerClickMatchesDrawnButtons(t *testing.T) {
	for _, tc := range []struct {
		label     string
		confirmed bool
	}{{"Open", true}, {"Cancel", false}} {
		for _, edge := range []string{"first", "last"} {
			t.Run(tc.label+" "+edge, func(t *testing.T) {
				fp, root := longPathPicker(t)
				view := fp.View()
				assertRowsFit(t, view, len(fp.renderLines())+4)
				first, last, y := labelCells(t, view, tc.label, hitScreenW, hitScreenH)
				x := first
				if edge == "last" {
					x = last
				}
				_, cmd := fp.Update(leftClick(x, y))
				if cmd == nil {
					t.Fatalf("click at (%d,%d) did nothing", x, y)
				}
				result, ok := cmd().(DialogResult)
				if !ok || result.Confirmed != tc.confirmed {
					t.Fatalf("result = %+v, want Confirmed=%v", result, tc.confirmed)
				}
				if tc.confirmed && result.Value != root {
					t.Fatalf("value = %q, want %q", result.Value, root)
				}
			})
		}
	}
}

func TestFilePickerClickMatchesDrawnRow(t *testing.T) {
	for _, edge := range []string{"first", "last"} {
		t.Run(edge, func(t *testing.T) {
			fp, root := longPathPicker(t)
			first, last, y := labelCells(t, fp.View(), "alpha/", hitScreenW, hitScreenH)
			x := first
			if edge == "last" {
				x = last
			}
			fp.Update(leftClick(x, y))
			if want := filepath.Join(root, "alpha"); fp.currentPath != want {
				t.Fatalf("currentPath = %q, want %q", fp.currentPath, want)
			}
		})
	}
}

func TestFilePickerLongRowsShowEllipsis(t *testing.T) {
	fp, _ := longPathPicker(t)
	rows := 0
	for _, line := range strings.Split(ansi.Strip(fp.View()), "\n") {
		if strings.Contains(line, "...") && (strings.Contains(line, "wide name") || strings.Contains(line, string(os.PathSeparator))) {
			rows++
		}
	}
	if rows < 2 {
		t.Fatalf("want the long path and the long entry cut with an ellipsis, got:\n%s", ansi.Strip(fp.View()))
	}
}

// longValueSettings has a too-long value in every section above the rows the
// tests click, so any wrapped row would shift them.
func longValueSettings() *SettingsDialog {
	d := NewSettingsDialog(ThemeAyuDark, strings.Repeat("server", 12), "/etc/"+strings.Repeat("config/", 20), "7s")
	d.SetUIOptions(true, true, "nvim "+strings.Repeat("--flag ", 20)+"END")
	d.SetAssistants([]string{"claude", "codex"}, map[string]string{
		"claude": "claude " + strings.Repeat("--option ", 20),
		"codex":  "codex",
	})
	d.SetUpdateHint("Installed via Homebrew - update with brew upgrade amux")
	d.SetSize(hitScreenW, 80)
	d.Show()
	return d
}

func TestSettingsClickMatchesDrawnRows(t *testing.T) {
	for _, tc := range []struct {
		label string
		item  settingsItem
	}{
		{"Sync interval: 7s", settingsItemTmuxSync},
		{"Keybinding hints: on", settingsItemKeymapHints},
		{"codex: codex", settingsItemAssistants},
		{"[Close]", settingsItemClose},
	} {
		for _, edge := range []string{"first", "last"} {
			t.Run(tc.label+" "+edge, func(t *testing.T) {
				d := longValueSettings()
				view := d.View()
				assertRowsFit(t, view, len(d.composeVisibleLines())+4)
				first, last, y := labelCells(t, view, tc.label, hitScreenW, 80)
				x := first
				if edge == "last" {
					x = last
				}
				d.handleClick(leftClick(x, y))
				if d.focusedItem != tc.item {
					t.Fatalf("click on %q focused item %d, want %d", tc.label, d.focusedItem, tc.item)
				}
				if tc.item == settingsItemClose && d.Visible() {
					t.Fatal("clicking [Close] left the dialog open")
				}
			})
		}
	}
}

func TestSettingsLongValues(t *testing.T) {
	d := longValueSettings()
	view := ansi.Strip(d.View())
	// The start identifies an unfocused value; the cut is visible.
	if !strings.Contains(view, "Viewer command: nvim --flag") || strings.Contains(view, "END") {
		t.Fatalf("unfocused long value should show its start only:\n%s", view)
	}
	if n := strings.Count(view, "…"); n != 4 {
		t.Fatalf("want 4 rows cut with an ellipsis, got %d:\n%s", n, view)
	}
	// Typing appends, so the focused field keeps its tail on screen.
	d.focusedItem = settingsItemViewerCmd
	if view = ansi.Strip(d.View()); !strings.Contains(view, "Viewer command: …") || !strings.Contains(view, "END") {
		t.Fatalf("focused long value should show its tail:\n%s", view)
	}
	// The hint's instruction is at its end: it wraps rather than being cut.
	if !strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(view, "│", " ")), " "), "update with brew upgrade amux") {
		t.Fatalf("update hint lost its instruction:\n%s", view)
	}
}
