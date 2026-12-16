#!/bin/sh
set -eu

# The two trixie jobs share the lists and archives for their pipeline event.
# Keep the lock through installation and removal of obsolete package versions.
exec 9>/var/cache/apt/archives/ci.lock
flock -x 9
rm -f /etc/apt/apt.conf.d/docker-clean

# APT keys its lists by host. Use the source of the last successful refresh
# for offline installs. Change only the URI in this disposable CI container.
sources=/etc/apt/sources.list.d/debian.sources
mirror=https://mirrors.ustc.edu.cn
if [ -s /var/lib/apt/lists/mirrors.ustc.edu.cn_debian_dists_trixie_InRelease ]; then
    sed -i "s|^URIs: http://deb.debian.org/|URIs: $mirror/|" "$sources"
fi

refresh_indexes() {
    apt-get update -o APT::Update::Error-Mode=any -o Acquire::Retries=1 -o Acquire::http::Timeout=10
}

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
    if ! refresh_indexes; then
        if grep -q "^URIs: $mirror/" "$sources"; then
            echo "APT refresh failed, retrying with deb.debian.org" >&2
            sed -i "s|^URIs: $mirror/|URIs: http://deb.debian.org/|" "$sources"
        else
            echo "APT refresh failed, retrying with $mirror" >&2
            sed -i "s|^URIs: http://deb.debian.org/|URIs: $mirror/|" "$sources"
        fi
        refresh_indexes
    fi
    apt-get install -y --no-install-recommends -o Acquire::Retries=2 "$@"
fi
apt-get autoclean
