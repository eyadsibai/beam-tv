import QtQuick
import Quickshell
import Quickshell.Io
import qs.Beam

// Beam's remote app for Linux: the remote and the caster windows, run by Quickshell
// (qs -p <this folder>). `beam remote --window` and `beam cast --window` open it;
// the Omarchy bar plugin's Remote and Cast buttons run those.
//
// One copy runs at a time: Beam asks a running one to show a window (the IPC
// below), and starts one only when there's none. BEAM_WINDOW says which window a new
// one opens. It quits once both windows are closed.
ShellRoot {
  id: app

  property bool remoteOpen: Quickshell.env("BEAM_WINDOW") !== "cast"
  property bool casterOpen: Quickshell.env("BEAM_WINDOW") === "cast"
  onRemoteOpenChanged: quitIfDone()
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
  // eyad-beam-remote.json: read that one until this app has saved its own.
  readonly property string stateHome: Quickshell.env("XDG_STATE_HOME") || (Quickshell.env("HOME") + "/.local/state")
  FileView {
    id: remoteState
    path: app.stateHome + "/beam/remote.json"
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
    active: app.remoteOpen
    RemoteWindow {
      visible: true
      svc: media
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

  // qs -p <this folder> ipc call beam <function> [remote|cast]
  IpcHandler {
    target: "beam"
    function open(window: string): void {
      if (window === "cast") app.casterOpen = true
      else app.remoteOpen = true
    }
    function toggle(window: string): void {
      if (window === "cast") app.casterOpen = !app.casterOpen
      else app.remoteOpen = !app.remoteOpen
    }
    function close(): void { app.remoteOpen = false; app.casterOpen = false }
    // What's showing, as JSON: the windows and their titles, the language and which way it
    // runs, the theme's background, and whether the remote reached the TV (tests read it)
    function state(): string {
      var remote = remoteLoader.item, caster = casterLoader.item
      return JSON.stringify({
        windows: [remote ? "remote" : "", caster ? "cast" : ""].filter(function(w) { return w }),
        titles: [remote ? remote.title : "", caster ? caster.title : ""].filter(function(t) { return t }),
        language: I18n.language, rightToLeft: I18n.rightToLeft,
        omarchyTheme: Style.omarchy, background: String(Style.background),
        tv: String(media.tv.id || ""), connected: remote ? remote.connected : false
      })
    }
  }
}
