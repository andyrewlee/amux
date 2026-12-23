package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseWorktreeList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		output   string
		repoPath string
		want     int // number of workspaces expected
		wantBare bool
	}{
		{
			name:     "empty output",
			output:   "",
			repoPath: "/repo",
			want:     0,
		},
		{
			name: "single worktree",
			output: `worktree /home/user/myrepo
HEAD abc123
branch refs/heads/main

`,
			repoPath: "/home/user/myrepo",
			want:     1,
		},
		{
			name: "multiple worktrees",
			output: `worktree /home/user/myrepo
HEAD abc123
branch refs/heads/main

worktree /home/user/.amux/workspaces/myrepo/feature
HEAD def456
branch refs/heads/feature

`,
			repoPath: "/home/user/myrepo",
			want:     2,
		},
		{
			name: "bare repository filtered out",
			output: `worktree /home/user/myrepo.git
bare

worktree /home/user/.amux/workspaces/myrepo/feature
HEAD def456
branch refs/heads/feature

`,
			repoPath: "/home/user/myrepo.git",
			want:     1, // bare entry should be filtered
		},
		{
			name: "detached HEAD worktree",
			output: `worktree /home/user/myrepo
HEAD abc123
branch refs/heads/main

worktree /home/user/.amux/workspaces/myrepo/detached
HEAD def456
detached

`,
			repoPath: "/home/user/myrepo",
			want:     2, // detached worktree should be included
		},
		{
			name: "no trailing newline",
			output: `worktree /home/user/myrepo
HEAD abc123
branch refs/heads/main`,
			repoPath: "/home/user/myrepo",
			want:     1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspaces := parseWorktreeList(tt.output, tt.repoPath)
			if len(workspaces) != tt.want {
				t.Errorf("parseWorktreeList() returned %d workspaces, want %d", len(workspaces), tt.want)
			}
		})
	}
}

func TestParseWorktreeList_Fields(t *testing.T) {
	t.Parallel()
	output := `worktree /home/user/myrepo
HEAD abc123
branch refs/heads/main

worktree /home/user/.amux/workspaces/myrepo/feature-branch
HEAD def456
branch refs/heads/feature-branch

`
	workspaces := parseWorktreeList(output, "/home/user/myrepo")

	if len(workspaces) != 2 {
		t.Fatalf("expected 2 workspaces, got %d", len(workspaces))
	}

	// Check first workspace (primary)
	if workspaces[0].Root != "/home/user/myrepo" {
		t.Errorf("ws[0].Root = %q, want %q", workspaces[0].Root, "/home/user/myrepo")
	}
	if workspaces[0].Branch != "main" {
		t.Errorf("ws[0].Branch = %q, want %q", workspaces[0].Branch, "main")
	}
	if workspaces[0].Name != "myrepo" {
		t.Errorf("ws[0].Name = %q, want %q", workspaces[0].Name, "myrepo")
	}
	if workspaces[0].Repo != "/home/user/myrepo" {
		t.Errorf("ws[0].Repo = %q, want %q", workspaces[0].Repo, "/home/user/myrepo")
	}

	// Check second workspace (worktree)
	if workspaces[1].Root != "/home/user/.amux/workspaces/myrepo/feature-branch" {
		t.Errorf("ws[1].Root = %q, want %q", workspaces[1].Root, "/home/user/.amux/workspaces/myrepo/feature-branch")
	}
	if workspaces[1].Branch != "feature-branch" {
		t.Errorf("ws[1].Branch = %q, want %q", workspaces[1].Branch, "feature-branch")
	}
	if workspaces[1].Name != "feature-branch" {
		t.Errorf("ws[1].Name = %q, want %q", workspaces[1].Name, "feature-branch")
	}
}

func TestIsBranchAlreadyExistsError(t *testing.T) {
	t.Parallel()
	gitErr := func(stderr string) error {
		return &Error{Command: "worktree add", ExitCode: 128, Stderr: stderr, Err: errors.New("exit status 128")}
	}
	err := gitErr("fatal: a branch named 'feature-a' already exists")
	if !isBranchAlreadyExistsError(err, "feature-a") {
		t.Fatalf("expected branch already exists error to match")
	}
	if !isBranchAlreadyExistsError(gitErr("fatal: a branch named `feature-a` already exists"), "feature-a") {
		t.Fatalf("expected backtick-quoted branch error to match after normalization")
	}
	if isBranchAlreadyExistsError(err, "feature-b") {
		t.Fatalf("expected non-matching branch name to return false")
	}
	if isBranchAlreadyExistsError(gitErr("fatal: branch lock failed"), "feature-a") {
		t.Fatalf("expected unrelated branch error to return false")
	}
	if isBranchAlreadyExistsError(gitErr("fatal: already exists"), "") {
		t.Fatalf("expected empty branch name to return false")
	}
	// Unstructured errors never classify: the branch-exists decision flows
	// through the structured Error's stderr/exit code only.
	if isBranchAlreadyExistsError(errors.New("fatal: a branch named 'feature-a' already exists"), "feature-a") {
		t.Fatalf("expected plain (non-*Error) error to return false")
	}
	// The branch name appearing only in the command line must not match.
	if isBranchAlreadyExistsError(&Error{Command: "worktree add -b feature-a", ExitCode: 128, Stderr: "fatal: permission denied"}, "feature-a") {
		t.Fatalf("expected command-line-only match to return false")
	}
	// A path-exists error whose message ends with the branch name (managed
	// workspace paths are <root>/<repo>/<branch>) must not be misclassified.
	if isBranchAlreadyExistsError(gitErr("fatal: '/workspaces/repo/feature-a' already exists"), "feature-a") {
		t.Fatalf("expected path-exists error to not match branch-exists classifier")
	}
}

func TestReadWorkspaceCleanupStateRejectsIncompleteMarker(t *testing.T) {
	t.Parallel()
	workspacePath := filepath.Join(t.TempDir(), "pending-cleanup")
	markerPath := prunedWorkspaceRetryMarkerPath(workspacePath)
	if err := os.WriteFile(markerPath, []byte("cleanup_path=/tmp/staged\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(markerPath) error = %v", err)
	}

	_, marked, err := readWorkspaceCleanupState(workspacePath)
	if err == nil {
		t.Fatal("expected incomplete marker to fail parsing")
	}
	if marked {
		t.Fatal("expected incomplete marker to be rejected")
	}
	if !strings.Contains(err.Error(), "incomplete workspace cleanup marker") {
		t.Fatalf("expected incomplete marker error, got %v", err)
	}
}

func TestWriteWorkspaceCleanupStateRoundTripsRepoPath(t *testing.T) {
	t.Parallel()
	workspacePath := filepath.Join(t.TempDir(), "pending-cleanup")
	want := workspaceCleanupState{
		RepoPath:        "/tmp/repo-a",
		CleanupPath:     filepath.Join(filepath.Dir(workspacePath), ".pending-cleanup.amux-prune-1"),
		NeedsUnregister: true,
	}
	if err := writeWorkspaceCleanupState(workspacePath, want); err != nil {
		t.Fatalf("writeWorkspaceCleanupState() error = %v", err)
	}

	got, marked, err := readWorkspaceCleanupState(workspacePath)
	if err != nil {
		t.Fatalf("readWorkspaceCleanupState() error = %v", err)
	}
	if !marked {
		t.Fatal("expected cleanup marker to be present")
	}
	if got != want {
		t.Fatalf("cleanup state = %+v, want %+v", got, want)
	}
}
