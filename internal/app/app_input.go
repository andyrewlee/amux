package app

import (
	"fmt"
	"reflect"
	"runtime/debug"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/perf"
	"github.com/andyrewlee/amux/internal/ui/center"
	"github.com/andyrewlee/amux/internal/ui/common"
	"github.com/andyrewlee/amux/internal/ui/sidebar"
)

// Update handles all messages with panic recovery.
func (a *App) Update(msg tea.Msg) (model tea.Model, cmd tea.Cmd) {
	if frameInvalidatedBy(msg) {
		a.renderCache.frame.invalidate()
	}
	defer func() {
		if r := recover(); r != nil {
			wsID := "none"
			if a.activeWorkspace != nil {
				wsID = string(a.activeWorkspace.ID())
			}
			logging.Error("panic in app.Update (msg=%T, workspace=%s): %v\n%s", msg, wsID, r, debug.Stack())
			a.err = fmt.Errorf("internal error: %v", r)
			a.renderCache.frame.invalidate()
			a.resetAdvisoryLatchesAfterPanic()
			model = a
			// Periodic handlers re-arm their chain only in tail position, so
			// the panic discarded that arm — restart the chain this msg
			// drives. Non-periodic messages map to nil and keep the original
			// drop-everything semantics.
			cmd = a.rearmCmdForPanic(msg)
		}
	}()
	model, cmd = a.update(msg)
	cmd = common.SafeBatch(cmd, a.drainPendingOverlayOpens())
	return model, cmd
}

// frameInvalidatedBy identifies messages whose Update work may change the
// composed frame directly. Raw PTY output only buffers bytes, and PTY flushes
// are covered by the active vterm versions in the full-frame cache key.
// PTYCursorRefresh only recomputes the active chat tab's time-windowed cursor
// policy — the ActivityVersion bits it can flip (local-input window,
// cursor-trust window) are part of that key, so its expiry drifts the key
// exactly like a flush does. Keeping these high-frequency messages
// render-neutral prevents inactive tabs and flush scheduling from rebuilding
// an unchanged screen. A sidebar write completion only drains a clipboard
// payload; what it wrote is covered by the sidebar version in that key. The
// same type doubles as an explicit redraw request, which must invalidate.
func frameInvalidatedBy(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case sidebar.SidebarTabWritten:
		return msg.RequestsRedraw()
	case center.PTYOutput, center.PTYFlush, center.PTYCursorRefresh,
		center.ActivityTagFlushDue,
		messages.SidebarPTYOutput, messages.SidebarPTYFlush:
		return false
	default:
		return true
	}
}

func (a *App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer perf.Time("update")()
	var cmds []tea.Cmd
	// Keep focus flags synchronized in Update (not View) so rendering remains
	// side-effect free while still enforcing single-pane cursor ownership.
	a.syncPaneFocusFlags()

	// Overlay/dialog input guards consume the message before the main routing.
	if res, consumed := a.handlePreSwitchInput(msg, &cmds); consumed {
		return a, res
	}

	if a.updateTabMsg(msg, &cmds) {
		return a, common.SafeBatch(cmds...)
	}
	if a.updateTmuxMsg(msg, &cmds) {
		return a, common.SafeBatch(cmds...)
	}
	if a.updateWorkspaceLifecycleMsg(msg, &cmds) {
		return a, common.SafeBatch(cmds...)
	}
	if a.updateDialogShowMsg(msg, &cmds) {
		return a, common.SafeBatch(cmds...)
	}
	if a.updateUpgradeMsg(msg, &cmds) {
		return a, common.SafeBatch(cmds...)
	}

	switch msg := msg.(type) {
	case tea.KeyboardEnhancementsMsg:
		a.handleKeyboardEnhancements(msg)

	case tea.WindowSizeMsg:
		a.handleWindowSize(msg)

	case tea.MouseClickMsg, tea.MouseWheelMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
		if cmd := a.handleMouseMsg(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case tea.PasteMsg:
		if cmd := a.handlePaste(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case prefixTimeoutMsg:
		a.handlePrefixTimeout(msg)

	case tea.KeyPressMsg:
		if cmd := a.handleKeyPress(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case center.PTYOutput, center.PTYFlush, center.PTYStopped:
		if cmd := a.handlePTYMessages(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// syncActiveWorkspacesToDashboard is deliberately absent here: its
		// inputs (tmuxActivity.activeWorkspaceIDs/agentStates) are mutated
		// only by activity-result and lifecycle handlers, which all publish
		// themselves — a per-PTY-message republish could only rebuild
		// identical maps at output rate.
		if startCmd := a.dashboard.StartSpinnerIfNeeded(); startCmd != nil {
			cmds = append(cmds, startCmd)
		}

	case messages.Toast:
		cmds = append(cmds, a.showToast(msg))

	case frameCoalesceKick:
		// Arrival alone re-runs View(), which rebuilds the frame now that the
		// coalesce window has expired. Nothing to mutate here.

	case messages.SidebarPTYOutput, messages.SidebarPTYFlush, messages.SidebarPTYStopped, messages.SidebarPTYRestart, sidebar.SidebarTerminalCreated, sidebar.SidebarTerminalCreateFailed, sidebar.SidebarTerminalReattachResult, sidebar.SidebarTerminalReattachFailed, sidebar.SidebarTabWritten, sidebar.SidebarInputFailed, messages.SidebarSelectionScrollTick:
		if cmd := a.handleSidebarPTYMessages(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case messages.OpenFileInVim:
		if cmd := a.handleOpenFileInVim(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case messages.BranchChangesLoaded, messages.AheadBehindLoaded, sidebar.ProjectTreeDirectoryLoaded:
		// Branch-vs-base list / ahead-behind badge / project-tree directory
		// read results: route back into the sidebar regardless of focus or
		// which of its tabs is active (see TabbedSidebar.Update's
		// special-cases for these background result types).
		if a.sidebar != nil {
			newSidebar, cmd := a.sidebar.Update(msg)
			a.sidebar = newSidebar
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

	case messages.TabSessionStatus:
		// Produced by the tmux session sync, consumed only by the center
		// model — routed explicitly so it does not hide in the default sink.
		newCenter, cmd := a.center.Update(msg)
		a.center = newCenter
		if cmd != nil {
			cmds = append(cmds, cmd)
		}

	case messages.Error:
		if cmd := a.handleErrorMessage(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	default:
		// Center's internal result types (PTY tab lifecycle, tab-actor, and
		// the embedded diff/commit viewer's) bubble up to the pump and
		// legitimately re-enter through here. A type from any other package
		// landing in this sink means a dispatch case is missing — make it
		// visible instead of silently degrading into the center pane.
		if unroutedMessageToCenter(msg) {
			logging.Debug("unrouted message type %T forwarded to center", msg)
		}
		newCenter, cmd := a.center.Update(msg)
		a.center = newCenter
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}

	return a, common.SafeBatch(cmds...)
}

// showToast routes a Toast message to the matching toast severity.
func (a *App) showToast(msg messages.Toast) tea.Cmd {
	switch msg.Level {
	case messages.ToastSuccess:
		return a.toast.ShowSuccess(msg.Message)
	case messages.ToastError:
		return a.toast.ShowError(msg.Message)
	case messages.ToastWarning:
		return a.toast.ShowWarning(msg.Message)
	default:
		return a.toast.ShowInfo(msg.Message)
	}
}

func (a *App) handleTabDetached(msg messages.TabDetached) tea.Cmd {
	if msg.WorkspaceID != "" {
		return a.persistWorkspaceTabs(msg.WorkspaceID)
	}
	return a.persistActiveWorkspaceTabs()
}

// unroutedMessageToCenter reports whether msg's type is declared outside the
// packages whose internal messages legitimately round-trip through the
// dispatch's default case: center's own result types and the embedded
// diff/commit viewer's. Anything else reaching the sink is an unrouted
// cross-boundary type — visible in the debug log instead of silently ignored.
func unroutedMessageToCenter(msg tea.Msg) bool {
	t := reflect.TypeOf(msg)
	if t == nil {
		return false
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	pkg := t.PkgPath()
	return pkg != "" &&
		!strings.HasSuffix(pkg, "/internal/ui/center") &&
		!strings.HasSuffix(pkg, "/internal/ui/diff")
}
