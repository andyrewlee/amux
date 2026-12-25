package common

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// SanitizeDisplayText returns s safe to render into a frame when a repository
// or filesystem entry can influence it: well-formed ANSI escape sequences are
// removed whole (ansi.Strip — so OSC hyperlink targets don't survive as
// literal text), then any remaining unsafe display bytes/runes — C0 controls,
// DEL, C1 controls (0x80–0x9f), and Unicode bidi/format controls that can
// reorder or conceal rendered text (Trojan-Source class) — are dropped,
// capped at maxRunes runes. The result is single-line — callers composing
// multi-line text should sanitize each piece before joining. Logs and PTY
// output stay raw by design.
func SanitizeDisplayText(s string, maxRunes int) string {
	if s == "" || maxRunes <= 0 {
		return ""
	}
	s = ansi.Strip(s)
	var b strings.Builder
	written := 0
	for len(s) > 0 && written < maxRunes {
		r, size := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && size == 1 {
			raw := s[0]
			s = s[1:]
			if isTerminalControlByte(raw) {
				continue
			}
		} else {
			s = s[size:]
		}
		if isUnsafeDisplayRune(r) {
			continue
		}
		if b.Len() == 0 {
			b.Grow(len(s))
		}
		b.WriteRune(r)
		written++
	}
	return b.String()
}

// RevealInvisible returns s safe to render with nothing removed: a newline shows
// as "⏎", a tab as a space, and every other rune that does not print as its code
// point. It is for text the user is asked to approve, where SanitizeDisplayText
// would hide what runs. A shell ends a command at a newline, and reads a
// terminal escape sequence as ordinary characters, separators included.
func RevealInvisible(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, "<0x%02X>", s[0])
		case r == '\n':
			b.WriteString("⏎")
		case r == '\t':
			b.WriteByte(' ')
		case !unicode.IsPrint(r):
			fmt.Fprintf(&b, "<%U>", r)
		default:
			b.WriteRune(r)
		}
		s = s[size:]
	}
	return b.String()
}

// displayTabStop is the terminal's default tab interval.
const displayTabStop = 8

// SanitizeExpandTabs is SanitizeDisplayText for text whose indentation carries
// meaning (diff content, command output): each tab becomes spaces up to the
// next 8-column stop, counted from the start of s in display cells. Labels use
// SanitizeDisplayText, where a tab is only noise.
func SanitizeExpandTabs(s string, maxRunes int) string {
	if !strings.Contains(s, "\t") {
		return SanitizeDisplayText(s, maxRunes)
	}
	// Strip escapes before splitting: a tab inside an OSC payload belongs to
	// the sequence, and splitting there would leak the payload as text.
	var b strings.Builder
	column, written := 0, 0
	for i, piece := range strings.Split(ansi.Strip(s), "\t") {
		if i > 0 {
			pad := max(0, min(displayTabStop-column%displayTabStop, maxRunes-written))
			b.WriteString(strings.Repeat(" ", pad))
			column += pad
			written += pad
		}
		if written >= maxRunes {
			break
		}
		piece = SanitizeDisplayText(piece, maxRunes-written)
		b.WriteString(piece)
		column += ansi.StringWidth(piece)
		written += utf8.RuneCountInString(piece)
	}
	return b.String()
}

// sanitizeDisplayLines is the multi-line sibling of SanitizeDisplayText: it
// splits on '\n', sanitizes each line, and rejoins — the line structure the
// caller intends is preserved, but no line can carry escapes, control bytes,
// or a fabricated newline of its own.
func sanitizeDisplayLines(s string, maxRunesPerLine int) string {
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "\n")
	for i, p := range parts {
		parts[i] = SanitizeDisplayText(p, maxRunesPerLine)
	}
	return strings.Join(parts, "\n")
}

func isTerminalControlByte(b byte) bool {
	return b <= 0x1f || b == 0x7f || (b >= 0x80 && b <= 0x9f)
}

// isUnsafeDisplayRune reports whether r must be stripped from text rendered
// into a frame: C0 controls, DEL, C1 controls, plus the Unicode bidi/format
// controls that let attacker text render differently from its real bytes —
// embedding/override and isolate runs, the LRM/RLM marks, and the Arabic
// letter mark.
//
// The list is deliberately targeted rather than all of category Cf: ZWJ/ZWNJ
// (emoji sequences), variation selectors, and joiner marks are legitimate
// display text and must survive. tmux keeps an identical set inline in
// sanitizeTagValue (internal/tmux/command.go) — it cannot import the UI
// layer, so the two lists must be updated together.
func isUnsafeDisplayRune(r rune) bool {
	switch {
	case r <= 0x1f, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true // C0 controls, DEL, C1 controls
	case r >= 0x202a && r <= 0x202e: // LRE/RLE/PDF/LRO/RLO — bidi embed/override
		return true
	case r >= 0x2066 && r <= 0x2069: // LRI/RLI/FSI/PDI — bidi isolates
		return true
	case r == 0x200e || r == 0x200f: // LRM/RLM — directional marks
		return true
	case r == 0x061c: // ALM — Arabic letter mark
		return true
	}
	return false
}
