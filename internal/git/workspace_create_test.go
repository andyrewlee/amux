package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateWorkspace_RetryUsesFreshContext(t *testing.T) {
	stubOps(t)
	stubFilterDriverGate(t)

	var firstCtx context.Context
	call := 0
	ops.runGitCtx = func(ctx context.Context, _ string, args ...string) (string, error) {
		call++
		switch call {
		case 1:
			firstCtx = ctx
			if got, want := strings.Join(args, " "), "worktree add -b feature-ws -- /tmp/ws HEAD"; got != want {
				t.Fatalf("first call args = %q, want %q", got, want)
			}
			return "", &Error{Command: "worktree add", ExitCode: 128, Stderr: "fatal: a branch named 'feature-ws' already exists", Err: errors.New("exit status 128")}
		case 2:
			if firstCtx == nil {
				t.Fatalf("expected first context to be captured")
			}
			if ctx == firstCtx {
				t.Fatalf("expected retry to use a fresh context")
			}
			if got, want := strings.Join(args, " "), "worktree add -- /tmp/ws feature-ws"; got != want {
				t.Fatalf("retry args = %q, want %q", got, want)
			}
			return "", nil
		default:
			t.Fatalf("unexpected call %d", call)
			return "", nil
		}
	}

	if err := CreateWorkspace("/tmp/repo", "/tmp/ws", "feature-ws", "HEAD"); err != nil {
		t.Fatalf("CreateWorkspace() error = %v", err)
	}
	if call != 2 {
		t.Fatalf("ops.runGitCtx calls = %d, want 2", call)
	}
}

func TestCreateWorkspaceClearsOrphanedCleanupMarker(t *testing.T) {
	stubOps(t)
	stubFilterDriverGate(t)

	workspacePath := filepath.Join(t.TempDir(), "pending-cleanup")
	if err := writeWorkspaceCleanupState(workspacePath, workspaceCleanupState{
		RepoPath:        "/tmp/repo",
		CleanupPath:     filepath.Join(filepath.Dir(workspacePath), ".pending-cleanup.amux-prune-1"),
		NeedsUnregister: false,
	}); err != nil {
		t.Fatalf("writeWorkspaceCleanupState() error = %v", err)
	}
	ops.runGitCtx = func(ctx context.Context, _ string, args ...string) (string, error) {
		if got, want := strings.Join(args, " "), "worktree add -b feature-ws -- "+workspacePath+" HEAD"; got != want {
			t.Fatalf("worktree add args = %q, want %q", got, want)
		}
		return "", nil
	}

	err := CreateWorkspace("/tmp/repo", workspacePath, "feature-ws", "HEAD")
	if err != nil {
		t.Fatalf("expected orphaned cleanup marker to be cleared, got %v", err)
	}
	if _, err := os.Stat(prunedWorkspaceRetryMarkerPath(workspacePath)); !os.IsNotExist(err) {
		t.Fatalf("expected cleanup marker to be cleared, err=%v", err)
	}
}

func TestCreateWorkspaceRejectsMarkerWrittenBeforeRenameEvenIfLivePathIsRegistered(t *testing.T) {
	stubOps(t)
	stubFilterDriverGate(t)

	workspaceRoot := t.TempDir()
	workspacePath := filepath.Join(workspaceRoot, "pending-cleanup")
	stagedPath := filepath.Join(workspaceRoot, ".pending-cleanup.amux-prune-1")
	if err := os.MkdirAll(filepath.Join(workspacePath, "nested"), 0o755); err != nil {
		t.Fatalf("MkdirAll(workspacePath) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(workspacePath, "nested", "file.txt"), []byte("content"), 0o644); err != nil {
		t.Fatalf("WriteFile(file.txt) error = %v", err)
	}
	if err := writeWorkspaceCleanupState(workspacePath, workspaceCleanupState{
		RepoPath:        "/tmp/repo",
		CleanupPath:     stagedPath,
		NeedsUnregister: true,
	}); err != nil {
		t.Fatalf("writeWorkspaceCleanupState() error = %v", err)
	}

	ops.unregisterWorktreeCtx = func(context.Context, string, string) error {
		t.Fatal("expected same-path registered workspace to be rejected before unregister")
		return nil
	}
	ops.removeWorkspacePathCtx = func(context.Context, string) error {
		t.Fatal("expected same-path registered workspace to be rejected before cleanup delete")
		return nil
	}

	err := CreateWorkspace("/tmp/repo", workspacePath, "feature-ws", "HEAD")
	if err == nil {
		t.Fatal("expected CreateWorkspace() to reject same-path registered workspace during pending cleanup")
	}
	if !strings.Contains(err.Error(), "pending cleanup remains") {
		t.Fatalf("expected pending cleanup conflict, got %v", err)
	}
}

func TestCreateWorkspaceRejectsReusedPathDuringPendingCleanup(t *testing.T) {
	stubFilterDriverGate(t)
	workspaceRoot := t.TempDir()
	workspacePath := filepath.Join(workspaceRoot, "pending-cleanup")
	stagedPath := filepath.Join(workspaceRoot, ".pending-cleanup.amux-prune-1")
	if err := os.MkdirAll(workspacePath, 0o755); err != nil {
		t.Fatalf("MkdirAll(workspacePath) error = %v", err)
	}
	if err := os.MkdirAll(stagedPath, 0o755); err != nil {
		t.Fatalf("MkdirAll(stagedPath) error = %v", err)
	}
	if err := writeWorkspaceCleanupState(workspacePath, workspaceCleanupState{CleanupPath: filepath.Clean(stagedPath)}); err != nil {
		t.Fatalf("writeWorkspaceCleanupState() error = %v", err)
	}

	err := CreateWorkspace("/tmp/repo", workspacePath, "feature-ws", "HEAD")
	if err == nil {
		t.Fatal("expected CreateWorkspace() to reject reused workspace path during pending cleanup")
	}
	if !strings.Contains(err.Error(), "pending cleanup remains") {
		t.Fatalf("expected reused path error, got %v", err)
	}
}

func TestCreateWorkspaceRejectsMarkerWrittenBeforeRenameWhenLivePathNotRegistered(t *testing.T) {
	stubOps(t)
	stubFilterDriverGate(t)

	workspaceRoot := t.TempDir()
	workspacePath := filepath.Join(workspaceRoot, "pending-cleanup")
	stagedPath := filepath.Join(workspaceRoot, ".pending-cleanup.amux-prune-1")
	if err := os.MkdirAll(workspacePath, 0o755); err != nil {
		t.Fatalf("MkdirAll(workspacePath) error = %v", err)
	}
	if err := writeWorkspaceCleanupState(workspacePath, workspaceCleanupState{
		RepoPath:        "/tmp/repo",
		CleanupPath:     stagedPath,
		NeedsUnregister: false,
	}); err != nil {
		t.Fatalf("writeWorkspaceCleanupState() error = %v", err)
	}
	ops.runGitCtx = func(ctx context.Context, repoPath string, args ...string) (string, error) {
		if repoPath != "/tmp/repo" {
			t.Fatalf("repo path = %q, want %q", repoPath, "/tmp/repo")
		}
		if isZedWorktreeListArgs(args) {
			return "", errGitZedWorktreeList
		}
		if got, want := strings.Join(args, " "), "worktree list --porcelain"; got != want {
			t.Fatalf("git args = %q, want %q", got, want)
		}
		return "", nil
	}

	err := CreateWorkspace("/tmp/repo", workspacePath, "feature-ws", "HEAD")
	if err == nil {
		t.Fatal("expected CreateWorkspace() to reject unregistered live path for missing cleanup target")
	}
	if !strings.Contains(err.Error(), "pending cleanup remains") {
		t.Fatalf("expected pending cleanup conflict, got %v", err)
	}
}

func TestCreateWorkspaceRejectsLegacyUnregisterMarkerWithoutRepoPath(t *testing.T) {
	stubOps(t)
	stubFilterDriverGate(t)

	workspacePath := filepath.Join(t.TempDir(), "pending-cleanup")
	if err := os.WriteFile(prunedWorkspaceRetryMarkerPath(workspacePath), []byte("u:/tmp/staged\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(markerPath) error = %v", err)
	}
	ops.unregisterWorktreeCtx = func(context.Context, string, string) error {
		t.Fatal("expected repo-less legacy marker to fail before unregister")
		return nil
	}
	ops.runGitCtx = func(context.Context, string, ...string) (string, error) {
		t.Fatal("expected CreateWorkspace() to fail before worktree add")
		return "", nil
	}

	err := CreateWorkspace("/tmp/repo-b", workspacePath, "feature-ws", "HEAD")
	if err == nil {
		t.Fatal("expected CreateWorkspace() to reject repo-less legacy unregister marker")
	}
	if !strings.Contains(err.Error(), "missing repo path") {
		t.Fatalf("expected missing repo path error, got %v", err)
	}
}

func TestCreateWorkspaceRejectsLegacyPendingCleanupMarkerWhenPathExists(t *testing.T) {
	stubOps(t)
	stubFilterDriverGate(t)

	workspacePath := filepath.Join(t.TempDir(), "pending-cleanup")
	if err := os.MkdirAll(workspacePath, 0o755); err != nil {
		t.Fatalf("MkdirAll(workspacePath) error = %v", err)
	}
	if err := os.WriteFile(prunedWorkspaceRetryMarkerPath(workspacePath), []byte("pruned workspace cleanup pending\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(markerPath) error = %v", err)
	}
	ops.runGitCtx = func(context.Context, string, ...string) (string, error) {
		t.Fatal("expected CreateWorkspace() to fail before worktree add")
		return "", nil
	}

	err := CreateWorkspace("/tmp/repo", workspacePath, "feature-ws", "HEAD")
	if err == nil {
		t.Fatal("expected CreateWorkspace() to reject legacy pending cleanup marker with live path")
	}
	if !strings.Contains(err.Error(), "legacy pending cleanup marker") {
		t.Fatalf("expected legacy cleanup error, got %v", err)
	}
}

func TestCreateWorkspaceRejectsReusedPathDuringDeferredUnregisterRecovery(t *testing.T) {
	stubOps(t)
	stubFilterDriverGate(t)

	workspacePath := filepath.Join(t.TempDir(), "pending-cleanup")
	if err := os.MkdirAll(workspacePath, 0o755); err != nil {
		t.Fatalf("MkdirAll(workspacePath) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(workspacePath, ".git"), []byte("gitdir: /tmp/new-admin\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(.git) error = %v", err)
	}
	if err := writeWorkspaceCleanupState(workspacePath, workspaceCleanupState{
		RepoPath:        "/tmp/repo",
		CleanupPath:     "",
		NeedsUnregister: true,
	}); err != nil {
		t.Fatalf("writeWorkspaceCleanupState() error = %v", err)
	}

	ops.runGitCtx = func(context.Context, string, ...string) (string, error) {
		t.Fatal("expected CreateWorkspace() to reject reused live path before git lookup")
		return "", nil
	}
	ops.unregisterWorktreeCtx = func(context.Context, string, string) error {
		t.Fatal("expected CreateWorkspace() to reject reused live path before unregister")
		return nil
	}

	err := CreateWorkspace("/tmp/repo", workspacePath, "feature-ws", "HEAD")
	if err == nil {
		t.Fatal("expected CreateWorkspace() to reject reused live path during deferred unregister recovery")
	}
	if !strings.Contains(err.Error(), "pending cleanup remains") {
		t.Fatalf("expected pending cleanup conflict, got %v", err)
	}
}
