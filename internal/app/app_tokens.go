package app

// Distinct types for the App's dedup/generation counters, so the compiler
// rejects cross-assignment between unrelated token streams (e.g. comparing an
// activity-scan token against a persist token). Each token increments when a
// new generation is issued; handlers drop messages carrying a stale token.

// activityTickerToken identifies a tmux activity ticker generation. It is
// separate from activityScanToken so a scan cannot make its own ticker's next
// tick stale.
type activityTickerToken int

// activityScanToken identifies a tmux activity scan generation; only starting
// a scan advances it.
type activityScanToken int

// projectsLoadToken identifies a projects-load generation; out-of-order
// reloads are dropped by comparing against the last applied token. The token
// crosses the messages package boundary as a plain int
// (messages.ProjectsLoaded.LoadToken).
type projectsLoadToken int

// persistToken identifies a workspace-persist debounce generation.
type persistToken int
