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
# A mirror can stall: once it took 9.5 min and the job's own limit cancelled the tests (#671).
# So each try that reaches the network has a limit of its own, and the next may get another mirror.
try_seconds=${APT_TRY_SECONDS:-150}

as_root() { if ((EUID == 0)); then "$@"; else sudo "$@"; fi; }

# any source it can't read is an error: plain `apt-get update` passes over some
apt=(env DEBIAN_FRONTEND=noninteractive apt-get -qq -o APT::Update::Error-Mode=any -o DPkg::Lock::Timeout=60)

apt_get() { as_root "${apt[@]}" "$@"; }

apt_try() { # apt_get, given up after try_seconds: for what reaches the network
  local status=0
  as_root timeout --kill-after=10 "$try_seconds" "${apt[@]}" "$@" || status=$?
  if ((status == 124 || status == 137)); then echo "timed out after $try_seconds s: apt-get $*" >&2; fi
  return "$status"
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

again apt_try update || { echo "::error::apt-get update failed"; exit 1; }
((${#packages[@]})) || exit 0

# The download is what can stall, so it's the part tried again; installing what was downloaded
# isn't cut short, since stopping dpkg halfway would leave packages half set up.
again apt_try install -y --download-only "${options[@]}" "${packages[@]}" || true
apt_get install -y "${options[@]}" "${packages[@]}" || true   # what's missing is said below
missing=()
for package in "${packages[@]}"; do
  state=$(dpkg-query -W -f '${db:Status-Status}' "$package" 2>/dev/null) || state=
  [[ $state == installed ]] || missing+=("$package")
done
if ((${#missing[@]})); then
  echo "::error::not installed: ${missing[*]}"
  exit 1
fi
