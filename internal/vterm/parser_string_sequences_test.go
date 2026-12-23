package vterm

import "testing"

// TestExecuteOSC_SwallowsWithoutMutatingScreen confirms executeOSC is a no-op on
// terminal state: an OSC title sequence (BEL-terminated) leaves the screen and
// cursor untouched and the parser back in the ground state, ready for normal
// text.
func TestExecuteOSC_SwallowsWithoutMutatingScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		osc  []byte
	}{
		{name: "empty osc", osc: []byte("\x1b]\x07")},
		{name: "set window title", osc: []byte("\x1b]0;my window title\x07")},
		{name: "set foreground color", osc: []byte("\x1b]10;rgb:ff/00/00\x07")},
		{name: "osc with embedded semicolons", osc: []byte("\x1b]52;c;Zm9v\x07")},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			vt := New(20, 3)
			startVersion := vt.Version()

			vt.Write(tc.osc)
			// Following printable text must land at home, proving the OSC was
			// fully consumed and the cursor never moved.
			vt.Write([]byte("OK"))

			if got := vt.Screen[0][0].Rune; got != 'O' {
				t.Fatalf("after OSC, col 0 = %q, want 'O'", got)
			}
			if got := vt.Screen[0][1].Rune; got != 'K' {
				t.Fatalf("after OSC, col 1 = %q, want 'K'", got)
			}
			if vt.CursorY != 0 {
				t.Fatalf("OSC moved cursor row to %d, want 0", vt.CursorY)
			}
			if vt.Version() == startVersion {
				t.Fatalf("expected version bump from the trailing text write")
			}
		})
	}
}

// TestExecuteOSC_DirectCallIsInert exercises executeOSC directly to show it does
// not touch the VTerm regardless of what is buffered in oscBuf.
func TestExecuteOSC_DirectCallIsInert(t *testing.T) {
	t.Parallel()
	vt := New(10, 2)
	p := NewParser(vt)
	p.oscBuf.WriteString("0;arbitrary buffered payload")

	before := vt.Version()
	beforeRow := lineText(vt.Screen[0])

	p.executeOSC()

	if vt.Version() != before {
		t.Fatalf("executeOSC bumped version %d -> %d", before, vt.Version())
	}
	if got := lineText(vt.Screen[0]); got != beforeRow {
		t.Fatalf("executeOSC mutated screen: %q -> %q", beforeRow, got)
	}
}

// TestParseDCS_SwallowsUntilST drives parseDCS byte by byte and asserts it
// stays in the DCS state while consuming arbitrary payload bytes and only
// transitions to the escape-pending state when it sees ESC (the start of the ST
// terminator).
func TestParseDCS_SwallowsUntilST(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		payload   []byte
		wantState parseState
	}{
		{name: "stays in dcs on letters", payload: []byte("qabc"), wantState: stateDCS},
		{name: "stays in dcs on digits and semicolons", payload: []byte("0;1;2"), wantState: stateDCS},
		{name: "stays in dcs on control bytes other than esc", payload: []byte{0x07, 0x0a, 0x0d}, wantState: stateDCS},
		{name: "esc transitions to escape-pending", payload: []byte{'q', 0x1b}, wantState: stateDCSEscape},
		{name: "esc as first byte transitions to escape-pending", payload: []byte{0x1b}, wantState: stateDCSEscape},
		{name: "non-ST byte after esc resumes DCS", payload: []byte{'x', 0x1b, '['}, wantState: stateDCS},
		{name: "ST terminator returns to ground", payload: []byte{'x', 0x1b, '\\'}, wantState: stateGround},
		{name: "C1 ST terminates to ground", payload: []byte{'x', 0x9c}, wantState: stateGround},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			vt := New(10, 2)
			p := NewParser(vt)
			p.state = stateDCS

			for _, b := range tc.payload {
				p.parseByte(b)
			}

			if p.state != tc.wantState {
				t.Fatalf("after DCS payload, state = %d, want %d", p.state, tc.wantState)
			}
		})
	}
}

// TestParseDCS_FullSequenceLeavesScreenClean verifies an end-to-end DCS string
// (DECRQSS-style, ESC P ... ESC \) is swallowed by Write without printing any of
// its bytes, and that subsequent text renders normally.
func TestParseDCS_FullSequenceLeavesScreenClean(t *testing.T) {
	t.Parallel()
	vt := New(20, 2)

	// ESC P 1 $ r 0 m ESC \  (a typical DECRQSS reply form) followed by text.
	vt.Write([]byte("\x1bP1$r0m\x1b\\visible"))

	if got := lineText(vt.Screen[0]); got != "visible" {
		t.Fatalf("DCS not fully swallowed: row 0 = %q, want %q", got, "visible")
	}
}
