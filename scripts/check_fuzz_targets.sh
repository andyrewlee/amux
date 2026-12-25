#!/usr/bin/env bash
# Fuzz-target gate — keeps the Makefile's `fuzz` recipe and the tree's
# `func Fuzz` declarations in one-to-one correspondence:
#   1. Every -fuzz pattern is anchored ('^Name$$'). `go test -fuzz` takes a
#      regex and refuses to fuzz more than one match, so a bare Name breaks the
#      day someone adds NameSuffix to the same package.
#   2. Every fuzz target has exactly one line, naming the package it lives in,
#      and every line names a target that exists. A target without a line is
#      never mutated; a line without a target passes having fuzzed nothing.
# Text-only (no compile), so devcheck can run it before the slow legs.
set -euo pipefail
cd "$(dirname "$0")/.."

fail=0

# Recipe lines only: the leading tab keeps Makefile comments out.
lines=$(grep -E '^	.*go test .*-fuzz=' Makefile || true)
if [ -z "$lines" ]; then
	echo "ERROR: Makefile has no 'go test -fuzz=' lines — the fuzz recipe changed shape; update this script" >&2
	exit 1
fi

# "./pkg Name" per recipe line; anything not in the anchored form is an error.
anchored="s/^.*-fuzz='\\^(Fuzz[A-Za-z0-9_]*)\\\$\\\$'.* (\\.\\/[^ ]+)\$/\\2 \\1/p"
listed=""
while IFS= read -r line; do
	entry=$(printf '%s\n' "$line" | sed -nE "$anchored")
	if [ -z "$entry" ]; then
		echo "ERROR: Makefile fuzz line is not of the form -fuzz='^Name\$\$' ... ./package:$line" >&2
		fail=1
		continue
	fi
	listed="$listed$entry
"
done <<EOL
$lines
EOL

# Same prunes as check_file_length.sh: local caches are not project code.
declared=$(find . \( -path './.git' -o -path './.cache' -o -path './vendor' \) -prune \
	-o -name '*_test.go' -exec grep -HE '^func Fuzz[A-Za-z0-9_]*\(' {} + \
	| sed -E 's|^(.*)/[^/]*:func (Fuzz[A-Za-z0-9_]*)\(.*$|\1 \2|' || true)

# Plain sort, not sort -u: a target listed twice must show up as a difference.
listed=$(printf '%s' "$listed" | sort)
declared=$(printf '%s\n' "$declared" | sort)
if [ "$listed" != "$declared" ]; then
	echo "ERROR: Makefile fuzz lines and 'func Fuzz' declarations differ" >&2
	echo "  '<' = Makefile line without a matching target (or listed twice), '>' = target without a line:" >&2
	diff <(printf '%s\n' "$listed") <(printf '%s\n' "$declared") | grep '^[<>]' >&2 || true
	fail=1
fi
exit "$fail"
