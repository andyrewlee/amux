package common

import (
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Search machinery for OutputDialog — the `/` query field's edit loop,
// match bookkeeping, and selection repair/highlight. The dialog struct and
// rendering live in output_dialog.go.

// outputDialogMatch is one literal-substring hit as a rune span inside a
// sanitized line — rune offsets, not bytes, so the highlight renderer can
// slice the displayed runes directly.
type outputDialogMatch struct {
	line               int
	startRune, endRune int
}

// outputDialogMaxLineRunes bounds a single content line. Lines wrap, so this is
// how much of a runaway line stays readable (and copyable) before the ellipsis.
const outputDialogMaxLineRunes = 4096

// updateQueryEdit is the query-field input loop: every key edits the query
// (recomputing matches live — the selection never jumps until accept), and
// nothing in this mode can close the dialog. esc leaves edit mode only
// (query retained); enter accepts. A pasted newline acts as enter — paste
// followed by accept is one gesture.
func (d *OutputDialog) updateQueryEdit(msg tea.Msg) (*OutputDialog, tea.Cmd) {
	if pm, ok := msg.(tea.PasteMsg); ok {
		if strings.ContainsAny(pm.Content, "\r\n") {
			d.query += PasteFirstLine(pm.Content)
			d.recomputeMatches()
			d.acceptSearch()
			return d, nil
		}
		d.query += keepRunes(pm.Content, isPrintableFieldRune)
		d.recomputeMatches()
		return d, nil
	}
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return d, nil
	}
	switch {
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("esc"))):
		d.search.Apply(d.search.LeaveEvent(d.query, len(d.matches), d.matchIdx))
		return d, nil
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("enter"))):
		d.acceptSearch()
		return d, nil
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("backspace"))):
		d.query = TrimLastRune(d.query)
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("ctrl+u"))):
		d.query = ""
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("ctrl+w"))):
		d.query = TrimLastWord(d.query)
	default:
		if keyMsg.Text != "" {
			d.query += keepRunes(keyMsg.Text, isPrintableFieldRune)
		} else {
			return d, nil
		}
	}
	d.recomputeMatches()
	return d, nil
}

// acceptSearch leaves edit mode: an empty query clears search state
// entirely; with matches it selects the first and centers it (a manual
// scroll, so follow disengages); with none it keeps the query so `0
// matches` shows in the footer and n/N stay inert. The close events step
// the shared search machine (search_model.go).
func (d *OutputDialog) acceptSearch() {
	switch {
	case d.query == "":
		d.matches = nil
		d.matchIdx = -1
		d.search.Apply(SearchCloseIdle)
	case len(d.matches) == 0:
		d.matchIdx = -1
		d.search.Apply(SearchCloseNoMatch)
	default:
		d.matchIdx = 0
		d.following = false
		d.search.Apply(SearchCloseMatched)
		d.centerOnMatch()
	}
}

// jumpMatch advances the match selection by dir, wrapping at the ends and
// marking the jump so the footer can show (wrapped) for it. When a refresh
// cleared the selection (repairMatchSelection drops to -1 once no match
// sits at-or-after the old line) but matches still exist, n re-selects the
// first match and N the last — the cleared state is recoverable, not dead.
func (d *OutputDialog) jumpMatch(dir int) {
	if len(d.matches) == 0 {
		return
	}
	next := d.matchIdx + dir
	switch {
	case d.matchIdx < 0:
		// Cleared (refresh evicted the selection): n re-selects the first
		// match and N the last — the cleared state is recoverable, not
		// dead. Recovery never arms the wrap marker.
		if dir > 0 {
			next = 0
		} else {
			next = len(d.matches) - 1
		}
		d.matchIdx = next
		d.following = false
		d.search.Apply(SearchJumpRecover)
		d.centerOnMatch()
		return
	case next >= len(d.matches):
		next = 0
		d.search.Apply(SearchJumpWrap)
	case next < 0:
		next = len(d.matches) - 1
		d.search.Apply(SearchJumpWrap)
	default:
		d.search.Apply(SearchJumpStay)
	}
	d.matchIdx = next
	d.following = false
	d.centerOnMatch()
}

func (d *OutputDialog) centerOnMatch() {
	if d.matchIdx < 0 || d.matchIdx >= len(d.matches) {
		return
	}
	m := d.matches[d.matchIdx]
	d.offset = d.rowAt(m.line, m.startRune) - d.viewCap/2
	d.clampOffset()
}

// recomputeMatches scans the current sanitized snapshot for the query —
// literal, case-insensitive substring over d.lines only (dropped history is
// never searchable). Case folding is strings.ToLower per rune on both
// sides; NewLiteralSearch maps folded match offsets back to rune spans on
// the original line so the highlight slices render runes directly.
func (d *OutputDialog) recomputeMatches() {
	prev := outputDialogMatch{line: -1}
	if d.matchIdx >= 0 && d.matchIdx < len(d.matches) {
		prev = d.matches[d.matchIdx]
	}
	d.matches = d.matches[:0]
	if d.query == "" {
		d.matchIdx = -1
		return
	}
	search := NewLiteralSearch(d.query)
	for li, line := range d.lines {
		for _, span := range search.RuneSpans(line) {
			d.matches = append(d.matches, outputDialogMatch{line: li, startRune: span.Start, endRune: span.End})
		}
	}
	d.repairMatchSelection(prev)
	d.search.Apply(d.search.RefreshEvent(len(d.matches), d.matchIdx >= 0))
}

// repairMatchSelection keeps the selection on the same occurrence after a
// recompute when possible, else on the same line, else the first match
// at-or-after it (nearest surviving match), else -1. The occurrence matters on
// wrapped lines: falling back to the line's first hit on every live refresh
// would undo each n press.
func (d *OutputDialog) repairMatchSelection(prev outputDialogMatch) {
	if len(d.matches) == 0 {
		d.matchIdx = -1
		return
	}
	if prev.line < 0 {
		d.matchIdx = 0
		return
	}
	for i, m := range d.matches {
		if m.line == prev.line && m.startRune == prev.startRune {
			d.matchIdx = i
			return
		}
	}
	for i, m := range d.matches {
		if m.line == prev.line {
			d.matchIdx = i
			return
		}
	}
	for i, m := range d.matches {
		if m.line > prev.line {
			d.matchIdx = i
			return
		}
	}
	d.matchIdx = -1
}

// highlightedRow renders the part of the selected match that falls on row — a
// match can straddle a wrap point, so each row inverts only its own share.
func highlightedRow(row outputRow, m outputDialogMatch) string {
	if row.line != m.line {
		return row.text
	}
	return highlightedLine(row.text, outputDialogMatch{
		startRune: max(0, m.startRune-row.startRune),
		endRune:   min(utf8.RuneCountInString(row.text), m.endRune-row.startRune),
	})
}

// highlightedLine renders line with the selected match's rune span in
// reverse video. Only the selected match is highlighted — full-buffer
// multi-match highlighting is intentionally deferred (scope).
func highlightedLine(line string, m outputDialogMatch) string {
	rs := []rune(line)
	if m.startRune < 0 || m.endRune > len(rs) || m.startRune >= m.endRune {
		return line
	}
	hl := lipgloss.NewStyle().Reverse(true)
	return string(rs[:m.startRune]) + hl.Render(string(rs[m.startRune:m.endRune])) + string(rs[m.endRune:])
}
