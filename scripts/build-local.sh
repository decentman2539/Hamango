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
if command -v pkg-config >/dev/null && pkg-config --atleast-version=1.2 libavif &&
  pkg-config --exists libwebp libjpeg libpng zlib &&
  printf '#include <stddef.h>\n#include <stdio.h>\n#include <jpeglib.h>\nint color = JCS_EXT_RGBA;\n' |
    "$(go env CC)" $(pkg-config --cflags libjpeg) -x c -fsyntax-only - >/dev/null 2>&1; then
  tags=nativeimages
fi
go build -tags "$tags" -ldflags "-X main.version=$version -X main.revision=$revision" -o .local/mangagopher ./cmd/mangagopher
