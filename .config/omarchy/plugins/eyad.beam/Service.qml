import QtQuick
import Quickshell
import Quickshell.Io
import qs.Commons as Commons

// State and actions for the living-room widget. Everything goes through the
// `beam` command (~/.local/bin/beam), so the widget follows the default TV and the
// speaker in ~/.config/beam/config.toml like the terminal does.
Item {
  id: root

  property var settings: ({})

  Commons.Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  property bool loaded: false
  property var tv: ({})
  // The speaker linked to the TV (Sonos, HEOS or MusicCast), from beam status's "speaker"
  property var sonos: ({})
  property var screen: ({})
  property var scenes: []
  property string lastError: ""
  property string heldError: ""   // the failure holdError says, which its timer may clear
  property string actionStatus: ""
  // The `beam` command isn't on PATH (the plugin was installed without the CLI tools).
  property bool missingCli: false
  // Probe status at the normal backed-off interval to notice explicit conversion.
  property bool migrationPending: false
  // No device has been set up yet (`beam setup` never ran).
  readonly property bool needsSetup: loaded && setup.configured === false
  property var setup: ({})
  // Every TV set up (`beam tvs`), for switching between them when there's more than one
  property var tvs: []

  // Optimistic values so controls react immediately; -1 / "" means "follow
  // the last status".
  property int _volume: -1
  property int _tvPower: -1
  property int _screenActive: -1

  readonly property bool tvReachable: tv.reachable === true
  // A speaker-only home is configured, but has no target for TV commands.
  // A saved standby TV or a reachable explicit host is still a valid target.
  readonly property bool canControlTV: loaded && !missingCli && !migrationPending && (tvs.length > 0 || tvReachable)
  readonly property bool tvOn: _tvPower === -1 ? tv.on === true : _tvPower === 1
  // An LG TV in Screen Off: on, the sound playing, the panel dark. The power switch shows
  // it on, and turns the TV off; the panel's screen row (and a button in the remote)
  // turns the screen back on, as beam tv on does.
  readonly property bool tvScreenOff: tvOn && _tvPower === -1 && tv.screen_off === true
  readonly property bool sonosReachable: sonos.reachable === true
  readonly property bool sonosMuted: sonos.muted === true
  // Volume is the speaker's when one is linked, else the TV's own speakers,
  // the same as `beam vol`.
  readonly property bool hasSonos: !!sonos.host
  // What to call it: the brand people see on the box
  readonly property string speakerBrand: ({ heos: "HEOS", musiccast: "MusicCast" })[String(sonos.kind || "")] || "Sonos"
  readonly property bool volumeReachable: hasSonos ? sonosReachable : tvOn
  readonly property bool muted: hasSonos ? sonosMuted : tv.muted === true
  readonly property var _reportedVolume: hasSonos ? sonos.volume : tv.volume
  readonly property int volume: _volume >= 0 ? _volume : (_reportedVolume === undefined || _reportedVolume === null ? 0 : _reportedVolume)
  // A TV over HDMI-CEC reports a level only through an audio system (a soundbar or receiver);
  // without one, the volume can only step up and down.
  readonly property bool volumeLevel: hasSonos || tv.backend !== "cec" || (tv.volume !== undefined && tv.volume !== null)
  readonly property bool screenActive: _screenActive === -1 ? screen.active === true : _screenActive === 1
  readonly property string screenMode: String(screen.mode || "")
  readonly property string screenOutput: String(screen.output || "")
  // "extend" (the TV is an extra monitor with its own workspaces) or "mirror" (it shows this screen)
  readonly property string screenLayout: String(screen.layout || "")
  readonly property bool screenStreaming: screen.streaming === true
  readonly property string screenSummary: !screenActive ? ""
      : screenMode === "headless" ? strings.t("service.screen.virtual")
      : screenLayout === "mirror" ? strings.t(screenStreaming ? "service.screen.mirroring" : "service.screen.mirroringConnecting")
      : strings.t(screenStreaming ? "service.screen.extended" : "service.screen.extendedConnecting")
  // The sleep timer (`beam tv off --in 45m`): when the TV turns off, in ms since the epoch,
  // or 0. A clock ticks while one runs, so the minutes left stay right between polls.
  property real sleepEnd: 0
  property real now: Date.now()
  readonly property bool sleeping: sleepEnd > now
  readonly property int sleepMinutes: sleeping ? Math.max(1, Math.ceil((sleepEnd - now) / 60000)) : 0
  readonly property string sleepSummary: sleepMinutes > 0
      ? strings.tn("service.sleep", sleepMinutes).arg(Commons.I18n.formatNumber(sleepMinutes)) : ""
  readonly property string sleepClock: {
    if (!sleeping) return ""
    var d = new Date(sleepEnd), m = d.getMinutes()
    return Commons.I18n.formatNumber(d.getHours()) + ":" + (m < 10 ? Commons.I18n.formatNumber(0) : "") + Commons.I18n.formatNumber(m)
  }
  Timer {
    interval: 15000
    repeat: true
    running: root.sleepEnd > 0
    onTriggered: root.now = Date.now()
  }
  readonly property bool anyReachable: tvReachable || sonosReachable || screenActive
  // What to call the app on screen: beam names it (`beam status --json`), the same as on
  // the Mac; a webOS screen that isn't an app (Live TV, Home, ...) comes translated.
  readonly property string appName: tv.app_builtin ? strings.t("service.app." + tv.app_builtin)
      : String(tv.app_name || (tv.app && tv.app !== "?" ? tv.app : ""))
  // What plays, by its title, when the TV says (an Android TV with network debugging)
  // Any app on the TV sets it, and the bar's tooltip reads markup: no angle brackets
  readonly property string nowTitle: tv.playing && tv.playing.title ? String(tv.playing.title).replace(/</g, "‹").replace(/>/g, "›") : ""
  readonly property bool busy: actionProcess.running
  readonly property bool playing: String(sonos.playback || "") === "PLAYING"
  property string runningLabel: ""
  // What the running action is, for showing a spinner in the right place:
  // "power", "screen", "scene", "key", or "" when nothing runs.
  property string actionKind: ""

  // Casting goes through the cast service (~/.local/bin/cast), which keeps playing
  // when the panel closes. `cast watch` streams its state while the panel is open.
  property var videos: []
  property var cs: ({ state: "idle", queue: [], index: -1, position: 0, duration: 0 })
  property bool watchCast: false
  readonly property bool casting: ["preparing", "starting", "playing", "paused"].indexOf(cs.state) >= 0
  readonly property string castPath: String(cs.src || "")
  readonly property string castName: String(cs.title || "")
  readonly property string castState: cs.state === "error" ? "failed" : (cs.state === "playing" || cs.state === "paused" ? cs.state : "starting")
  readonly property string castMessage: String(cs.message || "")
  readonly property int castPosition: cs.position || 0
  readonly property int castDuration: cs.duration || 0
  readonly property bool castSubtitles: cs.subtitles === true
  readonly property int queueLength: cs.queue ? cs.queue.length : 0
  readonly property bool hasNext: cs.index + 1 < queueLength

  readonly property int refreshIntervalSec: {
    var n = parseInt(String(settings && settings.refreshIntervalSec !== undefined ? settings.refreshIntervalSec : 30), 10)
    return isFinite(n) ? Math.max(10, Math.min(600, n)) : 30
  }
  property bool fastPolling: false

  // `beam mpris`: TV playback and casting as a desktop media player, so the media keys
  // and Omarchy's player widget control them. It only shows up while something plays
  // on the TV. Off with the "Media keys" setting.
  readonly property bool mediaKeys: !(settings && settings.mediaKeys === false)
  property int mprisFailures: 0
  property bool mprisWaiting: false
  Process {
    id: mprisProcess
    command: ["beam", "mpris"]
    running: root.mediaKeys && !root.missingCli && !root.migrationPending && !root.mprisWaiting && root.mprisFailures < 6
    stderr: SplitParser { onRead: function(line) { console.log("eyad.beam: " + line) } }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, "")
      if (code === 78) {
        root.migrationPending = true
        mprisRetry.stop()
        root.mprisWaiting = false
        return
      }
      if (root.migrationPending) return
      // 0: another copy already runs it, or it was told to stop. Otherwise try again,
      // waiting longer each time, and give up after 6 failures.
      if (code === 0) return
      root.mprisFailures++
      root.mprisWaiting = true
      mprisRetry.interval = Math.min(600, 15 * Math.pow(2, root.mprisFailures)) * 1000
      mprisRetry.restart()
    }
  }
  Timer {
    id: mprisRetry
    onTriggered: root.mprisWaiting = false
  }

  // "TV on · YouTube", "TV off", ...: the TV's line in the panel and the tooltip.
  readonly property string tvSummary: !loaded ? strings.t("service.checking")
      : !tvReachable ? strings.t("service.tvOff")
      : tvScreenOff ? strings.t("service.tvScreenOff")
      : tvOn ? (nowTitle || appName ? strings.t("service.tvOnApp").arg(nowTitle || appName) : strings.t("service.tvOn"))
      : strings.t("service.tvStandby")

  readonly property string summary: {
    if (missingCli) return strings.t("service.missingCli")
    if (!loaded) return strings.t("service.checking")
    if (needsSetup) return strings.t("service.needsSetup")
    var parts = canControlTV ? [tvSummary] : []
    // Only mention the speaker when one is set up.
    if (hasSonos) {
      if (sonosReachable) parts.push(sonosMuted ? strings.t("service.speakerMuted").arg(speakerBrand) : strings.t("service.speakerVolume").arg(speakerBrand).arg(Commons.I18n.formatNumber(volume)))
      else parts.push(strings.t("service.speakerNotFound").arg(speakerBrand))
    }
    if (screenActive) parts.push(strings.t("service.screen").arg(screenSummary))
    if (sleeping) parts.push(sleepSummary)
    return parts.join(" · ")
  }

  function refresh() {
    if (statusProcess.running) return
    statusProcess.running = true
  }

  // The app buttons: your favourites (apps in config.toml) the current TV can open, from `beam apps
  // --json`. Asked again when the TV changes, when the remote opens, and while the panel
  // or remote is open (fastPolling), when the TV answers after a list made without it or
  // at most once a minute (beam keeps the TV's own list for 10 minutes).
  property var apps: []
  property string _appsFor: ""      // the TV the buttons are for
  property bool _appsChecked: false
  property double _appsAt: 0
  property bool _appsMadeReachable: false   // the TV answered when the list was made
  property bool _appsForcePending: false    // asked for while one ran (apps in config.toml may have changed)
  readonly property var appButtons: apps.filter(function(a) { return a.available === true && a.id })
  readonly property string _appsKey: String(tv.id || "") + "/" + String(tv.backend || "")
  function refreshApps(force) {
    var key = _appsKey
    if (key !== _appsFor) apps = []   // another TV: none of the old buttons may apply
    if (!canControlTV) return
    if (appsProcess.running) { if (force) _appsForcePending = true; return }
    // Once a minute; at once when a list made while the TV was away can now be checked
    // (not again and again for a TV that answers but won't list its apps)
    var stale = fastPolling && (Date.now() - _appsAt > 60000 || (!_appsChecked && tvReachable && !_appsMadeReachable))
    if (!force && key === _appsFor && !stale) return
    appsProcess.forKey = key
    appsProcess.madeReachable = tvReachable
    // Pinned to the TV the status named, so a switch in the meantime can't answer for another
    appsProcess.command = tv.id ? ["beam", "-t", String(tv.id), "apps", "--json"] : ["beam", "apps", "--json"]
    appsProcess.running = true
  }

  // Migration requires user action; ordinary status errors retain the polling cadence.
  // Display localized messages without copying private stderr.
  function statusFailure(code) {
    if (code === 78) {
      migrationPending = true
      missedPolls = Math.min(missedPolls + 1, 5)
    }
    lastError = code === 78 ? strings.t("service.migrationRequired") : strings.t("service.statusFailed")
  }

  function applyStatus(text) {
    var parsed
    try { parsed = JSON.parse(text) } catch (e) {
      lastError = strings.t("service.statusUnreadable")
      log("ERROR", "beam status --json: an answer that isn't JSON (" + e + ")")
      return
    }
    // A successful status means the active settings are usable again.
    if (migrationPending) {
      migrationPending = false
      if (watchCast) castWatchRestart.restart()
    }
    tv = parsed.tv || {}
    setup = parsed.setup || {}
    tvs = parsed.tvs || []
    sonos = parsed.speaker || parsed.sonos || {}
    screen = parsed.screen || {}
    scenes = parsed.scenes || []
    now = Date.now()
    // sleep_at is the deadline itself; sleep_in was sampled before the TV answered
    var at = tv.sleep_at ? Date.parse(tv.sleep_at) : NaN
    sleepEnd = !isNaN(at) ? at : typeof tv.sleep_in === "number" ? now + tv.sleep_in * 1000 : 0
    loaded = true
    if (_volume >= 0 && !volumeProcess.running && !volumeDebounce.running) _volume = -1
    if (_tvPower !== -1 && (tv.on === true) === (_tvPower === 1)) _tvPower = -1
    if (_screenActive !== -1 && (screen.active === true) === (_screenActive === 1)) _screenActive = -1
    // An action's failure stays said for a while (holdError): the status doesn't clear it
    if (!actionProcess.running && !volumeProcess.running && !errorHold.running) lastError = ""
    refreshApps(false)
    // Nothing answered: ask less and less often (see the poll timer), from home or not.
    missedPolls = anyReachable ? 0 : Math.min(missedPolls + 1, 5)
  }

  // Long-running actions (power, scenes, playback): one at a time. Returns whether it
  // started, so a caller shows its result early only for an action that's really running.
  function run(args, label, kind) {
    if (!canControlTV && ["power", "screen", "app", "key", "sleep", "use"].indexOf(kind) >= 0) return false
    if (actionProcess.running) {
      actionStatus = strings.t("service.stillRunning").arg(runningLabel)
      statusClear.restart()
      return false
    }
    runningLabel = label || args.join(" ")
    actionKind = kind || ""
    actionStatus = strings.t("service.running").arg(runningLabel)
    lastError = ""
    errorHold.stop()
    actionProcess.command = ["beam"].concat(args)
    actionProcess.running = true
    return true
  }

  // The optimistic state below is set only once run() has started the action: while
  // another one runs, run() turns this one away, and nothing would ever undo it.
  function setTvPower(on) {
    if (!run(["tv", on ? "on" : "off"], strings.t(on ? "service.action.tvOn" : "service.action.tvOff"), "power")) return
    _tvPower = on ? 1 : 0
    if (!on) sleepEnd = 0   // beam tv off cancels the sleep timer
    powerSettle.restart()
  }
  function toggleTvPower() { setTvPower(!tvOn) }
  // An app button: opened on the TV its list was made for (refreshApps pins it the same
  // way), and a failure said, as any action's
  function openApp(id, label) {
    run(tv.id ? ["-t", String(tv.id), "tv", "app", id] : ["tv", "app", id], strings.t("service.action.openApp").arg(label), "app")
  }
  function setScreen(on) {
    if (!run(["screen", on ? "on" : "off"], strings.t(on ? "service.action.screenOn" : "service.action.screenOff"), "screen")) return
    _screenActive = on ? 1 : 0
    screenSettle.restart()
  }
  function toggleScreen() { setScreen(!screenActive) }
  // Start in, or switch a running stream to, "extend" or "mirror"
  function setScreenLayout(layout) {
    if (!run(["screen", layout], strings.t(layout === "mirror" ? "service.action.mirror" : "service.action.extend"), "screen")) return
    _screenActive = 1
    screenSettle.restart()
  }
  function toggleHeadless() {
    // Decide before _screenActive changes: screenActive follows it at once.
    var on = !screenActive
    if (!run(["headless", on ? "on" : "off"], strings.t(on ? "service.action.headlessOn" : "service.action.headlessOff"), "screen")) return
    _screenActive = on ? 1 : 0
    screenSettle.restart()
  }
  // Make another TV the one the widget (and `beam`) controls
  function useTv(id) { run(["use", id], strings.t("service.action.useTv").arg(id), "use") }
  function runScene(name) { run([name], strings.t("service.action.scene").arg(name), "scene") }
  // Screen Off: the picture back, the sound as it was (beam tv screen on, LG)
  function screenOnTv() { run(["tv", "screen", "on"], strings.t("service.action.tvScreenOn"), "power") }
  function cancelSleep() {
    if (run(["tv", "off", "--cancel"], strings.t("service.action.cancelSleep"), "sleep")) sleepEnd = 0
  }
  function tvKey(action) { run(["tv", action], action.charAt(0).toUpperCase() + action.slice(1), "key") }

  // Volume/mute have their own process so they work while a scene runs.
  function setVolume(v) {
    _volume = Math.max(0, Math.min(100, Math.round(v)))
    volumeDebounce.restart()
  }
  function nudgeVolume(delta) {
    if (volumeLevel) setVolume(volume + delta)
    else if (volumeProcess.running) _pendingSteps += delta > 0 ? 1 : -1   // every press counts
    else runVolume(["vol", delta > 0 ? "up" : "down"])
  }
  function toggleMute() {
    if (hasSonos) sonos = Object.assign({}, sonos, { muted: !sonosMuted })
    else tv = Object.assign({}, tv, { muted: !muted })
    runVolume([muted ? "mute" : "unmute"])
  }
  // The TV's own volume and mute, from the remote's pipe the moment they change on the TV
  // (#617). Only the TV's: with a speaker linked, the level shown stays the speaker's; a
  // level being set (_volume) shows until the next status, and a mute on its way stays.
  function applyTvVolume(level, isMuted) {
    var change = { volume: level }
    if (!_muteInFlight()) change.muted = isMuted
    tv = Object.assign({}, tv, change)
  }
  // A mute or unmute the bar sent that hasn't ended, or one waiting its turn
  function _muteInFlight() {
    var isMute = function(word) { return word === "mute" || word === "unmute" }
    return (volumeProcess.running && isMute(volumeProcess.command[1])) || (!!_pendingVolume && isMute(_pendingVolume[0]))
  }
  function runVolume(args) {
    lastError = ""   // the next action clears an earlier one's failure
    errorHold.stop()
    if (volumeProcess.running) { _pendingVolume = args; return }
    volumeProcess.command = ["beam"].concat(args)
    volumeProcess.running = true
  }
  property var _pendingVolume: null
  property int _pendingSteps: 0   // vol up (+) and down (-) presses waiting, when there's no level to set

  function refreshVideos() {
    if (!videosProcess.running) videosProcess.running = true
  }

  function castCmd(args) { Quickshell.execDetached(["cast"].concat(args)) }
  // `cast play|add` with files, folders or links. They go on its stdin, one a line, never in
  // its arguments: any program on this computer can read those, and a link may carry a token.
  function castInput(args, targets) {
    if (!targets || targets.length === 0) return
    lastError = ""   // the next action clears an earlier one's failure
    errorHold.stop()
    // One a line: a name with a line break in it would become two (beam cast in a terminal can)
    if (targets.some(function(t) { return /[\r\n]/.test(t) })) {
      root.holdError(strings.t("service.castLineBreak"))
      return
    }
    var job = stdinJob.createObject(root, {
      command: ["cast"].concat(args, ["--stdin"]),
      input: targets.join("\n") + "\n"
    })
    if (job) job.running = true
  }
  // ---- beam's log (beam logs) ----
  // A process the plugin ran failed: the words of its command that are plainly command words
  // (never a file, a link, a search or anything that went on its stdin), its exit code and
  // the last line it said on stderr, as a plugin line in beam's log. beam's own commands log
  // themselves too; this says the bar ran it, and catches what isn't beam.
  // Words beam and its tools take as commands (tvcommon.COMMAND_WORDS, and beam log_name's
  // lists): only these are named; anything else (a title, a word of a search) is "…"
  readonly property var knownWords: [
    "--all", "--audio", "--extend", "--help", "--json", "--library", "--mirror", "--mode",
    "--no-audio", "--pos", "--scale", "--stdin", "--version", "-f", "-h", "-n", "adapters", "adb", "add", "app", "apps",
    "audio", "cast", "clear", "close", "daemon", "devmode", "discover", "doctor", "explain", "extend",
    "fetch", "ff", "find", "firewall", "foreground", "forget", "gridtype", "gui", "headless",
    "help", "host", "input", "install", "jump", "key", "library", "link", "list", "log", "logs",
    "mcp", "menu", "mirror", "moonlight", "move", "mpris", "mute", "next", "notify", "off",
    "on", "open", "pair", "pause", "peek", "pipe", "play", "playback", "playing", "prev",
    "quit", "recent", "relative_volume", "remote", "remove", "renew", "restart", "resume",
    "resync", "rew", "scenes", "schedule", "screen", "search", "seek", "set", "setup", "settings", "shot", "sonos",
    "speakers", "status", "stop", "test-screen", "thumbs", "toggle", "tv", "tvs", "type", "unmute", "use",
    "version", "videos", "vol", "volume", "wait-tv", "watch", "web", "youtube", "ytsearch"
  ]
  function commandWords(command) {
    var args = command || [], words = [String(args[0] || "").replace(/^.*\//, "")]
    for (let i = 1; i < args.length && words.length < 3; i++) {
      let a = String(args[i])
      if (a === "-t" || a === "-s") { i++; continue }
      if (knownWords.indexOf(a) < 0) { words.push("…"); break }
      words.push(a)
    }
    return words.join(" ")
  }
  function logFailure(command, code, stderr) {
    var lines = String(stderr || "").trim().split("\n")
    log("WARN", commandWords(command) + ": exit " + code + (lines[lines.length - 1] ? ": " + lines[lines.length - 1] : ""))
  }
  // A line in beam's log, through `beam log` (the message on its stdin, never its arguments;
  // beam redacts it). The same line again within a minute isn't sent: it's counted, and the
  // count goes in once a different line comes.
  property string lastLogged: ""
  property real lastLoggedAt: 0
  property int logRepeats: 0
  function log(level, message) {
    var text = String(message).slice(0, 1000), key = level + " " + text, now = Date.now()
    if (key === lastLogged && now - lastLoggedAt < 60000) { logRepeats++; return }
    if (logRepeats > 0) {
      sendLog(lastLogged.split(" ")[0], "the last line was repeated " + logRepeats + " more times")
      logRepeats = 0
    }
    lastLogged = key
    lastLoggedAt = now
    sendLog(level, text)
  }
  // At most two `beam log`s run at once, and each gets 5 s: a log that blocks or fails over
  // and over can't pile up processes while the polling goes on. Lines that come while both are
  // busy are counted, and the count goes in with the next line that gets through.
  property int logJobs: 0
  property int logDropped: 0
  function sendLog(level, text) {
    if (logJobs >= 2) { logDropped++; return }
    if (logDropped > 0) {
      text = "(" + logDropped + " earlier lines weren't logged: the log was busy) " + text
      logDropped = 0
    }
    var job = logJob.createObject(root, { level: level, input: text })
    if (!job) return
    logJobs++
    job.running = true
  }
  Component {
    id: logJob
    Process {
      id: job
      property string level: "INFO"
      property string input: ""
      property bool began: false
      property bool done: false
      function finish() {
        if (done) return
        done = true
        root.logJobs = Math.max(0, root.logJobs - 1)
        destroy()
      }
      command: ["beam", "log", "plugin", level, "--stdin"]
      stdinEnabled: true
      onStarted: { began = true; write(input.replace(/[\r\n]+/g, " ") + "\n"); stdinEnabled = false }
      onExited: finish()   // never logged itself: a log that can't be written stays quiet
      onRunningChanged: if (!running && !began) finish()
      property Timer deadline: Timer {
        interval: 5000
        running: true
        onTriggered: { job.running = false; job.finish() }
      }
    }
  }

  function cast(path) { if (path) castInput(["play"], [path]) }
  // ---- pasted links: core/internal/shared/youtube's rules; core/internal/contract/frontend checks the JavaScript copies agree ----
  // What a box holds: "" (not a link), "web" (any other link: cast it), "youtube" (a video:
  // the TV's YouTube app) or "youtubeNoVideo" (a YouTube link with no video in it).
  function linkKind(text) {
    var t = String(text || "").trim()
    if (!/^https?:\/\/\S+$/i.test(t)) return ""
    if (!/^https?:\/\/([a-z0-9-]+\.)*(youtube\.com|youtu\.be|youtube-nocookie\.com)(:[0-9]+)?([\/?#]|$)/i.test(t)) return "web"
    return youTubeVideoId(t) !== "" ? "youtube" : "youtubeNoVideo"
  }
  // The video id in a YouTube link, or "". Ids are ASCII, and keep their case (the key before
  // one, as the host, is any case); /embed/videoseries is a playlist.
  function youTubeVideoId(text) {
    var re = /(?:[?&][vV]=|[yY][oO][uU][tT][uU]\.[bB][eE]\/|\/[sS][hH][oO][rR][tT][sS]\/|\/[eE][mM][bB][eE][dD]\/|\/[lL][iI][vV][eE]\/)([A-Za-z0-9_-]{11})(?![A-Za-z0-9_-])/g
    var t = String(text || ""), m
    while ((m = re.exec(t)) !== null)
      if (m[1] !== "videoseries") return m[1]
    return ""
  }
  // Why a YouTube link has no video: "playlist", "channel", "cut" (its id is cut short or garbled),
  // "page" (YouTube's home, a feed or another page) or "other" (not a YouTube link)
  function youTubeNoVideoReason(text) {
    var t = String(text || "")
    if (!/^\s*https?:\/\/([a-z0-9-]+\.)*(youtube\.com|youtu\.be|youtube-nocookie\.com)(:[0-9]+)?([\/?#]|\s*$)/i.test(t)) return "other"
    if (/[?&]list=/.test(t)) return "playlist"
    if (/youtube\.com\/(@|channel\/|c\/|user\/)/i.test(t)) return "channel"
    var re = /(?:[?&][vV]=|[yY][oO][uU][tT][uU]\.[bB][eE]\/|\/[sS][hH][oO][rR][tT][sS]\/|\/[eE][mM][bB][eE][dD]\/|\/[lL][iI][vV][eE]\/)([A-Za-z0-9_-]+)/g
    var m
    while ((m = re.exec(t)) !== null)
      if (m[1] !== "videoseries") return "cut"
    return "page"
  }
  // ---- pasted links: end ----
  // Why a YouTube link has nothing to play, in the bar's language
  function youTubeNoVideoMessage(text) { return strings.t("remote.link.noVideo." + youTubeNoVideoReason(text)) }

  // A YouTube link from the caster: the video plays in the TV's YouTube app, as from the
  // remote. The link goes on stdin, never in the arguments. How it goes shows in youtubeStatus
  // (the TV turning on, "pick an account"), apart from the bar's actions, so neither
  // overwrites the other. False when it didn't start: one is starting already (it says so).
  property string youtubeStatus: ""
  function playYouTubeLink(link) {
    if (!link) return false
    if (youtubeProcess.running) {
      youtubeStatus = strings.t("service.youtube.busy")
      return false
    }
    youtubeStatus = strings.t("remote.yt.startingLink")
    lastError = ""
    errorHold.stop()
    youtubeProcess.input = link
    youtubeProcess.stdinEnabled = true
    youtubeProcess.running = true
    return true
  }
  function stopCast() { castCmd(["stop"]) }
  function seekCast(secs) { castCmd(["seek", String(Math.max(0, Math.round(secs)))]) }
  function toggleCast() { castCmd(["toggle"]) }
  function nextCast() { castCmd(["next"]) }

  function browseVideo() {
    if (!browseProcess.running) browseProcess.running = true
  }

  function formatTime(secs) {
    if (secs < 0) return "–:––"
    var h = Math.floor(secs / 3600), m = Math.floor(secs / 60) % 60, s = secs % 60
    var mm = h > 0 && m < 10 ? "0" + m : String(m)
    return (h > 0 ? h + ":" : "") + mm + ":" + (s < 10 ? "0" : "") + s
  }

  function formatSize(bytes) {
    if (bytes >= 1073741824) return strings.t("service.size.gb").arg(Commons.I18n.formatNumber(bytes / 1073741824, 1))
    if (bytes >= 1048576) return strings.t("service.size.mb").arg(Commons.I18n.formatNumber(Math.round(bytes / 1048576)))
    return strings.t("service.size.kb").arg(Commons.I18n.formatNumber(Math.max(1, Math.round(bytes / 1024))))
  }

  // Polls in a row where neither the TV, the speaker nor the screen answered (at most 5).
  property int missedPolls: 0
  // Every refreshIntervalSec while something answers; while nothing does (the TV is
  // unplugged, or this laptop is away from home), twice as long after each miss, up
  // to 5 minutes. Opening the panel or the remote polls every 5s unless conversion is needed.
  readonly property int pollIntervalSec: fastPolling && !migrationPending ? 5
      : Math.min(Math.max(refreshIntervalSec, 300), refreshIntervalSec * Math.pow(2, missedPolls))

  Timer {
    interval: root.pollIntervalSec * 1000
    repeat: true
    running: !root.missingCli
    triggeredOnStart: true
    onTriggered: root.refresh()
  }

  Timer {
    id: volumeDebounce
    interval: 150
    onTriggered: root.runVolume(["vol", String(root._volume)])
  }

  // The TV takes a while to wake or sleep; stop pretending after 45s.
  Timer {
    id: powerSettle
    interval: 45000
    onTriggered: { root._tvPower = -1; root.refresh() }
  }
  Timer {
    id: screenSettle
    interval: 45000
    onTriggered: { root._screenActive = -1; root.refresh() }
  }

  Process {
    id: videosProcess
    command: ["cast", "videos"]
    stdout: StdioCollector { id: videosOut; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, "")
      if (code !== 0) return
      try {
        let rows = JSON.parse(videosOut.text)
        root.videos = Array.isArray(rows) ? rows.slice(0, 500) : []
      } catch (e) {
        root.videos = []
      }
    }
  }

  Process {
    id: castWatch
    command: ["cast", "watch"]
    running: root.watchCast && !root.migrationPending
    stdout: SplitParser {
      onRead: function(line) {
        try { root.cs = JSON.parse(line) } catch (e) {}
      }
    }
    // cast watch ends when the cast service quits (idle for an hour, `cast quit`);
    // keep following it while someone's watching, as the cast window does.
    // One that fails at once (cast missing, a broken install) is started again less and
    // less often, up to once a minute; one that ran a while starts over at 2 s.
    property real startedAt: 0
    onStarted: startedAt = Date.now()
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, "")
      if (code === 78) {
        root.migrationPending = true
        castWatchRestart.stop()
        return
      }
      if (root.migrationPending) return
      castWatchRestart.interval = code !== 0 && Date.now() - startedAt < 10000
        ? Math.min(castWatchRestart.interval * 2, 60000) : 2000
      if (root.watchCast) castWatchRestart.restart()
    }
  }
  Timer { id: castWatchRestart; interval: 2000; onTriggered: castWatch.running = Qt.binding(function() { return root.watchCast && !root.migrationPending }) }

  // One castInput command: it writes its input, closes stdin and goes once it has exited,
  // or once it has failed to start (cast missing), which never emits exited.
  Component {
    id: stdinJob
    Process {
      property string input: ""
      property bool began: false
      stdinEnabled: true
      onStarted: { began = true; write(input); stdinEnabled = false }
      onExited: function(code) { if (code !== 0) root.logFailure(command, code, ""); destroy() }
      onRunningChanged: if (!running && !began) destroy()
    }
  }

  // GTK file chooser for videos outside the usual folders.
  Process {
    id: browseProcess
    property bool exited: false
    command: ["zenity", "--file-selection", "--title=" + strings.t("service.browse.title"),
      "--file-filter=" + strings.t("service.browse.videos") + " | *.mp4 *.mkv *.webm *.mov *.m4v *.avi *.ts *.MP4 *.MKV *.MOV",
      "--file-filter=" + strings.t("service.browse.all") + " | *"]
    stdout: StdioCollector { id: browseOut; waitForEnd: true }
    onRunningChanged: {
      if (running) exited = false
      // A missing zenity binary never emits onExited.
      else if (!exited) Qt.callLater(function() {
        if (!browseProcess.exited) { root.lastError = strings.t("service.needZenity"); root.log("WARN", "zenity isn't installed") }
      })
    }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, "")
      exited = true
      var path = String(browseOut.text || "").trim()
      if (code === 0 && path !== "") root.cast(path)
    }
  }

  Timer { id: statusClear; interval: 3000; onTriggered: root.actionStatus = "" }
  Timer { id: delayedRefresh; interval: 1500; onTriggered: root.refresh() }

  // Why an action failed (an app that didn't open), said until the next action or for 8 s:
  // the status that follows it doesn't clear it (#303)
  function holdError(text) {
    lastError = text
    heldError = text
    errorHold.restart()
  }
  Timer { id: errorHold; interval: 8000; onTriggered: if (!actionProcess.running && root.lastError === root.heldError) root.lastError = "" }

  Process {
    id: statusProcess
    property bool exited: false
    command: ["beam", "status", "--json"]
    stdout: StdioCollector { id: statusOut; waitForEnd: true }
    stderr: StdioCollector { waitForEnd: true }
    onRunningChanged: {
      if (running) exited = false
      // A command that isn't on PATH never starts, so it never emits onExited.
      else if (!exited) Qt.callLater(function() {
        if (!statusProcess.exited) root.missingCli = true
      })
    }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, "")
      exited = true
      root.missingCli = false
      if (code === 0) root.applyStatus(statusOut.text)
      else root.statusFailure(code)
    }
  }

  Process {
    id: appsProcess
    property string forKey: ""
    property bool madeReachable: false
    stdout: StdioCollector { id: appsOut; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, "")
      var again = root._appsForcePending
      root._appsForcePending = false
      // The TV changed while this ran: its buttons are for the old one. Ask for the new one.
      if (forKey !== root._appsKey) { Qt.callLater(function() { root.refreshApps(true) }); return }
      if (again) Qt.callLater(function() { root.refreshApps(true) })
      root._appsAt = Date.now()
      root._appsFor = forKey
      root._appsMadeReachable = madeReachable
      if (code !== 0) return
      try {
        let parsed = JSON.parse(appsOut.text)
        root.apps = Array.isArray(parsed.apps) ? parsed.apps : []
        root._appsChecked = parsed.checked === true
      } catch (e) {}
    }
  }

  // Check again for the CLI tools (e.g. after installing them) when asked to.
  function recheck() {
    missingCli = false
    refresh()
  }

  Process {
    id: actionProcess
    stdout: StdioCollector { waitForEnd: true }
    stderr: StdioCollector { id: actionErr; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, actionErr.text)
      if (code === 0) {
        root.actionStatus = ""
      } else {
        let lines = String(actionErr.text || "").trim().split("\n")
        root.holdError(lines[lines.length - 1] || strings.t("service.failed").arg(root.runningLabel))
        root.actionStatus = ""
        root._tvPower = -1
        root._screenActive = -1
      }
      root.actionKind = ""
      delayedRefresh.restart()
    }
  }

  Process {
    id: youtubeProcess
    property string input: ""
    command: ["beam", "tv", "youtube", "--stdin"]
    onStarted: { write(input + "\n"); stdinEnabled = false }
    // What holds it up, as the remote shows it
    stdout: SplitParser {
      onRead: function(line) {
        if (/turning it on/.test(line)) root.youtubeStatus = strings.t("remote.yt.waking")
        else if (/who's watching/.test(line)) root.youtubeStatus = strings.t("remote.yt.pickAccount")
      }
    }
    stderr: StdioCollector { id: youtubeErr; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, youtubeErr.text)
      if (code !== 0) {
        let lines = String(youtubeErr.text || "").trim().split("\n")
        root.holdError(lines[lines.length - 1] || strings.t("service.failed").arg(strings.t("service.action.youtube")))
        root.youtubeStatus = ""
      } else {
        root.youtubeStatus = strings.t("remote.yt.playing")
        youtubeStatusClear.restart()
      }
    }
  }
  Timer { id: youtubeStatusClear; interval: 5000; onTriggered: if (!youtubeProcess.running) root.youtubeStatus = "" }

  Process {
    id: volumeProcess
    stderr: StdioCollector { id: volumeErr; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, volumeErr.text)
      if (code !== 0) {
        let lines = String(volumeErr.text || "").trim().split("\n")
        root.holdError(lines[lines.length - 1] || (root.hasSonos ? strings.t("service.speakerNoAnswer").arg(root.speakerBrand) : strings.t("service.tvNoAnswer")))
      }
      if (root._pendingVolume) {
        let next = root._pendingVolume
        root._pendingVolume = null
        root.runVolume(next)
      } else if (root._pendingSteps !== 0) {
        let up = root._pendingSteps > 0
        root._pendingSteps += up ? -1 : 1
        root.runVolume(["vol", up ? "up" : "down"])
      } else {
        delayedRefresh.restart()
      }
    }
  }
}
