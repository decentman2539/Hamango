#!/bin/sh
set -eu

: "${MG_RELEASE_USER:?}" "${MG_RELEASE_TOKEN:?}" "${MG_RELEASE_REPOSITORY:?}" "${MG_RELEASE_GIT_URL:?}"
: "${CI_COMMIT_SHA:?}" "${CI_PIPELINE_NUMBER:?}"
test "$(git rev-parse HEAD)" = "$CI_COMMIT_SHA"

umask 077
export DOCKER_CONFIG
DOCKER_CONFIG=$(mktemp -d)
trap 'rm -rf "$DOCKER_CONFIG"' EXIT
printf '%s' "$MG_RELEASE_TOKEN" |
  docker login "${MG_RELEASE_REPOSITORY%%/*}" --username "$MG_RELEASE_USER" --password-stdin

version="$(cat VERSION)-dev.$CI_PIPELINE_NUMBER+g$(git rev-parse --short=12 HEAD)"
image="$MG_RELEASE_REPOSITORY:sha-$CI_COMMIT_SHA"
test -s web/dist/index.html
docker build --target checked-frontend --build-arg "VERSION=$version" --build-arg "REVISION=$CI_COMMIT_SHA" \
  --build-arg 'GOPROXY=https://goproxy.cn|https://proxy.golang.org' --tag "$image" .
docker push "$image"

# Send credentials only to the configured local Gitea endpoint.
export GIT_TERMINAL_PROMPT=0 GIT_CONFIG_COUNT=2
export GIT_CONFIG_KEY_0=credential.helper GIT_CONFIG_VALUE_0=
export GIT_CONFIG_KEY_1="credential.$MG_RELEASE_GIT_URL.helper"
export GIT_CONFIG_VALUE_1='!f() { if [ "$1" = get ]; then printf "username=%s\npassword=%s\n" "$MG_RELEASE_USER" "$MG_RELEASE_TOKEN"; fi; }; f'
sh scripts/promote-dev.sh "$MG_RELEASE_REPOSITORY" "$CI_COMMIT_SHA" /release-lock/dev.lock
