package process

import (
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/safego"
)

// RunOnDone spawns the workspace's `on-done` hook — a fire-and-forget command
// invoked by the activity loop when one of the workspace's agent sessions
// crosses the working→done edge.
//
// Unlike RunArchive it never blocks the caller (the edge fires inside the
// scan pipeline). It is tracked on the lifecycle coordinator's own on-done set
// — deliberately out of the run-script slot that Stop/RunActive/concurrent-
// mode manage — so workspace teardown can drain it before the directory goes
// away. It shares the resolve+trust front half with every other script type:
// a repo-supplied on-done is gated identically to run/archive (it executes on
// a lifecycle edge with no user keystroke), while ws.Scripts.OnDone is user
// input and always runs.
//
// env is BuildEnvLayers plus AMUX_SESSION naming the session that finished. Errors
// resolve as: ErrNoScriptConfigured → nil (most workspaces have no hook);
// untrusted or spawn failures → returned for the caller to surface. The
// spawned process's own exit is logged, never propagated — a hook crash must
// not perturb the scan loop.
func (r *ScriptRunner) RunOnDone(ws *data.Workspace, sessionName string) error {
	cmdStr, err := r.resolveScriptCommand(ws, ScriptOnDone)
	if err != nil {
		if errors.Is(err, ErrNoScriptConfigured) {
			return nil
		}
		return err
	}

	env, err := r.buildScriptEnv(ws)
	if err != nil {
		return err
	}

	cmd := exec.Command("sh", "-c", cmdStr)
	cmd.Dir = ws.Root
	cmd.Env = append(env, "AMUX_SESSION="+sessionName)
	SetProcessGroup(cmd)

	// Bounded combined tail: the hook is fire-and-forget, so the transcript
	// and the exit listener are the only ways a failing hook is visible —
	// a non-zero exit must reach the UI, not just a Debug log.
	tail := &tailWriter{max: scriptOutputTailBytes}
	cmd.Stdout = tail
	cmd.Stderr = tail

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting on-done hook: %s: %w", cmdStr, err)
	}
	// Admission after Start, atomically: a teardown landing between resolve
	// and spawn rejects the registration, and the just-started child is
	// killed and reaped inline so it cannot outlive the removal. The fan-out
	// cap rejects the same way — the spawn is undone, never tracked.
	key := scriptWorkspaceKey(ws)
	proc, admErr := r.lifecycle.admitOnDone(key, cmd)
	if admErr != nil {
		r.reapAfterKill(cmd)
		if errors.Is(admErr, ErrOnDoneLimit) {
			logging.Warn("on-done hook dropped at fan-out cap: workspace=%s cap=%d", key, maxOnDoneHooks)
		}
		return admErr
	}
	safego.Go("process.on_done_wait", func() {
		r.waitOnDone(ws, key, proc, cmdStr, tail)
	})
	return nil
}

// onDoneHookTimeout bounds a detached on-done hook's execution. The hook is
// fire-and-forget edge work (notifications, webhooks) — a runaway hook would
// otherwise pin its coordinator slot and waiter goroutine forever, shrinking
// the fan-out cap for every later edge. On deadline the process group is
// killed and the bounded re-wait reaps it, mirroring the archive timeout.
var onDoneHookTimeout = 2 * time.Minute

// waitOnDone is the sole waiter for an admitted on-done hook: it reaps the
// process, records the bounded transcript, and notifies the exit listener on
// a non-zero exit. Completion — unregistering the process and closing its
// drain channel — is the lifecycle coordinator's alone via finishOnDone.
func (r *ScriptRunner) waitOnDone(ws *data.Workspace, key string, proc *lifecycleProc, cmdStr string, tail *tailWriter) {
	defer r.lifecycle.finishOnDone(key, proc)
	waitErr := make(chan error, 1)
	safego.Go("process.on_done_reap", func() {
		waitErr <- proc.cmd.Wait()
	})
	timer := time.NewTimer(onDoneHookTimeout)
	defer timer.Stop()
	var err error
	reaped := true
	select {
	case err = <-waitErr:
	case <-timer.C:
		err = fmt.Errorf("on-done hook timed out after %s: %s", onDoneHookTimeout, cmdStr)
		reaped = r.reapAfterTimeout(proc.cmd, waitErr)
	}
	tailText := ""
	if reaped {
		tailText = tail.String()
	}
	r.recordScriptOutput(ws, ScriptOnDone, tailText, err)
	if err != nil {
		// Warn matches the contract above: a non-zero exit must reach the
		// UI (the exit notification) and the warn-level log, not just Debug.
		logging.Warn("on-done hook exited non-zero: %s: %v", cmdStr, err)
		r.notifyScriptExit(ws, ScriptOnDone, err)
	}
}
