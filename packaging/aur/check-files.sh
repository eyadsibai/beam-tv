#!/usr/bin/env bash
# The AUR and release jobs smoke-test the actual staged package, before publishing.
set -euo pipefail
pkgdir=$1
lib="$pkgdir/usr/lib/beam-tv/bin"
[[ -x $lib/beam && ! -L $lib/beam ]]
for t in beam beam-core cast dlna tv-screen; do
  [[ $(readlink "$pkgdir/usr/bin/$t") == "/usr/lib/beam-tv/bin/$t" ]]
  if [[ $t != beam ]]; then
    [[ $(readlink "$lib/$t") == beam ]]
  fi
done
[[ ! -e "$pkgdir/usr/lib/beam-tv/share/beam" ]]

home=$(mktemp -d)
trap 'rm -rf -- "$home"' EXIT
export HOME=$home XDG_CONFIG_HOME=$home/config XDG_STATE_HOME=$home/state
export XDG_DATA_HOME=$home/share XDG_CACHE_HOME=$home/cache XDG_RUNTIME_DIR=$home/run
export BEAM_NO_DISCOVERY=1
mkdir -m700 "$XDG_RUNTIME_DIR"
"$lib/beam" --help >"$home/beam-help"
grep -q 'beam setup' "$home/beam-help"
"$lib/beam-core" beam --help >"$home/compat-help"
cmp "$home/beam-help" "$home/compat-help"
for t in cast dlna tv-screen; do
  "$lib/$t" --help >"$home/tool-help"
  test -s "$home/tool-help"
  "$lib/beam-core" "$t" --help >"$home/compat-help"
  cmp "$home/tool-help" "$home/compat-help"
done
if "$lib/beam-core" --api >"$home/api-out" 2>"$home/api-err"; then
  echo 'the removed --api probe still succeeds' >&2
  exit 1
fi
"$lib/beam" --complete tvs
"$lib/beam" --complete speakers
