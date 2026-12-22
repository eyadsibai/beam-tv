#!/usr/bin/env bash
# apt-install.sh [--no-install-recommends] [PACKAGE...] installs Ubuntu packages on a CI runner,
# or fails with the names of those that aren't there. With no package it only updates apt's lists.
#
# GitHub's runners have other sources of packages than Ubuntu's (Microsoft's, ...). We need none
# of them, and when one is down apt-get update fails, so they're turned off first.
#
# Give it a line of its own in a workflow: in a && b, bash -e doesn't stop when a fails.
set -euo pipefail

sources=${APT_SOURCES_DIR:-/etc/apt/sources.list.d}   # /etc/apt/sources.list is always left alone
read -ra pauses <<<"${APT_PAUSES-5 15 30}"
try_seconds=${APT_TRY_SECONDS:-150}
acquire_seconds=${APT_ACQUIRE_SECONDS:-360}           # shared by list updates, downloads and pauses
configure_seconds=${APT_CONFIGURE_SECONDS:-180}        # offline configuration, on a disposable runner
for seconds in "$try_seconds" "$acquire_seconds" "$configure_seconds"; do
  [[ $seconds =~ ^[1-9][0-9]*$ ]] || { echo "invalid apt time budget" >&2; exit 2; }
done
for pause in "${pauses[@]}"; do
  [[ $pause =~ ^(0|[1-9][0-9]*)$ ]] || { echo "invalid apt retry pause" >&2; exit 2; }
done
deadline=$((SECONDS + acquire_seconds))

as_root() { if ((EUID == 0)); then "$@"; else sudo "$@"; fi; }

# Any source it can't read is an error: plain apt-get update passes over some.
apt=(env DEBIAN_FRONTEND=noninteractive LC_ALL=C apt-get -qq -o APT::Update::Error-Mode=any -o DPkg::Lock::Timeout=60)

apt_timed() {
  local limit=$1 status=0
  shift
  as_root timeout --kill-after=10 "$limit" "${apt[@]}" "$@" || status=$?
  if ((status == 124 || status == 137)); then echo "timed out after $limit s: apt-get $*" >&2; fi
  return "$status"
}

apt_try() {
  local left=$((deadline - SECONDS))
  if ((left <= 0)); then echo "apt acquisition time budget exhausted" >&2; return 1; fi
  ((left > try_seconds)) && left=$try_seconds
  apt_timed "$left" "$@"
}

again() {
  local pause left
  for pause in "${pauses[@]}"; do
    "$@" && return 0
    left=$((deadline - SECONDS))
    if ((left <= 0)); then return 1; fi
    ((pause > left)) && pause=$left
    echo "failed: $*; trying again in $pause s" >&2
    sleep "$pause"
  done
  "$@"
}

ubuntus() { # is this file of sources Ubuntu's own, by its address (or the runner's list of its mirrors)?
  grep -Eq '^[^#]*(//([a-z0-9.-]+\.)?ubuntu\.com([:/ ]|$)|/apt-mirrors\.txt)' "$1"
}

options=() packages=()
for arg; do
  case $arg in -*) options+=("$arg") ;; *) packages+=("$arg") ;; esac
done

for file in "$sources"/*.list "$sources"/*.sources; do
  [[ -f $file ]] || continue
  if ! ubuntus "$file"; then
    echo "not using ${file##*/}"
    as_root mv -- "$file" "$file.disabled"
  fi
done

again apt_try update || { echo "::error::apt-get update failed"; exit 1; }
((${#packages[@]})) || exit 0

check_missing() {
  local missing=() package state
  for package in "${packages[@]}"; do
    state=$(dpkg-query -W -f '${db:Status-Status}' "$package" 2>/dev/null) || state=
    [[ $state == installed ]] || missing+=("$package")
  done
  if ((${#missing[@]})); then
    echo "::error::not installed: ${missing[*]}"
    return 1
  fi
}

install_failed() {
  check_missing || true
  echo "::error::apt-get $1 failed for: ${packages[*]}"
  exit 1
}

# The Actions cache contains only completed debs. APT may accept a cached file
# merely because its size matches, so don't put restored files straight into an
# apt archive directory. Obtain the expected filename and SHA256 from the
# fresh authenticated package indexes, with an empty archive directory first.
cache=${APT_ARCHIVE_CACHE:-}
archive_dir=
publish_temp=
declare -A expected_hash=() expected_size=()
cleanup() {
  if [[ -n $publish_temp ]]; then rm -f -- "$publish_temp"; fi
  if [[ -n $archive_dir ]]; then as_root rm -rf -- "$archive_dir"; fi
}

verified() {
  local path=$1 name=$2 sum
  [[ -f $path && ! -L $path ]] || return 1
  [[ $(stat -c '%s' -- "$path") == "${expected_size[$name]}" ]] || return 1
  sum=$(sha256sum -- "$path") || return 1
  [[ ${sum%% *} == "${expected_hash[$name]}" ]]
}

if [[ -n $cache ]]; then
  mkdir -p -- "$cache"
  archive_dir=$(as_root mktemp -d "${APT_ARCHIVES_ROOT:-/var/cache/apt}/beam-apt.XXXXXX")
  trap cleanup EXIT
  as_root chmod 0755 -- "$archive_dir"
  apt+=(-o "Dir::Cache::archives=$archive_dir")
  if ! plan=$(apt_try -o Acquire::ForceHash=sha256 install -y --print-uris --download-only "${options[@]}" "${packages[@]}"); then
    install_failed "package planning"
  fi
  while read -r uri name size hash rest; do
    # Other apt diagnostic lines are not package entries. Fail closed for a
    # missing SHA256 by downloading that package normally instead of restoring it.
    if [[ $uri == \'*\' && $name =~ ^[a-zA-Z0-9][a-zA-Z0-9.+~%_-]*\.deb$ && $size =~ ^[0-9]+$ && $hash =~ ^SHA256:[a-f0-9]{64}$ && -z $rest ]]; then
      expected_hash[$name]=${hash#SHA256:}
      expected_size[$name]=$size
      if verified "$cache/restored/$name" "$name"; then
        # Verify even the root-owned copy, in case a restored file changed
        # during the copy. It is never installed by dpkg directly.
        as_root cp --no-dereference -- "$cache/restored/$name" "$archive_dir/$name"
        if [[ ! -L $archive_dir/$name ]]; then as_root chmod 0644 -- "$archive_dir/$name"; fi
        if verified "$archive_dir/$name" "$name"; then
          echo "using verified cached $name"
        else
          as_root rm -f -- "$archive_dir/$name"
        fi
      fi
    fi
  done <<<"$plan"
  echo "APT archive plan has ${#expected_hash[@]} SHA256 entries"
fi

# Completed and partial downloads stay in apt's archive directory across tries.
# Never fall back to a networked install if acquisition exhausted its budget.
again apt_try install -y --download-only "${options[@]}" "${packages[@]}" || install_failed "download"

if [[ -n $cache ]]; then
  for name in "${!expected_hash[@]}"; do
    if ! verified "$archive_dir/$name" "$name"; then install_failed "archive verification"; fi
    # Publish only verified, complete files (atomic replacement in the runner's
    # cache). No partial files, locks, apt indexes or installed binaries survive.
    publish_temp=$(mktemp "$cache/.archive.XXXXXX")
    cp -- "$archive_dir/$name" "$publish_temp"
    mv -fT -- "$publish_temp" "$cache/$name"
    publish_temp=
  done
fi

# Configuration uses only already available archives. Bound even this phase
# on a disposable CI runner; if it stalls the step fails and no tests run.
apt_timed "$configure_seconds" install -y --no-download "${options[@]}" "${packages[@]}" || install_failed "offline configuration"
check_missing
