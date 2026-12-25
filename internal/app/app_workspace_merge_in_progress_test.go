package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/testutil"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// dialogText is the dialog's rendered text with borders and wrapping removed,
// so an assertion does not depend on where a line happens to break.
func dialogText(t *testing.T, app *App) string {
	t.Helper()
	if app.dialog == nil {
		t.Fatal("no dialog was shown")
	}
	return strings.Join(strings.Fields(strings.NewReplacer("│", " ").Replace(ansi.Strip(app.dialog.View()))), " ")
}

// TestMergeInProgressDialog_NamesTheSituation asserts the dialog says the merge
// asked for did not start and what aborting the other one costs.
func TestMergeInProgressDialog_NamesTheSituation(t *testing.T) {
	app := newMergeApp("main")
	cmd := app.handleWorkspaceMerged(messages.WorkspaceMerged{
		Workspace: mergeWorkspace(),
		Base:      "main",
		Err:       &git.MergeInProgressError{Branch: "feature"},
	})
	if cmd != nil {
		t.Fatal("a merge already in progress was also reported another way")
	}

	view := dialogText(t, app)
	for _, want := range []string{
		"Merge Already in Progress",
		"merge is already in progress in /repo",
		"merge of 'feature' was not started",
		"Abort the merge in progress?",
		"discards any conflict resolution already done",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("dialog does not say %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "stopped with conflicts") {
		t.Errorf("dialog blames the requested merge:\n%s", view)
	}
}

// TestMergeInProgressDialog_OnlyYesAborts asserts Yes runs the existing abort in
// the primary checkout and No runs nothing.
func TestMergeInProgressDialog_OnlyYesAborts(t *testing.T) {
	for _, confirmed := range []bool{true, false} {
		app := newMergeApp("main")
		var abortedIn string
		app.abortMergeFn = func(_ context.Context, repo string) error {
			abortedIn = repo
			return nil
		}
		app.showMergeInProgressDialog(mergeWorkspace(), &git.MergeInProgressError{Branch: "feature"})
		cmd := app.handleDialogResult(common.DialogResult{ID: DialogMergeInProgress, Confirmed: confirmed}, app.dlg)

		if !confirmed {
			if cmd != nil {
				cmd()
			}
			if abortedIn != "" {
				t.Fatal("declining aborted the merge anyway")
			}
			continue
		}
		if cmd == nil {
			t.Fatal("confirming produced no abort command")
		}
		if _, ok := cmd().(messages.WorkspaceMergeAborted); !ok {
			t.Fatal("confirming did not run the merge abort")
		}
		if abortedIn != "/repo" {
			t.Fatalf("abort ran in %q, want the primary checkout /repo", abortedIn)
		}
	}
}

// TestMergeWorkspace_EndToEndAlreadyInProgress runs the confirmed merge against
// a real repo that is already mid-merge: the resolution survives the request,
// and Yes still clears the merge.
func TestMergeWorkspace_EndToEndAlreadyInProgress(t *testing.T) {
	repo, ws := mergeIntegrationRepo(t)
	shared := filepath.Join(repo, "shared.txt")
	commitShared := func(content string) {
		if err := os.WriteFile(shared, []byte(content), 0o600); err != nil {
			t.Fatalf("write shared.txt: %v", err)
		}
		testutil.RunGit(t, repo, "add", "shared.txt")
		testutil.RunGit(t, repo, "commit", "-m", "shared: "+content)
	}
	testutil.RunGit(t, repo, "checkout", "-b", "other")
	commitShared("other version\n")
	testutil.RunGit(t, repo, "checkout", "main")
	commitShared("main version\n")
	if err := git.MergeWorkspaceBranch(context.Background(), repo, "other"); err == nil {
		t.Fatal("setup: expected merging other to conflict")
	}
	if err := os.WriteFile(shared, []byte("resolved\n"), 0o600); err != nil {
		t.Fatalf("resolve shared.txt: %v", err)
	}
	testutil.RunGit(t, repo, "add", "shared.txt")
	statusBefore := testutil.RunGit(t, repo, "status", "--porcelain")

	app := newIntegrationMergeApp()
	merged, ok := app.mergeWorkspaceAsync(ws, "main")().(messages.WorkspaceMerged)
	if !ok {
		t.Fatal("the merge did not report WorkspaceMerged")
	}
	app.handleWorkspaceMerged(merged)
	if view := dialogText(t, app); !strings.Contains(view, "'feature' was not started") {
		t.Fatalf("dialog does not say the merge was not started:\n%s", view)
	}
	if got := testutil.RunGit(t, repo, "status", "--porcelain"); got != statusBefore {
		t.Fatalf("status changed from %q to %q", statusBefore, got)
	}
	if got, err := os.ReadFile(shared); err != nil || string(got) != "resolved\n" {
		t.Fatalf("shared.txt = %q (%v), want the resolution", got, err)
	}

	abortCmd := app.handleDialogResult(common.DialogResult{ID: DialogMergeInProgress, Confirmed: true}, app.dlg)
	aborted, ok := abortCmd().(messages.WorkspaceMergeAborted)
	if !ok || aborted.Err != nil {
		t.Fatalf("abort = %+v, want a successful WorkspaceMergeAborted", aborted)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
		t.Fatal("a merge is still in progress after the abort")
	}
}
