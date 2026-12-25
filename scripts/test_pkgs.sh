#!/usr/bin/env bash
# Single source for the "no real tmux required" test package set shared by
# `make test-race` and — via --exclude-app — `make test`/`make devcheck`.
#
# Bare output excludes internal/tmux, internal/e2e, internal/pty, and
# internal/ui/sidebar, which need a real tmux server (they run via
# `make test-race-tmux`/tmux-skip-check — keep the package list in
# `Makefile`'s test-race-tmux and tmux-skip-check targets coupled to this
# filter). --exclude-app additionally drops internal/app and internal/process:
# its callers run those two separately (tmux-skip-check for `make test`, the
# excluded-package leg in .githooks/pre-push), so leaving one in would run it
# twice and dropping one there would never run it.
#
# Race coverage for the excluded real-tmux packages (and the real-tmux tests
# inside app) lives in `make test-race-tmux` —
# keep any new real-tmux package in BOTH the default and --exclude-app sets.
set -euo pipefail
cd "$(dirname "$0")/.."

filter='/internal/(tmux|e2e|pty|ui/sidebar)(/.*)?$'
case "${1:-}" in
	"")
		;;
	--exclude-app)
		filter='/internal/((tmux|e2e|pty|ui/sidebar)(/.*)?|app|process(/.*)?)$'
		;;
	*)
		echo "usage: $0 [--exclude-app]" >&2
		exit 2
		;;
esac
if [[ $# -gt 1 ]]; then
	echo "usage: $0 [--exclude-app]" >&2
	exit 2
fi

go list ./... | grep -v -E "$filter"
