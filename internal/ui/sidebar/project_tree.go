package sidebar

import (
	"os"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// projectTreeNode represents a file or directory in the tree
type projectTreeNode struct {
	Name string
	Path string
	// lowerPath is the pre-lowercased Path, computed at construction and on
	// rebase — the filter walks it per keystroke so it must never
	// re-lowercase live.
	lowerPath string
	IsDir     bool
	Expanded  bool
	Depth     int
	Children  []*projectTreeNode
	Parent    *projectTreeNode

	// pendingRequest is the in-flight directory read for this node (0 =
	// none). It is both the loading marker and the staleness token: a result
	// applies only while it still matches the delivered RequestID.
	pendingRequest uint64
	// loadErr is a sanitized, generation-scoped load failure marker rendered
	// under the node; empty means none.
	loadErr string
}

// ProjectTree is a nerdtree-like file browser. All directory I/O happens in
// returned commands producing ProjectTreeDirectoryLoaded; Update owns every
// node mutation.
type ProjectTree struct {
	workspace    *data.Workspace
	root         *projectTreeNode
	flatNodes    []*projectTreeNode // flattened visible nodes for rendering
	cursor       int
	scrollOffset int
	focused      bool

	width           int
	height          int
	showKeymapHints bool
	showHidden      bool
	// filter is the shared `/` widget (common.FilterInput). An applied
	// query narrows the flattened list to matching nodes plus their
	// ancestors — Expanded flags are untouched, so clearing restores the
	// exact expansion state. Only loaded nodes can match: children of an
	// unexpanded directory are not known yet.
	filter common.FilterInput

	styles common.Styles

	// Async directory loading (see project_tree_load.go):
	// generation invalidates every outstanding job on workspace switch,
	// refresh, or root rebase; executing holds running jobs (the
	// per-generation admission cap's source of truth) keyed by request ID;
	// loadQueue is FIFO pending work; pendingRoot is the shadow root a
	// refresh is loading while the old tree stays visible.
	// readSlots is the PHYSICAL bound: a channel semaphore held by every
	// dispatched ReadDir until the syscall returns — a separate budget from
	// the generation-scoped executing set, which invalidation clears while
	// kernel-blocked reads keep running.
	generation    uint64
	nextRequestID uint64
	executing     map[uint64]projectTreeLoadJob
	loadQueue     []projectTreeLoadJob
	pendingRoot   *projectTreeNode
	rootErr       string
	readSlots     chan struct{}
	// phase is the model-level load phase — the explicit form of the
	// refresh/in-flight lifecycle (see project_tree_model.go for the
	// checked machine). rootErr is its error payload.
	phase treePhase
	// pendingExpanded/pendingSelectedPath carry expansion and selection
	// intent across an in-flight reload; navVersion records the cursor
	// movement counter at refresh start so a user navigation while loading
	// keeps the result from yanking selection back.
	pendingExpanded     map[string]bool
	pendingSelectedPath string
	navVersion          uint64
	refreshNavVersion   uint64

	// readDir is the per-model filesystem seam (default os.ReadDir),
	// snapshotted into each issued command.
	readDir func(string) ([]os.DirEntry, error)

	// contentVersion is a monotonic version of every input that shapes View
	// output. INVARIANT: every update path that changes what View renders
	// MUST call markContentDirty (Update marks at the funnel), or the
	// compose-time gate in internal/app will keep reusing a stale drawable.
	contentVersion uint64
	// contentBuilds counts View invocations; test instrumentation for the
	// compose-time skip gate in internal/app.
	contentBuilds uint64
}

// markContentDirty bumps contentVersion; see the field's invariant.
func (m *ProjectTree) markContentDirty() { m.contentVersion++ }

// ContentVersion returns the monotonic version of the inputs to View. The
// compose layer in internal/app skips rebuilding the content string while
// this version and the compose geometry are unchanged.
func (m *ProjectTree) ContentVersion() uint64 { return m.contentVersion }

// ContentBuildCount reports how many times View has been invoked. Test
// instrumentation for the compose-time skip gate; not for production use.
func (m *ProjectTree) ContentBuildCount() uint64 { return m.contentBuilds }

// NewProjectTree creates a new project tree model
func NewProjectTree() *ProjectTree {
	return &ProjectTree{
		styles:     common.DefaultStyles(),
		showHidden: true,
		filter:     common.NewFilterInput(),
		executing:  map[uint64]projectTreeLoadJob{},
		readSlots:  make(chan struct{}, projectTreeMaxConcurrentLoads),
		readDir:    defaultReadDir,
	}
}

// SetShowKeymapHints controls whether helper text is rendered.
func (m *ProjectTree) SetShowKeymapHints(show bool) {
	m.showKeymapHints = show
	m.markContentDirty()
}

// SetStyles updates the component's styles (for theme changes).
func (m *ProjectTree) SetStyles(styles common.Styles) {
	m.styles = styles
	m.markContentDirty()
}

// Init initializes the project tree
func (m *ProjectTree) Init() tea.Cmd {
	return nil
}

// Update handles messages
func (m *ProjectTree) Update(msg tea.Msg) (*ProjectTree, tea.Cmd) {
	// Handled messages below mutate cursor/scroll/tree state that View
	// renders — marking at the funnel guarantees coverage; a message that
	// early-returns untouched still bumps, which only costs one extra
	// build. (See the contentVersion invariant.)
	defer m.markContentDirty()

	// Directory load results land regardless of focus: they are async
	// responses, not input, and hiding them behind the focus guard would
	// strand in-flight reads when the user blurs mid-load.
	if msg, ok := msg.(ProjectTreeDirectoryLoaded); ok {
		return m, m.applyDirectoryLoaded(msg)
	}

	if !m.focused {
		return m, nil
	}

	switch msg := msg.(type) {
	case tea.MouseWheelMsg:
		delta := common.ScrollDeltaForHeight(m.visibleHeight(), 10)
		if msg.Button == tea.MouseWheelUp {
			m.moveCursor(-delta)
			return m, nil
		}
		if msg.Button == tea.MouseWheelDown {
			m.moveCursor(delta)
			return m, nil
		}

	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			idx, ok := m.rowIndexAt(msg.Y)
			if !ok {
				return m, nil
			}
			m.cursor = idx
			m.navVersion++
			return m, m.handleEnter()
		}

	case tea.PasteMsg:
		// Paste lands in the live `/` filter only — the app router gates
		// delivery on FilterActive and the widget refuses when inactive.
		if cmd, handled, changed := m.filter.Update(msg); handled {
			if changed {
				m.rebuildFlatList()
			}
			return m, cmd
		}
		return m, nil

	case tea.KeyPressMsg:
		// Filter input captures every key while active — the widget's own
		// esc/enter contract decides when it releases.
		if m.filter.Active() {
			cmd, handled, changed := m.filter.Update(msg)
			if handled {
				if changed {
					m.rebuildFlatList()
				}
				return m, cmd
			}
		}
		switch {
		case key.Matches(msg, key.NewBinding(key.WithKeys("j", "down"))):
			m.moveCursor(1)
		case key.Matches(msg, key.NewBinding(key.WithKeys("k", "up"))):
			m.moveCursor(-1)
		case key.Matches(msg, key.NewBinding(key.WithKeys("enter", "o"))):
			return m, m.handleEnter()
		case key.Matches(msg, key.NewBinding(key.WithKeys("l", "right"))):
			// Expand directory
			if m.cursor >= 0 && m.cursor < len(m.flatNodes) {
				node := m.flatNodes[m.cursor]
				if node.IsDir && !node.Expanded {
					return m, m.expandNode(node)
				}
			}
		case key.Matches(msg, key.NewBinding(key.WithKeys("h", "left"))):
			// Collapse directory or go to parent
			if m.cursor >= 0 && m.cursor < len(m.flatNodes) {
				node := m.flatNodes[m.cursor]
				if node.IsDir && node.Expanded {
					m.collapseNode(node)
				} else if node.Parent != nil {
					// Find and move to parent
					for i, n := range m.flatNodes {
						if n == node.Parent {
							m.cursor = i
							m.navVersion++
							break
						}
					}
				}
			}
		case key.Matches(msg, key.NewBinding(key.WithKeys("."))):
			// Toggle hidden files
			m.showHidden = !m.showHidden
			return m, m.reloadTree()
		case key.Matches(msg, key.NewBinding(key.WithKeys("r"))):
			// Refresh tree
			return m, m.reloadTree()
		case key.Matches(msg, key.NewBinding(key.WithKeys("/"))):
			// Enter filter mode — the shared FilterInput widget owns esc/enter.
			return m, m.filter.Start()
		case key.Matches(msg, key.NewBinding(key.WithKeys("esc"))):
			// Dismiss an applied filter (no other esc binding on this surface).
			if m.filter.Query() != "" {
				m.filter.Clear()
				m.rebuildFlatList()
			}
		}
	}

	return m, nil
}

func (m *ProjectTree) visibleHeight() int {
	help := m.helpLineCount()
	visible := m.height - help - m.filterLineCount()
	if visible < 1 {
		visible = 1
	}
	return visible
}

func (m *ProjectTree) rowIndexAt(screenY int) (int, bool) {
	if len(m.flatNodes) == 0 {
		return -1, false
	}
	help := m.helpLineCount()
	contentHeight := m.height - help
	if screenY < 0 || screenY >= contentHeight {
		return -1, false
	}
	// The filter status row occupies the first content line — clicks on it
	// land on no node.
	index := m.scrollOffset + screenY - m.filterLineCount()
	if index < 0 || index >= len(m.flatNodes) {
		return -1, false
	}
	return index, true
}

func (m *ProjectTree) moveCursor(delta int) {
	if len(m.flatNodes) == 0 {
		return
	}
	m.navVersion++

	newCursor := m.cursor + delta
	if newCursor < 0 {
		newCursor = 0
	}
	if newCursor >= len(m.flatNodes) {
		newCursor = len(m.flatNodes) - 1
	}
	m.cursor = newCursor
}

// SetSize sets the project tree size
func (m *ProjectTree) SetSize(width, height int) {
	if m.width == width && m.height == height {
		return
	}
	m.width = width
	m.height = height
	m.markContentDirty()
}

// Focus sets the focus state
func (m *ProjectTree) Focus() {
	if m.focused {
		return
	}
	m.focused = true
	m.markContentDirty()
}

// Blur removes focus
func (m *ProjectTree) Blur() {
	if !m.focused {
		return
	}
	m.focused = false
	// Exit filter-input mode on focus loss (the query stays applied)
	m.filter.ExitKeep()
	m.markContentDirty()
}

// Focused returns whether the tree is focused
func (m *ProjectTree) Focused() bool {
	return m.focused
}
