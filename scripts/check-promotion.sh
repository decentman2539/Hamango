#!/bin/sh
set -eu
promote=$(cd "$(dirname "$0")" && pwd)/promote-dev.sh
sandbox=$(mktemp -d)
trap 'rm -rf "$sandbox"' EXIT
cd "$sandbox"
git init -q -b main
git -c user.name=Test -c user.email=test@example.test commit -qm old --allow-empty
old=$(git rev-parse HEAD)
git -c user.name=Test -c user.email=test@example.test commit -qm current --allow-empty
current=$(git rev-parse HEAD)
git remote add origin .
mkdir bin
cat > bin/docker <<'DOCKER'
#!/bin/sh
printf '%s\n' "$*" >> "$DOCKER_CALLS"
DOCKER
chmod +x bin/docker
export PATH="$sandbox/bin:$PATH" DOCKER_CALLS="$sandbox/calls"
ref=127.0.0.1:3000/example/mangagopher
sh "$promote" "$ref" "$old" "$sandbox/lock"
test ! -e "$DOCKER_CALLS"
sh "$promote" "$ref" "$current" "$sandbox/lock"
printf 'tag %s:sha-%s %s:dev\npush %s:dev\n' "$ref" "$current" "$ref" "$ref" > expected
cmp expected "$DOCKER_CALLS"
rm "$DOCKER_CALLS"
git remote set-url origin "$sandbox/missing"
if sh "$promote" "$ref" "$current" "$sandbox/lock"; then
  echo 'Expected an unreadable main ref to fail' >&2
  exit 1
fi
test ! -e "$DOCKER_CALLS"
