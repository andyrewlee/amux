package common

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func pressRune(d *OutputDialog, r rune) {
	d.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
}

func longLineDialog(w, h int) *OutputDialog {
	var b strings.Builder
	for i := range 20 {
		fmt.Fprintf(&b, "%02d:%s:end%02d\n", i, strings.Repeat("x", 292), i)
	}
	d := NewOutputDialog("Run output — "+strings.Repeat("ws", 60), b.String())
	d.SetSearchable(true)
	d.SetAttachHint(true)
	d.SetSize(w, h)
	d.Show()
	return d
}

// flatView is the text inside the frame with rows joined, so a line wrapped
// over several rows can be searched for whole.
func flatView(d *OutputDialog) string {
	var b strings.Builder
	for _, line := range strings.Split(ansi.Strip(d.View()), "\n") {
		b.WriteString(strings.TrimSpace(strings.Trim(line, "│")))
	}
	return b.String()
}

func assertFits(t *testing.T, d *OutputDialog, h int, state string) {
	t.Helper()
	view := d.View()
	if got := lipgloss.Height(view); got > h {
		t.Fatalf("%s: view is %d rows on a %d-row screen:\n%s", state, got, h, ansi.Strip(view))
	}
	if !strings.Contains(ansi.Strip(view), "╰") {
		t.Fatalf("%s: bottom border missing", state)
	}
}

func TestOutputDialogNeverTallerThanScreen(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {80, 24}, {60, 14}, {60, 10}, {50, 7}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
			d := longLineDialog(w, h)
			assertFits(t, d, h, "open")
			if h >= 24 && !strings.Contains(flatView(d), "close") {
				t.Fatalf("footer missing:\n%s", ansi.Strip(d.View()))
			}
			pressRune(d, 'f')
			assertFits(t, d, h, "following")
			pressRune(d, '/')
			typeQuery(d, "end")
			assertFits(t, d, h, "editing")
			d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			assertFits(t, d, h, "accepted")
			pressRune(d, 'N') // wraps to the last match: the longest status
			assertFits(t, d, h, "wrapped jump")
			pressRune(d, 'f')
			assertFits(t, d, h, "following with query")
		})
	}
}

// Every character of a long line is reachable, and paging moves by whole pages
// of rows without skipping any.
func TestOutputDialogPagesThroughWrappedLines(t *testing.T) {
	d := longLineDialog(80, 24)
	var seen strings.Builder
	next := 0
	for range 200 {
		for i := d.offset; i < d.offset+d.viewCap && i < len(d.rows); i++ {
			if i >= next {
				if i != next {
					t.Fatalf("paging skipped row %d", next)
				}
				seen.WriteString(d.rows[i].text)
				next++
			}
		}
		before := d.offset
		d.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
		if d.offset == before {
			break
		}
	}
	if want := strings.Join(d.lines, ""); seen.String() != want {
		t.Fatalf("paged text differs from the content: %d vs %d bytes", seen.Len(), len(want))
	}
	if !strings.Contains(flatView(d), "end19") {
		t.Fatalf("last page does not show the end of the last line:\n%s", ansi.Strip(d.View()))
	}
}

func TestOutputDialogFollowPinsWrappedTail(t *testing.T) {
	d := longLineDialog(80, 24)
	pressRune(d, 'f')
	d.SetContent(d.Text() + "\n" + strings.Repeat("y", 300) + "NEWTAIL\n")
	if !strings.Contains(flatView(d), "NEWTAIL") {
		t.Fatalf("follow lost the tail of a wrapped line:\n%s", ansi.Strip(d.View()))
	}
	// A resize re-wraps; the bottom must stay pinned.
	d.SetSize(120, 20)
	if !strings.Contains(flatView(d), "NEWTAIL") {
		t.Fatalf("resize unpinned the tail:\n%s", ansi.Strip(d.View()))
	}
}

func TestOutputDialogResizeKeepsReadingPosition(t *testing.T) {
	d := longLineDialog(80, 24)
	d.offset = d.rowAt(7, 150)
	top := d.rows[d.offset]
	d.SetSize(120, 24)
	got := d.rows[d.offset]
	if got.line != top.line || got.startRune > top.startRune || got.startRune+len(got.text) <= top.startRune {
		t.Fatalf("top row after resize = line %d rune %d, want the row holding line %d rune %d",
			got.line, got.startRune, top.line, top.startRune)
	}
}

// reversed returns the reverse-video text in the view, joined across rows.
func reversed(view string) string {
	var b strings.Builder
	for _, part := range strings.Split(view, "\x1b[7m")[1:] {
		text, _, _ := strings.Cut(part, "\x1b[")
		b.WriteString(text)
	}
	return b.String()
}

func TestOutputDialogSearchInWrappedLine(t *testing.T) {
	d := NewOutputDialog("out", "")
	d.SetSearchable(true)
	d.SetSize(80, 24)
	d.Show()
	width := d.textWidth()
	// The first hit straddles the first wrap point; the second sits many rows
	// below it, on the same line.
	line := strings.Repeat("a", width-3) + "needle" + strings.Repeat("b", width*30) + "needle"
	d.SetContent(line + "\ntail\n")
	pressRune(d, '/')
	typeQuery(d, "needle")
	d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := reversed(d.View()); got != "needle" {
		t.Fatalf("highlight across the wrap = %q, want %q", got, "needle")
	}
	pressRune(d, 'n')
	if got := reversed(d.View()); got != "needle" || d.offset == 0 {
		t.Fatalf("second hit not on screen: highlight %q, offset %d", got, d.offset)
	}
	// A live refresh must not throw the selection back to the line's first hit.
	d.SetContent(line + "\ntail\nmore\n")
	if d.matchIdx != 1 {
		t.Fatalf("refresh moved the selection to match %d", d.matchIdx)
	}
}

func TestOutputDialogExpandsTabsAndMarksCutLines(t *testing.T) {
	d := NewOutputDialog("out", "a\tb\n\tindented\n"+strings.Repeat("z", outputDialogMaxLineRunes+1))
	if d.lines[0] != "a       b" || d.lines[1] != "        indented" {
		t.Fatalf("tabs not expanded: %q, %q", d.lines[0], d.lines[1])
	}
	if got := d.lines[2]; !strings.HasSuffix(got, "z…") || len([]rune(got)) != outputDialogMaxLineRunes+1 {
		t.Fatalf("over-long line not visibly cut: %d runes, ends %q", len([]rune(got)), got[len(got)-6:])
	}
}

// Wide runes cannot split across a wrap point, so rows may be a cell short;
// they must still never exceed the box or drop a rune.
func TestOutputDialogWrapsWideRunes(t *testing.T) {
	content := strings.Repeat("a日本👩‍👧", 60)
	d := NewOutputDialog("out", content)
	d.SetSize(80, 24)
	d.Show()
	var b strings.Builder
	for _, row := range d.rows {
		if w := ansi.StringWidth(row.text); w > d.textWidth() {
			t.Fatalf("row is %d cells, box holds %d", w, d.textWidth())
		}
		b.WriteString(row.text)
	}
	if b.String() != content {
		t.Fatal("wrapping changed the text")
	}
	assertFits(t, d, 24, "wide")
	if got := lipgloss.Height(d.View()); got != len(d.renderLines(d.textWidth()))+4 {
		t.Fatalf("frame re-wrapped a row: height %d", got)
	}
}
