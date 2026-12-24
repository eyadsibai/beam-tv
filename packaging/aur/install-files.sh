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

# The remote app (a Quickshell app), with a native open-window compatibility link.
app=apps/linux
find "$app" -type f -printf '%P\n' | while IFS= read -r f; do
  mode=644
  [[ -x $app/$f ]] && mode=755
  install -Dm"$mode" "$app/$f" "$pkgdir/usr/share/$name/apps/linux/$f"
done
ln -s ../../../../lib/beam-tv/bin/beam "$pkgdir/usr/share/$name/apps/linux/open-window"
desktop=.local/share/applications/rimokon.desktop
if [[ -f "$desktop" ]]; then
  install -Dm644 "$desktop" "$pkgdir/usr/share/applications/rimokon.desktop"
fi

# Omarchy bar plugin: per user, copied in by the user (see the install message)
plugin=.config/omarchy/plugins/eyad.rimokon
[[ -d $plugin ]] || plugin=.config/omarchy/plugins/eyad.beam
find "$plugin" -type f -printf '%P\n' | while IFS= read -r f; do
  install -Dm644 "$plugin/$f" "$pkgdir/usr/share/$name/omarchy-plugin/$f"
done

install -Dm644 -t "$pkgdir/usr/share/$name/examples" examples/config.toml
install -Dm644 -t "$pkgdir/usr/share/$name/examples/scenes" examples/scenes/*
# The agent skill, for AI agents to drive Beam (copy it into the agent's skills folder)
skill=skills/rimokon/SKILL.md
[[ -f $skill ]] || skill=skills/beam/SKILL.md
install -Dm644 -t "$pkgdir/usr/share/$name/skills/beam" "$skill"
ln -s beam "$pkgdir/usr/share/$name/skills/rimokon"
install -Dm644 -t "$pkgdir/usr/lib/systemd/user" examples/systemd/lgtv-devmode-renew.{service,timer}
install -Dm644 -t "$pkgdir/usr/lib/systemd/user" examples/systemd/rimokon-mpris.service
sed -i 's|%h/.local/bin/beam|/usr/bin/rimokon|' "$pkgdir/usr/lib/systemd/user/lgtv-devmode-renew.service"
sed -i 's|%h/.local/bin/rimokon|/usr/bin/rimokon|' "$pkgdir/usr/lib/systemd/user/rimokon-mpris.service"
ln -s rimokon-mpris.service "$pkgdir/usr/lib/systemd/user/beam-mpris.service"
# Tab completion (bash-completion loads a file per command, so each links to beam's)
bashc="$pkgdir/usr/share/bash-completion/completions"
install -Dm644 .local/share/bash-completion/completions/beam "$bashc/beam"
for t in rimokon cast tv-screen dlna; do ln -s beam "$bashc/$t"; done
install -Dm644 .local/share/zsh/site-functions/_beam "$pkgdir/usr/share/zsh/site-functions/_beam"
ln -s _beam "$pkgdir/usr/share/zsh/site-functions/_rimokon"
for t in beam cast dlna tv-screen; do
  install -Dm644 .config/fish/completions/$t.fish "$pkgdir/usr/share/fish/vendor_completions.d/$t.fish"
done
ln -s beam.fish "$pkgdir/usr/share/fish/vendor_completions.d/rimokon.fish"

install -Dm644 README.md "$pkgdir/usr/share/doc/$name/README.md"
install -Dm644 LICENSE "$pkgdir/usr/share/licenses/$pkgname/LICENSE"

# Private directories retain their existing on-disk layout during the bridge.
ln -s beam-tv "$pkgdir/usr/share/rimokon"
ln -s beam-tv "$pkgdir/usr/lib/rimokon"
