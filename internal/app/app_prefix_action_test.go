package app

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/common"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
	"github.com/andyrewlee/amux/internal/ui/layout"
)

func TestMatchingPrefixCommands_IncludesUnavailableActionsForExecutionFallback(t *testing.T) {
	h := newCenterHarness(nil, HarnessOptions{
		Width:  120,
		Height: 24,
		Tabs:   0,
	})
	app := h.app

	matches := app.matchingPrefixCommands([]string{"t"})
	if len(matches) == 0 {
		t.Fatal("expected raw prefix matcher to keep tab actions available for typed execution")
	}
}

func TestRunPrefixAction_AddProject(t *testing.T) {
	app, _, _ := newPrefixTestApp(t)

	cmd := app.runPrefixAction("add_project")
	if cmd == nil {
		t.Fatal("expected add_project to return command")
	}
	msg := cmd()
	if _, ok := msg.(messages.ShowAddProjectDialog); !ok {
		t.Fatalf("expected ShowAddProjectDialog message, got %T", msg)
	}
}

func TestRunPrefixAction_OpenSettings(t *testing.T) {
	app, _, _ := newPrefixTestApp(t)

	cmd := app.runPrefixAction("open_settings")
	if cmd == nil {
		t.Fatal("expected open_settings to return command")
	}
	msg := cmd()
	if _, ok := msg.(messages.ShowSettingsDialog); !ok {
		t.Fatalf("expected ShowSettingsDialog message, got %T", msg)
	}
}

func TestRunPrefixAction_DeleteWorkspaceRequiresSelection(t *testing.T) {
	app, ws, _ := newPrefixTestApp(t)

	if cmd := app.runPrefixAction("delete_workspace"); cmd != nil {
		t.Fatal("expected nil command when no workspace/project selection exists")
	}

	project := &data.Project{Name: "p", Path: "/repo/ws"}
	app.activeProject = project
	app.activeWorkspace = ws
	cmd := app.runPrefixAction("delete_workspace")
	if cmd == nil {
		t.Fatal("expected delete_workspace command when selection exists")
	}
	result := cmd()
	msg, ok := result.(messages.ShowDeleteWorkspaceDialog)
	if !ok {
		t.Fatalf("expected ShowDeleteWorkspaceDialog message, got %T", result)
	}
	if msg.Project != project || msg.Workspace != ws {
		t.Fatalf("unexpected delete payload: %+v", msg)
	}
}

func TestHandlePrefixScrollsFocusedCenterTerminal(t *testing.T) {
	app, tab := newScrollableCenterWheelHarness(t)
	before, _ := tab.Terminal.GetScrollInfo()

	status, cmd := app.handlePrefixCommand(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if status != prefixMatchComplete {
		t.Fatalf("expected prefix d to complete, got %v", status)
	}
	if cmd != nil {
		t.Fatalf("expected prefix d center scroll to be synchronous, got %v", cmd)
	}
	afterDown, _ := tab.Terminal.GetScrollInfo()
	if afterDown >= before {
		t.Fatalf("expected prefix d to scroll toward bottom, before=%d after=%d", before, afterDown)
	}

	app.prefixSequence = nil
	status, cmd = app.handlePrefixCommand(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if status != prefixMatchComplete {
		t.Fatalf("expected prefix u to complete, got %v", status)
	}
	if cmd != nil {
		t.Fatalf("expected prefix u center scroll to be synchronous, got %v", cmd)
	}
	afterUp, _ := tab.Terminal.GetScrollInfo()
	if afterUp <= afterDown {
		t.Fatalf("expected prefix u to scroll up into history, afterDown=%d afterUp=%d", afterDown, afterUp)
	}
}

func TestHandlePrefixDDeletesWorkspaceOutsideCenterTerminal(t *testing.T) {
	app, ws, _ := newPrefixTestApp(t)
	project := &data.Project{Name: "p", Path: "/repo/ws"}
	app.activeProject = project
	app.activeWorkspace = ws
	app.focusedPane = messages.PaneDashboard

	status, cmd := app.handlePrefixCommand(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if status != prefixMatchComplete {
		t.Fatalf("expected prefix d to complete, got %v", status)
	}
	if cmd == nil {
		t.Fatal("expected prefix d outside center terminal to return delete command")
	}
	msg := cmd()
	if _, ok := msg.(messages.ShowDeleteWorkspaceDialog); !ok {
		t.Fatalf("expected ShowDeleteWorkspaceDialog from prefix d, got %T", msg)
	}
}

func TestRunPrefixAction_FocusLeftPartialApp_NoPanic(t *testing.T) {
	app, _, _ := newPrefixTestApp(t)
	app.focusedPane = messages.PaneCenter

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("focus_left should not panic on partial app: %v", r)
		}
	}()

	cmd := app.runPrefixAction("focus_left")
	if cmd != nil {
		t.Fatalf("expected nil follow-up command, got %v", cmd)
	}
	if app.focusedPane != messages.PaneDashboard {
		t.Fatalf("expected focused pane dashboard, got %v", app.focusedPane)
	}
}

func TestRunPrefixAction_FocusRightPartialApp_NoPanic(t *testing.T) {
	app, _, _ := newPrefixTestApp(t)
	app.focusedPane = messages.PaneDashboard
	app.layout = layout.NewManager()
	app.layout.Resize(140, 40) // Ensures center pane is visible.

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("focus_right should not panic on partial app: %v", r)
		}
	}()

	_ = app.runPrefixAction("focus_right")
	if app.focusedPane != messages.PaneCenter {
		t.Fatalf("expected focused pane center, got %v", app.focusedPane)
	}
}

// TestRunPrefixAction_NextAttention covers the 'n' action's two branches:
// nil-dashboard safety, and the no-attention toast when the dashboard has no
// done badges.
func TestRunPrefixAction_NextAttention(t *testing.T) {
	app, _, _ := newPrefixTestApp(t)
	app.toast = common.NewToastModel()

	if cmd := app.runPrefixAction("next_attention"); cmd != nil {
		t.Fatalf("nil dashboard should no-op, got %v", cmd)
	}

	app.dashboard = dashboard.New()
	app.dashboard.SetSize(30, 20)
	cmd := app.runPrefixAction("next_attention")
	if cmd == nil {
		t.Fatal("expected the no-attention toast cmd")
	}
	if view := ansi.Strip(app.toast.View()); !strings.Contains(view, "No workspaces need attention") {
		t.Fatalf("toast = %q, want the no-attention info", view)
	}
}
