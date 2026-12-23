package dashboard

import (
	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
)

// activateCurrentRow returns a command to activate the currently selected row.
// This is called automatically on cursor movement for instant content switching.
// Returns nil for rows that shouldn't auto-activate (like RowCreate which opens a dialog).
func (m *Model) activateCurrentRow() tea.Cmd {
	if m.cursor >= len(m.rows) {
		return nil
	}

	row := m.rows[m.cursor]
	switch row.Type {
	case RowHome:
		return func() tea.Msg { return messages.ShowWelcome{} }
	case RowProject:
		// Find and activate the main/primary workspace for this project
		var mainWS *data.Workspace
		for i := range row.Project.Workspaces {
			ws := &row.Project.Workspaces[i]
			if ws.IsMainBranch() || ws.IsPrimaryCheckout() {
				mainWS = ws
				break
			}
		}
		if mainWS != nil {
			m.ackDone(string(mainWS.ID()))
			return func() tea.Msg {
				return messages.WorkspaceActivated{
					Project:   row.Project,
					Workspace: mainWS,
				}
			}
		}
		return nil
	case RowWorkspace:
		if row.Workspace != nil {
			m.ackDone(string(row.Workspace.ID()))
		}
		return func() tea.Msg {
			return messages.WorkspaceActivated{
				Project:   row.Project,
				Workspace: row.Workspace,
			}
		}
	}

	// RowCreate, RowAddProject, RowSpacer - no auto-preview
	return nil
}

// handleEnter handles the enter key
func (m *Model) handleEnter() tea.Cmd {
	if m.cursor >= len(m.rows) {
		return nil
	}

	row := m.rows[m.cursor]
	switch row.Type {
	case RowHome:
		return func() tea.Msg { return messages.ShowWelcome{} }
	case RowProject:
		// Find and activate the main/primary workspace for this project
		var mainWS *data.Workspace
		for i := range row.Project.Workspaces {
			ws := &row.Project.Workspaces[i]
			if ws.IsMainBranch() || ws.IsPrimaryCheckout() {
				mainWS = ws
				break
			}
		}
		if mainWS != nil {
			return func() tea.Msg {
				return messages.WorkspaceActivated{
					Project:   row.Project,
					Workspace: mainWS,
				}
			}
		}
		return nil
	case RowWorkspace:
		return func() tea.Msg {
			return messages.WorkspaceActivated{
				Project:   row.Project,
				Workspace: row.Workspace,
			}
		}
	case RowShelved:
		// Marked shelved rows upgrade Enter to the bulk restore — the same
		// marks-take-precedence pattern S uses for live rows.
		if items := m.markedShelvedItems(); len(items) > 0 {
			return func() tea.Msg {
				return messages.ShowBulkRestoreWorkspaceDialog{Items: items}
			}
		}
		return func() tea.Msg {
			return messages.RestoreWorkspace{
				Project:   row.Project,
				Workspace: row.Workspace,
			}
		}
	case RowCreate:
		return func() tea.Msg {
			return messages.ShowCreateWorkspaceDialog{Project: row.Project}
		}
	}

	return nil
}

// handleDelete handles the delete key
func (m *Model) handleDelete() tea.Cmd {
	if m.cursor >= len(m.rows) {
		return nil
	}

	row := m.rows[m.cursor]
	if row.Type == RowShelved && row.Workspace != nil {
		// Marked shelved rows upgrade D to the bulk purge — a typed confirm
		// guards the destructive batch, unlike the single-row dialog.
		if items := m.markedShelvedItems(); len(items) > 0 {
			return func() tea.Msg {
				return messages.ShowBulkPurgeWorkspaceDialog{Items: items}
			}
		}
		// On a shelved row this is the purge: the same delete flow, which
		// already tolerates the absent worktree and removes branch+metadata.
		return func() tea.Msg {
			return messages.ShowDeleteWorkspaceDialog{
				Project:   row.Project,
				Workspace: row.Workspace,
			}
		}
	}
	if row.Type == RowWorkspace && row.Workspace != nil {
		// Marked live rows upgrade D to the bulk delete — the same
		// typed-confirm batch the shelved section's purge uses, without
		// the shelve-all → re-mark → purge dance.
		if items := m.markedShelveItems(); len(items) > 0 {
			return func() tea.Msg {
				return messages.ShowBulkDeleteWorkspaceDialog{Items: items}
			}
		}
		return func() tea.Msg {
			return messages.ShowDeleteWorkspaceDialog{
				Project:   row.Project,
				Workspace: row.Workspace,
			}
		}
	}
	if row.Type == RowProject && row.Project != nil {
		return func() tea.Msg {
			return messages.ShowRemoveProjectDialog{
				Project: row.Project,
			}
		}
	}

	return nil
}

// handleShelve handles the shelve key — the worktree goes away but the
// branch and metadata survive for a later restore. Live workspace rows only;
// the shelved row's own lifecycle keys are Enter (restore) and D (purge).
// When live workspace rows are marked, the key applies to the marked set:
// one confirm dialog covers all of them instead of N per-row confirms.
func (m *Model) handleShelve() tea.Cmd {
	if m.cursor >= len(m.rows) {
		return nil
	}
	if items := m.markedShelveItems(); len(items) > 0 {
		return func() tea.Msg {
			return messages.ShowBulkShelveWorkspaceDialog{Items: items}
		}
	}
	row := m.rows[m.cursor]
	if row.Type == RowWorkspace && row.Workspace != nil {
		return func() tea.Msg {
			return messages.ShowShelveWorkspaceDialog{
				Project:   row.Project,
				Workspace: row.Workspace,
			}
		}
	}
	return nil
}

// handleRename handles the rename key. Workspace rows rename the workspace
// (Tier-1 label rename); project rows rename the project, which migrates its
// managed worktrees into the renamed container.
func (m *Model) handleRename() tea.Cmd {
	if m.cursor >= len(m.rows) {
		return nil
	}

	row := m.rows[m.cursor]
	if row.Type == RowWorkspace && row.Workspace != nil {
		return func() tea.Msg {
			return messages.ShowRenameWorkspaceDialog{
				Project:   row.Project,
				Workspace: row.Workspace,
			}
		}
	}
	if row.Type == RowProject && row.Project != nil {
		return func() tea.Msg {
			return messages.ShowRenameProjectDialog{
				Project: row.Project,
			}
		}
	}

	return nil
}

// handleMerge handles the merge key. Merge lives on the dashboard rather than
// the sidebar because it mutates the project's primary checkout, not the
// workspace worktree — the same locus as delete. Only workspace rows can be
// merged; a project row has no branch to merge.
//
// Every precondition (is the base checked out? is this the primary checkout?)
// is the App's to evaluate: it needs to shell out to git, which the dashboard
// does not do. This only names the workspace.
func (m *Model) handleMerge() tea.Cmd {
	if m.cursor >= len(m.rows) {
		return nil
	}

	row := m.rows[m.cursor]
	if row.Type == RowWorkspace && row.Workspace != nil {
		return func() tea.Msg {
			return messages.MergeWorkspace{Workspace: row.Workspace}
		}
	}

	return nil
}
