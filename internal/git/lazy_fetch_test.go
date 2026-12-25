package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// partialClone returns a blob-less clone whose configured upload-pack creates
// marker whenever git fetches. Its origin has a "feature" branch that changes
// file.txt and binds it to a merge driver; none of that branch's blobs are
// local.
func partialClone(t *testing.T) (root, marker string) {
	t.Helper()
	up := initRepo(t)
	runGit(t, up, "config", "uploadpack.allowFilter", "true")
	runGit(t, up, "config", "uploadpack.allowAnySHA1InWant", "true")
	commitFile(t, up, "file.txt", "one\n", "one")
	runGit(t, up, "checkout", "-q", "-b", "feature")
	commitFile(t, up, ".gitattributes", "*.txt merge=pwn\n", "attribute")
	commitFile(t, up, "file.txt", "two\n", "two")
	runGit(t, up, "checkout", "-q", "main")

	dir := t.TempDir()
	root, marker = filepath.Join(dir, "clone"), filepath.Join(dir, "fetched")
	runGit(t, dir, "clone", "-q", "--filter=blob:none", "file://"+up, root)
	runGit(t, root, "config", "user.name", "Test")
	runGit(t, root, "config", "user.email", "test@example.com")
	runGit(t, root, "branch", "--no-track", "feature", "origin/feature")
	runGit(t, root, "config", "remote.origin.uploadpack", "touch "+marker+"; git-upload-pack")
	return root, marker
}

// TestNoLazyFetch_ReadsDoNotFetch: a diff that needs a missing object fails
// instead of running the transport command the repo configures.
func TestNoLazyFetch_ReadsDoNotFetch(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root, marker := partialClone(t)
	probe := exec.Command("git", "diff", "main", "feature")
	probe.Dir = root
	probe.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	if err := probe.Run(); err == nil {
		t.Skip("this git ignores GIT_NO_LAZY_FETCH (needs 2.45)")
	}

	if _, err := RunGitCtx(context.Background(), root, "diff", "--no-ext-diff", "main", "feature"); err == nil {
		t.Fatal("diff succeeded without the missing blobs")
	}
	if markerExists(t, marker) {
		t.Fatal("a read-only diff fetched through the repo-configured upload-pack")
	}
	requireLive(t, marker, root, "diff", "main", "feature")
}

// TestNoLazyFetch_MutationsStillFetch: checking out a branch of a real partial
// clone has to download its blobs.
func TestNoLazyFetch_MutationsStillFetch(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root, _ := partialClone(t)
	ws := filepath.Join(t.TempDir(), "ws")
	if err := AttachWorkspaceWorktree(root, ws, "feature"); err != nil {
		t.Fatalf("AttachWorkspaceWorktree: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(ws, "file.txt")); err != nil || string(got) != "two\n" {
		t.Fatalf("file.txt = %q, %v; want the fetched content", got, err)
	}
}

// TestNoLazyFetch_MergeGateSeesMissingAttributes: the incoming branch's
// .gitattributes is not local yet. The gate has to download it, because git
// answers "unspecified" for attributes it cannot read.
func TestNoLazyFetch_MergeGateSeesMissingAttributes(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root, _ := partialClone(t)
	runGit(t, root, "config", "merge.pwn.driver", "true")
	err := MergeWorkspaceBranch(context.Background(), root, "feature")
	if err == nil || !strings.Contains(err.Error(), "refusing") || !strings.Contains(err.Error(), "pwn") {
		t.Fatalf("MergeWorkspaceBranch() = %v, want a refusal naming the driver", err)
	}
}

func TestNoLazyFetch_Verbs(t *testing.T) {
	stubOps(t)
	t.Setenv("GIT_NO_LAZY_FETCH", "")
	noFetch := func(args ...string) bool {
		return envMap(newGitCmd(t.TempDir(), args...).Env)["GIT_NO_LAZY_FETCH"] == "1"
	}
	ops.allowRepoGitHooks = false
	for _, args := range [][]string{{"--no-optional-locks", "status"}, {"diff"}, {"config", "--list"}} {
		if !noFetch(args...) {
			t.Errorf("%v may fetch", args)
		}
	}
	for _, args := range [][]string{{"worktree", "add"}, {"merge"}, {"add", "-A"}, {"commit"}, {"check-attr"}, {"ls-tree"}} {
		if noFetch(args...) {
			t.Errorf("%v cannot fetch", args)
		}
	}
	ops.allowRepoGitHooks = true
	if noFetch("status") {
		t.Error("the AMUX_ALLOW_GIT_HOOKS opt-in did not restore lazy fetching")
	}
}
