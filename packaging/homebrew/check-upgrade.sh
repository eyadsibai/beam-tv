#!/usr/bin/env bash
# Upgrades the real v0.12.0 from Homebrew to this checkout as people do. First from a tap that
# isn't trusted, as for those who installed it with an older Homebrew: a plain `brew upgrade`
# skips it, and the steps of docs/install.md update it. Then with a plain `brew update` and
# `brew upgrade`, as after an install today, which trusts the package by itself. Last, it moves to
# the new name by the commands that the old package shows. On a Mac, the app too. It installs and
# removes packages and leaves its files behind, so it runs only on GitHub or in a container.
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
# doctor_says: whether rimokon doctor says that Homebrew skips it
doctor_says() { local said; said=$(rimokon doctor 2>&1) || true; [[ $said == *"brew upgrade skips Rimokon"* ]]; }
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
before=$(git -C "$tap" rev-parse HEAD)
# tap_as COMMIT: the tap has that commit's packages, in a new one, as `brew update` only goes on
tap_as() { git -C "$tap" read-tree -u --reset "$1"; git -C "$tap" commit -qm "as in $1"; }

install_old() {
  brew install eyadsibai/tap/beam-tv
  installed formula beam-tv 0.12.0
  says beam 0.12.0
  [[ $mac ]] || return 0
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
}
# upgraded HOW: the old packages are at this checkout's version
upgraded() {
  says beam "$version"
  installed formula beam-tv "$version"
  same_program
  [[ $mac ]] || return 0
  installed cask beam "$version"
  one_rimokon_app "$1"
}

step "v0.12.0, by its full name as the README has it"
# What the machine came with stays as it is: a plain upgrade would take all of it along
for kind in formula ${mac:+cask}; do
  while read -r name; do
    brew pin "--$kind" "$name" >/dev/null 2>&1 || echo "not pinned: $name"
  done < <(brew list "--$kind" -1)
done
brew tap eyadsibai/tap "$tap"
install_old

step "publish this checkout as v$version, as release.yml does"
# (Homebrew reads the version from this name)
source=$scratch/rimokon-$version.tar.gz
git archive --format=tar.gz --prefix="rimokon-$version/" -o "$source" HEAD
if [[ $mac ]]; then
  # as release.yml does it
  macos/build-app.sh
  ditto -c -k --keepParent macos/build/Rimokon.app "$scratch/Rimokon-macOS.zip"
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
after=$(git -C "$tap" rev-parse HEAD)

step "brew update, brew upgrade, from a tap that isn't trusted"
brew untrust --formula eyadsibai/tap/beam-tv
[[ ! $mac ]] || brew untrust --cask eyadsibai/tap/beam
if brew trust | grep -iF "$tap"; then fail "something of the tap is still trusted"; fi
brew update
brew upgrade
installed formula beam-tv 0.12.0
says beam 0.12.0 # else Homebrew doesn't skip it now, and docs/install.md needn't say that it does
# The app is skipped too (`brew list` refuses to show a cask that isn't trusted)
[[ ! $mac || ( -d /Applications/Beam.app && ! -e /Applications/Rimokon.app ) ]] ||
  fail "brew upgrade didn't skip the app: $(ls -d /Applications/{Beam,Rimokon}.app 2>&1)"

step "the steps in docs/install.md"
sed -n '/^- \*\*Homebrew:\*\*$/,/^  ```$/s/^  brew /brew /p' docs/install.md >"$scratch/guide"
[[ $(wc -l <"$scratch/guide") -eq 3 ]] || fail "docs/install.md doesn't show the 3 steps, but: $(cat "$scratch/guide")"
bash -euxo pipefail "$scratch/guide" </dev/null
upgraded "the guide's steps"
if doctor_says; then fail "rimokon doctor says that a trusted tap isn't"; fi
brew untrust eyadsibai/tap
doctor_says || fail "rimokon doctor doesn't say that the tap isn't trusted: $(rimokon doctor 2>&1)"

step "back to v0.12.0, by its full name"
[[ ! $mac ]] || brew uninstall --cask beam
brew uninstall --formula --force beam-tv
tap_as "$before"
brew update
install_old
tap_as "$after"

step "brew update, brew upgrade"
untrusted "rimokon is trusted before the upgrade, so this would prove nothing"
brew update
brew upgrade
upgraded "brew upgrade"
if doctor_says; then fail "rimokon doctor says that Homebrew skips a trusted package"; fi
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
