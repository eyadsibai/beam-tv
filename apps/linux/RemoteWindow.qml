import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import Quickshell
import Quickshell.Io
import qs.Rimokon

// The living-room remote: TV power, speaker volume, scenes, then two tabs. Remote
// is a touchpad for the TV's pointer, remote buttons, a text box that types
// into the TV's keyboard, and a playbar while YouTube plays. Cast is what's
// being cast and the video library.
//
// A window of Beam's remote app (shell.qml): move it by dragging its header (or with
// Super+drag on Hyprland); Esc, or the desktop's close, closes it.
//
// It holds one `beam tv pipe` connection open while shown, so pointer moves
// don't start a process each.
FloatingWindow {
  id: win
  title: strings.t("remote.windowTitle")
  color: background
  implicitWidth: 460
  implicitHeight: speakerMode ? speakerHeight : tvHeight
  minimumSize: Qt.size(400, speakerMode ? speakerHeight : tvLeast)

  required property var svc       // the app's Service: TV and speaker state, casting

  Translations { id: strings; directory: Qt.resolvedUrl("i18n") }
  signal closeRequested()
  signal openCasterRequested()

  // Super+W (or any close by the compositor) hides the window; let the app unload it.
  onVisibleChanged: if (!visible) { endHold(); padOn = false; closeYouTube(); closeRequested() }

  // ---- its height ----
  // A TV's controls fill 780. A speaker's few get a window that fits them, also when the picker moves
  // between the two. Quickshell takes implicitHeight only until the window shows; after that its
  // limits size it (Hyprland goes by a floating window's limits, not by a size it asks for). A height
  // that wasn't asked for here is a tile's, or the user's: it stays, with the controls in the middle.
  readonly property int tvHeight: 780
  readonly property int tvLeast: 680
  readonly property int noLimit: 16777215
  // What a speaker's controls need: the most of it since the remote went to one, so a speaker that
  // stops answering, say, doesn't move the window. The question and the keys come and go
  property int speakerNeeds: 0
  readonly property int promptNeeds: switchPrompt.visible ? Math.ceil(switchPrompt.implicitHeight + card.spacing) : 0
  readonly property int cardNeeds: Math.ceil(card.implicitHeight + 2 * card.anchors.margins) - promptNeeds
  readonly property int keysNeed: helpShown ? Math.ceil(helpCard.implicitHeight + 2 * helpCard.anchors.margins) : 0
  readonly property int speakerHeight: Math.max(speakerNeeds + promptNeeds, cardNeeds + promptNeeds, keysNeed)
  readonly property bool speakerSaid: svc.speakerSaid
  property var asked: []        // the heights that are ours
  property bool sizeDue: true   // to be done after the next frame, when the controls have their places
  property int loosen: 0        // frames until the limits go again: the desktop has them with the first
  onSpeakerHeightChanged: sizeLater()
  onSpeakerSaidChanged: sizeLater()
  onHeightChanged: if (asked.indexOf(height) >= 0) sizeLater()
  function sizeLater() { sizeDue = true; if (scope.Window.window) scope.Window.window.update() }
  function limit(least, most) {
    if (least > maximumSize.height) maximumSize = Qt.size(noLimit, most)
    minimumSize = Qt.size(400, least)
    maximumSize = Qt.size(noLimit, most)
  }
  function fitHeight() {
    if (speakerMode && !speakerSaid) return   // there's more to show once it has said what it can do
    speakerNeeds = speakerMode ? Math.max(speakerNeeds, cardNeeds) : 0
    let wanted = speakerMode ? speakerHeight : tvHeight
    loosen = 0
    if (asked.indexOf(height) < 0) limit(Math.min(speakerMode ? wanted : tvLeast, height), noLimit)
    else if (speakerMode || height !== wanted) {
      asked = [tvHeight, wanted]
      limit(wanted, wanted)
      if (!speakerMode) { loosen = 2; scope.Window.window.update() }
    } else limit(tvLeast, noLimit)
  }
  Connections {
    target: scope.Window.window
    enabled: win.sizeDue || win.loosen > 0
    function onFrameSwapped() {
      if (win.sizeDue) { win.sizeDue = false; win.fitHeight() }
      else if (--win.loosen > 0) scope.Window.window.update()
      else win.limit(win.tvLeast, win.noLimit)
    }
  }

  readonly property color foreground: Style.foreground
  readonly property color background: Style.background
  readonly property color accent: Style.accent
  // A switch to another TV is being asked about here (the tests read it)
  readonly property bool promptShown: switchPrompt.visible
  readonly property color urgent: Style.urgent
  readonly property color dim: Style.quietFor(foreground, 1.55)
  readonly property color faint: Qt.rgba(foreground.r, foreground.g, foreground.b, 0.12)
  readonly property string fontFamily: Style.font.family

  property string tab: "remote"   // "remote" or "cast"
  property bool helpShown: false  // the ? overlay: every key, and the touchpad
  onTabChanged: { endHold(); helpShown = false }
  onHelpShownChanged: endHold()

  // A speaker on its own: its level and playback, and none of the TV's controls. Nothing here
  // goes to the TV then: no key, no pipe, no wake.
  readonly property bool speakerMode: svc.speakerMode
  readonly property bool onTv: svc.canControlTV && !speakerMode
  onSpeakerModeChanged: { if (speakerMode) { tab = "remote"; padOn = false; leaveTextBox() } sizeLater() }

  // A TV controlled over HDMI-CEC, through the cable: power, volume and its keys, but no
  // pointer, typing, apps, screenshots or casting, so those are hidden.
  readonly property bool keysOnly: !svc.tvCasts && !svc.tvTypes
  // One that takes no cast has only the first tab; it may still type (a Roku)
  readonly property bool remoteOnly: !svc.tvCasts
  onRemoteOnlyChanged: if (remoteOnly) { tab = "remote"; padOn = false }
  readonly property var keysOnlyHidden: ["remote.help.type", "remote.help.touchpad", "remote.help.speed", "remote.help.toCast"]
  // Only an LG TV's YouTube app takes a search to show on the TV itself (Shift+Enter in the
  // type box, which its hint line says)
  readonly property bool searchesOnTv: svc.tvSearchesYouTube
  readonly property var helpKeys: speakerMode ? speakerKeys : tab !== "remote" ? castKeys
      : remoteOnly ? remoteKeys.filter(function(k) { return keysOnlyHidden.indexOf(k[1]) < 0 || k[1] === "remote.help.type" && !keysOnly }) : remoteKeys

  // [key cap, what it does] for the ? overlay
  readonly property var remoteKeys: [
    ["← ↑ ↓ →", "remote.help.arrows"], ["⏎", "remote.help.ok"], ["⌫", "remote.help.back"],
    ["h", "remote.help.home"], ["Space", "remote.help.playPause"], ["/  t", "remote.help.type"],
    ["c", "remote.help.touchpad"], ["[  ]", "remote.help.speed"], ["+  −", "remote.help.volume"],
    ["m", "remote.help.mute"], ["p", "remote.help.power"], ["Tab", "remote.help.toCast"],
    ["Esc", "remote.help.close"]
  ].concat(connected && tvInfo ? [["i", "remote.key.info"]] : [])
  readonly property var speakerKeys: (svc.canPlayPause ? [["Space", "remote.help.playPause"]] : [])
    .concat([["+  −", "remote.help.volume"], ["m", "remote.help.mute"], ["Esc", "remote.help.close"]])
  readonly property var castKeys: [
    ["/  t", "remote.help.search"], ["⏎", "remote.help.castFirst"], ["+  −", "remote.help.volume"],
    ["m", "remote.help.mute"], ["p", "remote.help.power"], ["Tab", "remote.help.toRemote"],
    ["Esc", "remote.help.close"]
  ]

  property bool connected: false
  onConnectedChanged: if (!connected) endHold()
  property bool tvKeyboard: false
  // The TV-specific Info command is available on i only if the pipe reports support.
  // The on-screen Info button opens keyboard shortcuts for every TV.
  property bool tvInfo: true
  // What the pipe said last on stderr while it went on (a key the TV refused), for a while
  property string keyError: ""
  property bool choosingMove: false   // the TVs to move to are shown
  property string pipeErrors: ""   // all it said there, for when it ends
  Timer { id: keyErrorClear; interval: 5000; onTriggered: win.keyError = "" }
  property string tvGrid: ""      // "Prime Video" or "Shahid" while that app is on screen
  property string gridError: ""
  property int gridLeft: 0        // keystrokes still being walked on the app's letters
  // Just after leaving the box with Enter or for the touchpad, Backspace still
  // deletes letters (fixing a typo shouldn't send the TV Back out of its search);
  // using the remote, or the touchpad, makes it Back again.
  property bool backspaceDeletes: false
  readonly property bool typingToGrid: tvGrid !== "" && !tvKeyboard
  property string error: ""
  property string sentText: ""   // optimistic baseline for this pipe's edits
  property bool typingSent: false // even deleting all text may have left a queued edit
  property bool typingUncertain: false
  // With the touchpad on (c), plain mouse movement over it moves the TV's
  // pointer; no button needs holding. Off, it moves only while dragging.
  property bool padOn: false
  onPadOnChanged: pad.primed = false
  // "pointer": the touchpad moves the TV's pointer (LG). "dpad": the TV has none (Android
  // TV), so the pipe turns the same gestures into arrow keys, OK and rows; it says which.
  property string padKind: "pointer"
  readonly property bool padMovesFocus: padKind === "dpad"

  // Pointer moves are summed and flushed every 30 ms. Slow drags move the
  // pointer about 1:1 for small targets; fast flicks cross the screen. The
  // speed ([ and ]) scales both; the app keeps it between openings.
  property real pendingX: 0
  property real pendingY: 0
  readonly property var speeds: [0.6, 1, 1.5, 2.2, 3]
  property real speed: 1
  function stepSpeed(dir) {
    var i = speeds.indexOf(speed)
    if (i < 0) i = 1
    speed = speeds[Math.max(0, Math.min(speeds.length - 1, i + dir))]
  }
  function pointerGain(pxPerMs) { return speed * (0.9 + 2.4 * Math.min(pxPerMs, 1.5)) }

  // The TV's power state, from the pipe. With Quick Start+ an off TV still
  // answers ("Active Standby", or "Suspend") but ignores the remote, so opening the
  // remote wakes it. In "Screen Off" the TV is on, the sound playing with the panel
  // dark (#131): it stays so, with a button that turns the screen back on.
  property string power: ""
  readonly property bool screenOff: power === "Screen Off"
  readonly property bool tvOff: power !== "" && power !== "Active" && !screenOff
  property bool everConnected: false
  property bool waking: false     // a wake was sent since the remote opened
  // Whether to wake the TV is decided once per opening, on the first thing the TV says
  // (or the first failure to reach it). After that only the power switch wakes it, so
  // turning it off with the remote open keeps it off, and an unplugged TV isn't woken
  // again every time the remote retries.
  property bool wakeDecided: false
  function autoWake(needed) {
    if (wakeDecided) return
    wakeDecided = true
    if (needed && !waking && visible) wakeTv()
  }
  property bool restarting: false
  function wakeTv() {
    if (!onTv) return
    waking = true
    wakeGiveUp.restart()
    run(svc.beam(["tv", "on"]))
    send("wake")
  }
  // If it isn't up in 40 s (Wake-on-LAN off in the TV's settings, say), stop
  // claiming it's coming and offer the switch again.
  Timer { id: wakeGiveUp; interval: 40000; onTriggered: win.waking = false }

  readonly property bool tvUp: connected && !tvOff
  function togglePower() { if (tvUp) svc.setTvPower(false); else wakeTv() }

  // A pasted link plays on the TV instead of being typed into it or searched for, from
  // either box: a YouTube video in the TV's YouTube app, any other link cast (yt-dlp).
  readonly property string typed: typeBox.text.trim()
  readonly property string typedLink: linkKind(typed)
  readonly property bool typedIsLink: typedLink !== ""
  readonly property bool typedIsYouTube: typedLink === "youtube" || typedLink === "youtubeNoVideo"
  readonly property string castQuery: videoSearch.text.trim()
  readonly property string castLink: linkKind(castQuery)
  // What a box holds: "" (not a link), "web", "youtube" or "youtubeNoVideo" (Service.linkKind)
  function linkKind(text) { return svc.linkKind(text) }
  // The TV's YouTube app, where it has one: a TV that only takes casting gets the link cast
  readonly property bool hasYouTubeApp: svc.tvYouTube
  function linkHint(kind, text) {
    return kind === "youtubeNoVideo" ? "󰗃  " + svc.youTubeNoVideoMessage(text)
         : kind === "youtube" && hasYouTubeApp ? "󰗃  " + strings.t("remote.link.youtube")
         : "󰌹  " + strings.t("remote.link.other")
  }

  function run(args) { if (onTv) Quickshell.execDetached(args) }
  // Saves a screenshot of the TV to ~/Pictures, copies it, and says where it went
  // (or why it failed). The title is passed as $1, never pasted into the script.
  function takeShot() {
    run(["sh", "-c",
         'if out=$(beam ${2:+-t "$2"} tv shot 2>&1); then p=$(printf "%s\\n" "$out" | tail -n1); '
         + 'wl-copy --type image/png < "$p" 2>/dev/null; notify-send -i "$p" "$1" "$p"; '
         + 'else notify-send -u critical "$1" "$(printf "%s\\n" "$out" | tail -n1)"; fi',
         "sh", strings.t("remote.shot"), svc.target ? "=" + svc.target : ""])
  }
  function playLink(add) {
    if (!typedIsLink) return
    playLinkText(typed, add)
    fieldCleared()
    typeBox.text = ""
  }
  // The cast search's box: a link pasted there plays too, rather than matching no video
  function playCastLink(add) {
    if (castLink === "") return
    playLinkText(castQuery, add)
    videoSearch.text = ""
  }
  function playLinkText(link, add) {
    var kind = linkKind(link)
    if (kind === "youtubeNoVideo") {
      ytFailed = true
      ytStatus = svc.youTubeNoVideoMessage(link)
      ytStatusClear.restart()
    } else if (kind === "youtube" && !add && hasYouTubeApp) {
      startYouTube(link, strings.t("remote.yt.startingLink"))
    } else if (kind !== "") {
      svc.castInput([add ? "add" : "play"], [link])
    }
  }

  // YouTube draws its own letter grid, which typing can't reach, so search from
  // here (yt-dlp) and send the pick to the TV's YouTube app.
  property string ytQuery: ""     // non-empty while the results replace the touchpad
  property var ytResults: []
  property int ytIndex: 0
  property string ytStatus: ""
  property bool ytFailed: false
  readonly property bool ytShown: ytQuery !== ""

  function searchYouTube(q) {
    // A link isn't searched for (yt-dlp would find junk): it plays
    if (linkKind(q) !== "") { playLinkText(String(q).trim(), false); leaveTextBox(); return }
    ytSearch.running = false
    ytQuery = q
    ytResults = []
    ytIndex = 0
    ytFailed = false
    ytStatus = strings.t("remote.yt.searching")
    restartProc(ytSearch, svc.beam(["tv", "ytsearch", "--stdin"]), q)
    leaveTextBox()
  }
  // Shift+Enter (or the button): the TV's own YouTube app searches, and its results fill
  // the TV's screen. The remote goes back to its keys, so the arrows pick one there.
  readonly property bool canSearchOnTv: searchesOnTv && typed !== "" && !typedIsLink && !tvKeyboard && !typingToGrid && !typingUncertain
  function searchOnTv() {
    if (!canSearchOnTv || !svc.canControlTV) return
    var q = typed
    closeYouTube()
    fieldCleared()
    typeBox.text = ""
    ytFailed = false
    ytStatus = strings.t("remote.yt.searchingOnTv")
    ytStatusClear.stop()
    restartProc(ytTv, svc.beam(["youtube", "search", "--on-tv", "--stdin"]), q)
    leaveTextBox()
  }
  function playYouTube(v) {
    if (v) startYouTube(v.id, strings.t("remote.yt.starting").arg(v.title))
  }
  // It waits until the app says the video plays: waking the TV and saying it
  // again past "who's watching?" if need be. What holds it up shows meanwhile.
  function startYouTube(video, status) {
    if (!onTv) return
    ytFailed = false
    ytStatus = status
    ytStatusClear.stop()
    restartProc(ytPlay, svc.beam(["tv", "youtube", "--stdin"]), video)
  }
  // Start a search or a play afresh. A run still going is stopped and marked stale: what it
  // prints and how it ends are ignored, and the new run starts once it has exited, so a
  // stopped search can't fill in its results or turn the status into an error.
  // The search or link goes on the command's stdin (its `input`), never in its arguments,
  // which any program on this computer can read.
  function restartProc(proc, command, input) {
    var job = command ? { command: command, input: input || "" } : null
    if (proc.stale) {          // already stopping: this replaces what runs next (null: nothing)
      proc.next = job
    } else if (proc.running) {
      proc.stale = true
      proc.next = job
      proc.running = false
    } else if (job) {
      startProc(proc, job)
    }
  }
  function startProc(proc, job) {
    if (!onTv) return
    proc.input = job.input
    proc.command = job.command
    proc.stdinEnabled = true
    proc.running = true
  }
  // Called first in a process's onExited: true when that run was stopped on purpose.
  function staleExit(proc) {
    if (!proc.stale) return false
    proc.stale = false
    var next = proc.next
    proc.next = null
    if (next) startProc(proc, next)
    return true
  }
  // Outside the results the line is only news: let it go once it's old. Why something
  // failed stays a minute, to be read.
  Timer { id: ytStatusClear; interval: win.ytFailed ? 60000 : 5000; onTriggered: if (!win.ytShown) win.ytStatus = "" }
  // Focusing the scope alone would hand focus straight back to a text box,
  // its remembered focus child.
  function leaveTextBox() {
    typeBox.focus = false
    videoSearch.focus = false
    scope.forceActiveFocus()
  }
  // Key names stay in their physical keyboard order in right-to-left tooltips.
  function shortcutTip(label, shortcut) {
    return label + " \u2066(" + shortcut + ")\u2069"
  }
  function toggleHelp() {
    leaveTextBox()
    backspaceDeletes = false
    helpShown = !helpShown
  }
  function closeYouTube() {
    restartProc(ytSearch, null)
    ytQuery = ""
    ytResults = []
    ytStatus = ""
  }
  function formatDuration(sec) {
    if (!sec) return ""
    sec = Math.round(sec)
    var h = Math.floor(sec / 3600), m = Math.floor(sec % 3600 / 60), s = sec % 60
    var mm = h > 0 && m < 10 ? "0" + m : "" + m
    return (h > 0 ? h + ":" : "") + mm + ":" + (s < 10 ? "0" : "") + s
  }
  function formatViews(n) {
    if (!n) return ""
    function compact(x) { var r = Math.round(x * 10) / 10; return I18n.formatNumber(r, r % 1 ? 1 : 0) }
    if (n >= 1e9) return strings.t("remote.yt.viewsBillions").arg(compact(n / 1e9))
    if (n >= 1e6) return strings.t("remote.yt.viewsMillions").arg(compact(n / 1e6))
    if (n >= 1e3) return strings.t("remote.yt.viewsThousands").arg(I18n.formatNumber(Math.round(n / 1e3)))
    return strings.tn("remote.yt.views", n).arg(I18n.formatNumber(n))
  }

  // Videos matching the cast search, newest first. Every word must appear in the name or folder.
  readonly property var videoMatches: {
    if (castLink !== "") return []   // a link: it plays (the row under the box)
    var words = videoSearch.text.toLowerCase().split(/\s+/).filter(function(w) { return w !== "" })
    var out = []
    var all = svc.videos || []
    for (let i = 0; i < all.length && out.length < 40; i++) {
      let v = all[i]
      let hay = (String(v.name) + " " + String(v.folder)).toLowerCase()
      if (words.every(function(w) { return hay.indexOf(w) >= 0 })) out.push(v)
    }
    return out
  }

  readonly property string volumeGlyph: svc.muted ? "󰝟" : (svc.volume < 34 ? "󰕿" : (svc.volume < 67 ? "󰖀" : "󰕾"))

  Process {
    id: ytSearch
    property bool stale: false
    property var next: null
    property string input: ""
    // The input, then the end of stdin
    onStarted: { write(input + "\n"); stdinEnabled = false }
    stdout: SplitParser {
      onRead: function(line) {
        if (ytSearch.stale) return
        try { win.ytResults = win.ytResults.concat([JSON.parse(line)]) } catch (e) {}
      }
    }
    stderr: StdioCollector { id: ytSearchErr; waitForEnd: true }
    onExited: function(code) {
      if (win.staleExit(ytSearch)) return
      if (code !== 0) win.svc.logFailure(command, code, ytSearchErr.text)
      var lines = String(ytSearchErr.text || "").trim().split("\n")
      win.ytFailed = code !== 0
      win.ytStatus = code !== 0 ? (lines[lines.length - 1] || strings.t("remote.yt.searchFailed"))
                   : win.ytResults.length === 0 ? strings.t("remote.yt.nothingFound") : ""
    }
  }
  Process {
    id: ytPlay
    property bool stale: false
    property var next: null
    property string input: ""
    // The input, then the end of stdin
    onStarted: { write(input + "\n"); stdinEnabled = false }
    stdout: SplitParser {
      onRead: function(line) {
        if (ytPlay.stale) return
        if (/turning it on/.test(line)) win.ytStatus = strings.t("remote.yt.waking")
        else if (/who's watching/.test(line)) win.ytStatus = strings.t("remote.yt.pickAccount")
      }
    }
    stderr: StdioCollector { id: ytPlayErr; waitForEnd: true }
    onExited: function(code) {
      if (win.staleExit(ytPlay)) return
      if (code !== 0) win.svc.logFailure(command, code, ytPlayErr.text)
      var lines = String(ytPlayErr.text || "").trim().split("\n")
      win.ytFailed = code !== 0
      win.ytStatus = code !== 0 ? (lines[lines.length - 1] || strings.t("remote.yt.startFailed")) : strings.t("remote.yt.playing")
      ytStatusClear.restart()
    }
  }

  Process {
    id: ytTv
    property bool stale: false
    property var next: null
    property string input: ""
    property string outcome: ""   // its last line says how it went (beam's ytShown, ytLeft, ytUnsure)
    // The input, then the end of stdin
    onStarted: { outcome = ""; write(input + "\n"); stdinEnabled = false }
    stdout: SplitParser {
      onRead: function(line) {
        if (ytTv.stale) return
        ytTv.outcome = line
        if (/turning it on/.test(line)) win.ytStatus = strings.t("remote.yt.wakingForSearch")
      }
    }
    stderr: StdioCollector { id: ytTvErr; waitForEnd: true }
    onExited: function(code) {
      if (win.staleExit(ytTv)) return
      if (code !== 0) win.svc.logFailure(command, code, ytTvErr.text)
      var lines = String(ytTvErr.text || "").trim().split("\n")
      win.ytFailed = code !== 0
      win.ytStatus = code !== 0 ? (lines[lines.length - 1] || strings.t("remote.yt.searchFailed"))
                   : /wasn't sent again/.test(ytTv.outcome) ? strings.t("remote.yt.leftYouTube")
                   : /didn't say what's on screen/.test(ytTv.outcome) ? strings.t("remote.yt.searchUnsure")
                   : strings.t("remote.yt.resultsOnTv")
      ytStatusClear.restart()
    }
  }

  function send(line) { endHold(); write(line) }
  function write(line) {
    // While it rebinds to another TV nothing is sent: not to the old one, nor to the new
    // one before its pipe says it is ready
    if (svc.canControlTV && pipe.running && !rebinding) pipe.write(line + "\n")
  }
  // With a speaker, the keys that mean something for one; Space plays or pauses it. False: done here
  function speakerKey(event) {
    if (event.key === Qt.Key_Space) { if (svc.canPlay) svc.speakerPlay(true); else svc.speakerPlay(false); return false }
    return event.key === Qt.Key_Escape || event.text !== "" && "?m+=-".indexOf(event.text) >= 0
  }
  function key(name) { light(name); send("key " + name) }

  // Holding a key, as the Mac's Remote does (#189). Where the TV takes a long press of it (holdKeys,
  // as the pipe says), it's held down on the TV, and let go here; let go sooner, it was a tap. Any
  // other key goes as it's pressed, and an arrow or a volume key again and again while it's held:
  // single presses, each within the volume limits. Whatever else happens ends it (endHold).
  property var holdKeys: []
  readonly property var repeatKeys: ["UP", "DOWN", "LEFT", "RIGHT", "VOLUMEUP", "VOLUMEDOWN"]
  property var pressing: null   // { name, by: the button or the keyboard's key, longPress, held: on the TV, since, last }
  function press(name, by) {
    endHold()
    light(name)
    let longPress = connected && holdKeys.indexOf(name) >= 0
    if (!longPress) write("key " + name)
    if (!connected || !longPress && repeatKeys.indexOf(name) < 0) return
    pressing = { name: name, by: by, longPress: longPress, held: false, since: Date.now(), last: Date.now() }
    holdTimer.interval = 400
    holdTimer.restart()
  }
  function letGo(by) {
    let p = pressing
    if (!p || p.by !== by) return
    let tap = p.longPress && !p.held && Date.now() - p.since < 1000
    endHold()
    if (tap) write("key " + p.name)
  }
  function endHold() {
    let p = pressing
    if (!p) return
    pressing = null
    holdTimer.stop()
    if (p.held && pipe.running) pipe.write("release " + p.name + "\n")
  }
  Timer {
    id: holdTimer
    repeat: true
    onTriggered: {
      let p = win.pressing, now = Date.now()
      // 30 seconds at most. And this window stood still for over a second: maybe it was let go meanwhile
      if (!p || !win.svc.canControlTV || now - p.since >= 30000 || !p.held && now - p.last > 1000) { win.endHold(); return }
      p.last = now
      interval = 150
      if (!p.longPress) win.write("key " + p.name)
      else if (!p.held) { p.held = true; win.write("hold " + p.name) }
    }
  }
  // The on-screen key lights up for a moment when its keyboard key is pressed
  property string lit: ""
  function light(name) { lit = name; litOff.restart() }
  Timer { id: litOff; interval: 160; onTriggered: win.lit = "" }

  // One play/pause button. Only YouTube says whether it's playing (`playing`
  // below), and then this follows it. For other apps it remembers the last one
  // sent; if it guesses wrong, a second press fixes it.
  property bool paused: false
  function playPause() { key(paused ? "PLAY" : "PAUSE"); light("PLAYPAUSE"); paused = !paused }

  // What the TV's YouTube app is playing, from the pipe, or null: { title,
  // channel, state, position, duration }, the last two in seconds. The TV
  // doesn't say this for its apps; YouTube's own service does, so the playbar
  // is YouTube's alone.
  property var playing: null
  readonly property string playState: playing ? playing.state : ""
  readonly property int playPosition: playing ? playing.position : 0
  readonly property int playDuration: playing ? playing.duration : 0
  property int seekPreview: -1    // where the playbar is being dragged to
  function seekTo(secs) {
    seekPreview = -1
    if (!playing) return
    // Put the bar there now; the pipe's next line says where the TV really is
    playing = Object.assign({}, playing, { position: secs })
    send("seek " + secs)
  }

  // The pipe has no per-edit receipt. Losing it may leave any prefix of the
  // optimistic edits on the TV, even when sentText is now empty.
  function invalidateTyping() {
    if (typingSent || sentText !== "") typingUncertain = true
    typingSent = false
    sentText = ""
  }

  // The user has checked and cleared the TV field. Drop the local draft while
  // incremental edits are still frozen; a fresh session starts from empty.
  function startFreshTyping() {
    if (!typingUncertain || !connected || !pipe.running) return
    sentText = ""
    typingSent = false
    typeBox.text = ""
    backspaceDeletes = false
    typingUncertain = false
    typeBox.forceActiveFocus()
  }

  // The TV's field is known empty (Enter, a search, a played link): a later
  // disconnect leaves nothing on it to check.
  function fieldCleared() {
    sentText = ""
    typingSent = false
  }

  function sendTyping(line) {
    if (typingUncertain || !connected || !pipe.running || rebinding || !svc.canControlTV) return false
    typingSent = true
    send(line)
    // A write can end the process before the rest of a replacement is sent.
    if (typingUncertain || !connected || !pipe.running || rebinding || !svc.canControlTV) {
      invalidateTyping()
      return false
    }
    return true
  }

  // Type the difference between this pipe's optimistic baseline and the box.
  function syncText(now) {
    if (/^https?:\/\/\S+$/i.test(now.trim())) now = ""  // a link: take back anything typed
    if (typingUncertain) return
    // Before ready the draft waits and is sent then. It pauses typing only if
    // this pipe session had already sent something.
    if (!connected || !pipe.running) {
      invalidateTyping()
      return
    }
    var common = 0
    while (common < now.length && common < sentText.length && now[common] === sentText[common]) common++
    var removed = sentText.length - common
    var added = now.slice(common).replace(/\n/g, " ")
    if (removed > 0 && !sendTyping("del " + removed)) return
    if (added !== "" && !sendTyping("text " + added)) return
    sentText = now
  }

  Component.onCompleted: {
    // From here on fitHeight sets these, not what the controls need at any moment
    asked = [tvHeight, implicitHeight]
    minimumSize = Qt.size(400, minimumSize.height)
    svc.refreshVideos()
    if (held) { wakeDecided = true; rebinding = true }
    else svc.refreshApps(true)   // picks up a changed apps list in config.toml
    Qt.callLater(function() { scope.forceActiveFocus() })
  }

  Process {
    id: pipe
    command: win.svc.beam(["tv", "pipe"])
    environment: win.pipeEnvironment
    property string forTarget: "" // the actual child, even while its command binding changes
    running: win.live
    stdinEnabled: true
    stdout: SplitParser {
      onRead: function(line) {
        if (pipe.forTarget !== svc.target || !win.live || !pipe.running) return
        try {
          let m = JSON.parse(line)
          if (m.ready) { win.rebinding = false; win.connected = true; win.everConnected = true; win.error = ""; win.padKind = m.pad || "pointer"; win.holdKeys = m.hold_keys || []; win.tvInfo = m.info !== false; win.syncText(typeBox.text) }
          if (m.power !== undefined) {
            let wasDark = win.tvOff || win.screenOff
            win.power = m.power
            win.autoWake(win.tvOff)
            // Back on: a pointer socket opened in standby (or Screen Off) is dead, so start afresh
            if (wasDark && !win.tvOff && !win.screenOff) { win.waking = false; wakeGiveUp.stop(); win.restarting = true; pipe.running = false }
          }
          if (m.keyboard !== undefined) win.tvKeyboard = m.keyboard === true
          // The TV's own volume, changed on the TV: never a linked speaker's
          if (m.volume !== undefined && win.connected && !win.rebinding) svc.applyTvVolume(m.volume, m.muted === true)
          if (m.grid !== undefined) { win.tvGrid = m.grid || ""; win.gridError = "" }
          if (m.grid_error !== undefined) win.gridError = m.grid_error || ""
          if (m.grid_left !== undefined) win.gridLeft = m.grid_left
          if (m.playing !== undefined) {
            // On a change only: the line that comes each second would otherwise
            // undo a press of play/pause until the TV has caught up with it
            if (m.playing && m.playing.state !== win.playState) win.paused = m.playing.state === "paused"
            win.playing = m.playing
          }
        } catch (e) {}
      }
    }
    stderr: SplitParser {
      onRead: function(line) {
        if (pipe.forTarget !== svc.target) return
        win.pipeErrors = (win.pipeErrors + line + "\n").slice(-4000)
        // A command the TV refused, said as the pipe goes on: "<tool> pipe: key: <why>"
        let said = /^\S+ pipe: \S+: (.*)$/.exec(line)
        if (said) { win.keyError = said[1]; keyErrorClear.restart() }
      }
    }
    onRunningChanged: {
      if (running) { pipe.forTarget = svc.target; win.error = ""; win.pipeErrors = "" }
      else { win.connected = false; win.invalidateTyping(); svc.clearBarVolume() }
    }
    onExited: function(code) {
      if (pipe.forTarget !== svc.target || win.speakerMode) {
        win.restarting = false
        if (win.live) pipe.running = true
        return
      }
      if (code !== 0) win.svc.logFailure(command, code, win.pipeErrors)
      win.connected = false
      win.invalidateTyping()
      svc.clearBarVolume()
      win.tvKeyboard = false
      win.tvInfo = true
      win.keyError = ""
      win.tvGrid = ""
      win.gridLeft = 0
      win.playing = null
      if (code === 78) {
        // Settings migration needs the user. Do not attempt to wake or reconnect.
        win.restarting = false
        reconnect.stop()
        win.error = strings.t("service.migrationRequired")
        return
      }
      if (!win.svc.canControlTV) {
        win.restarting = false
        reconnect.stop()
        return
      }
      if (win.restarting) { win.restarting = false; win.retrying = true; if (win.live) pipe.running = true; return }
      if (code !== 0) {
        let lines = String(win.pipeErrors || "").trim().split("\n")
        win.error = lines[lines.length - 1] || strings.t("remote.lostTv")
        // Unreachable from the start: most likely off, so wake it (once)
        if (!win.everConnected && !win.notPaired) win.autoWake(true)
      }
      if (win.live) reconnect.restart()
    }
  }
  Timer { id: reconnect; interval: 3000; onTriggered: { win.retrying = true; if (win.live) pipe.running = true } }
  // Opening the remote has a TV that isn't paired ask whether to pair, once: these tries don't
  property bool retrying: false
  readonly property var pipeEnvironment: retrying ? ({ BEAM_NO_PAIRING: "1" }) : ({})
  readonly property bool notPaired: svc.tv.paired === false && !connected

  // The app moved to another TV (a switch accepted): close the pipe to the old one, let go
  // of whatever was held or half-typed for it, and take keys again once the new pipe says
  // it is ready. The new TV isn't woken: its power stays as it is.
  property bool rebinding: false
  // Opened by a request for another TV that isn't answered yet (shell.qml): nothing runs for
  // the TV the app is on. Accepted, the pipe starts on the new TV; declined, on this one; no
  // wake either way.
  property bool held: false
  readonly property bool live: visible && !held && onTv
  onLiveChanged: {
    if (!live) { reconnect.stop(); pipe.running = false }
    else if (!restarting) { retrying = false; pipe.running = true }
  }
  onHeldChanged: if (!held) svc.refreshApps(true)
  Connections {
    target: win.svc
    function onRetargeted() { win.rebind() }
  }
  function rebind() {
    endHold()
    rebinding = true
    retrying = false
    reconnect.stop()
    wakeGiveUp.stop()
    waking = false
    wakeDecided = true
    pendingX = 0
    pendingY = 0
    // Nothing held carries over: pointer mode ends, and a press on the pad when the TV
    // changed isn't a click on the new one when it's let go
    padOn = false
    pad.primed = false
    pad.travelled = 1000
    lit = ""
    // A deliberate room switch discards the old room's draft without deleting
    // anything on either TV, and starts the new pipe with an empty baseline.
    connected = false
    typingUncertain = true
    typeBox.text = ""
    fieldCleared()
    typingUncertain = false
    everConnected = false
    power = ""
    tvKeyboard = false
    tvGrid = ""
    gridError = ""
    gridLeft = 0
    playing = null
    paused = false
    seekPreview = -1
    keyError = ""
    error = ""
    if (pipe.running) { restarting = true; pipe.running = false }
    else if (live) pipe.running = true
  }

  Timer {
    id: moveFlush
    interval: 30
    repeat: true
    running: win.pendingX !== 0 || win.pendingY !== 0
    onTriggered: {
      var dx = Math.round(win.pendingX), dy = Math.round(win.pendingY)
      if (dx !== 0 || dy !== 0) win.send("move " + dx + " " + dy)
      win.pendingX -= dx
      win.pendingY -= dy
    }
  }

  // ---- the card ----
  Rectangle {
    anchors.fill: parent
    color: win.background

    FocusScope {
      id: scope
      anchors.fill: parent
      focus: true

      readonly property bool windowActive: Window.active
      onWindowActiveChanged: if (!windowActive) win.endHold()

      // Keys while no text box has focus act like the remote.
      Keys.onPressed: function(event) { keyDown(event) }
      Keys.onReleased: function(event) { if (!event.isAutoRepeat) win.letGo(event.key) }
      // The keyboard's own repeats would come too fast for a TV, and power, mute or play would flip
      // back and forth: only the volume, letters deleted and the list of results follow them
      function repeats(event) {
        return "+=-".indexOf(event.text || " ") >= 0 || event.key === Qt.Key_Backspace && win.backspaceDeletes && typeBox.text !== ""
          || (event.key === Qt.Key_Up || event.key === Qt.Key_Down) && win.ytShown && win.ytResults.length > 0
      }
      function keyDown(event) {
        if (event.isAutoRepeat && !repeats(event)) { event.accepted = true; return }
        if (!event.isAutoRepeat) win.endHold()
        var k = event.key
        if (k === Qt.Key_Backspace && win.backspaceDeletes && typeBox.text !== "") {
          typeBox.text = typeBox.text.slice(0, -1)
          event.accepted = true
          return
        }
        win.backspaceDeletes = false
        if (win.speakerMode && !win.speakerKey(event)) { event.accepted = true; return }
        if (event.text === "?") { win.toggleHelp(); event.accepted = true; return }
        if (win.helpShown && k === Qt.Key_Escape) { win.helpShown = false; event.accepted = true; return }
        // Any other key closes the help and does what it does, so / or t never type behind it
        if (win.helpShown) win.helpShown = false
        if (k === Qt.Key_Tab) { if (!win.remoteOnly) win.tab = win.tab === "remote" ? "cast" : "remote"; event.accepted = true; return }
        if (k === Qt.Key_Escape) {
          if (win.ytShown) win.closeYouTube()
          else if (win.padOn) win.padOn = false
          else win.closeRequested()
          event.accepted = true
          return
        }
        if (event.text === "p") { win.togglePower(); event.accepted = true; return }
        if (event.text === "m") { win.svc.toggleMute(); event.accepted = true; return }
        if (event.text === "+" || event.text === "=") { win.svc.nudgeVolume(5, event.isAutoRepeat); event.accepted = true; return }
        if (event.text === "-") { win.svc.nudgeVolume(-5, event.isAutoRepeat); event.accepted = true; return }
        if (win.tab === "cast") {
          if (event.text === "/" || event.text === "t") { videoSearch.forceActiveFocus(); event.accepted = true }
          return
        }
        var map = {}
        map[Qt.Key_Up] = "UP"; map[Qt.Key_Down] = "DOWN"; map[Qt.Key_Left] = "LEFT"; map[Qt.Key_Right] = "RIGHT"
        map[Qt.Key_Return] = "ENTER"; map[Qt.Key_Enter] = "ENTER"; map[Qt.Key_Backspace] = "BACK"
        map[Qt.Key_Home] = "HOME"
        if (win.ytShown) {  // the results take arrows and Enter
          let n = win.ytResults.length
          if (k === Qt.Key_Down && n) { win.ytIndex = Math.min(n - 1, win.ytIndex + 1); event.accepted = true; return }
          if (k === Qt.Key_Up && n) { win.ytIndex = Math.max(0, win.ytIndex - 1); event.accepted = true; return }
          if ((k === Qt.Key_Return || k === Qt.Key_Enter) && n) { win.playYouTube(win.ytResults[win.ytIndex]); event.accepted = true; return }
        }
        if (k === Qt.Key_Space) { win.playPause(); event.accepted = true }
        else if (win.remoteOnly && event.text === "c") { event.accepted = true }
        else if (win.keysOnly && ["c", "/", "t", "[", "]"].indexOf(event.text) >= 0) { event.accepted = true }  // no pointer or typing
        else if (event.text === "c") { win.padOn = !win.padOn; event.accepted = true }
        else if (map[k] !== undefined) { win.press(map[k], k); event.accepted = true }
        else if (event.text === "/" || event.text === "t") { typeBox.forceActiveFocus(); event.accepted = true }
        else if (event.text === "h") { win.press("HOME", k); event.accepted = true }
        else if (event.text === "i" && win.connected && win.tvInfo) { win.key("INFO"); event.accepted = true }
        else if (event.text === "]") { win.stepSpeed(1); event.accepted = true }
        else if (event.text === "[") { win.stepSpeed(-1); event.accepted = true }
      }

      ColumnLayout {
        id: card
        anchors.fill: parent
        anchors.margins: Style.space(18)
        spacing: Style.space(10)
        // A speaker's controls, in a window larger than they need: together, as wide as a hand moves
        readonly property real most: win.speakerMode ? Style.space(460) : Number.POSITIVE_INFINITY
        // Right-to-left languages mirror the card; the D-pad, touchpad, playback
        // buttons and seek bars below opt out, since they stand for the TV's own
        // directions.
        LayoutMirroring.enabled: I18n.rightToLeft
        LayoutMirroring.childrenInherit: true

        // ---- header: drag it to move the remote ----
        Item {
          Layout.fillWidth: true
          implicitHeight: headerRow.implicitHeight

          // Dragging the header moves the window, as a title bar would.
          MouseArea {
            anchors.fill: parent
            cursorShape: Qt.OpenHandCursor
            onPressed: function(mouse) {
              win.leaveTextBox()
              if (!parent.Window.window || !parent.Window.window.startSystemMove()) mouse.accepted = false
            }
          }

          RowLayout {
            id: headerRow
            anchors.left: parent.left
            anchors.right: parent.right
            spacing: Style.space(12)
            Text {
              textFormat: Text.PlainText
              text: win.speakerMode ? "󰓃" : "󰔂"
              color: win.foreground
              opacity: (win.speakerMode ? win.svc.sonosReachable : win.tvUp) ? 1 : Style.iconOpacity(0.5)
              font.family: win.fontFamily
              font.pixelSize: Style.font.display
            }
            ColumnLayout {
              Layout.fillWidth: true
              spacing: 0
              Text {
                textFormat: Text.PlainText
                text: win.speakerMode ? win.svc.speakerLabel(win.svc.pickedSpeaker) : win.svc.targetLabel || strings.t("remote.windowTitle")
                color: win.foreground
                font.family: win.fontFamily
                font.pixelSize: Style.font.title
                font.bold: true
              }
              Text {
                textFormat: Text.PlainText
                Layout.fillWidth: true
                elide: Text.ElideRight
                text: win.svc.migrationPending ? strings.t("service.migrationRequired")
                    : win.speakerMode ? win.svc.lastError || win.svc.actionStatus || win.svc.speakerState
                    : win.waking && (win.tvOff || !win.connected) ? strings.t("remote.status.waking")
                    : win.tvOff ? (win.power === "off" ? strings.t("remote.status.offUnreachable") : strings.t("remote.status.off").arg(win.power))
                    : win.notPaired ? strings.t("remote.status.notPaired")
                    : win.error !== "" ? win.error
                    : win.keyError !== "" ? win.keyError
                    : win.svc.lastError !== "" ? win.svc.lastError
                    : win.svc.actionStatus !== "" ? win.svc.actionStatus
                    : !win.svc.canControlTV && win.svc.needsSetup ? strings.t("remote.status.setup")
                    : win.svc.loaded && !win.svc.canControlTV && win.svc.tvs.length === 0 ? strings.t("remote.status.noTV")
                    : win.screenOff ? strings.t("remote.status.screenOff")
                    : win.connected ? (win.svc.appName ? strings.t("remote.status.onApp").arg(win.svc.appName) : strings.t("remote.status.on"))
                    : strings.t("remote.status.connecting")
                color: win.svc.migrationPending ? win.urgent
                     : win.speakerMode ? (win.svc.lastError !== "" || win.svc.speakerGone ? win.urgent : win.dim)
                     : win.waking && (win.tvOff || !win.connected) ? win.accent
                     : win.error !== "" || win.keyError !== "" || win.notPaired || win.tvOff || win.svc.lastError !== "" ? win.urgent : win.dim
                font.family: win.fontFamily
                font.pixelSize: Style.font.bodySmall
              }
            }
            // Screen Off: the picture back (the pipe's wake turns the screen on)
            Button {
              visible: win.screenOff && win.connected
              iconText: "\u{F0379}"
              tooltipText: strings.t("remote.screenOn")
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.send("wake")
            }
            // What's on the TV, seen from here: a screenshot, or a window that follows it
            Button {
              visible: win.tvUp && !win.keysOnly
              iconText: "\u{F0100}"
              tooltipText: strings.t("remote.shot")
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.takeShot()
            }
            Button {
              visible: win.tvUp && !win.keysOnly
              iconText: "\u{F0208}"
              tooltipText: strings.t("remote.peek")
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.run(win.svc.beam(["tv", "peek"]))
            }
            // What's on this TV goes on on another one, picked below
            Button {
              visible: win.svc.moveTargets.length > 0
              iconText: "\u{F04E1}"
              tooltipText: strings.t("remote.move")
              selected: win.choosingMove
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: { win.leaveTextBox(); win.choosingMove = !win.choosingMove }
            }
            ToggleSwitch {
              id: powerSwitch
              visible: !win.speakerMode
              mainAction: true
              checked: win.tvUp
              busy: win.waking || (win.svc.busy && win.svc.actionKind === "power")
              foreground: win.foreground
              onToggled: win.togglePower()
              Tip {
                visible: powerSwitch.containsMouse
                text: win.tvUp ? strings.t("remote.powerOff") : strings.t("remote.powerOn")
                fontFamily: win.fontFamily
              }
            }
            Button {
              visible: win.tab === "cast" || win.speakerMode
              iconText: "\u{F0625}"
              tooltipText: win.shortcutTip(strings.t(win.speakerMode ? "remote.help.title" : "remote.help.titleCast"), "?")
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.toggleHelp()
            }
            Button {
              iconText: "󰅖"
              tooltipText: strings.t("remote.close")
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.closeRequested()
            }
          }
        }

        // In a taller window they're in the middle, where neither the question nor a status moves them
        Item {
          visible: win.speakerMode
          Layout.fillHeight: true
          Layout.verticalStretchFactor: 1
          Layout.maximumHeight: Math.max(0, (win.height - Math.max(win.speakerNeeds, win.cardNeeds)) / 2)
        }

        // ---- more than one TV or speaker: ask for another. It asks first, as a command does ----
        Flow {
          visible: win.svc.devices.length > 1
          Layout.fillWidth: true
          Layout.maximumWidth: card.most
          Layout.alignment: Qt.AlignHCenter
          spacing: Style.space(4)
          Repeater {
            model: win.svc.devices
            Button {
              required property var modelData
              text: modelData.label
              iconText: modelData.type === "speaker" ? "󰓃" : win.svc.speakers.length > 0 ? "󰔂" : ""
              tooltipText: modelData.about
              selected: modelData.current
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: { win.leaveTextBox(); if (modelData.current) win.svc.dropSwitch(); else win.svc.askSwitch("", "remote", modelData.id, modelData.type === "speaker") }
            }
          }
        }

        // ---- move what's on the TV: to which one, and how it's going (in the touchpad, where there is one) ----
        Flow {
          visible: win.choosingMove && win.svc.moveTargets.length > 0
          Layout.fillWidth: true
          Layout.maximumWidth: card.most
          Layout.alignment: Qt.AlignHCenter
          spacing: Style.space(4)
          Repeater {
            model: win.svc.moveTargets
            Button {
              required property var modelData
              text: strings.t("remote.moveTo").arg(win.svc.tvLabel(modelData.id))
              iconText: "\u{F04E1}"
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: { win.leaveTextBox(); win.choosingMove = false; win.svc.moveTo(modelData.id) }
            }
          }
        }
        MoveSaid {
          visible: text !== "" && !touchpad.visible
          Layout.fillWidth: true
          Layout.maximumWidth: card.most
          Layout.alignment: Qt.AlignHCenter
        }

        // ---- asked to move to another TV: until answered, it stays on this one ----
        SwitchPrompt {
          id: switchPrompt
          visible: !!win.svc.pendingSwitch
          Layout.fillWidth: true
          Layout.maximumWidth: card.most
          Layout.alignment: Qt.AlignHCenter
          text: win.svc.pendingSwitch ? strings.t("remote.switch.ask").arg(strings.t(win.svc.pendingSwitch.window === "cast" ? "remote.switch.cast" : "remote.switch.remote"))
            .arg(win.svc.pendingSwitch.fromLabel).arg(win.svc.pendingSwitch.toLabel) : ""
          acceptText: win.svc.pendingSwitch ? strings.t("remote.switch.accept").arg(win.svc.pendingSwitch.toLabel) : ""
          declineText: win.svc.pendingSwitch ? strings.t("remote.switch.decline").arg(win.svc.pendingSwitch.fromLabel) : ""
          foreground: win.foreground
          accent: win.accent
          fontFamily: win.fontFamily
          onAccepted: win.svc.answerSwitch(win.svc.pendingSwitch.id, true)
          onDeclined: win.svc.answerSwitch(win.svc.pendingSwitch.id, false)
        }

        // ---- Volume: the speaker when one is set up, else the TV's own ----
        RowLayout {
          Layout.fillWidth: true
          Layout.maximumWidth: card.most
          Layout.alignment: Qt.AlignHCenter
          spacing: Style.space(10)
          enabled: win.svc.volumeReachable
          opacity: enabled ? 1.0 : 0.5
          IconButton {
            iconText: win.volumeGlyph
            tooltipText: win.svc.hasSonos ? strings.t(win.svc.muted ? "remote.speakerUnmute" : "remote.speakerMute").arg(win.svc.speakerBrand) : strings.t(win.svc.muted ? "remote.tvUnmute" : "remote.tvMute")
            foreground: win.foreground
            fontFamily: win.fontFamily
            Layout.alignment: Qt.AlignVCenter
            onClicked: win.svc.toggleMute()
          }
          LevelSlider {
            id: volumeSlider
            visible: win.svc.volumeLevel
            Layout.fillWidth: true
            minimum: 0
            maximum: 100
            step: 2
            integer: true
            value: win.svc.volume
            opacity: win.svc.muted ? 0.5 : 1.0
            onReleased: function(v) { win.svc.setVolume(v) }
            onRightClicked: win.svc.toggleMute()
            HoverHandler { id: volumeHover }
            Tip {
              visible: volumeHover.hovered && !volumeSlider.dragging
              text: win.shortcutTip(strings.t("remote.help.volume"), "+  −")
              fontFamily: win.fontFamily
            }
          }
          // No level to show (HDMI-CEC without an audio system): the keys below step it
          Item { visible: !win.svc.volumeLevel; Layout.fillWidth: true }
          Text {
            textFormat: Text.PlainText
            text: win.svc.volumeReachable && win.svc.volumeLevel ? I18n.formatNumber(win.svc.volume) : "—"
            color: win.foreground
            font.family: win.fontFamily
            font.pixelSize: Style.font.bodySmall
            horizontalAlignment: Text.AlignRight
            Layout.preferredWidth: Style.space(26)
            Layout.alignment: Qt.AlignVCenter
          }
        }

        // ---- a speaker's playback, where it takes that (a Sonos) ----
        RowLayout {
          visible: win.svc.canPlayPause
          Layout.fillWidth: true
          Layout.maximumWidth: card.most
          Layout.alignment: Qt.AlignHCenter
          spacing: Style.space(10)
          Button {
            visible: win.svc.canPlay
            Layout.fillWidth: true
            text: strings.t("service.play")
            iconText: "󰐊"
            bordered: true
            foreground: win.foreground
            fontFamily: win.fontFamily
            onClicked: win.svc.speakerPlay(true)
          }
          Button {
            visible: win.svc.canPause
            Layout.fillWidth: true
            text: strings.t("service.pause")
            iconText: "󰏤"
            bordered: true
            foreground: win.foreground
            fontFamily: win.fontFamily
            onClicked: win.svc.speakerPlay(false)
          }
        }
        Item { visible: win.speakerMode; Layout.fillHeight: true; Layout.verticalStretchFactor: 0 }

        // ---- scenes ----
        RowLayout {
          visible: win.svc.scenes.length > 0 && !win.speakerMode
          Layout.fillWidth: true
          spacing: Style.space(4)
          Repeater {
            model: win.svc.scenes
            Button {
              required property var modelData
              Layout.fillWidth: true
              Layout.preferredWidth: 1
              text: modelData.name.charAt(0).toUpperCase() + modelData.name.slice(1)
              iconText: modelData.name === "off" ? "󰐥" : (modelData.name === "night" ? "󰖔" : (modelData.name === "movie" ? "󰿎" : "󰐊"))
              tooltipText: modelData.description || ""
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.svc.runScene(modelData.name)
            }
          }
        }

        // ---- tabs ----
        RowLayout {
          visible: !win.remoteOnly && !win.speakerMode
          Layout.fillWidth: true
          spacing: Style.space(4)
          Repeater {
            model: [
              { id: "remote", label: "remote.tab.remote", glyph: "󰑔" },
              { id: "cast", label: "remote.tab.cast", glyph: "󰐾" }
            ]
            Button {
              required property var modelData
              Layout.fillWidth: true
              Layout.preferredWidth: 1
              text: strings.t(modelData.label)
              iconText: modelData.glyph
              tooltipText: strings.t("remote.tab.tooltip")
              selected: win.tab === modelData.id
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: { win.tab = modelData.id; win.leaveTextBox() }
            }
          }
        }

        // ================= Remote tab =================
        ColumnLayout {
          visible: win.tab === "remote" && !win.speakerMode
          Layout.fillWidth: true
          Layout.fillHeight: true
          spacing: Style.space(10)

          TextField {
            id: typeBox
            visible: !win.keysOnly
            Layout.fillWidth: true
            foreground: win.foreground
            font.family: win.fontFamily
            font.pixelSize: Style.font.body
            placeholderText: win.typingToGrid ? strings.t("remote.type.searchApp").arg(win.tvGrid) : strings.t("remote.type.placeholder")
            onTextChanged: win.syncText(text)
            onActiveFocusChanged: if (activeFocus) { win.endHold(); win.backspaceDeletes = false }
            Tip {
              visible: typeBox.hovered && !typeBox.activeFocus
              text: win.shortcutTip(strings.t("remote.help.type"), "/  t")
              fontFamily: win.fontFamily
            }
            onAccepted: {
              if (win.typedIsLink) { win.playLink(false); return }
              // The desktop search (yt-dlp) never touches the TV's field, so it
              // runs even while live typing is paused.
              if (!win.tvKeyboard && !win.typingToGrid && win.typed !== "") {
                let q = win.typed
                win.fieldCleared()
                text = ""
                win.searchYouTube(q)
                return
              }
              if (win.typingUncertain) return
              // The app searches as you type, so Enter means done: back to the remote
              // keys to pick a result. The box keeps mirroring what the TV holds.
              if (win.typingToGrid) {
                win.leaveTextBox()
                win.backspaceDeletes = true
                return
              }
              win.send("enter")
              win.fieldCleared()
              text = ""
            }
            Keys.onPressed: function(event) {
              if (event.key === Qt.Key_Escape) {
                if (!win.typingUncertain) {
                  win.sentText = ""
                  text = ""
                }
                win.leaveTextBox()
                event.accepted = true
              } else if ((event.key === Qt.Key_Return || event.key === Qt.Key_Enter)
                         && (event.modifiers & Qt.ShiftModifier) && win.canSearchOnTv) {
                win.searchOnTv()
                event.accepted = true
              } else if (event.key === Qt.Key_Down || event.key === Qt.Key_Up) {
                // A one-line box has no use for them: they step out of it onto the
                // TV, toward the results, as they would on the TV's own keyboard.
                win.leaveTextBox()
                win.press(event.key === Qt.Key_Down ? "DOWN" : "UP", event.key)
                event.accepted = true
              }
            }
          }
          RowLayout {
            visible: !win.keysOnly && win.typingUncertain
            Layout.fillWidth: true
            spacing: Style.space(8)
            Text {
              textFormat: Text.PlainText
              Layout.fillWidth: true
              wrapMode: Text.Wrap
              text: strings.t("remote.type.uncertain")
              color: win.urgent
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
            Button {
              enabled: win.connected && pipe.running
              text: strings.t("remote.type.startFresh")
              foreground: win.foreground
              fontFamily: win.fontFamily
              bordered: true
              onClicked: win.startFreshTyping()
            }
          }
          RowLayout {
            visible: win.typedIsLink
            Layout.fillWidth: true
            spacing: Style.space(8)
            Text {
              textFormat: Text.PlainText
              Layout.fillWidth: true
              elide: Text.ElideRight
              text: win.linkHint(win.typedLink, win.typed)
              wrapMode: Text.Wrap
              maximumLineCount: 2
              color: win.foreground
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
            Button {
              visible: win.typedLink !== "youtubeNoVideo"
              text: strings.t("remote.link.play")
              iconText: "󰐊"
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.playLink(false)
            }
            Button {
              visible: !win.typedIsYouTube || !win.hasYouTubeApp && win.typedLink === "youtube"
              text: strings.t("remote.link.queue")
              iconText: "󰐕"
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.playLink(true)
            }
          }
          RowLayout {
            visible: win.canSearchOnTv
            Layout.fillWidth: true
            spacing: Style.space(8)
            Item { Layout.fillWidth: true }
            Button {
              text: strings.t("remote.yt.searchOnTv")
              iconText: "󰗃"
              tooltipText: strings.t("remote.yt.searchOnTvTip")
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.searchOnTv()
            }
          }
          // How a pasted YouTube link is getting on (results show their own)
          Text {
            visible: !win.ytShown && !win.typedIsLink && win.ytStatus !== ""
            textFormat: Text.PlainText
            Layout.fillWidth: true
            wrapMode: Text.Wrap
            text: "󰗃  " + win.ytStatus
            color: win.ytFailed ? win.urgent : win.accent
            font.family: win.fontFamily
            font.pixelSize: Style.font.caption
          }
          Text {
            visible: !win.keysOnly && !win.typingUncertain && !win.typedIsLink && (typeBox.activeFocus || win.tvKeyboard || win.typingToGrid || win.backspaceDeletes)
            textFormat: Text.PlainText
            Layout.fillWidth: true
            wrapMode: Text.Wrap
            text: win.tvKeyboard
              ? "󰌌  " + strings.t("remote.hint.tvKeyboard")
              : win.typingToGrid && win.gridError !== "" ? "󰀦  " + win.gridError
              : win.typingToGrid && win.gridLeft > 0
                ? "󰔟  " + strings.t(typeBox.activeFocus ? "remote.hint.gridLeftFocused" : "remote.hint.gridLeft")
                    .arg(I18n.formatNumber(win.gridLeft))
              : win.typingToGrid && typeBox.activeFocus ? "󰌌  " + strings.t("remote.hint.gridTyping").arg(win.tvGrid)
              : win.typingToGrid ? "󰑔  " + strings.t(win.backspaceDeletes ? "remote.hint.keysBackspace" : "remote.hint.keys")
              : strings.t(win.searchesOnTv ? "remote.hint.defaultLg" : "remote.hint.default")
            color: win.typingToGrid && win.gridError !== "" ? win.urgent
                 : win.tvKeyboard || win.typingToGrid ? win.accent : win.dim
            font.family: win.fontFamily
            font.pixelSize: Style.font.caption
          }

          // ---- YouTube results (in the touchpad's place) ----
          ColumnLayout {
            visible: win.ytShown
            Layout.fillWidth: true
            Layout.fillHeight: true
            Layout.minimumHeight: Style.space(140)
            spacing: Style.space(6)

            RowLayout {
              Layout.fillWidth: true
              spacing: Style.space(8)
              Text {
                textFormat: Text.PlainText
                Layout.fillWidth: true
                elide: Text.ElideRight
                text: "󰗃  " + win.ytQuery
                color: win.foreground
                font.family: win.fontFamily
                font.pixelSize: Style.font.body
                font.bold: true
              }
              Button {
                iconText: "󰅖"
                tooltipText: strings.t("remote.yt.back")
                foreground: win.foreground
                fontFamily: win.fontFamily
                onClicked: win.closeYouTube()
              }
            }
            Text {
              visible: win.ytStatus !== ""
              textFormat: Text.PlainText
              Layout.fillWidth: true
              wrapMode: Text.Wrap
              text: win.ytStatus
              color: win.ytFailed ? win.urgent : win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
            ListView {
              id: ytList
              Layout.fillWidth: true
              Layout.fillHeight: true
              clip: true
              spacing: Style.space(2)
              model: win.ytResults
              currentIndex: win.ytIndex
              boundsBehavior: Flickable.StopAtBounds
              ScrollBar.vertical: ScrollBar { policy: ScrollBar.AsNeeded }
              onCurrentIndexChanged: positionViewAtIndex(currentIndex, ListView.Contain)

              delegate: CursorSurface {
                id: ytRow
                required property var modelData
                required property int index
                width: ytList.width
                implicitHeight: ytLayout.implicitHeight + Style.spacing.rowPaddingX
                foreground: win.foreground
                hasCursor: ytHover.hovered || index === win.ytIndex

                HoverHandler { id: ytHover; cursorShape: Qt.PointingHandCursor }
                MouseArea {
                  anchors.fill: parent
                  cursorShape: Qt.PointingHandCursor
                  onClicked: { win.ytIndex = ytRow.index; win.playYouTube(ytRow.modelData) }
                }

                RowLayout {
                  id: ytLayout
                  anchors.left: parent.left
                  anchors.right: parent.right
                  anchors.verticalCenter: parent.verticalCenter
                  anchors.leftMargin: Style.space(6)
                  anchors.rightMargin: Style.space(6)
                  spacing: Style.space(10)

                  Image {
                    Layout.preferredWidth: Style.space(96)
                    Layout.preferredHeight: Style.space(54)
                    source: "https://i.ytimg.com/vi/" + ytRow.modelData.id + "/mqdefault.jpg"
                    fillMode: Image.PreserveAspectCrop
                    asynchronous: true
                    sourceSize.width: 192
                  }
                  ColumnLayout {
                    Layout.fillWidth: true
                    spacing: Style.space(1)
                    Text {
                      textFormat: Text.PlainText
                      Layout.fillWidth: true
                      text: ytRow.modelData.title
                      color: win.foreground
                      font.family: win.fontFamily
                      font.pixelSize: Style.font.bodySmall
                      wrapMode: Text.Wrap
                      maximumLineCount: 2
                      elide: Text.ElideRight
                    }
                    Text {
                      textFormat: Text.PlainText
                      Layout.fillWidth: true
                      text: {
                        var v = ytRow.modelData
                        var bits = [v.channel, v.live ? strings.t("remote.yt.live") : win.formatDuration(v.duration), win.formatViews(v.views)]
                        return bits.filter(function(b) { return b }).join(" · ")
                      }
                      color: ytRow.modelData.live ? win.urgent : win.dim
                      font.family: win.fontFamily
                      font.pixelSize: Style.font.caption
                      elide: Text.ElideRight
                    }
                  }
                }
              }
            }
          }

          // ---- over HDMI-CEC, in the touchpad's place: what works, and the TV's input ----
          ColumnLayout {
            visible: win.keysOnly
            Layout.fillWidth: true
            Layout.fillHeight: true
            spacing: Style.space(10)
            Item { Layout.fillHeight: true }
            Text {
              Layout.fillWidth: true
              textFormat: Text.PlainText
              wrapMode: Text.Wrap
              horizontalAlignment: Text.AlignHCenter
              text: strings.t("remote.cec.hint")   // no glyph in front: it would set the line left to right
              color: win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
            Button {
              Layout.alignment: Qt.AlignHCenter
              text: strings.t("remote.cec.input")
              iconText: "\u{F0379}"
              tooltipText: strings.t("remote.cec.inputTip")
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.run(win.svc.beam(["tv", "input"]))
            }
            Item { Layout.fillHeight: true }
          }

          // ---- touchpad ----
          Rectangle {
            id: touchpad
            visible: !win.ytShown && !win.keysOnly
            Layout.fillWidth: true
            Layout.fillHeight: true
            Layout.minimumHeight: Style.space(140)
            color: pad.pressed || win.padOn ? Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.08)
                               : Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.04)
            border.width: win.padOn ? 2 : 1
            border.color: win.padOn || pad.containsMouse ? win.accent : win.faint
            radius: Style.cornerRadius
            LayoutMirroring.enabled: false
            LayoutMirroring.childrenInherit: true

            Text {
              visible: win.svc.inputs.length === 0 && win.svc.moveSaid === ""   // they're there
              anchors.centerIn: parent
              anchors.verticalCenterOffset: -Style.space(10)
              textFormat: Text.PlainText
              text: "\u{F0D76}"
              color: win.padOn ? win.accent : win.foreground
              opacity: Style.iconOpacity(win.padOn ? 0.55 : 0.14)
              font.family: win.fontFamily
              font.pixelSize: Style.space(56)
            }
            Text {
              visible: win.svc.inputs.length === 0 && win.svc.moveSaid === ""
              anchors.horizontalCenter: parent.horizontalCenter
              anchors.bottom: parent.bottom
              anchors.bottomMargin: Style.space(12)
              width: parent.width - Style.space(24)
              horizontalAlignment: Text.AlignHCenter
              elide: Text.ElideRight
              textFormat: Text.PlainText
              text: strings.t(win.padMovesFocus ? (win.padOn ? "remote.pad.dpadOnShort" : "remote.pad.dpadOffShort")
                                                : (win.padOn ? "remote.pad.onShort" : "remote.pad.offShort"))
              color: win.padOn ? win.accent : win.dim
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
            // The pointer speed; [ and ] change it
            Text {
              anchors.right: parent.right
              anchors.top: parent.top
              anchors.margins: Style.space(10)
              textFormat: Text.PlainText
              text: strings.t("remote.pad.speedShort").arg(I18n.formatNumber(win.speed, win.speed % 1 ? 1 : 0))
              color: win.speed !== 1 ? win.accent : win.dim
              opacity: win.speed !== 1 || win.padOn ? 1 : Style.textOpacity(0.6)
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }

            Tip {
              visible: pad.containsMouse && !pad.pressed && !win.padOn
              text: win.shortcutTip(strings.t("remote.help.touchpad"), "c") + "\n" + win.shortcutTip(strings.t("remote.help.speed"), "[  ]")
              fontFamily: win.fontFamily
            }
            MouseArea {
              id: pad
              anchors.fill: parent
              hoverEnabled: true
              acceptedButtons: Qt.LeftButton | Qt.RightButton
              cursorShape: Qt.CrossCursor
              property real lastX: 0
              property real lastY: 0
              property real lastT: 0
              property real travelled: 0
              property bool primed: false   // lastX/lastY hold a real position

              // Endless pad: near an edge the cursor is put back in the middle
              // (Hyprland), so one long swipe can cross the whole TV. Motion until
              // the cursor lands there is the warp itself, not the user, so it's skipped.
              readonly property real edge: Math.min(28, width / 8, height / 8)
              property bool warping: false
              function recentre(mouse) {
                var cx = width / 2, cy = height / 2
                warping = true
                warpGuard.restart()
                win.run(["sh", "-c",
                  "p=$(hyprctl cursorpos) && x=${p%,*} && y=${p#*, } && " +
                  "hyprctl eval \"hl.dispatch(hl.dsp.cursor.move({ x = $((x + $1)), y = $((y + $2)) }))\"",
                  "sh", String(Math.round(cx - mouse.x)), String(Math.round(cy - mouse.y))])
              }
              Timer { id: warpGuard; interval: 250; onTriggered: { pad.warping = false; pad.primed = false } }

              onExited: primed = false
              // Reaching for the pad means typing is over, so c and the arrows are
              // the remote's again rather than letters in the box.
              onEntered: if (typeBox.activeFocus) { win.leaveTextBox(); win.backspaceDeletes = true }

              onPressed: function(mouse) {
                win.leaveTextBox()
                win.backspaceDeletes = false
                lastX = mouse.x; lastY = mouse.y; lastT = Date.now(); travelled = 0; primed = true
              }
              onPositionChanged: function(mouse) {
                if (!pressed && !win.padOn) return
                var now = Date.now()
                if (warping) {
                  if (Math.abs(mouse.x - width / 2) < 40 && Math.abs(mouse.y - height / 2) < 40) {
                    warping = false
                    warpGuard.stop()
                    lastX = mouse.x; lastY = mouse.y; lastT = now; primed = true
                  }
                  return
                }
                if (!primed) { lastX = mouse.x; lastY = mouse.y; lastT = now; primed = true; return }
                var dx = mouse.x - lastX, dy = mouse.y - lastY
                var dt = Math.max(1, now - lastT)
                lastX = mouse.x; lastY = mouse.y; lastT = now
                travelled += Math.abs(dx) + Math.abs(dy)
                var gain = win.pointerGain(Math.sqrt(dx * dx + dy * dy) / dt)
                win.pendingX += dx * gain
                win.pendingY += dy * gain
                if (mouse.x < edge || mouse.y < edge || mouse.x > width - edge || mouse.y > height - edge)
                  recentre(mouse)
              }
              onReleased: function(mouse) {
                if (travelled > 6) return
                if (mouse.button === Qt.RightButton) win.key("BACK")
                else win.send("click")
              }
              onWheel: function(wheel) {
                if (wheel.angleDelta.y === 0) return   // sideways only: the TV has no sideways scroll
                var steps = Math.round(-wheel.angleDelta.y / 120) || (wheel.angleDelta.y > 0 ? -1 : 1)
                win.send("scroll " + steps)
              }
            }

            // How a move is going, at the pad's bottom, so that no key moves
            Rectangle {
              visible: win.svc.moveSaid !== ""
              anchors.left: parent.left
              anchors.right: parent.right
              anchors.bottom: parent.bottom
              anchors.margins: Style.space(6)
              height: padMoveSaid.implicitHeight + Style.space(12)
              radius: Style.cornerRadius
              color: win.background
              MoveSaid {
                id: padMoveSaid
                anchors.fill: parent
                anchors.margins: Style.space(6)
                horizontalAlignment: Text.AlignHCenter
              }
            }

            // ---- an input's on the TV: the others, at the pad's top, beside its speed, so that no key moves ----
            Item {
              visible: win.svc.offersInputs && !win.padOn
              anchors.left: parent.left
              anchors.right: parent.right
              anchors.top: parent.top
              anchors.margins: Style.space(6)
              anchors.rightMargin: Style.space(48)
              height: inputsRow.implicitHeight
              MouseArea { anchors.fill: parent; enabled: win.svc.inputs.length > 0 }   // a press between two of them isn't the pad's
              Flow {
                id: inputsRow
                anchors.left: parent.left
                anchors.right: parent.right
                spacing: Style.space(4)
                LayoutMirroring.enabled: I18n.rightToLeft
                LayoutMirroring.childrenInherit: true
                Button {
                  text: strings.t("remote.inputs")
                  iconText: "\u{F0841}"
                  tooltipText: strings.t("remote.inputsTip")
                  bordered: true
                  selected: win.svc.inputs.length > 0
                  foreground: win.foreground
                  fontFamily: win.fontFamily
                  onClicked: win.svc.toggleInputs()
                }
                Repeater {
                  model: win.svc.inputs
                  Button {
                    required property var modelData
                    text: modelData.connected === false ? strings.t("remote.inputEmpty").arg(modelData.label || modelData.id) : modelData.label || modelData.id
                    bordered: true
                    foreground: win.foreground
                    fontFamily: win.fontFamily
                    onClicked: win.svc.chooseInput(modelData)
                  }
                }
              }
            }
          }

          // ---- apps: your favourites (apps in config.toml) this TV can open, equal widths, four a row ----
          GridLayout {
            Layout.fillWidth: true
            visible: !win.keysOnly && appRepeater.count > 0   // CEC can't open apps
            columns: Math.max(1, Math.min(4, appRepeater.count))
            columnSpacing: Style.space(4)
            rowSpacing: Style.space(4)
            Repeater {
              id: appRepeater
              model: win.svc.appButtons
              Button {
                required property var modelData
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                text: modelData.label
                iconText: modelData.icon || "󰻏"   // a TV with a play button when beam has no icon
                tooltipText: strings.t("remote.app.open").arg(modelData.label)
                bordered: true
                foreground: win.foreground
                fontFamily: win.fontFamily
                onClicked: win.svc.openApp(modelData.id, modelData.label)
              }
            }
          }

          // ---- D-pad: arrows round a big OK; Back and Settings on one side, Home and Info on the other ----
          RowLayout {
            Layout.fillWidth: true
            Layout.topMargin: Style.space(4)
            Layout.bottomMargin: Style.space(4)
            LayoutMirroring.enabled: false
            LayoutMirroring.childrenInherit: true
            spacing: 0

            ColumnLayout {
              Layout.fillWidth: true
              Layout.preferredWidth: 1
              Layout.maximumWidth: Number.POSITIVE_INFINITY  // else no wider than its keys
              Layout.preferredHeight: dpad.height
              RoundKey { Layout.alignment: Qt.AlignHCenter; glyph: "󰁮"; tip: strings.t("remote.key.back"); keyName: "BACK" }
              Item { Layout.fillHeight: true }
              RoundKey { Layout.alignment: Qt.AlignHCenter; glyph: "󰒓"; tip: strings.t("remote.key.settings"); keyName: "MENU"; onClicked: win.key("MENU") }
            }

            Item {
              id: dpad
              Layout.preferredWidth: implicitWidth
              implicitWidth: Style.space(184)
              implicitHeight: implicitWidth
              Rectangle {
                anchors.fill: parent
                radius: width / 2
                color: Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, Style.normalFillAlpha)
                border.width: 1
                border.color: Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.18)
              }
              RoundKey {
                flat: true; size: Style.space(54)
                anchors.horizontalCenter: parent.horizontalCenter; anchors.top: parent.top; anchors.topMargin: Style.space(4)
                glyph: "󰁝"; tip: win.shortcutTip(strings.t("remote.key.up"), "↑"); keyName: "UP"
              }
              RoundKey {
                flat: true; size: Style.space(54)
                anchors.horizontalCenter: parent.horizontalCenter; anchors.bottom: parent.bottom; anchors.bottomMargin: Style.space(4)
                glyph: "󰁅"; tip: win.shortcutTip(strings.t("remote.key.down"), "↓"); keyName: "DOWN"
              }
              RoundKey {
                flat: true; size: Style.space(54)
                anchors.verticalCenter: parent.verticalCenter; anchors.left: parent.left; anchors.leftMargin: Style.space(4)
                glyph: "󰁍"; tip: win.shortcutTip(strings.t("remote.key.left"), "←"); keyName: "LEFT"
              }
              RoundKey {
                flat: true; size: Style.space(54)
                anchors.verticalCenter: parent.verticalCenter; anchors.right: parent.right; anchors.rightMargin: Style.space(4)
                glyph: "󰁔"; tip: win.shortcutTip(strings.t("remote.key.right"), "→"); keyName: "RIGHT"
              }
              RoundKey {
                anchors.centerIn: parent
                size: Style.space(72)
                emphasized: true
                label: strings.t("remote.key.okLabel")
                tip: strings.t("remote.key.ok")
                keyName: "ENTER"
              }
            }

            ColumnLayout {
              Layout.fillWidth: true
              Layout.preferredWidth: 1
              Layout.maximumWidth: Number.POSITIVE_INFINITY  // else no wider than its keys
              Layout.preferredHeight: dpad.height
              RoundKey { Layout.alignment: Qt.AlignHCenter; glyph: "󰋜"; tip: strings.t("remote.key.home"); keyName: "HOME" }
              Item { Layout.fillHeight: true }
              RoundKey { Layout.alignment: Qt.AlignHCenter; glyph: "󰋽"; tip: win.shortcutTip(strings.t("remote.help.title"), "?"); onClicked: win.toggleHelp() }
            }
          }

          // ---- what YouTube is playing: click or drag the bar to jump there ----
          ColumnLayout {
            visible: win.playing !== null
            Layout.fillWidth: true
            spacing: Style.space(2)

            Text {
              textFormat: Text.PlainText
              Layout.fillWidth: true
              elide: Text.ElideRight
              text: {
                var p = win.playing
                if (!p) return ""
                var glyph = p.state === "paused" ? "󰏤" : (p.state === "buffering" ? "󰑓" : "󰐊")
                if (p.state === "ad") return glyph + "  " + strings.t("remote.play.ad")
                // No length to draw the bar against (Android TV doesn't say one): where it is
                var at = !(p.duration > 0) && p.position > 0 ? " · " + win.svc.formatTime(p.position) : ""
                return glyph + "  " + (p.title || p.app) + (p.channel ? " · " + p.channel : "") + at
              }
              color: win.foreground
              font.family: win.fontFamily
              font.pixelSize: Style.font.bodySmall
            }
            RowLayout {
              visible: win.playDuration > 0 && win.playState !== "ad"
              Layout.fillWidth: true
              LayoutMirroring.enabled: false
              LayoutMirroring.childrenInherit: true
              spacing: Style.space(8)
              Text {
                textFormat: Text.PlainText
                text: win.svc.formatTime(win.seekPreview >= 0 ? win.seekPreview : win.playPosition)
                color: win.seekPreview >= 0 ? win.accent : win.dim
                font.family: win.fontFamily
                font.pixelSize: Style.font.caption
              }
              LevelSlider {
                Layout.fillWidth: true
                minimum: 0
                maximum: Math.max(1, win.playDuration)
                step: 10
                integer: true
                value: win.playPosition
                onMoved: function(v) { win.seekPreview = v }
                onCanceled: win.seekPreview = -1
                onReleased: function(v) { win.seekTo(v) }
              }
              Text {
                textFormat: Text.PlainText
                text: win.svc.formatTime(win.playDuration)
                color: win.dim
                font.family: win.fontFamily
                font.pixelSize: Style.font.caption
              }
            }
          }

          // TV volume on the left, playback on the right, each a pill of keys
          RowLayout {
            Layout.fillWidth: true
            LayoutMirroring.enabled: false
            LayoutMirroring.childrenInherit: true
            spacing: Style.space(8)
            KeyGroup {
              RoundKey { flat: true; glyph: "󰝞"; tip: strings.t("remote.key.volumeDown"); keyName: "VOLUMEDOWN" }
              RoundKey { flat: true; glyph: "󰝟"; tip: strings.t("remote.key.mute"); keyName: "MUTE"; onClicked: win.key("MUTE") }
              RoundKey { flat: true; glyph: "󰝝"; tip: strings.t("remote.key.volumeUp"); keyName: "VOLUMEUP" }
            }
            Item { Layout.fillWidth: true }
            KeyGroup {
              RoundKey { flat: true; glyph: "󰑟"; tip: strings.t("remote.key.rewind"); onClicked: win.svc.tvKey("rew") }
              RoundKey {
                emphasized: true
                keyName: "PLAYPAUSE"
                glyph: win.paused ? "󰐊" : "󰏤"
                tip: strings.t(win.paused ? "remote.key.play" : "remote.key.pause")
                onClicked: win.playPause()
              }
              RoundKey { flat: true; glyph: "󰈑"; tip: strings.t("remote.key.forward"); onClicked: win.svc.tvKey("ff") }
              RoundKey { flat: true; glyph: "󰓛"; tip: strings.t("remote.key.stop"); onClicked: win.svc.tvKey("stop") }
            }
          }
        }

        // ================= Cast tab =================
        ColumnLayout {
          visible: win.tab === "cast"
          Layout.fillWidth: true
          Layout.fillHeight: true
          spacing: Style.space(8)

          // What's playing: name, progress (drag to seek), play/pause, next, stop.
          ColumnLayout {
            visible: win.svc.casting || win.svc.castState === "failed"
            Layout.fillWidth: true
            spacing: Style.space(6)

            RowLayout {
              Layout.fillWidth: true
              spacing: Style.space(8)
              Text {
                textFormat: Text.PlainText
                text: win.svc.castState === "paused" ? "󰏤" : (win.svc.castState === "starting" ? "󰑓" : "󰐊")
                color: win.foreground
                font.family: win.fontFamily
                font.pixelSize: Style.font.icon
                Layout.alignment: Qt.AlignVCenter
              }
              ColumnLayout {
                Layout.fillWidth: true
                spacing: Style.space(1)
                Text {
                  textFormat: Text.PlainText
                  Layout.fillWidth: true
                  text: win.svc.castName
                  color: win.foreground
                  font.family: win.fontFamily
                  font.pixelSize: Style.font.body
                  elide: Text.ElideMiddle
                }
                Text {
                  textFormat: Text.PlainText
                  Layout.fillWidth: true
                  text: {
                    var s = win.svc
                    var parts = [s.castState === "starting" ? (s.castMessage || strings.t("remote.cast.starting"))
                      : s.castState === "paused" ? strings.t("remote.cast.paused")
                      : s.castState === "failed" ? (s.castMessage || strings.t("remote.cast.failed"))
                      : strings.t("remote.cast.playing")]
                    if (s.castMessage && (s.castState === "playing" || s.castState === "paused")) parts.push(s.castMessage)   // a jump the TV refused, say
                    if (s.queueLength > 1)
                      parts.push(strings.t("remote.cast.position")
                        .arg(I18n.formatNumber(s.cs.index + 1)).arg(I18n.formatNumber(s.queueLength)))
                    if (s.castSubtitles) parts.push(strings.t("remote.cast.subtitles"))
                    return parts.join(" · ")
                  }
                  color: win.dim
                  font.family: win.fontFamily
                  font.pixelSize: Style.font.caption
                  wrapMode: Text.Wrap
                  maximumLineCount: 2
                  elide: Text.ElideRight
                }
              }
              IconButton {
                visible: win.svc.casting
                iconText: win.svc.castState === "playing" ? "󰏤" : "󰐊"
                tooltipText: win.svc.castState === "playing" ? strings.t("remote.cast.pause") : strings.t("remote.cast.play")
                foreground: win.foreground
                fontFamily: win.fontFamily
                onClicked: win.svc.toggleCast()
              }
              IconButton {
                visible: win.svc.casting && win.svc.hasNext
                iconText: "󰒭"
                tooltipText: strings.t("remote.cast.next")
                foreground: win.foreground
                fontFamily: win.fontFamily
                onClicked: win.svc.nextCast()
              }
              IconButton {
                visible: win.svc.casting
                iconText: "󰓛"
                tooltipText: strings.t("remote.cast.stop")
                foreground: win.foreground
                fontFamily: win.fontFamily
                onClicked: win.svc.stopCast()
              }
            }
            RowLayout {
              visible: win.svc.castCanSeek && win.svc.castDuration > 0
              Layout.fillWidth: true
              LayoutMirroring.enabled: false
              LayoutMirroring.childrenInherit: true
              spacing: Style.space(8)
              Text {
                textFormat: Text.PlainText
                text: win.svc.formatTime(win.svc.castPosition)
                color: win.dim
                font.family: win.fontFamily
                font.pixelSize: Style.font.caption
              }
              LevelSlider {
                Layout.fillWidth: true
                minimum: 0
                maximum: Math.max(1, win.svc.castDuration)
                step: 5
                integer: true
                value: Math.max(0, win.svc.castPosition)
                onReleased: function(v) { win.svc.seekCast(v) }
              }
              Text {
                textFormat: Text.PlainText
                text: win.svc.formatTime(win.svc.castDuration)
                color: win.dim
                font.family: win.fontFamily
                font.pixelSize: Style.font.caption
              }
            }
          }

          TextField {
            id: videoSearch
            Layout.fillWidth: true
            foreground: win.foreground
            font.family: win.fontFamily
            placeholderText: (win.svc.videos || []).length > 0
              ? strings.tn("remote.cast.search", win.svc.videos.length).arg(I18n.formatNumber(win.svc.videos.length))
              : strings.t("remote.cast.noVideos")
            Tip {
              visible: videoSearch.hovered && !videoSearch.activeFocus
              text: win.shortcutTip(strings.t("remote.help.search"), "/  t")
              fontFamily: win.fontFamily
            }
            Keys.onPressed: function(event) {
              if (event.key === Qt.Key_Escape) {
                if (text !== "") text = ""
                else win.leaveTextBox()
                event.accepted = true
              }
            }
            onAccepted: {
              if (win.castLink !== "") win.playCastLink(false)
              else if (win.videoMatches.length > 0) win.svc.cast(win.videoMatches[0].path)
            }
          }

          // A pasted link: what Enter does with it
          RowLayout {
            visible: win.castLink !== ""
            Layout.fillWidth: true
            spacing: Style.space(8)
            Text {
              textFormat: Text.PlainText
              Layout.fillWidth: true
              elide: Text.ElideRight
              wrapMode: Text.Wrap
              maximumLineCount: 2
              text: win.linkHint(win.castLink, win.castQuery)
              color: win.foreground
              font.family: win.fontFamily
              font.pixelSize: Style.font.caption
            }
            Button {
              visible: win.castLink !== "youtubeNoVideo"
              text: strings.t("remote.link.play")
              iconText: "󰐊"
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.playCastLink(false)
            }
            Button {
              visible: win.castLink === "web" || win.castLink === "youtube" && !win.hasYouTubeApp
              text: strings.t("remote.link.queue")
              iconText: "󰐕"
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.playCastLink(true)
            }
          }
          // How a link played from here is getting on, or why it didn't
          Text {
            visible: win.castLink === "" && !win.ytShown && win.ytStatus !== ""
            textFormat: Text.PlainText
            Layout.fillWidth: true
            wrapMode: Text.Wrap
            text: "󰗃  " + win.ytStatus
            color: win.ytFailed ? win.urgent : win.accent
            font.family: win.fontFamily
            font.pixelSize: Style.font.caption
          }

          ListView {
            id: videoList
            Layout.fillWidth: true
            Layout.fillHeight: true
            clip: true
            spacing: Style.space(2)
            model: win.videoMatches
            boundsBehavior: Flickable.StopAtBounds
            ScrollBar.vertical: ScrollBar { policy: ScrollBar.AsNeeded }
            delegate: ActionRow {
              required property var modelData
              required property int index
              width: videoList.width
              glyph: modelData.path === win.svc.castPath && win.svc.casting ? "󰐊" : "󰕧"
              label: modelData.name
              detail: modelData.folder + " · " + win.svc.formatSize(modelData.size)
                + (modelData.subtitles ? " · " + strings.t("remote.cast.subtitles") : "")
                + (index === 0 && videoSearch.activeFocus && videoSearch.text !== "" ? " · Enter" : "")
              onActivated: win.svc.cast(modelData.path)
            }
          }
          Text {
            textFormat: Text.PlainText
            visible: videoSearch.text !== "" && win.castLink === "" && win.videoMatches.length === 0
            Layout.fillWidth: true
            text: strings.t("remote.cast.noMatch")
            color: win.dim
            font.family: win.fontFamily
            font.pixelSize: Style.font.bodySmall
          }

          RowLayout {
            Layout.fillWidth: true
            spacing: Style.space(4)
            Button {
              Layout.fillWidth: true
              text: strings.t("remote.cast.caster")
              iconText: "󰐾"
              tooltipText: strings.t("remote.cast.casterTooltip")
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.openCasterRequested()
            }
            Button {
              Layout.fillWidth: true
              text: strings.t("remote.cast.browse")
              iconText: "󰉋"
              tooltipText: strings.t("remote.cast.browseTooltip")
              bordered: true
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.svc.browseVideo()
            }
          }
        }
      }

      // ---- ?: every key, and how the touchpad works ----
      Rectangle {
        id: help
        anchors.fill: parent
        visible: win.helpShown
        color: win.background
        MouseArea { anchors.fill: parent; onClicked: win.helpShown = false }

        ColumnLayout {
          id: helpCard
          anchors.fill: parent
          anchors.margins: Style.space(18)
          spacing: Style.space(14)
          LayoutMirroring.enabled: I18n.rightToLeft
          LayoutMirroring.childrenInherit: true

          RowLayout {
            Layout.fillWidth: true
            Text {
              Layout.fillWidth: true
              textFormat: Text.PlainText
              text: strings.t(win.tab === "remote" ? "remote.help.title" : "remote.help.titleCast")
              color: win.foreground
              font.family: win.fontFamily
              font.pixelSize: Style.font.title
              font.bold: true
            }
            Button {
              iconText: "󰅖"
              tooltipText: win.shortcutTip(strings.t("remote.help.close"), "Esc")
              foreground: win.foreground
              fontFamily: win.fontFamily
              onClicked: win.helpShown = false
            }
          }

          GridLayout {
            Layout.fillWidth: true
            columns: 2
            columnSpacing: Style.space(16)
            rowSpacing: Style.space(8)
            Repeater {
              model: win.helpKeys
              delegate: Item {
                required property var modelData
                required property int index
                Layout.row: index
                Layout.column: 0
                implicitWidth: keyCap.implicitWidth + Style.space(14)
                implicitHeight: keyCap.implicitHeight + Style.space(6)
                Layout.minimumWidth: Style.space(64)
                Rectangle {
                  anchors.fill: parent
                  radius: Style.space(4)
                  color: Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.08)
                  border.width: 1
                  border.color: Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.18)
                }
                Text {
                  id: keyCap
                  anchors.centerIn: parent
                  textFormat: Text.PlainText
                  text: modelData[0]
                  color: win.foreground
                  font.family: win.fontFamily
                  font.pixelSize: Style.font.caption
                  font.bold: true
                }
              }
            }
            Repeater {
              model: win.helpKeys
              delegate: Text {
                required property var modelData
                required property int index
                Layout.row: index
                Layout.column: 1
                Layout.fillWidth: true
                textFormat: Text.PlainText
                elide: Text.ElideRight
                text: strings.t(modelData[1])
                color: win.foreground
                font.family: win.fontFamily
                font.pixelSize: Style.font.bodySmall
              }
            }
          }

          Text {
            visible: win.tab === "remote" && !win.keysOnly && !win.speakerMode
            Layout.fillWidth: true
            wrapMode: Text.Wrap
            textFormat: Text.PlainText
            text: strings.t(win.padMovesFocus ? "remote.help.touchpadAboutDpad" : "remote.help.touchpadAbout")
            color: win.dim
            font.family: win.fontFamily
            font.pixelSize: Style.font.caption
            lineHeight: 1.25
          }
          Item { Layout.fillHeight: true }
        }
      }
    }
  }

  component ActionRow: CursorSurface {
    id: row
    property string glyph: ""
    property string label: ""
    property string detail: ""
    signal activated()

    hasCursor: rowMouse.containsMouse
    foreground: win.foreground
    implicitHeight: rowLayout.implicitHeight + Style.spacing.rowPaddingX

    MouseArea {
      id: rowMouse
      anchors.fill: parent
      hoverEnabled: true
      cursorShape: Qt.PointingHandCursor
      onClicked: row.activated()
    }

    RowLayout {
      id: rowLayout
      anchors.left: parent.left
      anchors.right: parent.right
      anchors.verticalCenter: parent.verticalCenter
      anchors.leftMargin: Style.space(10)
      anchors.rightMargin: Style.space(10)
      spacing: Style.space(10)

      Text {
        textFormat: Text.PlainText
        text: row.glyph
        color: win.foreground
        font.family: win.fontFamily
        font.pixelSize: Style.font.icon
        Layout.alignment: Qt.AlignVCenter
      }
      ColumnLayout {
        Layout.fillWidth: true
        spacing: Style.space(1)
        Text {
          textFormat: Text.PlainText
          Layout.fillWidth: true
          text: row.label
          color: win.foreground
          font.family: win.fontFamily
          font.pixelSize: Style.font.body
          elide: Text.ElideRight
        }
        Text {
          textFormat: Text.PlainText
          visible: text !== ""
          Layout.fillWidth: true
          text: row.detail
          color: win.dim
          font.family: win.fontFamily
          font.pixelSize: Style.font.caption
          elide: Text.ElideRight
        }
      }
    }
  }

  // A round key: on its own ring, flat on a D-pad or in a KeyGroup, or filled (OK, play).
  component RoundKey: Item {
    id: rk
    property string glyph: ""
    property string label: ""
    property string tip: ""
    property bool flat: false
    property bool emphasized: false
    property real size: Style.space(42)
    property string keyName: ""   // lights up when win.key() sends it
    // Pressed and let go, not clicked, so that it can be held
    readonly property bool holds: win.repeatKeys.concat("ENTER", "HOME", "BACK").indexOf(keyName) >= 0
    readonly property bool down: rkMouse.pressed || keyName !== "" && (win.lit === keyName || win.pressing !== null && win.pressing.name === keyName)
    signal clicked()
    implicitWidth: size
    implicitHeight: size

    Rectangle {
      anchors.fill: parent
      radius: width / 2
      scale: rk.down ? 0.93 : 1
      Behavior on scale { NumberAnimation { duration: Style.duration(90); easing.type: Easing.OutCubic } }
      color: rk.emphasized
        ? Style.mainKeyFill(rk.down ? 0.34 : rkMouse.containsMouse ? 0.26 : 0.18)
        : Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b,
                  rk.down ? Style.pressedFillAlpha : rkMouse.containsMouse ? Style.hoverFillAlpha * 1.6
                  : rk.flat ? 0 : Style.normalFillAlpha)
      border.width: rk.flat ? 0 : 1
      border.color: rk.emphasized ? win.accent : Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.18)
    }
    Text {
      anchors.centerIn: parent
      textFormat: Text.PlainText
      text: rk.label !== "" ? rk.label : rk.glyph
      color: rk.emphasized ? Style.mainKeyInk : win.foreground
      font.family: win.fontFamily
      font.pixelSize: rk.label !== "" ? Style.font.title : Math.round(rk.size * 0.42)
      font.bold: rk.label !== ""
    }
    MouseArea {
      id: rkMouse
      anchors.fill: parent
      hoverEnabled: true
      cursorShape: Qt.PointingHandCursor
      onClicked: if (!rk.holds) rk.clicked()
      onPressed: if (rk.holds) win.press(rk.keyName, rk)
      onReleased: win.letGo(rk)
      onCanceled: win.endHold()
      onContainsMouseChanged: if (pressed && !containsMouse) win.endHold()
    }
    Tip {
      visible: rkMouse.containsMouse && rk.tip !== ""
      text: rk.tip
      fontFamily: win.fontFamily
    }
  }

  component MoveSaid: Text {
    textFormat: Text.PlainText
    text: win.svc.moveSaid
    color: win.svc.moveFailed ? win.urgent : win.dim
    font.family: win.fontFamily
    font.pixelSize: Style.font.bodySmall
    wrapMode: Text.WordWrap
  }

  // Keys that belong together, in one pill
  component KeyGroup: Rectangle {
    default property alias keys: groupRow.data
    implicitWidth: groupRow.implicitWidth + Style.space(6)
    implicitHeight: groupRow.implicitHeight + Style.space(6)
    radius: height / 2
    color: Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, Style.normalFillAlpha)
    border.width: 1
    border.color: Qt.rgba(win.foreground.r, win.foreground.g, win.foreground.b, 0.18)
    Row {
      id: groupRow
      anchors.centerIn: parent
      spacing: Style.space(2)
    }
  }
}
