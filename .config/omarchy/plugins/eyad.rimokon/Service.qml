import QtQuick
import Quickshell
import Quickshell.Io
import qs.Commons as Commons

// State and actions for the living-room widget's panel. Everything goes through the
// `beam` command (~/.local/bin/beam), so the widget follows the default TV and the
// speaker in ~/.config/beam/config.toml like the terminal does. The remote and the caster
// are Beam's own app (apps/linux in beam-tv), which beam remote --window opens.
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
  property var shows: []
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
  property int _muted: -1
  property int _tvPower: -1
  property int _screenActive: -1

  readonly property bool tvReachable: tv.reachable === true
  // A speaker-only home is configured, but has no target for TV commands.
  // A saved standby TV or a reachable explicit host is still a valid target.
  readonly property bool canControlTV: loaded && !missingCli && !migrationPending && (target ? tvs.some(function(t) { return t.id === target }) : tvReachable)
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
  function brandOf(kind) { return ({ heos: "HEOS", musiccast: "MusicCast" })[String(kind || "")] || "Sonos" }
  readonly property string speakerBrand: brandOf(sonos.kind)
  // A speaker picked, or the only kind of device there is, is pinned just as a TV is.
  readonly property string standaloneSpeaker: pickedSpeaker || (!target && hasSonos ? String(sonos.id || "") : "")
  readonly property bool canControlAudio: standaloneSpeaker !== "" ? loaded && !missingCli && !migrationPending && !speakerGone : canControlTV
  readonly property bool volumeReachable: hasSonos ? sonosReachable : tvOn
  readonly property bool muted: _muted >= 0 ? _muted === 1 : (hasSonos ? sonosMuted : tv.muted === true)
  readonly property var _reportedVolume: hasSonos ? sonos.volume : tv.volume
  readonly property int volume: _volume >= 0 ? _volume : (_reportedVolume === undefined || _reportedVolume === null ? 0 : _reportedVolume)
  // What the TV can do, as Rimokon says it. An older Rimokon says only the TV's kind: older is what that meant.
  function tvCan(what, older) { return tv["can_" + what] === undefined ? older : tv["can_" + what] === true }
  readonly property bool tvCasts: tvCan("cast", tv.backend !== "cec")
  // A TV over HDMI-CEC reports a level only through an audio system (a soundbar or receiver);
  // without one, the volume can only step up and down.
  readonly property bool volumeLevel: hasSonos || tvCan("level", tv.backend !== "cec") || (tv.volume !== undefined && tv.volume !== null)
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
  readonly property string sleepClock: sleeping ? clockText(new Date(sleepEnd)) : ""
  function clockText(d) {
    var m = d.getMinutes()
    return Commons.I18n.formatNumber(d.getHours()) + ":" + (m < 10 ? Commons.I18n.formatNumber(0) : "") + Commons.I18n.formatNumber(m)
  }
  // What `rimokon schedule` does next to the TV or speaker the panel controls: "Next: turn off · tomorrow 23:00"
  readonly property var nextSchedule: (speakerMode ? sonos : tv).schedule || null
  readonly property string scheduleSummary: nextSchedule ? scheduleText(nextSchedule, new Date(now)) : ""
  function scheduleText(next, today) {
    var at = new Date(next.at)
    if (isNaN(at)) return ""
    var clock = clockText(at), dayKey = "service.schedule.day." + at.getDay()
    // By the calendar: a day is 23 or 25 hours long when the clocks change
    var days = Math.round((new Date(at.getFullYear(), at.getMonth(), at.getDate()) - new Date(today.getFullYear(), today.getMonth(), today.getDate())) / 86400000)
    var time = days < 1 ? clock : days === 1 ? strings.t("service.schedule.tomorrow").arg(clock)
      : strings.t("service.schedule.onDay").arg(strings.t(dayKey)).arg(clock)
    var known = ["on", "off", "mute", "unmute", "play", "pause", "stop", "vol", "app", "wait-tv", "message"]
    var what = next.scene ? strings.t("service.schedule.scene").arg(next.scene)
      : known.indexOf(next.command) < 0 ? String(next.command)
      : strings.t("service.schedule." + next.command)
    if (next.command === "vol") what = what.arg(Commons.I18n.formatNumber(next.level))
    else if (next.command === "app") what = what.arg(next.app)
    return strings.t("service.schedule").arg(what).arg(time)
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
  readonly property bool playing: playback === "PLAYING"
  property string runningLabel: ""
  // What the running action is, for showing a spinner in the right place:
  // "power", "screen", "scene", "key", or "" when nothing runs.
  property string actionKind: ""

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
    stderr: SplitParser { onRead: function(line) { console.log("eyad.rimokon: " + line) } }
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
      : tv.paired === false ? strings.t("service.notPaired")
      : !tvReachable ? strings.t("service.tvOff")
      : tvScreenOff ? strings.t("service.tvScreenOff")
      : tvOn ? (nowTitle || appName ? strings.t("service.tvOnApp").arg(nowTitle || appName) : strings.t("service.tvOn"))
      : strings.t("service.tvStandby")

  readonly property string summary: {
    if (missingCli) return strings.t("service.missingCli")
    if (!loaded) return strings.t("service.checking")
    if (needsSetup) return strings.t("service.needsSetup")
    var parts = speakerMode ? [speakerLabel(pickedSpeaker)] : canControlTV ? [tvSummary] : []
    if (speakerMode && !sonosReachable) parts.push(speakerState)
    // Only mention the speaker when one is set up.
    else if (hasSonos) {
      if (sonosReachable) parts.push(sonosMuted ? strings.t("service.speakerMuted").arg(speakerBrand) : strings.t("service.speakerVolume").arg(speakerBrand).arg(Commons.I18n.formatNumber(volume)))
      else parts.push(strings.t("service.speakerNotFound").arg(speakerBrand))
    }
    if (screenActive) parts.push(strings.t("service.screen").arg(screenSummary))
    if (sleeping) parts.push(sleepSummary)
    return parts.join(" · ")
  }

  // ---- which TV: the panel controls the TV picked in it, apart from the saved default ----
  // It starts on the default (beam status names it) and follows it until a TV is picked.
  // Picking one changes only what the panel controls; Make default (beam use) is its own
  // action. Every command names the TV it is for, so one the user started for a TV goes to
  // that TV even if another is picked before it runs.
  property string selected: ""
  readonly property string target: selected || String(tv.id || "")
  readonly property string defaultTv: String((tvs.filter(function(t) { return t.default === true })[0] || {}).id || "")
  readonly property bool canMakeDefault: target !== "" && defaultTv !== "" && target !== defaultTv
  function targetedFor(name, args) { return name ? ["-t", "=" + name].concat(args) : args }
  function targeted(args) { return targetedFor(target, args) }
  // What to call a TV on screen: its name, with spaces for _. Names are [a-z0-9_], so no two
  // TVs read the same. The Linux app's copy is the same.
  function tvLabel(id) { return String(id || "").replace(/_/g, " ") }
  readonly property string targetLabel: tvLabel(target)

  // ---- which speaker: picked here, apart from the terminal's and the TV's own ----
  // "" while this controls a TV. With no TV set up it's the first speaker that status names. It stays
  // on that speaker even once it's out of the settings: no other one gets what was meant for it.
  property var speakers: []
  property string pickedSpeaker: ""
  property bool speakerChosen: false   // by a person: a TV set up later doesn't take its place
  property bool speakerGone: false     // out of the settings
  readonly property bool speakerMode: pickedSpeaker !== ""
  readonly property string playback: String(sonos.playback || "")
  readonly property bool canPlayPause: speakerMode && canControlAudio && sonosReachable && sonos.can_play_pause === true
  // Both buttons while it doesn't say which it is
  readonly property bool canPlay: canPlayPause && playback !== "PLAYING"
  readonly property bool canPause: canPlayPause && playback !== "PAUSED_PLAYBACK" && playback !== "STOPPED"
  readonly property string speakerState: !loaded || sonos.reachable === undefined ? strings.t("service.checking")
      : speakerGone ? strings.t("service.speakerGone")
      : sonosReachable ? strings.t("service.speaker") : strings.t("service.speakerNotAnswering")
  // What to call a speaker: as a TV, with its brand when a TV has the same name
  function speakerLabel(id) {
    var here = speakers.filter(function(s) { return s.id === id })[0] || sonos
    return tvLabel(id) + (tvs.some(function(t) { return t.id === id }) ? " · " + brandOf(here.kind) : "")
  }
  // What there is to pick from: the TVs, then the speakers
  readonly property var devices: {
    var out = tvs.map(function(t) {
      return { type: "tv", id: t.id, label: tvLabel(t.id), about: t.kind + " · " + t.host, current: !speakerMode && t.id === target }
    })
    // A TV given by its address alone has no name, and is still the way back from a speaker
    if (out.length === 0 && tvReachable) out.push({ type: "tv", id: "", label: strings.t("service.tv"), about: "", current: !speakerMode })
    var list = speakers.some(function(s) { return s.id === pickedSpeaker }) || !speakerMode ? speakers : speakers.concat([{ id: pickedSpeaker }])
    return out.concat(list.map(function(s) {
      var here = s.id === pickedSpeaker, gone = here && speakerGone
      return { type: "speaker", id: s.id, label: gone ? strings.t("service.unavailable").arg(speakerLabel(s.id)) : speakerLabel(s.id),
               about: s.host ? brandOf(s.kind) + " · " + s.host : "", current: here }
    }))
  }
  // The speaker a status told of. While one is picked, only word of that one counts.
  function takeSpeaker(said, known) {
    var onTv = !!tv.id || tvReachable, was = speakerGone
    speakers = known || []
    if (setup.configured === false || !speakerChosen && onTv) pickedSpeaker = ""
    else if (!pickedSpeaker && !onTv) pickedSpeaker = String(said.id || "")
    if (!pickedSpeaker) {
      speakerChosen = false
      speakerGone = false
      sonos = said
      return
    }
    speakerGone = !!known && !known.some(function(s) { return s.id === pickedSpeaker })
    if (!speakerGone && String(said.id || "") === pickedSpeaker) { sonos = said; return }
    sonos = Object.assign({}, sonos, { reachable: false, can_play_pause: false, playback: "" })
    if (was && !speakerGone) _refreshAgain = true   // it's back in the settings: ask for it by name
  }
  // One that's gone isn't asked for: the answer would be an error, with no word of the others
  function askedSpeaker() { return pickedSpeaker && !speakerGone ? ["-s", "=" + pickedSpeaker] : [] }
  function speakerPlay(on) {
    if (on ? canPlay : canPause) run(["-s", "=" + pickedSpeaker, "sonos", on ? "play" : "pause"], strings.t(on ? "service.play" : "service.pause"), "speaker", true)
  }
  function selectTv(id) {
    if (id === target ? !pickedSpeaker : !id) return
    // A level still waiting to be sent goes to the TV it was set for, before it is forgotten
    if (volumeDebounce.running) {
      volumeDebounce.stop()
      runVolume(["vol", String(_volume)], _volumeFor, _volumeSpeakerFor)
    }
    // Nothing known of the old TV may show under the new one's name
    if (id !== target) tv = ({ id: id })
    selected = id
    pickedSpeaker = ""
    speakerChosen = false
    speakerGone = false
    _steps = []
    sonos = ({})
    _volume = -1
    _muted = -1
    _tvPower = -1
    sleepEnd = 0
    powerSettle.stop()
    refresh()
  }
  // A speaker on its own. The TV stays the one the TV's shortcuts go to.
  function selectSpeaker(id) {
    if (!id) return
    if (id === pickedSpeaker) { speakerChosen = true; return }
    if (volumeDebounce.running) {
      volumeDebounce.stop()
      runVolume(["vol", String(_volume)], _volumeFor, _volumeSpeakerFor)
    }
    pickedSpeaker = id
    speakerChosen = true
    speakerGone = false
    _steps = []
    // Its host says that there's a speaker, so no level of the TV's shows for it
    sonos = Object.assign({ id: id, host: id }, speakers.filter(function(s) { return s.id === id })[0])
    _volume = -1
    _muted = -1
    refresh()
  }
  function makeDefault() {
    if (!canMakeDefault) return
    run(["use", "=" + target], strings.t("service.action.useTv").arg(tvLabel(target)), "use", true)
  }

  function refresh() {
    if (statusProcess.running) {
      if (statusProcess.forSelected !== selected || statusProcess.forSpeaker !== pickedSpeaker) _refreshAgain = true
      return
    }
    statusProcess.forSelected = selected
    statusProcess.forSpeaker = pickedSpeaker
    statusProcess.command = ["beam"].concat(targetedFor(selected, askedSpeaker().concat(["status", "--json"])))
    statusProcess.running = true
  }
  property bool _refreshAgain: false

  // Migration requires user action; ordinary status errors retain the polling cadence.
  // Display localized messages without copying private stderr.
  function statusFailure(code) {
    if (code === 2) loaded = false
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
    migrationPending = false
    tv = parsed.tv || {}
    setup = parsed.setup || {}
    tvs = parsed.tvs || []
    takeSpeaker(parsed.speaker || parsed.sonos || {}, parsed.speakers)
    screen = parsed.screen || {}
    scenes = parsed.scenes || []
    shows = parsed.shows || []
    now = Date.now()
    // sleep_at is the deadline itself; sleep_in was sampled before the TV answered
    var at = tv.sleep_at ? Date.parse(tv.sleep_at) : NaN
    sleepEnd = !isNaN(at) ? at : typeof tv.sleep_in === "number" ? now + tv.sleep_in * 1000 : 0
    loaded = true
    if (_volume >= 0 && !volumeProcess.running && !volumeDebounce.running) _volume = -1
    if (_muted >= 0 && !volumeProcess.running) _muted = -1
    if (_tvPower !== -1 && (tv.on === true) === (_tvPower === 1)) _tvPower = -1
    if (_screenActive !== -1 && (screen.active === true) === (_screenActive === 1)) _screenActive = -1
    // An action's failure stays said for a while (holdError): the status doesn't clear it
    if (!actionProcess.running && !volumeProcess.running && !errorHold.running) lastError = ""
    // Nothing answered: ask less and less often (see the poll timer), from home or not.
    missedPolls = anyReachable ? 0 : Math.min(missedPolls + 1, 5)
  }

  // Long-running actions (power, scenes, playback): one at a time. Returns whether it
  // started, so a caller shows its result early only for an action that's really running.
  function run(args, label, kind, untargeted) {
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
    actionProcess.command = ["beam"].concat(untargeted ? args : targeted(args))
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
  // ---- move what's on this TV to another one (beam move); this one goes on until the other plays ----
  readonly property var moveTargets: canControlTV && !speakerMode && target !== "" && (tvOn || tv.on !== false) ? tvs.filter(function(t) { return t.id !== target }) : []
  property string moveSaid: ""        // while one runs, and how it went for a while: too long for one line
  property bool moveFailed: false
  function moveTo(id) {
    if (!moveTargets.some(function(t) { return t.id === id })) return
    if (!run(["move", "=" + id], strings.t("service.action.move").arg(tvLabel(id)), "move")) return
    moveClear.stop()
    moveFailed = false
    moveSaid = strings.t("service.moving").arg(targetLabel)
  }
  function moveEnded(code, said) {
    var lines = String(said || "").trim().split("\n")
    moveFailed = code !== 0
    moveSaid = lines[lines.length - 1].replace(/^(?:beam|rimokon): /, "") || (moveFailed ? strings.t("service.failed").arg(runningLabel) : "")
    moveClear.restart()
  }
  Timer { id: moveClear; interval: 20000; onTriggered: root.moveSaid = "" }

  function openShow(name) {
    if (tv.id && canControlTV && !speakerMode)
      run(targetedFor(tv.id, ["show", name]), tvLabel(name), "show", true)
  }
  function runScene(name) { run([name], strings.t("service.action.scene").arg(name), "scene") }
  // Screen Off: the picture back, the sound as it was (beam tv screen on, LG)
  function screenOnTv() { run(["tv", "screen", "on"], strings.t("service.action.tvScreenOn"), "power") }
  function cancelSleep() {
    if (run(["tv", "off", "--cancel"], strings.t("service.action.cancelSleep"), "sleep")) sleepEnd = 0
  }
  // Volume/mute have their own process so they work while a scene runs.
  // Each goes to the TV it was set for, even when another is picked before it's sent.
  function setVolume(v) {
    if (!canControlAudio) return
    _volume = Math.max(0, Math.min(100, Math.round(v)))
    _volumeFor = target
    _volumeSpeakerFor = standaloneSpeaker
    volumeDebounce.restart()
  }
  property string _volumeFor: ""
  property string _volumeSpeakerFor: ""
  // going: one of many, from a wheel or a key held down
  function nudgeVolume(delta, going) {
    if (!canControlAudio) return
    // From a level nobody said, 0 would be the start: a step then
    if (volumeLevel && (_volume >= 0 || _reportedVolume !== undefined && _reportedVolume !== null)) setVolume(volume + delta)
    // No level to set (HDMI-CEC or Roku): a step for every press, one at a time. A wheel's don't wait for each
    // other: they'd go on after it stopped
    else if (volumeProcess.running) { if (!going) _steps.push({ up: delta > 0, at: Date.now() }) }
    else runVolume(["vol", delta > 0 ? "up" : "down"])
  }
  // The next of the steps pressed while one was on its way. A press that has waited over a second is
  // dropped, and that's said: late, they'd all go on long after it. False: there's none.
  function nextStep(failed) {
    let late = 0
    while (late < _steps.length && Date.now() - _steps[late].at > 1000) late++
    let next = _steps[late]
    _steps = _steps.slice(late + 1)
    if (next) runVolume(["vol", next.up ? "up" : "down"])
    if (late > 0 && !failed) holdError(strings.t("service.keyLate"))
    return next !== undefined
  }
  property var _steps: []   // { up, at }, when there's no level to set; another TV gets none of them
  function toggleMute() {
    if (!canControlAudio) return
    var next = !muted
    _muted = next ? 1 : 0
    runVolume([next ? "mute" : "unmute"])
  }
  // The remote sends the TV's own volume over local IPC. Never use it for
  // another picked TV or for the linked speaker's displayed level and mute.
  function applyTvVolume(name, level, isMuted) {
    if (!canControlTV || !name || name !== target || name !== tv.id ||
        !Number.isInteger(level) || level < 0 || level > 100) return
    tv = Object.assign({}, tv, { volume: level, muted: isMuted })
  }
  function rollbackVolume(args, name, speaker) {
    if (name !== target || speaker !== standaloneSpeaker) return
    let pending = _pendingVolume
    let here = pending && pending.target === name && pending.speaker === speaker
    const isMute = function(word) { return word === "mute" || word === "unmute" }
    if (isMute(args[0])) {
      if (!here || !isMute(pending.args[0])) _muted = -1
    } else if (args[0] === "vol") {
      let newerSlider = volumeDebounce.running && _volumeFor === name && _volumeSpeakerFor === speaker
      if (!newerSlider && (!here || pending.args[0] !== "vol")) _volume = -1
    }
  }
  function runVolume(args, forTarget, forSpeaker) {
    if (forTarget === undefined && !canControlAudio) return
    var name = forTarget === undefined ? target : forTarget
    var speaker = forTarget === undefined ? standaloneSpeaker : (forSpeaker || "")
    lastError = ""   // the next action clears an earlier one's failure
    errorHold.stop()
    if (volumeProcess.running) { _pendingVolume = { args: args, target: name, speaker: speaker }; return }
    volumeProcess.forTarget = name
    volumeProcess.forSpeaker = speaker
    volumeProcess.args = args
    volumeProcess.command = ["beam"].concat(speaker ? ["-s", "=" + speaker].concat(args) : targetedFor(name, args))
    volumeProcess.running = true
  }
  property var _pendingVolume: null   // { args, target, speaker }

  // ---- beam's log (beam logs) ----
  // A process the plugin ran failed: the words of its command that are plainly command words
  // (never a file, a link, a search or anything that went on its stdin), its exit code and
  // the last line it said on stderr, as a plugin line in beam's log. beam's own commands log
  // themselves too; this says the bar ran it, and catches what isn't beam.
  // Words Beam recognizes as commands: only these are named; anything else (a title,
  // a word of a search) is "…"
  readonly property var knownWords: [
    "activity",
    "--all", "--audio", "--extend", "--help", "--json", "--library", "--mirror", "--mode",
    "--no-audio", "--pos", "--scale", "--stdin", "--version", "-f", "-h", "-n", "adapters", "adb", "add", "agents", "alert", "app", "apps",
    "audio", "cast", "clear", "close", "daemon", "demo", "devmode", "discover", "doctor", "explain", "extend",
    "fetch", "ff", "find", "firewall", "foreground", "forget", "gridtype", "gui", "headless",
    "help", "host", "input", "install", "jump", "key", "library", "link", "list", "log", "logs",
    "mcp", "menu", "message", "mirror", "moonlight", "move", "mpris", "mqtt", "mute", "next", "notify", "off",
    "on", "open", "pair", "palette", "pause", "peek", "pipe", "play", "playback", "playing", "present", "prev",
    "quit", "recent", "relative_volume", "remote", "remove", "renew", "restart", "resume",
    "resync", "rew", "scenes", "schedule", "screen", "search", "seek", "set", "setup", "settings", "shot", "show", "shows", "sonos",
    "speaker", "speakers", "status", "stop", "test-screen", "thumbs", "toggle", "tv", "tvs", "type", "unmute", "use",
    "version", "videos", "vol", "volume", "wait-tv", "watch", "web", "youtube", "ytsearch", "browse"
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

  // Polls in a row where neither the TV, the speaker nor the screen answered (at most 5).
  property int missedPolls: 0
  // Every refreshIntervalSec while something answers; while nothing does (the TV is
  // unplugged, or this laptop is away from home), twice as long after each miss, up
  // to 5 minutes. Opening the panel polls every 5s unless conversion is needed (the remote
  // app polls on its own).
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
    onTriggered: root.runVolume(["vol", String(root._volume)], root._volumeFor, root._volumeSpeakerFor)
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
    property string forSelected: ""   // the pick it asked about: a reply for an earlier one is dropped
    property string forSpeaker: ""
    command: ["beam", "status", "--json"]
    stdout: StdioCollector { id: statusOut; waitForEnd: true }
    stderr: StdioCollector { id: statusErr; waitForEnd: true }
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
      if (forSelected !== root.selected || forSpeaker !== root.pickedSpeaker) {
        root._refreshAgain = false
        Qt.callLater(root.refresh)
        return
      }
      if (code === 0) root.applyStatus(statusOut.text)
      else if (code === 2 && root.selected !== "" && /^(?:beam|rimokon): no TV called /m.test(String(statusErr.text || ""))) {
        // The TV picked is no longer set up (beam forget): back to the default. Exit 2 is
        // also settings beam can't read; the pick stays through that, and it is said.
        root.loaded = false
        root.tv = ({})
        root.sonos = ({})
        root.selected = ""
        root._steps = []
        Qt.callLater(root.refresh)
        return
      }
      else if (code === 2 && root.pickedSpeaker !== "" && !root.speakerGone && /^(?:beam|rimokon): no speaker called /m.test(String(statusErr.text || ""))) {
        // The speaker picked is no longer set up: it stays picked, with nothing to press
        root.takeSpeaker({}, root.speakers.filter(function(s) { return s.id !== root.pickedSpeaker }))
        Qt.callLater(root.refresh)
        return
      }
      else root.statusFailure(code)
      if (root._refreshAgain) { root._refreshAgain = false; Qt.callLater(root.refresh) }
    }
  }

  // Check again for the CLI tools (e.g. after installing them) when asked to.
  function recheck() {
    missingCli = false
    refresh()
  }

  Process {
    id: actionProcess
    stdout: StdioCollector { id: actionOut; waitForEnd: true }
    stderr: StdioCollector { id: actionErr; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, actionErr.text)
      if (root.actionKind === "move") {
        root.moveEnded(code, code === 0 ? actionOut.text : actionErr.text)
        root.actionStatus = ""
      } else if (code === 0) {
        root.actionStatus = root.actionKind === "show" ? String(actionOut.text || "").trim() : ""
        if (root.actionStatus) statusClear.restart()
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
    id: volumeProcess
    property string forTarget: ""
    property string forSpeaker: ""
    property var args: []
    stderr: StdioCollector { id: volumeErr; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, volumeErr.text)
      if (code !== 0) {
        let lines = String(volumeErr.text || "").trim().split("\n")
        root.holdError(lines[lines.length - 1] || (root.hasSonos ? strings.t("service.speakerNoAnswer").arg(root.speakerBrand) : strings.t("service.tvNoAnswer")))
        root.rollbackVolume(volumeProcess.args, volumeProcess.forTarget, volumeProcess.forSpeaker)
      }
      if (root._pendingVolume) {
        let next = root._pendingVolume
        root._pendingVolume = null
        root.runVolume(next.args, next.target, next.speaker)
      } else if (!root.nextStep(code !== 0)) {
        delayedRefresh.restart()
      }
    }
  }
}
