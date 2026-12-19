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
set -- go build
if command -v pkg-config >/dev/null && pkg-config --atleast-version=1.2 libavif &&
  pkg-config --exists libwebp libjpeg &&
  printf '#include <stddef.h>\n#include <stdio.h>\n#include <jpeglib.h>\nint color = JCS_EXT_RGBA;\n' |
    "$(go env CC)" $(pkg-config --cflags libjpeg) -x c -fsyntax-only - >/dev/null 2>&1; then
  if [ "$(go env GOOS)" = linux ]; then
    set -- sh scripts/native-go.sh build
  elif pkg-config --exists libpng zlib; then
    set -- go build -tags nativeimages
  fi
fi
"$@" -ldflags "-X main.version=$version -X main.revision=$revision" -o .local/hamango ./cmd/hamango
