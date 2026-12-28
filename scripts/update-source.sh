#!/bin/sh
# Started by the managed hamango.service only. The service uses absolute
# database and library paths outside the immutable release directories.
set -eu
umask 077
root=${HAMANGO_UPDATE_ROOT:?}
version=${1:?}
case "$root" in /*) ;; *) exit 10 ;; esac
cd -P .
previous=$PWD
test -L "$root/current" && test "$previous" -ef "$root/current" || exit 10
test "$(systemctl --user show hamango.service --property=MainPID --value)" = "$PPID" || exit 10
test "$(systemctl --user show hamango.service --property=Restart --value)" = always || exit 10

stage=$(mktemp -d "$root/.build.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
export GIT_TERMINAL_PROMPT=0
git init -q "$stage/src"
cd "$stage/src"
git fetch -q --no-tags --depth=1 https://github.com/decentman2539/Hamango.git "refs/tags/v$version" || exit 11
git checkout -q --detach FETCH_HEAD || exit 11
test "$(cat VERSION)" = "$version" || exit 12
npm --prefix web ci --no-audit --no-fund || exit 13
npm --prefix web run build || exit 13
sh scripts/build-local.sh || exit 14
test -x .local/hamango && test -s web/dist/index.html && test -f scripts/update-source.sh || exit 14

# Keep the matching updater for the next release, but no build dependencies.
release=$(mktemp -d "$root/release-$version.XXXXXXXX")
mkdir "$release/.local" "$release/web" "$release/scripts"
mv .local/hamango "$release/.local/"
mv web/dist "$release/web/"
cp scripts/update-source.sh "$release/scripts/"
cd "$root"
test "$previous" -ef current || exit 15
ln -s "$release" "$stage/next"
mv -Tf "$stage/next" current
# Return to the running server before it shuts down. A restart from this
# script would also terminate the script and prevent cleanup of the stage.
