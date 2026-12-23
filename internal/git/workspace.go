package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The workspace/test seams (timeouts, runner indirections, filesystem hooks)
// live as fields on the ops struct in seams.go — tests override them through
// stubOps and must not use t.Parallel (see seamOps).
//
// ops.worktreeAddTimeout bounds `worktree add`, which checks out the whole
// tree: a large repo on a loaded machine can take minutes, and a killed
// add leaves a locked, half-populated worktree behind (see
// rollbackInterruptedWorktreeAdd).
const prunedWorkspaceCleanupMarkerSuffix = ".amux-pruned-worktree"

// CreateWorkspace creates a new workspace backed by a git worktree.
// Callers that need branch-ownership provenance (rollback paths) should use
// CreateWorkspaceWithResult instead.
func CreateWorkspace(repoPath, workspacePath, branch, base string) error {
	_, err := CreateWorkspaceWithResult(repoPath, workspacePath, branch, base)
	return err
}

// CreateWorkspaceWithResult is CreateWorkspace plus branch-creation
// provenance: branchCreated is true only when THIS call created the branch
// (the `worktree add -b` path). Attaching to a pre-existing branch reports
// false — the caller owns the worktree cleanup but not that ref, so a
// rollback must not delete it. Errors always report false.
func CreateWorkspaceWithResult(repoPath, workspacePath, branch, base string) (branchCreated bool, err error) {
	// Refuse before any checkout work: an attributed repo-local filter
	// driver would execute during `worktree add`'s checkout below — before
	// the workspace's own trust gate can exist. Runs once, not per retry.
	if err := ops.filterDriverGate(context.Background(), repoPath, "creating workspace", base); err != nil {
		return false, err
	}
	if err := prepareWorkspacePathForCreate(repoPath, workspacePath); err != nil {
		return false, err
	}

	// Create branch from base and checkout into workspace path
	ctx, cancel := context.WithTimeout(context.Background(), ops.worktreeAddTimeout)
	_, err = ops.runGitCtx(ctx, repoPath, "worktree", "add", "-b", branch, "--", workspacePath, base)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	cancel()
	if err == nil {
		return true, nil
	}
	if timedOut {
		// `-b` fails up front when the branch exists, so a timeout means
		// this call created it and owns the rollback of both.
		return false, rollbackInterruptedWorktreeAdd(err, repoPath, workspacePath, branch, true)
	}
	if !isBranchAlreadyExistsError(err, branch) {
		return false, err
	}

	// If the branch already exists, reuse it instead of failing hard.
	// Retry with a fresh timeout context so a slow first attempt does not
	// consume the entire budget for the fallback path.
	retryCtx, retryCancel := context.WithTimeout(context.Background(), ops.worktreeAddTimeout)
	_, retryErr := ops.runGitCtx(retryCtx, repoPath, "worktree", "add", "--", workspacePath, branch)
	retryTimedOut := errors.Is(retryCtx.Err(), context.DeadlineExceeded)
	retryCancel()
	if retryErr != nil && retryTimedOut {
		// The branch predates this call: remove the worktree, keep the ref.
		retryErr = rollbackInterruptedWorktreeAdd(retryErr, repoPath, workspacePath, branch, false)
	}
	if retryErr != nil {
		firstErrMsg := err.Error()
		return false, fmt.Errorf(
			"worktree add with new branch failed: %s; fallback add existing branch failed: %w",
			firstErrMsg,
			retryErr,
		)
	}
	return false, nil
}

// rollbackInterruptedWorktreeAdd undoes a `worktree add` killed by its
// timeout. git locks a new worktree ("initializing") until checkout finishes,
// so a killed add leaves a locked worktree with a partial index, and every
// retry then fails on "branch already exists" / "path already exists". The
// double --force is what removes a locked worktree; deleteBranch is true only
// when this call created the branch. The returned error always wraps addErr.
func rollbackInterruptedWorktreeAdd(addErr error, repoPath, workspacePath, branch string, deleteBranch bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), ops.worktreeRecoveryReserve)
	defer cancel()
	errs := []error{fmt.Errorf("worktree add timed out after %s: %w", ops.worktreeAddTimeout, addErr)}
	if _, err := ops.runGitCtx(ctx, repoPath, "worktree", "remove", "--force", "--force", "--", workspacePath); err != nil {
		errs = append(errs, fmt.Errorf("rollback worktree remove: %w", err))
	}
	if deleteBranch {
		if _, err := ops.runGitCtx(ctx, repoPath, "branch", "-D", branch); err != nil && !IsBranchNotFoundError(err) {
			errs = append(errs, fmt.Errorf("rollback branch delete: %w", err))
		}
	}
	return errors.Join(errs...)
}

func prepareWorkspacePathForCreate(repoPath, workspacePath string) error {
	if retryMetadata, marked, err := readWorkspaceCleanupRetryMetadata(workspacePath); err != nil {
		return err
	} else if marked {
		if err := rejectReusedWorkspacePathForRetryMetadataCleanup(workspacePath, retryMetadata); err != nil {
			return fmt.Errorf("workspace path %s has pending cleanup: %w", workspacePath, err)
		}
		cleanupRepoPath := repoPath
		if retryMetadata.RepoPath != "" {
			cleanupRepoPath = retryMetadata.RepoPath
		}
		ctx, cancel := context.WithTimeout(context.Background(), worktreeRemoveRecoveryTimeout())
		defer cancel()
		if err := persistAndResumeWorkspaceCleanup(
			ctx,
			cleanupRepoPath,
			workspacePath,
			retryMetadata.NeedsUnregister,
		); err != nil {
			return fmt.Errorf("workspace path %s has pending cleanup: %w", workspacePath, err)
		}
	}

	state, marked, err := readWorkspaceCleanupState(workspacePath)
	if err != nil {
		return err
	}
	if !marked {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeRemoveRecoveryTimeout())
	defer cancel()
	if err := rejectReusedWorkspacePathDuringCleanup(workspacePath, state); err != nil {
		return err
	}
	if err := resumeWorkspaceCleanup(ctx, repoPath, workspacePath, state); err != nil {
		return fmt.Errorf("workspace path %s has pending cleanup: %w", workspacePath, err)
	}

	if marked, err := hasPendingWorkspaceCleanup(workspacePath); err != nil {
		return err
	} else if marked {
		return fmt.Errorf("workspace path %s has pending cleanup", workspacePath)
	}
	return nil
}

// AttachWorkspaceWorktree attaches workspacePath to an existing branch —
// the restore primitive. Unlike CreateWorkspaceWithResult it never runs
// `worktree add -b`: a missing branch is a hard error surfaced to the
// caller, never a silent recreation from a fabricated base.
func AttachWorkspaceWorktree(repoPath, workspacePath, branch string) error {
	// Same checkout-time exposure as CreateWorkspaceWithResult.
	if err := ops.filterDriverGate(context.Background(), repoPath, "attaching workspace", branch); err != nil {
		return err
	}
	if err := prepareWorkspacePathForCreate(repoPath, workspacePath); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), ops.worktreeAddTimeout)
	_, err := ops.runGitCtx(ctx, repoPath, "worktree", "add", "--", workspacePath, branch)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	cancel()
	if err != nil && timedOut {
		return rollbackInterruptedWorktreeAdd(err, repoPath, workspacePath, branch, false)
	}
	return err
}

// WorktreeIdentity reports the repo a directory is a worktree of and the
// branch checked out in it — the identity facts a restore adoption must
// verify before trusting an on-disk `.git` marker. repo is the worktree's
// common-dir parent (the owning repository, not the shared .git dir), and
// branch is the abbreviated HEAD ("HEAD" when detached).
func WorktreeIdentity(workspacePath string) (repo, branch string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), ops.worktreeTimeout)
	defer cancel()
	commonDir, err := ops.runGitCtx(ctx, workspacePath, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", "", err
	}
	branchOut, err := ops.runGitCtx(ctx, workspacePath, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", "", err
	}
	return filepath.Dir(strings.TrimSpace(commonDir)), strings.TrimSpace(branchOut), nil
}

func isBranchAlreadyExistsError(err error, branch string) bool {
	if err == nil {
		return false
	}
	branch = strings.ToLower(strings.TrimSpace(branch))
	if branch == "" {
		return false
	}
	// Classify through the structured error: a failed git invocation with the
	// branch-exists message on stderr. Matching is restricted to stderr (never
	// the command line) so a branch name appearing in argv cannot false-match.
	var gitErr *Error
	if !errors.As(err, &gitErr) || gitErr.ExitCode == 0 {
		return false
	}
	// Normalize backtick quoting to a single straight quote so we match git's
	// "a branch named '<x>'" and "branch '<x>'" phrasings without enumerating
	// quote permutations.
	msg := strings.ReplaceAll(strings.ToLower(gitErr.Stderr), "`", "'")
	if strings.Contains(msg, "a branch named '"+branch+"' already exists") {
		return true
	}
	if strings.Contains(msg, "branch '"+branch+"' already exists") {
		return true
	}
	return false
}

// IsBranchNotFoundError reports whether err is a "branch not found" error from
// git branch -D. This makes branch deletion idempotent: a branch that was
// already removed (e.g. by a prior crash after branch delete but before metadata
// cleanup) should not block recovery.
func IsBranchNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	var gitErr *Error
	if !errors.As(err, &gitErr) || gitErr.ExitCode == 0 {
		return false
	}
	msg := strings.ReplaceAll(strings.ToLower(gitErr.Stderr), "`", "'")
	return strings.Contains(msg, "not found")
}

// RemoveWorkspace removes a workspace backed by a git worktree. The
// recovery-path selection runs through the checked classifier in
// workspace_remove_recovery.go: probes are gathered in the historical order
// (so error precedence is unchanged), reduced to a removalClass, and the
// destructive classes are reachable only through proven-foreign or
// proven-broken ownership.
func RemoveWorkspace(repoPath, workspacePath string) error {
	state, marked, err := readWorkspaceCleanupState(workspacePath)
	if err != nil {
		return err
	}
	if marked {
		ctx, cancel := context.WithTimeout(context.Background(), worktreeRemoveRecoveryTimeout())
		defer cancel()
		return resumeWorkspaceCleanup(ctx, repoPath, workspacePath, state)
	}

	regCtx, regCancel := context.WithTimeout(context.Background(), ops.worktreeTimeout)
	registered, regErr := isRegisteredWorktreeCtx(regCtx, repoPath, workspacePath)
	regCancel()

	// Sentinel probes run only where the original tree ran them: when git's
	// list could not prove ownership. Probe errors propagate verbatim.
	probes := removalProbes{dir: sentinelUnknown, gitFile: sentinelUnknown}
	if regErr == nil {
		probes.ownership = ownershipUnregistered
		if registered {
			probes.ownership = ownershipRegistered
		}
	} else {
		p, err := probeUnprovenOwnershipSentinels(repoPath, workspacePath)
		if err != nil {
			return err
		}
		probes = p
	}

	switch classifyWorkspaceRemoval(false, probes) {
	case removalClassSucceedAbsent:
		// Proven gone: nothing to remove.
		return nil
	case removalClassCleanUnregistered:
		return cleanupOrValidateUnregisteredWorkspacePath(repoPath, workspacePath)
	case removalClassLegacyRecovery:
		// git cannot list worktrees, the dir exists with no .git file, no
		// retry marker claims it, and the path sits under a legacy managed
		// root — amux's own leftover, so its cleanup may be resumed with
		// unregister.
		recoveryCtx, recoveryCancel := context.WithTimeout(context.Background(), worktreeRemoveRecoveryTimeout())
		defer recoveryCancel()
		if removeErr := persistAndResumeWorkspaceCleanup(recoveryCtx, repoPath, workspacePath, true); removeErr != nil {
			return errors.Join(regErr, removeErr)
		}
		return nil
	case removalClassFail:
		// Ownership unprovable with the dir intact: surface the list error.
		return regErr
	}

	// removalClassForceRemove: git knows the worktree.
	ctx, cancel := context.WithTimeout(context.Background(), worktreeRemoveCommandTimeout())
	defer cancel()
	_, err = ops.runGitCtx(ctx, repoPath, "worktree", "remove", "--force", "--", workspacePath)
	if err == nil {
		return nil
	}
	gitFileSentinel, _ := probeSentinel(filepath.Join(workspacePath, ".git"))
	switch classifyForceFailure(isGitContextError(err), gitFileSentinel, isSafeWorkspaceCleanupPath(workspacePath)) {
	case forceClassContextRecovery:
		// git itself is broken — the remove never reached the worktree.
		recoveryCtx, recoveryCancel := context.WithTimeout(context.Background(), worktreeRemoveRecoveryTimeout())
		defer recoveryCancel()
		if removeErr := persistAndResumeWorkspaceCleanup(recoveryCtx, repoPath, workspacePath, true); removeErr != nil {
			return errors.Join(err, removeErr)
		}
		return nil
	case forceClassRemnantRecovery:
		// git worktree remove --force unregistered the workspace (removed
		// .git) but failed to delete the directory (untracked files); remove
		// the leftover ourselves.
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), worktreeRemoveRecoveryTimeout())
		defer cleanupCancel()
		return persistAndResumeWorkspaceCleanup(cleanupCtx, repoPath, workspacePath, false)
	case forceClassRefuseUnsafe:
		return fmt.Errorf("refusing to remove unsafe path: %s", workspacePath)
	default:
		return err
	}
}

func rejectReusedWorkspacePathDuringCleanup(workspacePath string, state workspaceCleanupState) error {
	if state.CleanupPath == "" && !state.LegacyAmbiguous {
		return nil
	}
	if _, statErr := os.Stat(workspacePath); statErr == nil {
		if state.LegacyAmbiguous {
			return fmt.Errorf("workspace path %s has a legacy pending cleanup marker and requires manual cleanup", workspacePath)
		}
		return fmt.Errorf("workspace path %s exists while pending cleanup remains at %s", workspacePath, state.CleanupPath)
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	return nil
}

func validateUnregisteredWorkspacePath(workspacePath string) error {
	gitFile := filepath.Join(workspacePath, ".git")
	if _, statErr := os.Stat(gitFile); statErr == nil {
		return fmt.Errorf("workspace %s has a .git file but is not a registered worktree", workspacePath)
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	if _, statErr := os.Stat(workspacePath); os.IsNotExist(statErr) {
		return nil
	} else if statErr != nil {
		return statErr
	}
	return newUnregisteredWorkspacePathError(workspacePath)
}

// DeleteBranch deletes a git branch
func DeleteBranch(repoPath, branch string) error {
	ctx, cancel := context.WithTimeout(context.Background(), ops.worktreeTimeout)
	defer cancel()
	_, err := ops.runGitCtx(ctx, repoPath, "branch", "-D", "--", branch)
	return err
}
