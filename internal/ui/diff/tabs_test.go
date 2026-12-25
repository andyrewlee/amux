package diff

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/ui/common"
)

func tabbedModel(wrap bool, width int, lines ...git.DiffLine) *Model {
	m := newSizedModel()
	m.width = width
	m.height = 20
	m.focused = true
	m.wrap = wrap
	m.diff = &git.DiffResult{Lines: lines}
	return m
}

// highlighted returns the text renderRowMatch puts in reverse video for the
// selected match, joined across wrapped rows, and requires each row to render
// the same characters with and without the highlight.
func highlighted(t *testing.T, m *Model) string {
	t.Helper()
	var b strings.Builder
	sel := m.matches[m.matchIdx]
	for _, row := range m.rows().rows {
		if plain, hl := ansi.Strip(row.text), ansi.Strip(m.renderRowMatch(row, sel)); plain != hl {
			t.Fatalf("highlight changed the row text: %q vs %q", plain, hl)
		}
		if lo, hi := rowHighlight(row, sel); lo >= 0 {
			b.WriteString(string([]rune(row.raw)[lo:hi]))
		}
	}
	return b.String()
}

func TestTabIndentedLinesRenderIndented(t *testing.T) {
	m := tabbedModel(
		false, 80,
		git.DiffLine{Kind: git.DiffLineHeader, Content: "@@ -1 +1 @@\tfn"},
		git.DiffLine{Kind: git.DiffLineAdd, Content: "+\tif x {"},
		git.DiffLine{Kind: git.DiffLineDelete, Content: "-\t\treturn"},
		git.DiffLine{Kind: git.DiffLineContext, Content: " ab\tc\t\x1b[31md"},
		git.DiffLine{Kind: git.DiffLineAdd, Content: "+日本\tx"},
	)
	// Stops count from the column after the marker, in display cells.
	want := []string{
		"@@ -1 +1 @@" + strings.Repeat(" ", 5) + "fn",
		"+" + strings.Repeat(" ", 8) + "if x {",
		"-" + strings.Repeat(" ", 16) + "return",
		" ab" + strings.Repeat(" ", 6) + "c" + strings.Repeat(" ", 7) + "d",
		"+日本" + strings.Repeat(" ", 4) + "x",
	}
	for i, row := range m.rows().rows {
		if row.raw != want[i] {
			t.Errorf("row %d = %q, want %q", i, row.raw, want[i])
		}
		if !strings.Contains(ansi.Strip(row.text), want[i]) {
			t.Errorf("row %d renders %q, want it to contain %q", i, ansi.Strip(row.text), want[i])
		}
	}
}

func TestSearchHighlightCoversMatchAfterTabs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wrap    bool
		width   int
		content string
	}{
		{"unwrapped", false, 80, "+\t\tcall(needle)"},
		{"control bytes before the match", false, 80, "+\ta\r\u202eb\tneedle"},
		{"wrapped", true, 30, "+\t\t\t\tcall(needle)"},
		{"match split across rows", true, 24, "+\t\taaneedle"},
		{"spaces at the wrap point", true, 14, "+aaaaaaaaa      needle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tabbedModel(tc.wrap, tc.width, git.DiffLine{Kind: git.DiffLineAdd, Content: tc.content})
			typeQuery(m, "needle")
			if len(m.matches) != 1 {
				t.Fatalf("matches = %v, want one", m.matches)
			}
			if got := highlighted(t, m); got != "needle" {
				t.Fatalf("highlight covers %q, want %q", got, "needle")
			}
		})
	}
}

// Rendering and search must read one text; a second sanitizer would let the
// two coordinate spaces drift apart again.
func TestRowsAndSearchShareContent(t *testing.T) {
	m := tabbedModel(true, 20, git.DiffLine{Kind: git.DiffLineAdd, Content: "+\tone\ttwo  three\tfour five six"})
	var b strings.Builder
	for _, row := range m.rows().rows {
		b.WriteString(row.raw)
	}
	if got, want := b.String(), m.strippedContent()[0]; got != want {
		t.Fatalf("rows join to %q, search reads %q", got, want)
	}
	if want := common.SanitizeExpandTabs("\tone\ttwo", 100); !strings.HasPrefix(b.String(), "+"+want) {
		t.Fatalf("rows = %q, want prefix %q", b.String(), "+"+want)
	}
}
