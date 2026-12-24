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
    echo "install.sh: Rimokon needs Go 1.24 or newer to build Rimokon." >&2
    echo "Install Go (https://go.dev/dl/, or your distribution's golang package), then run ./install.sh again. Nothing was installed." >&2
  fi
  return 1
}

build_failed() {
  if [[ $mode == uninstall ]]; then
    echo "install.sh: couldn't build the native uninstaller; it needs Go 1.24 or newer, or a verified installer from a previous native build." >&2
  elif [[ -x $BEAM ]]; then
    echo "install.sh: couldn't build Rimokon (go's errors are above), so this update wasn't applied: the binary and the install from before stay; Rimokon needs Go 1.24 or newer" >&2
  else
    echo "install.sh: couldn't build Rimokon (go's errors are above), so nothing was installed; Rimokon needs Go 1.24 or newer" >&2
  fi
}

run_child() {
  local directory=$1 child='' pending=0 interrupted=0 status=0 monitor=0 control group
  shift
  control=$(mktemp -d "$bootstrap/child.XXXXXX") || return 1
  if ! command -v sleep >/dev/null; then
    echo "install.sh: supervising the compiler requires sleep" >&2
    return 1
  fi
  mkfifo "$control/events" || return 1
  # One short FIFO event determines whether cancellation or ordinary command
  # completion won. The parent never sends signals to a numerical child PID.
  # Opening both ends before starting the job also makes traps nonblocking.
  {
    [[ $- != *m* ]] || monitor=1
    trap 'pending=1; if (( ! interrupted )); then interrupted=130; printf "INT\n" >&9; fi' INT
    trap 'pending=1; if (( ! interrupted )); then interrupted=143; printf "TERM\n" >&9; fi' TERM
    trap 'pending=1; if (( ! interrupted )); then interrupted=129; printf "HUP\n" >&9; fi' HUP
    if ! set -m || [[ $- != *m* ]]; then
      trap - INT TERM HUP
      return 1
    fi
    (
      set +m
      # Retain the group leader until the parent confirms its private group.
      # No compiler or watcher can start on a failed ownership check.
      trap ':' INT TERM HUP
      cancelled=0
      while :; do
        if read -r -t 1 event leader <&9; then
          case "$event" in
            START) (( ! cancelled )) || exit 1; break ;;
            REFUSED) exit 1 ;;
            INT|TERM|HUP) cancelled=1 ;;
            *) exit 1 ;;
          esac
        else
          kill -0 "$$" 2>/dev/null || exit 1
        fi
      done
      trap 'again=1' INT TERM HUP
      (
        # The watcher stays alive even if the compiler exits before workers.
        trap '' INT TERM HUP
        read -r event <&9 || exit 1
        [[ $event != DONE ]] || exit 0
        case "$event" in INT|TERM|HUP) ;; *) exit 1 ;; esac
        : > "$control/cancelled" || :
        deadline=$((SECONDS + 3))
        # Cancellation during startup either prevents the command or reaches
        # its foreground subshell after that subshell resets its traps.
        while [[ ! -e $control/ready && ! -e $control/done ]]; do
          (( SECONDS < deadline )) || kill -KILL 0
          sleep 0.05
        done
        [[ -e $control/ready ]] || exit 0
        kill -s "$event" 0
        # Minimal installations may not have ps. Without a snapshot, give
        # workers the full bounded grace period before stopping our own group.
        if ! command -v ps >/dev/null; then
          remaining=$((deadline - SECONDS))
          if (( remaining > 0 )); then sleep "$remaining" || :; fi
          kill -KILL 0
        fi
        read -r watcher < "$control/watcher" || kill -KILL 0
        while (( SECONDS < deadline )); do
          # Keep ps itself bounded by the same deadline, including a stalled
          # process table utility. Await its FIFO receipt without a polling
          # subprocess that would itself appear in the group's snapshot.
          (
            ps -ax -o pid= -o pgid= -o stat= > "$control/processes" &
            probe=$!
            result=0
            wait "$probe" || result=$?
            printf 'SCAN %s %s\n' "$result" "$probe" >&9
          ) &
          scanner=$!
          scan_event=''
          while (( SECONDS < deadline )); do
            read -r -t "$((deadline - SECONDS))" scan_event result probe <&9 || kill -KILL 0
            # The compiler's eventual completion may already be queued.
            [[ $scan_event != SCAN ]] || break
          done
          [[ $scan_event == SCAN ]] || kill -KILL 0
          wait "$scanner" || :
          if [[ $result == 0 && $probe =~ ^[0-9]+$ && -s $control/processes ]]; then
            active=0
            seen_leader=0
            seen_watcher=0
            while read -r pid pgid state; do
              [[ $pgid == "$leader" && -n $state && $state != Z* ]] || continue
              if [[ $pid == "$leader" ]]; then
                seen_leader=1
              elif [[ $pid == "$watcher" ]]; then
                seen_watcher=1
              elif [[ $pid != "$scanner" && $pid != "$probe" ]]; then
                active=1
              fi
            done < "$control/processes"
            # The interrupted group is still anchored. A final group signal
            # closes the snapshot/fork race. Missing anchor rows do not prove
            # cleanup finished; allow the remaining bounded grace in that case.
            if (( seen_leader && seen_watcher && ! active )); then kill -KILL 0; fi
          fi
          sleep 0.05
        done
        kill -KILL 0
      ) &
      watcher=$!
      status=1
      if printf '%s\n' "$watcher" > "$control/watcher"; then
        status=0
        (
          trap - INT TERM HUP
          exec 9>&-
          [[ ! -e $control/cancelled ]] || exit 1
          : > "$control/ready" || exit 1
          cd "$directory" && exec "$@"
        ) || status=$?
      fi
      : > "$control/done" || :
      printf 'DONE\n' >&9
      while :; do
        again=0
        wait "$watcher" 2>/dev/null || :
        (( again )) || break
      done
      exit "$status"
    ) <&0 &
    child=$!
    # Bash's tracked job group and a zero-signal kernel check agree while the
    # unreleased anchor is still alive. No numeric group operations follow.
    group=$(jobs -p %+ 2>/dev/null) || group=''
    if [[ $group == "$child" ]] && kill -0 -- "-$child" 2>/dev/null; then
      printf 'START %s\n' "$child" >&9
    else
      echo "install.sh: couldn't supervise the compiler process group" >&2
      printf 'REFUSED\n' >&9
    fi
    if (( ! monitor )); then set +m; fi
    while :; do
      pending=0
      status=0
      # Intentional group escalation is already represented by the first
      # signal's exit status; suppress Bash's job notice, not child stderr.
      wait "$child" 2>/dev/null || status=$?
      (( pending )) || break
    done
    trap - INT TERM HUP
  } 9<> "$control/events" || return 1
  # Preserve the wrapper's first interruption even when cleanup required KILL.
  if (( interrupted )); then return "$interrupted"; fi
  return "$status"
}

build_installer() {
  local status=0
  run_child "$src/core" go build -trimpath -o "$bootstrap/beam" ./cmd/rimokon || status=$?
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
