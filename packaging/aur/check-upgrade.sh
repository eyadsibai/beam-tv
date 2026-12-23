#!/usr/bin/env bash
# What people who have Beam from the AUR go through, in a disposable Arch container only:
# check-upgrade.sh <old name> <its new package> <the renamed one's package>, from the checkout.
#
#   1. The package as v0.12.0 published it, and an unrelated one.
#   2. An update of both that asks nothing, as yay --noconfirm does it, and Omarchy with that.
#      Where pacman would have to ask whether to remove a package, neither is updated.
#   3. The move to the new name, with one yes.
#   4. The way back, the same way.
#
# After each there's one working install, and the pairings and settings are as they were.
set -euo pipefail
[[ -e /.dockerenv || -e /run/.containerenv ]]
old=$1 update=$2 renamed=$3
published=0.12.0
case "$old" in
  beam-tv) new=rimokon ;;
  beam-tv-bin) new=rimokon-bin ;;
  *) exit 2 ;;
esac
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT

# v0.12.0's own recipe, on its own files: the sources here in place of the downloads
mkdir "$scratch/old"
git archive --prefix="beam-tv-$published/" -o "$scratch/old/beam-tv-$published.tar.gz" "v$published"
git show "v$published:packaging/aur/beam-tv.install" > "$scratch/old/beam-tv.install"
git show "v$published:packaging/aur/$old/PKGBUILD" |
  sed -e "s/^pkgver=.*/pkgver=$published/" -e "s|^source=.*|source=(beam-tv-$published.tar.gz)|" \
    -e "s|^source_x86_64=.*|source_x86_64=(beam-$published-x86_64)|" > "$scratch/old/PKGBUILD"
if [[ $old == *-bin ]]; then
  tar -xzf "$scratch/old/beam-tv-$published.tar.gz" -C "$scratch"
  (cd "$scratch/beam-tv-$published/core" && CGO_ENABLED=0 go build -mod=vendor -trimpath \
    -ldflags="-X github.com/eyadsibai/beam-tv/core/internal/version.release=v$published" \
    -o "$scratch/old/beam-$published-x86_64" ./cmd/beam)
fi
for v in 1 2; do
  mkdir "$scratch/unrelated-$v"
  cat > "$scratch/unrelated-$v/PKGBUILD" <<PKG
pkgname=unrelated
pkgver=$v
pkgrel=1
pkgdesc='Another package with an update'
arch=('any')
license=('MIT')
package() { :; }
PKG
done
chown -R builder: "$scratch"
for d in old unrelated-1 unrelated-2; do
  su builder -c "cd '$scratch/$d' && makepkg --nodeps --nocheck --noconfirm"
done
# yay installs every package a recipe makes, so v0.12.0's -debug one too
before=("$scratch/old/$old"-*.pkg.tar.zst) one=("$scratch"/unrelated-1/*.pkg.tar.zst) two=("$scratch"/unrelated-2/*.pkg.tar.zst)
[[ -f ${before[0]} && -f ${one[0]} && -f ${two[0]} ]]

export HOME="$scratch/home" XDG_CONFIG_HOME="$scratch/home/.config" XDG_STATE_HOME="$scratch/home/.local/state" BEAM_NO_DISCOVERY=1
mkdir -p "$XDG_CONFIG_HOME/beam/keys"
settings=$'[tv.den]\nkind = "lg"\nhost = "192.0.2.1"'
printf 'paired\n' > "$XDG_CONFIG_HOME/beam/keys/sentinel"
printf '%s\n' "$settings" > "$XDG_CONFIG_HOME/beam/config.toml"

fail() {
  echo "check-upgrade.sh, $old: $*" >&2
  exit 1
}

only() { # that package is the one there is, and it works
  local installed command
  installed=$(pacman -Qq | grep -xE 'rimokon(-bin)?|beam-tv(-bin|-git)?' || true)
  [[ $installed == "$1" ]] || fail "installed: ${installed//$'\n'/, }; want only $1"
  for command in rimokon beam cast dlna tv-screen; do
    [[ $(pacman -Qqo "/usr/bin/$command") == "$1" ]] || fail "$command isn't $1's"
    [[ $(readlink -f "/usr/bin/$command") == /usr/lib/beam-tv/bin/rimokon ]] || fail "$command isn't the program"
  done
  [[ $(rimokon version) == Rimokon* && $(beam version) == Rimokon* ]] || fail "rimokon or beam doesn't run"
  [[ $(beam tvs) == *den*192.0.2.1* ]] || fail "the TV is gone"
  pacman -Qk "$1" || fail "files of $1 are missing"
  [[ $(readlink /usr/lib/systemd/user/beam-mpris.service) == rimokon-mpris.service ]] || fail "the old unit isn't a link"
  [[ -d /usr/share/beam-tv/skills/beam && ! -L /usr/share/beam-tv/skills/beam ]] || fail "the skill's folder moved"
  [[ -f /usr/share/beam-tv/skills/rimokon/SKILL.md ]] || fail "no skill under the new name"
  [[ ! -e $XDG_CONFIG_HOME/rimokon && ! -L $XDG_CONFIG_HOME/rimokon ]] || fail "a second settings folder"
  [[ $(cat "$XDG_CONFIG_HOME/beam/keys/sentinel") == paired ]] || fail "the pairing changed"
  [[ $(cat "$XDG_CONFIG_HOME/beam/config.toml") == "$settings" ]] || fail "the settings changed"
}

move() { # to the other name: one question that needs a yes, about the package that goes
  printf 'y\n\n' | pacman -U "$1" 2>&1 | tee "$scratch/said"
  [[ $(grep -oF '[y/N]' "$scratch/said" | wc -l) == 1 ]] || fail "not one question that needs a yes"
  grep -Fq "Remove $2?" "$scratch/said" || fail "it doesn't ask about $2"
}

for package in "$update" "$renamed"; do
  if compgen -G "${package%/*}/*-debug-*.pkg.tar.zst"; then fail "a -debug package too: two of them clash"; fi
done

pacman -U --noconfirm "${before[@]}" "${one[0]}"
[[ $(beam version) == "Beam v$published" ]] || fail "v$published isn't what's installed: $(beam version)"

pacman -U --noconfirm "$update" "${two[0]}" 2>&1 | tee "$scratch/said" || fail "an update that asks nothing fails"
only "$old"
[[ $(pacman -Q unrelated) == "unrelated 2-1" ]] || fail "the other package wasn't updated"
grep -Fq 'yay -S rimokon-bin' "$scratch/said" || fail "it doesn't say the new name"

move "$renamed" "$old"
only "$new"
move "$update" "$new"
only "$old"

# Straight from v0.12.0 to the new name
pacman -R --noconfirm "$old"
pacman -U --noconfirm "${before[@]}"
move "$renamed" "$old"
only "$new"
mapfile -t left < <(pacman -Qq "$old-debug" 2>/dev/null || true)
pacman -R --noconfirm "$new" unrelated "${left[@]}"
echo "$old: updated without a question, moved to $new and back"
