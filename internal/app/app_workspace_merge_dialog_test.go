package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// TestMergeConfirmDialog_RunsMergeWithVerifiedBase asserts a confirmed dialog
// runs the merge against the workspace's own repo and branch, reporting the
// base the user was actually shown.
func TestMergeConfirmDialog_RunsMergeWithVerifiedBase(t *testing.T) {
	ws := mergeWorkspace()
	var gotRepo, gotBranch string
	app := newMergeApp("main")
	app.mergeBranchFn = func(_ context.Context, repo, branch string) error {
		gotRepo, gotBranch = repo, branch
		return nil
	}

	app.handleShowMergeWorkspaceDialog(messages.ShowMergeWorkspaceDialog{Workspace: ws, Base: "main"})
	cmd := app.handleDialogResult(common.DialogResult{ID: DialogMergeWorkspace, Confirmed: true}, app.dlg)
	if cmd == nil {
		t.Fatal("confirming the merge dialog produced no command")
	}
	merged, ok := cmd().(messages.WorkspaceMerged)
	if !ok {
		t.Fatalf("confirmed merge produced %T, want WorkspaceMerged", cmd())
	}

	if gotRepo != "/repo" || gotBranch != "feature" {
		t.Fatalf("merge ran as (repo=%q, branch=%q), want (/repo, feature)", gotRepo, gotBranch)
	}
	if merged.Base != "main" {
		t.Fatalf("WorkspaceMerged.Base = %q, want the verified base main", merged.Base)
	}
	if merged.Err != nil {
		t.Fatalf("unexpected merge error: %v", merged.Err)
	}
}

// TestMergeConfirmDialog_CancelDoesNotMerge is the counterpart: declining the
// dialog must leave the repository untouched — no merge and no execution-time
// HEAD check run at all.
func TestMergeConfirmDialog_CancelDoesNotMerge(t *testing.T) {
	app := newMergeApp("main")
	called := false
	app.mergeBranchFn = func(context.Context, string, string) error {
		called = true
		return nil
	}

	app.handleShowMergeWorkspaceDialog(messages.ShowMergeWorkspaceDialog{Workspace: mergeWorkspace(), Base: "main"})
	headChecks := 0
	app.checkedOutBranchFn = func(string) (string, error) {
		headChecks++
		return "main", nil
	}
	if cmd := app.handleDialogResult(common.DialogResult{ID: DialogMergeWorkspace, Confirmed: false}, app.dlg); cmd != nil {
		cmd()
	}
	if called {
		t.Fatal("declining the merge dialog still ran the merge")
	}
	if headChecks != 0 {
		t.Fatal("declining the merge dialog still ran the execution-time HEAD check")
	}
}

// TestHandleWorkspaceMerged_SuccessRefreshesPrimaryCheckout asserts the report
// side of a successful merge. What changed on disk is the primary checkout, not
// the workspace worktree, so its cached status must be dropped — otherwise the
// dashboard keeps showing the repo as it looked before amux wrote to it.
func TestHandleWorkspaceMerged_SuccessRefreshesPrimaryCheckout(t *testing.T) {
	ws := mergeWorkspace()
	app := newMergeApp("main")

	cmd := app.handleWorkspaceMerged(messages.WorkspaceMerged{
		Workspace: ws,
		Base:      "main",
	})
	if cmd == nil {
		t.Fatal("a successful merge produced no follow-up commands")
	}
	if toast := visibleToast(app); !strings.Contains(toast, "main") {
		t.Fatalf("success toast = %q, want it to name the base branch", toast)
	}
	if app.dialog != nil {
		t.Fatal("a successful merge opened a dialog")
	}

	// The refresh targets the primary checkout (Repo), not the worktree (Root).
	var refreshed string
	for _, msg := range runCommandMessages(cmd) {
		if status, ok := msg.(messages.GitStatusResult); ok {
			refreshed = status.Root
		}
	}
	if refreshed != ws.Repo {
		t.Fatalf("merge refreshed status for %q, want the primary checkout %q", refreshed, ws.Repo)
	}
}

// TestHandleWorkspaceMergeAborted_SuccessRefreshesPrimaryCheckout is the same
// property for abort: rewinding the merge changes the primary checkout's tree,
// so its mid-conflict cached status is stale.
func TestHandleWorkspaceMergeAborted_SuccessRefreshesPrimaryCheckout(t *testing.T) {
	ws := mergeWorkspace()
	app := newMergeApp("main")

	cmd := app.handleWorkspaceMergeAborted(messages.WorkspaceMergeAborted{Workspace: ws})
	if cmd == nil {
		t.Fatal("a successful abort produced no follow-up commands")
	}

	var refreshed string
	for _, msg := range runCommandMessages(cmd) {
		if status, ok := msg.(messages.GitStatusResult); ok {
			refreshed = status.Root
		}
	}
	if refreshed != ws.Repo {
		t.Fatalf("abort refreshed status for %q, want the primary checkout %q", refreshed, ws.Repo)
	}
}

// TestRefreshPrimaryCheckoutStatusIgnoresEmptyRepo asserts the helper is inert
// for a workspace with no recorded repo, rather than requesting a status for "".
func TestRefreshPrimaryCheckoutStatusIgnoresEmptyRepo(t *testing.T) {
	app := newMergeApp("main")
	if cmds := app.refreshPrimaryCheckoutStatus(""); cmds != nil {
		t.Fatalf("expected no commands for an empty repo path, got %d", len(cmds))
	}
}

// TestHandleWorkspaceMerged_ConflictOpensConflictDialog asserts a conflict gets
// its own actionable modal listing the files, not a raw error banner.
func TestHandleWorkspaceMerged_ConflictOpensConflictDialog(t *testing.T) {
	app := newMergeApp("main")
	ws := mergeWorkspace()

	cmd := app.handleWorkspaceMerged(messages.WorkspaceMerged{
		Workspace: ws,
		Base:      "main",
		Err: &git.MergeConflictError{
			Branch: "feature",
			Files:  []string{"a.go", "b.go"},
		},
	})
	if cmd != nil {
		if _, ok := firstMsgOfType[messages.Error](cmd); ok {
			t.Fatal("a conflict was reported as a generic error instead of the conflict dialog")
		}
	}

	if app.dialog == nil {
		t.Fatal("no conflict dialog was shown")
	}
	view := app.dialog.View()
	for _, want := range []string{"a.go", "b.go", "feature"} {
		if !strings.Contains(view, want) {
			t.Fatalf("conflict dialog does not mention %q:\n%s", want, view)
		}
	}
}

// TestConflictDialog_ConfirmAborts asserts the escape hatch is wired: saying
// yes to the conflict dialog aborts the merge.
func TestConflictDialog_ConfirmAborts(t *testing.T) {
	app := newMergeApp("main")
	var abortedIn string
	app.abortMergeFn = func(_ context.Context, repo string) error {
		abortedIn = repo
		return nil
	}

	app.showMergeConflictDialog(mergeWorkspace(), &git.MergeConflictError{
		Branch: "feature",
		Files:  []string{"a.go"},
	})
	cmd := app.handleDialogResult(common.DialogResult{ID: DialogMergeConflict, Confirmed: true}, app.dlg)
	if cmd == nil {
		t.Fatal("confirming the conflict dialog produced no abort command")
	}
	if _, ok := cmd().(messages.WorkspaceMergeAborted); !ok {
		t.Fatalf("abort produced %T, want WorkspaceMergeAborted", cmd())
	}
	if abortedIn != "/repo" {
		t.Fatalf("abort ran in %q, want the primary checkout /repo", abortedIn)
	}
}

// TestConflictDialog_DeclineLeavesMergeInProgress asserts declining does
// nothing at all — the user resolves it themselves in the terminal.
func TestConflictDialog_DeclineLeavesMergeInProgress(t *testing.T) {
	app := newMergeApp("main")
	called := false
	app.abortMergeFn = func(context.Context, string) error {
		called = true
		return nil
	}

	app.showMergeConflictDialog(mergeWorkspace(), &git.MergeConflictError{Branch: "feature", Files: []string{"a.go"}})
	if cmd := app.handleDialogResult(common.DialogResult{ID: DialogMergeConflict, Confirmed: false}, app.dlg); cmd != nil {
		cmd()
	}
	if called {
		t.Fatal("declining the conflict dialog aborted the merge anyway")
	}
}

// TestHandleWorkspaceMergeAborted_FailureIsReported asserts a failed abort is
// escalated: the repository is still mid-merge and the user must know.
func TestHandleWorkspaceMergeAborted_FailureIsReported(t *testing.T) {
	app := newMergeApp("main")

	cmd := app.handleWorkspaceMergeAborted(messages.WorkspaceMergeAborted{
		Workspace: mergeWorkspace(),
		Err:       errors.New("no merge to abort"),
	})
	if _, ok := firstMsgOfType[messages.Error](cmd); !ok {
		t.Fatal("a failed abort was not reported")
	}
}

// TestFormatConflictList asserts long conflict lists are truncated with an
// explicit remainder rather than silently cut.
func TestFormatConflictList(t *testing.T) {
	if got := formatConflictList(nil); !strings.Contains(got, "no files") {
		t.Fatalf("empty list = %q, want an explicit no-files note", got)
	}

	many := make([]string, maxListedConflicts+5)
	for i := range many {
		many[i] = "file.go"
	}
	got := formatConflictList(many)
	if !strings.Contains(got, "and 5 more") {
		t.Fatalf("truncated list %q does not report the 5 omitted files", got)
	}
	if strings.Count(got, "file.go") != maxListedConflicts {
		t.Fatalf("listed %d files, want the cap of %d", strings.Count(got, "file.go"), maxListedConflicts)
	}
}
