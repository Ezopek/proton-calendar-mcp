#!/usr/bin/env bash
# capture-help.sh BACKEND OUTDIR
#
# Records the `--help` text of every `proton calendar ...` command of a Backend
# binary as golden text. A maintainer runs it; default
# CI never does (the coverage test reads the committed files, not the binary).
#
#   scripts/capture-help.sh PATH/TO/backend/proton testdata/backend/v5.1.0-ezop.1/help
#
# Isolation. Every run of the Backend is `env -i` with a throwaway HOME, XDG and
# working directory, no stdin, the CLI told not to log or prompt, and
# `unshare -rn`: a new user and network namespace with no interface but
# loopback, so no IP traffic leaves the host (host Unix sockets stay reachable
# through the shared filesystem; help is not expected to use any). If `unshare -rn` does not work
# here the script stops; it never runs the Backend without it. Help needs no
# login, no network and no session; any non-empty stderr or non-zero exit stops
# the capture. Linux only (fixtures are recorded on Linux).
#
# Output. OUTDIR gets one file per command path, spaces turned into dots:
# calendar.txt, calendar.events.txt, calendar.events.list.txt, ... Each file is
# the help text as printed. version.txt is the `version` output, which names the
# binary the help came from. The tree is found from the help itself: a command
# whose help has a "Commands:" block is a group, and every name in the block is
# captured in turn. OUTDIR is replaced only after the whole tree has been
# captured, so a re-capture on another binary shows as a plain text diff
# (`git diff`, or `diff -ru OLD NEW`) including removed and added commands.
set -euo pipefail

if [ "$#" -ne 2 ]; then
	echo "usage: capture-help.sh BACKEND OUTDIR" >&2
	exit 2
fi
backend=$(realpath -- "$1")
out=$2
[ -f "$backend" ] && [ -x "$backend" ] || { echo "capture-help: $1 is not an executable file" >&2; exit 2; }
[ "$(uname -s)" = Linux ] || { echo "capture-help: Linux only" >&2; exit 2; }
unshare -rn true 2>/dev/null || { echo "capture-help: 'unshare -rn' does not work here; refusing to run the Backend with network access" >&2; exit 1; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/home" "$work/new"

# backend_run ARGS...: one isolated run; prints stdout, fails on stderr or a non-zero exit.
backend_run() {
	(cd "$work/home" && env -i PATH=/usr/bin:/bin HOME="$work/home" XDG_CONFIG_HOME="$work/home/c" \
		XDG_DATA_HOME="$work/home/d" XDG_STATE_HOME="$work/home/s" XDG_CACHE_HOME="$work/home/x" \
		TERM=dumb NO_COLOR=1 PROTON_NO_LOG=1 PROTON_NO_INPUT=1 \
		unshare -rn "$backend" "$@" </dev/null 2>"$work/stderr") || return 1
	[ ! -s "$work/stderr" ]
}

backend_run version >"$work/new/version.txt" || { echo "capture-help: 'version' failed" >&2; exit 1; }

# capture PATH...: record the help of that command path, then of each command it lists.
capture() {
	local file
	file="$work/new/$(IFS=.; echo "$*").txt"
	backend_run "$@" --help >"$file" || { echo "capture-help: '$*' --help failed or wrote to stderr" >&2; exit 1; }
	local name
	# shellcheck disable=SC2013 # command names are single words
	for name in $(awk '/^Commands:$/ {on=1; next} on && NF==0 {on=0} on {print $1}' "$file"); do
		capture "$@" "$name"
	done
}
capture calendar

rm -rf "$out"
mkdir -p "$(dirname "$out")"
mv "$work/new" "$out"
echo "capture-help: $(find "$out" -name 'calendar*.txt' | wc -l) command paths recorded in $out"
