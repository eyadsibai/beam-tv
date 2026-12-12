#!/usr/bin/env bash
# The package() step of the AUR packages (beam-tv and beam-tv-bin), run from the
# top of Beam's source: install-files.sh <pkgdir> <beam-core> <pkgname>
# <beam-core> is the Go core, built (beam-tv) or downloaded (beam-tv-bin).
set -euo pipefail
pkgdir=$1 core=$2 pkgname=$3
name=beam-tv
# The scripts find their shared modules at ../share/beam next to their real path
# (chromecast.py among them: a uv script, so uv fetches pychromecast when it's first used),
# so they live together under /usr/lib and /usr/bin holds links to them.
lib="$pkgdir/usr/lib/$name"
install -Dm644 -t "$lib/share/beam" .local/share/beam/*.py .local/share/beam/*.html .local/share/beam/*.lock
# dlna and beam run beam-core when it's beside them (the Go core; see core/); not linked into /usr/bin
install -Dm755 "$core" "$lib/bin/beam-core"
install -d "$pkgdir/usr/bin"
for f in .local/bin/*; do
  t=${f##*/}
  if [[ $t == *.lock ]]; then install -Dm644 "$f" "$lib/bin/$t"; continue; fi
  install -Dm755 "$f" "$lib/bin/$t"
  if [[ -f $f.lock ]]; then
    # A uv script: uv reads its lock (the versions CI tested) beside the path it runs,
    # so /usr/bin runs the real file rather than linking to it
    printf '#!/bin/sh\nexec /usr/lib/%s/bin/%s "$@"\n' "$name" "$t" >"$pkgdir/usr/bin/$t"
    chmod 755 "$pkgdir/usr/bin/$t"
  else
    ln -s "/usr/lib/$name/bin/$t" "$pkgdir/usr/bin/$t"
  fi
done

# The remote app (a Quickshell app): beam remote --window and beam cast --window run its open-window
app=apps/linux
find "$app" -type f -printf '%P\n' | while IFS= read -r f; do
  mode=644
  [[ -x $app/$f ]] && mode=755
  install -Dm"$mode" "$app/$f" "$pkgdir/usr/share/$name/apps/linux/$f"
done

# Omarchy bar plugin: per user, copied in by the user (see the install message)
plugin=.config/omarchy/plugins/eyad.beam
find "$plugin" -type f -printf '%P\n' | while IFS= read -r f; do
  install -Dm644 "$plugin/$f" "$pkgdir/usr/share/$name/omarchy-plugin/$f"
done

install -Dm644 -t "$pkgdir/usr/share/$name/examples" examples/config
install -Dm644 -t "$pkgdir/usr/share/$name/examples/scenes" examples/scenes/*
# The agent skill, for AI agents to drive Beam (copy it into the agent's skills folder)
install -Dm644 -t "$pkgdir/usr/share/$name/skills/beam" skills/beam/SKILL.md
install -Dm644 -t "$pkgdir/usr/lib/systemd/user" examples/systemd/lgtv-devmode-renew.{service,timer}
install -Dm644 -t "$pkgdir/usr/lib/systemd/user" examples/systemd/beam-mpris.service
sed -i 's|%h/.local/bin/beam|/usr/bin/beam|' "$pkgdir/usr/lib/systemd/user/lgtv-devmode-renew.service"
sed -i 's|%h/.local/bin/beam|/usr/bin/beam|' "$pkgdir/usr/lib/systemd/user/beam-mpris.service"
# Tab completion (bash-completion loads a file per command, so each links to beam's)
bashc="$pkgdir/usr/share/bash-completion/completions"
install -Dm644 .local/share/bash-completion/completions/beam "$bashc/beam"
for t in lgtv samsungtv androidtv cectv cast tv-screen dlna; do ln -s beam "$bashc/$t"; done
install -Dm644 .local/share/zsh/site-functions/_beam "$pkgdir/usr/share/zsh/site-functions/_beam"
install -Dm644 -t "$pkgdir/usr/share/fish/vendor_completions.d" .config/fish/completions/*.fish

install -Dm644 README.md "$pkgdir/usr/share/doc/$name/README.md"
install -Dm644 LICENSE "$pkgdir/usr/share/licenses/$pkgname/LICENSE"
