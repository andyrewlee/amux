package app

import (
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/ui/center"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
	"github.com/andyrewlee/amux/internal/ui/sidebar"
)

// --- handleSpinnerTick -------------------------------------------------------

func TestHandleSpinnerTick_NoPendingWorkIsQuiet(t *testing.T) {
	ws := ptyTestWorkspace()
	app := &App{
		center:       newPTYTestCenter(t, ws),
		dashboard:    dashboard.New(),
		tmuxActivity: newTmuxActivityState(),
	}

	// With nothing creating or deleting, the dashboard ignores the tick and
	// StartSpinnerIfNeeded reports nothing to start: no commands are emitted.
	cmds := app.handleSpinnerTick(dashboard.SpinnerTickMsg{})
	if len(cmds) != 0 {
		t.Fatalf("expected no commands when idle, got %d", len(cmds))
	}
}

func TestHandleSpinnerTick_PendingWorkSchedulesNextTick(t *testing.T) {
	ws := ptyTestWorkspace()
	dash := dashboard.New()
	// Marking a workspace as creating arms the spinner; the next tick must be
	// rescheduled by handleSpinnerTick via dashboard.Update.
	creating := data.NewWorkspace("creating", "main", "main", "/repo", "/repo")
	dash.SetWorkspaceCreating(creating, true)

	app := &App{
		center:       newPTYTestCenter(t, ws),
		dashboard:    dash,
		tmuxActivity: newTmuxActivityState(),
	}

	cmds := app.handleSpinnerTick(dashboard.SpinnerTickMsg{})
	if len(cmds) == 0 {
		t.Fatal("expected at least one command while a workspace is creating")
	}

	// The rescheduled command must yield another SpinnerTickMsg.
	var sawTick bool
	for _, cmd := range cmds {
		if cmd == nil {
			continue
		}
		if _, ok := cmd().(dashboard.SpinnerTickMsg); ok {
			sawTick = true
		}
	}
	if !sawTick {
		t.Fatal("expected a follow-up SpinnerTickMsg command to be scheduled")
	}
	if app.dashboard == nil {
		t.Fatal("expected App.dashboard to remain set after Update")
	}
}

// --- handlePTYWatchdogTick ---------------------------------------------------

func TestHandlePTYWatchdogTick_AlwaysReschedules(t *testing.T) {
	ws := ptyTestWorkspace()
	app := &App{
		center:          newPTYTestCenter(t, ws),
		sidebarTerminal: sidebar.NewTerminalModel(),
		dashboard:       dashboard.New(),
		tmuxActivity:    newTmuxActivityState(),
	}

	// With no PTY readers to start, both StartPTYReaders calls return nil, so
	// the only command is the watchdog reschedule. We assert the command is
	// present without invoking it: the SafeTick uses a real 5s timer, and the
	// reschedule's PTYWatchdogTick payload is already covered by the
	// startPTYWatchdog test in app_init_more_test.go.
	cmds := app.handlePTYWatchdogTick()
	if len(cmds) != 1 {
		t.Fatalf("expected exactly the watchdog reschedule command, got %d", len(cmds))
	}
	if cmds[0] == nil {
		t.Fatal("expected a non-nil watchdog command")
	}
}

// The tick's real job is the sweeps, not the rearm: a dropped sweep call
// (center reader restart, center/sidebar stalled-reattach release,
// dashboard activity sync) would leave every assertion in the reschedule
// tests green while tabs wedge. Each effect is asserted through its own
// observable surface so the wiring cannot silently rot.
func TestHandlePTYWatchdogTick_RunsEverySweep(t *testing.T) {
	ws := ptyTestWorkspace()
	centerModel := newPTYTestCenter(t, ws)

	// Center stalled reattach: an InFlight lock stamped past the stall
	// timeout on a stopped tab — the sweep must release it.
	stalledTab := &center.Tab{
		ID:        center.TabID("tab-stalled"),
		Name:      "claude",
		Assistant: "claude",
		Workspace: ws,
		Running:   false,
		Reattach: ptyio.ReattachGuard{
			InFlight:  true,
			StartedAt: time.Now().Add(-2 * ptyio.ReattachStallTimeout),
		},
	}
	centerModel.AddTab(stalledTab)

	// Sidebar stalled reattach: same state, injected through the model's
	// test seam (the tabs map is unexported); the release counter is the
	// externally visible proof.
	sidebarModel := sidebar.NewTerminalModel()
	sidebarModel.AddTerminalForHarness(ws)
	sidebarModel.StallReattachForTest(ws)

	dash := dashboard.New()
	app := &App{
		center:          centerModel,
		sidebarTerminal: sidebarModel,
		dashboard:       dash,
		tmuxActivity:    newTmuxActivityState(),
	}
	// A settled scan with active workspaces must land on the dashboard:
	// SetActiveWorkspaces dirties content, so ContentVersion advancing is
	// the observable half of syncActiveWorkspacesToDashboard.
	app.tmuxActivity.settled = true
	app.tmuxActivity.activeWorkspaceIDs[string(ws.ID())] = true
	dashVersionBefore := dash.ContentVersion()

	cmds := app.handlePTYWatchdogTick()

	if stalledTab.Reattach.InFlight {
		t.Fatal("center sweep did not run: stalled reattach lock still held")
	}
	if got := sidebarModel.StalledReattachReleases(); got != 1 {
		t.Fatalf("sidebar sweep did not run: stalled releases = %d, want 1", got)
	}
	if dash.ContentVersion() == dashVersionBefore {
		t.Fatal("dashboard sync did not run: content version unchanged after activity landed")
	}
	// The rearm still rides along.
	if len(cmds) == 0 {
		t.Fatal("expected at least the watchdog reschedule command")
	}
}

func TestHandlePTYWatchdogTick_NilComponentsStillReschedule(t *testing.T) {
	// Guard the nil-checks: a partially-initialized App must not panic and must
	// still reschedule the watchdog.
	app := &App{
		dashboard:    dashboard.New(),
		tmuxActivity: newTmuxActivityState(),
	}

	cmds := app.handlePTYWatchdogTick()
	if len(cmds) != 1 {
		t.Fatalf("expected only the watchdog reschedule with nil panes, got %d", len(cmds))
	}
	if cmds[0] == nil {
		t.Fatal("expected a non-nil watchdog command even with nil panes")
	}
}
