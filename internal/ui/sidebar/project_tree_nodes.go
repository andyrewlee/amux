package sidebar

import (
	"path/filepath"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
)

// handleEnter handles enter/click on a node
func (m *ProjectTree) handleEnter() tea.Cmd {
	if m.cursor < 0 || m.cursor >= len(m.flatNodes) {
		return nil
	}

	node := m.flatNodes[m.cursor]
	if node.IsDir {
		// Toggle expansion
		if node.Expanded {
			m.collapseNode(node)
			return nil
		}
		return m.expandNode(node)
	}

	// File selected - open in vim via center pane
	ws := m.workspace
	path := node.Path
	return func() tea.Msg {
		return messages.OpenFileInVim{
			Path:      path,
			Workspace: ws,
		}
	}
}

// expandNode marks a directory open and queues the asynchronous read that
// fills its children. The row reflects the expanded/loading state
// immediately; children appear when the result applies.
func (m *ProjectTree) expandNode(node *projectTreeNode) tea.Cmd {
	if !node.IsDir || node.Expanded {
		return nil
	}
	node.Expanded = true
	node.loadErr = ""
	m.rebuildFlatList()
	return m.enqueueLoad(node)
}

// collapseNode closes a directory and invalidates every pending request under
// it: queued reads for hidden descendants are dropped by the scheduler, while
// reads already running keep their job IDs (and a bounded slot) until their
// results arrive and are discarded as stale.
func (m *ProjectTree) collapseNode(node *projectTreeNode) {
	node.Expanded = false
	node.loadErr = ""
	var invalidate func(n *projectTreeNode)
	invalidate = func(n *projectTreeNode) {
		n.pendingRequest = 0
		for _, child := range n.Children {
			invalidate(child)
		}
	}
	invalidate(node)
	m.rebuildFlatList()
}

// installChildren converts an immutable load result into child nodes on the
// Update goroutine — hidden-file filtering and the directory-first,
// case-insensitive sort happen here so a result can never reorder the tree
// out from under the reader.
func (m *ProjectTree) installChildren(node *projectTreeNode, entries []ProjectTreeEntry) {
	var dirs, files []*projectTreeNode
	for _, e := range entries {
		if !m.showHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		path := filepath.Join(node.Path, e.Name)
		child := &projectTreeNode{
			Name:      e.Name,
			Path:      path,
			lowerPath: strings.ToLower(path),
			IsDir:     e.IsDir,
			Depth:     node.Depth + 1,
			Parent:    node,
		}
		if e.IsDir {
			dirs = append(dirs, child)
		} else {
			files = append(files, child)
		}
	}

	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})
	sort.Slice(files, func(i, j int) bool {
		return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name)
	})

	node.Children = append(dirs, files...)
}

// rebuildFlatList flattens the visible tree nodes. With no applied filter
// visibility is expansion-driven; with one it is match-driven — matching
// nodes plus their ancestors render regardless of Expanded (the flag is
// left untouched so clearing the filter restores the exact prior state).
func (m *ProjectTree) rebuildFlatList() {
	m.flatNodes = nil
	if m.root == nil {
		return
	}

	if q := m.filter.Query(); q != "" {
		lower := strings.ToLower(q)
		var walkFiltered func(node *projectTreeNode)
		walkFiltered = func(node *projectTreeNode) {
			for _, child := range node.Children {
				if treeNodeVisible(child, lower) {
					m.flatNodes = append(m.flatNodes, child)
					walkFiltered(child)
				}
			}
		}
		walkFiltered(m.root)
	} else {
		var walk func(node *projectTreeNode)
		walk = func(node *projectTreeNode) {
			m.flatNodes = append(m.flatNodes, node)
			if node.IsDir && node.Expanded {
				for _, child := range node.Children {
					walk(child)
				}
			}
		}

		// Start from root's children (don't show root itself)
		if m.root.Expanded {
			for _, child := range m.root.Children {
				walk(child)
			}
		}
	}

	// Clamp cursor
	if m.cursor >= len(m.flatNodes) {
		m.cursor = len(m.flatNodes) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}
