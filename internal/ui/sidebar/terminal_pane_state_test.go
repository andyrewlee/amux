package sidebar

import (
	"errors"
	"fmt"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/pty"
	"github.com/andyrewlee/amux/internal/tmux"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
	"github.com/andyrewlee/amux/internal/vterm"
)

// fakePane stands in for the pane tmux reports on: tests flip alt to move the
// hosted application in and out of the alternate screen, and err to make tmux
// fail. Not safe for concurrent use.
type fakePane struct {
	alt    bool
	err    error
	probes int
	opts   tmux.Options
}

func installFakePane(t *testing.T, pane *fakePane) {
	t.Helper()
	orig := ptyio.ProbeSessionFn
	ptyio.ProbeSessionFn = func(_ string, opts tmux.Options) (tmux.SessionProbe, error) {
		pane.probes++
		pane.opts = opts
		if pane.err != nil {
			return tmux.SessionProbe{}, pane.err
		}
		p := eligibleAttachProbe()
		p.PaneMeta.ModeState.AltScreen = pane.alt
		return p, nil
	}
	t.Cleanup(func() { ptyio.ProbeSessionFn = orig })
}

// reattachedAltTab reattaches a tab whose pane is showing a full-screen app,
// and returns it with the post-reattach refresh command not yet run.
func reattachedAltTab(t *testing.T) (*TerminalModel, *TerminalState, tea.Cmd) {
	t.Helper()
	m, ws, tabID, ts, epoch := attachAttemptFixture(t)
	m.focused = true
	m.tmuxOpts.ServerName = "amux-test-pane-state"
	result := reattachResult(ws, tabID, epoch, &pty.Terminal{})
	result.CaptureFullPane = true
	result.SnapshotCols, result.SnapshotRows = m.terminalContentSize()
	result.SnapshotModeState = tmux.PaneModeState{HasState: true, AltScreen: true}
	_, cmd := m.Update(result)
	return m, ts, cmd
}

func mustRun(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a pane state refresh command")
	}
	return cmd()
}

// expirePaneProbe ages the last attempt past the freshness window.
func expirePaneProbe(ts *TerminalState) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.paneProbe.attemptedAt = time.Now().Add(-2 * ptyio.PaneStateProbeFreshness)
}

// historyGrowth prints more lines than fit on screen and returns how many
// reached scrollback.
func historyGrowth(ts *TerminalState) int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	before := len(ts.VTerm.Scrollback)
	for i := 0; i < ts.VTerm.Height*2; i++ {
		ts.VTerm.Write([]byte(fmt.Sprintf("line %d\r\n", i)))
	}
	return len(ts.VTerm.Scrollback) - before
}

func wheelUp(m *TerminalModel) tea.Cmd {
	_, cmd := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	return cmd
}

// Reattaching while vim or less is open must not end history recording for
// good: once the app exits, the next scroll finds out and recording resumes.
func TestSidebarPaneState_RecordsAgainAfterLeavingAltScreen(t *testing.T) {
	pane := &fakePane{alt: true}
	installFakePane(t, pane)
	m, ts, cmd := reattachedAltTab(t)

	mustRun(t, cmd)
	if pane.opts.ServerName != "amux-test-pane-state" {
		t.Fatalf("probe used tmux server %q, want the model's own", pane.opts.ServerName)
	}
	if n := historyGrowth(ts); n != 0 {
		t.Fatalf("recorded %d lines of a full-screen app's repaint as history", n)
	}

	pane.alt = false
	expirePaneProbe(ts)
	mustRun(t, wheelUp(m))
	if n := historyGrowth(ts); n == 0 {
		t.Fatal("scrollback did not grow after the app left the alternate screen")
	}
}

// A history-only restore carries no screen state, so the reattach's own probe
// has to replace what the reused VTerm remembers from the last attachment.
func TestSidebarPaneState_ReattachWithoutSnapshotClearsOldFlag(t *testing.T) {
	installFakePane(t, &fakePane{})
	m, ws, tabID, ts, epoch := attachAttemptFixture(t)
	ts.VTerm = vterm.New(80, 24)
	ts.VTerm.SetPaneAlternateScreen(true)

	_, cmd := m.Update(reattachResult(ws, tabID, epoch, &pty.Terminal{}))
	mustRun(t, cmd)
	if historyGrowth(ts) == 0 {
		t.Fatal("the previous attachment's alternate-screen flag survived the reattach")
	}
}

func TestSidebarPaneState_StaleEpochResultIgnored(t *testing.T) {
	pane := &fakePane{}
	installFakePane(t, pane)
	m, ts, stale := reattachedAltTab(t)

	// The tab detaches and reattaches while the first probe is out.
	invalidateAttachAttempt(t, ts)
	epoch := beginAttachAttempt(t, ts)
	_, current := m.Update(reattachResult(m.workspace, m.getActiveTab().ID, epoch, &pty.Terminal{}))

	mustRun(t, stale)
	ts.mu.Lock()
	alt, inFlight := ts.VTerm.PaneAlternateScreen, ts.paneProbe.inFlight
	ts.mu.Unlock()
	if !alt {
		t.Fatal("a probe of the previous attachment changed the current one")
	}
	if !inFlight {
		t.Fatal("a stale result released the current probe's slot")
	}

	mustRun(t, current)
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.VTerm.PaneAlternateScreen {
		t.Fatal("the current attachment's probe did not apply")
	}
}

func TestSidebarPaneState_ProbesAreRateLimited(t *testing.T) {
	pane := &fakePane{err: errors.New("tmux busy")}
	installFakePane(t, pane)
	m, ts, cmd := reattachedAltTab(t)

	// Slower than the freshness window, but still running.
	expirePaneProbe(ts)
	if wheelUp(m) != nil {
		t.Fatal("a second probe started while one was in flight")
	}
	mustRun(t, cmd)
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp}); cmd != nil {
		t.Fatal("a failed probe must hold off the next one for the freshness window")
	}

	expirePaneProbe(ts)
	_, retry := m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	mustRun(t, retry)
	if pane.probes != 2 {
		t.Fatalf("probed %d times, want 2", pane.probes)
	}

	// A command that never ran must not hold the slot forever.
	expirePaneProbe(ts)
	if wheelUp(m) == nil {
		t.Fatal("expected a probe")
	}
	ts.mu.Lock()
	ts.paneProbe.attemptedAt = time.Now().Add(-2 * ptyio.ReattachStallTimeout)
	ts.mu.Unlock()
	if wheelUp(m) == nil {
		t.Fatal("a lost probe blocked every later one")
	}
}

// Discovering a full-screen app snaps a scrolled view to live. Nothing else may
// be about to redraw the pane, so the command has to say so.
func TestSidebarPaneState_SnapToLiveRequestsRedraw(t *testing.T) {
	pane := &fakePane{}
	installFakePane(t, pane)
	m, ts, cmd := reattachedAltTab(t)
	if msg := mustRun(t, cmd); msg != nil {
		t.Fatalf("nothing moved, yet the probe returned %T", msg)
	}
	historyGrowth(ts)

	pane.alt = true
	expirePaneProbe(ts)
	cmd = wheelUp(m)
	if !ts.VTerm.IsScrolled() {
		t.Fatal("fixture: the wheel did not scroll")
	}
	if msg, ok := mustRun(t, cmd).(SidebarTabWritten); !ok || !msg.RequestsRedraw() {
		t.Fatalf("the view snapped to live without a message to redraw it, got %+v", msg)
	}
	if ts.VTerm.IsScrolled() {
		t.Fatal("a full-screen app must not keep a scrolled local view")
	}
}
