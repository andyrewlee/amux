# Configuration

amux reads a single user config file at `~/.amux/config.json` by default (optional —
missing or malformed sections fall back to defaults). This document covers
each config section and the environment variables amux honors.

## Data directory

Set `AMUX_DATA_DIR` to choose where amux stores its config, project registry,
workspace metadata, worktrees, logs, transcripts, and pane launcher. This
setting is read before amux loads `config.json`.

```bash
export AMUX_DATA_DIR="$HOME/.local/share/amux"
```

Use a dedicated directory. amux creates it if needed and sets its permissions
to `0700` on startup. Use an absolute path or a path starting with `~/`.
An unset or blank value keeps the default `~/.amux`. Changing this variable
leaves existing data in place. Paths shown under `~/.amux` in these docs
are relative to the selected directory.

`AMUX_WORKSPACES_ROOT` takes precedence for worktrees only. A repository's
`.amux/workspaces.json` stays in that repository. To run independent sets of
tmux sessions, also choose a distinct `AMUX_TMUX_SERVER`.

## The `ui` section

```json
{
  "ui": {
    "show_keymap_hints": true,
    "theme": "gruvbox",
    "tmux_server": "amux",
    "tmux_config": "/path/to/tmux.conf",
    "tmux_sync_interval": "30s",
    "notify_on_done": true,
    "viewer_command": "nvim"
  }
}
```

| JSON key             | Type   | Meaning                                                                        |
|----------------------|--------|--------------------------------------------------------------------------------|
| `show_keymap_hints`  | bool   | Show keybinding hints in the UI. Default `false`.                              |
| `theme`              | string | Theme ID (listed below). Default `"gruvbox"`.                                  |
| `tmux_server`        | string | tmux server (`-L` socket) name for amux's sessions. Empty = `"amux"` — a dedicated server socket, deliberately separate from your default tmux server (plain `tmux ls` will not show amux's sessions; use `tmux -L amux ls`). |
| `tmux_config`        | string | Path to a tmux config file (`-f`). Empty = `/dev/null` — amux sessions deliberately ignore your tmux config so user settings cannot break workspace terminals. |
| `tmux_sync_interval` | string | Duration between tmux session reconciliations (e.g. `"30s"`). Default `7s`; minimum `500ms` — lower values are clamped up. |
| `notify_on_done`     | bool   | Ring the terminal bell when an agent finishes. Default `false`.                 |
| `viewer_command`     | string | Shell command the file viewer tab runs as `<command> -- <file>` (e.g. `nvim`, `less -R`). Default `"vim"`. Expects a TUI program — a GUI command opens nothing visible in the pane. |

Theme IDs, dark: `tokyo-night`, `dracula`, `nord`, `catppuccin`, `gruvbox`,
`solarized`, `monokai`, `rose-pine`, `one-dark`, `kanagawa`, `everforest`,
`ayu-dark`, `github-dark`. Light: `solarized-light`, `github-light`,
`catppuccin-latte`, `one-light`, `gruvbox-light`, `rose-pine-dawn`.

`theme`, the three tmux keys, `show_keymap_hints`, `notify_on_done`, and
`viewer_command` are also editable in the Settings dialog (`Interface`
section). Dialog edits persist here and apply live — except
`viewer_command`, which lands on the next viewer tab, and the tmux keys,
which apply on next launch (the dialog shows a restart hint). If the write
fails, the error is reported and the confirmed values stay active in memory;
reopening Settings and confirming retries the pending save even when that
dialog changed nothing — theme/interface/tmux share one save, assistants
retry independently. Esc drops the open dialog's unconfirmed edits without
clearing a save obligation from an earlier confirmation.

The tmux keys map to environment variables of the same purpose —
`AMUX_TMUX_SERVER`, `AMUX_TMUX_CONFIG`, `AMUX_TMUX_SYNC_INTERVAL` — which amux
also accepts directly. In the app a non-empty config value wins over the
environment. The headless verbs (`amux agent ls`, `send`, `wait`) use the
server and config keys the other way round: the environment first, then the
config file, then the default. An agent's pane inherits the variables from the
amux that hosts it, so that order keeps the verbs on that amux's server. They
ignore `$TMUX`, and read a missing or malformed file as unset.

The path pickers that accept file or directory input (add project, transcript
browser) treat typed input two ways: a plain name fuzzy-filters the listed
rows, while an explicit path — absolute, `~`, `~/…`, `./…`, `../…`, or any
input containing a separator — is resolved literally, so `enter`/`tab` act on
the typed path rather than the highlighted row.

Git invocations enforce their deadlines against the whole process group on
Unix (leader-only on Windows) plus a short bounded output drain: a canceled
git child cannot keep a worktree lock or an inherited output pipe open
indefinitely. When the requested workspace branch already exists, creation
attaches to it rather than failing; a rolled-back create removes the
worktree but deletes the branch only when that create made it — a
pre-existing branch is never destroyed by rollback.

## Environment variables

Variables injected **into** agents (`AMUX_WORKSPACE_*`, `AMUX_PORT`,
`AMUX_PORT_RANGE`) and the debugging surface (`AMUX_LOG_LEVEL`,
`AMUX_PTY_TRACE`, `AMUX_PPROF`, `AMUX_DEBUG_SIGNALS`, `AMUX_PROFILE*`,
`AMUX_ENABLE_OSC52_CLIPBOARD`, `AMUX_MAX_ATTACHED_*`, `AMUX_ALLOW_GIT_HOOKS`)
are documented in the README's environment section — including the repo-local
`filter.*` driver refusal that `AMUX_ALLOW_GIT_HOOKS=1` opts out of. The same
section covers the custom env layering — repo `env` (trust-gated, **scripts
only**) < project
env (`~/.amux/project-env.json`, press `E`) < workspace env (press `e`).
Interactive sessions (agents, sidebar terminals) get the injected vars plus
the project and workspace layers — never repo `env`, even when trusted — and
their `PATH` is amux's augmented value appended after every user layer, so a
layer cannot shadow it.
Workspace env edits persist as a field-scoped transaction on
`workspace.json`: only the `env` map is rewritten, so an `e` edit cannot
revert a rename, script change, or tab save committed in the meantime.

`AMUX_PORT`/`AMUX_PORT_RANGE` are durable reservations, not per-process draws:
the first spawn commits the workspace's interval to
`~/.amux/port-reservations.json` (keyed by its persisted metadata ID, never a
path hash) and every process sharing that state home reuses it. The compiled
base/width defaults shape only new reservations — intervals already committed
keep their original bounds, reservations are never reclaimed automatically,
and a corrupt or
newer-schema registry fails closed (spawns and the `i` status view surface the
error rather than guessing). The `i` status dialog's `cleanup` section also
reports how many committed reservations are owned by workspace IDs that no
longer exist — an orphan count whose `R` key opens a typed-confirm release:
type the displayed count to proceed, and a fresh probe re-derives the set
before deleting it, so a changed set may release fewer or none. Live,
shelved, and in-flight workspace records all count as owners, so a shelf
retains its range until it is restored or fully deleted. Deleting the
registry while sessions exist orphans their ranges — treat it as live state.

The rest:

| Variable                  | Meaning                                                                                    |
|---------------------------|--------------------------------------------------------------------------------------------|
| `AMUX_DATA_DIR`           | [Data directory](#data-directory) for user settings and state (default `~/.amux`). |
| `AMUX_WORKSPACES_ROOT`    | Relocate worktrees (default `workspaces/` under the data directory). amux re-exports the resolved value under the same name so internal packages see one consistent root. |
| `AMUX_TMUX_SERVER`        | Same as `ui.tmux_server`.                                                                  |
| `AMUX_TMUX_CONFIG`        | Same as `ui.tmux_config`.                                                                  |
| `AMUX_TMUX_SYNC_INTERVAL` | Same as `ui.tmux_sync_interval`.                                                           |
| `AMUX_LOG_RETENTION_DAYS` | Days of `~/.amux/logs` retention. Default 14.                                              |
| `AMUX_PPROF_ALLOW_REMOTE` | With `AMUX_PPROF` set, bind pprof on all interfaces instead of loopback. Off by default because pprof endpoints expose internals — set `=1` only on trusted networks. |
| `AMUX_PERF_TEST`          | `=1` enables the opt-in perf scenario tests in `internal/ui/center` (skipped otherwise; test-only). |
| `AMUX_PERF_LOG_DIR`       | Directory for perf snapshot output from `AMUX_PERF_TEST` runs (test-only; defaults to the OS temp dir). |
| `AMUX_E2E_BIN`            | Path to a prebuilt binary for `internal/e2e` tests (test-only).                            |

Injected into every hosted pane (never set by users — the reserved `AMUX_*`
namespace strips user layers from setting them):

| Variable          | Meaning                                                                                    |
|-------------------|--------------------------------------------------------------------------------------------|
| `AMUX_ENV`        | Always `1`; marks a pane as amux-hosted so scripts can branch on it.                        |
| `AMUX_BIN_PATH`   | Absolute path to the amux binary hosting this pane, so a wrapper or agent can call `"$AMUX_BIN_PATH" report` / `wait` / `agent ls` / `send` (and `--skill` for the one-read manual) even when `amux` is not on the pane's `PATH`. Survives binary self-update via the same stable-launcher resolution as pane spawns. |

`AMUX_SKIP_LINT` and `AMUX_SKIP_HARNESS` are contributor git-hook flags, not
runtime configuration — the amux process never reads them, and each removes
only its named gate in `.githooks/` (lint still runs formatting, drift, and
file-length checks; harness still runs lint, e2e, and the tmux probe). See
CONTRIBUTING.md.

## The `assistants` map

amux ships a built-in roster of AI coding agents, but you are not limited to it.
The user config file lets you **override a built-in's launch command** or **add
a brand-new assistant** (for example a company-internal CLI or a tool amux does
not know about yet). This section describes that `assistants` config.

## Where the config lives

amux reads `config.json` in the [data directory](#data-directory), by default
`~/.amux/config.json`.

The file is optional. A missing file, malformed JSON, or a broken `assistants`
section falls back to the built-in defaults; a valid `assistants` section is
merged on top of them. (This is per-user global config, distinct from the
per-project `.amux/workspaces.json` described in the README — whose lifecycle
scripts run under amux's teardown ordering: delete/shelve cancels and drains
in-flight setup and on-done hooks, stops the run script, then runs `archive`
before the worktree is removed. On-done dispatch is independent per eligible
session — one hook's dispatch failure reports its own warning without
blocking the rest of the same scan, and completed edges never replay.)

Loading is tolerant, but **saving is strict**: when amux persists a section
(UI settings or assistants) it first reads the existing document and refuses
to write if that document is unreadable, malformed, or a non-object root such
as a top-level `null`. A save that proceeded on a partial view could silently
drop sections it does not own, so the error is surfaced and the file is left
untouched instead. A missing or empty file is still treated as an empty
config and written normally — missing is not the same as rejected.

Saving assistants merges onto the file as it is at that moment. Only the
assistants and fields you changed in this amux since it loaded or last saved
are written, so an entry you added by hand while amux was running, or a key
amux does not know, is kept. A setting you put back to its built-in value is
removed from the file, because absent means "use the built-in".

The project-level registries — `project-env.json`, `project-scripts.json`,
and the `trusted-scripts.json` approval store — share the same boundary with
one deliberate difference. An existing file that cannot be read refuses the
save or approval and is preserved byte-for-byte, and a missing file
initializes. Corrupt JSON depends on the file: `project-env.json` and
`project-scripts.json` are moved to `.bak` and the save is refused, so the
retry writes clean (if a `.bak` already exists, the save is refused and both
files stay as they are); only `trusted-scripts.json` is replaced, when you
approve a repo's scripts. `project-scripts.json`
is a live read layer (resolution only — nothing in the UI writes it yet);
its shape is `{"version": 1, "scripts": {"<abs repo path>": {"setup": "...",
"run": "...", "archive": "...", "on-done": "..."}}}` and each script resolves
repo `.amux/workspaces.json` → workspace record → this file. Revocation runs
through the `i` workspace-status dialog (`U`, typed-confirm) and is stricter
than approval in one respect: a corrupt or unreadable `trusted-scripts.json`
refuses the delete and keeps its bytes, since the store cannot safely tell
which grant it would be dropping.

## The `assistants` schema

The config schema has an `assistants` object. Each **key** is the assistant
name; each **value** overrides that assistant's launch settings:

```json
{
  "assistants": {
    "mytool": { "command": "mytool --interactive", "interrupt_count": 2, "interrupt_delay_ms": 100 }
  }
}
```

The value fields (all optional) are:

| JSON key             | Type   | Meaning                                                              |
|----------------------|--------|---------------------------------------------------------------------|
| `command`            | string | Shell command amux runs to launch the assistant.                    |
| `interrupt_count`    | number | Number of Ctrl-C signals amux sends to interrupt the agent.         |
| `interrupt_delay_ms` | number | Delay, in milliseconds, between those Ctrl-C signals.               |

Defaults applied when a value is kept: on a **built-in** entry an omitted field
inherits that built-in's default (Claude's `interrupt_delay_ms` is `200`); on a
**custom** entry `interrupt_count` falls back to `1` if missing or not positive
and `interrupt_delay_ms` to `0` if missing or negative. An explicit
`"interrupt_delay_ms": 0` is meaningful — it disables the spacing between
Ctrl-C signals — and it stays zero: saves write the effective value, so a
zero-delay override survives a Settings edit and reload instead of silently
inheriting the built-in delay again.

(For completeness on key delivery: a focused terminal receives unreserved
control chords as bytes — `Ctrl+Q` arrives as `0x11`, and a focused sidebar
terminal also receives `Ctrl+]` as `0x1D` while the center pane reserves it
for tab cycling. Beyond chords, every other unreserved key passes through
modifier-faithful — arrows, Home, End, Delete, Insert, and F1–F12 with every
shift/alt/ctrl combination arrive as the exact sequence a terminal would
send; unmodified `PgUp`/`PgDn` also pass through to a full-screen
(alternate-screen) application, which owns its own scrolling, while
primary-screen panes keep them for amux scrollback. See README's
center-pane keys for the full surface.)

Assistant names must start with a letter or number and may contain only letters,
numbers, dots, dashes, or underscores (max 100 characters). Names are matched
case-insensitively (they are lowercased). An entry whose name fails validation
is ignored.

Settings changes apply to launches requested after the save. A launch already
dispatched — a new tab, a placeholder restore, a reattach, or a restart — runs
the `command`/interrupt values captured when it was requested, so editing an
assistant mid-launch never changes what that launch runs. Attaching to an
existing tmux session never re-runs the pane's command either: reattach binds
to the session as it is. Sidebar terminal attaches are fenced per attempt as
well: only the newest in-flight attach's outcome is applied, an explicit
detach during an attach wins, and a stalled attempt is released for safe
retry rather than letting its late result replace the newer terminal.

## Adding a custom assistant

The fastest path is in-app: open **Settings**, Tab to **Assistants**, and press
**Ctrl+A** to add a name and command (the same validation below applies, and
interrupt fields default sensibly). All in-app text fields — assistant
name/command, the tmux server/config/sync-interval fields, and the env and
lifecycle-script editors — accept bracketed paste: only the first pasted line
is appended to the focused field (later lines and control bytes are dropped),
and paste never submits, cancels, or toggles a row. To do it in the file instead, give the new
key a **non-empty `command`** — that is the only requirement:

```json
{
  "assistants": {
    "mytool": { "command": "mytool --interactive" }
  }
}
```

After this, `mytool`:

- **appears in the assistant picker** (the agent-selection dialog), listed after
  the built-in agents — arrows/`tab`/`shift+tab` move through the list and any
  printable key narrows it as a fuzzy filter;
- is **treated as a chat agent**, exactly like the built-ins.

A custom entry **without** a `command` is dropped (there would be nothing to
launch), so always include one for a new name.

### Caveat: custom assistants have no brand color

The built-in agents each render with a dedicated brand color. A custom
(non-built-in) assistant does **not** get one — it falls back to the default
primary color. This is purely cosmetic; the assistant is fully functional
otherwise.

## Self-update install guarantees

When the in-app self-update applies a verified release, the executable at its
installed pathname is never absent mid-update: the current binary is copied
to a random backup path (not moved), the staged replacement lands via one
same-directory rename over the live path, and the directory is synced before
and after that rename. Every failure before the rename leaves the old binary
in place; a failure during the post-replacement directory sync leaves the new
binary installed and keeps the backup — the reported error names the backup
path and prints a quoted `mv` command for manual recovery.

Two things this does not promise: it is not a multi-process transactional
update (two concurrent amux instances applying the self-update can race each
other), and it cannot provide universal power-loss immunity (a crash can lose
filesystem state that was never synced). The guarantees are pathname
continuity, atomic old-or-new replacement, and a recoverable backup on
post-commit errors.

## Diff viewer scrolling model

Not a config knob — documented here because it is part of the behavior users
observe: the diff viewer's `w` key toggles line wrapping, and with wrap on,
`j`/`k`/wheel/page keys move through **display rows** (a wrapped long line
occupies several), not source lines. Every wrapped segment is reachable — the
footer's position counter and the wheel affordance count display rows.
`n`/`p` continue to jump between hunk headers, and resizing or toggling wrap
re-anchors the view to the same source line when possible. `/` search
selection scrolls to the wrapped display segment that actually contains the
hit (a tail-of-line match is never left below the viewport), keeping the
enclosing `@@` header in view when it fits with that segment. `v` opens the
diffed file itself in a `viewer_command` tab (the same jump the Changes
list's `v` makes for the selected change; a deleted file reports instead of
opening an empty buffer).

## Output viewer search

Not a config knob — documented here because it is observable behavior: the
`R` (run output) and `O` (script output) viewers accept `/` to open a query
field. Matching is literal and case-insensitive — no regex, no quoting
syntax — and covers only the viewer's retained, sanitized snapshot; output
dropped from the tail buffer is not searchable. `enter` accepts the query
and jumps to the first match, `n`/`N` cycle matches (the footer shows
`match k/N` and `(wrapped)` after a wrapped jump), and `esc` exits the
query field before it can close the viewer. The `i` workspace-status panel
has no search. Every output-viewer flavor (`R`, `O`, `i`) also binds `y`:
it copies the retained snapshot — the same text the search covers — to the
OS clipboard and confirms by toast.

## Project tree loading model

Not a config knob — documented here because it is observable behavior: the
sidebar's Project tab loads directories asynchronously. `l`/`enter` expansion,
`r` refresh, `.` hidden-file toggle, and workspace switches return instantly
and fill rows in as reads complete; a pending directory shows `…`, a failed
one shows a brief error retried via `r`. The number of concurrent directory
reads is a fixed internal bound — there is no setting for it, and nothing in
the config or session files records tree state. The tree's `/` filter matches
only loaded entries (children of a never-expanded directory are not read yet);
matching entries render with their ancestor directories, expansion state
untouched.

## Overriding a built-in's command

The same map overrides the built-in agents. For a built-in you only need to set
the field(s) you want to change — the command keeps its built-in default unless
you provide one. For example, to launch `claude` through a wrapper while keeping
its interrupt behavior:

```json
{
  "assistants": {
    "claude": { "command": "my-claude-wrapper" }
  }
}
```

The built-in roster (default names) is: `claude`, `codex`, `opencode`, `droid`,
`cursor`, `pi`, `omp`, `antigravity`, `fx`, `grok`, `amp`, `cline`, `devin`,
`prime-agent`.
