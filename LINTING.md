# Linting Strategy

This repository is lint-driven by design. The goal is to keep code quality high and keep code shape consistent across humans and coding agents.

## Current Gate (Local — No GitHub Actions)

The required gate is:

```bash
make devcheck
```

This runs:

- `lint-config-drift` — fails if `.golangci.strict.yml` drops lines present
  in `.golangci.yml`
- `check-fmt-config` — fails if the Makefile `LOCAL_PREFIXES` no longer
  mirrors `.golangci.yml`'s local-prefixes
- `check-file-length` — `*.go` files must be <= 500 lines
- `docs-check` — fails if the README, STORAGE or CONTRIBUTING passages that
  mirror code drift from it
- `check-fuzz-targets` — fails unless the Makefile's fuzz recipe and the
  tree's `func Fuzz` declarations match one-to-one
- `check-fmt-versions` — fetches golangci-lint's `go.mod` and compares its
  vendored `gofumpt`/`x/tools` versions against the Makefile pins
  (`scripts/check_fmt_versions.sh`); NOTEs when offline, FAILs under
  `FMT_VERSION_STRICT=1` (which `make ci` sets)
- `go vet ./...`
- `make test` — `go test` on all packages except `internal/tmux`,
  `internal/e2e`, `internal/app`, `internal/process`, `internal/pty`, and
  `internal/ui/sidebar` (the package list comes from
  `scripts/test_pkgs.sh --exclude-app`), followed by `tmux-skip-check`,
  which runs those excluded packages and warns when they skip
- `make lint` — `golangci-lint run`, `golangci-lint fmt --diff`, and the file
  length guard (`*.go` files must be <= 500 lines)

This project runs no GitHub Actions: the complete local CI gate is
`make ci` (`devcheck` under `STRICT_TMUX=1` plus `test-race`,
`test-race-tmux`, `tidy-check`, `govulncheck`, `windows-build`,
`harness-smoke`, and `lint-strict-base`). `make ci-nightly` adds the full-tree race run, soak, and the `make fuzz`
sweep (`FUZZ_TIME` per fuzz target; default 30s) —
the former scheduled workflow's coverage; `make ci-tmux-matrix` replays the
tmux version matrix in docker (apt tmux floor + pinned source build).

## One-Time Setup: Pinned golangci-lint

`make lint` / `make devcheck` need the golangci-lint version pinned in
`.golangci-version`. A system golangci-lint is frequently the wrong version and
can produce different diagnostics than the pinned build. A prebuilt binary can also be
rejected when it was built with an older Go than the `go.mod` target
(`build Go < target Go`).

Run this once (and again only if `.golangci-version` changes):

```bash
make lint-tools
```

It builds the pinned version **from source** with your local Go toolchain into
the gitignored `./.cache/bin/`. It is idempotent (a no-op when the local binary
already reports the pinned version) and never deletes an existing good binary.

`make lint`, `make lint-strict`, and `make lint-strict-new` then prefer
`./.cache/bin/golangci-lint` when it matches `.golangci-version`, otherwise they
fall back to a `golangci-lint` on `PATH` (with a version warning from
`check-golangci-version`).

## Phase 2: Strict Ratchet

Phase 2 is enabled as a stricter profile in `.golangci.strict.yml`.

Use it locally on changed code:

```bash
make lint-strict-new
```

Or against a specific base revision:

```bash
make lint-strict-new BASE=origin/main
```

The pre-push hook enforces the same profile on changed code via
`make lint-strict-base`, ratcheted to the merge-base with `BASE_REF`
(default `origin/main`; override with `AMUX_LINT_BASE_REF`).

### Complexity ratchet

The changed-code strict ratchet also gates function-level complexity. The
500-line file guard does nothing about oversized or deeply-nested *functions*
inside sub-500-line files, so `make lint-strict-new` and the pre-push
`lint-strict-base` gate enable:

- `funlen` — `lines: 120`, `statements: 60` (excluded on `_test.go`, where
  table-driven tests legitimately run long)
- `gocyclo` — `min-complexity: 30` (high-branching functions)
- `nestif` — `min-complexity: 5` (deeply nested `if` blocks; a different shape
  than `gocyclo` — a linear nested-`if` chain trips `nestif` but not `gocyclo`)

Because these complexity linters only run with `--new` or `--new-from-rev`,
every existing offender is grandfathered: they never fail on legacy code and
only prevent *new* functions from exceeding the budget (and gently nudge
ongoing decompositions). They are intentionally absent from baseline
`.golangci.yml` and from full-tree `make lint-strict`.

## Phase 3: Baseline Promotion + Escalation

Phase 3 promotes additional low-noise rules into baseline `.golangci.yml`:

- `depguard` (blocks `github.com/pkg/errors` and `io/ioutil`)
- `forbidigo` (blocks direct print/log side-effect APIs in internal packages)
- `thelper` (helper function hygiene in tests)
- `usestdlibvars` (prefer stdlib constants, for example `http.MethodGet`)
- `whitespace` (no unnecessary leading/trailing blank lines)
- `gofumpt` (stricter canonical formatting)

Phase 3 keeps the gate fully automated (no PR-body parsing). It is enforced locally by:

- `make ci` — the complete baseline gate (lint/test/race/harness/tidy/vuln/windows-build)
- the pre-push hook's `make lint-strict-base` — strict changed-code lint against the merge-base with `BASE_REF`

## Baseline Lint Rules

The enforced baseline is in `.golangci.yml`.

Focus areas:

- correctness and safety (`errcheck`, `govet`, `staticcheck`, `unused`, `errorlint`)
- mechanical consistency (`gofumpt`, `gofmt`, `goimports`, `copyloopvar`)
- dependency and output discipline (`depguard`, `forbidigo`)
- hygiene (`nolintlint`, `misspell`, `unconvert`, `ineffassign`, `whitespace`) — the simplification checks formerly provided by a standalone S-series linter are folded into `staticcheck` under the pinned golangci-lint (see `.golangci-version`), not a separate linter
- test helper quality (`thelper`)
- test timing hygiene: new tests must not `time.Sleep` before assertions —
  poll the condition (`eventually`-style helpers exist in `internal/tmux`,
  `internal/e2e`, and `internal/app` watcher tests). Legitimate exceptions
  are sleeps that ARE the subject (TTL/backoff/debounce) or unobservable
  ordering heuristics — mark those with a comment saying why.

## `nolint` Policy

- `nolint` must be specific (for example `//nolint:unused`).
- `nolint` must include a short explanation.
- If a suppression becomes unnecessary, remove it.

## Rule Changes

When adding or tightening lint rules:

1. Prefer low-noise, high-signal rules first.
2. Run lint and tests locally before opening a PR.
3. If a rule causes widespread churn, land it in a follow-up phase with explicit migration notes.

The strict profile is where new rules should be introduced first (ratcheted on changed code), before considering promotion into the baseline gate.

## Ownership And Escalation Rules

Escalation is path-based. For local confidence, use:

- `internal/ui/`, `internal/vterm/`, `cmd/amux-harness/`:
  - run `make harness-presets`
- `internal/tmux/`, `internal/e2e/`, `internal/pty/`, `internal/ui/sidebar/` (the real-tmux tests in `terminal_pty_session_tags_test.go`):
  - run `go test ./internal/tmux ./internal/e2e`
- agent input/send path (`internal/pty/terminal.go`, `internal/ui/center/tab_actor_write.go`, `internal/pty/`, keystroke forwarding):
  - run `make verify-loop` — drives a real keystroke through amux into a real raw-mode agent and asserts it arrives intact (incl. a literal CR). `make devcheck` alone is insufficient: the real-tmux tests skip there, so it gives a false green for send/Enter behavior.
- lint policy files (`.golangci.yml`, `.golangci.strict.yml`, `LINTING.md`, `Makefile`):
  - call out intent in PR summary

## Agent Workflow

For any non-trivial code change, agents should run:

```bash
make lint-tools   # one-time; idempotent, builds the pinned linter into ./.cache/bin
make devcheck
```

For formatting-only maintenance or before large refactors:

```bash
make fmt
```

`make fmt` is pinned to the exact formatter versions the pinned
golangci-lint's `golangci-lint fmt --diff` bundles (versions noted at the
`GOFUMPT`/`GOIMPORTS` vars in the `Makefile`), including the `local-prefixes`
import grouping from `.golangci.yml` — when `.golangci-version` bumps,
re-check the bundled versions in that golangci-lint release's `go.mod` and
bump the pins together so `make fmt-check` stays equivalent to the lint
format gate.

For pull requests, agents should include validation commands run in the PR summary.
