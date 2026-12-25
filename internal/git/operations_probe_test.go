package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProbeRepository covers the definite answers against real git. The forged
// commondir case lives in TestDeliveredCommondir_Refused.
func TestProbeRepository(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)

	// A .git directory with nothing in it passes amux's cheap path validation.
	hollow := t.TempDir()
	if err := os.Mkdir(filepath.Join(hollow, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
		want bool
	}{
		{"valid repo", initRepo(t), true},
		{"non-repo directory", t.TempDir(), false},
		{"hollow .git directory", hollow, false},
		{"missing path", filepath.Join(t.TempDir(), "missing"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ProbeRepository(tc.path)
			if err != nil {
				t.Fatalf("ProbeRepository() error = %v, want a definite answer", err)
			}
			if got != tc.want {
				t.Fatalf("ProbeRepository() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestProbeRepository_UnprovenIsAnError pins the other half: when git did not
// answer the question, the probe must not answer it either.
func TestProbeRepository_UnprovenIsAnError(t *testing.T) {
	repo := t.TempDir()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"timeout", fmt.Errorf("git rev-parse --git-dir: %w", context.DeadlineExceeded)},
		{"git could not be launched", newGitError([]string{"rev-parse"}, "", errors.New("exec: \"git\": executable file not found in $PATH"))},
		{"dubious ownership", &Error{ExitCode: 128, Stderr: "fatal: detected dubious ownership in repository at '/repo'"}},
		{"wording outside a git exit", &Error{ExitCode: -1, Stderr: "fatal: not a git repository"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubOps(t)
			ops.runGitCtx = func(context.Context, string, ...string) (string, error) { return "", tc.err }
			isRepo, err := ProbeRepository(repo)
			if isRepo || !errors.Is(err, tc.err) {
				t.Fatalf("ProbeRepository() = %v, %v; want false and the cause", isRepo, err)
			}
		})
	}
}

// TestProbeRepository_TimeoutOnMissingPath: a deadline outranks the stat
// fallback, so a volume that hung git is not called absent.
func TestProbeRepository_TimeoutOnMissingPath(t *testing.T) {
	stubOps(t)
	ops.runGitCtx = func(context.Context, string, ...string) (string, error) {
		return "", context.DeadlineExceeded
	}
	_, err := ProbeRepository(filepath.Join(t.TempDir(), "missing"))
	if err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("ProbeRepository() error = %v, want the timeout", err)
	}
}

// TestProbeRepository_OtherOwnerIsAnError runs real git against a repository it
// refuses because another user owns it. That is a repository amux cannot read,
// not a missing one, so the project must not be dropped over it.
func TestProbeRepository_OtherOwnerIsAnError(t *testing.T) {
	skipIfNoGit(t)
	repo := initRepo(t)
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	isRepo, err := ProbeRepository(repo)
	if isRepo || err == nil || !strings.Contains(err.Error(), "dubious ownership") {
		t.Fatalf("ProbeRepository() = %v, %v; want git's ownership error", isRepo, err)
	}
}
