#!/bin/sh
set -eu

# Serialize promotions and ignore builds older than the installed pipeline.
exec 9>/promotion/latest.lock
flock -x 9
repo=mangagopher
current=$(docker image ls --format '{{.Tag}}' "$repo" | grep -x latest || true)
if [ -n "$current" ]; then
  previous=$(docker image inspect -f '{{index .Config.Labels "io.mangagopher.pipeline"}}' "$repo:latest")
  case "$previous" in ''|*[!0-9]*) previous=0 ;; esac
  if [ "$previous" -gt "$CI_PIPELINE_NUMBER" ]; then exit 0; fi
fi
docker tag "$repo:sha-$CI_COMMIT_SHA" "$repo:latest"
