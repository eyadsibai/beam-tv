#!/usr/bin/env bash
# The Linux media package cache is only an accelerator. apt-install.sh checks
# every restored archive against the freshly authenticated package plan.
set -euo pipefail
export LC_ALL=C
sources=${APT_CONFIG_ROOT:-/etc/apt}
os_release=${APT_OS_RELEASE:-/etc/os-release}
arch=$(dpkg --print-architecture)
[[ $arch =~ ^[a-z0-9]+$ ]]
# Runner mirror lists and ancillary repositories vary across otherwise
# compatible runners. Use the stable distro ID and release for a second
# restore prefix, in addition to the exact configured source inventory.
distro_hash=$(grep -E '^(ID|VERSION_ID)=' "$os_release" | sort | sha256sum)
source_hash=$({
  sha256sum -- "$os_release"
  for file in "$sources/sources.list" "$sources/apt-mirrors.txt" "$sources/sources.list.d/"*.list "$sources/sources.list.d/"*.sources; do
    if [[ -f $file ]]; then sha256sum -- "$file"; fi
  done
} | sha256sum)
versions=$({
  # The runner's package candidates and installed versions can change between
  # image updates. Give each provisioning job its own complete archive set.
  printf 'job=%s\n' "${GITHUB_JOB:-local}"
  apt-cache policy ffmpeg yt-dlp
  dpkg-query -W -f '${Package}\t${Architecture}\t${Version}\n' | sort
} | sha256sum)
compatible="beam-ci-media-apt-v2-$arch-${distro_hash%% *}-"
prefix="$compatible${source_hash%% *}-"
# Cache entries are immutable. A daily bucket lets fresh repository metadata
# repopulate the cache even before the runner image's inventory changes.
day=$(date -u +%F)
path="$RUNNER_TEMP/beam-apt-media-archives"
mkdir -p -- "$path"
printf 'path=%s\ncompatible=%s\nprefix=%s\nkey=%s%s\n' "$path" "$compatible" "$prefix" "$prefix" "$day-${versions%% *}" >> "$GITHUB_OUTPUT"
