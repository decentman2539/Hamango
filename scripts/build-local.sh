#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
revision=$(git rev-parse HEAD)
short=$(git rev-parse --short=12 HEAD)
version="$(cat VERSION)-dev.local+g$short"
changes=$(git status --porcelain)
if [ -n "$changes" ]; then
  version="$version.dirty"
fi
mkdir -p .local
tags=
if command -v pkg-config >/dev/null && pkg-config --atleast-version=1.2 libavif && pkg-config --exists libwebp; then
  tags=nativeimages
fi
go build -tags "$tags" -ldflags "-X main.version=$version -X main.revision=$revision" -o .local/mangagopher ./cmd/mangagopher
