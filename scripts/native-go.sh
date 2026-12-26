#!/bin/sh
# Build the private PNG and Deflate libraries once per toolchain and source
# revision. Only this Go invocation sees their headers and static archives.
set -eu
cd "$(dirname "$0")/.."
src=$PWD/internal/archive/png
cc=$(go env CC)
cache=$(go env GOCACHE)/hamango-png
key=$({
    sha256sum scripts/native-go.sh internal/archive/png/* internal/archive/deflate/*
    "$cc" -dumpmachine
    "$cc" --version
} | sha256sum | cut -d' ' -f1)
lib=$cache/$key

unpack() {
    name=$1
    url=$2
    digest=$3
    archive=$cache/$digest.tar.gz
    if [ ! -f "$archive" ] || ! printf '%s  %s\n' "$digest" "$archive" | sha256sum --check --status; then
        curl -fsSL --retry 3 --connect-timeout 15 --max-time 120 "$url" -o "$work/download"
        printf '%s  %s\n' "$digest" "$work/download" | sha256sum --check
        mv "$work/download" "$archive"
    fi
    mkdir "$work/$name"
    tar xzf "$archive" --strip-components=1 -C "$work/$name"
}

if [ ! -d "$lib" ]; then
    mkdir -p "$cache"
    work=$(mktemp -d "$cache/build.XXXXXXXX")
    trap 'rm -rf "$work"' EXIT
    unpack zlib https://codeload.github.com/zlib-ng/zlib-ng/tar.gz/refs/tags/2.3.3 \
        f9c65aa9c852eb8255b636fd9f07ce1c406f061ec19a2e7d508b318ca0c907d1
    patch -s --batch --fuzz=0 -p1 -d "$work/zlib" < internal/archive/deflate/literals.patch
    unpack png https://codeload.github.com/pnggroup/libpng/tar.gz/refs/tags/v1.6.59 \
        2540302a1844ad2b2b501977abecfa850f265f97b78f065a712ab4074a89f5b5
    jobs=$(nproc)
    if [ "$jobs" -gt 8 ]; then jobs=8; fi
    (
        cd "$work/zlib"
        CC="$cc" CFLAGS=-fPIC ./configure --static --zlib-compat >configure.out || { cat configure.out >&2; exit 1; }
        make -s -j"$jobs" libz.a
    )
    cp "$src/"*.c "$work/png/"
    make -s -j"$jobs" -C "$work/png" -f "$src/Makefile" CC="$cc" check
    mkdir "$work/out"
    (cd "$work/zlib" && cp libz.a zconf.h zlib.h zlib_name_mangling.h ../out/)
    (cd "$work/png" && cp libpng.a png.h pngconf.h pnglibconf.h ../out/)
    mv -T "$work/out" "$lib" 2>/dev/null || test -d "$lib"
    rm -rf "$work"
    trap - EXIT
fi

if [ "$1" = prepare ]; then exit 0; fi
export CGO_CPPFLAGS="-I$lib ${CGO_CPPFLAGS:-}"
export CGO_LDFLAGS="-L$lib -Wl,--exclude-libs,libpng.a:libz.a ${CGO_LDFLAGS:-}"
command=$1
shift
exec go "$command" -tags nativeimages "$@"
