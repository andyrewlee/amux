package compositor

import (
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/andyrewlee/amux/internal/vterm"
)

func TestVTermLayerDrawNilSnapshotIsNoop(t *testing.T) {
	screen := &bufferScreen{Buffer: uv.NewBuffer(2, 1)}
	sentinel := &uv.Cell{Content: "Z", Width: 1}
	screen.Fill(sentinel)

	// Nil snapshot must not panic and must not write anything.
	layer := NewVTermLayer(nil)
	layer.Draw(screen, screen.Bounds())

	for x := 0; x < 2; x++ {
		if got := screen.CellAt(x, 0).Content; got != "Z" {
			t.Errorf("nil-snapshot Draw modified cell %d: got %q, want sentinel", x, got)
		}
	}
}

func TestVTermLayerDrawEmptyScreenIsNoop(t *testing.T) {
	screen := &bufferScreen{Buffer: uv.NewBuffer(2, 1)}
	sentinel := &uv.Cell{Content: "Z", Width: 1}
	screen.Fill(sentinel)

	// A snapshot whose Screen slice is empty must short-circuit before writing.
	layer := NewVTermLayer(&VTermSnapshot{Width: 2, Height: 1})
	layer.Draw(screen, screen.Bounds())

	for x := 0; x < 2; x++ {
		if got := screen.CellAt(x, 0).Content; got != "Z" {
			t.Errorf("empty-screen Draw modified cell %d: got %q, want sentinel", x, got)
		}
	}
}

func TestVTermLayerDrawRendersGlyphs(t *testing.T) {
	term := vterm.New(3, 2)
	term.Screen[0] = vterm.MakeBlankLine(3)
	term.Screen[1] = vterm.MakeBlankLine(3)
	term.Screen[0][0] = vterm.Cell{Rune: 'a', Width: 1}
	term.Screen[0][1] = vterm.Cell{Rune: 'b', Width: 1}
	term.Screen[1][0] = vterm.Cell{Rune: 'c', Width: 1}

	snap := NewVTermSnapshot(term, false)
	if snap == nil {
		t.Fatal("expected snapshot, got nil")
	}
	layer := NewVTermLayer(snap)

	screen := &bufferScreen{Buffer: uv.NewBuffer(3, 2)}
	layer.Draw(screen, screen.Bounds())

	want := map[[2]int]string{
		{0, 0}: "a", {1, 0}: "b", {0, 1}: "c",
	}
	for pos, ch := range want {
		if got := screen.CellAt(pos[0], pos[1]).Content; got != ch {
			t.Errorf("cell (%d,%d) = %q, want %q", pos[0], pos[1], got, ch)
		}
	}
}

func TestVTermLayerDrawZeroRuneBecomesSpace(t *testing.T) {
	term := vterm.New(1, 1)
	// A zero-rune cell (width 1) should render as a space, not NUL.
	term.Screen[0] = []vterm.Cell{{Rune: 0, Width: 1}}

	snap := NewVTermSnapshot(term, false)
	if snap == nil {
		t.Fatal("expected snapshot, got nil")
	}
	layer := NewVTermLayer(snap)

	screen := &bufferScreen{Buffer: uv.NewBuffer(1, 1)}
	layer.Draw(screen, screen.Bounds())

	if got := screen.CellAt(0, 0).Content; got != " " {
		t.Errorf("zero rune cell = %q, want space", got)
	}
}

func TestVTermLayerDrawClampsToSnapshotDimensions(t *testing.T) {
	// Snapshot is 2x1 but the draw region is larger; only 2 cells get written.
	term := vterm.New(2, 1)
	term.Screen[0] = []vterm.Cell{{Rune: 'x', Width: 1}, {Rune: 'y', Width: 1}}

	snap := NewVTermSnapshot(term, false)
	if snap == nil {
		t.Fatal("expected snapshot, got nil")
	}
	layer := NewVTermLayer(snap)

	screen := &bufferScreen{Buffer: uv.NewBuffer(4, 1)}
	sentinel := &uv.Cell{Content: "Z", Width: 1}
	screen.Fill(sentinel)
	layer.Draw(screen, screen.Bounds())

	if got := screen.CellAt(0, 0).Content; got != "x" {
		t.Errorf("cell (0,0) = %q, want %q", got, "x")
	}
	if got := screen.CellAt(1, 0).Content; got != "y" {
		t.Errorf("cell (1,0) = %q, want %q", got, "y")
	}
	// Cells beyond the snapshot width must remain untouched.
	for x := 2; x < 4; x++ {
		if got := screen.CellAt(x, 0).Content; got != "Z" {
			t.Errorf("cell (%d,0) past snapshot width = %q, want sentinel", x, got)
		}
	}
}

func TestPositionedVTermLayerDrawNilLayerIsNoop(t *testing.T) {
	screen := &bufferScreen{Buffer: uv.NewBuffer(2, 1)}
	sentinel := &uv.Cell{Content: "Z", Width: 1}
	screen.Fill(sentinel)

	// A nil embedded VTermLayer must not panic and must write nothing.
	layer := &PositionedVTermLayer{VTermLayer: nil, Width: 2, Height: 1}
	layer.Draw(screen, screen.Bounds())

	for x := 0; x < 2; x++ {
		if got := screen.CellAt(x, 0).Content; got != "Z" {
			t.Errorf("nil-layer Draw modified cell %d: got %q, want sentinel", x, got)
		}
	}
}

func TestPositionedVTermLayerDrawRendersAtOffset(t *testing.T) {
	term := vterm.New(1, 1)
	term.Screen[0] = []vterm.Cell{{Rune: 'q', Width: 1}}

	snap := NewVTermSnapshot(term, false)
	if snap == nil {
		t.Fatal("expected snapshot, got nil")
	}

	screen := &bufferScreen{Buffer: uv.NewBuffer(3, 2)}
	sentinel := &uv.Cell{Content: "Z", Width: 1}
	screen.Fill(sentinel)

	layer := &PositionedVTermLayer{
		VTermLayer: NewVTermLayer(snap),
		PosX:       2,
		PosY:       1,
		Width:      1,
		Height:     1,
	}
	// The Rectangle argument is ignored by PositionedVTermLayer.Draw in favor of
	// the layer's own PosX/PosY, so pass an arbitrary one.
	layer.Draw(screen, uv.Rect(0, 0, 3, 2))

	if got := screen.CellAt(2, 1).Content; got != "q" {
		t.Errorf("offset cell (2,1) = %q, want %q", got, "q")
	}
	// Origin cell must remain untouched: PositionedVTermLayer ignores r.Min.
	if got := screen.CellAt(0, 0).Content; got != "Z" {
		t.Errorf("origin cell (0,0) = %q, want sentinel (untouched)", got)
	}
}
