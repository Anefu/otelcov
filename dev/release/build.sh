#!/usr/bin/env bash
# Builds otelcov's release archives (decision 79): the CLI and every
# otelcol-contrib plugin build (dev/plugin-builds.sh), per platform, with LICENSE, README.md and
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
# The plugin build in the workspace is built with the CLI; the others on
# their own, so nothing raises their dependencies (decision 76).
work=$(dev/plugin-builds.sh workspace | sed 's#^#./#')
alone=$(dev/plugin-builds.sh alone)
export CGO_ENABLED=0 GOFLAGS=-mod=readonly

go run ./dev/release/notices -o "$out/THIRD_PARTY_NOTICES.txt" -platforms "${platforms// /,}" \
	./cmd/otelcov $work -alone $(echo "$alone" | sed 's#^#./#')

for p in $platforms; do
	os=${p%/*} arch=${p#*/}
	name="otelcov_${version}_${os}_${arch}"
	dir="$out/$name"
	mkdir -p "$dir"
	GOOS=$os GOARCH=$arch go build -trimpath -o "$dir/" ./cmd/otelcov $work
	for m in $alone; do
		(cd "$m" && GOOS=$os GOARCH=$arch GOWORK=off go build -trimpath -o "$dir/" .)
	done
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

# The binaries for this machine: the CLI reports the version, finds every
# plugin next to it, and runs a scenario.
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
for m in $(dev/plugin-builds.sh); do
	want="${m#cmd/}: models otelcol-contrib ${m##*-}.0"
	[[ "$got" == *"$want"* ]] || { echo "plugin missing: $want" >&2; exit 1; }
done
ls -l "$out"
