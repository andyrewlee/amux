package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/andyrewlee/amux/internal/config"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// mergeWorkspace is the ordinary case: a feature workspace whose base is
// origin/main, in a repo whose primary checkout is on main.
func mergeWorkspace() *data.Workspace {
	return &data.Workspace{
		Name:   "feature",
		Branch: "feature",
		Base:   "origin/main",
		Repo:   "/repo",
		Root:   "/repo-workspaces/feature",
	}
}

// newMergeApp wires an App whose git calls are all seams, so the precondition
// and dialog logic can be exercised without a real repo. headBranch is what the
// primary checkout reports as its current branch.
func newMergeApp(headBranch string) *App {
	return &App{
		toast:  common.NewToastModel(),
		config: &config.Config{},
		checkedOutBranchFn: func(string) (string, error) {
			return headBranch, nil
		},
		// Stand in for git.LocalBaseBranch, whose real repo-querying behavior
		// is covered in internal/git and by the merge integration tests.
		localBaseBranchFn: func(_, base string) string {
			return strings.TrimPrefix(base, "origin/")
		},
	}
}

// firstMsgOfType returns the first message of type T produced by cmd.
func firstMsgOfType[T tea.Msg](cmd tea.Cmd) (T, bool) {
	var zero T
	for _, msg := range runCommandMessages(cmd) {
		if typed, ok := msg.(T); ok {
			return typed, true
		}
	}
	return zero, false
}

// visibleToast returns the text amux is currently showing the user.
// ToastModel.Show mutates the model and returns only a dismissal tick, so the
// message never appears in the command stream — the rendered view is where it
// actually lives, and is what the user reads.
func visibleToast(app *App) string {
	return ansi.Strip(app.toast.View())
}

// refusalReason runs cmd and returns the precondition refusal it produced, or
// "" if it produced none. Refusals travel as a message rather than a direct
// toast because the precondition runs off the UI goroutine.
func refusalReason(cmd tea.Cmd) string {
	if refused, ok := firstMsgOfType[messages.MergeWorkspaceRefused](cmd); ok {
		return refused.Reason
	}
	return ""
}

// TestHandleMergeWorkspace_OpensConfirmDialogWhenBaseCheckedOut asserts the
// happy path reaches a confirmation — and only a confirmation. Nothing is
// written before the user agrees.
func TestHandleMergeWorkspace_OpensConfirmDialogWhenBaseCheckedOut(t *testing.T) {
	app := newMergeApp("main")
	app.mergeBranchFn = func(context.Context, string, string) error {
		t.Fatal("merge ran before the user confirmed")
		return nil
	}

	cmd := app.handleMergeWorkspace(messages.MergeWorkspace{Workspace: mergeWorkspace()})
	dialog, ok := firstMsgOfType[messages.ShowMergeWorkspaceDialog](cmd)
	if !ok {
		t.Fatal("merging with the base checked out did not request the confirm dialog")
	}
	if dialog.Base != "main" {
		t.Fatalf("dialog base = %q, want the local base branch %q", dialog.Base, "main")
	}
}

// TestHandleMergeWorkspace_DefersGitToTheCommand asserts the precondition's git
// work happens inside the returned command, not inside Update. Running it inline
// would put up to three git subprocesses in the middle of the event loop,
// stalling rendering and input; every other git call in the app is deferred for
// the same reason.
func TestHandleMergeWorkspace_DefersGitToTheCommand(t *testing.T) {
	app := newMergeApp("main")

	var queriedInline bool
	inUpdate := true
	app.localBaseBranchFn = func(_, base string) string {
		if inUpdate {
			queriedInline = true
		}
		return strings.TrimPrefix(base, "origin/")
	}
	app.checkedOutBranchFn = func(string) (string, error) {
		if inUpdate {
			queriedInline = true
		}
		return "main", nil
	}

	cmd := app.handleMergeWorkspace(messages.MergeWorkspace{Workspace: mergeWorkspace()})
	if queriedInline {
		t.Fatal("the merge precondition shelled out to git on the UI goroutine")
	}
	if cmd == nil {
		t.Fatal("merge produced no command to run the precondition in")
	}

	// Running the command is where the queries belong.
	inUpdate = false
	if _, ok := firstMsgOfType[messages.ShowMergeWorkspaceDialog](cmd); !ok {
		t.Fatal("running the command did not resolve the precondition")
	}
}

// TestHandleMergeWorkspace_RefusesWhenBaseNotCheckedOut is the load-bearing
// safety property from the write-back design: amux must never move the primary
// checkout's HEAD to make a merge possible. If the user is working on another
// branch there, the action stops and says so.
func TestHandleMergeWorkspace_RefusesWhenBaseNotCheckedOut(t *testing.T) {
	app := newMergeApp("some-other-work")
	app.mergeBranchFn = func(context.Context, string, string) error {
		t.Fatal("merge ran even though the primary checkout was on the wrong branch")
		return nil
	}

	cmd := app.handleMergeWorkspace(messages.MergeWorkspace{Workspace: mergeWorkspace()})

	if _, ok := firstMsgOfType[messages.ShowMergeWorkspaceDialog](cmd); ok {
		t.Fatal("a confirm dialog was offered despite the failed precondition")
	}
	reason := refusalReason(cmd)
	if !strings.Contains(reason, "some-other-work") || !strings.Contains(reason, "main") {
		t.Fatalf("refusal %q should name both the current branch and the expected base", reason)
	}
}

// TestHandleMergeWorkspace_RefusesOnDetachedHead asserts a detached HEAD is
// refused rather than merged into "no branch".
func TestHandleMergeWorkspace_RefusesOnDetachedHead(t *testing.T) {
	app := newMergeApp("")
	app.checkedOutBranchFn = func(string) (string, error) {
		return "", errors.New("fatal: ref HEAD is not a symbolic ref")
	}

	cmd := app.handleMergeWorkspace(messages.MergeWorkspace{Workspace: mergeWorkspace()})
	if _, ok := firstMsgOfType[messages.ShowMergeWorkspaceDialog](cmd); ok {
		t.Fatal("a confirm dialog was offered for a detached HEAD")
	}
	refused, ok := firstMsgOfType[messages.MergeWorkspaceRefused](cmd)
	if !ok {
		t.Fatal("a detached HEAD produced no refusal")
	}
	// A check that could not run carries the cause, so it reports as an error
	// rather than a plain "no".
	if refused.Err == nil {
		t.Fatal("the detached-HEAD refusal dropped the underlying git error")
	}
	if _, isErr := firstMsgOfType[messages.Error](app.handleMergeWorkspaceRefused(refused)); !isErr {
		t.Fatal("a failed precondition check was not reported as an error")
	}
}

// TestHandleMergeWorkspace_RefusesUnmergeableWorkspaces covers the shapes that
// have nothing to merge, each of which would otherwise produce a confusing git
// error instead of a clear refusal.
func TestHandleMergeWorkspace_RefusesUnmergeableWorkspaces(t *testing.T) {
	cases := []struct {
		name string
		ws   *data.Workspace
		want string
	}{
		{
			name: "primary checkout",
			ws:   &data.Workspace{Name: "root", Branch: "main", Base: "origin/main", Repo: "/repo", Root: "/repo"},
			want: "primary checkout",
		},
		{
			name: "workspace already on the base branch",
			ws:   &data.Workspace{Name: "mainish", Branch: "main", Base: "origin/main", Repo: "/repo", Root: "/ws"},
			want: "base branch",
		},
		{
			name: "no branch recorded",
			ws:   &data.Workspace{Name: "odd", Branch: "", Base: "origin/main", Repo: "/repo", Root: "/ws"},
			want: "no branch",
		},
		{
			name: "no base recorded",
			ws:   &data.Workspace{Name: "odd", Branch: "feature", Base: "", Repo: "/repo", Root: "/ws"},
			want: "no recorded base",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := newMergeApp("main")
			app.mergeBranchFn = func(context.Context, string, string) error {
				t.Fatal("merge ran for a workspace that cannot be merged")
				return nil
			}

			cmd := app.handleMergeWorkspace(messages.MergeWorkspace{Workspace: tc.ws})

			if _, ok := firstMsgOfType[messages.ShowMergeWorkspaceDialog](cmd); ok {
				t.Fatal("a confirm dialog was offered for an unmergeable workspace")
			}
			if reason := refusalReason(cmd); !strings.Contains(reason, tc.want) {
				t.Fatalf("refusal = %q, want it to mention %q", reason, tc.want)
			}
		})
	}
}
