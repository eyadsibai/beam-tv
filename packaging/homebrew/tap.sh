#!/usr/bin/env bash
# Writes a release's packages into a checkout of the tap, under both names:
#
#   packaging/homebrew/tap.sh TAP VERSION SOURCE_SHA256 APP_SHA256
#
# rimokon's formula and cask are the files beside this one. The ones of the old names, beam-tv
# and beam, are made from them here, so they can't fall behind. They aren't renames
# (formula_renames.json): Homebrew trusts each package of a tap by its name, and trust doesn't
# follow a rename, so `brew upgrade` would leave everybody on v0.12.0 without a word.
set -euo pipefail
# (--force, as brew keeps older versions beside the new one where its clean-up is off)
here=$(cd "$(dirname "$0")" && pwd)
die() { echo "tap.sh: $*" >&2; exit 1; }

[[ $# == 4 ]] || die "usage: tap.sh TAP VERSION SOURCE_SHA256 APP_SHA256"
tap=$1 version=$2 source_sha=$3 app_sha=$4
[[ -d $tap ]] || die "no folder $tap"
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]] || die "not a version: $version"
for sha in "$source_sha" "$app_sha"; do
  # (the second is the hash of nothing: a download that failed)
  [[ $sha =~ ^[0-9a-f]{64}$ && $sha != e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855 ]] ||
    die "not a file's sha256: $sha"
done
mkdir -p "$tap/Formula" "$tap/Casks"

# put FILE OLD NEW: OLD is in FILE exactly once, and becomes NEW
put() {
  local text rest
  text=$(<"$1")
  rest=${text#*"$2"}
  [[ $rest != "$text" && $rest != *"$2"* ]] || die "$(basename "$1") must have this once: $2"
  printf '%s\n' "${text%%"$2"*}$3$rest" > "$1"
}

none=$(printf '%064d' 0)
new=$tap/Formula/rimokon.rb old=$tap/Formula/beam-tv.rb
cp "$here/Formula/rimokon.rb" "$new"
put "$new" "refs/tags/v0.0.0.tar.gz" "refs/tags/v$version.tar.gz"
put "$new" "sha256 \"$none\"" "sha256 \"$source_sha\""
cp "$new" "$old"
put "$old" "# Formula/rimokon.rb)" "# Formula/beam-tv.rb)"
put "$old" "class Rimokon < Formula" "class BeamTv < Formula"
put "$old" 'conflicts_with "eyadsibai/tap/beam-tv"' 'conflicts_with "eyadsibai/tap/rimokon"'
put "$old" "brew install --cask eyadsibai/tap/rimokon" "brew install --cask eyadsibai/tap/beam"
put "$old" "  def caveats
    <<~EOS
" "  def caveats
    <<~EOS
      Beam is now Rimokon. This package has the same programs, so nothing changes until
      you move to the new name. Your settings and TVs stay when you do:
        brew uninstall --formula --force beam-tv
        brew install --formula eyadsibai/tap/rimokon
      With the menu-bar app, follow \`brew info --cask eyadsibai/tap/beam\` instead.

"

new=$tap/Casks/rimokon.rb old=$tap/Casks/beam.rb
cp "$here/Casks/rimokon.rb" "$new"
put "$new" 'version "0.0.0"' "version \"$version\""
put "$new" "sha256 \"$none\"" "sha256 \"$app_sha\""
cp "$new" "$old"
put "$old" "# Casks/rimokon.rb)" "# Casks/beam.rb)"
put "$old" 'cask "rimokon" do' 'cask "beam" do'
put "$old" 'conflicts_with cask: "eyadsibai/tap/beam"' 'conflicts_with cask: "eyadsibai/tap/rimokon"'
put "$old" 'depends_on formula: "eyadsibai/tap/rimokon"' 'depends_on formula: "eyadsibai/tap/beam-tv"'
put "$old" '  zap trash: "~/Library/Preferences/tv.beam.Beam.plist"
' '  zap trash: "~/Library/Preferences/tv.beam.Beam.plist"

  caveats <<~EOS
    Beam is now Rimokon, and this app is Rimokon.app. To move to the new name, with
    your settings and TVs as they are:
      brew uninstall --cask beam
      brew uninstall --formula --force beam-tv
      brew install --formula eyadsibai/tap/rimokon
      brew install --cask eyadsibai/tap/rimokon
  EOS
'
