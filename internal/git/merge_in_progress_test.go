package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// repoWithResolvedMerge builds a repo holding a merge of "branch-a" that
// conflicted and was then resolved and staged but not committed, plus an
// unrelated, mergeable "branch-b".
func repoWithResolvedMerge(t *testing.T) (root, resolution string) {
	t.Helper()
	root = initRepo(t)
	commitFile(t, root, "shared.txt", "base\n", "add shared")

	runGit(t, root, "checkout", "-b", "branch-b")
	commitFile(t, root, "b.txt", "b\n", "b work")

	runGit(t, root, "checkout", "-b", "branch-a", "main")
	commitFile(t, root, "shared.txt", "a version\n", "a edit")

	runGit(t, root, "checkout", "main")
	commitFile(t, root, "shared.txt", "main version\n", "main edit")

	if err := MergeWorkspaceBranch(context.Background(), root, "branch-a"); !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("setup: merging branch-a returned %v, want a conflict", err)
	}
	resolution = "resolved by hand\n"
	if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte(resolution), 0o600); err != nil {
		t.Fatalf("write resolution: %v", err)
	}
	runGit(t, root, "add", "shared.txt")
	return root, resolution
}

// TestMergeWorkspaceBranchLeavesAnEarlierMergeAlone covers the case that could
// discard work: with branch-a's resolution staged, asking for branch-b must
// neither blame branch-b nor disturb the resolution.
func TestMergeWorkspaceBranchLeavesAnEarlierMergeAlone(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root, resolution := repoWithResolvedMerge(t)

	indexBefore := runGit(t, root, "ls-files", "--stage")
	mergeHeadBefore := runGit(t, root, "rev-parse", "MERGE_HEAD")
	headBefore := runGit(t, root, "rev-parse", "HEAD")

	err := MergeWorkspaceBranch(context.Background(), root, "branch-b")
	if errors.Is(err, ErrMergeConflict) {
		t.Fatalf("branch-a's merge was reported as a conflict of branch-b: %v", err)
	}
	var inProgress *MergeInProgressError
	if !errors.As(err, &inProgress) || !errors.Is(err, ErrMergeInProgress) {
		t.Fatalf("got %v, want a *MergeInProgressError wrapping ErrMergeInProgress", err)
	}
	if inProgress.Branch != "branch-b" {
		t.Fatalf("error names %q, want the branch that was not merged", inProgress.Branch)
	}

	if got := runGit(t, root, "ls-files", "--stage"); got != indexBefore {
		t.Fatalf("index changed:\nbefore %q\nafter  %q", indexBefore, got)
	}
	if got := runGit(t, root, "rev-parse", "MERGE_HEAD"); got != mergeHeadBefore {
		t.Fatalf("MERGE_HEAD moved from %s to %s", mergeHeadBefore, got)
	}
	if got := runGit(t, root, "rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("HEAD moved from %s to %s", headBefore, got)
	}
	content, err := os.ReadFile(filepath.Join(root, "shared.txt"))
	if err != nil {
		t.Fatalf("read shared.txt: %v", err)
	}
	if string(content) != resolution {
		t.Fatalf("shared.txt = %q, want the resolution %q", content, resolution)
	}
}

// TestMergeInProgressSeesALinkedWorktreesOwnMerge pins the per-worktree lookup:
// a merge in the main checkout does not block one in a linked worktree.
func TestMergeInProgressSeesALinkedWorktreesOwnMerge(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root, _ := repoWithResolvedMerge(t)
	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, root, "worktree", "add", "-b", "linked", linked, "main")

	if err := MergeWorkspaceBranch(context.Background(), linked, "branch-b"); err != nil {
		t.Fatalf("merging in a linked worktree while the main checkout is mid-merge: %v", err)
	}
	sha := runGit(t, root, "rev-parse", "branch-a")
	mergeHead := runGit(t, linked, "rev-parse", "--git-path", "MERGE_HEAD")
	if err := os.WriteFile(mergeHead, []byte(sha+"\n"), 0o600); err != nil {
		t.Fatalf("write %s: %v", mergeHead, err)
	}
	if err := MergeWorkspaceBranch(context.Background(), linked, "branch-a"); !errors.Is(err, ErrMergeInProgress) {
		t.Fatalf("got %v, want ErrMergeInProgress for the linked worktree's own merge", err)
	}
}

// TestMergeWorkspaceBranchIgnoresARefNamedMergeHead: a tag of that name resolves
// as a revision but is not a merge, and must not block merging forever.
func TestMergeWorkspaceBranchIgnoresARefNamedMergeHead(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root := repoWithFeatureBranch(t)
	runGit(t, root, "update-ref", "refs/tags/MERGE_HEAD", "main")

	if err := MergeWorkspaceBranch(context.Background(), root, "feature"); err != nil {
		t.Fatalf("MergeWorkspaceBranch: %v", err)
	}
}

// TestMergeWorkspaceBranchTimeoutIsItsOwnMerge asserts a merge this call started
// and was killed part-way through is still reported as this branch's, so the
// conflict dialog's abort stays reachable. Not parallel: it overrides seams.
func TestMergeWorkspaceBranchTimeoutIsItsOwnMerge(t *testing.T) {
	skipIfNoGit(t)
	stubOps(t)
	ops.allowRepoGitHooks = true // the hook below is what holds the merge open
	saved := mergeTimeout
	t.Cleanup(func() { mergeTimeout = saved })

	// git writes MERGE_HEAD before running prepare-commit-msg. A loaded machine
	// may not get that far within a short timeout, so retry with a longer one.
	for _, timeout := range []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second} {
		mergeTimeout = timeout
		root := repoWithFeatureBranch(t)
		reached := filepath.Join(t.TempDir(), "reached")
		hook := "#!/bin/sh\n: > '" + reached + "'\nexec sleep 120\n"
		if err := os.WriteFile(filepath.Join(root, ".git", "hooks", "prepare-commit-msg"), []byte(hook), 0o700); err != nil {
			t.Fatalf("write hook: %v", err)
		}

		err := MergeWorkspaceBranch(context.Background(), root, "feature")
		if _, statErr := os.Stat(reached); statErr != nil {
			t.Logf("merge did not reach the hook within %s: %v", timeout, err)
			continue
		}
		var conflict *MergeConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("got %v, want a *MergeConflictError for the merge this call left behind", err)
		}
		if conflict.Branch != "feature" {
			t.Fatalf("error names %q, want feature", conflict.Branch)
		}
		return
	}
	t.Fatal("the merge never reached its hook")
}

// TestMergeHeadMayBe covers the race the up-front check cannot close: a merge
// started by another process in between is recognized by its commit.
func TestMergeHeadMayBe(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root, _ := repoWithResolvedMerge(t)
	ctx := context.Background()

	if !mergeHeadMayBe(ctx, root, runGit(t, root, "rev-parse", "branch-a")) {
		t.Error("the merged commit itself was ruled out")
	}
	if mergeHeadMayBe(ctx, root, runGit(t, root, "rev-parse", "branch-b")) {
		t.Error("a different commit was accepted as the merge in progress")
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "MERGE_HEAD"), nil, 0o600); err != nil {
		t.Fatalf("truncate MERGE_HEAD: %v", err)
	}
	if !mergeHeadMayBe(ctx, root, runGit(t, root, "rev-parse", "branch-b")) {
		t.Error("an unreadable MERGE_HEAD ruled the merge out")
	}
}
