package sidebar

import (
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
)

func TestProjectTreeUpdateIgnoresInputWhenBlurred(t *testing.T) {
	m := newSeededProjectTree(t)
	m.cursor = 1
	// Blurred model returns itself and a nil cmd, leaving cursor untouched.
	m2, cmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if cmd != nil {
		t.Fatalf("expected nil cmd while blurred, got %v", cmd)
	}
	if m2 != m {
		t.Fatal("expected Update to return the same model pointer")
	}
	if m.cursor != 1 {
		t.Fatalf("expected cursor unchanged while blurred, got %d", m.cursor)
	}
}

func TestProjectTreeUpdateNavigationKeys(t *testing.T) {
	tests := []struct {
		name       string
		key        tea.KeyPressMsg
		startIdx   int
		wantCursor int
	}{
		{name: "j moves down", key: tea.KeyPressMsg{Code: 'j', Text: "j"}, startIdx: 0, wantCursor: 1},
		{name: "down arrow moves down", key: tea.KeyPressMsg{Code: tea.KeyDown}, startIdx: 0, wantCursor: 1},
		{name: "k moves up", key: tea.KeyPressMsg{Code: 'k', Text: "k"}, startIdx: 2, wantCursor: 1},
		{name: "up arrow moves up", key: tea.KeyPressMsg{Code: tea.KeyUp}, startIdx: 2, wantCursor: 1},
		{name: "k clamps at top", key: tea.KeyPressMsg{Code: 'k', Text: "k"}, startIdx: 0, wantCursor: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newSeededProjectTree(t)
			m.Focus()
			m.cursor = tt.startIdx
			_, cmd := m.Update(tt.key)
			if cmd != nil {
				t.Fatalf("expected nil cmd for navigation key, got %v", cmd)
			}
			if m.cursor != tt.wantCursor {
				t.Fatalf("cursor after %s = %d, want %d", tt.name, m.cursor, tt.wantCursor)
			}
		})
	}
}

func TestProjectTreeUpdateExpandCollapseDirectory(t *testing.T) {
	m := newSeededProjectTree(t)
	m.Focus()
	// Cursor 0 is "alpha", a collapsed directory containing nested.txt.
	m.cursor = 0
	if m.flatNodes[0].Name != "alpha" || !m.flatNodes[0].IsDir {
		t.Fatalf("expected node 0 to be dir alpha, got %+v", m.flatNodes[0])
	}
	before := len(m.flatNodes)

	// 'l' expands the directory; the read resolves asynchronously, then its
	// child is inserted into the flat list.
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	if cmd == nil {
		t.Fatal("expected a load cmd from expanding a directory")
	}
	pumpTree(t, m, cmd)
	if !m.flatNodes[0].Expanded {
		t.Fatal("expected alpha to be expanded after 'l'")
	}
	if len(m.flatNodes) != before+1 {
		t.Fatalf("expected flat list to grow by 1 child, got %d (was %d)", len(m.flatNodes), before)
	}

	// 'h' collapses it again, removing the child.
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"}); cmd != nil {
		t.Fatalf("collapse produced unexpected cmd: %v", cmd)
	}
	if m.flatNodes[0].Expanded {
		t.Fatal("expected alpha to be collapsed after 'h'")
	}
	if len(m.flatNodes) != before {
		t.Fatalf("expected flat list to shrink back to %d, got %d", before, len(m.flatNodes))
	}
}

func TestProjectTreeUpdateCollapseMovesToParent(t *testing.T) {
	m := newSeededProjectTree(t)
	m.Focus()
	// Expand alpha so its child nested.txt becomes a flat node at index 1.
	m.cursor = 0
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	pumpTree(t, m, cmd)
	m.cursor = 1
	if m.flatNodes[1].IsDir {
		t.Fatalf("expected node 1 to be a file child, got dir %+v", m.flatNodes[1])
	}

	// 'h' on a non-dir whose Parent is set should jump the cursor to the parent.
	m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.cursor != 0 {
		t.Fatalf("expected cursor to move to parent index 0, got %d", m.cursor)
	}
}

func TestProjectTreeUpdateToggleHiddenReloads(t *testing.T) {
	m := newSeededProjectTree(t)
	m.Focus()
	if !m.showHidden {
		t.Fatal("expected showHidden true by default")
	}
	// '.' flips the hidden flag and queues an async reload of the tree.
	_, cmd := m.Update(tea.KeyPressMsg{Code: '.', Text: "."})
	pumpTree(t, m, cmd)
	if m.showHidden {
		t.Fatal("expected showHidden toggled to false after '.'")
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: '.', Text: "."})
	pumpTree(t, m, cmd)
	if !m.showHidden {
		t.Fatal("expected showHidden toggled back to true after second '.'")
	}
}

func TestProjectTreeUpdateRefreshKeepsNodes(t *testing.T) {
	m := newSeededProjectTree(t)
	m.Focus()
	before := len(m.flatNodes)
	// 'r' queues an async reload; the on-disk layout is unchanged so the node
	// count must be preserved once the result lands.
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	if cmd == nil {
		t.Fatal("expected a reload cmd from refresh")
	}
	pumpTree(t, m, cmd)
	if len(m.flatNodes) != before {
		t.Fatalf("expected node count preserved after refresh, got %d (was %d)", len(m.flatNodes), before)
	}
}

func TestProjectTreeUpdateEnterOnDirectoryToggles(t *testing.T) {
	m := newSeededProjectTree(t)
	m.Focus()
	m.cursor = 0 // alpha (directory)
	// Enter on a directory expands it asynchronously (no file open cmd).
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	pumpTree(t, m, cmd)
	if !m.flatNodes[0].Expanded {
		t.Fatal("expected directory to expand on Enter")
	}
	if len(m.flatNodes) != 5 {
		t.Fatalf("expected nested.txt visible after expand, got %d nodes", len(m.flatNodes))
	}
}

func TestProjectTreeUpdateEnterOnFileEmitsOpenCmd(t *testing.T) {
	m := newSeededProjectTree(t)
	m.Focus()
	// Cursor 2 is "one.txt" (files sort after the two directories).
	m.cursor = 2
	if m.flatNodes[2].IsDir || m.flatNodes[2].Name != "one.txt" {
		t.Fatalf("expected node 2 to be file one.txt, got %+v", m.flatNodes[2])
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if cmd == nil {
		t.Fatal("expected an open-file command for a file node")
	}
	msg := cmd()
	open, ok := msg.(messages.OpenFileInVim)
	if !ok {
		t.Fatalf("expected OpenFileInVim, got %T", msg)
	}
	if filepath.Base(open.Path) != "one.txt" {
		t.Fatalf("expected OpenFileInVim for one.txt, got %q", open.Path)
	}
}
