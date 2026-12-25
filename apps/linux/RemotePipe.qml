import QtQuick
import Quickshell.Io

// The remote's `beam tv pipe`: the child that holds the connection to the TV while the remote is
// shown. It starts and ends here, comes back when it's lost, and moves to another TV. What it says
// of the TV is kept here too: whether it's there, on, and what it can do.
Process {
  id: pipe

  required property var remote   // the RemoteWindow it's for
  readonly property var svc: remote.svc
  readonly property var strings: remote.strings

  property bool connected: false
  onConnectedChanged: if (!connected) remote.endHold()
  property bool everConnected: false
  // What it said last on stderr while it went on (a key the TV refused), for a while
  property string keyError: ""
  property string pipeErrors: ""   // all it said there, for when it ends
  readonly property Timer keyErrorClear: Timer { interval: 5000; onTriggered: pipe.keyError = "" }
  property string error: ""

  // The TV-specific Info command is available on i only if the pipe reports support.
  // The on-screen Info button opens keyboard shortcuts for every TV.
  property bool tvInfo: true
  // "pointer": the touchpad moves the TV's pointer (LG). "dpad": the TV has none (Android
  // TV), so the pipe turns the same gestures into arrow keys, OK and rows; it says which.
  property string padKind: "pointer"
  property var holdKeys: []        // the keys this TV takes a long press of

  // The TV's power state, from the pipe. With Quick Start+ an off TV still
  // answers ("Active Standby", or "Suspend") but ignores the remote, so opening the
  // remote wakes it. In "Screen Off" the TV is on, the sound playing with the panel
  // dark (#131): it stays so, with a button that turns the screen back on.
  property string power: ""
  readonly property bool screenOff: power === "Screen Off"
  readonly property bool tvOff: power !== "" && power !== "Active" && !screenOff
  property bool waking: false     // a wake was sent since the remote opened
  // Whether to wake the TV is decided once per opening, on the first thing the TV says
  // (or the first failure to reach it). After that only the power switch wakes it, so
  // turning it off with the remote open keeps it off, and an unplugged TV isn't woken
  // again every time the remote retries.
  property bool wakeDecided: false
  function autoWake(needed) {
    if (wakeDecided) return
    wakeDecided = true
    if (needed && !waking && remote.visible) wakeTv()
  }
  function wakeTv() {
    if (!remote.onTv) return
    waking = true
    wakeGiveUp.restart()
    remote.run(svc.beam(["tv", "on"]))
    remote.send("wake")
  }
  // If it isn't up in 40 s (Wake-on-LAN off in the TV's settings, say), stop
  // claiming it's coming and offer the switch again.
  readonly property Timer wakeGiveUp: Timer { interval: 40000; onTriggered: pipe.waking = false }

  readonly property bool tvUp: connected && !tvOff
  function togglePower() { if (tvUp) svc.setTvPower(false); else wakeTv() }

  // ---- the child ----
  property string forTarget: "" // the actual child, even while its command binding changes
  readonly property bool live: remote.visible && !remote.held && remote.onTv
  property bool restarting: false
  onLiveChanged: {
    if (!live) { reconnect.stop(); pipe.running = false }
    else if (!restarting) { retrying = false; pipe.running = true }
  }
  // Opening the remote has a TV that isn't paired ask whether to pair, once: these tries don't
  property bool retrying: false
  readonly property var pipeEnvironment: retrying ? ({ BEAM_NO_PAIRING: "1" }) : ({})
  readonly property bool notPaired: svc.tv.paired === false && !connected
  readonly property Timer reconnect: Timer { interval: 3000; onTriggered: { pipe.retrying = true; if (pipe.live) pipe.running = true } }

  command: remote.svc.beam(["tv", "pipe"])
  environment: pipeEnvironment
  running: live
  stdinEnabled: true
  stdout: SplitParser {
    onRead: function(line) {
      if (pipe.forTarget !== svc.target || !live || !pipe.running) return
      try {
        let m = JSON.parse(line)
        if (m.ready) { rebinding = false; connected = true; everConnected = true; error = ""; padKind = m.pad || "pointer"; holdKeys = m.hold_keys || []; tvInfo = m.info !== false; remote.typing.syncText(remote.typing.box.text) }
        if (m.power !== undefined) {
          let wasDark = tvOff || screenOff
          power = m.power
          autoWake(tvOff)
          // Back on: a pointer socket opened in standby (or Screen Off) is dead, so start afresh
          if (wasDark && !tvOff && !screenOff) { waking = false; wakeGiveUp.stop(); restarting = true; pipe.running = false }
        }
        remote.typing.hear(m)
        // The TV's own volume, changed on the TV: never a linked speaker's
        if (m.volume !== undefined && connected && !rebinding) svc.applyTvVolume(m.volume, m.muted === true)
        if (m.playing !== undefined) remote.hearPlaying(m.playing)
      } catch (e) {}
    }
  }
  stderr: SplitParser {
    onRead: function(line) {
      if (pipe.forTarget !== svc.target) return
      pipeErrors = (pipeErrors + line + "\n").slice(-4000)
      // A command the TV refused, said as the pipe goes on: "<tool> pipe: key: <why>"
      let said = /^\S+ pipe: \S+: (.*)$/.exec(line)
      if (said) { keyError = said[1]; keyErrorClear.restart() }
    }
  }
  onRunningChanged: {
    if (running) { pipe.forTarget = svc.target; error = ""; pipeErrors = "" }
    else { connected = false; remote.typing.invalidateTyping(); svc.clearBarVolume() }
  }
  onExited: function(code) {
    if (pipe.forTarget !== svc.target || remote.speakerMode) {
      restarting = false
      if (live) pipe.running = true
      return
    }
    if (code !== 0) svc.logFailure(command, code, pipeErrors)
    connected = false
    remote.typing.pipeEnded()
    svc.clearBarVolume()
    tvInfo = true
    keyError = ""
    remote.playing = null
    if (code === 78) {
      // Settings migration needs the user. Do not attempt to wake or reconnect.
      restarting = false
      reconnect.stop()
      error = strings.t("service.migrationRequired")
      return
    }
    if (!svc.canControlTV) {
      restarting = false
      reconnect.stop()
      return
    }
    if (restarting) { restarting = false; retrying = true; if (live) pipe.running = true; return }
    if (code !== 0) {
      let lines = String(pipeErrors || "").trim().split("\n")
      error = lines[lines.length - 1] || strings.t("remote.lostTv")
      // Unreachable from the start: most likely off, so wake it (once)
      if (!everConnected && !notPaired) autoWake(true)
    }
    if (live) reconnect.restart()
  }

  // The app moved to another TV (a switch accepted): close the pipe to the old one, and take keys
  // again once the new pipe says it is ready. The new TV isn't woken: its power stays as it is.
  property bool rebinding: false
  function startOver() {
    rebinding = true
    retrying = false
    reconnect.stop()
    wakeGiveUp.stop()
    waking = false
    wakeDecided = true
    connected = false
    everConnected = false
    power = ""
    keyError = ""
    error = ""
    if (pipe.running) { restarting = true; pipe.running = false }
    else if (live) pipe.running = true
  }
  // Opened by a request for another TV: nothing goes out until it's answered, and no wake either way
  function waitForAnswer() { wakeDecided = true; rebinding = true }
}
