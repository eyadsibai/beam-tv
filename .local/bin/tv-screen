#!/usr/bin/env bash
# tv-screen — use the TV as a wireless 4K second screen (Sunshine + Moonlight).
#
#   tv-screen [on] [--extend|--mirror] [--audio|--no-audio] [--mode WxH@Hz] [--pos POS] [--scale S]
#                              wake the TV and stream to it with Sunshine + Moonlight:
#                              --extend (default): the TV is an extra 4K@60 monitor beside this
#                                one, with its own workspaces (a Hyprland virtual display)
#                              --mirror: the TV shows this machine's own screen
#   tv-screen extend | mirror  the same as on --extend / on --mirror; switches while streaming
#   tv-screen off              stop Sunshine, restore local audio, remove the virtual display
#                              and put back what the TV showed before
#   tv-screen toggle [--audio|--no-audio]
#                              turn the wireless screen off when active, on otherwise
#   tv-screen audio [tv|local|toggle]
#                              switch PipeWire default audio between the TV (Sonos) and this machine
#   tv-screen headless [on|off|toggle] [--mode WxH@Hz] [--pos POS] [--scale S]
#                              just add/remove the Hyprland virtual monitor `TV` without Sunshine
#   tv-screen status [--json]  current state: off, extend or mirror, and whether Moonlight is connected
#   tv-screen setup            the one-time setup, guided: checks each piece (Sunshine, the TV,
#                              Moonlight, LG's Developer Mode, the pairing), says what to do next,
#                              and does the safe steps after a yes; run it again any time
#   tv-screen pair [--web]     pair Moonlight on the TV: Beam opens it, you type the PIN the TV
#                              shows, and Beam gives it to Sunshine (--web: Sunshine's own page)
#
# Defaults (override in ~/.config/beam/config or the environment):
#   TV_SCREEN_MODE=3840x2160@60   TV_SCREEN_POS=auto-right   TV_SCREEN_SCALE=2
#   TV_SCREEN_AUDIO=tv            (tv streams audio to Moonlight/Sonos; local keeps laptop speakers)
#   TV_SCREEN_LAYOUT=extend       (or mirror)
set -euo pipefail

BEAM_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/beam"
CONF="$BEAM_DIR/config"
LEARNED="${XDG_STATE_HOME:-$HOME/.local/state}/beam/learned"
SHARE="$(dirname "$(readlink -f "$0")")/../share/beam"
SETTINGS=(python3 -B "$SHARE/tvcommon.py")
env_tv="${BEAM_TV:-}"
env_smode="${TV_SCREEN_MODE:-}" env_spos="${TV_SCREEN_POS:-}" env_sscale="${TV_SCREEN_SCALE:-}"
env_saudio="${TV_SCREEN_AUDIO:-}" env_slayout="${TV_SCREEN_LAYOUT:-}"
# shellcheck source=/dev/null
if [[ -f $LEARNED ]]; then source "$LEARNED"; fi
# shellcheck source=/dev/null
if [[ -f $CONF ]]; then source "$CONF"; fi
# The TV to stream to: BEAM_TV (a name, from `beam -t` or the environment), else the default
resolved="$("${SETTINGS[@]}" env --tv "$env_tv")" || exit 2
eval "$resolved"
export BEAM_TV
TV_SCREEN_MODE="${env_smode:-${TV_SCREEN_MODE:-3840x2160@60}}"
TV_SCREEN_POS="${env_spos:-${TV_SCREEN_POS:-auto-right}}"
TV_SCREEN_SCALE="${env_sscale:-${TV_SCREEN_SCALE:-2}}"
TV_SCREEN_AUDIO="${env_saudio:-${TV_SCREEN_AUDIO:-tv}}"
TV_SCREEN_LAYOUT="${env_slayout:-${TV_SCREEN_LAYOUT:-extend}}"

RUNTIME="${XDG_RUNTIME_DIR:-/tmp/tv-screen-$UID}/tv-screen"
OUT_FILE="$RUNTIME/output"
PREV_SINK_FILE="$RUNTIME/prev-sink"
AUDIO_FILE="$RUNTIME/audio"       # tv | local: while streaming, and the default for the next `on`
PREV_APP_FILE="$RUNTIME/tv-app"   # what the TV showed before Moonlight, to go back to on `off`
LAYOUT_FILE="$RUNTIME/layout"     # extend | mirror, while streaming
STREAM_OUT_FILE="$RUNTIME/stream-output"  # the monitor Sunshine captures
USER_SUNSHINE_FILE="$RUNTIME/user-sunshine"  # the user's own Sunshine units we stopped, to start again on `off`
SUNSHINE_UNIT="tv-sunshine"
SUNSHINE_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/sunshine"
SUNSHINE_LOG="$SUNSHINE_DIR/sunshine.log"
# The TV's own commands, and Moonlight there: the webOS port on LG (beam tv, as cast runs
# it), Moonlight for Android TV
case "${BEAM_TV_KIND:-lg}" in
  androidtv) TV_TOOL=(androidtv) MOONLIGHT_APP="com.limelight" ;;
  *)         TV_TOOL=(beam tv) MOONLIGHT_APP="com.limelight.webos" ;;
esac
# beam tv close goes back to what Beam opened Moonlight over; tv-screen puts that back itself
CLOSE_HOME=()
[[ ${TV_TOOL[0]} == androidtv ]] || CLOSE_HOME=(--home)
STREAM_APP="Desktop"   # the one app tv-screen gives Sunshine, which Moonlight opens by itself

die() {
  echo "tv-screen: $*" >&2
  # Under beam, the reason goes on its command's line in beam's log (beam logs)
  # (a file only you can read; beam redacts it as it reads it, and removes it)
  if [[ -n ${BEAM_ERRFILE:-} ]]; then (umask 077; printf '%s\n' "$*" >"$BEAM_ERRFILE") 2>/dev/null || true; fi
  exit 1
}
# The runtime folder holds what `off` acts on (the output to remove, the sink and TV app to
# go back to), so it must be this user's alone. Without XDG_RUNTIME_DIR it's under /tmp,
# where another user could have made it first: refuse a link, someone else's folder, or
# one others can write to.
private_dir() {
  mkdir -m 700 "$1" 2>/dev/null || true   # one level: its parent is XDG_RUNTIME_DIR or the /tmp folder made just before
  [[ -d $1 && ! -L $1 && -O $1 ]] || die "won't use $1: it isn't a folder of yours. Remove it, or set XDG_RUNTIME_DIR."
  local mode; mode=$(stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1")   # GNU, else BSD (macOS)
  (( (8#$mode & 8#022) == 0 )) || die "won't use $1: other users can write to it. Remove it, or set XDG_RUNTIME_DIR."
  (( (8#$mode & 8#077) == 0 )) || chmod 700 "$1"
}
if [[ -z ${XDG_RUNTIME_DIR:-} ]]; then private_dir "/tmp/tv-screen-$UID"; fi
private_dir "$RUNTIME"
usage() { sed -n '2,/^set -euo/{/^set -euo/d;s/^# \{0,1\}//;p;}' "$0"; }

# Allow running from an SSH session into the machine while Hyprland is up locally.
# A crashed Hyprland leaves its instance dir and socket behind, so take the newest
# instance that answers, else the newest with a socket.
ensure_hypr_env() {
  if [[ -z ${HYPRLAND_INSTANCE_SIGNATURE:-} && -n ${XDG_RUNTIME_DIR:-} && -d $XDG_RUNTIME_DIR/hypr ]]; then
    local sig fallback=""
    while read -r _ sig; do
      [[ -S $XDG_RUNTIME_DIR/hypr/$sig/.socket.sock ]] || continue
      [[ -n $fallback ]] || fallback="$sig"
      if command -v hyprctl >/dev/null &&
        HYPRLAND_INSTANCE_SIGNATURE="$sig" timeout 2 hyprctl version >/dev/null 2>&1; then
        fallback="$sig"
        break
      fi
    done < <(find "$XDG_RUNTIME_DIR/hypr" -mindepth 1 -maxdepth 1 -type d -printf '%T@ %f\n' 2>/dev/null | sort -rn)
    if [[ -n $fallback ]]; then export HYPRLAND_INSTANCE_SIGNATURE="$fallback"; fi
  fi
  if [[ -z ${WAYLAND_DISPLAY:-} && -n ${XDG_RUNTIME_DIR:-} ]]; then
    local wl
    for wl in "$XDG_RUNTIME_DIR"/wayland-*; do
      if [[ -S $wl ]]; then
        export WAYLAND_DISPLAY="${wl##*/}"
        break
      fi
    done
  fi
}

require_hypr() {
  command -v hyprctl >/dev/null || die "hyprctl not found (needs Hyprland)"
  ensure_hypr_env
  hyprctl monitors >/dev/null 2>&1 || die "can't reach Hyprland"
}

monitors_list() {
  ensure_hypr_env
  hyprctl -j monitors all 2>/dev/null | jq -r '.[].name' 2>/dev/null || true
}

active_output() {
  local want="" all
  if [[ -f $OUT_FILE ]]; then want="$(<"$OUT_FILE")"; fi
  all="$(monitors_list)"
  if [[ -n $want ]] && grep -qxF "$want" <<<"$all"; then
    echo "$want"
  elif grep -qxF "TV" <<<"$all"; then
    echo "TV"
  fi
}

has_hyprmoncfg_profile() {
  local out="$1" dir="${XDG_CONFIG_HOME:-$HOME/.config}/hyprmoncfg/profiles" f
  [[ -d $dir ]] || return 1
  for f in "$dir"/*.json; do
    [[ -f $f ]] || continue
    grep -qF "\"$out\"" "$f" && return 0
  done
  return 1
}

ensure_headless() {
  local mode="$1" pos="$2" scale="$3" before after out="" i
  require_hypr
  mkdir -p "$RUNTIME"
  out="$(active_output)"
  if [[ -z $out ]]; then
    before="$(monitors_list)"
    hyprctl output create headless TV >/dev/null
    for ((i = 0; i < 25; i++)); do
      after="$(monitors_list)"
      out="$(LC_ALL=C comm -13 <(LC_ALL=C sort -u <<<"$before") <(LC_ALL=C sort -u <<<"$after") | head -1)"
      if [[ -z $out ]] && grep -qxF "TV" <<<"$after"; then out="TV"; fi
      if [[ -n $out ]]; then break; fi
      sleep 0.1
    done
    [[ -n $out ]] || die "Hyprland didn't create a headless output"
  fi
  echo "$out" >"$OUT_FILE"
  # Let hyprmoncfg's hotplug handler settle first; only apply the default layout when
  # the user hasn't saved a hyprmoncfg profile for the TV output.
  sleep 0.35
  if ! has_hyprmoncfg_profile "$out"; then
    apply_monitor "$out" "$mode" "$pos" "$scale"
  fi
  echo "$out"
}

monitor_size() { # "WxH" of a monitor as Hyprland runs it
  hyprctl -j monitors all 2>/dev/null | jq -r --arg o "$1" '.[] | select(.name == $o) | "\(.width)x\(.height)"'
}

# hyprctl keyword only works with a hyprlang config; Hyprland run from a Lua config
# (Omarchy's default since Hyprland 0.55) takes monitor rules through eval instead.
set_monitor_rule() {
  local out="$1" mode="$2" pos="$3" scale="$4" reply v
  for v in "$out" "$mode" "$pos"; do
    [[ $v =~ ^[A-Za-z0-9x@.,-]+$ ]] || die "not a valid monitor name, mode or position: '$v'"
  done
  reply="$(hyprctl keyword monitor "$out,$mode,$pos,$scale" 2>&1)" || true
  if [[ $reply != ok ]]; then
    [[ $scale =~ ^[0-9]+(\.[0-9]+)?$ ]] ||
      die "--scale must be a number (like 2 or 1.5) with a Lua Hyprland config, not '$scale'"
    reply="$(hyprctl eval "hl.monitor({ output = \"$out\", mode = \"$mode\", position = \"$pos\", scale = $scale })" 2>&1)" || true
  fi
  [[ $reply == ok ]]
}

# A monitor daemon (hyprmoncfg) can re-apply a layout it saved for this output just
# after it appears, so check the mode took and set it again once if not.
apply_monitor() {
  local out="$1" mode="$2" pos="$3" scale="$4" want="${2%%@*}" i
  for i in 1 2; do
    if ! set_monitor_rule "$out" "$mode" "$pos" "$scale"; then
      echo "tv-screen: Hyprland refused the mode $mode for $out" >&2
      return 0
    fi
    sleep 0.6
    [[ $(monitor_size "$out") == "$want" ]] && return 0
  done
  echo "tv-screen: $out runs at $(monitor_size "$out"), not $want; something else (a monitor profile?) sets it" >&2
}

# The monitor to mirror: the focused one that isn't the virtual TV, else the first such.
mirror_source() {
  hyprctl -j monitors 2>/dev/null | jq -r '([.[] | select(.name != "TV" and .focused)] + [.[] | select(.name != "TV")])[0].name // empty'
}

remove_headless() {
  local out
  ensure_hypr_env
  out="$(active_output)"
  if [[ -n $out ]]; then
    hyprctl output remove "$out" >/dev/null 2>&1 || true
  fi
  rm -f "$OUT_FILE"
}

write_sunshine_conf() {
  local out="$1" audio="${2:-tv}" dir="$SUNSHINE_DIR"
  mkdir -p "$dir"
  local base="$dir/sunshine.conf" conf="$dir/tv-screen.conf" apps="$dir/tv-screen-apps.json" stream_audio="enabled"
  [[ $audio == local ]] && stream_audio="disabled"
  # One app with no image, so its id is predictable and Moonlight can be told to open it
  printf '{"env": {}, "apps": [{"name": "%s"}]}\n' "$STREAM_APP" >"$apps"
  {
    echo "# Generated by tv-screen; persistent settings in sunshine.conf are preserved."
    if [[ -f $base ]]; then
      grep -Ev '^[[:space:]]*(capture|output_name|sunshine_name|stream_audio|file_apps|log_path)[[:space:]]*=' "$base" || true
    fi
    echo "sunshine_name = $(hostname -s)"
    echo "log_path = $SUNSHINE_LOG"   # stream_connected reads it, so not a log_path of the user's
    echo "capture = wlr"
    echo "output_name = $out"
    echo "stream_audio = $stream_audio"
    echo "file_apps = $apps"
  } >"$conf"
  echo "$conf"
}

# Sunshine's id for an app without an image: CRC32 of its name as a positive 32-bit int.
stream_app_id() {
  python3 -c 'import sys, zlib; v = zlib.crc32(sys.argv[1].encode()); print(abs(v - 2**32 if v >= 2**31 else v))' "$STREAM_APP"
}

sunshine_uuid() {
  jq -r '.root.uniqueid // .uniqueid // empty' "$SUNSHINE_DIR/sunshine_state.json" 2>/dev/null || true
}

# Sunshine starts a fresh log each run; its last CLIENT line says whether Moonlight is connected.
stream_connected() {
  sunshine_running || return 1
  [[ $(grep -oE 'CLIENT (CONNECTED|DISCONNECTED)' "$SUNSHINE_LOG" 2>/dev/null | tail -1) == "CLIENT CONNECTED" ]]
}

# Sunshine tests every encoder before it listens; a Moonlight that connects sooner says "Offline".
wait_sunshine_ready() {
  local i
  for ((i = 0; i < 60; i++)); do
    ss -ltnH 'sport = :47989' 2>/dev/null | grep -q . && return 0
    sleep 0.25
  done
  echo "tv-screen: Sunshine isn't listening yet (see: journalctl --user -u $SUNSHINE_UNIT)" >&2
}

# The user's own Sunshine services, which hold the ports ours needs
USER_SUNSHINE_UNITS=(sunshine.service app-dev.lizardbyte.app.Sunshine.service)

tv_sunshine_gone() { [[ $(systemctl --user show "$SUNSHINE_UNIT.service" -p LoadState --value 2>/dev/null) == not-found ]]; }

# Stop our Sunshine (and, unless given "ours", the user's own, noting which ran so `off`
# starts them again). Fails if our transient unit is still loaded, since systemd-run can't
# start it again until systemd collects it.
stop_sunshine() {
  local which="${1:-all}" unit i
  # Sunshine takes ~10s to stop while a client is connected; disconnecting it first is instant
  if stream_connected && tv_controllable; then
    timeout 12 "${TV_TOOL[@]}" close "${CLOSE_HOME[@]}" "$MOONLIGHT_APP" >/dev/null 2>&1 || true
  fi
  if [[ $which != ours ]]; then
    for unit in "${USER_SUNSHINE_UNITS[@]}"; do
      systemctl --user is-active -q "$unit" 2>/dev/null || continue
      mkdir -p "$RUNTIME"
      grep -qxF "$unit" "$USER_SUNSHINE_FILE" 2>/dev/null || echo "$unit" >>"$USER_SUNSHINE_FILE"
      # One at a time: systemctl stops nothing when any unit named doesn't exist
      systemctl --user stop "$unit" 2>/dev/null || true
    done
  fi
  for _ in 1 2; do
    systemctl --user stop "$SUNSHINE_UNIT.service" 2>/dev/null || true
    systemctl --user reset-failed "$SUNSHINE_UNIT.service" 2>/dev/null || true
    # The transient unit is only gone once systemd collects it; systemd-run fails until then
    for ((i = 0; i < 40; i++)); do
      tv_sunshine_gone && return 0
      sleep 0.1
    done
  done
  echo "tv-screen: $SUNSHINE_UNIT.service didn't stop (see: systemctl --user status $SUNSHINE_UNIT)" >&2
  return 1
}

# Start again the user's own Sunshine services that stop_sunshine stopped. One that won't
# start stays on the list, so the next `off` tries it again.
restart_user_sunshine() {
  local unit failed=()
  [[ -f $USER_SUNSHINE_FILE ]] || return 0
  while read -r unit; do
    [[ -n $unit ]] || continue
    if ! systemctl --user start "$unit" 2>/dev/null </dev/null; then
      echo "tv-screen: couldn't start $unit again" >&2
      failed+=("$unit")
    fi
  done <"$USER_SUNSHINE_FILE"
  if ((${#failed[@]})); then
    printf '%s\n' "${failed[@]}" >"$USER_SUNSHINE_FILE"
  else
    rm -f "$USER_SUNSHINE_FILE"
  fi
}

start_sunshine() {
  local conf="$1"
  stop_sunshine || return 1
  systemd-run --user --unit="$SUNSHINE_UNIT" --collect \
    --property=Restart=on-failure --property=RestartSec=2 \
    sunshine "$conf" >/dev/null
}

has_pactl() { command -v pactl >/dev/null 2>&1 && pactl info >/dev/null 2>&1; }

default_sink() { pactl get-default-sink 2>/dev/null || true; }

sunshine_sink() {
  pactl list short sinks 2>/dev/null | awk '$2 ~ /^sink-sunshine-/ { print $2; exit }'
}

first_local_sink() {
  pactl list short sinks 2>/dev/null | awk '$2 !~ /^sink-sunshine-/ { print $2; exit }'
}

move_streams_to() {
  local target="$1" id
  [[ -n $target ]] || return 0
  while read -r id _; do
    if [[ -n $id ]]; then pactl move-sink-input "$id" "$target" >/dev/null 2>&1 || true; fi
  done < <(pactl list short sink-inputs 2>/dev/null || true)
}

# Remember the laptop's normal audio sink before Sunshine creates sink-sunshine-stereo
# so `tv-screen off` (or `tv-screen audio local`) never leaves audio stranded on a null sink.
save_local_sink() {
  has_pactl || return 0
  mkdir -p "$RUNTIME"
  local cur
  cur="$(default_sink)"
  if [[ -n $cur && $cur != sink-sunshine-* ]]; then
    echo "$cur" >"$PREV_SINK_FILE"
  elif [[ ! -f $PREV_SINK_FILE ]]; then
    cur="$(first_local_sink)"
    [[ -n $cur ]] && echo "$cur" >"$PREV_SINK_FILE"
  fi
}

restore_local_audio() {
  local unload="${1:-false}" target="" id
  has_pactl || { [[ $unload == true ]] && rm -f "$PREV_SINK_FILE" "$AUDIO_FILE"; return 0; }
  if [[ -f $PREV_SINK_FILE ]]; then
    target="$(<"$PREV_SINK_FILE")"
  fi
  if [[ -z $target ]] || ! pactl list short sinks 2>/dev/null | awk '{print $2}' | grep -qxF "$target"; then
    target="$(first_local_sink)"
  fi
  if [[ -n $target ]]; then
    pactl set-default-sink "$target" >/dev/null 2>&1 || true
    move_streams_to "$target"
  fi
  if [[ $unload == true ]]; then
    while read -r id _; do
      if [[ -n $id ]]; then pactl unload-module "$id" >/dev/null 2>&1 || true; fi
    done < <(pactl list short modules 2>/dev/null | awk '$2 == "module-null-sink" && $0 ~ /sink_name=sink-sunshine-/' || true)
    rm -f "$PREV_SINK_FILE" "$AUDIO_FILE"
  fi
}

current_audio_mode() {
  if has_pactl && [[ $(default_sink) == sink-sunshine-* ]]; then
    echo "tv"
  elif [[ -f $AUDIO_FILE ]]; then
    cat "$AUDIO_FILE"
  else
    echo "$TV_SCREEN_AUDIO"
  fi
}

# Whether the TV's `status` output says it's on. Only its power line counts: an Android TV
# also says what plays, and a title like "Standby Me" mustn't read as standby.
status_says_on() {
  local st="$1" power
  [[ -n $st ]] || return 1
  power="$(sed -n 's/^power:[[:space:]]*//p' <<<"$st" | head -n 1)"
  [[ -n $power ]] || power="$st"
  [[ ! $power =~ [Ss]tandby|[Ss]uspend|[Oo]ff$ ]]
}

ensure_tv_awake() {
  tv_controllable || return 0
  local st end=$((SECONDS + 35)) rc=0 errf err
  # Its errors apart (only what it printed says whether the TV is on): Beam without
  # beam-core can't reach an LG TV at all, which waiting on the TV wouldn't fix; say so
  # (beam's own words, with the fix) and stop
  errf="$(mktemp)"
  st="$("${TV_TOOL[@]}" status 2>"$errf")" || rc=$?
  err="$(<"$errf")"
  rm -f -- "$errf"
  if ((rc != 0)) && [[ $err == *"beam-core, which isn't installed"* ]]; then
    die "$(grep -m1 "beam-core, which isn't installed" <<<"$err")"
  fi
  if status_says_on "$st"; then
    return 0
  fi
  "${TV_TOOL[@]}" on >/dev/null 2>&1 || true
  echo "waiting for the TV..."
  until st="$("${TV_TOOL[@]}" status 2>/dev/null)" && status_says_on "$st"; do
    if ((SECONDS >= end)); then
      echo "tv-screen: TV didn't answer yet; trying anyway" >&2
      return 0
    fi
    sleep 2
  done
}

# An LG or Android TV, whose tool can wake it and open Moonlight on it
tv_controllable() {
  case "${BEAM_TV_KIND:-lg}" in lg|androidtv) ;; *) return 1 ;; esac
  command -v "${TV_TOOL[0]}" >/dev/null
}

# Moonlight on an Android TV. With network debugging it opens straight into the stream (its
# launcher-shortcut activity, given Sunshine's ID); without, it opens and you pick the
# computer. 0 when it's on its way into the stream, 1 when it's left to you (said why), 2
# when it didn't open.
open_android_moonlight() {
  local uuid="$1" out
  local -a host=()
  if [[ -n $uuid ]]; then host=("$uuid" "$(stream_app_id)"); fi
  if ! out="$(androidtv moonlight "${host[@]}" 2>&1)"; then
    echo "${out##*$'\n'}"
    echo "Install Moonlight on the TV from Google Play (Moonlight Game Streaming), then pair once: beam screen pair"
    return 2
  fi
  [[ $out == *"into the stream"* ]] && return 0
  echo "Moonlight opened on the TV: pick this computer, then Desktop (the first time: beam screen pair)."
  echo "With network debugging (beam tv adb setup) it goes straight into the stream."
  return 1
}

# Open Moonlight on the TV straight into the stream. Moonlight only reads its launch
# parameters when it starts, so one left open (on its "Offline" page after the last
# stream, say) is closed first; one already streaming is left alone.
launch_tv_moonlight() {
  tv_controllable || return 0
  ensure_tv_awake
  local fg uuid params=()
  fg="$("${TV_TOOL[@]}" foreground 2>/dev/null || true)"
  if [[ $fg == "$MOONLIGHT_APP" ]] && stream_connected; then
    echo "Moonlight is already streaming"
    return 0
  fi
  if [[ -n $fg && $fg != "$MOONLIGHT_APP" ]]; then
    echo "$fg" >"$PREV_APP_FILE"
  fi
  uuid="$(sunshine_uuid)"
  if [[ ${TV_TOOL[0]} == androidtv ]]; then
    wait_sunshine_ready
    open_android_moonlight "$uuid" || return 0
  else
    # webOS keeps apps running in the background after you switch away, so close Moonlight
    # even when it isn't on screen; otherwise it comes back where it was, ignoring the params.
    "${TV_TOOL[@]}" close --home "$MOONLIGHT_APP" >/dev/null 2>&1 || true
    sleep 1
    if [[ -n $uuid ]]; then
      params=(--params "{\"host_uuid\": \"$uuid\", \"host_app_id\": $(stream_app_id)}")
    fi
    wait_sunshine_ready
    if ! "${TV_TOOL[@]}" app "$MOONLIGHT_APP" "${params[@]}" >/dev/null 2>&1; then
      echo "Install Moonlight on the TV with 'beam devmode gui', then pair once: beam screen pair (beam screen setup checks it all)"
      return 0
    fi
  fi
  if [[ -z $uuid ]]; then
    echo "Moonlight opened on the TV; pair it once (beam screen pair) and it will connect by itself after that"
    return 0
  fi
  local i
  for ((i = 0; i < 40; i++)); do
    if stream_connected; then
      echo "streaming to the TV"
      return 0
    fi
    sleep 0.5
  done
  echo "Moonlight opened on the TV but hasn't connected yet; if it shows Offline, check the firewall (beam firewall)"
}

# Put back what the TV showed before the stream, instead of leaving Moonlight's Offline page.
restore_tv_app() {
  tv_controllable || return 0
  local fg prev=""
  fg="$(timeout 12 "${TV_TOOL[@]}" foreground 2>/dev/null || true)"
  [[ $fg == "$MOONLIGHT_APP" ]] || return 0
  [[ -f $PREV_APP_FILE ]] && prev="$(<"$PREV_APP_FILE")"
  timeout 12 "${TV_TOOL[@]}" close "${CLOSE_HOME[@]}" "$MOONLIGHT_APP" >/dev/null 2>&1 || true
  if [[ -n $prev && $prev != "$MOONLIGHT_APP" ]]; then
    timeout 12 "${TV_TOOL[@]}" app "$prev" >/dev/null 2>&1 || true
  elif [[ ${TV_TOOL[0]} == androidtv ]]; then
    timeout 12 androidtv key HOME >/dev/null 2>&1 || true
  fi
}

sunshine_running() { systemctl --user is-active -q "$SUNSHINE_UNIT.service" 2>/dev/null; }

# Undo a half-done `on`: an error or Ctrl-C after the virtual TV monitor appeared but
# before Sunshine runs would leave an invisible 4K monitor and the audio moved.
ON_CREATES_OUT=false
rollback_on() {
  local rc=$?
  trap - EXIT INT TERM
  set +e
  ((rc)) || exit 0
  echo "tv-screen: couldn't start the wireless screen; undoing" >&2
  # A Sunshine that started before the signal came is streaming the new monitor: keep it,
  # and the files that say what to undo, for `off`
  if ! sunshine_running; then
    if [[ $ON_CREATES_OUT == true ]]; then remove_headless; fi
    rm -f "$RUNTIME/sunshine.conf.running" "$LAYOUT_FILE" "$STREAM_OUT_FILE"
    restore_local_audio false
    restart_user_sunshine
  fi
  exit "$rc"
}

cmd_on() {
  local mode="$TV_SCREEN_MODE" pos="$TV_SCREEN_POS" scale="$TV_SCREEN_SCALE" audio="$TV_SCREEN_AUDIO" layout="$TV_SCREEN_LAYOUT"
  # `tv-screen audio tv|local` while off sets the audio for this `on`; the flags still win
  if [[ -f $AUDIO_FILE ]]; then
    case "$(<"$AUDIO_FILE")" in tv) audio="tv" ;; local) audio="local" ;; esac
  fi
  while (($#)); do
    case "$1" in
      --extend)   layout="extend"; shift ;;
      --mirror)   layout="mirror"; shift ;;
      --audio)    audio="tv"; shift ;;
      --no-audio) audio="local"; shift ;;
      --mode)     [[ $# -ge 2 ]] || die "--mode needs WxH@Hz"; mode="$2"; shift 2 ;;
      --pos)      [[ $# -ge 2 ]] || die "--pos needs a position"; pos="$2"; shift 2 ;;
      --scale)    [[ $# -ge 2 ]] || die "--scale needs a number"; scale="$2"; shift 2 ;;
      *) die "unknown option '$1' (see: tv-screen --help)" ;;
    esac
  done
  [[ $audio == tv || $audio == local ]] || die "TV_SCREEN_AUDIO must be tv or local, not '$audio'"
  [[ $layout == extend || $layout == mirror ]] || die "TV_SCREEN_LAYOUT must be extend or mirror, not '$layout'"
  command -v sunshine >/dev/null || die "sunshine isn't installed"
  local out conf
  # EXIT covers both set -e and die (ERR isn't seen inside functions or $(...)); INT and TERM exit into it
  if [[ $layout == extend && -z $(active_output) ]]; then ON_CREATES_OUT=true; fi
  trap rollback_on EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  save_local_sink
  if [[ $layout == mirror ]]; then
    require_hypr
    remove_headless
    out="$(mirror_source)"
    [[ -n $out ]] || die "no monitor to mirror"
  else
    out="$(ensure_headless "$mode" "$pos" "$scale")"
  fi
  mkdir -p "$RUNTIME"
  echo "$audio" >"$AUDIO_FILE"
  echo "$layout" >"$LAYOUT_FILE"
  echo "$out" >"$STREAM_OUT_FILE"
  conf="$(write_sunshine_conf "$out" "$audio")"
  if [[ $audio == local ]]; then
    restore_local_audio false
  fi
  # Restarting a Sunshine that's already streaming would drop the stream for nothing
  if ! stream_connected || ! cmp -s "$conf" "$RUNTIME/sunshine.conf.running"; then
    start_sunshine "$conf"
    cp "$conf" "$RUNTIME/sunshine.conf.running"
  fi
  trap - EXIT INT TERM  # Sunshine runs: from here on, `off` is the way back
  if [[ $layout == mirror ]]; then
    echo "mirroring $out ($(monitor_size "$out")) to the TV, audio: $audio"
  else
    echo "TV is an extra screen: $out ($(monitor_size "$out"), scale $scale) beside your display, audio: $audio"
  fi
  launch_tv_moonlight
}

cmd_off() {
  # Close Moonlight first: Sunshine takes ~10s to stop while a client is still connected
  restore_tv_app
  rm -f "$PREV_APP_FILE"
  stop_sunshine ours || true
  rm -f "$RUNTIME/sunshine.conf.running" "$LAYOUT_FILE" "$STREAM_OUT_FILE"
  restore_local_audio true
  remove_headless
  restart_user_sunshine
  echo "wireless screen off"
}

cmd_audio() {
  local target="${1:-toggle}" cur sink out conf
  cur="$(current_audio_mode)"
  case "$target" in
    toggle) if [[ $cur == tv ]]; then target="local"; else target="tv"; fi ;;
    tv|on)  target="tv" ;;
    local|off) target="local" ;;
    *) die "usage: tv-screen audio [tv|local|toggle]" ;;
  esac
  mkdir -p "$RUNTIME"
  echo "$target" >"$AUDIO_FILE"
  if [[ $target == local ]]; then
    restore_local_audio false
    echo "audio routed to local speakers"
    return
  fi
  save_local_sink
  if has_pactl; then
    sink="$(sunshine_sink)"
    if [[ -n $sink ]]; then
      pactl set-default-sink "$sink" >/dev/null 2>&1 || true
      move_streams_to "$sink"
      echo "audio routed to TV ($sink)"
      return
    fi
  fi
  if sunshine_running; then
    out="$(cat "$STREAM_OUT_FILE" 2>/dev/null || active_output)"
    if [[ -n $out ]] && grep -q '^stream_audio = disabled' "$SUNSHINE_DIR/tv-screen.conf" 2>/dev/null; then
      # Sunshine reads stream_audio at start: restart it, then bring Moonlight back
      conf="$(write_sunshine_conf "$out" tv)"
      start_sunshine "$conf"
      cp "$conf" "$RUNTIME/sunshine.conf.running"
      launch_tv_moonlight
    fi
    if stream_connected; then echo "audio routed to TV"; else echo "audio set to TV (switches once Moonlight connects)"; fi
  else
    echo "audio default set to TV for next 'tv-screen on'"
  fi
}

cmd_headless() {
  local action="toggle" mode="$TV_SCREEN_MODE" pos="$TV_SCREEN_POS" scale="$TV_SCREEN_SCALE"
  while (($#)); do
    case "$1" in
      on|off|toggle) action="$1"; shift ;;
      --mode)  [[ $# -ge 2 ]] || die "--mode needs WxH@Hz"; mode="$2"; shift 2 ;;
      --pos)   [[ $# -ge 2 ]] || die "--pos needs a position"; pos="$2"; shift 2 ;;
      --scale) [[ $# -ge 2 ]] || die "--scale needs a number"; scale="$2"; shift 2 ;;
      *) die "unknown option '$1' (see: tv-screen --help)" ;;
    esac
  done
  if [[ $action == toggle ]]; then
    if [[ -n $(active_output) ]]; then action="off"; else action="on"; fi
  fi
  if [[ $action == off ]]; then
    cmd_off
  else
    local out
    out="$(ensure_headless "$mode" "$pos" "$scale")"
    echo "virtual screen $out active ($mode, scale $scale) — run 'beam headless' again or 'beam screen off' to remove it"
  fi
}

cmd_status() {
  local out sun=false active=false mode="" audio streaming=false layout=""
  out="$(active_output)"
  audio="$(current_audio_mode)"
  if sunshine_running; then sun=true; fi
  if stream_connected; then streaming=true; fi
  if $sun; then
    mode="sunshine"
    active=true
    layout="$(cat "$LAYOUT_FILE" 2>/dev/null || echo extend)"
    out="$(cat "$STREAM_OUT_FILE" 2>/dev/null || echo "$out")"
  elif [[ -n $out ]]; then
    mode="headless"
    active=true
  fi
  if [[ ${1:-} == --json ]]; then
    jq -n \
      --arg out "$out" --arg mode "$mode" --arg audio "$audio" --arg layout "$layout" \
      --argjson active "$active" --argjson sunshine "$sun" --argjson streaming "$streaming" \
      '{active: $active, mode: $mode, layout: $layout, output: $out, sunshine: $sunshine, streaming: $streaming, audio: $audio}'
    return
  fi
  if ! $active; then
    echo "screen:  off"
  elif $sun; then
    local what="extra screen $out"
    [[ $layout == mirror ]] && what="mirroring $out"
    echo "screen:  $what, $($streaming && echo streaming || echo "waiting for Moonlight"), audio: $audio"
  else
    echo "screen:  virtual monitor $out only (not streaming)"
  fi
}

# The guided setup and pairing from the terminal, in screensetup.py
cmd_setup() {
  [[ $# -eq 0 ]] || die "usage: tv-screen setup"
  exec python3 -B "$SHARE/screensetup.py" setup
}

cmd_pair() {
  case "${1:-}" in
    "") exec python3 -B "$SHARE/screensetup.py" pair ;;
    --web) ;;
    *) die "usage: tv-screen pair [--web]" ;;
  esac
  ensure_hypr_env
  xdg-open "https://localhost:47990" >/dev/null 2>&1 &
  echo "opened https://localhost:47990 (accept the self-signed certificate to pair Moonlight)"
}

main() {
  local cmd="${1:-on}"
  shift || true
  case "$cmd" in
    -h|--help|help) usage ;;
    on)       cmd_on "$@" ;;
    extend)   cmd_on --extend "$@" ;;
    mirror)   cmd_on --mirror "$@" ;;
    off)      cmd_off ;;
    toggle)   if [[ -n $(active_output) ]] || sunshine_running; then cmd_off; else cmd_on "$@"; fi ;;
    audio)    cmd_audio "$@" ;;
    headless) cmd_headless "$@" ;;
    status)   cmd_status "$@" ;;
    setup)    cmd_setup "$@" ;;
    pair)     cmd_pair "$@" ;;
    --audio|--no-audio|--mode|--pos|--scale|--extend|--mirror) cmd_on "$cmd" "$@" ;;
    *) die "unknown command '$cmd' (see: tv-screen --help)" ;;
  esac
}

main "$@"
