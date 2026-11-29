#!/usr/bin/env bash
set -euo pipefail

src=$(cd "$(dirname "$0")" && pwd)

link_file() {
  local rel="$1"
  mkdir -p "$(dirname "$HOME/$rel")"
  ln -sfn "$src/$rel" "$HOME/$rel"
}

while IFS= read -r rel; do
  link_file "$rel"
done < <(cd "$src" && find .local .config -type f | LC_ALL=C sort)

if command -v omarchy-restart-shell >/dev/null 2>&1; then
  omarchy-restart-shell
fi
echo "Installed omarchy-livingroom into $HOME"
