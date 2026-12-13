#!/bin/sh
set -eu

# The two trixie jobs share the lists and archives for their pipeline event.
# Keep the lock through installation and removal of obsolete package versions.
exec 9>/var/cache/apt/archives/ci.lock
flock -x 9
rm -f /etc/apt/apt.conf.d/docker-clean
apt-get update -o APT::Update::Error-Mode=any -o Acquire::Retries=2
apt-get install -y --no-install-recommends -o Acquire::Retries=2 "$@"
apt-get autoclean
