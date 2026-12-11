#!/usr/bin/env bash
set -euo pipefail

: "${VERSION:?VERSION is required}"
: "${MOUNT_POINT:?MOUNT_POINT is required}"

mkdir -p "$MOUNT_POINT"
hdiutil attach \
  "dist/studio-darwin-arm64/inferyard-studio-v${VERSION}-darwin-arm64.dmg" \
  -readonly -nobrowse -mountpoint "$MOUNT_POINT"
test -L "$MOUNT_POINT/Applications"
test "$(readlink "$MOUNT_POINT/Applications")" = "/Applications"
test -f "$MOUNT_POINT/InferYard Studio.app/Contents/Resources/AppIcon.icns"
test -f "$MOUNT_POINT/InferYard Studio.app/Contents/Resources/LICENSE"
mise exec -- python ../tools/release_ci.py verify-dmg-entries
binary="$MOUNT_POINT/InferYard Studio.app/Contents/MacOS/inferyard-studio"
"$binary" --help > /dev/null
set +e
"$binary" --debug-ui > /dev/null 2>&1
status=$?
set -e
if [ "$status" -ne 2 ]; then
  echo "Expected DMG --debug-ui exit 2, got $status"
  exit 1
fi
