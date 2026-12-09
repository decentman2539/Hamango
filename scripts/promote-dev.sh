#!/bin/sh
set -eu

if [ "$#" -ne 3 ]; then
  echo 'Usage: promote-dev.sh IMAGE_REPOSITORY FULL_GIT_SHA SHARED_LOCK_FILE' >&2
  exit 2
fi
repository=$1
revision=$2
lock_file=$3

# Every publisher on the deployment host must use the same lock file.
exec 9>"$lock_file"
flock -x 9
main_ref=$(git ls-remote --exit-code "${MG_RELEASE_GIT_URL:-origin}" refs/heads/main)
main_revision=$(printf '%s\n' "$main_ref" | cut -f 1)
if [ "$main_revision" != "$revision" ]; then
  printf 'Skipping dev promotion for %s because main is at %s\n' "$revision" "$main_revision"
  exit 0
fi

docker tag "$repository:sha-$revision" "$repository:dev"
docker push "$repository:dev"
