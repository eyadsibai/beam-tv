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
  install -d "\$pkgdir/usr/bin" "\$pkgdir/usr/lib/beam-tv/bin" "\$pkgdir/usr/share/beam-tv"
  printf '#!/bin/sh\\nexit 9\\n' > "\$pkgdir/usr/lib/beam-tv/bin/beam"
  chmod 755 "\$pkgdir/usr/lib/beam-tv/bin/beam"
  ln -s /usr/lib/beam-tv/bin/beam "\$pkgdir/usr/bin/beam"
  printf 'old-only\\n' > "\$pkgdir/usr/share/beam-tv/upgrade-fixture"
}
PKG
chown -R builder: "$scratch"
su builder -c "cd '$scratch' && makepkg --nodeps --noconfirm"
pacman -U --noconfirm "$scratch/"*.pkg.tar.zst
test -x /usr/lib/beam-tv/bin/beam
test -f /usr/share/beam-tv/upgrade-fixture
# Local-file upgrades prompt to remove the conflicting old package.
# Accept that replacement as an interactive AUR helper or user would.
printf 'y\ny\n' | pacman -U "$new"
installed=$(pacman -Qq)
if grep -Fxq "$old" <<<"$installed"; then
  echo "old executable package was not removed" >&2
  exit 1
fi
grep -Fxq "$replacement" <<<"$installed"
test ! -e /usr/share/beam-tv/upgrade-fixture
test -x /usr/lib/beam-tv/bin/rimokon
[[ $(readlink /usr/lib/beam-tv/bin/beam) == rimokon ]]
[[ $(readlink /usr/bin/rimokon) == /usr/lib/beam-tv/bin/rimokon ]]
[[ $(readlink /usr/bin/beam) == /usr/lib/beam-tv/bin/beam ]]
[[ $(readlink /usr/lib/systemd/user/beam-mpris.service) == rimokon-mpris.service ]]
# The last legacy package is metadata alone. It must not conflict with the
# new executable package providing its dependency.
pacman -U --noconfirm "$transition"
installed=$(pacman -Qq)
grep -Fxq "$replacement" <<<"$installed"
grep -Fxq "$old" <<<"$installed"
files=$(pacman -Ql "$old")
if grep -q '/usr/bin/' <<<"$files"; then
  echo "transition package unexpectedly owns an executable" >&2
  exit 1
fi
pacman -R --noconfirm "$old" "$replacement"
