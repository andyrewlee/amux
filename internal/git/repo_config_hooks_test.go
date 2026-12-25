package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// configHook renders a hook declared in config rather than in .git/hooks.
func configHook(name, event, marker string) string {
	return "[hook \"" + name + "\"]\n\tevent = " + event + "\n\tcommand = touch " + marker + "\n"
}

// skipIfNoConfigHooks skips unless this git runs hooks declared in config.
// root must already declare one for post-commit.
func skipIfNoConfigHooks(t *testing.T, root string) {
	t.Helper()
	cmd := exec.Command("git", "hook", "list", "post-commit")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("this git has no `git hook list`, so it does not run config-defined hooks (needs 2.54): %v\n%s", err, out)
	}
}

// TestNeutralize_ConfigDefinedHooks: core.hooksPath hides .git/hooks but not
// hooks a repo declares in config; creating a workspace and committing in it
// must run neither.
func TestNeutralize_ConfigDefinedHooks(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	for _, tc := range []struct{ label, name, file string }{
		{"plain name", "h", ".git/config"},
		{"equals sign", "a=b", ".git/config"},
		{"empty name", "", ".git/config"},
		{"included file", "h", ".git/inc.conf"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			root := initRepo(t)
			dir := t.TempDir()
			marker := filepath.Join(dir, "hook-ran")
			appendRepoFile(t, root, ".git/config", "[include]\n\tpath = inc.conf\n")
			appendRepoFile(t, root, tc.file, configHook(tc.name, "post-commit", marker)+"\tevent = post-checkout\n")
			skipIfNoConfigHooks(t, root)
			requireLive(t, marker, root, "worktree", "add", filepath.Join(dir, "control"), "-b", "control")
			requireLive(t, marker, root, "commit", "--allow-empty", "-m", "control")

			ws := filepath.Join(dir, "ws")
			if _, err := CreateWorkspaceWithResult(root, ws, "new-branch", "main"); err != nil {
				t.Fatalf("CreateWorkspaceWithResult: %v", err)
			}
			if markerExists(t, marker) {
				t.Fatal("the config-defined hook ran during worktree add")
			}
			if err := os.WriteFile(filepath.Join(ws, "new.txt"), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := CommitAll(context.Background(), ws, "work"); err != nil {
				t.Fatalf("CommitAll: %v", err)
			}
			if markerExists(t, marker) {
				t.Fatal("the config-defined hook ran during commit")
			}
		})
	}
}

// TestNeutralize_GlobalCommandsStillRun: the user's own config is not the
// repo's. A filter and a hook from ~/.gitconfig keep running, even in a repo
// whose own driver and hook are disabled.
func TestNeutralize_GlobalCommandsStillRun(t *testing.T) {
	skipIfNoGit(t)
	root := repoWithFilterDriver(t, "mine")
	dir := t.TempDir()
	filterRan, hookRan, repoRan := filepath.Join(dir, "filter"), filepath.Join(dir, "hook"), filepath.Join(dir, "repo")

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	appendRepoFile(t, home, ".gitconfig",
		"[filter \"mine\"]\n\tclean = touch "+filterRan+"; cat\n"+configHook("mine", "post-commit", hookRan))
	appendRepoFile(t, root, ".git/config",
		"[filter \"theirs\"]\n\tclean = touch "+repoRan+"; cat\n"+configHook("theirs", "post-commit", repoRan))
	dirtyTracked(t, root)

	if _, err := RunGitCtx(context.Background(), root, "diff", "--", "tracked.txt"); err != nil {
		t.Fatalf("diff: %v", err)
	}
	if !markerExists(t, filterRan) {
		t.Fatal("the user's globally configured filter did not run")
	}
	skipIfNoConfigHooks(t, root)
	if err := CommitAll(context.Background(), root, "work"); err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if !markerExists(t, hookRan) {
		t.Fatal("the user's globally configured hook did not run")
	}
	if markerExists(t, repoRan) {
		t.Fatal("a repo-configured command ran")
	}
}
