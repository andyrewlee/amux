package vterm

import (
	"testing"
)

func TestResizeMinimumDimensions(t *testing.T) {
	t.Parallel()
	vt := New(80, 24)
	vt.CursorX = 10
	vt.CursorY = 10

	// Resize to zero dimensions (should clamp to 1x1)
	vt.Resize(0, 0)

	if vt.Width != 1 {
		t.Errorf("Width should be clamped to 1, got %d", vt.Width)
	}
	if vt.Height != 1 {
		t.Errorf("Height should be clamped to 1, got %d", vt.Height)
	}
	if vt.CursorX < 0 {
		t.Errorf("CursorX should not be negative, got %d", vt.CursorX)
	}
	if vt.CursorY < 0 {
		t.Errorf("CursorY should not be negative, got %d", vt.CursorY)
	}
}

func TestResizeNegativeDimensions(t *testing.T) {
	t.Parallel()
	vt := New(80, 24)

	// Resize to negative dimensions (should clamp to 1x1)
	vt.Resize(-5, -10)

	if vt.Width != 1 {
		t.Errorf("Width should be clamped to 1, got %d", vt.Width)
	}
	if vt.Height != 1 {
		t.Errorf("Height should be clamped to 1, got %d", vt.Height)
	}
}

func TestResizeRestoresScrollbackOnGrow(t *testing.T) {
	t.Parallel()
	vt := New(5, 3)
	// Seed scrollback with two lines.
	for i := 0; i < 2; i++ {
		line := MakeBlankLine(5)
		line[0] = Cell{Rune: rune('s' + i), Width: 1}
		vt.Scrollback = append(vt.Scrollback, line)
	}
	// Seed screen lines.
	for i := 0; i < 3; i++ {
		line := MakeBlankLine(5)
		line[0] = Cell{Rune: rune('a' + i), Width: 1}
		vt.Screen[i] = line
	}
	vt.CursorY = 2

	vt.Resize(5, 5)

	if len(vt.Screen) != 5 {
		t.Fatalf("expected screen height 5, got %d", len(vt.Screen))
	}
	if len(vt.Scrollback) != 0 {
		t.Fatalf("expected scrollback empty after restore, got %d", len(vt.Scrollback))
	}
	if vt.Screen[0][0].Rune != 's' || vt.Screen[1][0].Rune != 't' {
		t.Fatalf("expected restored scrollback at top, got %c/%c", vt.Screen[0][0].Rune, vt.Screen[1][0].Rune)
	}
	if vt.Screen[2][0].Rune != 'a' || vt.Screen[3][0].Rune != 'b' || vt.Screen[4][0].Rune != 'c' {
		t.Fatalf("expected original screen lines shifted down, got %c/%c/%c", vt.Screen[2][0].Rune, vt.Screen[3][0].Rune, vt.Screen[4][0].Rune)
	}
	if vt.CursorY != 4 {
		t.Fatalf("expected cursor to shift to 4, got %d", vt.CursorY)
	}
}

// TestResizeShrinkKeepsCursorOnContentRow verifies a height shrink that
// pushes top rows into scrollback decrements CursorY so the cursor stays on
// the same content row (mirroring the grow path's compensation).
func TestResizeShrinkKeepsCursorOnContentRow(t *testing.T) {
	t.Parallel()

	vt := New(8, 10)
	vt.Write([]byte("L0\r\nL1\r\nL2\r\nL3\r\nL4"))
	// Cursor explicitly on row index 4.
	vt.Write([]byte("\x1b[5;1H"))

	vt.Resize(8, 6)

	if vt.CursorY != 0 {
		t.Fatalf("CursorY after shrink = %d, want 0", vt.CursorY)
	}
	if got := rowText(vt, vt.CursorY); got != "L4" {
		t.Errorf("content row under cursor = %q, want %q", got, "L4")
	}
}

// TestResizeShrinkClampsCursorAtTop verifies a shrink that moves more rows to
// scrollback than the cursor's row index clamps CursorY at 0 without panic.
func TestResizeShrinkClampsCursorAtTop(t *testing.T) {
	t.Parallel()

	vt := New(8, 10)
	vt.Write([]byte("L0\r\nL1"))
	// Cursor on row index 1.
	vt.Write([]byte("\x1b[2;1H"))

	vt.Resize(8, 6)

	if vt.CursorY != 0 {
		t.Errorf("CursorY after shrink past cursor = %d, want 0 (clamped)", vt.CursorY)
	}
}

// TestResizeShrinkCursorAtBottomUnchangedBehavior pins the already-correct
// bottom-row case: cursor on the last row lands on the new last row.
func TestResizeShrinkCursorAtBottomUnchangedBehavior(t *testing.T) {
	t.Parallel()

	vt := New(8, 10)
	vt.Write([]byte("\x1b[10;1Hbottom"))

	vt.Resize(8, 6)

	if vt.CursorY != 5 {
		t.Errorf("CursorY after bottom-row shrink = %d, want 5", vt.CursorY)
	}
	if got := rowText(vt, 5); got != "bottom" {
		t.Errorf("last row = %q, want %q", got, "bottom")
	}
}
