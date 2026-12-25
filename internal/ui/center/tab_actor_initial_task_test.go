package center

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	appPty "github.com/andyrewlee/amux/internal/pty"
	"github.com/andyrewlee/amux/internal/testutil"
	"github.com/andyrewlee/amux/internal/vterm"
)

// TestInitialTaskSentAfterModeSet proves the readiness gate: the queued launch
// task is not sent while the agent has emitted no private-mode set (pre-TUI),
// and is sent exactly once — task + "\r" through the binding's input FIFO — on
// the first write pass after a DECSET lands.
func TestInitialTaskSentAfterModeSet(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "sent.txt")
	term, err := appPty.NewWithSize("cat >"+out, dir, nil, 24, 80)
	if err != nil {
		t.Fatalf("expected test PTY terminal: %v", err)
	}
	t.Cleanup(func() { _ = term.Close() })

	tab := &Tab{
		ID:        "tab-task",
		Assistant: "claude",
		Terminal:  vterm.New(80, 24),
		Agent:     &appPty.Agent{Terminal: term},
		Running:   true,
	}
	tab.pendingInitialTask = "fix the bug"

	m := &Model{}
	m.msgSink = func(tea.Msg) {}

	write := func(chunk []byte) {
		m.handleWriteOutput(tabEvent{
			tab:            tab,
			tabID:          tab.ID,
			workspaceID:    "ws",
			output:         chunk,
			filteredOutput: chunk,
		})
	}

	// Plain output before any mode set: task must NOT send — assert-absent
	// for the window, fail-fast if it arrives early.
	write([]byte("still booting\r\n"))
	testutil.Consistently(t, 200*time.Millisecond, 10*time.Millisecond, func() string {
		if b, _ := os.ReadFile(out); len(b) != 0 {
			return "task sent before readiness: " + string(b)
		}
		return ""
	})

	// A DECSET (mouse reporting) marks the TUI input loop live.
	write([]byte("\x1b[?1000h"))
	testutil.Eventually(t, testutil.FinishTimeout, 20*time.Millisecond, func() bool {
		b, _ := os.ReadFile(out)
		return string(b) == "fix the bug\n"
	}, "task never sent after mode set")

	// Second write: task cleared, nothing re-sent.
	write([]byte("\x1b[?1006h more\r\n"))
	testutil.Consistently(t, 150*time.Millisecond, 10*time.Millisecond, func() string {
		if b, _ := os.ReadFile(out); string(b) != "fix the bug\n" {
			return "task re-sent: " + string(b)
		}
		return ""
	})
}

// TestInitialTaskAssignedOnFreshLaunch proves the launch task survives the
// fresh-tab path, not only the reuse/reattach path — otherwise a first launch
// would silently drop the queued instruction before the actor can send it.
func TestInitialTaskAssignedOnFreshLaunch(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())

	_ = m.handlePtyTabCreated(ptyTabCreateResult{
		Workspace: ws,
		Assistant: "claude",
		Agent:     &appPty.Agent{Session: "sess-fresh-task"},
		TabID:     TabID("tab-fresh-task"),
		Task:      "fix the bug",
		Activate:  true,
	})

	tabs := m.tabs.ByWorkspace[wsID]
	if len(tabs) != 1 {
		t.Fatalf("expected one tab after fresh create, got %d", len(tabs))
	}
	if got := tabs[0].pendingInitialTask; got != "fix the bug" {
		t.Fatalf("fresh launch dropped the initial task: pendingInitialTask=%q", got)
	}
}

// TestInitialTaskClearedOnDetach proves a queued task cannot leak into a
// reattach: markDetachedLocked drops it before a new agent could see it.
func TestInitialTaskClearedOnDetach(t *testing.T) {
	tab := &Tab{Terminal: vterm.New(80, 24)}
	tab.pendingInitialTask = "stale task"
	tab.mu.Lock()
	tab.markDetachedLocked()
	tab.mu.Unlock()
	if tab.pendingInitialTask != "" {
		t.Fatal("detach left a pending initial task")
	}
}

// TestInitialTaskNotSentWithoutModes pins the conservative half: an agent that
// never emits a private-mode set never receives the task (no fake readiness).
func TestInitialTaskNotSentWithoutModes(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "sent.txt")
	term, err := appPty.NewWithSize("cat >"+out, dir, nil, 24, 80)
	if err != nil {
		t.Fatalf("expected test PTY terminal: %v", err)
	}
	t.Cleanup(func() { _ = term.Close() })

	tab := &Tab{
		ID:       "tab-nomodes",
		Terminal: vterm.New(80, 24),
		Agent:    &appPty.Agent{Terminal: term},
		Running:  true,
	}
	tab.pendingInitialTask = "never sent"

	m := &Model{}
	m.msgSink = func(tea.Msg) {}

	m.handleWriteOutput(tabEvent{
		tab:            tab,
		tabID:          tab.ID,
		workspaceID:    "ws",
		output:         []byte("plain line\r\n"),
		filteredOutput: []byte("plain line\r\n"),
	})
	testutil.Consistently(t, 150*time.Millisecond, 10*time.Millisecond, func() string {
		if b, _ := os.ReadFile(out); len(b) != 0 {
			return "task sent with no readiness signal: " + string(b)
		}
		return ""
	})
	if tab.pendingInitialTask != "never sent" {
		t.Fatal("task cleared without a send")
	}
}
