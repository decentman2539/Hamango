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
go build -ldflags "-X main.version=$version -X main.revision=$revision" -o .local/mangagopher ./cmd/mangagopher
