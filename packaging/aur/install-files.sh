#!/usr/bin/env bash
# The package() step of the AUR packages (rimokon and rimokon-bin, and their old names), run from the
# top of Beam's source: install-files.sh <pkgdir> <beam> <pkgname>
# <beam> is the Go program, built or downloaded (the -bin packages).
set -euo pipefail
pkgdir=$1 beam=$2 pkgname=$3
name="beam-tv"
# Install one binary. The compatibility names select the tool by its invocation name.
lib="$pkgdir/usr/lib/$name"
install -Dm755 "$beam" "$lib/bin/rimokon"
install -d "$pkgdir/usr/bin"
for t in rimokon beam cast dlna tv-screen; do
  [[ $t == rimokon ]] || ln -s rimokon "$lib/bin/$t"
  ln -s "/usr/lib/$name/bin/$t" "$pkgdir/usr/bin/$t"
done

# Tab completion, the remote app, the Omarchy plugin, the examples and the agent skill
bash packaging/install-shared.sh "$pkgdir/usr" aur

install -Dm644 -t "$pkgdir/usr/lib/systemd/user" examples/systemd/lgtv-devmode-renew.{service,timer}
install -Dm644 -t "$pkgdir/usr/lib/systemd/user" examples/systemd/rimokon-mpris.service
sed -i 's|%h/.local/bin/beam|/usr/bin/rimokon|' "$pkgdir/usr/lib/systemd/user/lgtv-devmode-renew.service"
sed -i 's|%h/.local/bin/rimokon|/usr/bin/rimokon|' "$pkgdir/usr/lib/systemd/user/rimokon-mpris.service"
ln -s rimokon-mpris.service "$pkgdir/usr/lib/systemd/user/beam-mpris.service"

install -Dm644 README.md "$pkgdir/usr/share/doc/$name/README.md"
install -Dm644 LICENSE "$pkgdir/usr/share/licenses/$pkgname/LICENSE"
