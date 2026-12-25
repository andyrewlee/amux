package app

import (
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/agentstatus"
	"github.com/andyrewlee/amux/internal/app/activity"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/tmux"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// tmuxActivityTick is the periodic scan trigger. Handling one always schedules
// the next, so exactly one may be outstanding; immediate scans use
// tmuxActivityScanRequest instead.
type tmuxActivityTick struct {
	Token activityTickerToken
}

// tmuxActivityScanRequest asks for one immediate scan. Token is the scan
// generation at request time: a scan started since then already satisfied it.
type tmuxActivityScanRequest struct {
	Token activityScanToken
}

type tmuxActivityResult struct {
	Token              activityScanToken
	ActiveWorkspaceIDs map[string]bool
	AgentStates        map[string]activity.AgentState    // per-workspace semantic states; nil for followers
	SessionStates      map[string]*activity.SessionState // complete retained set; replaces the live map when non-nil
	UpdatedStates      map[string]*activity.SessionState // scan delta, merged only when SessionStates is absent
	RemovedStates      []string                          // Session states pruned this scan (delete on merge)
	// Semantics is the per-session classification this scan settled on:
	// the heuristic view with reported Program Status Protocol state merged
	// over it (see activity.MergeReportedSessionStates). Owner results use
	// it for the @amux_agent_state publish so the published tag reflects
	// reported truth, not just screen hysteresis. Nil on follower results.
	Semantics map[string]activity.AgentState
	// Now is the scan's single classification timestamp. Applying a result
	// classifies transitions at this instant, so tests advance clocks through
	// the result rather than sleeping.
	Now          time.Time
	StoppedTabs  []messages.TabSessionStatus
	SkipApply    bool
	ScannerOwner bool
	ScannerEpoch int64
	RoleKnown    bool
	Err          error
}

// snapshotActivityStates creates a deep copy of session activity states for use in a goroutine.
// This avoids concurrent map access between the Update loop and Cmd goroutines.
func (a *App) snapshotActivityStates() map[string]*activity.SessionState {
	snapshot := make(map[string]*activity.SessionState, len(a.tmuxActivity.sessionStates))
	for name, state := range a.tmuxActivity.sessionStates {
		// Copy the struct to avoid sharing pointers
		stateCopy := *state
		snapshot[name] = &stateCopy
	}
	return snapshot
}

// startTmuxActivityTicker starts the self-re-arming tick chain. Call it once:
// stale ticks also reschedule, so a second call would leave two chains running.
func (a *App) startTmuxActivityTicker() tea.Cmd {
	a.tmuxActivity.tickerToken++
	return a.scheduleTmuxActivityTick()
}

func (a *App) scheduleTmuxActivityTick() tea.Cmd {
	token := a.tmuxActivity.tickerToken
	return common.SafeTick(tmuxActivityInterval, func(time.Time) tea.Msg {
		return tmuxActivityTick{Token: token}
	})
}

// triggerTmuxActivityScan requests one immediate scan without touching the
// ticker.
func (a *App) triggerTmuxActivityScan() tea.Cmd {
	token := a.tmuxActivity.token
	return func() tea.Msg {
		return tmuxActivityScanRequest{Token: token}
	}
}

// eagerScanTmuxActivity schedules an immediate activity rescan when tmux is
// available, used on agent tab start/reattach so a freshly running agent does
// not wait up to one full ticker interval (~5s) before its working indicator
// can appear. It coalesces with any in-flight scan via scanTmuxActivityNow and
// no-ops when tmux is unavailable to avoid churn.
func (a *App) eagerScanTmuxActivity() tea.Cmd {
	if !a.tmuxAvailable {
		return nil
	}
	return a.scanTmuxActivityNow()
}

func (a *App) scanTmuxActivityNow() tea.Cmd {
	return a.beginTmuxActivityScan()
}

// beginTmuxActivityScan is the shared scan preamble both dispatch sites ran
// inline: mark the scan in-flight (or set rescanPending and return nil when
// one already is), mint a fresh token so out-of-order results are rejected,
// snapshot the inputs, clamp the command timeout, and return the off-loop
// scan cmd.
func (a *App) beginTmuxActivityScan() tea.Cmd {
	if start, _ := a.tmuxActivity.scanEntry().Admit(scanWant{}); !start {
		return nil
	}
	a.tmuxActivity.token++
	scanToken := a.tmuxActivity.token
	infoBySession := a.tabSessionInfoByName()
	statesSnapshot := a.snapshotActivityStates()
	opts := a.tmuxOptions
	if opts.CommandTimeout <= 0 || opts.CommandTimeout > tmuxCommandTimeout {
		opts.CommandTimeout = tmuxCommandTimeout
	}
	return a.tmuxActivityScanCmd(scanToken, infoBySession, statesSnapshot, opts, a.tmuxService)
}

// tmuxActivityScanCmd runs one scan off-loop. The panic fallback emits the
// scan's own result type carrying the live token — the result handler clears
// scanInFlight on a token match, so a generic messages.Error (or a
// now-stale token) would leave the guard set and every later tick would only
// re-arm rescanPending while no scan ever runs.
func (a *App) tmuxActivityScanCmd(
	scanToken activityScanToken,
	infoBySession map[string]activity.SessionInfo,
	statesSnapshot map[string]*activity.SessionState,
	opts tmux.Options,
	svc TmuxOps,
) tea.Cmd {
	return panicAsMsg(func() tea.Msg {
		return a.runTmuxActivityScan(scanToken, infoBySession, statesSnapshot, opts, svc)
	}, func(err error) tea.Msg {
		return tmuxActivityResult{Token: scanToken, Err: err}
	})
}

func (a *App) handleTmuxActivityTick(msg tmuxActivityTick) []tea.Cmd {
	tick := a.scheduleTmuxActivityTick()
	if msg.Token != a.tmuxActivity.tickerToken || !a.tmuxAvailable {
		return []tea.Cmd{tick}
	}
	// beginTmuxActivityScan re-arms rescanPending itself when a scan is
	// already in flight; the tick reschedules either way.
	if scan := a.beginTmuxActivityScan(); scan != nil {
		return []tea.Cmd{tick, scan}
	}
	return []tea.Cmd{tick}
}

// handleTmuxActivityScanRequest runs the one scan a request asks for. It never
// schedules a tick: the ticker already owns the only periodic chain.
func (a *App) handleTmuxActivityScanRequest(msg tmuxActivityScanRequest) tea.Cmd {
	if msg.Token != a.tmuxActivity.token || !a.tmuxAvailable {
		return nil
	}
	return a.beginTmuxActivityScan()
}

func (a *App) runTmuxActivityScan(
	scanToken activityScanToken,
	infoBySession map[string]activity.SessionInfo,
	statesSnapshot map[string]*activity.SessionState,
	opts tmux.Options,
	svc TmuxOps,
) tmuxActivityResult {
	if svc == nil {
		return tmuxActivityResult{Token: scanToken, Err: activity.ErrTmuxUnavailable}
	}

	ownerEpoch, sharedRoleKnown, followerResult := a.resolveScanRole(scanToken, infoBySession, opts, svc)
	if followerResult != nil {
		return *followerResult
	}

	sessions, stoppedTabs, allStates, err := a.fetchAndSyncActivitySessionStates(infoBySession, opts, svc)
	if err != nil {
		return tmuxActivityResult{
			Token: scanToken,
			Err:   err,
			// sharedRoleKnown implies ownership was resolved before local scan work;
			// keep that role metadata on scan errors so the UI can preserve role state.
			ScannerOwner: sharedRoleKnown,
			ScannerEpoch: ownerEpoch,
			RoleKnown:    sharedRoleKnown,
		}
	}
	recentActivityBySession, err := activity.FetchRecentlyActiveByWindow(svc, tmuxActivityPrefilter, opts)
	if err != nil {
		logging.Warn("tmux activity prefilter failed; using unbounded stale-tag fallback: %v", err)
		recentActivityBySession = nil
	}
	// Feed the batched session states back into per-session captures: a session
	// whose liveness is already known skips the extra display-message probe;
	// a session missing from the map falls back to probing (conservative).
	captureFn := func(sessionName string, lines int, o tmux.Options) (string, bool) {
		if st, ok := allStates[sessionName]; ok {
			return svc.CapturePaneTailChecked(sessionName, lines, st.ActivePaneLive, o)
		}
		return svc.CapturePaneTail(sessionName, lines, o)
	}
	active, updatedStates, removedStates := activity.ActiveWorkspaceIDsFromTagsWithRemoved(infoBySession, sessions, recentActivityBySession, statesSnapshot, opts, captureFn, svc.ContentHash)
	// The semantic layer must see every retained eligible session — including
	// quiet ones that emitted no update and seen-but-not-emitted mutations the
	// scan applied to the snapshot — so the workspace summary and the
	// transition diff both classify the complete set at one timestamp.
	currentStates := mergeActivitySessionStates(statesSnapshot, updatedStates, removedStates)
	scanNow := time.Now()
	// Reported program status is authoritative where present: one read of
	// every pane's report, merged over the heuristic per-session
	// classification, then folded per workspace by severity. A failed read
	// degrades to the pure heuristic view — the same state silent agents
	// always had.
	reports := fetchPaneReports(svc, opts)
	mergedSemantics := activity.MergeReportedSessionStates(currentStates, reports, scanNow)
	workspaceBySession := activity.WorkspaceIDsBySession(infoBySession, sessions)
	result := tmuxActivityResult{
		Token:              scanToken,
		ActiveWorkspaceIDs: active,
		AgentStates:        activity.FoldWorkspaceStates(active, mergedSemantics, workspaceBySession),
		SessionStates:      currentStates,
		UpdatedStates:      updatedStates,
		RemovedStates:      removedStates,
		Now:                scanNow,
		Semantics:          mergedSemantics,
		StoppedTabs:        stoppedTabs,
		ScannerOwner:       true,
		ScannerEpoch:       ownerEpoch,
		RoleKnown:          sharedRoleKnown,
	}
	if sharedRoleKnown {
		a.publishActivitySnapshot(&result, active, opts)
	}
	return result
}

// fetchPaneReports reads every pane's status report, degrading to nil (pure
// heuristic classification) when the read fails — a missing report channel
// must never fail the scan itself.
func fetchPaneReports(svc TmuxOps, opts tmux.Options) map[string]agentstatus.Report {
	reports, err := svc.PaneReports(opts)
	if err != nil {
		logging.Warn("tmux pane report read failed; using heuristic classification only: %v", err)
		return nil
	}
	return reports
}

// mergeActivitySessionStates assembles the scan's complete retained session
// map: the pre-scan snapshot (which already carries this scan's
// seen-but-not-emitted in-place mutations), minus pruned sessions, overlaid
// with emitted updates. The result is authoritative for the apply path —
// replacing the live map wholesale is safe because sessionStates has a single
// writer (the Update loop) and scans serialize on scanInFlight.
func mergeActivitySessionStates(
	snapshot, updated map[string]*activity.SessionState,
	removed []string,
) map[string]*activity.SessionState {
	merged := make(map[string]*activity.SessionState, len(snapshot)+len(updated))
	for name, state := range snapshot {
		merged[name] = state
	}
	for name, state := range updated {
		merged[name] = state
	}
	for _, name := range removed {
		delete(merged, name)
	}
	return merged
}

// resolveScanRole resolves shared-scan ownership for this scan. It returns the
// owner epoch and whether the shared role is known. When this instance is a
// follower it also returns the complete follower result to send instead of
// running a local scan; resolution errors fall back to an ownerless local scan.
func (a *App) resolveScanRole(
	scanToken activityScanToken,
	infoBySession map[string]activity.SessionInfo,
	opts tmux.Options,
	svc TmuxOps,
) (ownerEpoch int64, roleKnown bool, followerResult *tmuxActivityResult) {
	if !a.sharedTmuxActivityEnabled() {
		return 0, false, nil
	}
	role, sharedActive, sharedStates, applyShared, epoch, err := a.resolveTmuxActivityScanRole(opts, time.Now())
	if err != nil {
		if !tmux.IsNoServerError(err) {
			logging.Warn("tmux activity ownership resolution failed; falling back to local scan: %v", err)
		}
		return 0, false, nil
	}
	if role == tmuxActivityRoleFollower {
		result := a.runFollowerScan(scanToken, infoBySession, sharedActive, sharedStates, applyShared, epoch, opts, svc)
		return epoch, true, &result
	}
	return epoch, true, nil
}

// runFollowerScan handles the non-owner path: it still syncs per-session
// states (so stopped tabs are detected locally) and then either applies the
// owner's published active set or skips applying when that snapshot is stale.
func (a *App) runFollowerScan(
	scanToken activityScanToken,
	infoBySession map[string]activity.SessionInfo,
	sharedActive map[string]bool,
	sharedStates map[string]activity.AgentState,
	applyShared bool,
	epoch int64,
	opts tmux.Options,
	svc TmuxOps,
) tmuxActivityResult {
	_, stoppedTabs, _, syncErr := a.fetchAndSyncActivitySessionStates(infoBySession, opts, svc)
	if syncErr != nil {
		logging.Warn("tmux activity follower session-state sync failed: %v", syncErr)
	}
	if !applyShared {
		return tmuxActivityResult{
			Token:        scanToken,
			SkipApply:    true,
			StoppedTabs:  stoppedTabs,
			ScannerOwner: false,
			ScannerEpoch: epoch,
			RoleKnown:    true,
		}
	}
	if sharedActive == nil {
		sharedActive = make(map[string]bool)
	}
	if sharedStates == nil {
		sharedStates = make(map[string]activity.AgentState, len(sharedActive))
		for wsID, active := range sharedActive {
			if active {
				sharedStates[wsID] = activity.StateWorking
			}
		}
	}
	return tmuxActivityResult{
		Token:              scanToken,
		ActiveWorkspaceIDs: sharedActive,
		AgentStates:        sharedStates,
		StoppedTabs:        stoppedTabs,
		ScannerOwner:       false,
		ScannerEpoch:       epoch,
		RoleKnown:          true,
	}
}

// publishActivitySnapshot revalidates the ownership lease and publishes the
// owner's active set to the shared snapshot. On lease loss or revalidation
// failure it demotes the result in place to a skip-apply follower result so
// two instances never both apply locally-scanned activity (split brain).
func (a *App) publishActivitySnapshot(result *tmuxActivityResult, active map[string]bool, opts tmux.Options) {
	if result.ScannerEpoch <= 0 {
		result.ScannerEpoch = 1
	}
	publishAt := time.Now()
	canPublish, leaseEpoch, err := a.canPublishTmuxActivitySnapshot(opts, result.ScannerEpoch, publishAt)
	if err != nil {
		logging.Warn("tmux activity lease revalidation failed before snapshot publish: %v", err)
		// Conservative fallback: if ownership cannot be revalidated, skip
		// applying local activity to avoid split-brain ownership effects.
		result.ScannerOwner = false
		result.SkipApply = true
		return
	}
	if !canPublish {
		result.ScannerOwner = false
		result.SkipApply = true
		if leaseEpoch > 0 {
			result.ScannerEpoch = leaseEpoch
		}
		return
	}
	if err := a.publishTmuxActivitySnapshot(opts, active, result.AgentStates, result.ScannerEpoch, publishAt); err != nil {
		if errors.Is(err, errTmuxActivityOwnershipLostAfterPublish) {
			result.ScannerOwner = false
			result.SkipApply = true
			_, leaseEpoch, checkErr := a.canPublishTmuxActivitySnapshot(opts, result.ScannerEpoch, time.Now())
			if checkErr != nil {
				logging.Warn("tmux activity lease revalidation failed after ownership loss: %v", checkErr)
			} else if leaseEpoch > 0 {
				result.ScannerEpoch = leaseEpoch
			}
			return
		}
		logging.Warn("tmux activity snapshot publish failed: %v", err)
	}
}

func (a *App) fetchAndSyncActivitySessionStates(
	infoBySession map[string]activity.SessionInfo,
	opts tmux.Options,
	svc TmuxOps,
) ([]activity.TaggedSession, []messages.TabSessionStatus, map[string]tmux.SessionState, error) {
	sessions, err := activity.FetchTaggedSessions(svc, infoBySession, opts)
	if err != nil {
		return nil, nil, nil, err
	}
	// Mutates infoBySession so IsRunningSession sees corrected statuses.
	a.tmuxActivity.missMu.Lock()
	defer a.tmuxActivity.missMu.Unlock()
	if a.tmuxActivity.missBySession == nil {
		a.tmuxActivity.missBySession = make(map[string]*activity.Liveness)
	}
	stoppedTabs, allStates := syncActivitySessionStates(infoBySession, sessions, svc, opts, a.tmuxActivity.missBySession)
	return sessions, stoppedTabs, allStates, nil
}

func (a *App) handleTmuxAvailableResult(msg tmuxAvailableResult) []tea.Cmd {
	a.tmuxCheckDone = true
	a.tmuxAvailable = msg.available
	a.tmuxInstallHint = msg.installHint
	a.tmuxActivity.settled = false
	a.tmuxActivity.settledScans = 0
	a.tmuxActivity.activeWorkspaceIDs = make(map[string]bool)
	dashboardCmd := a.syncActiveWorkspacesToDashboard()
	if !msg.available {
		return []tea.Cmd{dashboardCmd, common.ReportError("checking tmux availability", errors.New("tmux not installed"), "tmux not installed. "+msg.installHint)}
	}
	cmds := []tea.Cmd{dashboardCmd, a.scanTmuxActivityNow()}
	if a.activeWorkspace != nil {
		if discoverCmd := a.discoverWorkspaceTabsFromTmux(a.activeWorkspace); discoverCmd != nil {
			cmds = append(cmds, discoverCmd)
		}
		if discoverTermCmd := a.discoverSidebarTerminalsFromTmux(a.activeWorkspace); discoverTermCmd != nil {
			cmds = append(cmds, discoverTermCmd)
		}
		if syncCmd := a.syncWorkspaceTabsFromTmux(a.activeWorkspace); syncCmd != nil {
			cmds = append(cmds, syncCmd)
		}
	}
	if a.tmuxService != nil {
		cmds = append(cmds, func() tea.Msg {
			_ = a.tmuxService.SetMonitorActivityOn(a.tmuxOptions)
			_ = a.tmuxService.SetStatusOff(a.tmuxOptions)
			return nil
		})
	}
	// Availability and project loading race during Init. Scheduling both cleanup
	// passes here complements handleProjectsLoaded, so whichever result arrives
	// second performs reconciliation immediately instead of waiting for a tick.
	if gcCmd := a.gcStaleDetachedAgentSessions(); gcCmd != nil {
		cmds = append(cmds, gcCmd)
	}
	if gcCmd := a.gcOrphanedTmuxSessions(); gcCmd != nil {
		cmds = append(cmds, gcCmd)
	}
	return cmds
}
