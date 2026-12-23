package center

import (
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/andyrewlee/amux/internal/vterm"
)

func TestTerminalLayerNormalizesSyntheticCursorCellForChatTabs(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	term := vterm.New(10, 3)
	term.CursorX = 0
	term.CursorY = 0
	term.Screen[0][0] = vterm.Cell{
		Rune:  '▌',
		Width: 1,
		Style: vterm.Style{Blink: true},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{
		{
			ID:        TabID("tab-chat-artifact"),
			Assistant: "codex",
			Workspace: ws,
			Terminal:  term,
		},
	}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.SetWorkspace(ws)
	m.Focus()
	layer := m.TerminalLayer()
	if layer == nil || layer.Snap == nil {
		t.Fatal("expected terminal layer snapshot")
	}
	cell := layer.Snap.Screen[0][0]
	if cell.Rune != ' ' {
		t.Fatalf("expected chat cursor artifact glyph to be normalized, got %q", cell.Rune)
	}
	if cell.Style.Blink {
		t.Fatal("expected chat cursor cell blink attribute to be cleared")
	}
}

func TestTerminalLayerPreservesNonBlinkingBlockElementTextAtLiveCursor(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	term := vterm.New(10, 3)
	term.CursorX = 0
	term.CursorY = 0
	term.Screen[0][0] = vterm.Cell{
		Rune:  '▌',
		Width: 1,
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{
		{
			ID:        TabID("tab-chat-real-block-text"),
			Assistant: "codex",
			Workspace: ws,
			Terminal:  term,
		},
	}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.SetWorkspace(ws)
	m.Focus()
	layer := m.TerminalLayer()
	if layer == nil || layer.Snap == nil {
		t.Fatal("expected terminal layer snapshot")
	}
	cell := layer.Snap.Screen[0][0]
	if cell.Rune != '▌' {
		t.Fatalf("expected non-blinking block-element text to be preserved, got %q", cell.Rune)
	}
}

func TestTerminalLayerKeepsSyntheticCursorCellForNonChatTabs(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	term := vterm.New(10, 3)
	term.CursorX = 0
	term.CursorY = 0
	term.Screen[0][0] = vterm.Cell{
		Rune:  '█',
		Width: 1,
		Style: vterm.Style{Blink: true},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{
		{
			ID:        TabID("tab-non-chat-artifact"),
			Assistant: "bash",
			Workspace: ws,
			Terminal:  term,
		},
	}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.SetWorkspace(ws)
	m.Focus()
	layer := m.TerminalLayer()
	if layer == nil || layer.Snap == nil {
		t.Fatal("expected terminal layer snapshot")
	}
	cell := layer.Snap.Screen[0][0]
	if cell.Rune != '█' {
		t.Fatalf("expected non-chat cursor artifact glyph to be preserved, got %q", cell.Rune)
	}
	if !cell.Style.Blink {
		t.Fatal("expected non-chat cursor cell blink attribute to be preserved")
	}
}

func TestTerminalLayerClearsBlinkAttributesForChatTabs(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	term := vterm.New(10, 3)
	term.Screen[0][1] = vterm.Cell{
		Rune:  'x',
		Width: 1,
		Style: vterm.Style{Blink: true},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{
		{
			ID:        TabID("tab-chat-blink"),
			Assistant: "codex",
			Workspace: ws,
			Terminal:  term,
		},
	}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.SetWorkspace(ws)
	m.Focus()
	layer := m.TerminalLayer()
	if layer == nil || layer.Snap == nil {
		t.Fatal("expected terminal layer snapshot")
	}
	if !layer.Snap.SuppressBlink {
		t.Fatal("expected chat tab snapshot to request draw-time blink suppression")
	}
	buf := uv.NewScreenBuffer(term.Width, term.Height)
	layer.Draw(buf, buf.Bounds())
	if buf.CellAt(1, 0).Style.Attrs&uv.AttrBlink != 0 {
		t.Fatal("expected blink attributes to be suppressed at draw time for chat tabs")
	}
}

func TestTerminalLayerPreservesBlinkAttributesForNonChatTabs(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	term := vterm.New(10, 3)
	term.Screen[0][1] = vterm.Cell{
		Rune:  'x',
		Width: 1,
		Style: vterm.Style{Blink: true},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{
		{
			ID:        TabID("tab-non-chat-blink"),
			Assistant: "bash",
			Workspace: ws,
			Terminal:  term,
		},
	}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.SetWorkspace(ws)
	m.Focus()
	layer := m.TerminalLayer()
	if layer == nil || layer.Snap == nil {
		t.Fatal("expected terminal layer snapshot")
	}
	if !layer.Snap.Screen[0][1].Style.Blink {
		t.Fatal("expected blink attributes to be preserved for non-chat tabs")
	}
}
