package sidebar

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
)

// ptyOutput delivers one chunk of output and returns the handler's command.
func ptyOutput(m *TerminalModel, ts *TerminalState) tea.Cmd {
	ts.mu.Lock()
	gen := ts.ReaderGen
	ts.mu.Unlock()
	_, cmd := m.Update(messages.SidebarPTYOutput{
		WorkspaceID: m.workspaceID(), TabID: string(m.getActiveTab().ID), Gen: gen, Data: []byte("x"),
	})
	return cmd
}

// holdFlush marks a flush as already scheduled, so the only command output can
// still produce is a pane state probe.
func holdFlush(ts *TerminalState) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.FlushScheduled = true
}

func stubPaneProbeSleep(t *testing.T, sleep func(time.Duration)) {
	t.Helper()
	orig := paneProbeSleep
	paneProbeSleep = sleep
	t.Cleanup(func() { paneProbeSleep = orig })
}

// Quitting vim and running a command, without ever touching the scroll wheel,
// is the ordinary case: the output itself has to resume recording.
func TestSidebarPaneState_OutputAloneResumesRecording(t *testing.T) {
	pane := &fakePane{alt: true}
	installFakePane(t, pane)
	m, ts, cmd := reattachedAltTab(t)
	mustRun(t, cmd)

	pane.alt = false
	expirePaneProbe(ts)
	batch, ok := mustRun(t, ptyOutput(m, ts)).(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("want the flush and the probe batched, got %#v", batch)
	}
	flushed := false
	for _, c := range batch {
		if _, isFlush := c().(messages.SidebarPTYFlush); isFlush {
			flushed = true
		}
	}
	if !flushed {
		t.Fatal("the probe displaced the flush")
	}
	if historyGrowth(ts) == 0 {
		t.Fatal("scrollback did not grow after output with no scroll gesture")
	}
}

func TestSidebarPaneState_OutputOnPrimaryScreenNeverProbes(t *testing.T) {
	pane := &fakePane{}
	installFakePane(t, pane)
	m, ts, cmd := reattachedAltTab(t)
	mustRun(t, cmd)
	holdFlush(ts)

	before := pane.probes
	expirePaneProbe(ts)
	if ptyOutput(m, ts) != nil {
		t.Fatal("output on the primary screen scheduled a probe")
	}
	if pane.probes != before {
		t.Fatal("output on the primary screen probed tmux")
	}
}

func TestSidebarPaneState_SustainedOutputProbesOncePerWindow(t *testing.T) {
	pane := &fakePane{alt: true}
	installFakePane(t, pane)
	stubPaneProbeSleep(t, func(time.Duration) {})
	m, ts, cmd := reattachedAltTab(t)
	mustRun(t, cmd)
	holdFlush(ts)

	var trailing []tea.Cmd
	for window := 1; window <= 3; window++ {
		expirePaneProbe(ts)
		before := pane.probes
		mustRun(t, ptyOutput(m, ts))
		// The previous window's trailing probe wakes to find itself covered.
		for _, c := range trailing {
			c()
		}
		trailing = nil
		for i := 0; i < 50; i++ {
			if c := ptyOutput(m, ts); c != nil {
				trailing = append(trailing, c)
			}
		}
		if got := pane.probes - before; got != 1 {
			t.Fatalf("window %d: probed %d times, want 1", window, got)
		}
		if len(trailing) != 1 {
			t.Fatalf("window %d: scheduled %d trailing probes, want 1", window, len(trailing))
		}
	}
}

// The app's last output can land just after a probe, with silence to follow.
func TestSidebarPaneState_TrailingProbeFiresOnce(t *testing.T) {
	pane := &fakePane{alt: true}
	installFakePane(t, pane)
	m, ts, cmd := reattachedAltTab(t)
	mustRun(t, cmd)
	holdFlush(ts)
	var slept []time.Duration
	stubPaneProbeSleep(t, func(d time.Duration) {
		slept = append(slept, d)
		expirePaneProbe(ts)
	})

	pane.alt = false
	before := pane.probes
	trailing := ptyOutput(m, ts)
	mustRun(t, trailing)
	if got := pane.probes - before; got != 1 {
		t.Fatalf("trailing probe ran %d times, want 1", got)
	}
	if len(slept) != 1 || slept[0] <= 0 || slept[0] > ptyio.PaneStateProbeFreshness {
		t.Fatalf("slept %v, want once for what was left of the window", slept)
	}
	if historyGrowth(ts) == 0 {
		t.Fatal("scrollback did not grow after the trailing probe")
	}
	if ptyOutput(m, ts) != nil || pane.probes-before != 1 {
		t.Fatal("probing went on after the app left the alternate screen")
	}
}

func TestSidebarPaneState_TrailingProbeDroppedByDetach(t *testing.T) {
	pane := &fakePane{alt: true}
	installFakePane(t, pane)
	m, ts, cmd := reattachedAltTab(t)
	mustRun(t, cmd)
	holdFlush(ts)
	stubPaneProbeSleep(t, func(time.Duration) { expirePaneProbe(ts) })

	before := pane.probes
	trailing := ptyOutput(m, ts)
	m.detachState(ts, true)
	mustRun(t, trailing)
	if pane.probes != before {
		t.Fatal("the trailing probe outlived its attachment")
	}
}

// Output during a probe may be newer than what that probe read, so its trailing
// probe has to outlast it however slow it is.
func TestSidebarPaneState_TrailingProbeWaitsForSlowProbe(t *testing.T) {
	pane := &fakePane{alt: true}
	installFakePane(t, pane)
	m, ts, slow := reattachedAltTab(t)
	holdFlush(ts)
	sleeps := 0
	stubPaneProbeSleep(t, func(time.Duration) {
		sleeps++
		switch sleeps {
		case 1:
			expirePaneProbe(ts) // a window has passed, still no answer
		case 2:
			slow() // answers now, with the state from before the app left
			pane.alt = false
		default:
			expirePaneProbe(ts)
		}
	})

	mustRun(t, ptyOutput(m, ts))
	if sleeps != 3 || pane.probes != 2 {
		t.Fatalf("slept %d times and probed %d, want 3 and 2", sleeps, pane.probes)
	}
	if historyGrowth(ts) == 0 {
		t.Fatal("scrollback did not grow after the trailing probe")
	}
}
