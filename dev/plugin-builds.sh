#!/usr/bin/env bash
# Lists the otelcol-contrib plugin build modules (decisions 76 and 80), one
# directory per line, relative to the repository root.
#
#   dev/plugin-builds.sh            every build
#   dev/plugin-builds.sh workspace  the build in go.work, built with the core
#   dev/plugin-builds.sh alone      the others, each built on its own with
#                                   GOWORK=off so nothing raises its versions
#   dev/plugin-builds.sh json-alone the others as a JSON array, for a CI matrix
set -euo pipefail
cd "$(dirname "$0")/.."

in_work() { grep -Eq "^[[:space:]]*\./$1[[:space:]]*$" go.work; }

all=$(ls -d cmd/otelcov-plugin-*/ | sed 's#/$##' | sort -V)
case "${1:-all}" in
all) echo "$all" ;;
workspace) for d in $all; do in_work "$d" && echo "$d"; done ;;
alone) for d in $all; do in_work "$d" || echo "$d"; done ;;
json-alone)
	out=
	for d in $all; do in_work "$d" || out="$out${out:+,}\"$d\""; done
	echo "[$out]"
	;;
*)
	echo "usage: $0 [all|workspace|alone|json-alone]" >&2
	exit 2
	;;
esac
