package process

import (
	"errors"
	"sort"

	"github.com/andyrewlee/amux/internal/data"
)

// runSessionsHosted returns the workspace's live run-session statuses: any
// session that still exists, and whether any pane is still alive.
func (r *ScriptRunner) runSessionsHosted(ws *data.Workspace) (sessions []RunSessionRef, anyAlive bool, lastExit int) {
	lastExit = -1
	if r.runHost == nil {
		return nil, false, -1
	}
	// Cheap gate before the tmux sweep: a workspace with no configured run
	// script and no previously observed session can't have one. Config can be
	// removed while a session still lives, so the seen-set — populated on
	// every nonempty find — keeps the sweep running until the session is
	// actually gone. The seen-set is process-local, though: a restarted amux
	// can't distinguish "never had sessions" from "had them before the
	// restart", so the config-gone path gets ONE bounded sweep per process
	// (the swept-set) rather than skipping forever. Only
	// ErrNoScriptConfigured gates; an unreadable or untrusted repo config
	// still sweeps (fail open toward visibility).
	if _, err := r.resolveScriptCommand(ws, ScriptRun); errors.Is(err, ErrNoScriptConfigured) && !r.runSessionSeen(ws) {
		if r.runSessionSwept(ws) {
			return nil, false, -1
		}
		r.markRunSessionSwept(ws)
	}
	found, err := r.findRunSessionRefs(ws)
	if err != nil || len(found) == 0 {
		return nil, false, -1
	}
	r.markRunSessionSeen(ws)
	names := make([]string, 0, len(found))
	for _, ref := range found {
		names = append(names, ref.Name)
	}
	states, err := runSessionStates(r.runHost, names)
	if err != nil {
		return nil, false, -1
	}
	dead := make([]RunSessionRef, 0, len(found))
	exitByName := make(map[string]int, len(found))
	for _, ref := range found {
		st := states[ref.Name]
		if !st.Exists {
			continue
		}
		sessions = append(sessions, ref)
		if st.Alive {
			anyAlive = true
		} else if st.ExitCode != -1 {
			dead = append(dead, ref)
			exitByName[ref.Name] = st.ExitCode
		}
	}
	// The contract is "most recent dead session's exit code" — find order is
	// lexical (run-10 sorts before run-2), so pick newest the same way the
	// output/attach selection does rather than last-in-order.
	if len(dead) > 0 {
		lastExit = exitByName[newestRunSessionFirst(dead)[0].Name]
	}
	return sessions, anyAlive, lastExit
}

// newestRunSessionFirst orders run-session refs newest-first: creation stamp
// descending, then numeric suffix descending as the same-second tiebreak
// (runSessionOrdinal with an empty base parses the -run/-run-N pattern off
// any prefix), then name. Unstamped hosts get suffix order — the "largest -N
// is newest" approximation the old find-order scan made — which is strictly
// better than the lexical last it replaced (-10 no longer loses to -2).
func newestRunSessionFirst(refs []RunSessionRef) []RunSessionRef {
	sorted := make([]RunSessionRef, len(refs))
	copy(sorted, refs)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].CreatedAt != sorted[j].CreatedAt {
			return sorted[i].CreatedAt > sorted[j].CreatedAt
		}
		if oi, oj := runSessionOrdinal(sorted[i].Name, ""), runSessionOrdinal(sorted[j].Name, ""); oi != oj {
			return oi > oj
		}
		return sorted[i].Name > sorted[j].Name
	})
	return sorted
}

// RunScriptStatus reports the workspace's hosted run state for UI surfacing:
// anyAlive mirrors IsRunning; lastExit is the most recent dead session's exit
// code (-1 when no dead session or no host). Callers use it to turn a
// running→stopped transition into a "exited with status N" notice.
func (r *ScriptRunner) RunScriptStatus(ws *data.Workspace) (anyAlive bool, lastExit int) {
	if !r.RunHosted() {
		return r.RunActive(ws), -1
	}
	_, alive, exit := r.runSessionsHosted(ws)
	return alive, exit
}

// RunScriptOutput returns up to lines of the workspace's run-session output —
// live pane content while running, the remain-on-exit tail after it stops.
// Empty when nothing has run or the output is unavailable.
func (r *ScriptRunner) RunScriptOutput(ws *data.Workspace, lines int) string {
	if !r.RunHosted() || ws == nil {
		return ""
	}
	sessions, _, _ := r.runSessionsHosted(ws)
	if len(sessions) == 0 {
		return ""
	}
	// The newest-created session is the most relevant view — creation order,
	// not suffix order: a gap-reused -2 can be newer than a surviving -3.
	return r.runHost.Tail(newestRunSessionFirst(sessions)[0].Name, lines)
}

// RunScriptOutputAndStatus is the combined fetch for callers that need both
// the tail and the status (the run-output viewer's open/refresh): it spends
// ONE hosted sweep instead of RunScriptOutput + RunScriptStatus each running
// their own full tmux scan.
func (r *ScriptRunner) RunScriptOutputAndStatus(ws *data.Workspace, lines int) (output string, anyAlive bool, lastExit int) {
	if ws == nil {
		return "", false, -1
	}
	if !r.RunHosted() {
		return "", r.RunActive(ws), -1
	}
	sessions, alive, exit := r.runSessionsHosted(ws)
	if len(sessions) > 0 {
		output = r.runHost.Tail(newestRunSessionFirst(sessions)[0].Name, lines)
	}
	return output, alive, exit
}
