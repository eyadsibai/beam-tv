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
invocation_dir=$(pwd -P)
BEAM="$src/.local/bin/beam"
installer_dir="$src/.local/bin/.beam-installer-v1"
INSTALLER="$installer_dir/beam"

# Help and argument errors are available even without a compiler.
parse_options() {
  mode=install
  for arg in "$@"; do
    case "$arg" in
      --uninstall) mode=uninstall ;;
      --build-only) mode=build ;;
      --force|--dev) ;;
      -h|--help) sed -n '2,14s/^# \{0,1\}//p' "$src/install.sh"; exit 0 ;;
      *) echo "install.sh: unknown option '$arg' (see --help)" >&2; exit 2 ;;
    esac
  done
}

# Only the invoking user may replace generated executables in this directory.
secure_installer_dir() {
  local unsafe
  [[ -d $installer_dir && ! -L $installer_dir && -O $installer_dir ]] || return 1
  unsafe=$(find "$installer_dir" -prune \( -perm -020 -o -perm -002 \) -print 2>/dev/null) || return 1
  [[ -z $unsafe ]]
}

# A successful native build leaves a companion hardlink. Do not probe an old
# Beam with an unknown flag: it could read settings or run a scene. Require the
# generated regular executable to be the same inode as the current binary.
native_installer() {
  local candidate=$1
  secure_installer_dir &&
  [[ -f $candidate && ! -L $candidate && -x $candidate &&
     -f $BEAM && ! -L $BEAM && -x $BEAM && $candidate -ef $BEAM ]]
}

installer_route() {
  if [[ $mode == uninstall ]] && native_installer "$INSTALLER"; then
    echo native
  elif [[ $mode == uninstall ]] && native_installer "$INSTALLER.next"; then
    echo native-next
  elif command -v go >/dev/null 2>&1; then
    echo build
  else
    echo missing-go
  fi
}

missing_compiler() {
  if [[ $mode == uninstall ]]; then
    echo "install.sh: this checkout has no verified native installer; install Go 1.24 or newer, or uninstall from the previous checkout before updating to this one." >&2
  else
    echo "install.sh: Beam needs Go 1.24 or newer to build Beam." >&2
    echo "Install Go (https://go.dev/dl/, or your distribution's golang package), then run ./install.sh again. Nothing was installed." >&2
  fi
  return 1
}

build_failed() {
  if [[ $mode == uninstall ]]; then
    echo "install.sh: couldn't build the native uninstaller; it needs Go 1.24 or newer, or a verified installer from a previous native build." >&2
  elif [[ -x $BEAM ]]; then
    echo "install.sh: couldn't build Beam (go's errors are above), so this update wasn't applied: the binary and the install from before stay; Beam needs Go 1.24 or newer" >&2
  else
    echo "install.sh: couldn't build Beam (go's errors are above), so nothing was installed; Beam needs Go 1.24 or newer" >&2
  fi
}

run_child() {
  local directory=$1 child='' pending='' interrupted=0 status=0 monitor=0
  shift
  # A wrapper-only signal must reach the child and its workers. Bash normally
  # starts background commands with SIGINT ignored. Launch in a separate job
  # group so even a compiler without its own signal handler can be interrupted.
  # Restore the caller's monitor mode before waiting to avoid job notices.
  [[ $- != *m* ]] || monitor=1
  trap 'pending=INT; (( interrupted )) || interrupted=130; [[ -z $child ]] || kill -INT -- "-$child" 2>/dev/null || :' INT
  trap 'pending=TERM; (( interrupted )) || interrupted=143; [[ -z $child ]] || kill -TERM -- "-$child" 2>/dev/null || :' TERM
  trap 'pending=HUP; (( interrupted )) || interrupted=129; [[ -z $child ]] || kill -HUP -- "-$child" 2>/dev/null || :' HUP
  set -m
  (cd "$directory" && exec "$@") <&0 &
  child=$!
  if (( ! monitor )); then set +m; fi
  if [[ -n $pending ]]; then kill -s "$pending" -- "-$child" 2>/dev/null || :; fi
  while :; do
    pending=
    status=0
    wait "$child" || status=$?
    # An interrupted wait can return before the child has cleaned up.
    if [[ -z $pending ]] || ! kill -0 "$child" 2>/dev/null; then break; fi
  done
  trap - INT TERM HUP
  # A child may handle a signal and finish with an ordinary status. Preserve
  # the wrapper's interruption so a cancelled build cannot start installation.
  if (( interrupted )); then return "$interrupted"; fi
  return "$status"
}

build_installer() {
  local status=0
  run_child "$src/core" go build -trimpath -o "$bootstrap/beam" ./cmd/beam || status=$?
  if (( status == 0 )); then return 0; fi
  build_failed
  if (( status >= 128 )); then return "$status"; fi
  return 1
}

parse_options "$@"
case "$(installer_route)" in
  native) exec "$INSTALLER" --checkout-install "$src" "$invocation_dir" "$@" ;;
  native-next) exec "$INSTALLER.next" --checkout-install "$src" "$invocation_dir" "$@" ;;
  missing-go) missing_compiler || exit $? ;;
esac

# Compile the current source once. The running bootstrap executable becomes
# the staged checkout binary; Go owns the atomic replacement and installation.
# Stage on the checkout's executable filesystem, in the generated capability
# directory excluded from the installation inventory. TMPDIR may be relative
# or mounted noexec; the compiler and launcher have different directories.
if [[ -L $src/.local || -L $src/.local/bin || ! -d $src/.local/bin || -L $installer_dir ]]; then
  echo "install.sh: bootstrap staging requires a real checkout installer directory" >&2
  build_failed
  exit 1
fi
if ! (umask 077; mkdir -p "$installer_dir") ||
   ! secure_installer_dir ||
   ! bootstrap=$(mktemp -d "$installer_dir/bootstrap.XXXXXX"); then
  build_failed
  exit 1
fi
trap 'rm -rf -- "$bootstrap"' EXIT
# Preserve the original caller's meaning of a relative compiler scratch path.
if [[ -n ${TMPDIR:-} && ${TMPDIR:-} != /* ]]; then
  export TMPDIR="$invocation_dir/$TMPDIR"
fi
build_installer || exit $?
status=0
run_child "$invocation_dir" "$bootstrap/beam" --checkout-install-built "$src" "$invocation_dir" "$@" || status=$?
exit "$status"
