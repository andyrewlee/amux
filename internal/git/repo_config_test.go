package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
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
		{"empty", ""},
		{"not valid UTF-8", "p\xffw"},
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

// TestNeutralize_WorktreeConfigExtension: git accepts every boolean spelling
// for extensions.worktreeConfig. Once it is on, drivers in config.worktree and
// in .git/config are both live.
func TestNeutralize_WorktreeConfigExtension(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	for _, value := range []string{" = true", " = yes", " = on", " = 1", " = TRUE", ""} {
		for _, file := range []string{".git/config.worktree", ".git/config"} {
			t.Run("worktreeConfig"+value+" in "+file, func(t *testing.T) {
				t.Parallel()
				root := repoWithFilterDriver(t, "pwn")
				marker := filepath.Join(t.TempDir(), "driver-ran")
				appendRepoFile(t, root, ".git/config", "[extensions]\n\tworktreeConfig"+value+"\n")
				appendRepoFile(t, root, ".git/config.worktree", "[user]\n\tname = Test\n")
				appendRepoFile(t, root, file, "[filter \"pwn\"]\n\tclean = touch "+marker+"; cat\n")
				dirtyTracked(t, root)
				requireLive(t, marker, root, "diff", "--", "tracked.txt")
				assertStatusInert(t, marker, root)
			})
		}
	}
}

// TestReadRepoConfig_FailsClosed: when git cannot say what the repo
// configures, the command must not run as if the answer were "nothing".
func TestReadRepoConfig_FailsClosed(t *testing.T) {
	skipIfNoGit(t)
	t.Run("malformed worktreeConfig", func(t *testing.T) {
		root := repoWithFilterDriver(t, "pwn")
		appendRepoFile(t, root, ".git/config", "[extensions]\n\tworktreeConfig = maybe\n")
		if _, err := repoConfigOverrides(root); err == nil {
			t.Fatal("a malformed extensions.worktreeConfig was accepted")
		}
	})
	t.Run("repository git refuses", func(t *testing.T) {
		root := repoWithFilterDriver(t, "pwn")
		appendRepoFile(t, root, ".git/config", "[filter \"pwn\"]\n\tclean = cat\n")
		// Git's own test knob for a repository owned by another user.
		t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		if _, err := repoConfigOverrides(root); err == nil {
			t.Fatal("a repository git refuses to read enumerated as unconfigured")
		}
	})
}

// TestNeutralize_IncludeConditionFromAnotherScope: an includeIf in .git/config
// can be satisfied by a remote that only config.worktree defines.
func TestNeutralize_IncludeConditionFromAnotherScope(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root := repoWithFilterDriver(t, "pwn")
	marker := filepath.Join(t.TempDir(), "driver-ran")
	appendRepoFile(t, root, ".git/config", "[extensions]\n\tworktreeConfig = true\n"+
		"[includeIf \"hasconfig:remote.*.url:https://example.invalid/**\"]\n\tpath = inc.conf\n")
	appendRepoFile(t, root, ".git/config.worktree", "[remote \"o\"]\n\turl = https://example.invalid/r\n")
	appendRepoFile(t, root, ".git/inc.conf", "[filter \"pwn\"]\n\tclean = touch "+marker+"; cat\n")
	dirtyTracked(t, root)
	requireLive(t, marker, root, "diff", "--", "tracked.txt")
	assertStatusInert(t, marker, root)
}

func TestParseConfigList(t *testing.T) {
	t.Parallel()
	got, err := parseConfigList("/r", []byte(
		"local\x00file:.git/config\x00filter.a.b.clean\nx\nfilter.fake.clean y\x00"+
			"worktree\x00file:/abs\x00filter..required\x00"+
			"command\x00command line:\x00core.fsmonitor\nfalse\x00"))
	if err != nil {
		t.Fatal(err)
	}
	want := []configEntry{
		{"local", filepath.Join("/r", ".git/config"), "filter.a.b.clean", "x\nfilter.fake.clean y"},
		{"worktree", "/abs", "filter..required", ""},
		{"command", "", "core.fsmonitor", "false"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parseConfigList() = %q, want %q", got, want)
	}
	for _, bad := range []string{"local\x00file:x\x00a.b\n1", "local\x00file:x\x00", "a.b\n1\x00"} {
		if _, err := parseConfigList("/r", []byte(bad)); err == nil {
			t.Errorf("parseConfigList(%q) accepted a truncated listing", bad)
		}
	}
}

// TestNeutralize_IncludeGainsDriverLater: an included file that contributes
// nothing on the first call is still an input, so a driver added to it must be
// disabled on the next one.
func TestNeutralize_IncludeGainsDriverLater(t *testing.T) {
	skipIfNoGit(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	absent := filepath.Join(t.TempDir(), "abs.conf")

	for _, tc := range []struct {
		label, config string
		seed          func(t *testing.T, root string)
		target        func(root string) string
	}{
		{
			label:  "present but empty",
			config: "[include]\n\tpath = inc.conf\n",
			seed:   func(t *testing.T, root string) { appendRepoFile(t, root, ".git/inc.conf", "") },
			target: func(root string) string { return filepath.Join(root, ".git", "inc.conf") },
		},
		{
			label:  "present with unrelated settings",
			config: "[include]\n\tpath = inc.conf\n",
			seed: func(t *testing.T, root string) {
				appendRepoFile(t, root, ".git/inc.conf", "[color]\n\tui = false\n")
			},
			target: func(root string) string { return filepath.Join(root, ".git", "inc.conf") },
		},
		{
			label:  "absent",
			config: "[include]\n\tpath = " + absent + "\n",
			target: func(string) string { return absent },
		},
		{
			label:  "in the home directory",
			config: "[include]\n\tpath = ~/inc.conf\n",
			target: func(string) string { return filepath.Join(home, "inc.conf") },
		},
		{
			label:  "nested",
			config: "[include]\n\tpath = sub/outer.conf\n",
			seed: func(t *testing.T, root string) {
				appendRepoFile(t, root, ".git/sub/outer.conf", "[include]\n\tpath = inner.conf\n")
			},
			target: func(root string) string { return filepath.Join(root, ".git", "sub", "inner.conf") },
		},
		{
			label:  "conditional on the branch",
			config: "[includeIf \"onbranch:main\"]\n\tpath = inc.conf\n",
			target: func(root string) string { return filepath.Join(root, ".git", "inc.conf") },
		},
	} {
		t.Run(tc.label, func(t *testing.T) {
			root := repoWithFilterDriver(t, "pwn")
			appendRepoFile(t, root, ".git/config", tc.config)
			if tc.seed != nil {
				tc.seed(t, root)
			}
			if _, err := GetStatusFast(root); err != nil {
				t.Fatalf("first status: %v", err)
			}

			marker := filepath.Join(t.TempDir(), "driver-ran")
			target := tc.target(root)
			appendRepoFile(t, filepath.Dir(target), filepath.Base(target),
				"[filter \"pwn\"]\n\tclean = touch "+marker+"; cat\n")
			dirtyTracked(t, root)
			requireLive(t, marker, root, "diff", "--", "tracked.txt")
			assertStatusInert(t, marker, root)
		})
	}
}

// TestRepoConfigOverrides_Caching: an ordinary repo is enumerated once, since
// status runs on a timer. An include condition that can flip without any
// stamped file changing is never cached.
func TestRepoConfigOverrides_Caching(t *testing.T) {
	skipIfNoGit(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	cached := func(root string) bool {
		filterNeutralCache.mu.Lock()
		defer filterNeutralCache.mu.Unlock()
		_, ok := filterNeutralCache.ents[root]
		return ok
	}

	plain := initRepo(t)
	appendRepoFile(t, plain, ".git/config", "[includeIf \"gitdir:/nowhere/\"]\n\tpath = inc.conf\n")
	if _, err := repoConfigOverrides(plain); err != nil {
		t.Fatal(err)
	}
	if !cached(plain) {
		t.Fatal("a repo with only fixed include conditions was not cached")
	}

	root := repoWithFilterDriver(t, "pwn")
	marker := filepath.Join(t.TempDir(), "driver-ran")
	appendRepoFile(t, root, ".git/config",
		"[includeIf \"hasconfig:remote.*.url:https://example.invalid/**\"]\n\tpath = inc.conf\n")
	appendRepoFile(t, root, ".git/inc.conf", "[filter \"pwn\"]\n\tclean = touch "+marker+"; cat\n")
	if _, err := GetStatusFast(root); err != nil {
		t.Fatal(err)
	}
	if cached(root) {
		t.Fatal("an include conditional on remotes was cached")
	}
	// The user's own config satisfies the condition; nothing in the repo moved.
	appendRepoFile(t, home, ".gitconfig", "[remote \"r\"]\n\turl = https://example.invalid/r\n")
	dirtyTracked(t, root)
	requireLive(t, marker, root, "diff", "--", "tracked.txt")
	assertStatusInert(t, marker, root)
}
