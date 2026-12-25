package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
	"github.com/andyrewlee/amux/internal/ui/sidebar"
)

// TestGitStatusFailure_SidebarKeepsLastStatus covers both result handlers: a
// failed refresh leaves the change list alone, unless that list belongs to the
// workspace the user just switched away from.
func TestGitStatusFailure_SidebarKeepsLastStatus(t *testing.T) {
	handlers := map[string]func(*App, messages.GitStatusResult){
		"single": func(a *App, r messages.GitStatusResult) { a.handleGitStatusResult(r) },
		"batch": func(a *App, r messages.GitStatusResult) {
			a.handleGitStatusBatchResult(messages.GitStatusBatchResult{Results: []messages.GitStatusResult{r}})
		},
	}
	for name, handle := range handlers {
		t.Run(name, func(t *testing.T) {
			first := data.NewWorkspace("a", "a", "main", "/repo", "/repo/a")
			sb := sidebar.NewTabbedSidebar()
			sb.SetSize(60, 20)
			sb.SetWorkspace(first)
			app := &App{dashboard: dashboard.New(), sidebar: sb, activeWorkspace: first}

			handle(app, messages.GitStatusResult{Root: first.Root, Status: &git.StatusResult{
				Unstaged: []git.Change{{Path: "dirty.go", Kind: git.ChangeModified}},
			}})
			handle(app, messages.GitStatusResult{Root: first.Root, Err: errors.New("index.lock exists")})
			if view := sb.View(); !strings.Contains(view, "dirty.go") {
				t.Fatalf("a failed refresh blanked the last status:\n%s", view)
			}

			second := data.NewWorkspace("b", "b", "main", "/repo", "/repo/b")
			app.activeWorkspace = second
			sb.SetWorkspace(second)
			handle(app, messages.GitStatusResult{Root: second.Root, Err: errors.New("index.lock exists")})
			if view := sb.View(); strings.Contains(view, "dirty.go") {
				t.Fatalf("a failed refresh kept another workspace's changes:\n%s", view)
			}
		})
	}
}
