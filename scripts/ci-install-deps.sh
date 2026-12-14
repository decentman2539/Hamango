#!/bin/sh
set -eu

# The two trixie jobs share the lists and archives for their pipeline event.
# Keep the lock through installation and removal of obsolete package versions.
exec 9>/var/cache/apt/archives/ci.lock
flock -x 9
rm -f /etc/apt/apt.conf.d/docker-clean

# InRelease mtime comes from the mirror. Its local change time reflects
# when APT last checked the index, including a successful HTTP 304.
recent_indexes() {
    cutoff=$(($(date +%s) - 21600))
    for index in /var/lib/apt/lists/*_InRelease; do
        [ -s "$index" ] && [ "$(stat -c %Z "$index")" -ge "$cutoff" ] || return 1
    done
}

if recent_indexes && apt-get install --no-download -y --no-install-recommends "$@"; then
    echo "APT installed dependencies from the local cache"
else
    apt-get update -o APT::Update::Error-Mode=any -o Acquire::Retries=2
    apt-get install -y --no-install-recommends -o Acquire::Retries=2 "$@"
fi
apt-get autoclean
