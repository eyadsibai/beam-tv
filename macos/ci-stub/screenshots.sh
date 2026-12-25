#!/bin/bash
# CI: launch Rimokon.app against the stand-in beam and cast, and capture the panel,
# the remote and the caster each as their own window, into shots/.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-shots}
mkdir -p "$out" ~/.local/bin /tmp/beamshots
cp "$here/beam" "$here/cast" ~/.local/bin/
swiftc -O -o /tmp/shots "$here/shots.swift"
/tmp/shots thumbs /tmp/beamshots
defaults write -g AppleInterfaceStyle Dark   # the screenshots in dark mode

# window id of Beam's window with this title (empty title: the menu-bar panel)
wid() { /tmp/shots windows | awk -F'\t' -v t="$1" '($2 == "Rimokon" || $2 == "Beam") && $3 == t && $4 > 100 { print $1; exit }'; }

open "$(dirname "$here")/build/Rimokon.app"
sleep 6
click_icon() { osascript -e 'tell application "System Events" to click menu bar item 1 of menu bar 2 of (first process whose bundle identifier is "tv.beam.Beam")'; }
click_icon; sleep 3
/tmp/shots windows
id=$(wid ""); [[ -n $id ]] && screencapture -x -o -l"$id" "$out/panel.png"
screencapture -x "$out/screen-panel.png"
click_icon; sleep 1

# The remote, as what's on the TV and what's cast change: it asks every 5 seconds
echo none > /tmp/beamshots/cast
open rimokon://remote; sleep 4
remote() {
  id=$(wid "Rimokon remote"); [[ -n $id ]] && screencapture -x -l"$id" "$out/$1.png"
}
remote remote
echo youtube > /tmp/beamshots/on; sleep 7; remote remote-youtube
echo input > /tmp/beamshots/on; sleep 7; remote remote-input
rm /tmp/beamshots/on /tmp/beamshots/cast; sleep 7; remote remote-cast
echo elsewhere > /tmp/beamshots/cast; sleep 3; remote remote-cast-elsewhere
rm /tmp/beamshots/cast
open beam://cast; sleep 5
id=$(wid "Cast"); [[ -n $id ]] && screencapture -x -l"$id" "$out/cast.png"
screencapture -x "$out/screen.png"
ls -la "$out"
