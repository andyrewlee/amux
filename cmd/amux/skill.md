# amux skill — driving amux from inside a hosted pane

You are running inside an amux-hosted terminal (`AMUX_ENV=1`). amux is a
TUI orchestrator for parallel coding agents, each in an isolated git
worktree. The verbs below are the supported headless surface; everything
else is the tmux seam (last section).

## Environment

- `AMUX_ENV=1` — you are in an amux pane.
- `AMUX_BIN_PATH` — absolute path to the amux binary. Prefer
  `"$AMUX_BIN_PATH"` over `amux`: amux may not be on your `PATH`.
- `AMUX_WORKSPACE_NAME`, `AMUX_WORKSPACE_ROOT`, `AMUX_WORKSPACE_BRANCH` —
  your workspace's name, checkout root, and branch.
- `ROOT_WORKSPACE_PATH` — the repository's main checkout.
- `AMUX_PORT`, `AMUX_PORT_RANGE` — the port, and `start-end` range, reserved
  for your workspace. Bind dev servers here; siblings have their own.

## Report your status (Program Status Protocol, OSC 7501)

```sh
status() {
  printf '\e]7501;state=%s:msg=%s\e\\' "$1" "$(printf '%s' "$2" | base64 | tr -d '\n')"
}
status working "Refactoring the parser"
status blocked "Which migration should I generate?"
status done "All tests green"
```

Or the validated form (also from any script, not just your pane):

```sh
"$AMUX_BIN_PATH" report --state blocked --kind question --app my-tool --message "needs a decision"
"$AMUX_BIN_PATH" report --state working --progress 40 --message "running tests"
"$AMUX_BIN_PATH" report --clear
```

States: `idle`, `working`, `done`, `blocked`, `error`. `blocked` accepts
`--kind permission|question|auth`; `working` and `blocked` accept
`--progress 0-100`. `working`/`blocked` end at your next
shell prompt or process exit; `done`/`error` survive until you report
again, exit, or clear.

## See the fleet

```sh
"$AMUX_BIN_PATH" agent ls            # workspace  type  state  session
"$AMUX_BIN_PATH" agent ls --json     # one object per session, with its project
"$AMUX_BIN_PATH" agent ls --project NAME --workspace NAME --type agent
```

Filters combine. Two projects can each have a workspace of the same name;
add `--project` to tell them apart.

State is your siblings' reported state when they report, else amux's
scan-derived state, else `-`. With `--json`, a scan failure writes
`{"error":{"code":…,"message":…}}` to stderr (code `unavailable`, exit
4, when tmux cannot be reached).

## See and rename projects

```sh
"$AMUX_BIN_PATH" project ls          # name  path (registry's authoritative names)
"$AMUX_BIN_PATH" project ls --json   # {"name":…,"path":…} per project
"$AMUX_BIN_PATH" project rename ~/Code/checkfu checkfu-old
```

Names are the registry's, not the repo basename — two repos with the same
basename hold distinct names (`checkfu`, `checkfu-2`). `project rename`
moves the project's worktrees under the workspaces root into the renamed
container and rebinds their records in place (sessions, tags, and ports
survive the move). Exit codes: 2 usage, 3 path not registered, 1 any other
failure (including an incomplete migration, whose counts the output
reports), 0 success. With `--json`, a `project ls` failure also writes the
`{"error":{…}}` envelope to stderr.

## Wait on a sibling

```sh
"$AMUX_BIN_PATH" wait --state blocked,error,done [--workspace NAME] [--project NAME] [--timeout 30s]
"$AMUX_BIN_PATH" wait --session NAME   # one exact session, from agent ls
```

Exits 0 on the first matching report (prints `session=… state=… kind=…
app=… message=…`). When a pane under your filter exits while you wait,
wait exits with that program's REAL exit status (prints `session=…
exit=N`, plus the surviving report's fields when one exists). Start wait
before spawning what you wait on — sessions already dead when wait
starts never fire — and only sessions that keep their dead pane can pass
an exit through (run sessions do; agent tab panes vanish with their
process). 2 = timeout or a usage error, 4 = tmux itself unusable, 1 = an
observed exit whose status tmux did not record (signal deaths record
none). A stored `working`/`blocked` report from a pane whose process has
exited never matches.

## Send input to a session

```sh
"$AMUX_BIN_PATH" send --workspace NAME --text "review the diff please" --enter
"$AMUX_BIN_PATH" send --workspace NAME --project NAME --type agent --text "status?" --enter
"$AMUX_BIN_PATH" send --session NAME --keys escape,up,cr
```

`--enter` submits with a literal carriage return (raw-mode-agent safe) as
a separate, delayed command — the same discipline amux uses internally.
`--text` sends bytes verbatim (leading dashes included); `--keys` sends
named keys (`cr escape space tab btab up down left right home end pgup pgdn
bspace delete insert f1..f12 c-x s-x m-x` — only names tmux resolves;
`cr` is the raw submit byte, `btab` is shift+tab). Exactly one live session
must match the target; ambiguity is an error that lists each candidate's
session, type, and state. Sessions whose pane process has exited are ignored
while a live one matches, and refused otherwise — input would have no reader.

Failures are machine-branchable by exit code: 2 usage, 3 target not
found or ambiguous (fix the selector), 4 unreachable — no tmux server,
or the target's pane process has exited — 1 anything else.

## The tmux seam (advanced)

Every hosted session carries `@amux_*` tags and lives on the amux tmux
server (`$AMUX_TMUX_SERVER`, else `ui.tmux_server` in
`config.json` under `$AMUX_DATA_DIR` (default `~/.amux`), else `amux`).
The verbs ignore `$TMUX`. The full
external contract — session-name grammar, tag keys,
input delivery rules, lifetimes — is `docs/ORCHESTRATION.md` in the amux
repository. Prefer the verbs above; they encode the contract's rules for
you.
