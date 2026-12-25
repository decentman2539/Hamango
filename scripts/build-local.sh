#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
revision=$(git rev-parse HEAD)
mkdir -p .local
set -- go build
if command -v pkg-config >/dev/null && pkg-config --atleast-version=1.2 libavif &&
  pkg-config --exists libwebp libjpeg lcms2 &&
  printf '#include <stddef.h>\n#include <stdio.h>\n#include <jpeglib.h>\nint color = JCS_EXT_RGBA;\n' |
    "$(go env CC)" $(pkg-config --cflags libjpeg) -x c -fsyntax-only - >/dev/null 2>&1; then
  if [ "$(go env GOOS)" = linux ]; then
    set -- sh scripts/native-go.sh build
  elif pkg-config --exists libpng zlib; then
    set -- go build -tags nativeimages
  fi
fi
"$@" -ldflags "-X main.revision=$revision" -o .local/hamango ./cmd/hamango
