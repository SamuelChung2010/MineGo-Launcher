#!/bin/bash
# Linux x64 packaging (#140): run on the commit being released.
# The update signing key is supplied exclusively by the release workflow,
# or a separate temporary key for an isolated local test. No upload/tag.
set -euo pipefail

if [ "$(uname -s)" != Linux ] || [ "$(uname -m)" != x86_64 ]; then
  echo "build-linux.sh: run on Linux x64" >&2
  exit 1
fi
cd "$(git rev-parse --show-toplevel)"
echo "Building $(git rev-parse --short HEAD)"
if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  echo 'build-linux.sh: MYGO_UPDATER_PRIVATE_KEY is not set (ADR 0013)' >&2
  exit 1
fi
want=$(awk '/^toolchain / {print $2}' go.mod)
if [ -z "$want" ] || [ "$(go env GOVERSION)" != "$want" ]; then
  echo "Go toolchain mismatch: expected $want" >&2
  exit 1
fi

licenses=resources/third-party-licenses
build=build/linux-amd64
dist=dist/linux-amd64
# Do not mix stale outputs from an earlier run with this release.
rm -rf "$licenses" "$build" "$dist"
modules=$(mktemp)
trap 'rm -f "$modules"; rm -rf "$licenses"' EXIT
mkdir -p "$licenses"
cp "$(go env GOROOT)/LICENSE" "$licenses/go-stdlib-LICENSE"
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go list -tags=mygo_nowebview -deps \
  -f '{{if .Module}}{{.Module.Path}}|{{.Module.Dir}}{{end}}' ./cmd/minego | \
  sed '/^$/d; /^github\.com\/SamuelChung2010\/MineGo|/d' | sort -u > "$modules"
count=0
while IFS='|' read -r mod dir; do
  found=0
  for f in "$dir"/LICENSE* "$dir"/COPYING* "$dir"/NOTICE*; do
    if [ -f "$f" ]; then
      cp "$f" "$licenses/$(echo "$mod" | tr / -)-$(basename "$f")"
      found=1
    fi
  done
  if [ "$found" = 0 ]; then
    echo "No licence file found for linked module $mod in $dir" >&2
    exit 1
  fi
  count=$((count + 1))
done < "$modules"
if [ "$count" -lt 4 ]; then
  echo "Expected at least 4 linked third-party modules for linux/amd64, found $count" >&2
  exit 1
fi
cp release/linux-licenses/* "$licenses/"
echo "Collected Go stdlib LICENSE, $count third-party module licence(s) and AppImage runtime notices"

CGO_ENABLED=0 GOFLAGS=-tags=mygo_nowebview go tool mygo build -platform linux/amd64

shopt -s nullglob
images=("$build"/*-linux-x86_64.AppImage)
archives=("$build"/*-linux-amd64.tar.gz)
manifest="$build/update-linux-amd64.json"
if [ "${#images[@]}" -ne 1 ] || [ "${#archives[@]}" -ne 1 ] || [ ! -f "$manifest" ] || [ ! -f "$build/install.sh" ] || [ ! -x "${images[0]}" ]; then
  echo 'Expected one executable AppImage, one tar.gz, install.sh and update-linux-amd64.json' >&2
  exit 1
fi
mkdir -p "$dist"
cp "${images[0]}" "${archives[0]}" "$manifest" "$build/install.sh" LICENSE THIRD_PARTY_NOTICES.md "$dist/"
cp -r "$licenses" "$dist/"
find "$build" -maxdepth 1 -type f -name '*.delta' -exec cp {} "$dist/" \;
(
  cd "$dist"
  find . -type f ! -name SHA256SUMS-linux.txt -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS-linux.txt
  sha256sum -c SHA256SUMS-linux.txt
)
echo "Artifacts in $dist:"
ls -l "$dist"
