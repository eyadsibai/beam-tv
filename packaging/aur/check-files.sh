#!/usr/bin/env bash
# The AUR and release jobs smoke-test the actual staged package, before publishing.
set -euo pipefail
pkgdir=$1
lib="$pkgdir/usr/lib/beam-tv/bin"
[[ -x $lib/rimokon && ! -L $lib/rimokon ]]
for t in rimokon beam cast dlna tv-screen; do
  [[ $(readlink "$pkgdir/usr/bin/$t") == "/usr/lib/beam-tv/bin/$t" ]]
  if [[ $t != rimokon ]]; then
    [[ $(readlink "$lib/$t") == rimokon ]]
  fi
done
[[ ! -e "$pkgdir/usr/bin/beam-core" && ! -L "$pkgdir/usr/bin/beam-core" ]]
[[ ! -e "$lib/beam-core" && ! -L "$lib/beam-core" ]]
[[ ! -e "$pkgdir/usr/lib/beam-tv/share/beam" ]]
examples="$pkgdir/usr/share/beam-tv/examples"
[[ -f "$examples/config.toml" && ! -L "$examples/config.toml" && ! -e "$examples/config" && ! -L "$examples/config" ]]

home=$(mktemp -d)
trap 'rm -rf -- "$home"' EXIT
export HOME=$home XDG_CONFIG_HOME=$home/config XDG_STATE_HOME=$home/state
export XDG_DATA_HOME=$home/share XDG_CACHE_HOME=$home/cache XDG_RUNTIME_DIR=$home/run
export BEAM_NO_DISCOVERY=1
mkdir -m700 "$XDG_RUNTIME_DIR" "$home/tools"
# None of the test-only tools or optional downloaders may be needed for basic
# commands. FFmpeg remains the default runtime dependency.
for t in ffmpeg ffprobe; do
  ln -s "$(command -v "$t")" "$home/tools/$t"
done
run_beam() { PATH="$lib:$home/tools" "$@"; }
run_beam "$lib/rimokon" --help >"$home/beam-help"
grep -Eq '(beam|rimokon) help <command>' "$home/beam-help"
run_beam "$lib/beam" --help >"$home/alias-help" 2>"$home/alias-err"
[[ ! -s $home/alias-err ]]
cmp "$home/beam-help" "$home/alias-help"
for t in cast dlna tv-screen; do
  run_beam "$lib/$t" --help >"$home/tool-help"
  test -s "$home/tool-help"
done
mkdir -p "$XDG_CONFIG_HOME/beam"
cp "$examples/config.toml" "$XDG_CONFIG_HOME/beam/config.toml"
run_beam "$lib/beam" --complete tvs
run_beam "$lib/beam" --complete speakers

run_beam "$lib/beam" tvs
status=0
run_beam "$lib/beam" youtube search rain >"$home/search-out" 2>"$home/search-err" || status=$?
[[ $status == 1 && ! -s "$home/search-out" ]]
grep -Fq 'YouTube search needs yt-dlp' "$home/search-err"
# An opt-in extractor on PATH still works. This fixture never makes a connection.
cat > "$home/tools/yt-dlp" <<'SH'
#!/bin/sh
IFS= read -r query
printf '%s\n' '{"entries":[{"id":"aaaaaaaaaaa","title":"Rain","channel":"C","duration":60}]}'
SH
chmod +x "$home/tools/yt-dlp"
run_beam "$lib/beam" youtube search rain >"$home/search-out"
grep -Fq '"title": "Rain"' "$home/search-out"
# A package smoke run using the old configuration must not create an empty
# new configuration directory or obscure the settings and pairings it found.
[[ ! -e "$XDG_CONFIG_HOME/rimokon" && ! -L "$XDG_CONFIG_HOME/rimokon" ]]
cmp "$examples/config.toml" "$XDG_CONFIG_HOME/beam/config.toml"
