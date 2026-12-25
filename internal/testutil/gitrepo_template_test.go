package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func skipWithoutGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// TestInitRepoCopyMatchesFreshRepo compares the first repository for a branch,
// which git builds, with the second, which is written from the template.
func TestInitRepoCopyMatchesFreshRepo(t *testing.T) {
	skipWithoutGit(t)
	fresh := InitRepoWithBranch(t, "template-match")
	copied := InitRepoWithBranch(t, "template-match")

	want, err := readTemplate(fresh)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readTemplate(copied)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("copy has %d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].path != want[i].path || got[i].mode != want[i].mode {
			t.Errorf("entry %d = %s %v, want %s %v", i, got[i].path, got[i].mode, want[i].path, want[i].mode)
		}
		// The index holds each repository's own inode numbers and times.
		if want[i].path != ".git/index" && !slices.Equal(got[i].data, want[i].data) {
			t.Errorf("%s differs from a fresh repository", want[i].path)
		}
	}
	RunGit(t, copied, "fsck", "--strict")
}

func TestInitRepoCopyIsIndependent(t *testing.T) {
	skipWithoutGit(t)
	first := InitRepoWithBranch(t, "template-independent")
	second := InitRepoWithBranch(t, "template-independent")
	third := InitRepoWithBranch(t, "template-independent")

	files, err := readTemplate(second)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		var infos []os.FileInfo
		for _, root := range []string{first, second, third} {
			info, err := os.Stat(filepath.Join(root, f.path))
			if err != nil {
				t.Fatal(err)
			}
			infos = append(infos, info)
		}
		if os.SameFile(infos[0], infos[1]) || os.SameFile(infos[1], infos[2]) {
			t.Errorf("%s is shared between repositories", f.path)
		}
	}
	if _, err := os.Stat(filepath.Join(second, ".git", "objects", "info", "alternates")); !os.IsNotExist(err) {
		t.Errorf("copy borrows objects through alternates (stat err = %v)", err)
	}

	RunGit(t, second, "commit", "--allow-empty", "-m", "only here")
	RunGit(t, second, "config", "user.name", "Changed")
	for _, root := range []string{first, third, InitRepoWithBranch(t, "template-independent")} {
		if n := RunGit(t, root, "rev-list", "--count", "HEAD"); n != "1" {
			t.Errorf("commit count = %s after committing to a sibling, want 1", n)
		}
		if name := RunGit(t, root, "config", "user.name"); name != "Test" {
			t.Errorf("user.name = %q after configuring a sibling, want Test", name)
		}
	}
}

// TestInitRepoCopyHasCleanIndex reads the index without refreshing it:
// diff-files reports a stat mismatch that `git status` would quietly repair.
func TestInitRepoCopyHasCleanIndex(t *testing.T) {
	skipWithoutGit(t)
	InitRepoWithBranch(t, "template-clean")
	copied := InitRepoWithBranch(t, "template-clean")
	if out := RunGit(t, copied, "diff-files"); out != "" {
		t.Fatalf("copied index is stat-dirty: %s", out)
	}
}

func TestInitRepoDoesNotLeakConfigBetweenEnvironments(t *testing.T) {
	skipWithoutGit(t)
	const branch = "template-env"
	t.Run("other home", func(t *testing.T) {
		home := t.TempDir()
		hooks := filepath.Join(home, "tmpl", "hooks")
		if err := os.MkdirAll(hooks, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(hooks, "leaked"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := "[init]\n\ttemplateDir = " + filepath.Join(home, "tmpl") + "\n"
		if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
		if _, err := os.Stat(filepath.Join(InitRepoWithBranch(t, branch), ".git", "hooks", "leaked")); err != nil {
			t.Fatalf("the test's own git config was not used: %v", err)
		}
	})
	if _, err := os.Stat(filepath.Join(InitRepoWithBranch(t, branch), ".git", "hooks", "leaked")); !os.IsNotExist(err) {
		t.Fatalf("another test's git config reached this repository (stat err = %v)", err)
	}
}
