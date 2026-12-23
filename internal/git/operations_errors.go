package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// Error wraps git command errors with structured context: the exact argv,
// the process exit code, and captured stderr. Callers classify failures by
// matching ExitCode/Stderr through errors.As instead of parsing the prose of
// Error().
type Error struct {
	Command string   // joined args, for display
	Args    []string // exact argv passed to git
	// ExitCode is the git process exit code; -1 when the process did not run
	// or did not exit normally.
	ExitCode int
	Stderr   string
	Err      error
}

func (e *Error) Error() string {
	if e.Stderr != "" {
		return "git " + e.Command + ": " + e.Stderr
	}
	if e.Err != nil {
		return "git " + e.Command + ": " + e.Err.Error()
	}
	return "git " + e.Command
}

func (e *Error) Unwrap() error {
	return e.Err
}

// newGitError builds a structured Error for a failed git invocation.
func newGitError(args []string, stderr string, err error) *Error {
	exitCode := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	return &Error{
		Command:  strings.Join(args, " "),
		Args:     append([]string(nil), args...),
		ExitCode: exitCode,
		Stderr:   stderr,
		Err:      err,
	}
}

func gitAllowFailureCommandContextErrorWithKill(
	ctx context.Context,
	runErr error,
	args []string,
	stdoutLen int,
	killedByContext bool,
) error {
	return gitAllowFailureCommandContextErrorWithKillForGOOS(
		ctx,
		runtime.GOOS,
		runErr,
		args,
		stdoutLen,
		killedByContext,
	)
}

func gitAllowFailureCommandContextErrorWithKillForGOOS(
	ctx context.Context,
	goos string,
	runErr error,
	args []string,
	stdoutLen int,
	killedByContext bool,
) error {
	if stdoutLen > 0 && isAmbiguousWindowsAllowFailureCanceledExit(ctx, goos, runErr, killedByContext) {
		return nil
	}
	return gitCommandContextErrorWithKill(ctx, runErr, args, killedByContext)
}

func gitCommandContextErrorWithKill(
	ctx context.Context,
	runErr error,
	args []string,
	killedByContext bool,
) error {
	if ctx == nil || runErr == nil {
		return nil
	}
	if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), runErr)
	}
	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) {
		return nil
	}
	if err := ctx.Err(); err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		if killedByContext || isCommandContextTerminationExitCode(exitErr.ExitCode()) {
			return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
	}
	return nil
}

func isCommandContextTerminationExitCode(exitCode int) bool {
	return exitCode == -1
}

func isAmbiguousWindowsAllowFailureCanceledExit(
	ctx context.Context,
	goos string,
	runErr error,
	killedByContext bool,
) bool {
	if goos != "windows" || ctx == nil || runErr == nil {
		return false
	}
	if err := ctx.Err(); err == nil || !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var exitErr *exec.ExitError
	return !killedByContext && errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1
}
