package sidebar

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
)

// fakeDirEntry is a minimal os.DirEntry for injected readDir fixtures.
type fakeDirEntry struct {
	name string
	dir  bool
}

func (f fakeDirEntry) Name() string { return f.name }
func (f fakeDirEntry) IsDir() bool  { return f.dir }
func (f fakeDirEntry) Type() fs.FileMode {
	if f.dir {
		return fs.ModeDir
	}
	return 0
}
func (f fakeDirEntry) Info() (fs.FileInfo, error) { return nil, errors.New("fake entry") }

// gatedReadDir is a deterministic readDir seam: every call is recorded, and a
// call whose path has an entry in gates blocks until that channel is closed,
// so tests can hold a directory read open while they inspect pending state
// and can order completions precisely without sleeps.
type gatedReadDir struct {
	mu             sync.Mutex
	calls          []string
	inflight       int
	maxInflight    int
	inflightByPath map[string]int
	gates          map[string]chan struct{}
	listing        map[string][]os.DirEntry
	errs           map[string]error
}

func (g *gatedReadDir) read(path string) ([]os.DirEntry, error) {
	g.mu.Lock()
	g.calls = append(g.calls, path)
	g.inflight++
	if g.inflightByPath == nil {
		g.inflightByPath = map[string]int{}
	}
	g.inflightByPath[path]++
	if g.inflight > g.maxInflight {
		g.maxInflight = g.inflight
	}
	gate := g.gates[path]
	g.mu.Unlock()

	if gate != nil {
		<-gate
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.inflight--
	g.inflightByPath[path]--
	if g.inflightByPath[path] == 0 {
		delete(g.inflightByPath, path)
	}
	return g.listing[path], g.errs[path]
}

// inflightCount reports how many readDir calls are blocked right now.
func (g *gatedReadDir) inflightCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inflight
}

// inflightPaths reports which readDir calls are still in flight, for failure
// diagnostics. Path order is nondeterministic.
func (g *gatedReadDir) inflightPaths() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var paths []string
	for p := range g.inflightByPath {
		paths = append(paths, filepath.Base(p))
	}
	return paths
}

func (g *gatedReadDir) callCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

func (g *gatedReadDir) called(path string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if c == path {
			return true
		}
	}
	return false
}

func (g *gatedReadDir) release(path string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ch, ok := g.gates[path]; ok && ch != nil {
		close(ch)
		g.gates[path] = nil
	}
}

// runCmdAsync executes a command on a goroutine and yields whatever it
// produces: for a single dispatched job the SafeBatch collapses to the leaf,
// so the channel yields the result message itself; for multiple jobs it
// yields a BatchMsg of not-yet-run leaves.
func runCmdAsync(cmd tea.Cmd) <-chan tea.Msg {
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	return ch
}

// deliver feeds one message through Update and synchronously drains any
// follow-up commands the model produced (they must not hit gated paths).
func deliver(t *testing.T, m *ProjectTree, msg tea.Msg) {
	t.Helper()
	_, follow := m.Update(msg)
	pumpTree(t, m, follow)
}

// drainAsync runs cmd on a goroutine, delivers its message(s) — recursing
// into BatchMsg leaves — and pumps follow-ups. Safe only when no gated read
// stays closed.
func drainAsync(t *testing.T, m *ProjectTree, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	msg := <-runCmdAsync(cmd)
	if batch, ok := msg.(tea.BatchMsg); ok {
		chans := make([]<-chan tea.Msg, 0, len(batch))
		for _, leaf := range batch {
			chans = append(chans, runCmdAsync(leaf))
		}
		for _, ch := range chans {
			deliver(t, m, <-ch)
		}
		return
	}
	deliver(t, m, msg)
}

// wsFor builds a workspace rooted at path.
func wsFor(path string) *data.Workspace {
	return data.NewWorkspace("ws", "ws", "main", filepath.Dir(path), path)
}

// gatedTree builds a tree whose readDir is the fixture.
func gatedTree(g *gatedReadDir) *ProjectTree {
	m := NewProjectTree()
	m.readDir = g.read
	return m
}
