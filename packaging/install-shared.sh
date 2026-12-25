#!/usr/bin/env bash
# Installs a package's part of shared-files, run from the top of Beam's source:
#   install-shared.sh <prefix> <package>...
# With tools that a Mac has too, whose own install has no -D.
set -euo pipefail
die() { echo "install-shared.sh: $*" >&2; exit 1; }
[[ $# -ge 2 ]] || die "usage: install-shared.sh <prefix> <package>..."
prefix=$1
shift
for package in "$@"; do
  case $package in
    aur | nix | nix-linux) ;;
    *) die "not a package: $package" ;;
  esac
done
umask 022

put() { # FROM TO
  local mode=644
  [[ -f $1 ]] || die "no file $1"
  [[ ! -x $1 ]] || mode=755
  mkdir -p "$prefix/${2%/*}"
  install -m "$mode" "$1" "$prefix/$2"
}

while read -r packages kind from to; do
  [[ -n $packages && $packages != "#"* ]] || continue
  for package in "$@"; do
    [[ ,$packages, == *",$package,"* ]] || continue
    case $kind in
      file) put "$from" "$to" ;;
      tree)
        [[ -d $from ]] || die "no folder $from"
        files=$(cd "$from" && find . -type f)
        [[ -n $files ]] || die "no files in $from"
        while IFS= read -r file; do put "$from/${file#./}" "$to/${file#./}"; done <<<"$files"
        ;;
      link)
        mkdir -p "$prefix/${to%/*}"
        ln -s "$from" "$prefix/$to"
        ;;
      *) die "shared-files has a kind that isn't one: $kind" ;;
    esac
  done
done <packaging/shared-files
