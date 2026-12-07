#!/bin/sh
set -eu
build_time=$(date -u +%Y-%m-%dT%H:%M:%SZ)
git_commit=$(git rev-parse HEAD 2>/dev/null || true)
ldflags="-X inferyard/studio/internal/core.BuildTime=$build_time"
if [ -n "$git_commit" ]; then
  ldflags="$ldflags -X inferyard/studio/internal/core.GitCommit=$git_commit"
fi
for target in darwin/arm64 windows/amd64 linux/amd64; do
  os=${target%/*}
  arch=${target#*/}
  output="build/$os-$arch/inferyard-studio"
  if [ "$os" = windows ]; then output="$output.exe"; fi
  mkdir -p "build/$os-$arch"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -tags release -ldflags "$ldflags" -o "$output" .
  printf '%s: go build exit=0\n' "$target"
done
mise exec -- python scripts/package.py
