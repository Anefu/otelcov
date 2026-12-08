#!/usr/bin/env bash
# Builds otelcov's release archives (decision 79): the CLI and both
# otelcol-contrib plugin builds, per platform, with LICENSE, README.md and
# the third-party notices, plus a checksums file.
#
#   dev/release/build.sh <version> <out dir>
#
# Run from the repository root with modules downloadable (not -mod=vendor),
# with the out dir outside the repository.
# For a tag, the CLI must report that version; the tree must stay clean, or
# Go would stamp the binaries +dirty.
set -euo pipefail

version=$1
out=$(mkdir -p "$2" && cd "$2" && pwd)
case "$out/" in
"$(pwd)/"*)
	# Go counts untracked files too: binaries would be stamped +dirty.
	echo "write the archives outside the repository, not to $out" >&2
	exit 1
	;;
esac
platforms="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64"
plugin0134=cmd/otelcov-plugin-otelcol-contrib-0.134
export CGO_ENABLED=0 GOFLAGS=-mod=readonly

go run ./dev/release/notices -o "$out/THIRD_PARTY_NOTICES.txt" -platforms "${platforms// /,}" \
	./cmd/otelcov ./cmd/otelcov-plugin-otelcol-contrib-0.139 -alone ./$plugin0134

for p in $platforms; do
	os=${p%/*} arch=${p#*/}
	name="otelcov_${version}_${os}_${arch}"
	dir="$out/$name"
	mkdir -p "$dir"
	GOOS=$os GOARCH=$arch go build -trimpath -o "$dir/" ./cmd/otelcov ./cmd/otelcov-plugin-otelcol-contrib-0.139
	# Outside the workspace, so nothing raises its dependencies (decision 76).
	(cd $plugin0134 && GOOS=$os GOARCH=$arch GOWORK=off go build -trimpath -o "$dir/" .)
	cp LICENSE README.md "$out/THIRD_PARTY_NOTICES.txt" "$dir/"
	tar -C "$out" -czf "$out/$name.tar.gz" "$name"
	rm -r "$dir"
done
(cd "$out" && sha256sum -- *.tar.gz >"otelcov_${version}_checksums.txt")

if [ -n "$(git status --porcelain)" ]; then
	echo "the build changed the tree, so binaries would be stamped +dirty:" >&2
	git status --porcelain >&2
	exit 1
fi

# The binaries for this machine: the CLI reports the version, finds both
# plugins next to it, and runs a scenario.
host="otelcov_${version}_$(go env GOOS)_$(go env GOARCH)"
check=$(mktemp -d)
tar -C "$check" -xzf "$out/$host.tar.gz"
got=$("$check/$host/otelcov" version)
echo "$got"
# And answers a scenario with them: the sidecar bug, not covered (exit 1).
set +e
run=$("$check/$host/otelcov" scenario testdata/thin-slice/scenarios/02-sidecar-added.yaml)
code=$?
set -e
rm -r "$check"
if [ $code -ne 1 ] || [[ "$run" != *"NOT COVERED"*"inference/vllm-embed"* ]]; then
	echo "the archive's otelcov didn't answer the thin slice's sidecar scenario (exit $code):" >&2
	echo "$run" >&2
	exit 1
fi
case "$version" in
v*) [[ "$got" == "otelcov $version"$'\n'* ]] || { echo "the CLI doesn't report $version" >&2; exit 1; } ;;
esac
for want in "otelcov-plugin-otelcol-contrib-0.134: models otelcol-contrib 0.134.0" "otelcov-plugin-otelcol-contrib-0.139: models otelcol-contrib 0.139.0"; do
	[[ "$got" == *"$want"* ]] || { echo "plugin missing: $want" >&2; exit 1; }
done
ls -l "$out"
