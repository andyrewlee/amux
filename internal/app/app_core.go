package app

import (
	"context"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/andyrewlee/amux/internal/app/bulkops"
	"github.com/andyrewlee/amux/internal/app/workspacesvc"
	"github.com/andyrewlee/amux/internal/coalesce"
	"github.com/andyrewlee/amux/internal/config"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/process"
	"github.com/andyrewlee/amux/internal/supervisor"
	"github.com/andyrewlee/amux/internal/tmux"
	"github.com/andyrewlee/amux/internal/ui/center"
	"github.com/andyrewlee/amux/internal/ui/common"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
	"github.com/andyrewlee/amux/internal/ui/layout"
	"github.com/andyrewlee/amux/internal/ui/sidebar"
	"github.com/andyrewlee/amux/internal/update"
)

// DialogID constants
const (
	DialogAddProject      = "add_project"
	DialogCreateWorkspace = "create_workspace"
	DialogDeleteWorkspace = "delete_workspace"
	DialogRenameWorkspace = "rename_workspace"
	// DialogRenameProject renames a registered project: the registry name
	// changes, managed worktrees migrate to the new container, and records
	// rebind in place (stable IDs keep sessions/ports intact).
	DialogRenameProject   = "rename_project"
	DialogCommitWorkspace = "commit_workspace"
	DialogMergeWorkspace  = "merge_workspace"
	DialogMergeConflict   = "merge_conflict"
	// DialogMergeInProgress reports that the requested merge never started
	// because the repository was already mid-merge.
	DialogMergeInProgress = "merge_in_progress"
	DialogTrustScripts    = "trust_scripts"
	DialogShelveWorkspace = "shelve_workspace"
	// DialogBulkShelveWorkspace confirms shelving the dashboard's marked
	// workspace set as one operation — replaces N per-row confirms, not the
	// per-row op itself.
	DialogBulkShelveWorkspace = "bulk_shelve_workspace"
	// DialogBulkRestoreWorkspace confirms restoring the dashboard's marked
	// shelved rows as one sequential drain.
	DialogBulkRestoreWorkspace = "bulk_restore_workspace"
	// DialogBulkPurgeWorkspace is the typed confirm for permanently deleting
	// the dashboard's marked shelved rows — the input must equal the count.
	DialogBulkPurgeWorkspace = "bulk_purge_workspace"
	// DialogBulkDeleteWorkspace is the typed confirm for permanently
	// deleting the dashboard's marked live rows — same gate as bulk purge.
	DialogBulkDeleteWorkspace = "bulk_delete_workspace"
	DialogRemoveProject       = "remove_project"
	// DialogLaunchTask is the single-field follow-up the agent picker chains
	// to on ctrl+t: it collects the optional first task delivered to the new
	// agent once its TUI reports readiness (LaunchAgent.Task →
	// pendingInitialTask).
	DialogLaunchTask  = "launch_task"
	DialogQuit        = "quit"
	DialogCleanupTmux = "cleanup_tmux"
	// DialogReleasePortReservations is the typed confirm for releasing
	// orphaned port reservations shown by the workspace-status viewer.
	DialogReleasePortReservations = "release_port_reservations"
	// DialogUntrustScripts is the typed-confirm revoke offered from the
	// workspace-status viewer's `U` key when the repo's script config is
	// trusted — input must equal "untrust" so a stray Enter can't drop a
	// grant.
	DialogUntrustScripts = "untrust_scripts"
	// DialogMergedWorkspace is the post-merge follow-up picker offering
	// keep/shelve/delete after a successful merge.
	DialogMergedWorkspace = "merged_workspace"
	DialogSaveTranscript  = "save_transcript"
	// DialogBrowseTranscripts is the FilePicker ID for browsing saved
	// transcripts — distinct from DialogAddProject so the confirm routes to
	// the file viewer, not project creation.
	DialogBrowseTranscripts = "browse_transcripts"
)

// prefixTimeoutMsg is sent when the prefix mode timer expires.
type prefixTimeoutMsg struct {
	token int
}

// projectEnvIO is the app-facing surface of *data.ProjectEnvStore: the
// dialog seeds from ForRepo and the async write goes through Set. Narrowed
// to an interface so tests can fake the blocking side.
type projectEnvIO interface {
	ForRepo(repoPath string) map[string]string
	Set(repoPath string, env map[string]string) error
}

// projectScriptsIO is the app-facing surface of *data.ProjectScriptStore:
// ForRepo feeds both the runner's resolver and the `i` status dialog's
// source labels. Narrowed to an interface so tests can fake it.
type projectScriptsIO interface {
	ForRepo(repoPath string) data.ScriptsConfig
}

// App is the root Bubbletea model.
type App struct {
	// Configuration
	config           *config.Config
	workspaceService *workspacesvc.Service
	gitStatus        GitStatusService
	tmuxService      TmuxOps
	updateService    UpdateService

	// Git-status request dedup: at most one refresh subprocess per
	// root in flight; requests arriving during one coalesce into a single
	// follow-up (the formally verified internal/coalesce machine). Touched
	// only on the Update goroutine — the worker Cmds never read it.
	gitStatusCoalesce map[string]*coalesce.Entry[gitStatusWant]
	// sidebarGitStatusRoot is the workspace root the sidebar's current git
	// status was recorded for; see applySidebarGitStatus.
	sidebarGitStatusRoot string

	// Limits
	maxAttachedAgentTabs    int
	maxAttachedTerminalTabs int

	// State
	projects        []data.Project
	activeWorkspace *data.Workspace
	activeProject   *data.Project
	focusedPane     messages.PaneType
	showWelcome     bool

	// Update state
	updateAvailable *update.CheckResult // nil if no update or dismissed
	version         string
	commit          string
	buildDate       string
	upgradeRunning  bool

	// Button focus state for welcome/workspace info screens
	centerBtnFocused bool
	centerBtnIndex   int
	// centerStaticBuilds counts no-tabs center pane string builds — the
	// test/perf observable for the centerStaticGate skipping clean frames.
	centerStaticBuilds int

	// UI Components
	layout          *layout.Manager
	dashboard       *dashboard.Model
	center          *center.Model
	sidebar         *sidebar.TabbedSidebar
	sidebarTerminal *sidebar.TerminalModel
	dialog          *common.Dialog
	filePicker      *common.FilePicker
	// overlays holds the bespoke (non-registry) modal dialogs and their
	// per-dialog context — see app_overlays.go for the struct and the
	// table-driven input chain that replaced per-field wrappers.
	overlays overlayState
	// pendingOverlayOpens defers modal overlay opens that arrive while
	// another overlay is visible — see app_overlay_arbiter.go.
	pendingOverlayOpens []func()
	// drainedOverlayCmds collects follow-up cmds a deferred open can only
	// arm at present time (the run-output refresh tick is the first
	// consumer — a tick armed at request time fires while the viewer is
	// still queued and dies on the visible check). drainPendingOverlayOpens
	// returns them so Update can batch them into the active command.
	drainedOverlayCmds []tea.Cmd
	projectEnvStore    projectEnvIO
	// projectScriptStore backs the runner's third resolution layer and the
	// `i` dialog's per-script source labels (repo → workspace → project).
	projectScriptStore projectScriptsIO
	// lastRunScriptRoot/lastRunScriptAlive track the active workspace's run
	// state across run-script status results so a running→stopped flip with
	// a non-zero exit surfaces as a toast instead of a silent badge-off.
	lastRunScriptRoot  string
	lastRunScriptAlive bool
	// runScriptStatusInFlight suppresses a second status check while one is
	// still running — the check shells tmux, so a wedged server would
	// otherwise pile up goroutines one per tick.
	runScriptStatusInFlight bool

	// Overlays
	toast *common.ToastModel
	// overlayGeom caches the overlay dimensions measured by the last
	// composeOverlays pass; cursor placement and mouse hit-tests reuse it
	// rather than re-rendering views the compose pass already produced.
	overlayGeom overlayGeometry

	// dlg holds per-dialog scratch set at dialog-open. A dialog result carries
	// the dlg snapshot captured at emit time (boundDialogResultMsg), so the
	// context applied is the producing instance's — never the context of a
	// dialog that replaced it before the result landed.
	dlg dialogContext
	// dialogSeq is a monotonically increasing counter stamped by
	// presentDialog on each shown app dialog; dialogOpenSeq records the seq of
	// the currently-open instance. A bound result whose seq no longer matches
	// dialogOpenSeq is stale (its dialog was replaced) and is dropped.
	// dialogSlot is the checked control state around the seq pair (see
	// app_dialog_slot_state.go's dialog-slot machine).
	dialogSeq     int
	dialogOpenSeq int
	dialogSlot    dialogSlotState
	// pendingWorkspaceCreate carries the create-workspace→agent-picker
	// handoff: it is written inside a dialog result and consumed by the NEXT
	// dialog's result (or its cancel), so it cannot live in dlg — a blanket
	// clear at each result would wipe it before consumption. dialogHandoff is
	// the checked control state covering both staged handoffs (see
	// app_dialog_handoff_state.go); the slots are written only through its
	// stage/consume/cancel helpers.
	pendingWorkspaceCreate pendingWorkspaceCreateState
	dialogHandoff          dialogHandoffState
	// pendingLaunchTask carries the assistant/workspace picked with ctrl+t
	// across to the first-task dialog before the LaunchAgent dispatch.
	pendingLaunchTask pendingLaunchTaskState
	// Assistants chosen during workspace creation, keyed by workspace ID and
	// launched once that workspace is activated, so creating a workspace lands
	// the user in a live agent tab instead of making them re-pick the same
	// assistant. Keyed rather than a single slot because creations are async and
	// unordered: two started back to back are both in flight, and a single slot
	// would let the second overwrite the first, leaving it with no agent.
	pendingLaunchAssistants map[string]string

	// bulk drives a marked-set lifecycle op (shelve, restore, purge, delete)
	// one workspace at a time through the literal per-row handler — the
	// driver lives in internal/app/bulkops; its seams are wired in
	// initBulkDriver.
	bulk bulkops.Driver
	// bulkTargets is the set the current batch was started with, meaningful only
	// while bulk.Active(); see startBulk.
	bulkTargets []bulkops.Target

	// Git write-back seams. All nil in production (each falls back to the real
	// git.* function); tests install fakes to assert the dialog→git wiring
	// without a real repo.
	commitAllFn        func(context.Context, string, string) error
	mergeBranchFn      func(context.Context, string, string) error
	abortMergeFn       func(context.Context, string) error
	checkedOutBranchFn func(string) (string, error)
	// copyToClipboardFn is the transcript-export sink seam: nil in
	// production (falls back to common.CopyToClipboardE); tests stub it so
	// the copy path never shells out to pbcopy mid-test. The error return
	// feeds the result toast — the copy outcome is reported to the user.
	copyToClipboardFn func(text, label string) error
	localBaseBranchFn func(repoPath, base string) string

	// Git status management
	fileWatcher     *git.FileWatcher
	fileWatcherCh   chan messages.FileWatcherEvent
	fileWatcherErr  error
	stateWatcher    *stateWatcher
	stateWatcherCh  chan messages.StateWatcherEvent
	stateWatcherErr error

	// Layout
	width, height int
	keymap        KeyMap
	styles        common.Styles
	canvas        *lipgloss.Canvas
	// Lifecycle
	ready        bool
	quitting     bool
	err          error
	shutdownOnce sync.Once
	ctx          context.Context
	supervisor   *supervisor.Supervisor
	// Prefix mode (leader key)
	prefixActive   bool
	prefixToken    int
	prefixSequence []string

	// tmuxActivity holds tmux activity-scan bookkeeping (tokens, coalescing,
	// shared-scan ownership, per-session hysteresis).
	tmuxActivity    tmuxActivityState
	tmuxOptions     tmux.Options
	tmuxAvailable   bool
	tmuxCheckDone   bool
	projectsLoaded  bool
	tmuxInstallHint string
	instanceID      string // Immutable after init; safe for read-only access from Cmd goroutines.

	// lifecycle holds workspace create/delete/persist bookkeeping.
	lifecycle workspaceLifecycleState

	// Perf tracking
	lastInputAt         time.Time
	pendingInputLatency bool

	// renderCache holds the chrome/drawable caches for layer-based rendering.
	renderCache renderCacheState

	// External message pump (for PTY readers)
	externalMsgs     chan tea.Msg
	externalCritical chan tea.Msg
	externalSender   func(tea.Msg)
	externalOnce     sync.Once
}

// dialogContext is per-dialog scratch: written when a dialog is shown, read
// in handleDialogResult, then cleared wholesale so nothing leaks into the
// next dialog's lifecycle.
type dialogContext struct {
	project          *data.Project
	workspace        *data.Workspace
	trustScriptsHash string
	// bulkTargets carries the confirmed bulk-op set from the dialog to
	// its result handler.
	bulkTargets []bulkops.Target
	// mergeBase is the local base branch the merge confirmation resolved and
	// verified, carried to the confirm handler so it reports the same branch
	// the user was shown.
	mergeBase string
	// transcript carries the pane transcript captured when the save-transcript
	// dialog opened — the terminal keeps scrolling while the dialog is up, so
	// the bytes must be snapshotted at open, not read again on confirm.
	transcript string
	// runSessions carries the picker's enumerated sessions so the result
	// handler maps the dialog's Index back to a session entry.
	runSessions []process.RunSessionEntry
	// portReleaseCount is the displayed orphan count the typed-confirm
	// release dialog asked for — enforced intent, not just ceremony: the
	// result handler rejects any typed value that does not match it.
	portReleaseCount int
}

// pendingWorkspaceCreateState is the create-workspace→agent-picker handoff:
// written by the create-workspace result, consumed by the agent-picker
// result or its cancel path. Crosses two dialogs by design — see App.dlg.
type pendingWorkspaceCreateState struct {
	project *data.Project
	name    string
	// base is the create-from ref the create dialog's optional second field
	// collects; "" is the common case and workspacesvc.ResolveBase treats
	// empty as "detect the default branch". Distinct from the workspace
	// branch name (derived from name) — attach-vs-create behavior is the
	// service's, keyed on that branch, not on base.
	base string
}

// pendingLaunchTaskState is the agent-picker→task-dialog handoff: written by
// the picker result when the user picks an assistant with ctrl+t, consumed by
// the launch-task dialog result. assistant non-empty means armed — the picker
// never emits RequestTask without a valid selection.
type pendingLaunchTaskState struct {
	assistant string
	workspace *data.Workspace
}
