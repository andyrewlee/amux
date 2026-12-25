package vterm

import (
	"strings"
	"testing"
	"unicode"
)

// assertNoControlCells fails when any screen or scrollback cell holds a control
// code point. Cells are written back to the user's terminal, so a control in
// one is an instruction to that terminal, not a glyph. Rune 0 is the blank and
// wide-continuation marker and is never emitted.
func assertNoControlCells(t *testing.T, vt *VTerm) {
	t.Helper()
	for name, rows := range map[string][][]Cell{"screen": vt.Screen, "scrollback": vt.Scrollback} {
		for y, row := range rows {
			for x, cell := range row {
				if (cell.Rune != 0 && unicode.IsControl(cell.Rune)) || strings.ContainsFunc(cell.GraphemeCluster, unicode.IsControl) {
					t.Fatalf("%s cell (%d,%d) holds a control code point: rune %U cluster %q", name, x, y, cell.Rune, cell.GraphemeCluster)
				}
			}
		}
	}
}

func screenRowText(vt *VTerm, y int) string {
	var b strings.Builder
	for _, cell := range vt.Screen[y] {
		switch {
		case cell.GraphemeCluster != "":
			b.WriteString(cell.GraphemeCluster)
		case cell.Rune != 0:
			b.WriteRune(cell.Rune)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// TestParserDecodesUTF8Strictly pins what each malformed or control-producing
// sequence draws. The surrounding letters prove that exactly the sequence is
// replaced or dropped and that parsing resumes on the next byte.
func TestParserDecodesUTF8Strictly(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, seq, want string
	}{
		{"overlong NUL", "\xc0\x80", "\uFFFD"},
		{"overlong ESC, 2 bytes", "\xc0\x9b", "\uFFFD"},
		{"overlong ESC, 3 bytes", "\xe0\x80\x9b", "\uFFFD"},
		{"overlong ESC, 4 bytes", "\xf0\x80\x80\x9b", "\uFFFD"},
		{"overlong DEL", "\xc1\xbf", "\uFFFD"},
		{"overlong C1 CSI", "\xe0\x82\x9b", "\uFFFD"},
		{"overlong printable", "\xc1\x81", "\uFFFD"},
		{"low surrogate bound", "\xed\xa0\x80", "\uFFFD"},
		{"high surrogate bound", "\xed\xbf\xbf", "\uFFFD"},
		{"past U+10FFFF", "\xf4\x90\x80\x80", "\uFFFD"},
		{"5-bit lead payload", "\xf7\xbf\xbf\xbf", "\uFFFD"},

		{"C1 PAD", "\u0080", ""},
		{"C1 CSI", "\u009b", ""},
		{"C1 APC", "\u009f", ""},

		{"first code point after C1", "\u00a0", "\u00a0"},
		{"literal replacement character", "\uFFFD", "\uFFFD"},
		{"last code point before surrogates", "\uD7FF", "\uD7FF"},
		{"combining acute", "e\u0301", "e\u0301"},
		{"ZWJ", "\U0001F469\u200d", "\U0001F469\u200d"},
		{"variation selector 16", "\u2764\ufe0f", "\u2764\ufe0f"},
		{"wide CJK", "世", "世"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := "a" + tt.want + "b"

			vt := New(20, 3)
			vt.Write([]byte("a" + tt.seq + "b"))
			if got := screenRowText(vt, 0); got != want {
				t.Errorf("one write drew %q, want %q", got, want)
			}
			assertNoControlCells(t, vt)

			// PTY reads split sequences anywhere.
			split := New(20, 3)
			for _, b := range []byte("a" + tt.seq + "b") {
				split.Write([]byte{b})
			}
			if got := screenRowText(split, 0); got != want {
				t.Errorf("byte-at-a-time writes drew %q, want %q", got, want)
			}
			assertNoControlCells(t, split)
		})
	}
}

// TestParserNeverStoresControlCodePoints sweeps every 2-byte sequence: the only
// valid encodings of the C1 range, plus the overlong forms of C0 and DEL.
func TestParserNeverStoresControlCodePoints(t *testing.T) {
	t.Parallel()
	for lead := 0xc0; lead <= 0xdf; lead++ {
		for next := 0x80; next <= 0xbf; next++ {
			vt := New(4, 1)
			vt.Write([]byte{byte(lead), byte(next)})
			assertNoControlCells(t, vt)
		}
	}
}
