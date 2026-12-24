#!/bin/bash
# MineGo macOS (Apple Silicon) packaging (Issue #86).
#
# Run on a Mac from the repository root, on the commit being released:
#   bash release/build-macos.sh
#
# Mirrors .github/workflows/release.yml: collects the licence texts of the
# third-party Go modules linked into the darwin/arm64 build into
# resources/third-party-licenses (shipped inside the .app), builds with
# CGO_ENABLED=0 and -tags=mygo_nowebview, then writes the .dmg and
# SHA256SUMS-macos.txt to dist/macos-arm64. The app is signed ad hoc only and
# not notarized. It creates no GitHub Release and pushes no tag.
#
# It also signs the auto-update files (ADR 0013) with the key in
# MYGO_UPDATER_PRIVATE_KEY, or else in the file `go tool mygo keygen` writes.
set -euo pipefail

if [ "$(uname -s)" != "Darwin" ]; then
  echo "build-macos.sh: the .dmg needs macOS (hdiutil); run it on a Mac" >&2
  exit 1
fi
cd "$(git rev-parse --show-toplevel)"
echo "Building $(git rev-parse --short HEAD)"

key_file="$HOME/Library/Application Support/mygo/update-keys/mygo-update.key"
if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  if [ ! -f "$key_file" ]; then
    echo "build-macos.sh: no update signing key: set MYGO_UPDATER_PRIVATE_KEY or put it in $key_file (ADR 0013)" >&2
    exit 1
  fi
  MYGO_UPDATER_PRIVATE_KEY=$(cat "$key_file")
fi
export MYGO_UPDATER_PRIVATE_KEY

licenses=resources/third-party-licenses
rm -rf "$licenses" build/darwin-arm64 dist/macos-arm64
trap 'rm -rf "$licenses"' EXIT
mkdir -p "$licenses"
cp "$(go env GOROOT)/LICENSE" "$licenses/go-stdlib-LICENSE"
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
done < <(GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go list -tags=mygo_nowebview -deps \
  -f '{{if .Module}}{{.Module.Path}}|{{.Module.Dir}}{{end}}' ./cmd/minego \
  | grep -v '^github.com/SamuelChung2010/MineGo|' | sort -u)
if [ "$count" -lt 4 ]; then
  echo "Expected at least 4 linked third-party Go modules for darwin/arm64, found $count" >&2
  exit 1
fi
echo "Collected Go stdlib LICENSE and $count third-party module licence(s)"

CGO_ENABLED=0 GOFLAGS=-tags=mygo_nowebview go tool mygo build -platform darwin/arm64

# mygo build writes the update files only with "updates" in mygo.json.
if [ ! -f build/darwin-arm64/update-darwin-arm64.json ]; then
  echo 'build-macos.sh: no update files were built: mygo.json needs "updates" (ADR 0013)' >&2
  exit 1
fi

mkdir -p dist/macos-arm64
cp build/darwin-arm64/*.dmg build/darwin-arm64/*-darwin-arm64.tar.gz \
  build/darwin-arm64/update-darwin-arm64.json LICENSE THIRD_PARTY_NOTICES.md dist/macos-arm64/
find build/darwin-arm64 -maxdepth 1 -name '*.delta' -exec cp {} dist/macos-arm64/ \;
(
  cd dist/macos-arm64
  sums=$(shasum -a 256 ./* | sed 's|  \./|  |')
  echo "$sums" > SHA256SUMS-macos.txt
  shasum -a 256 -c SHA256SUMS-macos.txt
)
echo "Artifacts in dist/macos-arm64:"
ls -l dist/macos-arm64
