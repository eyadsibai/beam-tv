import QtQuick
import Quickshell
import Quickshell.Io
import qs.Rimokon

// State and actions for the remote and the caster. Everything goes through the
// `beam` command, so the app follows the default TV and the speaker in
// ~/.config/beam/config.toml like the terminal does. The Omarchy bar plugin keeps its own,
// smaller Service for its panel (power, volume, the screen and the sleep timer).
Item {
  id: root

  property var settings: ({})

  Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  property bool loaded: false
  property var tv: ({})
  // The speaker linked to the TV (Sonos, HEOS or MusicCast), from beam status's "speaker"
  property var sonos: ({})
  property var screen: ({})
  property var scenes: []
  property string lastError: ""
  property string heldError: ""   // the failure holdError says, which its timer may clear
  property string actionStatus: ""
  // The `beam` command didn't start (beam runs this app, so only a broken install).
  property bool missingCli: false
  // The settings need converting (beam exits 78): the background work waits until a status
  // succeeds again, and the pollers back off.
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

  readonly property bool tvReachable: tv.reachable === true
  // An unconfigured or speaker-only home has no TV target; wait for status before
  // starting a pipe or other TV command. Standby and explicit reachable hosts count.
  readonly property bool canControlTV: loaded && !missingCli && !migrationPending && (target ? tvs.some(function(t) { return t.id === target }) : tvReachable)
  readonly property bool tvOn: _tvPower === -1 ? tv.on === true : _tvPower === 1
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
  readonly property bool tvTypes: tvCan("type", tv.backend === "lg" || tv.backend === "androidtv")
  readonly property bool tvYouTube: tvCan("youtube", tv.backend !== "dlna" && tv.backend !== "cec")
  readonly property bool tvSearchesYouTube: tvCan("youtube_search", tv.backend === "lg")
  // Those of the TVs that a video can be sent to
  readonly property var castableTvs: tvs.filter(function(t) { return t.can_cast === undefined ? t.kind !== "cec" : t.can_cast })
  // A TV over HDMI-CEC reports a level only through an audio system (a soundbar or receiver);
  // without one, the volume can only step up and down.
  readonly property bool volumeLevel: hasSonos || tvCan("level", tv.backend !== "cec") || (tv.volume !== undefined && tv.volume !== null)
  // The wireless screen streaming counts as something answering (missedPolls)
  readonly property bool screenActive: screen.active === true
  readonly property bool anyReachable: tvReachable || sonosReachable || screenActive
  // What to call the app on screen: beam names it (`beam status --json`), the same as on
  // the Mac; a webOS screen that isn't an app (Live TV, Home, ...) comes translated.
  readonly property string appName: tv.app_builtin ? strings.t("service.app." + tv.app_builtin)
      : String(tv.app_name || (tv.app && tv.app !== "?" ? tv.app : ""))
  readonly property bool busy: actionAccepted || actionProcess.running
  // Window closure must not interrupt accepted actions. Polling and cast watching
  // are deliberately absent: they last for the lifetime of the app.
  readonly property bool pendingActions: busy || youtubeAccepted || youtubeProcess.running
      || volumeAccepted || volumeProcess.running || volumeDebounce.running
      || _pendingVolume !== null || _steps.length > 0 || stdinJobs > 0
  // Process.running becomes true asynchronously. Mark an accepted action before
  // starting the process, so closing a window in that same event cannot kill it.
  property bool actionAccepted: false
  property bool youtubeAccepted: false
  property bool volumeAccepted: false
  property int stdinJobs: 0
  property string runningLabel: ""
  // What the running action is, for showing a spinner in the right place:
  // "power", "screen", "scene", "key", or "" when nothing runs.
  property string actionKind: ""

  // Casting goes through the cast service (~/.local/bin/cast), which keeps playing
  // when the window closes. `cast watch` streams its state while a window is open.
  property var videos: []
  property var cs: ({ state: "idle", queue: [], index: -1, position: 0, duration: 0 })
  property bool watchCast: false
  readonly property bool casting: ["preparing", "starting", "playing", "paused"].indexOf(cs.state) >= 0
  // No jump in a video that only waits, paused, to start: the caster refuses it
  readonly property bool castCanSeek: casting && cs.waiting !== true && cs.live !== true
  readonly property string castPath: String(cs.src || "")
  readonly property string castName: String(cs.title || "")
  readonly property string castState: cs.state === "error" ? "failed" : (cs.state === "playing" || cs.state === "paused" ? cs.state : "starting")
  readonly property string castMessage: String(cs.message || "")
  readonly property int castPosition: cs.position || 0
  readonly property int castDuration: cs.duration || 0
  readonly property bool castSubtitles: cs.subtitles === true
  readonly property int queueLength: cs.queue ? cs.queue.length : 0
  // The TV that has the cast, when it's not the one controlled here. An older caster doesn't say.
  readonly property string castElsewhere: cs.tv && target && cs.tv !== target ? String(cs.tv) : ""
  readonly property bool hasNext: cs.index + 1 < queueLength

  readonly property int refreshIntervalSec: {
    var n = parseInt(String(settings && settings.refreshIntervalSec !== undefined ? settings.refreshIntervalSec : 30), 10)
    return isFinite(n) ? Math.max(10, Math.min(600, n)) : 30
  }
  property bool fastPolling: false

  // ---- which TV: the app controls one TV, named in every command it runs ----
  // beam starts the app with BEAM_TV set to the TV the command named, or the default. It
  // stays on that TV whatever `beam use` does later, until a request for another TV is
  // accepted (switchTo). With no TV set up yet it takes the first one status names.
  // BEAM_WINDOW_SPEAKER is a speaker it named: the remote starts on that, and the TV waits.
  property string target: String(Quickshell.env("BEAM_TV") || "").replace(/^=/, "")
  function targetedFor(name, args) { return name ? ["-t", "=" + name].concat(args) : args }
  function targeted(args) { return targetedFor(target, args) }
  function beam(args) { return ["beam"].concat(targeted(args)) }
  // What to call a TV on screen: its name, with spaces for _. Names are [a-z0-9_], so no two
  // TVs read the same. The bar plugin's copy is the same.
  function tvLabel(id) { return String(id || "").replace(/_/g, " ") }
  readonly property string targetLabel: tvLabel(target)

  // ---- which speaker: picked here, apart from the terminal's and the TV's own ----
  // "" while this controls a TV. With no TV set up it's the first speaker that status names. It stays
  // on that speaker even once it's out of the settings: no other one gets what was meant for it.
  property var speakers: []
  property string pickedSpeaker: String(Quickshell.env("BEAM_WINDOW_SPEAKER") || "")
  property bool speakerChosen: String(Quickshell.env("BEAM_WINDOW_SPEAKER") || "") !== ""   // by a person: a TV set up later doesn't take its place
  property bool speakerGone: false     // out of the settings
  readonly property bool speakerSaid: speakerGone || sonos.reachable !== undefined   // beam has answered for it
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

  // A request for another TV or speaker asks first ({ id, window, from, to, speaker: to is one,
  // fromLabel, toLabel }); the windows show it. A speaker is the remote's alone: the caster's TV stays.
  // What became of the last requests, by id, for beam and the tests (shell.qml's state).
  property var pendingSwitch: null
  property var requests: ({})
  function noteRequest(id, outcome) {
    if (!id) return
    let next = {}, keys = Object.keys(requests).slice(-7)
    for (let i = 0; i < keys.length; i++) next[keys[i]] = requests[keys[i]]
    next[id] = outcome
    requests = next
  }
  function askSwitch(id, window, to, speaker) {
    if (pendingSwitch) noteRequest(pendingSwitch.id, "superseded")
    var onSpeaker = window !== "cast" && speakerMode
    pendingSwitch = { id: id, window: window, from: onSpeaker ? pickedSpeaker : target, to: to, speaker: speaker === true,
                      fromLabel: onSpeaker ? speakerLabel(pickedSpeaker) : targetLabel || strings.t("service.tv"),
                      toLabel: speaker ? speakerLabel(to) : tvLabel(to) || strings.t("service.tv") }
    noteRequest(id, "prompt")
  }
  function dropSwitch() {
    if (!pendingSwitch) return
    noteRequest(pendingSwitch.id, "superseded")
    pendingSwitch = null
  }
  function answerSwitch(id, accept) {
    if (!pendingSwitch || (id && pendingSwitch.id !== id)) return "none"
    var asked = pendingSwitch
    noteRequest(asked.id, accept ? "accepted" : "declined")
    // Switched before the question goes: a window held for it starts on the new TV
    if (accept && asked.speaker) selectSpeaker(asked.to)
    else if (accept) switchTo(asked.to, asked.window === "cast")
    pendingSwitch = null
    return accept ? "accepted" : "declined"
  }
  // Another TV: what's known of this one goes, a slider value not yet sent goes to the TV
  // it was set for, and the windows rebind (RemoteWindow closes its pipe and starts one
  // for the new TV before taking keys again).
  signal retargeted()
  function switchTo(name, forCast) {
    if (name === target ? !pickedSpeaker || forCast : !name) return
    if (volumeDebounce.running) {
      volumeDebounce.stop()
      runVolume(["vol", String(_volume)], _volumeFor, _volumeSpeakerFor)
    }
    _steps = []
    clearBarVolume()
    target = name
    tv = ({})
    if (!forCast) {
      pickedSpeaker = ""
      speakerChosen = false
      speakerGone = false
    }
    if (!pickedSpeaker) sonos = ({})
    apps = []
    savedShows = []
    loaded = false
    _volume = -1
    _muted = -1
    _tvPower = -1
    powerSettle.stop()
    if (!actionProcess.running && !volumeProcess.running && !errorHold.running) lastError = ""
    retargeted()
    refresh()
  }
  // A speaker on its own, in the remote. The TV stays the caster's.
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
    clearBarVolume()
    // Its host says that there's a speaker, so no level of the TV's shows for it
    sonos = Object.assign({ id: id, host: id }, speakers.filter(function(s) { return s.id === id })[0])
    _volume = -1
    _muted = -1
    retargeted()
    refresh()
  }

  function refresh() {
    if (statusProcess.running) {
      // A poll for the TV before a switch: ask again once it's done
      if (statusProcess.forTarget !== target || statusProcess.forSpeaker !== pickedSpeaker) _refreshAgain = true
      return
    }
    statusProcess.forTarget = target
    statusProcess.forSpeaker = pickedSpeaker
    statusProcess.asked = changes
    statusProcess.command = beam(askedSpeaker().concat(["status", "--json", "--remote-controls"]))   // an older Rimokon ignores the last
    statusProcess.running = true
  }
  property bool _refreshAgain: false

  // The app buttons: your favourites (apps in config.toml) the current TV can open, from `beam apps
  // --json`. Asked again when the TV changes, when the remote opens, and while the panel
  // or remote is open (fastPolling), when the TV answers after a list made without it or
  // at most once a minute (beam keeps the TV's own list for 10 minutes).
  property var apps: []
  property var savedShows: []
  property string _appsFor: ""      // the TV the buttons are for
  property bool _appsChecked: false
  property double _appsAt: 0
  property bool _appsMadeReachable: false   // the TV answered when the list was made
  property bool _appsForcePending: false    // asked for while one ran (apps in config.toml may have changed)
  readonly property var appButtons: apps.filter(function(a) { return a.available === true && a.id })
  readonly property var launchButtons: appButtons.concat(savedShows)
  readonly property string _appsKey: String(tv.id || "") + "/" + String(tv.backend || "")
  function refreshApps(force) {
    var key = _appsKey
    if (key !== _appsFor) { apps = []; savedShows = [] }   // another TV: none of the old buttons may apply
    if (!canControlTV || speakerMode) return
    if (appsProcess.running) { if (force) _appsForcePending = true; return }
    // Once a minute; at once when a list made while the TV was away can now be checked
    // (not again and again for a TV that answers but won't list its apps)
    var stale = fastPolling && (Date.now() - _appsAt > 60000 || (!_appsChecked && tvReachable && !_appsMadeReachable))
    if (!force && key === _appsFor && !stale) return
    appsProcess.forKey = key
    appsProcess.madeReachable = tvReachable
    // Pinned to the TV the status named, so a switch in the meantime can't answer for another
    appsProcess.command = ["beam"].concat(targetedFor(String(tv.id || ""), ["apps", "--json"]))
    appsProcess.running = true
  }

  // What fits what's on the TV, from `status --remote-controls` (contextual): YouTube's search, or the
  // TV's inputs while one of them is on it. An older Rimokon never says. The inputs' list is asked for
  // by a press, and gone once the TV or what's on it is another.
  property var contextual: ({})
  function offers(action) {
    return canControlTV && !speakerMode && target !== "" && contextual.target === target
      && (contextual.controls || []).some(function(c) { return c.action === action && c.enabled === true })
  }
  readonly property bool offersInputs: offers("inputs")
  // What's on, as one word: another app, input or TV is another source, and what was asked of the one
  // before is dropped (the phone page's rule, core/internal/web/strip.go)
  readonly property string source: JSON.stringify([target, tv.backend, tv.id, tv.app, contextual.route, contextual.target, contextual.controls])
  onSourceChanged: closeInputs()
  // While something here changes what's on, its keys are gone, and a status asked for before or during
  // that doesn't bring them back. The next one says what's on.
  property bool videoStarting: false   // the remote's own YouTube (RemoteYouTube)
  readonly property bool opening: actionAccepted && ["power", "app", "scene", "show"].indexOf(actionKind) >= 0 || youtubeAccepted || videoStarting
  property int changes: 0
  onOpeningChanged: { changes++; contextual = {} }
  property var inputs: []
  function closeInputs() { inputs = []; inputsProcess.wanted = false }
  function toggleInputs() {
    if (inputs.length || inputsProcess.wanted) { closeInputs(); return }
    if (!offersInputs) return
    inputsProcess.wanted = true
    if (inputsProcess.running) return   // the answer to an earlier press, let go since
    inputsProcess.forSource = source
    inputsProcess.command = beam(["tv", "input", "--json"])
    inputsProcess.running = true
  }
  function chooseInput(input) {
    if (offersInputs && run(["tv", "input", "--exact", input.id], strings.t("service.action.input").arg(input.label || input.id), "app")) closeInputs()
  }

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
    if (migrationPending) {
      migrationPending = false
      if (watchCast) castWatchRestart.restart()
    }
    if (target && String((parsed.tv || {}).id || "") !== target) {
      loaded = false
      lastError = strings.t("service.statusFailed")
      return
    }
    tv = parsed.tv || {}
    contextual = statusProcess.asked === changes && !opening ? parsed.contextual || {} : {}
    setup = parsed.setup || {}
    tvs = parsed.tvs || []
    // No TV was named when the app started (none was set up): stay on the first one named
    if (target === "" && tv.id) target = String(tv.id)
    takeSpeaker(parsed.speaker || parsed.sonos || {}, parsed.speakers)
    screen = parsed.screen || {}
    scenes = parsed.scenes || []
    loaded = true
    if (_volume >= 0 && !volumeProcess.running && !volumeDebounce.running) _volume = -1
    if (_muted >= 0 && !volumeAccepted && !volumeProcess.running) _muted = -1
    if (_tvPower !== -1 && (tv.on === true) === (_tvPower === 1)) _tvPower = -1
    // An action's failure stays said for a while (holdError): the status doesn't clear it
    if (!actionProcess.running && !volumeProcess.running && !errorHold.running) lastError = ""
    refreshApps(false)
    // Nothing answered: ask less and less often (see the poll timer), from home or not.
    missedPolls = anyReachable ? 0 : Math.min(missedPolls + 1, 5)
  }

  // Long-running actions (power, scenes, playback): one at a time. Returns whether it
  // started, so a caller shows its result early only for an action that's really running.
  function run(args, label, kind, untargeted) {
    if (!canControlTV && ["power", "screen", "app", "show", "key", "sleep", "use"].indexOf(kind) >= 0) return false
    if (busy) {
      actionStatus = strings.t("service.stillRunning").arg(runningLabel)
      statusClear.restart()
      return false
    }
    statusClear.stop()
    runningLabel = label || args.join(" ")
    actionKind = kind || ""
    actionStatus = strings.t("service.running").arg(runningLabel)
    lastError = ""
    errorHold.stop()
    actionAccepted = true
    actionProcess.began = false
    actionProcess.command = untargeted ? ["beam"].concat(args) : beam(args)
    actionProcess.running = true
    return true
  }

  // The optimistic state below is set only once run() has started the action: while
  // another one runs, run() turns this one away, and nothing would ever undo it.
  function setTvPower(on) {
    if (!run(["tv", on ? "on" : "off"], strings.t(on ? "service.action.tvOn" : "service.action.tvOff"), "power")) return
    _tvPower = on ? 1 : 0
    powerSettle.restart()
  }
  function toggleTvPower() { setTvPower(!tvOn) }
  // An app button: opened on the TV the app controls, which its list was made for, and a
  // failure said, as any action's
  function openApp(id, label) {
    run(["tv", "app", id], strings.t("service.action.openApp").arg(label), "app")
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

  // As for apps, a button belongs to the room its list was made for.
  property string showNotice: ""
  function openShow(button) {
    if (speakerMode || !tv.id || _appsKey !== _appsFor || (target && tv.id !== target) || button.room !== _appsKey) return
    let args = targetedFor(tv.id, ["show", button.show])
    if (run(args, strings.t("service.action.openApp").arg(button.label), "show", true))
      showNotice = button.appOnly ? strings.t("service.action.appOnly").arg(button.service) : ""
  }
  function runScene(name) { run([name], strings.t("service.action.scene").arg(name), "scene") }
  function tvKey(action) { run(["tv", action], action.charAt(0).toUpperCase() + action.slice(1), "key") }

  // Volume/mute have their own process so they work while a scene runs.
  // Each goes to the TV it was set for, even when the app switches TVs before it's sent.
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
    else if (volumeAccepted || volumeProcess.running) { if (!going) _steps.push({ up: delta > 0, at: Date.now() }) }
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
  // The pipe reports the TV's own state. The linked speaker and optimistic
  // level/mute are independent overlays, so a stale report cannot undo them.
  function applyTvVolume(level, isMuted) {
    tv = Object.assign({}, tv, { volume: level, muted: isMuted })
    queueBarVolume(level, isMuted)
  }
  // The remote and the Omarchy bar now run in separate processes. Send only
  // a named TV's latest observation over the existing local Omarchy IPC, not a
  // command to the TV. A missing shell or older plugin simply ignores it.
  property var barVolumePending: null
  function queueBarVolume(level, isMuted) {
    if (!Style.omarchy || !Quickshell.env("OMARCHY_PATH") || !canControlTV ||
        !target || target !== tv.id || !/^[a-z0-9_]+$/.test(target) ||
        !Number.isInteger(level) || level < 0 || level > 100) return
    barVolumePending = { target: target, level: level, muted: isMuted === true }
    if (!barVolumeNotice.running && !barVolumeTimer.running) barVolumeTimer.restart()
  }
  function flushBarVolume() {
    if (barVolumeNotice.running || !barVolumePending) return
    let notice = barVolumePending
    barVolumePending = null
    if (!canControlTV || notice.target !== target || notice.target !== tv.id) return
    // The old bar can still be installed. Only an explicit missing-target
    // answer proves the new handler did not receive this observation.
    let relay = "reply=$(omarchy-shell eyad.rimokon tvVolume \"$@\" 2>&1) || case $reply in 'Target not found.'|'Target not found') omarchy-shell -q eyad.beam tvVolume \"$@\";; esac"
    barVolumeNotice.command = ["env", "OMARCHY_SHELL_IPC_TIMEOUT=2s", "sh", "-c", relay, "sh", notice.target, String(notice.level), String(notice.muted)]
    barVolumeNotice.running = true
  }
  function clearBarVolume() {
    barVolumeTimer.stop()
    barVolumePending = null
  }
  Timer {
    id: barVolumeTimer
    interval: 100
    onTriggered: root.flushBarVolume()
  }
  Process {
    id: barVolumeNotice
    // At most one IPC at once. If a new observation arrived, send just the
    // latest one when the client ends (even if the bar was unavailable).
    onRunningChanged: if (!running && root.barVolumePending) barVolumeTimer.restart()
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
    if (volumeAccepted || volumeProcess.running) { _pendingVolume = { args: args, target: name, speaker: speaker }; return }
    volumeAccepted = true
    volumeProcess.began = false
    volumeProcess.forTarget = name
    volumeProcess.forSpeaker = speaker
    volumeProcess.args = args
    volumeProcess.command = ["beam"].concat(speaker ? ["-s", "=" + speaker].concat(args) : targetedFor(name, args))
    volumeProcess.running = true
  }
  property var _pendingVolume: null   // { args, target, speaker }

  function refreshVideos() {
    if (!videosProcess.running) videosProcess.running = true
  }

  // The process inherited the TV named when the app first opened. A later
  // accepted switch must retarget every cast command, including queue control.
  function castCmd(args, on) {
    if (!canControlTV) return
    let command = on ? ["beam", "-t", "=" + on, "cast"].concat(args) : beam(["cast"].concat(args))
    // The TV may refuse a jump, and then the window says so
    if (args[0] !== "seek" && args[0] !== "prev") { Quickshell.execDetached(command); return }
    lastError = ""   // the next action clears an earlier one's failure
    errorHold.stop()
    var job = jumpJob.createObject(root, { command: command })
    if (job) job.running = true
  }
  // `cast play|add` with files, folders or links. They go on its stdin, one a line, never in
  // its arguments: any program on this computer can read those, and a link may carry a token.
  function castInput(args, targets) {
    if (!canControlTV) return
    if (!targets || targets.length === 0) return
    lastError = ""   // the next action clears an earlier one's failure
    errorHold.stop()
    // One a line: a name with a line break in it would become two (beam cast in a terminal can)
    if (targets.some(function(t) { return /[\r\n]/.test(t) })) {
      root.holdError(strings.t("service.castLineBreak"))
      return
    }
    var job = stdinJob.createObject(root, {
      // Pin both play and add when this job is accepted. The daemon
      // can start a stopped queue on the selected TV.
      command: beam(["cast"].concat(args, ["--stdin"])),
      input: targets.join("\n") + "\n"
    })
    if (job) { stdinJobs++; job.running = true }
  }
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
    if (!canControlTV || !link) return false
    if (youtubeAccepted || youtubeProcess.running) {
      youtubeStatus = strings.t("service.youtube.busy")
      return false
    }
    youtubeStatus = strings.t("remote.yt.startingLink")
    lastError = ""
    errorHold.stop()
    youtubeAccepted = true
    youtubeProcess.began = false
    youtubeProcess.input = link
    youtubeProcess.command = beam(["tv", "youtube", "--stdin"])
    youtubeProcess.stdinEnabled = true
    youtubeProcess.running = true
    return true
  }
  // The remote's: for a cast on another TV they name that one, not the remote's
  function stopCast() { castCmd(["stop"], castElsewhere) }
  function seekCast(secs) { castCmd(["seek", String(Math.max(0, Math.round(secs)))], castElsewhere) }
  function toggleCast() { castCmd(["toggle"], castElsewhere) }
  function nextCast() { castCmd(["next"], castElsewhere) }

  function browseVideo() {
    filePicker.open()
  }

  function formatTime(secs) {
    if (secs < 0) return "–:––"
    var h = Math.floor(secs / 3600), m = Math.floor(secs / 60) % 60, s = secs % 60
    var mm = h > 0 && m < 10 ? "0" + m : String(m)
    return (h > 0 ? h + ":" : "") + mm + ":" + (s < 10 ? "0" : "") + s
  }

  function formatSize(bytes) {
    if (bytes >= 1073741824) return strings.t("service.size.gb").arg(I18n.formatNumber(bytes / 1073741824, 1))
    if (bytes >= 1048576) return strings.t("service.size.mb").arg(I18n.formatNumber(Math.round(bytes / 1048576)))
    return strings.t("service.size.kb").arg(I18n.formatNumber(Math.max(1, Math.round(bytes / 1024))))
  }

  // Polls in a row where neither the TV, the speaker nor the screen answered (at most 5).
  property int missedPolls: 0
  // Every refreshIntervalSec while something answers; while nothing does (the TV is
  // unplugged, or this laptop is away from home), twice as long after each miss, up
  // to 5 minutes. With fastPolling (always, in this app) every 5s, unless conversion is needed.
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
      property bool done: false
      function finish() {
        if (done) return
        done = true
        root.stdinJobs = Math.max(0, root.stdinJobs - 1)
        destroy()
      }
      stdinEnabled: true
      onStarted: { began = true; write(input); stdinEnabled = false }
      onExited: function(code) { if (code !== 0) root.logFailure(command, code, ""); finish() }
      onRunningChanged: if (!running && !began) finish()
    }
  }

  // One castCmd jump, which goes as stdinJob does.
  Component {
    id: jumpJob
    Process {
      property bool began: false
      stderr: StdioCollector { id: jumpErr; waitForEnd: true }
      onStarted: began = true
      onExited: function(code) {
        if (code !== 0) {
          root.logFailure(command, code, jumpErr.text)
          let lines = String(jumpErr.text || "").trim().split("\n")
          root.holdError(lines[lines.length - 1] || strings.t("service.failed").arg("cast"))
        }
        destroy()
      }
      onRunningChanged: if (!running && !began) destroy()
    }
  }

  FilePicker { id: filePicker; svc: root; words: strings }

  // Why an action failed (an app that didn't open), said until the next action or for 8 s:
  // the status that follows it doesn't clear it (#303)
  function holdError(text) {
    lastError = text
    heldError = text
    errorHold.restart()
  }
  Timer { id: errorHold; interval: 8000; onTriggered: if (!actionProcess.running && root.lastError === root.heldError) root.lastError = "" }

  Timer { id: statusClear; interval: 3000; onTriggered: root.actionStatus = "" }
  Timer { id: delayedRefresh; interval: 1500; onTriggered: root.refresh() }

  Process {
    id: statusProcess
    property bool exited: false
    property string forTarget: ""   // the TV it asked about: a reply for another is dropped
    property string forSpeaker: ""
    property int asked: 0           // the changes until then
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
      if (forTarget !== root.target || forSpeaker !== root.pickedSpeaker) {
        // The app switched while this ran: it says nothing of the TV or speaker controlled now
        root._refreshAgain = false
        Qt.callLater(root.refresh)
        return
      }
      if (code === 0) root.applyStatus(statusOut.text)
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
        root.savedShows = (Array.isArray(parsed.shows) ? parsed.shows : []).map(function(s) {
          return { room: forKey, show: s.name, label: root.tvLabel(s.name), service: s.service, appOnly: s.app_only === true }
        })
        root._appsChecked = parsed.checked === true
      } catch (e) {}
    }
  }

  Process {
    id: inputsProcess
    property string forSource: ""
    property bool wanted: false   // false once the list is closed: a late answer isn't shown
    stdout: StdioCollector { id: inputsOut; waitForEnd: true }
    stderr: StdioCollector { id: inputsErr; waitForEnd: true }
    onExited: function(code) {
      if (code !== 0) root.logFailure(command, code, "")
      if (!wanted) return
      wanted = false
      if (forSource !== root.source) { Qt.callLater(root.toggleInputs); return }   // asked of what was on before
      let rows = null
      try { rows = JSON.parse(inputsOut.text) } catch (e) {}
      root.inputs = code === 0 && Array.isArray(rows) ? rows.filter(function(i) { return i && typeof i.id === "string" && i.id !== "" }) : []
      if (root.inputs.length === 0)
        root.holdError(code !== 0 && String(inputsErr.text || "").trim().split("\n").pop() || strings.t("service.noInputs"))
    }
  }

  // Check again for the CLI tools (e.g. after installing them) when asked to.
  function recheck() {
    missingCli = false
    refresh()
  }

  Process {
    id: actionProcess
    property bool began: false
    onStarted: began = true
    onRunningChanged: if (!running && !began && root.actionAccepted) finish(127, true)
    stdout: StdioCollector { id: actionOut; waitForEnd: true }
    stderr: StdioCollector { id: actionErr; waitForEnd: true }
    onExited: function(code) { finish(code, false) }
    function finish(code, failedStart) {
      if (!root.actionAccepted) return
      let detail = failedStart ? "" : actionErr.text
      if (code !== 0) root.logFailure(command, code, detail)
      if (root.actionKind === "move") root.moveEnded(code, code === 0 ? actionOut.text : detail)
      else if (code !== 0) {
        let lines = String(detail || "").trim().split("\n")
        root.holdError(lines[lines.length - 1] || strings.t("service.failed").arg(root.runningLabel))
        root._tvPower = -1
      }
      root.actionStatus = code === 0 && root.actionKind === "show" ? root.showNotice : ""
      if (root.actionStatus !== "") statusClear.restart()
      root.actionKind = ""
      root.actionAccepted = false
      delayedRefresh.restart()
    }
  }

  Process {
    id: youtubeProcess
    property string input: ""
    property bool began: false
    command: ["beam", "tv", "youtube", "--stdin"]
    onStarted: { began = true; write(input + "\n"); stdinEnabled = false }
    onRunningChanged: if (!running && !began && root.youtubeAccepted) finish(127, true)
    // What holds it up, as the remote shows it
    stdout: SplitParser {
      onRead: function(line) {
        if (/turning it on/.test(line)) root.youtubeStatus = strings.t("remote.yt.waking")
        else if (/who's watching/.test(line)) root.youtubeStatus = strings.t("remote.yt.pickAccount")
      }
    }
    stderr: StdioCollector { id: youtubeErr; waitForEnd: true }
    onExited: function(code) { finish(code, false) }
    function finish(code, failedStart) {
      if (!root.youtubeAccepted) return
      let detail = failedStart ? "" : youtubeErr.text
      if (code !== 0) root.logFailure(command, code, detail)
      if (code !== 0) {
        let lines = String(detail || "").trim().split("\n")
        root.holdError(lines[lines.length - 1] || strings.t("service.failed").arg(strings.t("service.action.youtube")))
        root.youtubeStatus = ""
      } else {
        root.youtubeStatus = strings.t("remote.yt.playing")
        youtubeStatusClear.restart()
      }
      root.youtubeAccepted = false
    }
  }
  Timer { id: youtubeStatusClear; interval: 5000; onTriggered: if (!youtubeProcess.running) root.youtubeStatus = "" }

  Process {
    id: volumeProcess
    property string forTarget: ""
    property string forSpeaker: ""
    property var args: []
    property bool began: false
    onStarted: began = true
    onRunningChanged: if (!running && !began && root.volumeAccepted) finish(127, true)
    stderr: StdioCollector { id: volumeErr; waitForEnd: true }
    onExited: function(code) { finish(code, false) }
    function finish(code, failedStart) {
      if (!root.volumeAccepted) return
      let detail = failedStart ? "" : volumeErr.text
      if (code !== 0) root.logFailure(command, code, detail)
      if (code !== 0) {
        let lines = String(detail || "").trim().split("\n")
        let fallback = failedStart ? strings.t("service.failed").arg(strings.t("remote.help.volume"))
          : root.hasSonos ? strings.t("service.speakerNoAnswer").arg(root.speakerBrand) : strings.t("service.tvNoAnswer")
        root.holdError(lines[lines.length - 1] || fallback)
      }
      if (code !== 0) root.rollbackVolume(volumeProcess.args, volumeProcess.forTarget, volumeProcess.forSpeaker)
      if (failedStart && volumeProcess.forTarget === root.target && volumeProcess.forSpeaker === root.standaloneSpeaker) {
        volumeDebounce.stop()
        root._volume = -1
        root._muted = -1
        root._pendingVolume = null
        root._steps = []
      }
      root.volumeAccepted = false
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
