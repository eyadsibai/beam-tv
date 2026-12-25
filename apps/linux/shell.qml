import QtQuick
import Quickshell
import Quickshell.Io
import qs.Rimokon

// Beam's remote app for Linux: the remote and the caster windows, run by Quickshell
// (qs -p <this folder>). `beam remote --window` and `beam cast --window` open it;
// the Omarchy bar plugin's Remote and Cast buttons run those.
//
// One copy runs at a time: Beam asks a running one to show a window (the IPC
// below), and starts one only when there's none. BEAM_WINDOW says which window a new
// one opens. It quits once both windows are closed.
ShellRoot {
  id: app

  // A package update must not reload the session and forget an accepted TV switch.
  Component.onCompleted: { Quickshell.watchFiles = false; remoteWhenKnown() }

  property bool remoteOpen: Quickshell.env("BEAM_WINDOW") !== "cast"
  property bool casterOpen: Quickshell.env("BEAM_WINDOW") === "cast"
  onRemoteOpenChanged: { quitIfDone(); if (!remoteOpen) remoteReady = false; else remoteWhenKnown() }
  // The remote opens at the size its controls need, and for a speaker that's known once beam has
  // answered: it waits for that, a second at most
  property bool remoteReady: false
  readonly property bool remoteKnown: media.speakerMode ? media.speakerSaid : media.target !== "" || media.loaded
  onRemoteKnownChanged: remoteWhenKnown()
  function remoteWhenKnown() { Qt.callLater(function() { if (app.remoteOpen && app.remoteKnown) app.remoteReady = true }) }
  Timer { interval: 1000; running: app.remoteOpen && !app.remoteReady; onTriggered: app.remoteReady = true }
  // The Remote was opened by a request for another TV, still unanswered: it starts nothing
  // for the TV the app is on (no pipe, no wake, no app list) until the answer
  property bool remoteHeld: false
  Connections {
    target: media
    // Closing a held Remote must not release it while its loader is unloading.
    // A new opening sets remoteHeld before activating the window.
    function onPendingSwitchChanged() { if (app.remoteOpen && !media.pendingSwitch) app.remoteHeld = false }
  }
  onCasterOpenChanged: quitIfDone()
  function quitIfDone() {
    if (remoteOpen || casterOpen || !media || media.pendingActions) return
    // A queued volume command can follow its predecessor, and a new IPC request
    // can reopen a window before this deferred callback. Recheck both.
    Qt.callLater(function() {
      if (!app.remoteOpen && !app.casterOpen && !media.pendingActions) Qt.quit()
    })
  }

  // A window is open the whole time this runs: poll fast, and follow casting
  Service {
    id: media
    fastPolling: true
    watchCast: true
    onPendingActionsChanged: app.quitIfDone()
    Component.onCompleted: refresh()
  }

  // The touchpad's speed, kept between openings. The bar plugin kept it in
  // eyad-beam-remote.json: read that one until this app has saved its own. beam says
  // which state folder is in use (BEAM_APP_STATE), as it can have either of two names.
  readonly property string stateHome: Quickshell.env("XDG_STATE_HOME") || (Quickshell.env("HOME") + "/.local/state")
  FileView {
    id: remoteState
    path: (Quickshell.env("BEAM_APP_STATE") || (app.stateHome + "/beam")) + "/remote.json"
    blockLoading: true
    printErrors: false
  }
  FileView {
    id: pluginState
    path: app.stateHome + "/eyad-beam-remote.json"
    blockLoading: true
    printErrors: false
  }
  property var remoteSaved: {
    try { return JSON.parse(remoteState.text()) } catch (e) {}
    try { return JSON.parse(pluginState.text()) } catch (e) {}
    return {}
  }
  function saveRemote(changes) {
    var next = Object.assign({}, remoteSaved, changes)
    remoteSaved = next
    remoteState.setText(JSON.stringify(next) + "\n")
  }

  LazyLoader {
    id: remoteLoader
    active: app.remoteOpen && app.remoteReady
    RemoteWindow {
      visible: true
      svc: media
      held: app.remoteHeld
      speed: app.remoteSaved.speed || 1
      onSpeedChanged: if (speed !== (app.remoteSaved.speed || 1)) app.saveRemote({ speed: speed })
      onOpenCasterRequested: app.casterOpen = true
      onCloseRequested: app.remoteOpen = false
    }
  }

  LazyLoader {
    id: casterLoader
    active: app.casterOpen
    CastWindow {
      visible: true
      svc: media
      onCloseRequested: app.casterOpen = false
    }
  }

  function show(window, hold) {
    if (window === "cast") casterOpen = true
    else {
      if (!remoteOpen) remoteHeld = hold === true
      remoteOpen = true
    }
  }

  function hide(window) {
    // Leave a held Remote held during unloading, then cancel its question.
    if (window === "cast") casterOpen = false
    else remoteOpen = false
    if (media.pendingSwitch && media.pendingSwitch.window === window) media.dropSwitch()
  }

  // qs -p <this folder> ipc call beam <function> [remote|cast]
  IpcHandler {
    target: "beam"
    function open(window: string): void { app.show(window) }
    function toggle(window: string): void {
      if (window === "cast" ? app.casterOpen : app.remoteOpen) app.hide(window)
      else app.show(window)
    }
    function close(): void { app.remoteOpen = false; app.casterOpen = false }
    // beam remote|cast --window with a TV named: a JSON request { v, id, window, toggle,
    // device: { type: "tv", name, kind } }, answered with { id, result, tv, from }. The
    // same TV (or none named) opens or raises the window; another TV opens it asking
    // whether to switch ("prompt"), and the app stays on its TV until that's accepted.
    // device.type "speaker" is the remote on a speaker, answered with "speaker" as well.
    // Toggle closes an open window even if the request names another TV.
    function request(text: string): string {
      var r
      try { r = JSON.parse(text) } catch (e) { return JSON.stringify({ error: "unreadable request" }) }
      if (!r || r.v !== 1 || typeof r.id !== "string" || !r.id ||
          (r.window !== "remote" && r.window !== "cast") ||
          !r.device || typeof r.device.name !== "string" ||
          r.device.type !== "tv" && !(r.device.type === "speaker" && r.window === "remote" && r.device.name) ||
          !/^[a-z0-9_]*$/.test(r.device.name))
        return JSON.stringify({ error: "invalid window request" })
      var window = r.window
      var device = r.device.name, speaker = r.device.type === "speaker"
      var wasOpen = window === "cast" ? app.casterOpen : app.remoteOpen
      var reply = function(result, extra) {
        media.noteRequest(String(r.id || ""), result)
        return JSON.stringify(Object.assign({ id: String(r.id || ""), result: result, tv: media.target, speaker: media.pickedSpeaker }, extra || {}))
      }
      // A toggle closes the open window before considering a different target.
      // Do not leave a question from that window behind (or accept a TV switch).
      if (r.toggle === true && wasOpen) {
        app.hide(window)
        if (device !== "" && !speaker && device === media.target) media.dropSwitch()
        return reply("closed")
      }
      // A remote on a speaker isn't on the app's TV, though the caster is. With no remote open
      // there's nobody to ask: it opens on the speaker, or back on the TV
      var onSpeaker = window === "remote" && media.speakerMode
      if (window === "remote" && !wasOpen) {
        if (speaker) media.selectSpeaker(device)
        else if (onSpeaker && device !== "" && device === media.target) media.switchTo(device)
        onSpeaker = media.speakerMode
      }
      if (speaker ? device !== media.pickedSpeaker : device !== "" && (onSpeaker || device !== media.target && media.target !== "")) {
        app.show(window, true)
        media.askSwitch(String(r.id || ""), window, device, speaker)
        return JSON.stringify({ id: String(r.id || ""), result: "prompt", tv: speaker ? "" : device, speaker: speaker ? device : "", from: media.pendingSwitch.from })
      }
      // Asked for what it is on: a switch still asked about is off
      if (device !== "") media.dropSwitch()
      // Not bound to a TV yet (none was set up when it started): take this one
      if (device !== "" && !speaker && media.target === "") media.switchTo(device)
      app.show(window)
      return reply(wasOpen ? "raised" : "opened")
    }
    // The answer to the switch the windows ask about: accept or decline it (the window's
    // buttons do the same). Says what became of it, "none" for a request no longer asked.
    function answer(id: string, accept: bool): string { return media.answerSwitch(id, accept) }
    // What's showing, as JSON: the windows and their titles, the language and which way it
    // runs, the theme's background, and whether the remote reached the TV (tests read it)
    function state(): string {
      var remote = remoteLoader.item, caster = casterLoader.item
      return JSON.stringify({
        windows: [remote ? "remote" : "", caster ? "cast" : ""].filter(function(w) { return w }),
        titles: [remote ? remote.title : "", caster ? caster.title : ""].filter(function(t) { return t }),
        language: I18n.language, rightToLeft: I18n.rightToLeft,
        omarchyTheme: Style.omarchy, background: String(Style.background),
        tv: String(media.tv.id || ""), connected: remote ? remote.pipe.connected : false,
        target: media.target, speaker: media.pickedSpeaker, label: media.targetLabel, pending: media.pendingSwitch ? media.pendingSwitch.to : "",
        pendingId: media.pendingSwitch ? media.pendingSwitch.id : "",
        requests: media.requests
      })
    }
  }
}
