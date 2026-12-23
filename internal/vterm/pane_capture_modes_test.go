package vterm

import "testing"

func TestLoadPaneCaptureWithCursorAndModes_PreservesActiveAltScreenBuffer(t *testing.T) {
	t.Parallel()
	vt := New(6, 3)
	vt.Write([]byte("shell"))
	vt.enterAltScreen(true)
	vt.Write([]byte("tui"))
	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("one\ntwo\nthree"),
		0,
		2,
		true,
		PaneModeState{
			HasState:          true,
			AltScreen:         true,
			OriginMode:        true,
			CursorHidden:      true,
			ScrollTop:         1,
			ScrollBottom:      2,
			HasAltSavedCursor: true,
			AltSavedCursorX:   5,
			AltSavedCursorY:   1,
		},
	)

	if !vt.AltScreen {
		t.Fatal("expected pane mode restore to keep active alt screen mode")
	}
	if vt.altScreenBuf == nil {
		t.Fatal("expected pane mode restore to keep alt screen buffer")
	}
	if vt.ScrollTop != 1 || vt.ScrollBottom != 2 {
		t.Fatalf("expected pane mode restore to keep scroll region, got top=%d bottom=%d", vt.ScrollTop, vt.ScrollBottom)
	}
	if !vt.OriginMode {
		t.Fatal("expected pane mode restore to keep origin mode")
	}
	if !vt.CursorHidden {
		t.Fatal("expected pane mode restore to keep cursor visibility mode")
	}
	if vt.altCursorX != 5 || vt.altCursorY != 1 {
		t.Fatalf("expected alt-screen saved cursor to follow pane mode state, got (%d,%d)", vt.altCursorX, vt.altCursorY)
	}
	vt.Write([]byte("\x1b[?1049l"))

	if vt.AltScreen {
		t.Fatal("expected later 1049l to exit alt screen")
	}
	if got := vt.Screen[0][0].Rune; got != 's' {
		t.Fatalf("expected preserved main-screen buffer to be restorable, got %q", got)
	}
}

func TestLoadPaneCaptureWithCursorAndModes_AppliesPaneModesToSubsequentWrites(t *testing.T) {
	t.Parallel()
	vt := New(6, 4)
	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("head\nbody\nmid\nfoot"),
		0,
		2,
		true,
		PaneModeState{
			HasState:     true,
			OriginMode:   true,
			CursorHidden: true,
			ScrollTop:    1,
			ScrollBottom: 3,
		},
	)
	vt.Write([]byte("\n"))

	if vt.ScrollTop != 1 || vt.ScrollBottom != 3 {
		t.Fatalf("expected pane mode restore to keep scroll region, got top=%d bottom=%d", vt.ScrollTop, vt.ScrollBottom)
	}
	if !vt.OriginMode {
		t.Fatal("expected pane mode restore to keep origin mode")
	}
	if !vt.CursorHidden {
		t.Fatal("expected pane mode restore to keep cursor visibility mode")
	}
	if got := vt.Screen[0][0].Rune; got != 'h' {
		t.Fatalf("expected pane-mode header row to stay fixed, got %q", got)
	}
	if got := vt.Screen[1][0].Rune; got != 'm' {
		t.Fatalf("expected newline to scroll only within pane-mode region, got %q", got)
	}
	if got := vt.Screen[2][0].Rune; got != ' ' {
		t.Fatalf("expected bottom row of pane-mode region to blank after scroll, got %q", got)
	}
	if got := vt.Screen[3][0].Rune; got != 'f' {
		t.Fatalf("expected pane-mode footer row to stay fixed, got %q", got)
	}
}

func TestLoadPaneCaptureWithCursorAndModes_ClearsStaleAltScreenState(t *testing.T) {
	t.Parallel()
	vt := New(8, 3)
	vt.Write([]byte("oldhome"))
	vt.enterAltScreen(true)
	vt.Write([]byte("oldtui"))
	vt.ScrollTop = 1
	vt.ScrollBottom = 2
	vt.OriginMode = true
	vt.CursorHidden = true

	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("newhome\nprompt\n"),
		0,
		1,
		true,
		PaneModeState{
			HasState:     true,
			AltScreen:    false,
			OriginMode:   false,
			CursorHidden: false,
			ScrollTop:    0,
			ScrollBottom: vt.Height,
		},
	)

	if vt.AltScreen {
		t.Fatal("expected main-screen snapshot to clear stale alt screen mode")
	}
	if vt.altScreenBuf != nil {
		t.Fatal("expected main-screen snapshot to drop stale alt screen buffer")
	}
	if vt.ScrollTop != 0 || vt.ScrollBottom != vt.Height {
		t.Fatalf("expected main-screen snapshot to reset scroll region, got top=%d bottom=%d", vt.ScrollTop, vt.ScrollBottom)
	}
	if vt.OriginMode {
		t.Fatal("expected main-screen snapshot to reset stale origin mode")
	}
	if vt.CursorHidden {
		t.Fatal("expected main-screen snapshot to reset stale cursor-hidden mode")
	}

	if got := vt.Screen[0][0].Rune; got != 'n' {
		t.Fatalf("expected later alt-screen cycle to restore current snapshot, got %q", got)
	}
}

func TestLoadPaneCaptureWithCursor_PreservesExistingAltScreenStateWhenModesUnknown(t *testing.T) {
	t.Parallel()
	vt := New(6, 3)
	vt.Write([]byte("shell"))
	vt.enterAltScreen(true)
	vt.Write([]byte("tui"))

	vt.LoadPaneCaptureWithCursorAndModes([]byte("one\ntwo\nthree"), 0, 2, true, PaneModeState{PreserveExistingState: true})

	if !vt.AltScreen {
		t.Fatal("expected capture without pane modes to preserve existing alt-screen state")
	}

	vt.Write([]byte("\x1b[?1049l"))

	if vt.AltScreen {
		t.Fatal("expected later 1049l to exit preserved alt screen")
	}
	if got := vt.Screen[0][0].Rune; got != 's' {
		t.Fatalf("expected preserved hidden main screen after unknown-mode restore, got %q", got)
	}
}

func TestLoadPaneCaptureWithCursorAndModes_DoesNotReplaceExistingMainBufferWithHistoryTail(t *testing.T) {
	t.Parallel()
	vt := New(8, 2)
	vt.Write([]byte("oldhome"))
	vt.enterAltScreen(true)
	vt.Write([]byte("oldtui"))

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

	vt.Write([]byte("\x1b[?1049l"))

	if vt.AltScreen {
		t.Fatal("expected 1049l to exit alt screen")
	}
	if got := vt.Screen[0][0].Rune; got != 'o' {
		t.Fatalf("expected existing hidden main screen to survive alt-screen restore, got %q", got)
	}
	if len(vt.Scrollback) != 3 {
		t.Fatalf("expected ordinary scrollback history to stay intact, got %d rows", len(vt.Scrollback))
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
}

func TestLoadPaneCaptureWithCursorAndModes_PreservesExistingAltSavedCursorWhenOmitted(t *testing.T) {
	t.Parallel()
	vt := New(8, 3)
	vt.Write([]byte("shell"))
	vt.enterAltScreen(true)
	vt.altCursorX = 4
	vt.altCursorY = 1
	vt.Write([]byte("menu"))

	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("menu one\nmenu two\nmenu tri\n"),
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

	if vt.altCursorX != 4 || vt.altCursorY != 1 {
		t.Fatalf("expected omitted alt-screen saved cursor to preserve existing value, got (%d,%d)", vt.altCursorX, vt.altCursorY)
	}

	vt.Write([]byte("\x1b[?1049l"))

	if vt.AltScreen {
		t.Fatal("expected later 1049l to exit alt screen")
	}
	if vt.CursorX != 4 || vt.CursorY != 1 {
		t.Fatalf("expected 1049l to restore the preserved saved cursor, got (%d,%d)", vt.CursorX, vt.CursorY)
	}
}

func TestLoadPaneCaptureWithCursorAndModes_ResetsScrollRegionWhenOmitted(t *testing.T) {
	t.Parallel()
	vt := New(6, 4)
	vt.ScrollTop = 1
	vt.ScrollBottom = 3

	vt.LoadPaneCaptureWithCursorAndModes(
		[]byte("head\nbody\nmid\nfoot"),
		0,
		2,
		true,
		PaneModeState{
			HasState: true,
		},
	)

	if vt.ScrollTop != 0 || vt.ScrollBottom != vt.Height {
		t.Fatalf("expected omitted scroll-region metadata to reset to the full viewport, got top=%d bottom=%d", vt.ScrollTop, vt.ScrollBottom)
	}

	vt.Write([]byte("\n"))

	if got := vt.Screen[0][0].Rune; got != 'h' {
		t.Fatalf("expected top row to stay fixed after resetting to the full viewport, got %q", got)
	}
	if got := vt.Screen[1][0].Rune; got != 'b' {
		t.Fatalf("expected stale subregion scroll to stay inactive after reset, got %q", got)
	}
	if got := vt.Screen[2][0].Rune; got != 'm' {
		t.Fatalf("expected cursor row contents to remain unchanged without stale-region scroll, got %q", got)
	}
	if got := vt.Screen[3][0].Rune; got != 'f' {
		t.Fatalf("expected footer row to remain in place without stale-region scroll, got %q", got)
	}
}
