#!/usr/bin/env bash
# Upgrades the real v0.12.0 from Homebrew to this checkout as people do, with a plain
# `brew update` and `brew upgrade`, then moves to the new name by the commands that the old
# package shows. On a Mac, the app too. It installs and removes packages and leaves its files
# behind, so it runs only on GitHub or in a container.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true || -e /run/.containerenv || -e /.dockerenv ]] ||
  { echo "check-upgrade.sh: only on GitHub or in a container" >&2; exit 1; }
cd "$(dirname "$0")/../.."
# The tap as it was when v0.12.0 was the latest release
published=352eb3402be502dcef61558788f526089e1536b0
version=0.13.0
mac=; [[ $(uname) != Darwin ]] || mac=1
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_AUTOREMOVE=1 BEAM_NO_DISCOVERY=1
# The harder case, which GitHub's Macs have anyway: v0.12.0 stays beside the new version
export HOMEBREW_NO_INSTALL_CLEANUP=1
unset HOMEBREW_NO_REQUIRE_TAP_TRUST
step() { printf '\n== %s\n' "$*"; }
fail() { echo "check-upgrade.sh: $*" >&2; exit 1; }
sha() { shasum -a 256 "$1" | cut -d' ' -f1; }
# installed KIND NAME VERSION: it's there, and a formula's is the one in use. Older ones may be too.
installed() {
  local listed used
  listed=$(brew list "--$1" --versions "$2") || true
  [[ " $listed " == *" $3 "* ]] || fail "$1 $2 isn't at $3; brew lists: $listed"
  [[ $1 == formula ]] || return 0
  used=$(readlink "$(brew --prefix)/opt/$2") || true
  [[ ${used##*/} == "$3" ]] || fail "$2 $3 isn't the version in use: $used; brew lists: $listed"
}
says() { [[ $("$1" version) == *"v$2" ]] || fail "$1 isn't v$2: $("$1" version)"; }
same_program() {
  [[ $(command -v rimokon) -ef $(command -v beam) ]] ||
    fail "rimokon and beam aren't the same program: $(ls -l "$(brew --prefix)/bin/rimokon" "$(brew --prefix)/bin/beam" 2>&1)"
}
untrusted() { if brew trust | grep -Eq '/rimokon$'; then brew trust >&2; fail "$*"; fi; }

# The app: its processes, by the folder they run from
app_runs() { pgrep -fl '/Applications/(Beam|Rimokon)\.app/Contents/MacOS/' || true; }
login_items() { osascript -e 'tell application "System Events" to get the path of every login item' 2>&1 || true; }
one_rimokon_app() {
  [[ -d /Applications/Rimokon.app && ! -e /Applications/Beam.app ]] || fail "$1: Rimokon.app didn't replace Beam.app: $(ls -d /Applications/{Beam,Rimokon}.app 2>&1)"
  open /Applications/Rimokon.app
  sleep 10
  app_runs
  [[ $(app_runs | wc -l) -eq 1 && $(app_runs) == */Applications/Rimokon.app/* ]] || fail "$1: not one app, from Rimokon.app"
  [[ $(defaults read tv.beam.Beam upgradeCheck) == kept ]] || fail "$1: the app's settings are gone: $(defaults read tv.beam.Beam 2>&1)"
  # (only shown: a runner may not let us add one)
  echo "login items: $(login_items)"
}

scratch=$(mktemp -d)
tap=$scratch/tap
git clone -q https://github.com/eyadsibai/homebrew-tap.git "$tap"
git -C "$tap" checkout -q -B main "$published"
git -C "$tap" config user.name test
git -C "$tap" config user.email test@example.invalid
# An archive's folder has the repository's name, so renaming that gave v0.12.0's archive another
# checksum than the one it was published with
old=$tap/Formula/beam-tv.rb
curl -fsSL --retry 5 -o "$scratch/published.tar.gz" "$(sed -n 's/^  url "\(.*\)"$/\1/p' "$old")"
sed "s|^  sha256 \".*\"|  sha256 \"$(sha "$scratch/published.tar.gz")\"|" "$old" >"$scratch/local.rb"
cp "$scratch/local.rb" "$old"
git -C "$tap" diff --quiet || git -C "$tap" commit -qam "v0.12.0, as its archive is now"

step "v0.12.0, by its full name as the README has it"
# What the machine came with stays as it is: a plain upgrade would take all of it along
for kind in formula ${mac:+cask}; do
  while read -r name; do
    brew pin "--$kind" "$name" >/dev/null 2>&1 || echo "not pinned: $name"
  done < <(brew list "--$kind" -1)
done
brew tap eyadsibai/tap "$tap"
brew install eyadsibai/tap/beam-tv
installed formula beam-tv 0.12.0
says beam 0.12.0
if [[ $mac ]]; then
  brew install --cask eyadsibai/tap/beam
  installed cask beam 0.12.0
  [[ -d /Applications/Beam.app ]] || fail "no Beam.app"
  launchctl setenv BEAM_NO_DISCOVERY 1
  defaults write tv.beam.Beam upgradeCheck kept
  osascript -e 'tell application "System Events" to make login item at end with properties {path:"/Applications/Beam.app"}' || true
  open /Applications/Beam.app
  sleep 10
  app_runs
  [[ $(app_runs) == */Applications/Beam.app/* ]] || fail "Beam.app doesn't run"
fi

step "publish this checkout as v$version, as release.yml does"
# (Homebrew reads the version from this name)
source=$scratch/rimokon-$version.tar.gz
git archive --format=tar.gz --prefix="rimokon-$version/" -o "$source" HEAD
if [[ $mac ]]; then
  # v0.12.0's app under the new name: this checks the packages; the macos-app job builds the app
  ditto -x -k "$(brew --cache --cask eyadsibai/tap/beam)" "$scratch"
  mv "$scratch/Beam.app" "$scratch/Rimokon.app"
  ditto -c -k --keepParent "$scratch/Rimokon.app" "$scratch/Rimokon-macOS.zip"
else
  echo "no app on Linux" >"$scratch/Rimokon-macOS.zip"
fi
bash packaging/homebrew/tap.sh "$tap" "$version" "$(sha "$source")" "$(sha "$scratch/Rimokon-macOS.zip")"
for file in "$tap"/Formula/*.rb "$tap"/Casks/*.rb; do
  sed -e "s|^  url \".*\.tar\.gz\"|  url \"file://$source\"|" \
    -e "s|^  url \".*\.zip\"|  url \"file://$scratch/Rimokon-macOS.zip\"|" "$file" >"$scratch/local.rb"
  cp "$scratch/local.rb" "$file"
  grep -Fq "  url \"file://$scratch/" "$file" || fail "$(basename "$file") would be downloaded"
done
git -C "$tap" add -A
git -C "$tap" commit -qm "rimokon $version"

step "brew update, brew upgrade"
untrusted "rimokon is trusted before the upgrade, so this would prove nothing"
brew update
brew upgrade
says beam "$version"
installed formula beam-tv "$version"
same_program
if [[ $mac ]]; then
  installed cask beam "$version"
  one_rimokon_app "brew upgrade"
fi
untrusted "the upgrade needed rimokon to be trusted"
brew test eyadsibai/tap/beam-tv

step "the new name, by the commands that the old package shows"
# Nothing of the tap is trusted, as for someone new
brew untrust --formula eyadsibai/tap/beam-tv
shown=$tap/Formula/beam-tv.rb want=2
if [[ $mac ]]; then
  brew untrust --cask eyadsibai/tap/beam
  shown=$tap/Casks/beam.rb want=4
fi
grep -E '^ +brew (un)?install --(formula|cask) (--force )?(eyadsibai/tap/)?(beam|beam-tv|rimokon)$' "$shown" >"$scratch/commands"
[[ $(wc -l <"$scratch/commands") -eq $want ]] || fail "$shown doesn't show the $want commands, but: $(cat "$scratch/commands")"
bash -euxo pipefail "$scratch/commands" </dev/null
installed formula rimokon "$version"
says rimokon "$version"
for old in formula:beam-tv ${mac:+cask:beam}; do
  if brew list "--${old%%:*}" -1 | grep -Fx "${old#*:}"; then fail "$old is still installed"; fi
done
if [[ $mac ]]; then
  installed cask rimokon "$version"
  one_rimokon_app "the new cask"
fi
same_program
brew test eyadsibai/tap/rimokon
printf '\nv0.12.0 upgrades to v%s, and moves to the new name\n' "$version"
