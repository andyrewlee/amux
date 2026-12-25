package sidebar

import (
	"errors"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/pty"
	"github.com/andyrewlee/amux/internal/testutil"
	"github.com/andyrewlee/amux/internal/tmux"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
)

// restartFixture returns a model whose active tab can be restarted, with every
// tmux call replaced: kill runs as given, and the attach fails after recording
// itself in calls.
func restartFixture(t *testing.T, calls *[]string, kill func(string, tmux.Options) error) (*TerminalModel, *TerminalState) {
	t.Helper()
	restoreAttachSeams(t)
	oldKill := ptyio.KillSessionFn
	ptyio.KillSessionFn = kill
	t.Cleanup(func() { ptyio.KillSessionFn = oldKill })
	ensureTmuxAvailableFn = func() error { return nil }
	newPTYWithSizeFn = func(string, string, []string, uint16, uint16) (*pty.Terminal, error) {
		*calls = append(*calls, "attach")
		return nil, errors.New("no client in this test")
	}

	m := NewTerminalModel()
	ws := data.NewWorkspace("ws", "main", "main", "/repo/ws", "/repo/ws")
	ts := &TerminalState{SessionName: "amux-restart-victim", tab: tabDetachedAuto}
	registerActiveTab(m, ws, &TerminalTab{ID: generateTerminalTabID(), State: ts})
	return m, ts
}

func TestRestartActiveTab_KillsOffUpdateBeforeAttach(t *testing.T) {
	var calls []string
	release := make(chan struct{})
	m, _ := restartFixture(t, &calls, func(string, tmux.Options) error {
		<-release
		calls = append(calls, "kill")
		return nil
	})

	returned := make(chan tea.Cmd, 1)
	go func() { returned <- m.RestartActiveTab() }()
	var cmd tea.Cmd
	select {
	case cmd = <-returned:
	case <-time.After(testutil.FinishTimeout):
		close(release)
		t.Fatal("RestartActiveTab waited for tmux to kill the session")
	}
	if cmd == nil {
		t.Fatal("expected a restart command")
	}

	close(release)
	cmd()
	if want := []string{"kill", "attach"}; !slices.Equal(calls, want) {
		t.Fatalf("restart ran %v, want %v", calls, want)
	}
}

// The kill is deferred, so by the time it runs the tab may have been detached
// and its session attached again. That session is no longer the restart's.
func TestRestartActiveTab_SupersededRestartKeepsSession(t *testing.T) {
	var calls []string
	m, ts := restartFixture(t, &calls, func(string, tmux.Options) error {
		calls = append(calls, "kill")
		return nil
	})
	cmd := m.RestartActiveTab()
	m.detachState(ts, true)
	beginAttachAttempt(t, ts)

	if msg := cmd(); msg != nil {
		t.Fatalf("a superseded restart reported %T", msg)
	}
	if len(calls) != 0 {
		t.Fatalf("a superseded restart still ran %v", calls)
	}
}
