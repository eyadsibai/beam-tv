import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import Quickshell
import Quickshell.Io
import qs.Rimokon

// The caster: a window for the `cast` service (~/.local/bin/cast). Library on the
// left (search, or paste a link), what's playing and the queue on the right. The
// library is this computer's videos, or a Jellyfin or Plex server (`beam library`).
// Everything goes through the cast command; the window only shows its state, so
// closing it never stops playback.
FloatingWindow {
  id: win
  title: strings.t("cast.windowTitle")
  color: background
  implicitWidth: 1000
  implicitHeight: 660
  minimumSize: Qt.size(760, 480)

  signal closeRequested()
  // The Service (Service.qml): cast commands that carry files or links run there, so
  // closing this window doesn't cut one off
  property var svc

  Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  readonly property color foreground: Style.foreground
  readonly property color background: Style.background
  readonly property color accent: Style.accent
  // A switch to another TV is being asked about here (the tests read it)
  readonly property bool promptShown: switchPrompt.visible
  readonly property color urgent: Style.urgent
  readonly property color dim: Style.quietFor(foreground, 1.55)
  readonly property string fontFamily: Style.font.family
  readonly property var fakeBar: QtObject {
    readonly property color foreground: win.foreground
    readonly property color background: win.background
    readonly property color urgent: win.urgent
  }

  // ---- cast state (from `cast watch`) ----
  property var cs: ({ state: "idle", queue: [], index: -1, position: 0, duration: 0 })
  property var videos: []
  // path -> thumbnail file, as `cast thumbs` makes them (in the background, once each)
  property var thumbs: ({})
  function thumbFor(v) { return v ? (v.thumb || thumbs[v.path] || "") : "" }  // the listing knows the current one
  readonly property var playingVideo: {
    for (let i = 0; i < videos.length; i++) if (videos[i].path === cs.src) return videos[i]
    return libSeen[cs.src] || null  // a library item, even after it's left the results
  }

  // ---- Jellyfin and Plex libraries (`beam library`); the server does the searching ----
  property var libraries: []      // [{name, kind, url}]
  property string source: ""      // "" for this computer's videos, else a library's name
  readonly property bool fromLibrary: source !== ""
  property var libItems: []       // rows shaped like `cast videos` rows, path being the item's library:... name
  property var libSeen: ({})      // path -> row, every library row shown, for what's playing
  // The results on screen are for an older query (or source) until the running search answers:
  // keys act on them only once they're current
  readonly property bool libStale: fromLibrary && (libBusy || libPending || libTimer.running)
  property bool libBusy: false
  property bool libPending: false
  property string libError: ""
  property string libAskedFor: ""   // the source the running search is for
  readonly property bool dlna: libraries.some(function (l) { return l.name === source && l.kind === "dlna" })
  property var folders: []
  property var previousOffsets: []
  property int offset: 0
  property int nextOffset: -1
  function openContainer(row) {
    if (libStale || query !== "") return
    if (row) {
      folders = folders.concat([{ id: row.path, title: row.name, offset: offset, history: previousOffsets }])
      previousOffsets = []
      loadPage(0)
    } else if (folders.length) {
      const last = folders[folders.length - 1]
      folders = folders.slice(0, -1)
      previousOffsets = last.history
      loadPage(last.offset)
    }
  }
  function loadPage(start) {
    libItems = []
    libIndex = 0
    offset = start
    nextOffset = -1
    loadLibrary()
  }
  function useSource(name) {
    if (name === source) return
    folders = []
    previousOffsets = []
    offset = 0
    nextOffset = -1
    source = name
    libItems = []
    libError = ""
    if (name !== "") loadLibrary()
  }
  function nextSource() {
    var names = [""].concat(libraries.map(function(l) { return l.name }))
    useSource(names[(names.indexOf(source) + 1) % names.length])
  }
  function loadLibrary() {
    libTimer.stop()
    if (!fromLibrary || queryIsLink) { if (!libProc.running) libBusy = false; return }  // nothing to ask
    if (libProc.running) { libPending = true; libProc.running = false; return }
    libAskedFor = source
    nextOffset = -1
    // A search goes on stdin, as the remote's YouTube search does: never in a command line
    libProc.input = query
    libProc.stdinEnabled = query !== ""
    libProc.command = libProc.stdinEnabled ? ["beam", "library", "search", "--json", "--library", source, "--stdin"]
                                           : ["beam", "library", "recent", "--json", "--library", source]
    if (dlna && !libProc.stdinEnabled) {
      const parentID = folders.length ? folders[folders.length - 1].id : "0"
      libProc.command = ["beam", "library", "browse", "--library", source, "--container", parentID,
                         "--offset", String(offset), "--json"]
    }
    libBusy = true
    libProc.running = true
  }
  function libraryRow(r) {
    var episode = r.type === "episode"
    var where = episode ? (r.season !== null && r.episode !== null ? strings.t("cast.library.episode").arg(I18n.formatNumber(r.season)).arg(I18n.formatNumber(r.episode)) : "")
                        : (r.year ? String(r.year) : "")
    var directory = r.type === "container"
    return { path: directory ? r.id : r.src, container: directory, dlna: r.server === "dlna", name: episode && r.show ? r.show + " · " + r.title : r.title, folder: directory ? "▸" : where,
             size: 0, subtitles: r.subtitles, position: r.position || 0, thumb: r.thumb || "",
             duration: r.duration || 0, library: true, episode: episode }
  }
  // "Holiday.mkv" shows as "Holiday": the extension says little, and in a
  // right-to-left name it lands at the start
  function displayName(name) { return String(name).replace(/\.[A-Za-z0-9]{2,4}$/, "") }
  property int libIndex: 0
  property int seekPreview: -1
  readonly property bool active: ["preparing", "starting", "playing", "paused"].indexOf(cs.state) >= 0
  // No jump in a video that only waits, paused, to start: the caster refuses it
  readonly property bool canSeek: active && cs.waiting !== true && cs.live !== true
  function jump(by) { if (canSeek) cast(["seek", by]) }
  readonly property bool playing: cs.state === "playing"
  readonly property string query: search.text.trim()
  // A pasted link (Service.linkKind): a YouTube video plays in the TV's YouTube app (where the
  // TV has one), as from the remote; a YouTube link with no video in it has nothing to play.
  readonly property string queryLink: svc.linkKind(query)
  readonly property bool queryIsLink: queryLink !== ""
  readonly property bool queryIsYouTube: queryLink === "youtube" || queryLink === "youtubeNoVideo"
  readonly property bool queryHasVideo: queryLink !== "youtubeNoVideo"
  readonly property bool youTubeApp: queryLink === "youtube" && svc.tvYouTube

  readonly property var matches: {
    if (queryIsLink) return []
    if (fromLibrary) return libItems
    var words = query.toLowerCase().split(/\s+/).filter(function(w) { return w !== "" })
    var out = []
    for (let i = 0; i < videos.length && out.length < 300; i++) {
      let v = videos[i]
      let hay = (String(v.name) + " " + String(v.folder)).toLowerCase()
      if (words.every(function(w) { return hay.indexOf(w) >= 0 })) out.push(v)
    }
    return out
  }
  onMatchesChanged: libIndex = Math.max(0, Math.min(libIndex, matches.length - 1))

  function cast(args) { svc.castCmd(args) }
  // The TVs picked to play on at once (a broadcast: `cast play --to`/`--all`); none: the current TV.
  // A broadcast plays one video, from this computer or a link: no queue, folder or library.
  property var castTo: []
  readonly property var castableTvs: svc ? svc.castableTvs : []
  readonly property bool broadcasting: castTo.length > 0 && !fromLibrary
  function castArgs() {
    if (!broadcasting) return []
    return ["--to", castTo.map(function(name) { return "=" + name }).join(",")]
  }
  function toggleCastTo(id) {
    var i = castTo.indexOf(id)
    castTo = i >= 0 ? castTo.filter(function(n) { return n !== id }) : castTo.concat([id])
  }
  // Files and links go on cast's stdin (Service.castInput), never in its arguments
  function playVideo(v, folder) {
    if (v.library && (libStale || libError)) return
    if (v.container) {
      if (folder && !broadcasting) svc.castInput(["play", "--folder"].concat(castArgs()), ["library:" + v.path])
      else openContainer(v)
      return
    }
    if (!v.path) return
    svc.castInput((folder && !broadcasting ? ["play", "--folder"] : ["play"]).concat(castArgs()), [v.path])
  }
  // Whatever is remembered of it
  function playFromStart(v) { if (v.path && !v.container && (!v.library || !libStale && !libError)) svc.castInput(["play", "--from-start"].concat(castArgs()), [v.path]) }
  function queueVideo(v) { if (v.path && !v.container && !broadcasting && (!v.library || !libStale)) svc.castInput(["add"], [v.path]) }
  function playLink(add) {
    if (!queryIsLink || add && broadcasting) return
    if (!queryHasVideo) return   // the row says why
    // A broadcast sends a YouTube link to each TV's own YouTube app, or casts it (cast --to/--all)
    if (youTubeApp && !add && !broadcasting) {
      if (!svc.playYouTubeLink(query)) return   // one is starting: the box keeps the link, svc says so
    } else {
      svc.castInput([add ? "add" : "play"].concat(castArgs()), [query])
    }
    search.text = ""
  }

  function formatTime(secs) {
    secs = Math.max(0, Math.floor(secs || 0))
    var h = Math.floor(secs / 3600), m = Math.floor(secs / 60) % 60, s = secs % 60
    return (h > 0 ? h + ":" + (m < 10 ? "0" : "") : "") + m + ":" + (s < 10 ? "0" : "") + s
  }
  function formatSize(bytes) {
    if (bytes >= 1073741824) return I18n.formatNumber(bytes / 1073741824, 1) + " GB"
    if (bytes >= 1048576) return I18n.formatNumber(Math.round(bytes / 1048576)) + " MB"
    return I18n.formatNumber(Math.max(1, Math.round(bytes / 1024))) + " KB"
  }
  function stateText() {
    switch (cs.state) {
    // cs.message comes from the cast service and stays as it sends it.
    case "preparing": return cs.message || strings.t("cast.state.preparing")
    case "starting": return cs.message || strings.t("cast.state.starting")
    // As it plays, that's a jump the TV refused, say.
    case "playing": return strings.t("cast.state.playing") + (cs.message ? " · " + cs.message : "")
    case "paused": return strings.t("cast.state.paused") + (cs.message ? " · " + cs.message : "")
    case "stopped": return cs.message || strings.t("cast.state.stopped")
    case "error": return cs.message || strings.t("cast.state.error")
    default: return cs.message === "Finished" ? strings.t("cast.state.finished") : (cs.queue && cs.queue.length ? strings.t("cast.state.ready") : strings.t("cast.state.idle"))
    }
  }

  onVisibleChanged: {
    if (visible) {
      videosProc.running = true
      librariesProc.running = true
      if (fromLibrary) loadLibrary()
      Qt.callLater(function() { search.forceActiveFocus() })
    } else {
      closeRequested()
    }
  }

  Process {
    id: watchProc
    command: ["cast", "watch"]
    running: win.visible
    stdout: SplitParser {
      onRead: function(line) {
        try { win.cs = JSON.parse(line) } catch (e) {}
      }
    }
    // Started again less and less often while it fails at once, up to once a minute
    property real startedAt: 0
    onStarted: startedAt = Date.now()
    onExited: function(code) {
      if (code !== 0) win.svc.logFailure(command, code, "")
      if (code === 78) {
        restartWatch.stop()
        win.cs = ({ state: "error", message: strings.t("service.migrationRequired"), queue: [], index: -1, position: 0, duration: 0 })
        return
      }
      restartWatch.interval = code !== 0 && Date.now() - startedAt < 10000 ? Math.min(restartWatch.interval * 2, 60000) : 2000
      if (win.visible) restartWatch.restart()
    }
  }
  Timer { id: restartWatch; interval: 2000; onTriggered: if (win.visible) watchProc.running = true }

  Process {
    id: thumbsProc
    command: ["cast", "thumbs"]
    stdout: SplitParser {
      onRead: function(line) {
        try {
          let m = JSON.parse(line)
          if (typeof m.path !== "string" || typeof m.thumb !== "string") return
          let t = Object.assign({}, win.thumbs)
          t[m.path] = m.thumb
          win.thumbs = t
        } catch (e) {}
      }
    }
  }

  Process {
    id: videosProc
    command: ["cast", "videos"]
    stdout: StdioCollector { id: videosOut; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) win.svc.logFailure(command, code, "")
      if (code !== 0) return
      try {
        let rows = JSON.parse(videosOut.text)
        win.videos = Array.isArray(rows) ? rows : []
        if (win.videos.some(function(v) { return !v.thumb }) && !thumbsProc.running) thumbsProc.running = true
      } catch (e) {}
    }
  }
  // Positions change as things play; refresh the library when playback stops.
  onActiveChanged: if (!active && visible) { videosProc.running = true; if (fromLibrary) loadLibrary() }

  Process {
    id: librariesProc
    command: ["beam", "library", "list", "--json"]
    stdout: StdioCollector { id: librariesOut; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) win.svc.logFailure(command, code, "")
      var rows = []
      try { if (code === 0) rows = JSON.parse(librariesOut.text) } catch (e) {}
      win.libraries = Array.isArray(rows) ? rows : []
      if (win.fromLibrary && !win.libraries.some(function(l) { return l.name === win.source })) win.useSource("")
    }
  }

  // A search once typing pauses, not on every key
  Timer { id: libTimer; interval: 350; onTriggered: win.loadLibrary() }

  Process {
    id: libProc
    property string input: ""
    // The search, then the end of stdin
    onStarted: if (stdinEnabled) { write(input + "\n"); stdinEnabled = false }
    stdout: StdioCollector { id: libOut; waitForEnd: true }
    stderr: StdioCollector { id: libErr; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) win.svc.logFailure(command, code, libErr.text)
      if (win.libPending) { win.libPending = false; win.loadLibrary(); return }
      win.libBusy = false
      if (win.libAskedFor !== win.source || win.queryIsLink || win.libTimer.running) return  // the answer for a source no longer shown
      var rows = null
      try { rows = JSON.parse(libOut.text) } catch (e) {}
      win.nextOffset = -1
      if (rows && Array.isArray(rows.items)) {
        if (Number.isInteger(rows.next_offset)) win.nextOffset = rows.next_offset
        rows = rows.items
      }
      win.libItems = Array.isArray(rows) ? rows.map(win.libraryRow) : []
      var seen = Object.assign({}, win.libSeen)  // a new object, so playingVideo updates
      for (const video of win.libItems) {
        if (video.path && !video.container) seen[video.path] = video
      }
      win.libSeen = seen
      // beam's message (the server's address and what went wrong) stays as it sends it
      var lines = String(libErr.text).trim().split("\n")
      win.libError = Array.isArray(rows) ? "" : (lines[lines.length - 1].replace(/^(?:beam|rimokon): /, "") || strings.t("cast.state.error"))
    }
  }

  FocusScope {
    id: scope
    anchors.fill: parent
    focus: true
    LayoutMirroring.enabled: I18n.rightToLeft
    LayoutMirroring.childrenInherit: true

    Keys.onPressed: function(event) {
      if (search.activeFocus) return
      var k = event.key
      if (k === Qt.Key_Escape) { win.closeRequested(); event.accepted = true }
      else if (k === Qt.Key_Slash) { search.forceActiveFocus(); event.accepted = true }
      else if (k === Qt.Key_Space) { win.cast(["toggle"]); event.accepted = true }
      else if (k === Qt.Key_Left) { win.jump("-10"); event.accepted = true }
      else if (k === Qt.Key_Right) { win.jump("+10"); event.accepted = true }
      else if (event.text === "n") { win.cast(["next"]); event.accepted = true }
      else if (event.text === "p") { win.cast(["prev"]); event.accepted = true }
      else if (event.text === "s") { win.cast(["stop"]); event.accepted = true }
      else if (k === Qt.Key_Down || event.text === "j") { win.libIndex = Math.min(win.libIndex + 1, win.matches.length - 1); event.accepted = true }
      else if (k === Qt.Key_Up || event.text === "k") {
        if (win.libIndex === 0) search.forceActiveFocus()
        else win.libIndex = Math.max(0, win.libIndex - 1)
        event.accepted = true
      }
      else if (k === Qt.Key_Return || k === Qt.Key_Enter) {
        if (win.matches.length && !win.libStale) win.playVideo(win.matches[win.libIndex], false)
        event.accepted = true
      }
      else if (event.text === "a") { if (win.matches.length && !win.libStale) win.queueVideo(win.matches[win.libIndex]); event.accepted = true }
      else if (event.text === "f") { if (win.matches.length && !win.libStale) win.playVideo(win.matches[win.libIndex], true); event.accepted = true }
      else if (event.text === "0") {
        if (win.matches.length && !win.libStale && win.matches[win.libIndex].position > 0) win.playFromStart(win.matches[win.libIndex])
        event.accepted = true
      }
      else if (event.text === "l") { if (win.libraries.length) win.nextSource(); event.accepted = true }
    }

    ColumnLayout {
      anchors.fill: parent
      anchors.margins: Style.space(20)
      spacing: Style.space(14)

      // ---- header ----
      RowLayout {
        Layout.fillWidth: true
        spacing: Style.space(12)

        Text {
          textFormat: Text.PlainText
          text: "󰐾"
          color: win.foreground
          font.family: win.fontFamily
          font.pixelSize: Style.font.display
        }
        ColumnLayout {
          spacing: 0
          Layout.fillWidth: true
          Text {
            textFormat: Text.PlainText
            // The TV a new cast plays on: the one the app controls
            text: win.svc && win.svc.targetLabel ? win.svc.targetLabel : strings.t("cast.title")
            color: win.foreground
            font.family: win.fontFamily
            font.pixelSize: Style.font.title
            font.bold: true
          }
          Text {
            textFormat: Text.PlainText
            // A play or add the service refused (a file name with a line break) says why here too
            text: strings.t("cast.subtitle").arg(win.svc && win.svc.lastError !== "" ? win.svc.lastError : win.stateText())
            color: win.cs.state === "error" || (win.svc && win.svc.lastError !== "") ? win.urgent : win.dim
            font.family: win.fontFamily
            font.pixelSize: Style.font.bodySmall
            elide: Text.ElideRight
            Layout.fillWidth: true
          }
        }
        Text {
          textFormat: Text.PlainText
          text: win.libraries.length > 0 ? strings.t("cast.keysHintLibrary") : strings.t("cast.keysHint")
          color: win.dim
          font.family: win.fontFamily
          font.pixelSize: Style.font.caption
          Layout.alignment: Qt.AlignBottom
        }
      }

      // ---- asked to move to another TV: until answered, new casts go to this one ----
      SwitchPrompt {
        id: switchPrompt
        visible: !!(win.svc && win.svc.pendingSwitch)
        Layout.fillWidth: true
        text: win.svc && win.svc.pendingSwitch ? strings.t("remote.switch.ask").arg(strings.t(win.svc.pendingSwitch.window === "cast" ? "remote.switch.cast" : "remote.switch.remote"))
          .arg(win.svc.pendingSwitch.fromLabel).arg(win.svc.pendingSwitch.toLabel) : ""
        acceptText: win.svc && win.svc.pendingSwitch ? strings.t("remote.switch.accept").arg(win.svc.pendingSwitch.toLabel) : ""
        declineText: win.svc && win.svc.pendingSwitch ? strings.t("remote.switch.decline").arg(win.svc.pendingSwitch.fromLabel) : ""
        foreground: win.foreground
        accent: win.accent
        fontFamily: win.fontFamily
        onAccepted: win.svc.answerSwitch(win.svc.pendingSwitch.id, true)
        onDeclined: win.svc.answerSwitch(win.svc.pendingSwitch.id, false)
      }

      RowLayout {
        Layout.fillWidth: true
        Layout.fillHeight: true
        spacing: Style.space(20)

        // ---- library ----
        ColumnLayout {
          Layout.fillWidth: true
          Layout.fillHeight: true
          spacing: Style.space(10)

          // Where the videos come from: this computer, or a Jellyfin or Plex library
          RowLayout {
            visible: win.libraries.length > 0
            Layout.fillWidth: true
            spacing: Style.space(4)
            Repeater {
              model: [{ id: "", label: strings.t("cast.source.files"), glyph: "󰉋" }].concat(
                       win.libraries.map(function(l) { return { id: l.name, label: l.name, glyph: "󰒋" } }))
              Button {
                required property var modelData
                text: modelData.label
                iconText: modelData.glyph
                tooltipText: strings.t("cast.source.tooltip")
                selected: win.source === modelData.id
                foreground: win.foreground
                fontFamily: win.fontFamily
                onClicked: win.useSource(modelData.id)
              }
            }
            Item { Layout.fillWidth: true }
          }

          // Where it plays: the current TV, or several at once (a broadcast)
          RowLayout {
            visible: !win.fromLibrary && win.castableTvs.length > 1
            Layout.fillWidth: true
            spacing: Style.space(4)
            Text {
              textFormat: Text.PlainText
              text: strings.t("cast.to")
              color: win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
            Button {
              text: strings.t("cast.to.thisTv")
              iconText: "󰔂"
              tooltipText: strings.t("cast.to.tooltip")
              selected: win.castTo.length === 0
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.castTo = []
            }
            Repeater {
              model: win.castableTvs
              Button {
                required property var modelData
                text: modelData.id.replace(/_/g, " ")
                tooltipText: strings.t("cast.to.tooltip")
                selected: win.castTo.indexOf(modelData.id) >= 0
                foreground: win.foreground
                fontFamily: win.fontFamily
                onClicked: win.toggleCastTo(modelData.id)
              }
            }
            Button {
              text: strings.t("cast.to.all")
              iconText: "󰑫"
              tooltipText: strings.t("cast.to.tooltip")
              selected: win.castTo.length > 0 && win.castTo.length === win.castableTvs.length
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.castTo = win.castableTvs.map(function(t) { return t.id })
            }
            Item { Layout.fillWidth: true }
          }

          RowLayout {
            visible: win.dlna && win.query === ""
            Layout.fillWidth: true
            Button {
              text: "↑"
              enabled: win.folders.length > 0 && !win.libStale
              onClicked: win.openContainer(null)
            }
            Text {
              Layout.fillWidth: true
              textFormat: Text.PlainText
              text: [win.source].concat(win.folders.map(function (x) { return x.title })).join(" / ")
              color: win.dim
              font.family: win.fontFamily
              elide: Text.ElideLeft
            }
            Button {
              text: "‹"
              enabled: win.offset > 0 && !win.libStale
              onClicked: win.loadPage(win.previousOffsets.pop())
            }
            Button {
              text: "›"
              enabled: win.nextOffset >= 0 && !win.libStale
              onClicked: {
                win.previousOffsets.push(win.offset)
                win.loadPage(win.nextOffset)
              }
            }
          }

          TextField {
            id: search
            Layout.fillWidth: true
            foreground: win.foreground
            font.family: win.fontFamily
            font.pixelSize: Style.font.body
            placeholderText: win.fromLibrary ? strings.t("cast.library.searchPlaceholder").arg(win.source)
                                             : strings.tn("cast.searchPlaceholder", win.videos.length).arg(I18n.formatNumber(win.videos.length))
            onTextChanged: if (win.fromLibrary) libTimer.restart()
            Keys.onPressed: function(event) {
              if (event.key === Qt.Key_Escape) {
                if (text !== "") text = ""
                else scope.forceActiveFocus()
                event.accepted = true
              } else if (event.key === Qt.Key_Down) {
                win.libIndex = 0
                scope.forceActiveFocus()
                event.accepted = true
              }
            }
            onAccepted: {
              if (win.queryIsLink) win.playLink(false)
              else if (win.libStale) return  // still searching
              else if (win.matches.length) win.playVideo(win.matches[0], false)
            }
          }

          // A pasted link
          RowLayout {
            visible: win.queryIsLink
            Layout.fillWidth: true
            spacing: Style.space(8)
            Text {
              textFormat: Text.PlainText
              text: !win.queryHasVideo ? "󰗃  " + win.svc.youTubeNoVideoMessage(win.query)
                  : win.youTubeApp ? "󰗃  " + strings.t(win.svc.tvCasts || win.broadcasting ? "cast.link.youtubeHint" : "remote.link.youtube")
                  : "󰌹  " + strings.t("cast.link.hint")
              color: win.queryHasVideo ? win.foreground : win.urgent
              font.family: win.fontFamily
              font.pixelSize: Style.font.bodySmall
              elide: Text.ElideRight
              Layout.fillWidth: true
            }
            Button {
              visible: win.queryHasVideo
              text: strings.t("cast.play")
              iconText: "󰐊"
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.playLink(false)
            }
            Button {
              visible: win.queryHasVideo && !win.broadcasting && win.svc.tvCasts
              text: strings.t("cast.addToQueue")
              iconText: "󰐕"
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.playLink(true)
            }
          }
          // How a YouTube link sent from here is going: the TV turning on, "pick an account"
          Text {
            visible: win.svc.youtubeStatus !== ""
            Layout.fillWidth: true
            textFormat: Text.PlainText
            text: "󰗃  " + win.svc.youtubeStatus
            color: win.foreground
            font.family: win.fontFamily
            font.pixelSize: Style.font.bodySmall
            elide: Text.ElideRight
          }

          ListView {
            id: libList
            visible: !win.queryIsLink
            Layout.fillWidth: true
            Layout.fillHeight: true
            clip: true
            spacing: Style.space(2)
            model: win.matches
            currentIndex: win.libIndex
            boundsBehavior: Flickable.StopAtBounds
            ScrollBar.vertical: ScrollBar { policy: ScrollBar.AsNeeded }
            onCurrentIndexChanged: positionViewAtIndex(currentIndex, ListView.Contain)

            delegate: CursorSurface {
              id: libRow
              required property var modelData
              required property int index
              width: libList.width
              implicitHeight: libLayout.implicitHeight + Style.spacing.rowPaddingX
              foreground: win.foreground
              hasCursor: libHover.hovered || (index === win.libIndex && !search.activeFocus)
              readonly property bool nowPlaying: win.active && modelData.path === win.cs.src

              // Hover comes from a HoverHandler, not the MouseArea: the action buttons
              // have mouse areas of their own that would take the hover, hide
              // themselves, hand it back, and so on (a flickering cursor).
              HoverHandler { id: libHover; cursorShape: Qt.PointingHandCursor }

              MouseArea {
                id: libMouse
                anchors.fill: parent
                cursorShape: Qt.PointingHandCursor
                onClicked: { win.libIndex = libRow.index; win.playVideo(libRow.modelData, false) }
              }

              RowLayout {
                id: libLayout
                anchors.left: parent.left
                anchors.right: parent.right
                anchors.verticalCenter: parent.verticalCenter
                anchors.leftMargin: Style.space(10)
                anchors.rightMargin: Style.space(6)
                spacing: Style.space(10)

                Thumb {
                  Layout.preferredWidth: Style.space(80)
                  Layout.preferredHeight: Style.space(45)
                  source: win.thumbFor(libRow.modelData)
                  playing: libRow.nowPlaying
                }
                ColumnLayout {
                  Layout.fillWidth: true
                  spacing: Style.space(1)
                  Text {
                    textFormat: Text.PlainText
                    Layout.fillWidth: true
                    text: libRow.modelData.library ? libRow.modelData.name : win.displayName(libRow.modelData.name)
                    color: win.foreground
                    font.family: win.fontFamily
                    font.pixelSize: Style.font.body
                    elide: Text.ElideMiddle
                    horizontalAlignment: Text.AlignLeft
                  }
                  Text {
                    textFormat: Text.PlainText
                    Layout.fillWidth: true
                    text: {
                      var v = libRow.modelData
                      var bits = v.library ? [v.folder, v.duration > 0 ? win.formatTime(v.duration) : ""].filter(function(b) { return b !== "" })
                                           : [v.folder, win.formatSize(v.size)]
                      if (v.subtitles) bits.push(strings.t("cast.subtitles"))
                      if (v.position > 0) bits.push(strings.t("cast.continueAt").arg(win.formatTime(v.position)))
                      return I18n.row(bits)
                    }
                    horizontalAlignment: Text.AlignLeft
                    color: win.dim
                    font.family: win.fontFamily
                    font.pixelSize: Style.font.caption
                    elide: Text.ElideRight
                  }
                }
                Row {
                  visible: libRow.hasCursor
                  spacing: Style.space(2)
                  IconButton {
                    visible: libRow.modelData.container || !!libRow.modelData.path
                    iconText: libRow.modelData.container ? "›" : "󰐊"
                    tooltipText: libRow.modelData.container ? libRow.modelData.name
                        : libRow.modelData.position > 0 ? strings.t("cast.tip.resumeAt").arg(win.formatTime(libRow.modelData.position)) : strings.t("cast.tip.play")
                    foreground: win.foreground
                    fontFamily: win.fontFamily
                    onClicked: win.playVideo(libRow.modelData, false)
                  }
                  IconButton {
                    visible: !libRow.modelData.container && !!libRow.modelData.path && libRow.modelData.position > 0
                    iconText: "󰑐"
                    tooltipText: strings.t("cast.tip.playFromStart")
                    foreground: win.foreground
                    fontFamily: win.fontFamily
                    onClicked: win.playFromStart(libRow.modelData)
                  }
                  IconButton {
                    visible: !win.broadcasting && !libRow.modelData.container && !!libRow.modelData.path
                    iconText: "󰐕"
                    tooltipText: strings.t("cast.tip.addToQueue")
                    foreground: win.foreground
                    fontFamily: win.fontFamily
                    onClicked: win.queueVideo(libRow.modelData)
                  }
                  IconButton {
                    visible: (!libRow.modelData.library || libRow.modelData.episode || libRow.modelData.dlna && !!libRow.modelData.path) && !win.broadcasting
                    iconText: "󰉋"
                    tooltipText: libRow.modelData.library && !libRow.modelData.dlna ? strings.t("cast.tip.playSeason") : strings.t("cast.tip.playFolder")
                    foreground: win.foreground
                    fontFamily: win.fontFamily
                    onClicked: win.playVideo(libRow.modelData, true)
                  }
                }
              }
            }
          }

          Text {
            textFormat: Text.PlainText
            visible: !win.queryIsLink && win.matches.length === 0
            text: {
              if (!win.fromLibrary) return win.videos.length === 0 ? strings.t("cast.empty.noVideos") : strings.t("cast.empty.noMatches")
              if (win.libBusy || libTimer.running) return strings.t("cast.library.searching").arg(win.source)
              if (win.libError !== "") return win.libError
              return win.query === "" ? strings.t("cast.library.noRecent") : strings.t("cast.library.noMatches")
            }
            color: win.fromLibrary && win.libError !== "" && !win.libBusy ? win.urgent : win.dim
            wrapMode: Text.Wrap
            Layout.fillWidth: true
            font.family: win.fontFamily
            font.pixelSize: Style.font.bodySmall
          }
        }

        Rectangle {
          Layout.fillHeight: true
          Layout.preferredWidth: 1
          color: Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.12)
        }

        // ---- now playing + queue ----
        ColumnLayout {
          Layout.preferredWidth: Math.max(Style.space(320), win.width * 0.36)
          Layout.maximumWidth: Style.space(420)
          Layout.fillHeight: true
          spacing: Style.space(10)

          SectionHeader {
            text: strings.t("cast.nowPlaying")
            foreground: win.foreground
            fontFamily: win.fontFamily
          }

          Thumb {
            visible: win.cs.title !== undefined && win.cs.title !== ""
            Layout.fillWidth: true
            Layout.preferredHeight: width * 9 / 16
            source: win.thumbFor(win.playingVideo)
            glyphSize: Style.space(44)
            playing: false
          }

          Text {
            textFormat: Text.PlainText
            Layout.fillWidth: true
            text: win.cs.title || strings.t("cast.nothingYet")
            horizontalAlignment: Text.AlignLeft
            color: win.cs.title ? win.foreground : win.dim
            font.family: win.fontFamily
            font.pixelSize: Style.font.heading
            wrapMode: Text.Wrap
            maximumLineCount: 2
            elide: Text.ElideRight
          }

          Text {
            textFormat: Text.PlainText
            Layout.fillWidth: true
            visible: text !== ""
            text: {
              if (!win.cs.title) return ""
              var bits = [win.stateText()]
              if (win.cs.live && (win.playing || win.cs.state === "paused")) bits.push(strings.t("cast.live"))
              if (win.cs.mode === "stream" && win.cs.kind !== "desktop") bits.push(win.cs.kind === "url" ? strings.t("cast.streamingLink") : strings.t("cast.converting"))
              if (win.cs.subtitles) bits.push(strings.t("cast.subtitles"))
              return bits.join(" · ")
            }
            color: win.cs.state === "error" ? win.urgent : win.dim
            font.family: win.fontFamily
            font.pixelSize: Style.font.caption
            wrapMode: Text.Wrap
          }

          ColumnLayout {
            Layout.fillWidth: true
            visible: !!(win.active && win.cs.subtitles && !win.cs.group && win.cs.subtitle_offset_ms !== undefined)
            spacing: Style.space(4)
            Text {
              Layout.fillWidth: true
              textFormat: Text.PlainText
              wrapMode: Text.Wrap
              color: win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
              text: {
                var ms = win.cs.subtitle_offset_ms || 0
                var delay = (ms > 0 ? "+" : "") + (ms / 1000).toFixed(3)
                return strings.t(win.cs.subtitle_offset_pending ? "cast.offsetPending" : "cast.offset").arg(delay)
              }
            }
            RowLayout {
              spacing: Style.space(6)
              Repeater {
                model: [
                  { delta: "-0.5", label: strings.t("cast.earlier") },
                  { delta: "+0.5", label: strings.t("cast.later") },
                  { delta: "reset", label: strings.t("cast.resetOffset") }
                ]
                Button {
                  required property var modelData
                  text: modelData.label
                  foreground: win.foreground
                  fontFamily: win.fontFamily
                  fontSize: Style.font.caption
                  onClicked: win.cast(["sub-offset", modelData.delta])
                }
              }
            }
          }

          // A broadcast: each TV and what it's doing, and a button to line them up again
          Repeater {
            model: win.cs.group || []
            Text {
              required property var modelData
              textFormat: Text.PlainText
              Layout.fillWidth: true
              text: modelData.name.replace(/_/g, " ") + " · " + strings.t("cast.tv." + modelData.state)
                    + (modelData.message && ["error", "skipped", "playing", "paused"].indexOf(modelData.state) >= 0 ? " · " + modelData.message : "")
              color: modelData.state === "error" ? win.urgent : win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
              wrapMode: Text.Wrap
              maximumLineCount: 2
              elide: Text.ElideRight
            }
          }
          Button {
            visible: !!win.cs.group && win.active
            text: strings.t("cast.resync")
            iconText: "󰓦"
            tooltipText: strings.t("cast.tip.resync")
            foreground: win.foreground
            fontFamily: win.fontFamily
            fontSize: Style.font.caption
            onClicked: win.cast(["resync"])
          }

          RowLayout {
            Layout.fillWidth: true
            visible: win.cs.resumed_from > 0 && win.active
            spacing: Style.space(8)
            Text {
              textFormat: Text.PlainText
              text: strings.t("cast.continuedFrom").arg(win.formatTime(win.cs.resumed_from))
              color: win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
              Layout.fillWidth: true
            }
            Button {
              text: strings.t("cast.startOver")
              foreground: win.foreground
              fontFamily: win.fontFamily
              fontSize: Style.font.caption
              onClicked: win.cast(["restart"])
            }
          }

          // Time runs left to right on the player in every language.
          RowLayout {
            Layout.fillWidth: true
            spacing: Style.space(8)
            LayoutMirroring.enabled: false
            LayoutMirroring.childrenInherit: true
            visible: win.canSeek && win.cs.duration > 0
            Text {
              textFormat: Text.PlainText
              text: win.formatTime(win.seekPreview >= 0 ? win.seekPreview : win.cs.position)
              color: win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
            LevelSlider {
              bar: win.fakeBar
              Layout.fillWidth: true
              minimum: 0
              maximum: Math.max(1, win.cs.duration)
              step: 5
              integer: true
              value: win.cs.position
              onMoved: function(v) { win.seekPreview = v }
              onCanceled: win.seekPreview = -1
              onReleased: function(v) { win.seekPreview = -1; win.cast(["seek", String(Math.round(v))]) }
            }
            Text {
              textFormat: Text.PlainText
              text: win.formatTime(win.cs.duration)
              color: win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
          }

          RowLayout {
            visible: win.active || (win.cs.queue && win.cs.queue.length > 0)
            Layout.alignment: Qt.AlignHCenter
            spacing: Style.space(6)
            LayoutMirroring.enabled: false
            LayoutMirroring.childrenInherit: true
            IconButton {
              iconText: "󰒮"; tooltipText: strings.t("cast.tip.previous")
              foreground: win.foreground; fontFamily: win.fontFamily
              enabled: win.cs.index > 0 || win.cs.position > 10
              onClicked: win.cast(["prev"])
            }
            IconButton {
              iconText: "󰴪"; tooltipText: strings.t("cast.tip.back10")
              foreground: win.foreground; fontFamily: win.fontFamily
              enabled: win.canSeek
              onClicked: win.jump("-10")
            }
            IconButton {
              iconText: win.playing ? "󰏤" : "󰐊"
              tooltipText: win.playing ? strings.t("cast.tip.pause") : strings.t("cast.tip.resume")
              fontSize: Style.font.display
              bordered: true
              foreground: win.foreground; fontFamily: win.fontFamily
              enabled: win.cs.queue && win.cs.queue.length > 0
              onClicked: win.cast(["toggle"])
            }
            IconButton {
              iconText: "󰵱"; tooltipText: strings.t("cast.tip.forward10")
              foreground: win.foreground; fontFamily: win.fontFamily
              enabled: win.canSeek
              onClicked: win.jump("+10")
            }
            IconButton {
              iconText: "󰒭"; tooltipText: strings.t("cast.tip.next")
              foreground: win.foreground; fontFamily: win.fontFamily
              enabled: win.cs.queue && win.cs.index + 1 < win.cs.queue.length
              onClicked: win.cast(["next"])
            }
            IconButton {
              iconText: "󰓛"; tooltipText: strings.t("cast.tip.stop")
              foreground: win.foreground; fontFamily: win.fontFamily
              enabled: win.active
              onClicked: win.cast(["stop"])
            }
          }

          Separator { foreground: win.foreground; Layout.fillWidth: true }

          RowLayout {
            Layout.fillWidth: true
            SectionHeader {
              text: win.cs.queue && win.cs.queue.length ? strings.t("cast.queueCount").arg(I18n.formatNumber(win.cs.queue.length)) : strings.t("cast.queue")
              foreground: win.foreground
              fontFamily: win.fontFamily
              Layout.fillWidth: true
            }
            Button {
              visible: win.cs.queue && win.cs.queue.length > 0
              text: strings.t("cast.clear")
              foreground: win.foreground
              fontFamily: win.fontFamily
              fontSize: Style.font.caption
              onClicked: win.cast(["clear"])
            }
          }

          ListView {
            id: queueList
            Layout.fillWidth: true
            Layout.fillHeight: true
            clip: true
            spacing: Style.space(2)
            model: win.cs.queue || []
            boundsBehavior: Flickable.StopAtBounds
            ScrollBar.vertical: ScrollBar { policy: ScrollBar.AsNeeded }

            delegate: CursorSurface {
              id: qRow
              required property var modelData
              required property int index
              width: queueList.width
              implicitHeight: qLayout.implicitHeight + Style.spacing.rowPaddingX
              foreground: win.foreground
              current: index === win.cs.index
              hasCursor: qHover.hovered

              HoverHandler { id: qHover; cursorShape: Qt.PointingHandCursor }

              MouseArea {
                id: qMouse
                anchors.fill: parent
                cursorShape: Qt.PointingHandCursor
                onClicked: win.cast(["jump", String(qRow.index + 1)])
              }

              RowLayout {
                id: qLayout
                anchors.left: parent.left
                anchors.right: parent.right
                anchors.verticalCenter: parent.verticalCenter
                anchors.leftMargin: Style.space(10)
                anchors.rightMargin: Style.space(4)
                spacing: Style.space(8)

                Text {
                  textFormat: Text.PlainText
                  text: qRow.current ? (win.playing ? "󰐊" : (win.cs.state === "paused" ? "󰏤" : "•")) : I18n.formatNumber(qRow.index + 1)
                  color: qRow.current ? win.foreground : win.dim
                  font.family: win.fontFamily
                  font.pixelSize: Style.font.bodySmall
                  Layout.preferredWidth: Style.space(18)
                  horizontalAlignment: Text.AlignHCenter
                }
                Text {
                  textFormat: Text.PlainText
                  text: (qRow.modelData.kind === "url" ? "󰌹 " : qRow.modelData.kind === "library" ? "󰒋 " : "") + qRow.modelData.title
                  horizontalAlignment: Text.AlignLeft
                  color: win.foreground
                  font.family: win.fontFamily
                  font.pixelSize: Style.font.bodySmall
                  elide: Text.ElideMiddle
                  Layout.fillWidth: true
                }
                Text {
                  textFormat: Text.PlainText
                  visible: qRow.modelData.duration > 0 && !qRow.hasCursor
                  text: win.formatTime(qRow.modelData.duration)
                  color: win.dim
                  font.family: win.fontFamily
                  font.pixelSize: Style.font.caption
                }
                Row {
                  visible: qRow.hasCursor
                  spacing: 0
                  IconButton {
                    iconText: "󰁝"; tooltipText: strings.t("cast.tip.moveUp")
                    foreground: win.foreground; fontFamily: win.fontFamily
                    fontSize: Style.font.bodySmall
                    enabled: qRow.index > 0
                    onClicked: win.cast(["move", String(qRow.index + 1), String(qRow.index)])
                  }
                  IconButton {
                    iconText: "󰅖"; tooltipText: strings.t("cast.tip.remove")
                    foreground: win.foreground; fontFamily: win.fontFamily
                    fontSize: Style.font.bodySmall
                    onClicked: win.cast(["remove", String(qRow.index + 1)])
                  }
                }
              }
            }
          }

          Text {
            textFormat: Text.PlainText
            visible: !win.cs.queue || win.cs.queue.length === 0
            text: strings.t("cast.queueEmpty")
            color: win.dim
            font.family: win.fontFamily
            font.pixelSize: Style.font.caption
            wrapMode: Text.Wrap
            Layout.fillWidth: true
          }
        }
      }
    }
  }

  // A video's picture, 16:9, with the film glyph until (or unless) there is one
  component Thumb: Rectangle {
    id: th
    property string source: ""
    property bool playing: false
    property real glyphSize: Style.font.icon
    color: Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.06)
    border.width: th.playing ? 2 : 0
    border.color: win.accent
    clip: true
    Text {
      anchors.centerIn: parent
      visible: img.status !== Image.Ready
      textFormat: Text.PlainText
      text: "󰕧"
      color: win.foreground
      opacity: Style.iconOpacity(0.35)
      font.family: win.fontFamily
      font.pixelSize: th.glyphSize
    }
    Image {
      id: img
      anchors.fill: parent
      anchors.margins: th.border.width
      source: th.source !== "" ? "file://" + th.source : ""
      sourceSize.width: 640
      fillMode: Image.PreserveAspectCrop
      asynchronous: true
      opacity: status === Image.Ready ? 1 : 0
      Behavior on opacity { NumberAnimation { duration: Style.duration(160); easing.type: Easing.OutCubic } }
    }
    Rectangle {
      visible: th.playing
      anchors.centerIn: parent
      width: Style.space(24); height: width; radius: width / 2
      color: Style.badge
      Text {
        anchors.centerIn: parent
        textFormat: Text.PlainText
        text: "󰐊"
        color: Style.badgeInk
        font.family: win.fontFamily
        font.pixelSize: Style.font.bodySmall
      }
    }
  }
}
