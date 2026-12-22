#!/usr/bin/env bash
# Package-manager acceptance only in a disposable Arch container.
set -euo pipefail
[[ -e /.dockerenv || -e /run/.containerenv ]]
old=$1 new=$2 transition=$3
case "$old" in
  beam-tv) replacement=rimokon ;;
  beam-tv-bin) replacement=rimokon-bin ;;
  *) exit 2 ;;
esac
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
cat > "$scratch/PKGBUILD" <<PKG
pkgname=$old
pkgver=0.12.0
pkgrel=1
pkgdesc='Synthetic v0.12 package layout for rename test'
arch=('any')
license=('MIT')
package() {
  install -d "\$pkgdir/usr/bin" "\$pkgdir/usr/lib/beam-tv/bin" "\$pkgdir/usr/share/beam-tv/skills/beam"
  printf '#!/bin/sh\\nexit 9\\n' > "\$pkgdir/usr/lib/beam-tv/bin/beam"
  chmod 755 "\$pkgdir/usr/lib/beam-tv/bin/beam"
  for tool in beam cast dlna tv-screen; do
    [[ \$tool == beam ]] || ln -s beam "\$pkgdir/usr/lib/beam-tv/bin/\$tool"
    ln -s "/usr/lib/beam-tv/bin/\$tool" "\$pkgdir/usr/bin/\$tool"
  done
  printf 'old skill\\n' > "\$pkgdir/usr/share/beam-tv/skills/beam/SKILL.md"
  printf 'old-only\\n' > "\$pkgdir/usr/share/beam-tv/upgrade-fixture"
}
PKG
chown -R builder: "$scratch"
su builder -c "cd '$scratch' && makepkg --nodeps --noconfirm"
predecessor=("$scratch/"*.pkg.tar.zst)
[[ ${#predecessor[@]} == 1 ]]
export HOME="$scratch/home" XDG_CONFIG_HOME="$scratch/home/.config" XDG_STATE_HOME="$scratch/home/.local/state" BEAM_NO_DISCOVERY=1
mkdir -p "$XDG_CONFIG_HOME/beam/keys"
printf 'paired\n' > "$XDG_CONFIG_HOME/beam/keys/sentinel"
printf '[tv.den]\nkind = "lg"\nhost = "192.0.2.1"\n' > "$XDG_CONFIG_HOME/beam/config.toml"
for order in primary-first joint-primary-first joint-transition-first; do
  pacman -U --noconfirm "${predecessor[0]}"
  test -x /usr/lib/beam-tv/bin/beam
  test -f /usr/share/beam-tv/upgrade-fixture
  test -d /usr/share/beam-tv/skills/beam
  test ! -L /usr/share/beam-tv/skills/beam
  # A local-file upgrade can prompt to remove the old executable package.
  # Exercise both joint-install argument orders as well as a separate upgrade.
  case "$order" in
    primary-first)
      printf 'y\ny\n' | pacman -U "$new"
      installed=$(pacman -Qq)
      if grep -Fxq "$old" <<<"$installed"; then
        echo "old executable package was not removed" >&2
        exit 1
      fi
      pacman -U --noconfirm "$transition"
      ;;
    joint-primary-first) printf 'y\ny\n' | pacman -U "$new" "$transition" ;;
    joint-transition-first) printf 'y\ny\n' | pacman -U "$transition" "$new" ;;
  esac
  installed=$(pacman -Qq)
  grep -Fxq "$replacement" <<<"$installed"
  grep -Fxq "$old" <<<"$installed"
  test ! -e /usr/share/beam-tv/upgrade-fixture
  test -x /usr/lib/beam-tv/bin/rimokon
  [[ $(readlink /usr/lib/beam-tv/bin/beam) == rimokon ]]
  [[ $(readlink /usr/bin/rimokon) == /usr/lib/beam-tv/bin/rimokon ]]
  [[ $(readlink /usr/bin/beam) == /usr/lib/beam-tv/bin/beam ]]
  [[ $(readlink /usr/lib/systemd/user/beam-mpris.service) == rimokon-mpris.service ]]
  test -d /usr/share/beam-tv/skills/beam
  test ! -L /usr/share/beam-tv/skills/beam
  [[ $(readlink /usr/share/beam-tv/skills/rimokon) == beam ]]
  test -f /usr/share/beam-tv/skills/rimokon/SKILL.md
  test ! -e "$XDG_CONFIG_HOME/rimokon"
  test ! -L "$XDG_CONFIG_HOME/rimokon"
  [[ $(cat "$XDG_CONFIG_HOME/beam/keys/sentinel") == paired ]]
  [[ $(cat "$XDG_CONFIG_HOME/beam/config.toml") == $'[tv.den]\nkind = "lg"\nhost = "192.0.2.1"' ]]
  files=$(pacman -Ql "$old")
  if grep -q '/usr/bin/' <<<"$files"; then
    echo "transition package unexpectedly owns an executable" >&2
    exit 1
  fi
  pacman -R --noconfirm "$old" "$replacement"
done
