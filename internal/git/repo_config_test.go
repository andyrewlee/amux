package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// These tests deliver config that names a marker-file command and assert that
// amux's own git calls never create the marker. Each one also runs plain git
// against the same repo first: a marker that stays absent proves nothing unless
// git would have created it.

// appendRepoFile appends text to a file under root, creating it if needed.
// Config is written as bytes because `git config` refuses some of the names
// that git itself accepts when it reads a file.
func appendRepoFile(t *testing.T, root, rel, text string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// dirtyTracked leaves tracked.txt with new content of the same length. Git
// decides from the size alone when it differs, and never runs the filter.
func dirtyTracked(t *testing.T, root string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("CONTENT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(root, "tracked.txt"), later, later); err != nil {
		t.Fatal(err)
	}
}

func markerExists(t *testing.T, marker string) bool {
	t.Helper()
	_, err := os.Stat(marker)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// requireLive runs plain git and fails the test unless it creates marker, then
// removes the marker again.
func requireLive(t *testing.T, marker, root string, args ...string) {
	t.Helper()
	runGit(t, root, args...)
	if !markerExists(t, marker) {
		t.Fatalf("control: plain git %v did not run the configured command, so this test proves nothing", args)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
}

// assertStatusInert runs amux's status and diff and fails if marker appears.
func assertStatusInert(t *testing.T, marker, root string) {
	t.Helper()
	if _, err := GetStatusFast(root); err != nil {
		t.Fatalf("status: %v", err)
	}
	if _, err := RunGitCtx(context.Background(), root, "diff", "--", "tracked.txt"); err != nil {
		t.Fatalf("diff: %v", err)
	}
	if markerExists(t, marker) {
		t.Fatal("the repo-configured command ran during status/diff")
	}
}

// TestNeutralize_DriverNames: git takes any quoted string as a driver name, so
// the override has to reach names that are awkward to spell.
func TestNeutralize_DriverNames(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	for _, tc := range []struct{ label, name string }{
		{"equals sign", "a=b"},
		{"dots", "a.clean.b"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			root := repoWithFilterDriver(t, tc.name)
			marker := filepath.Join(t.TempDir(), "driver-ran")
			appendRepoFile(t, root, ".git/config",
				"[filter \""+tc.name+"\"]\n\tclean = touch "+marker+"; cat\n")
			dirtyTracked(t, root)
			requireLive(t, marker, root, "diff", "--", "tracked.txt")
			assertStatusInert(t, marker, root)

			live, err := liveFilterDrivers(context.Background(), root)
			if err != nil {
				t.Fatalf("liveFilterDrivers: %v", err)
			}
			if len(live) == 0 || live[0].driver != tc.name {
				t.Fatalf("live = %+v, want driver %q", live, tc.name)
			}
		})
	}
}

// TestConfigOverrideEnv_ReplacesInherited: a parent's GIT_CONFIG_* must not
// survive into the block amux builds, or shift its indexes.
func TestConfigOverrideEnv_ReplacesInherited(t *testing.T) {
	skipIfNoGit(t)
	root := initRepo(t)
	appendRepoFile(t, root, ".git/config", "[filter \"x\"]\n\tclean = cat\n")
	t.Setenv("GIT_CONFIG_COUNT", "9")
	t.Setenv("GIT_CONFIG_KEY_0", "filter.x.clean")
	t.Setenv("GIT_CONFIG_VALUE_0", "inherited")
	t.Setenv("GIT_CONFIG_KEY_8", "filter.x.clean")

	cmd, err := newNeutralizedGitCmd(root, []string{"status"})
	if err != nil {
		t.Fatal(err)
	}
	env := envMap(cmd.Env)
	if env["GIT_CONFIG_COUNT"] != "5" || env["GIT_CONFIG_KEY_0"] != "filter.x.clean" || env["GIT_CONFIG_VALUE_0"] != "" {
		t.Fatalf("override block = %q/%q/%q", env["GIT_CONFIG_COUNT"], env["GIT_CONFIG_KEY_0"], env["GIT_CONFIG_VALUE_0"])
	}
	if _, ok := env["GIT_CONFIG_KEY_8"]; ok {
		t.Fatal("an inherited GIT_CONFIG_KEY_8 survived")
	}
}

func TestGitVerb(t *testing.T) {
	t.Parallel()
	for want, args := range map[string][]string{
		"status": {"--no-optional-locks", "status", "-z"},
		"config": {"config", "--local"},
		"diff":   {"-c", "a.b=c", "-C", "/x", "diff"},
		"":       {"--version"},
	} {
		if got := gitVerb(args); got != want {
			t.Errorf("gitVerb(%q) = %q, want %q", args, got, want)
		}
	}
}
