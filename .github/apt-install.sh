#!/usr/bin/env bash
# apt-install.sh [--no-install-recommends] [PACKAGE...] installs Ubuntu packages on a CI runner,
# or fails with the names of those that aren't there. With no package it only updates apt's lists.
#
# GitHub's runners have other sources of packages than Ubuntu's (Microsoft's, ...). We need none
# of them, and when one is down `apt-get update` fails, so they're turned off first.
#
# Give it a line of its own in a workflow: in `a && b`, bash -e doesn't stop when a fails.
set -euo pipefail

sources=${APT_SOURCES_DIR:-/etc/apt/sources.list.d}   # /etc/apt/sources.list is always left alone
read -ra pauses <<<"${APT_PAUSES-5 15 30}"            # seconds before each new try

as_root() { if ((EUID == 0)); then "$@"; else sudo "$@"; fi; }

apt_get() { # any source it can't read is an error: plain `apt-get update` passes over some
  as_root env DEBIAN_FRONTEND=noninteractive apt-get -qq -o APT::Update::Error-Mode=any \
    -o DPkg::Lock::Timeout=60 "$@"
}

again() { # again COMMAND...: until it works, a few times
  local pause
  for pause in "${pauses[@]}"; do
    "$@" && return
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
    as_root mv -- "$file" "$file.disabled"   # a name apt ignores
  fi
done

again apt_get update || { echo "::error::apt-get update failed"; exit 1; }
((${#packages[@]})) || exit 0

again apt_get install -y "${options[@]}" "${packages[@]}" || true   # what's missing is said below
missing=()
for package in "${packages[@]}"; do
  state=$(dpkg-query -W -f '${db:Status-Status}' "$package" 2>/dev/null) || state=
  [[ $state == installed ]] || missing+=("$package")
done
if ((${#missing[@]})); then
  echo "::error::not installed: ${missing[*]}"
  exit 1
fi
