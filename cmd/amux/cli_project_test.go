package main

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
)

// TestProjectRename_RepositoryProbe pins the two failures apart: a path git
// rejected is "not found" (3), a path git could not be asked about is an
// ordinary failure (1) that names the cause. HOME is a temp dir so nothing can
// reach the real registry.
func TestProjectRename_RepositoryProbe(t *testing.T) {
	for _, tc := range []struct {
		name     string
		probeErr error
		wantCode int
		want     string
	}{
		{"not a repository", nil, 3, "is not a git repository"},
		{"could not check", context.DeadlineExceeded, 1, "could not check whether"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			orig := probeGitRepository
			probeGitRepository = func(string) (bool, error) { return false, tc.probeErr }
			t.Cleanup(func() { probeGitRepository = orig })

			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			origStderr := os.Stderr
			os.Stderr = w
			code := runProjectRenameCommand([]string{t.TempDir(), "new-name"})
			os.Stderr = origStderr
			w.Close()
			out, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			if code != tc.wantCode || !strings.Contains(string(out), tc.want) {
				t.Fatalf("code=%d stderr=%q, want %d and %q", code, out, tc.wantCode, tc.want)
			}
			if tc.probeErr != nil && !strings.Contains(string(out), tc.probeErr.Error()) {
				t.Fatalf("stderr=%q does not name the cause", out)
			}
		})
	}
}
