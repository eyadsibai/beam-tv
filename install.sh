#!/usr/bin/env bash
# Symlink this repo's .local/ and .config/ files into $HOME.
#
#   ./install.sh              install / update (prunes links to files removed from the repo)
#   ./install.sh --force      also replace files that aren't ours (the old one is kept as <file>.bak)
#   ./install.sh --uninstall  remove every link that points into this repo
set -euo pipefail

src=$(cd "$(dirname "$0")" && pwd -P)
mode=install force=0
for arg in "$@"; do
  case "$arg" in
    --uninstall) mode=uninstall ;;
    --force) force=1 ;;
    -h|--help) sed -n '2,7s/^# \{0,1\}//p' "$0"; exit 0 ;;
    *) echo "install.sh: unknown option '$arg' (see --help)" >&2; exit 2 ;;
  esac
done

# The files to link: what git tracks (so caches and scratch files aren't linked), or
# everything but caches in a copy without .git.
repo_files() {
  # only when this folder is itself a checkout, not an untracked copy inside some other repo
  if [[ $(git -C "$src" rev-parse --show-toplevel 2>/dev/null) == "$src" ]]; then
    git -C "$src" ls-files -- .local .config
  else
    (cd "$src" && find .local .config -type f -not -path '*/__pycache__/*')
  fi | LC_ALL=C sort
}

# Directories in $HOME that hold our links, deepest first so emptied ones can be removed:
# the repo's, plus any Omarchy plugin folder (one renamed or dropped from the repo).
link_dirs() {
  {
    repo_files | sed 's|/[^/]*$||'
    for d in "$HOME"/.config/omarchy/plugins/*/; do [[ -d $d ]] && d=${d%/} && echo "${d#"$HOME"/}"; done
  } | LC_ALL=C sort -ru
}

ours() { # is $1 a symlink into this repo? (relative targets resolve from the link's folder)
  [[ -L $1 ]] || return 1
  local t
  t=$(readlink -- "$1")
  [[ $t == /* ]] || t="$(dirname -- "$1")/$t"
  [[ $(realpath -m -- "$t") == "$src/"* ]]
}

backup_name() { # first of <file>.bak, <file>.bak.1, ... that's free
  local b="$1.bak" n=1
  while [[ -e $b || -L $b ]]; do b="$1.bak.$n"; n=$((n + 1)); done
  echo "$b"
}

# Remove links into this repo; with "stale", only those whose target is gone.
prune() {
  local which="$1" dir link
  while IFS= read -r dir; do
    [[ -d $HOME/$dir ]] || continue
    while IFS= read -r -d '' link; do
      ours "$link" || continue
      if [[ $which == all || ! -e $link ]]; then
        rm -f -- "$link"
        echo "removed ${link#"$HOME"/}"
      fi
    done < <(find "$HOME/$dir" -maxdepth 1 -type l -print0)
    case $dir in # only folders that are ours alone, never ~/.local/bin or ~/.config
      .local/share/media|.config/omarchy/plugins/*) rmdir --ignore-fail-on-non-empty -- "$HOME/$dir" 2>/dev/null || true ;;
    esac
  done < <(link_dirs)
}

if [[ $mode == uninstall ]]; then
  prune all
  echo "Uninstalled omarchy-tv-remote from $HOME (your ~/.config/media, lgtv and samsungtv settings are kept)"
  exit 0
fi

skipped=0
while IFS= read -r rel; do
  dest="$HOME/$rel"
  if [[ -e $dest || -L $dest ]] && ! ours "$dest"; then
    if (( force )); then
      bak=$(backup_name "$dest")
      mv -- "$dest" "$bak"
      echo "backed up ${rel} to ${bak#"$HOME"/}"
    else
      echo "skipped ${rel}: it exists and isn't a link into this repo (use --force to replace it)" >&2
      skipped=1
      continue
    fi
  fi
  mkdir -p -- "$(dirname "$dest")"
  ln -sfn -- "$src/$rel" "$dest"
done < <(repo_files)

prune stale

if command -v omarchy-restart-shell >/dev/null 2>&1; then
  omarchy-restart-shell
fi
echo "Installed omarchy-tv-remote into $HOME"
exit "$skipped"
