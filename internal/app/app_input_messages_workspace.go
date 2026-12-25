package app

import (
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/validation"
)

// handleProjectsLoaded processes the ProjectsLoaded message.
func (a *App) handleProjectsLoaded(msg messages.ProjectsLoaded) []tea.Cmd {
	// Drop a stale reload: under rapid/batch deletes multiple LoadProjects
	// goroutines are in flight with no ordering, and an older one (started before
	// a later delete's store.Delete completed) would otherwise overwrite a.projects
	// and resurrect the deleted workspace. Zero-token messages apply (back-compat).
	loadToken := projectsLoadToken(msg.LoadToken)
	if loadToken != 0 && loadToken < a.lifecycle.lastAppliedProjectsLoadToken {
		return nil
	}
	if loadToken > a.lifecycle.lastAppliedProjectsLoadToken {
		a.lifecycle.lastAppliedProjectsLoadToken = loadToken
	}
	loadedIdentities := projectLoadWorkspaceIdentities(msg.Projects)
	msg.Projects = a.filterDeletedWorkspacesFromProjectLoad(msg.Projects, loadToken)
	a.lifecycle.clearDeletedProjectLoadBarriersThrough(loadToken, loadedIdentities)
	a.projects = msg.Projects
	a.projectsLoaded = true
	var cmds []tea.Cmd
	if a.dashboard != nil {
		a.dashboard.SetProjects(a.projects)
	}
	cmds = append(cmds, a.rebindActiveSelectionForLoad(loadToken)...)
	a.lifecycle.clearCreatedProjectLoadBarriersThrough(loadToken, loadedIdentities)
	// Request git status for all workspaces — one batched refresh Cmd emits a
	// single GitStatusBatchResult, so the reload costs one render pass instead
	// of one per workspace.
	cmds = append(cmds, a.scanTmuxActivityNow())
	if gcCmd := a.gcOrphanedTmuxSessions(); gcCmd != nil {
		cmds = append(cmds, gcCmd)
	}
	if countCmd := a.logSessionCount(); countCmd != nil {
		cmds = append(cmds, countCmd)
	}
	statusRoots := make([]string, 0)
	seenRoots := make(map[string]bool)
	a.eachWorkspace(func(ws *data.Workspace, _ *data.Project) {
		if ws.Root == "" || seenRoots[ws.Root] {
			return
		}
		seenRoots[ws.Root] = true
		statusRoots = append(statusRoots, ws.Root)
	})
	if statusCmd := a.requestGitStatusBatch(statusRoots); statusCmd != nil {
		cmds = append(cmds, statusCmd)
	}
	return cmds
}

// handleCreateWorkspace handles the CreateWorkspace message.
func (a *App) handleCreateWorkspace(msg messages.CreateWorkspace) []tea.Cmd {
	var cmds []tea.Cmd
	name := strings.TrimSpace(msg.Name)
	base := msg.Base
	assistant := strings.TrimSpace(msg.Assistant)
	if assistant == "" {
		cmds = append(cmds, func() tea.Msg {
			return messages.WorkspaceCreateFailed{Err: errors.New("assistant is required")}
		})
		return cmds
	}
	if err := validation.ValidateAssistant(assistant); err != nil {
		cmds = append(cmds, func() tea.Msg {
			return messages.WorkspaceCreateFailed{Err: err}
		})
		return cmds
	}
	if !a.isKnownAssistant(assistant) {
		cmds = append(cmds, func() tea.Msg {
			return messages.WorkspaceCreateFailed{Err: fmt.Errorf("unknown assistant: %s", assistant)}
		})
		return cmds
	}
	if refusal := a.refuseDuringProjectRename(msg.Project); refusal != nil {
		return []tea.Cmd{refusal}
	}
	var pending *data.Workspace
	if msg.Project != nil && name != "" && a.workspaceService != nil {
		pending = a.workspaceService.PendingWorkspace(msg.Project, name, base)
		if pending != nil {
			pending.Assistant = assistant
			if !a.lifecycle.markCreatingWorkspace(string(pending.ID()), pending.Root) {
				err := fmt.Errorf("workspace %s is already being deleted", pending.Name)
				if a.lifecycle.creatingInFlight(string(pending.ID()), pending.Root) {
					err = fmt.Errorf("workspace %s creation is already in progress", pending.Name)
				}
				cmds = append(cmds, func() tea.Msg {
					return messages.WorkspaceCreateFailed{
						Workspace: pending,
						Err:       err,
						Refused:   true,
					}
				})
				return cmds
			}
			a.lifecycle.recordCreatingRepo(pending)
			if cmd := a.dashboard.SetWorkspaceCreating(pending, true); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}
	cmds = append(cmds, wrapLifecycleCmd(a.createWorkspace(msg.Project, name, base, assistant), lifecycleOpCreate, msg.Project, pending))
	return cmds
}
