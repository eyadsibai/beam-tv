#!/usr/bin/env bash
# Symlink this repo's commands into $HOME and copy in its Omarchy bar plugin.
#
#   ./install.sh              install / update; run it again after `git pull`
#   ./install.sh --force      also replace files that aren't ours (the old one is kept as <file>.bak)
#   ./install.sh --dev        link the plugin's files too, so edits show up live (`omarchy
#                             plugin validate` refuses linked plugins; the bar loads them)
#   ./install.sh --uninstall  remove what it installed (your TV settings are kept)
#   ./install.sh --build-only build the Go program in this checkout, and nothing else: nothing in
#                             $HOME is linked, copied or restarted (for a home-manager setup
#                             that links the checkout's files itself, after a git pull)
#
# The plugin is copied because Omarchy won't validate or update a plugin folder that
# holds symlinks. A copy carries a .installed-from file naming this checkout.
set -euo pipefail

src=$(cd "$(dirname "$0")" && pwd -P)
mode=install force=0 dev=0
for arg in "$@"; do
  case "$arg" in
    --uninstall) mode=uninstall ;;
    --build-only) mode=build ;;
    --force) force=1 ;;
    --dev) dev=1 ;;
    -h|--help) sed -n '2,14s/^# \{0,1\}//p' "$0"; exit 0 ;;
    *) echo "install.sh: unknown option '$arg' (see --help)" >&2; exit 2 ;;
  esac
done

# The repo's files: what git tracks (so caches and scratch files aren't installed), or
# everything but caches in a copy without .git.
all_files() {
  {
    # The generated beam is ignored by Git; its compatibility links are tracked.
    echo .local/bin/beam
    if [[ $(git -C "$src" rev-parse --show-toplevel 2>/dev/null) == "$src" ]]; then
      git -C "$src" ls-files -- .local .config
    else
      (cd "$src" && find .local .config \( -type f -o -type l \) -not -path '*/__pycache__/*' \
        -not -path '.local/bin/beam' -not -path '.local/bin/beam.new')
    fi
  } | LC_ALL=C sort -u
}

PLUGINS=.config/omarchy/plugins
MARKER=.installed-from

# The files to link: all of them but the plugins, which are copied (unless --dev).
repo_files() {
  if (( dev )); then all_files; else all_files | grep -v "^$PLUGINS/" || true; fi
}

# The repo's plugin folders, e.g. .config/omarchy/plugins/eyad.beam
repo_plugins() {
  all_files | sed -n "s|^\($PLUGINS/[^/]*\)/.*|\1|p" | LC_ALL=C sort -u
}

# Directories in $HOME that hold our links, deepest first so emptied ones can be removed:
# the repo's, plus any Omarchy plugin folder (one renamed or dropped from the repo).
link_dirs() {
  {
    repo_files | sed 's|/[^/]*$||'
    echo .local/share/media  # where the shared modules lived before the rename to Beam
    echo .local/share/beam   # the former Python tools (stale links after upgrading)
    for d in "$HOME"/.config/omarchy/plugins/*/; do [[ -d $d ]] && d=${d%/} && echo "${d#"$HOME"/}"; done
  } | LC_ALL=C sort -ru
}

ours() {
  [[ -L $1 ]] || return 1
  local remaining="$1" resolved="" component candidate target links=0
  [[ $remaining == /* ]] || remaining="$PWD/$remaining"
  # Walk the target one component at a time. A stale link can have missing
  # directories, so each existing symlink must be resolved before continuing.
  while [[ -n $remaining ]]; do
    component=${remaining%%/*}
    if [[ $remaining == */* ]]; then
      remaining=${remaining#*/}
    else
      remaining=
    fi
    case $component in
      ''|.) continue ;;
      ..) resolved=${resolved%/*}; continue ;;
    esac
    candidate=$resolved/$component
    if [[ ! -L $candidate ]]; then
      resolved=$candidate
      continue
    fi
    (( ++links <= 40 )) || return 1
    target=$(readlink -- "$candidate") || return 1
    if [[ $target == /* ]]; then
      resolved=
    fi
    remaining=$target/$remaining
  done
  [[ $resolved == "$src/"* ]]
}

# Is the plugin folder $1 ours: a copy from this checkout, or (older installs and
# --dev) holding only links into it?
plugin_ours() {
  local dir="$1" f
  [[ -d $dir && ! -L $dir ]] || return 1
  [[ -f $dir/$MARKER && $(<"$dir/$MARKER") == "$src" ]] && return 0
  [[ -f $dir/$MARKER ]] && return 1
  # Every file a link into the repo, or nothing in it at all. If find fails, it isn't ours.
  local files
  files="$(find "$dir" -mindepth 1 -not -type d -print0 | tr '\0' '\n')" || return 1
  while IFS= read -r f; do
    [[ -z $f ]] || ours "$f" || return 1
  done <<<"$files"
  return 0
}

# Copy plugin $1 (a repo-relative folder) into $HOME, replacing our older copy in one move.
copy_plugin() {
  local rel="$1" dest="$HOME/$1" stage old
  stage="$(mktemp -d "$dest.new.XXXXXX")"
  while IFS= read -r f; do
    mkdir -p -- "$stage/$(dirname "${f#"$rel"/}")"
    cp -- "$src/$f" "$stage/${f#"$rel"/}"
  done < <(all_files | grep "^$rel/")
  printf '%s\n' "$src" >"$stage/$MARKER"
  chmod 755 "$stage"
  if [[ -e $dest ]]; then
    old="$(mktemp -d "$dest.old.XXXXXX")"
    mv -- "$dest" "$old/plugin"
    mv -- "$stage" "$dest"
    rm -rf -- "$old"
  else
    mv -- "$stage" "$dest"
  fi
}

# Is this Omarchy? Its OMARCHY_PATH or its command, or a ~/.config/omarchy holding more than
# the plugins and extensions folders, which this script and `beam menu` make themselves
# (on any Linux, the plugin copy below creates ~/.config/omarchy/plugins)
is_omarchy() {
  [[ -n ${OMARCHY_PATH:-} ]] && return 0
  command -v omarchy >/dev/null 2>&1 && return 0
  local d
  for d in "$HOME"/.config/omarchy/*; do
    [[ -e $d && ${d##*/} != plugins && ${d##*/} != extensions ]] && return 0
  done
  return 1
}

# Omarchy only: the TV submenu in the Omarchy menu (taken out wherever it was put in)
omarchy_menu() {
  if [[ $1 == install ]]; then
    is_omarchy || return 0
  else
    [[ -e $HOME/.config/omarchy/extensions/omarchy-menu.jsonc ]] || return 0
  fi
  command -v jq >/dev/null || return 0
  "$src/.local/bin/beam" menu "$1" || echo "couldn't update the Omarchy menu (beam menu $1)" >&2
}

# Build Beam in this checkout before linking anything. The installed names are
# links to this binary, so they all use the same build.
BEAM="$src/.local/bin/beam"
build_beam() {
  if ! command -v go >/dev/null 2>&1; then
    echo "install.sh: Beam needs Go 1.24 or newer to build Beam." >&2
    echo "Install Go (https://go.dev/dl/, or your distribution's golang package), then run ./install.sh again. Nothing was installed." >&2
    exit 1
  fi
  # Built beside it and moved over it only once built: a failed build never takes away a
  # Beam that works
  if (cd "$src/core" && go build -trimpath -o "$BEAM.new" ./cmd/beam) && mv -f -- "$BEAM.new" "$BEAM"; then
    echo "built beam"
  else
    rm -f -- "$BEAM.new"
    if [[ -x $BEAM ]]; then
      echo "install.sh: couldn't build Beam (go's errors are above), so this update wasn't applied: the binary and the install from before stay; Beam needs Go 1.24 or newer" >&2
    else
      echo "install.sh: couldn't build Beam (go's errors are above), so nothing was installed; Beam needs Go 1.24 or newer" >&2
    fi
    exit 1
  fi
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
      .local/share/beam|.local/share/media|.config/omarchy/plugins/*) rmdir -- "$HOME/$dir" 2>/dev/null || true ;;
    esac
  done < <(link_dirs)
}

if [[ $mode == uninstall ]]; then
  prune all
  for d in "$HOME/$PLUGINS"/*/; do
    d=${d%/}
    if [[ -f $d/$MARKER ]] && plugin_ours "$d"; then rm -rf -- "$d"; echo "removed ${d#"$HOME"/}"; fi
  done
  omarchy_menu remove
  echo "Uninstalled Beam from $HOME (your settings in ~/.config/beam are kept)"
  exit 0
fi

build_beam
if [[ $mode == build ]]; then
  exit 0
fi
skipped=0
# --dev links the plugin files: first take away a copy an earlier install made
if (( dev )); then
  while IFS= read -r rel; do
    if [[ -f $HOME/$rel/$MARKER ]] && plugin_ours "$HOME/$rel"; then rm -rf -- "${HOME:?}/$rel"; fi
  done < <(repo_plugins)
fi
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

# The plugins, copied (a --dev install linked them above)
if (( ! dev )); then
  while IFS= read -r rel; do
    dest="$HOME/$rel"
    if [[ -e $dest || -L $dest ]] && ! plugin_ours "$dest"; then
      if (( force )); then
        bak=$(backup_name "$dest")
        mv -- "$dest" "$bak"
        echo "backed up ${rel} to ${bak#"$HOME"/}"
      else
        echo "skipped ${rel}: it exists and isn't from this repo (use --force to replace it)" >&2
        skipped=1
        continue
      fi
    fi
    mkdir -p -- "$(dirname "$dest")"
    copy_plugin "$rel"
  done < <(repo_plugins)
fi

prune stale

# A plugin copied from here that the repo no longer has
for d in "$HOME/$PLUGINS"/*/; do
  d=${d%/}
  if [[ -f $d/$MARKER && ! -d $src/${d#"$HOME"/} ]] && plugin_ours "$d"; then
    rm -rf -- "$d"; echo "removed ${d#"$HOME"/}"
  fi
done

omarchy_menu install

if command -v omarchy-restart-shell >/dev/null 2>&1; then
  omarchy-restart-shell
fi
echo "Installed Beam into $HOME"
if command -v omarchy >/dev/null 2>&1 && ! omarchy plugin list --json 2>/dev/null | jq -e 'any(.[]; .id == "eyad.beam" and (.enabled == true or .state == "enabled"))' >/dev/null 2>&1; then
  echo "Put the remote on the bar: omarchy plugin enable eyad.beam"
fi
(( dev )) || echo "After a git pull, run ./install.sh again to update the bar plugin."
exit "$skipped"
