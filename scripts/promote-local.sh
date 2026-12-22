#!/bin/sh
set -eu

# Serialize promotions and ignore builds older than the installed pipeline.
exec 9>/promotion/latest.lock
flock -x 9
repo=hamango
current=$(docker image ls --format '{{.Tag}}' "$repo" | grep -x latest || true)
if [ -n "$current" ]; then
  previous=$(docker image inspect -f '{{index .Config.Labels "io.hamango.pipeline"}}' "$repo:latest")
  case "$previous" in ''|*[!0-9]*) previous=0 ;; esac
  if [ "$previous" -gt "$CI_PIPELINE_NUMBER" ]; then exit 0; fi
fi
docker tag "$repo:sha-$CI_COMMIT_SHA" "$repo:latest"
expected=$(docker image inspect --format '{{.Id}}' "$repo:latest")
# Keep the promotion lock until Watchtower installs and starts this version.
for attempt in $(seq 1 48); do
  state=$(docker inspect --format '{{.Image}} {{.State.Health.Status}}' Hamango 2>/dev/null || true)
  if [ "$state" = "$expected healthy" ]; then
    version=$(docker exec Hamango curl -fsS http://localhost:8080/version)
    if echo "$version" | grep -Fq "\"revision\":\"$CI_COMMIT_SHA\"" &&
       echo "$version" | grep -Fq "\"version\":\"$(cat VERSION)\""; then
      echo "Hamango healthy at $CI_COMMIT_SHA"
      exit 0
    fi
  fi
  sleep 5
done
echo "Timed out waiting for Hamango at $CI_COMMIT_SHA" >&2
exit 1
