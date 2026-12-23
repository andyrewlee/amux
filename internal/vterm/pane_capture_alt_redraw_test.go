package vterm

import "testing"

func TestLoadPaneCaptureWithCursorAndModes_FreshAltScreenSnapshotKeepsHistoryWithoutInventingMainBuffer(t *testing.T) {
	t.Parallel()
	vt := New(8, 2)

	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("older\nshell\nprompt\nmenu one\nmenu two\n"),
		0,
		1,
		true,
		PaneModeState{
			HasState:          true,
			AltScreen:         true,
			ScrollTop:         0,
			ScrollBottom:      2,
			HasAltSavedCursor: true,
			AltSavedCursorX:   6,
			AltSavedCursorY:   1,
		},
	)

	if !vt.AltScreen {
		t.Fatal("expected fresh snapshot restore to remain in alt screen mode")
	}
	if vt.altScreenBuf == nil {
		t.Fatal("expected fresh alt-screen snapshot to retain an alt-screen buffer")
	}
	if !isBlankScreen(vt.altScreenBuf) {
		t.Fatal("expected fresh alt-screen snapshot to leave the hidden main buffer blank when tmux did not provide one")
	}
	if len(vt.Scrollback) != 3 {
		t.Fatalf("expected all pre-alt history to remain in scrollback, got %d rows", len(vt.Scrollback))
	}
	if got := vt.Scrollback[0][0].Rune; got != 'o' {
		t.Fatalf("expected oldest history row to remain in scrollback, got %q", got)
	}
	if got := vt.Scrollback[1][0].Rune; got != 's' {
		t.Fatalf("expected shell history row to remain in scrollback, got %q", got)
	}
	if got := vt.Scrollback[2][0].Rune; got != 'p' {
		t.Fatalf("expected prompt history row to remain in scrollback, got %q", got)
	}

	vt.Write([]byte("\x1b[?1049l"))

	if vt.AltScreen {
		t.Fatal("expected later 1049l to exit alt screen")
	}
	if got := vt.Screen[0][0].Rune; got != ' ' {
		t.Fatalf("expected hidden main buffer to stay blank without authoritative data, got %q", got)
	}
	if got := vt.Screen[1][0].Rune; got != ' ' {
		t.Fatalf("expected blank fallback main screen after 1049l, got %q", got)
	}
	if len(vt.Scrollback) != 3 {
		t.Fatalf("expected authoritative alt-screen restore to preserve scrollback after 1049l, got %d rows", len(vt.Scrollback))
	}
}

func TestLoadPaneCaptureWithCursorAndModes_FirstAltScreenRedrawDoesNotDuplicateRestoredFrame(t *testing.T) {
	t.Parallel()
	vt := New(8, 2)

	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("older\nshell\nmenu one\nmenu two\n"),
		0,
		1,
		true,
		PaneModeState{
			HasState:     true,
			AltScreen:    true,
			ScrollTop:    0,
			ScrollBottom: 2,
		},
	)

	if len(vt.Scrollback) != 2 {
		t.Fatalf("expected pre-alt history only after restore, got %d rows", len(vt.Scrollback))
	}

	vt.Write([]byte("\x1b[H\x1b[2J"))

	if len(vt.Scrollback) != 2 {
		t.Fatalf("expected first attach redraw clear to avoid duplicating restored frame, got %d rows", len(vt.Scrollback))
	}
	if got := vt.Scrollback[0][0].Rune; got != 'o' {
		t.Fatalf("expected oldest history row to remain first after first redraw, got %q", got)
	}
	if got := vt.Scrollback[1][0].Rune; got != 's' {
		t.Fatalf("expected shell history row to remain second after first redraw, got %q", got)
	}

	vt.Write([]byte("next one\r\nnext two"))
	vt.Write([]byte("\x1b[H\x1b[2J"))

	// Alt-screen panes never keep scrollback: later redraws never capture the
	// live frame, so the restored history stays exactly as tmux delivered it.
	if len(vt.Scrollback) != 2 {
		t.Fatalf("expected later alt-screen redraws to capture nothing, got %d rows", len(vt.Scrollback))
	}
	if got := vt.Scrollback[0][0].Rune; got != 'o' {
		t.Fatalf("expected oldest history row to remain first after later redraw, got %q", got)
	}
	if got := vt.Scrollback[1][0].Rune; got != 's' {
		t.Fatalf("expected shell history row to remain second after later redraw, got %q", got)
	}
}

// TestLoadPaneCaptureWithCursorAndModes_AltScreenShiftAfterAttachKeepsRestoredHistory
// pins the no-scrollback contract for alt-screen panes: a transcript-style
// shift redraw after attach never captures into scrollback, so only the
// history tmux delivered survives.
func TestLoadPaneCaptureWithCursorAndModes_AltScreenShiftAfterAttachKeepsRestoredHistory(t *testing.T) {
	t.Parallel()
	vt := New(8, 3)

	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("history\nline1\nline2\nline3\n"),
		0,
		2,
		true,
		PaneModeState{
			HasState:     true,
			AltScreen:    true,
			ScrollTop:    0,
			ScrollBottom: 3,
		},
	)

	vt.Write([]byte("\x1b[H\x1b[2J"))
	vt.Write([]byte("line2\r\nline3\r\nline4"))
	vt.Write([]byte("\x1b[H\x1b[2J"))

	want := []rune{'h'}
	if len(vt.Scrollback) != len(want) {
		t.Fatalf("expected alt-screen redraws to leave only the restored history, got %d rows", len(vt.Scrollback))
	}
	for i, wantRune := range want {
		if got := vt.Scrollback[i][0].Rune; got != wantRune {
			t.Fatalf("expected scrollback row %d to start with %q, got %q", i, wantRune, got)
		}
	}
}

func TestLoadPaneCaptureWithCursorAndModes_FirstAltScreenRedrawAfterResizeDoesNotDuplicateRestoredFrame(t *testing.T) {
	t.Parallel()
	vt := New(8, 3)

	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("older\nmenu one\nmenu two\nmenu tre\n"),
		0,
		2,
		true,
		PaneModeState{
			HasState:     true,
			AltScreen:    true,
			ScrollTop:    0,
			ScrollBottom: 3,
		},
	)
	vt.Resize(8, 2)

	// Alt-screen panes never feed scrollback, so a shrink does not move the
	// trimmed top row into history.
	if len(vt.Scrollback) != 1 {
		t.Fatalf("expected resize to leave the restored history untouched, got %d rows", len(vt.Scrollback))
	}
	if got := vt.Scrollback[0][0].Rune; got != 'o' {
		t.Fatalf("expected oldest history row to remain first after resize, got %q", got)
	}

	vt.Write([]byte("\x1b[H\x1b[2J"))

	if len(vt.Scrollback) != 1 {
		t.Fatalf("expected first redraw after resize to avoid duplicating restored frame, got %d rows", len(vt.Scrollback))
	}
	if got := vt.Scrollback[0][0].Rune; got != 'o' {
		t.Fatalf("expected oldest history row to remain first after redraw, got %q", got)
	}
}

// TestAppendScrollbackDeltaWithSize_HistoryAppendSurvivesAltScreenRedraw pins
// that history appended after attach stays intact across the pane's own
// clear-screen redraws — alt-screen redraws never capture or trim scrollback.
func TestAppendScrollbackDeltaWithSize_HistoryAppendSurvivesAltScreenRedraw(t *testing.T) {
	t.Parallel()
	vt := New(8, 2)

	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("older\nmenu one\nmenu two\n"),
		0,
		1,
		true,
		PaneModeState{
			HasState:     true,
			AltScreen:    true,
			ScrollTop:    0,
			ScrollBottom: 2,
		},
	)

	vt.AppendScrollbackDeltaWithSize([]byte("older\nmenu one\nmenu two\nmenu tre\n"), 8, 2, 0)
	vt.Write([]byte("\x1b[H\x1b[2J"))

	if len(vt.Scrollback) != 4 {
		t.Fatalf("expected post-attach history append to survive the first alt-screen redraw, got %d rows", len(vt.Scrollback))
	}
	if got := vt.Scrollback[0][0].Rune; got != 'o' {
		t.Fatalf("expected original history row to remain first, got %q", got)
	}
	if got := vt.Scrollback[3][0].Rune; got != 'm' {
		t.Fatalf("expected appended scrolled row to remain last after first redraw, got %q", got)
	}
}
