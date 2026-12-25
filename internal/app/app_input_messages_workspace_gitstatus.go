package app

import (
	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/common"
)

func (a *App) handleGitStatusResult(msg messages.GitStatusResult) tea.Cmd {
	var cmd tea.Cmd
	// The status tick fires every ~3s and usually returns the same cached
	// pointer. Skipping a no-op Update avoids a spurious contentVersion bump
	// per tick (errors change nothing either — the dashboard drops them).
	if msg.Err == nil && !a.dashboard.GitStatusUnchanged(msg.Root, msg.Status) {
		newDashboard, c := a.dashboard.Update(msg)
		a.dashboard = newDashboard
		cmd = c
	}
	a.applySidebarGitStatus(msg)
	return cmd
}

// applySidebarGitStatus shows the active workspace's refresh result in the
// sidebar. A failed refresh keeps the last status it had: a passing git error,
// such as a held index lock, is no reason to blank the change list. The sidebar
// does not drop the previous workspace's status when the user switches, so a
// failure may only keep a status that was recorded for this workspace.
func (a *App) applySidebarGitStatus(msg messages.GitStatusResult) {
	if a.activeWorkspace == nil || !rootsReferToSameWorkspace(msg.Root, a.activeWorkspace.Root) {
		return
	}
	status := msg.Status
	if msg.Err != nil {
		if a.sidebarGitStatusRoot == a.activeWorkspace.Root {
			return
		}
		status = nil
	}
	a.sidebar.SetGitStatus(status)
	a.sidebarGitStatusRoot = a.activeWorkspace.Root
}

// handleGitStatusBatchResult applies a reload's batched status results: the
// dashboard cache absorbs every entry, the sidebar picks up the active
// workspace's result — all inside one message → one render pass. Each result
// also clears its root's dedup mark; coalesced follow-ups run as one batch, so
// they too cost one command and one render pass.
func (a *App) handleGitStatusBatchResult(msg messages.GitStatusBatchResult) tea.Cmd {
	var cmds []tea.Cmd
	var followUps []gitStatusBatchItem
	for _, result := range msg.Results {
		newDashboard, cmd := a.dashboard.Update(messages.GitStatusResult{
			Root:   result.Root,
			Status: result.Status,
			Err:    result.Err,
		})
		a.dashboard = newDashboard
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
		a.applySidebarGitStatus(result)
		if want, owed := a.admitGitStatusFollowUp(result.Root); owed {
			followUps = append(followUps, gitStatusBatchItem{root: result.Root, want: want})
		}
	}
	if cmd := a.gitStatusBatchCmd(followUps); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return common.SafeBatch(cmds...)
}
