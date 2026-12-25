package common

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// OutputDialogResult is sent when a read-only output dialog closes. Any
// dismissal (Esc or Enter) closes it; there is nothing to confirm.
type OutputDialogResult struct{}

// OutputDialog is a modal, read-only viewer for captured command output —
// the workspace run script's pane tail. Up/Down/PgUp/PgDn scroll; Esc or
// Enter closes. Callers refresh the snapshot via SetContent; `f` toggles
// follow mode, which pins the view to the bottom on every refresh (standard
// tail -f UX: any manual scroll disengages, G re-engages).
//
// Search is opt-in via SetSearchable: `/` opens a query field (literal
// case-insensitive substring over the retained snapshot only), `enter`
// accepts and jumps to the first match, `n`/`N` cycle matches. It is
// appropriate only for free-form transcript flavors (run output, script
// output) — fixed-field panels like workspace status leave it off.
type OutputDialog struct {
	visible bool
	width   int
	height  int

	title     string
	lines     []string
	rows      []outputRow // lines wrapped to the box; what paging counts
	offset    int         // first visible row
	viewCap   int         // rows per page, derived from the screen height
	following bool        // pin offset to bottom on SetContent until a manual scroll
	// attachHint advertises the app-level `a` (attach live session) binding;
	// only the live-run flavor sets it — the dialog itself never handles `a`.
	attachHint bool
	// Search state. While editing, the dialog consumes ALL input (keys and
	// paste) into the query field — nothing reaches the terminal or the
	// app-level `a` intercept. The app reads Editing() to gate those.
	// search (search_model.go) is the control state — editing, accepted,
	// one-shot wrap marker, no-match, cleared; query/matches/matchIdx are
	// its extended state, kept here alongside. Follow mode is orthogonal
	// to search and stays a bool.
	searchable bool
	query      string
	matches    []outputDialogMatch
	matchIdx   int // selected match; -1 when query empty, no matches, or evicted
	search     SearchCtl
}

// outputRow is one display row: a whole content line, or one segment of a line
// too long for the box. startRune is the segment's position in its line, which
// maps rows to search spans and keeps the reader's place across a resize.
type outputRow struct {
	line, startRune int
	text            string
}

// outputDialogDefaultPage is the page size before SetSize reports a screen.
const outputDialogDefaultPage = 10

// outputDialogMatch and the search machinery (updateQueryEdit, jumpMatch,
// recomputeMatches, repairMatchSelection, …) live in output_dialog_search.go.

// NewOutputDialog builds a viewer for content titled title. A nil/empty
// content renders a muted placeholder rather than a blank box. Content is
// untrusted (script output, repo-derived fields): lines are sanitized at
// ingestion so a stored line is always a rendered-safe line.
func NewOutputDialog(title, content string) *OutputDialog {
	d := &OutputDialog{title: title, lines: sanitizeOutputLines(content), viewCap: outputDialogDefaultPage}
	d.layoutRows()
	return d
}

// sanitizeOutputLines splits content into lines and sanitizes each — the
// '\n' separators are the caller's own, but escapes/control bytes inside a
// line are stripped so subprocess output can't inject sequences or fabricate
// rows into the dialog. Tabs expand, so indentation and columns survive, and a
// line over the cap ends in a visible ellipsis.
func sanitizeOutputLines(content string) []string {
	if content == "" {
		return nil
	}
	raw := strings.Split(strings.TrimRight(content, "\n"), "\n")
	for i, line := range raw {
		clean := SanitizeExpandTabs(line, outputDialogMaxLineRunes+1)
		if utf8.RuneCountInString(clean) > outputDialogMaxLineRunes {
			clean = string([]rune(clean)[:outputDialogMaxLineRunes]) + "…"
		}
		raw[i] = clean
	}
	return raw
}

func (d *OutputDialog) Show()         { d.visible = true }
func (d *OutputDialog) Hide()         { d.visible = false }
func (d *OutputDialog) Visible() bool { return d.visible }
func (d *OutputDialog) Cursor() *tea.Cursor {
	return nil
}

// SetSize records the screen size, re-wraps the content to the new width, and
// keeps the same text at the top of the page (or the bottom pinned while
// following).
func (d *OutputDialog) SetSize(w, h int) {
	topLine, topRune := 0, 0
	if d.offset >= 0 && d.offset < len(d.rows) {
		topLine, topRune = d.rows[d.offset].line, d.rows[d.offset].startRune
	}
	oldWidth := d.boxWidth()
	d.width = w
	d.height = h
	if d.boxWidth() != oldWidth {
		d.layoutRows()
		d.offset = d.rowAt(topLine, topRune)
	}
	d.updatePage()
	if d.following {
		d.offset = len(d.rows)
	}
	d.clampOffset()
}

// boxWidth is the whole dialog's width, border and padding included.
func (d *OutputDialog) boxWidth() int {
	if d.width <= 0 {
		return 60
	}
	return min(90, max(50, d.width-16))
}

func (d *OutputDialog) textWidth() int { return dialogInnerWidth(d.boxWidth()) }

// layoutRows wraps lines to the text width. Paging, follow and search
// scrolling all count these rows: counting lines would let one long line push
// the footer off the screen.
func (d *OutputDialog) layoutRows() {
	width := d.textWidth()
	d.rows = d.rows[:0]
	for i, line := range d.lines {
		if ansi.StringWidth(line) <= width {
			d.rows = append(d.rows, outputRow{line: i, text: line})
			continue
		}
		start := 0
		for _, seg := range strings.Split(ansi.Hardwrap(line, width, true), "\n") {
			d.rows = append(d.rows, outputRow{line: i, startRune: start, text: seg})
			start += utf8.RuneCountInString(seg)
		}
	}
}

// rowAt returns the row showing the given rune of the given line.
func (d *OutputDialog) rowAt(line, runeIdx int) int {
	next := sort.Search(len(d.rows), func(i int) bool {
		r := d.rows[i]
		return r.line > line || (r.line == line && r.startRune > runeIdx)
	})
	return max(0, next-1)
}

// updatePage sizes the page to what the screen leaves after the frame, the
// title, its blank row, the blank row above the footer, and the footer itself.
func (d *OutputDialog) updatePage() {
	if d.height <= 0 {
		d.viewCap = outputDialogDefaultPage
		return
	}
	_, frameY := dialogBorderStyle(d.boxWidth()).GetFrameSize()
	d.viewCap = max(1, min(30, d.height-frameY-3-d.footerReserve()))
}

// footerReserve is the row count of the tallest footer this dialog can show at
// its width. Reserving it up front keeps the page size, and so the pinned
// bottom, steady when the footer changes with search or follow state.
func (d *OutputDialog) footerReserve() int {
	browse := outputFollowingBadge + d.browseHints(true)
	search := outputFollowingBadge + "match 99999/99999 (wrapped)" + d.searchHints()
	return max(wrappedLineHeight([]string{browse}, d.textWidth()),
		wrappedLineHeight([]string{search}, d.textWidth()))
}

// SetContent replaces the viewed text (e.g. a refreshed capture) and clamps
// the scroll offset to the new row count — pinned to the bottom while
// following, clamped in place otherwise so a scrolled reader's position is
// preserved. An active query is re-run against the new snapshot; the
// selection repairs to the nearest surviving match.
func (d *OutputDialog) SetContent(content string) {
	d.lines = sanitizeOutputLines(content)
	d.layoutRows()
	if d.following {
		d.offset = len(d.rows)
	}
	d.clampOffset()
	if d.query != "" {
		d.recomputeMatches()
	}
}

// Following reports whether follow mode is on (SetContent pins to bottom).
func (d *OutputDialog) Following() bool { return d.following }

// SetAttachHint advertises the caller's `a` attach binding in the footer.
// The dialog does not handle `a` itself — the owning overlay slot does.
func (d *OutputDialog) SetAttachHint(on bool) {
	d.attachHint = on
	d.updatePage()
}

// SetSearchable enables the `/` query field and `n`/`N` match cycling.
// Enable only for free-form transcript flavors; fixed panels stay default.
func (d *OutputDialog) SetSearchable(on bool) {
	d.searchable = on
	d.updatePage()
}

// Editing reports whether the dialog is in query-edit mode — consuming all
// input including paste. The owning overlay uses it to gate app-level key
// intercepts (`a` attach) and paste fall-through.
func (d *OutputDialog) Editing() bool { return d.search.Editing() }

// Text returns the full retained snapshot — what `y` copy-out places on the
// clipboard. The dialog itself never copies; the owning overlay slot wires
// the key so it can toast the outcome.
func (d *OutputDialog) Text() string { return strings.Join(d.lines, "\n") }

func (d *OutputDialog) Update(msg tea.Msg) (*OutputDialog, tea.Cmd) {
	if !d.visible {
		return d, nil
	}
	// Query-edit mode consumes all input and never emits a close result.
	if d.search.Editing() {
		return d.updateQueryEdit(msg)
	}
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return d, nil
	}
	switch {
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("esc", "enter"))):
		d.visible = false
		return d, func() tea.Msg { return OutputDialogResult{} }
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("/"))) && d.searchable:
		d.search.Apply(SearchOpenField)
		return d, nil
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("n"))):
		d.jumpMatch(1)
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("N"))):
		d.jumpMatch(-1)
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("f"))):
		d.following = !d.following
		d.search.Apply(SearchScroll)
		if d.following {
			d.offset = len(d.rows)
		}
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("up", "k"))):
		d.following = false
		d.search.Apply(SearchScroll)
		d.offset--
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("down", "j"))):
		d.following = false
		d.search.Apply(SearchScroll)
		d.offset++
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("pgup"))):
		d.following = false
		d.search.Apply(SearchScroll)
		d.offset -= d.viewCap
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("pgdown"))):
		d.following = false
		d.search.Apply(SearchScroll)
		d.offset += d.viewCap
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("g"))):
		d.following = false
		d.search.Apply(SearchScroll)
		d.offset = 0
	case key.Matches(keyMsg, key.NewBinding(key.WithKeys("G"))):
		// Jump-to-bottom doubles as follow-resume (tail -f convention).
		d.following = true
		d.search.Apply(SearchScroll)
		d.offset = len(d.rows)
	}
	d.clampOffset()
	return d, nil
}

// TrimLastWord drops a trailing run of spaces then the preceding word —
// ctrl+w behavior in a query field.
func TrimLastWord(s string) string {
	rs := []rune(s)
	i := len(rs)
	for i > 0 && unicode.IsSpace(rs[i-1]) {
		i--
	}
	for i > 0 && !unicode.IsSpace(rs[i-1]) {
		i--
	}
	return string(rs[:i])
}

func (d *OutputDialog) clampOffset() {
	maxOff := len(d.rows) - d.viewCap
	if maxOff < 0 {
		maxOff = 0
	}
	if d.offset > maxOff {
		d.offset = maxOff
	}
	if d.offset < 0 {
		d.offset = 0
	}
}

func (d *OutputDialog) View() string {
	if !d.visible {
		return ""
	}
	style := dialogBorderStyle(d.boxWidth())
	lines := d.renderLines(d.textWidth())
	// On a screen too short for the chrome plus one row, lose the footer
	// rather than draw past the bottom edge.
	if _, frameY := style.GetFrameSize(); d.height > 0 {
		lines = lines[:min(len(lines), max(1, d.height-frameY))]
	}
	return style.Render(strings.Join(lines, "\n"))
}

// renderLines returns the dialog's rows, each at most w cells, so the frame
// style never wraps one and the row count is the rendered height.
func (d *OutputDialog) renderLines(w int) []string {
	title := lipgloss.NewStyle().Bold(true).Foreground(ColorPrimary())
	muted := lipgloss.NewStyle().Foreground(ColorMuted())

	titleText := ansi.Truncate(SanitizeDisplayText(d.title, dialogMaxTitleRunes), w, "…")
	lines := []string{title.Render(titleText), ""}
	if len(d.lines) == 0 {
		lines = append(lines, muted.Render("(no output)"))
	} else {
		match := outputDialogMatch{line: -1}
		if d.matchIdx >= 0 && d.matchIdx < len(d.matches) {
			match = d.matches[d.matchIdx]
		}
		for _, row := range d.rows[d.offset:min(d.offset+d.viewCap, len(d.rows))] {
			lines = append(lines, highlightedRow(row, match))
		}
	}
	footer := lipgloss.Wrap(d.renderFooter(w, d.viewCap, muted), w, "")
	return append(append(lines, ""), strings.Split(footer, "\n")...)
}

// outputFollowingBadge leads the footer while follow mode is on.
const outputFollowingBadge = "[following] "

func (d *OutputDialog) attachHintText() string {
	if d.attachHint {
		return "a attach  "
	}
	return ""
}

// browseHints is the footer with no query; paged adds the page keys that only
// matter when the content overflows.
func (d *OutputDialog) browseHints(paged bool) string {
	hints := "up/down scroll  "
	if d.searchable {
		hints = "/ search  " + hints
	}
	if paged {
		hints += "pgup/pgdn page  G bottom  "
	}
	return hints + d.attachHintText() + "y copy  f follow  esc close"
}

// searchHints follows the match status while a query is accepted.
func (d *OutputDialog) searchHints() string {
	return "  n/N next/prev  " + d.attachHintText() + "y copy  f follow  esc close"
}

// renderFooter builds the footer for the dialog's current mode. While
// editing it echoes the query (`/query█`) with the accept/done hints; in
// browse mode an accepted query shows `match k/N` (or `0 matches`) plus a
// `(wrapped)` marker on the jump that wrapped; otherwise the standard
// scroll/follow/close hints show.
func (d *OutputDialog) renderFooter(w, capLines int, muted lipgloss.Style) string {
	accent := lipgloss.NewStyle().Foreground(ColorPrimary()).Bold(true)
	switch {
	case d.search.Editing():
		hint := "  esc done · enter accept"
		echo := "/" + d.query + "█"
		// The echo is truncated by display CELLS (leading …, tail kept —
		// the newest chars matter): a rune-count slice against a cell
		// budget can start at a negative index on wide queries.
		if hintW := lipgloss.Width(hint); hintW > w {
			// The full hint cannot fit either: reserve one cell for the
			// cursor when there is any room, and shorten the hint into
			// what remains.
			switch {
			case w >= 2:
				echo = "█"
				hint = TruncateRightCells(hint, w-1, "…", 0)
			case w == 1:
				echo = "█"
				hint = ""
			default:
				echo, hint = "", ""
			}
		} else {
			switch budget := w - hintW - 2; {
			case budget >= 2:
				echo = TruncateLeftCells(echo, budget, "…", 0)
			case budget == 1:
				echo = "█"
			default:
				echo = ""
			}
		}
		return accent.Render(echo) + muted.Render(hint)
	case d.query != "":
		status := "0 matches"
		switch {
		case len(d.matches) > 0 && d.matchIdx < 0:
			// A refresh evicted the selected match and no survivor sat
			// at-or-after it — the selection is cleared but recoverable
			// (n re-selects the first match). Report the honest count;
			// "match 0/N" would claim a position that does not exist.
			status = fmt.Sprintf("%d matches", len(d.matches))
		case len(d.matches) > 0:
			status = fmt.Sprintf("match %d/%d", d.matchIdx+1, len(d.matches))
			if d.search.WrapMarked() {
				status += " (wrapped)"
			}
		}
		prefix := ""
		if d.following {
			prefix = accent.Render(outputFollowingBadge)
		}
		return prefix + accent.Render(status) + muted.Render(d.searchHints())
	}
	footer := d.browseHints(len(d.rows) > capLines)
	if d.following {
		return accent.Render(outputFollowingBadge) + muted.Render(footer)
	}
	return muted.Render(footer)
}
