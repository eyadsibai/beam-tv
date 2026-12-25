import Foundation
import SwiftUI

struct Scene: Identifiable, Hashable {
    let name: String
    let description: String
    var id: String { name }
    var title: String { name.prefix(1).uppercased() + name.dropFirst() }
    var symbol: String {
        switch name {
        case "off": return "power"
        case "night": return "moon.stars"
        case "movie": return "film"
        default: return "play.circle"
        }
    }
}

/// An app and a saved name can have the same label or even the same ID.
struct AppButton: Identifiable, Hashable {
    let id: String
    let label: String
    var show: String?
    var room = ""
    var service = ""
    var appOnly = false

    var hint: String {
        show == nil ? "Open \(label)" : "Open \(label) in \(service)"
    }
}

struct TVEntry: Identifiable, Hashable {
    let id: String
    let kind: String
    let host: String
    let current: Bool
    var controlOnly = false
    var title: String { id.replacingOccurrences(of: "_", with: " ").capitalized }
}

/// The LG target actually reached by a status or pipe connection. The saved
/// name alone cannot identify it when an environment override changes.
struct TVAudioTarget: Equatable {
    let id: String
    let endpoint: String
}

/// What `beam status --json` says, and the actions the panel and windows take.
/// The same commands the Omarchy bar widget runs.
@MainActor
final class Store: ObservableObject {
    @Published var missingCLI = Shell.which("beam") == nil
    @Published var configured = true
    @Published var tvID = ""
    @Published var tvKind = ""
    @Published var controlOnly = false
    @Published private var volumeSteps = false
    @Published var reachable = false
    @Published var notPaired = false  // the TV answers, but doesn't take keys from this Mac
    @Published var tvOn = false
    @Published var power = ""
    @Published var screenOff = false  // an LG TV in Screen Off: on, the panel dark (the switch turns it off)
    @Published var app = ""
    @Published var appName = ""     // what beam calls the app on screen
    @Published var apps: [AppButton] = []
    @Published var hasSonos = false   // a speaker (Sonos, HEOS or MusicCast) plays the TV's sound
    @Published var speakerBrand = "Sonos"
    @Published var volume: Double = 0
    @Published var muted = false
    @Published var volumeReachable = false
    @Published var scenes: [Scene] = []
    @Published var tvs: [TVEntry] = []
    @Published private(set) var speakers: [SpeakerEntry] = []
    @Published private(set) var selectedSpeakerID: String?
    @Published private(set) var speakerOutput: SpeakerOutput?
    private var selectionRevision = 0
    // Only set for the new, explicitly confirmed speaker-to-TV handoff in a
    // Remote. The panel's existing TV selector still uses the saved default.
    private(set) var boundTVID: String?
    var mayWakeOnPipeOpen: Bool { boundTVID == nil }
    func tvArgs(_ words: [String]) -> [String] { pinned(words, to: boundTVID ?? "") }

    var speakerMode: Bool { selectedSpeakerID != nil }
    var currentTV: TVEntry? { tvs.first(where: \.current) }
    var deviceSelection: String {
        if let selectedSpeakerID { return "speaker:" + selectedSpeakerID }
        return "tv:" + (currentTV?.id ?? "")
    }
    var speakerTitle: String {
        speakers.first(where: { $0.id == selectedSpeakerID })?.title
            ?? selectedSpeakerID?.replacingOccurrences(of: "_", with: " ").capitalized ?? "Speaker"
    }
    @Published var busy = ""          // what's being done, shown under the TV's name
    @Published var lastError = ""
    /// What a move to another TV is doing, or for a while how it went. It's too long for the status line.
    @Published private(set) var moveSaid = ""
    @Published private(set) var moveFailed = false
    @Published private(set) var moving = false
    private var moveClear: Timer?
    /// The TVs that what's on this one can go on on.
    var moveTargets: [TVEntry] { speakerMode || tvID.isEmpty ? [] : tvs.filter { $0.id != tvID } }
    @Published private var showNotice = ""
    private var showNoticeClear: Timer?
    /// Why the last action failed, for a while (ActionError); apply() leaves it be
    @Published var actionError = ActionError()
    private var actionErrorClear: Timer?
    @Published var loaded = false
    /// When the sleep timer (`beam tv off --in 45m`) turns the TV off, or nil
    @Published var sleepEnd: Date?
    /// What a schedule does next to the TV or the speaker that's shown, or nil
    @Published private(set) var comingUp: ComingUp?
    /// What fits what's on the TV. A Remote's Store asks for it, the panel's doesn't.
    @Published private(set) var strip = TVStrip()
    /// The TV's inputs, once asked for (toggleInputs), until something else is on
    @Published private(set) var inputs: [TVInput] = []
    private var inputsAsked: UUID?
    // While something here changes what's on, its keys are gone, and a status asked for before or
    // during that doesn't bring them back. The next one says what's on.
    private var changing = Set<UUID>()
    private var changes = 0

    /// Poll every 5 s while open. The panel also polls once a minute when closed.
    var watching = 0 { didSet { schedule() } }
    private var timer: Timer?
    private let pollWhenIdle: Bool
    private var volumeTask: Task<Void, Never>?
    private var pendingVolumeTarget: TVAudioTarget?
    @Published private(set) var tvEndpoint = ""
    @Published private(set) var audioSnapshotRevision = 0
    private(set) var pipeTargetSupported = false
    private(set) var wakeTarget = ""
    private var latestTVMuteToken: UUID?
    private var pendingTVMutes: [UUID: TVAudioTarget] = [:]
    private var tvAudioRevision = 0
    private var powerHold: Date?    // after a power press, trust it over the TV for a while

    var tvAudioTarget: TVAudioTarget? {
        guard loaded, !speakerMode, tvKind == "lg", !tvEndpoint.isEmpty else { return nil }
        return TVAudioTarget(id: tvID, endpoint: tvEndpoint)
    }

    var volumeChangePending: Bool { volumeTask != nil }
    var tvMuteInFlight: Bool {
        guard !hasSonos, let target = tvAudioTarget else { return false }
        return pendingTVMutes.values.contains(target)
    }

    init(initialSpeakerID: String? = nil, pollWhenIdle: Bool = true) {
        self.pollWhenIdle = pollWhenIdle
        selectedSpeakerID = initialSpeakerID
        schedule()
        refresh()
    }

    var tvTitle: String {
        tvID.isEmpty ? "TV" : tvID.replacingOccurrences(of: "_", with: " ").capitalized
    }

    /// What plays, by its title, when the TV says (an Android TV with network debugging)
    @Published var nowTitle = ""

    /// Whole minutes until the sleep timer turns the TV off (at least 1), or nil without one
    var sleepMinutes: Int? {
        guard let end = sleepEnd, end > Date() else { return nil }
        return max(1, Int((end.timeIntervalSinceNow / 60).rounded(.up)))
    }

    /// Whether the status line is a failure: an action's, or the status's own
    var failing: Bool { !actionError.shown().isEmpty || !lastError.isEmpty }

    var statusLine: String {
        if missingCLI { return "The rimokon command isn't installed" }
        if !busy.isEmpty { return busy }
        if !actionError.shown().isEmpty { return actionError.shown() }
        if !lastError.isEmpty { return lastError }
        if !showNotice.isEmpty { return showNotice }
        if !loaded { return "Looking for the TV…" }
        if notPaired { return "Not paired: run rimokon pair" }
        if !reachable { return "Can't reach the TV" }
        if !tvOn { return "Off" }
        if screenOff { return "On · screen off" }
        let what = nowTitle.isEmpty ? appName : nowTitle
        return what.isEmpty ? "On" : "On · \(what)"
    }

    var speakerStatusLine: String {
        if !busy.isEmpty { return busy }
        if !actionError.shown().isEmpty { return actionError.shown() }
        if !lastError.isEmpty { return lastError }
        guard let speakerOutput else { return "Looking for the speaker…" }
        if !speakerOutput.reachable { return "Can't reach the speaker" }
        switch speakerOutput.playback {
        case "PLAYING": return "Playing"
        case "PAUSED_PLAYBACK", "PAUSED": return "Paused"
        case "STOPPED": return "Stopped"
        default: return "Ready"
        }
    }

    private func schedule() {
        timer?.invalidate()
        timer = nil
        guard pollWhenIdle || watching > 0 else { return }
        let interval: TimeInterval = watching > 0 ? 5 : 60
        timer = Timer.scheduledTimer(withTimeInterval: interval, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.refresh() }
        }
        if watching > 0 { refresh() }
    }

    private(set) var refreshing = false
    private var refreshQueued = false
    func refresh(reconcile: Bool = false) {
        missingCLI = Shell.which("beam") == nil
        guard !missingCLI else { return }
        if refreshing {
            if reconcile { refreshQueued = true }
            return
        }
        refreshing = true
        let revision = selectionRevision
        let audioRevision = tvAudioRevision
        let selected = selectedSpeakerID
        let asked = changes
        // An older rimokon ignores --remote-controls
        let args = tvArgs(SpeakerOutput.statusArgs(selected) + ["--target"]) + (pollWhenIdle || speakerMode ? [] : ["--remote-controls"])
        Task {
            defer {
                refreshing = false
                if refreshQueued {
                    refreshQueued = false
                    refresh()
                }
            }
            let r = await Shell.run("beam", args, timeout: 20)
            if r.status == 2, let selected, revision == selectionRevision {
                // Refresh available choices without selecting another output.
                async let speakerList = Shell.run("beam", ["speakers", "--json"], timeout: 20)
                async let tvList = Shell.run("beam", ["tvs", "--json"], timeout: 20)
                let (speakerRows, tvRows) = await (speakerList, tvList)
                if speakerRows.ok, tvRows.ok, revision == selectionRevision {
                    let speakers = JSON.array(speakerRows.out)
                    let tvs = JSON.array(tvRows.out)
                    unavailableSpeaker(["speakers": speakers, "tvs": tvs,
                                        "setup": ["configured": !speakers.isEmpty || !tvs.isEmpty]],
                                       selected: selected)
                    return
                }
            }
            guard revision == selectionRevision else { refreshQueued = true; return }
            guard r.ok, let s = JSON.object(r.out) else {
                tvEndpoint = ""
                wakeTarget = ""
                strip = TVStrip()
                closeInputs()
                clearTVAudioHolds()
                audioSnapshotRevision += 1
                if !r.ok {
                    if selected != nil || boundTVID != nil {
                        clearSelection()
                        if boundTVID != nil { loaded = false }
                    }
                    lastError = r.reason
                }
                return
            }
            if let boundTVID, s.obj("tv").str("id") != boundTVID {
                clearSelection()
                loaded = false
                lastError = "Couldn't verify the selected TV"
                return
            }
            if let selected {
                let reported = SpeakerOutput(s.obj("speaker"))
                if reported.entry.id != selected || !s.list("speakers").contains(where: { $0.str("id") == selected }) {
                    unavailableSpeaker(s, selected: selected)
                    return
                }
            }
            let before = source
            apply(s, audioRevision: audioRevision)
            strip = asked == changes && changing.isEmpty && !speakerMode ? TVStrip(s.obj("contextual")) : TVStrip()
            if source != before { closeInputs() }
            audioSnapshotRevision += 1
        }
    }

    private func inventory(_ s: [String: Any]) {
        configured = s.obj("setup")["configured"] as? Bool ?? true
        tvs = s.list("tvs").map {
            TVEntry(id: $0.str("id").isEmpty ? $0.str("name") : $0.str("id"),
                    kind: $0.str("kind"), host: $0.str("host"), current: $0.bool("current"),
                    controlOnly: !$0.can("cast"))
        }
        speakers = s.list("speakers").map(SpeakerEntry.init).filter { !$0.id.isEmpty }
    }

    private func unavailableSpeaker(_ s: [String: Any], selected: String) {
        clearSelection()
        inventory(s)
        loaded = true
        lastError = speakers.contains(where: { $0.id == selected })
            ? "Couldn't verify \(speakerTitle)"
            : "\(speakerTitle) is no longer configured. Choose another output."
    }

    private func apply(_ s: [String: Any], audioRevision: Int) {
        let previousAudioTarget = tvAudioTarget
        let previouslyLinked = hasSonos
        loaded = true
        lastError = ""
        inventory(s)
        let tv = s.obj("tv")
        tvID = tv.str("id")
        tvKind = tv.str("backend")
        controlOnly = !tv.can("cast")
        volumeSteps = !tv.can("level") && tv.str("backend") != "cec"  // CEC may say one
        pipeTargetSupported = tv.keys.contains("endpoint") && tv.keys.contains("wake_target")
        tvEndpoint = tv.str("endpoint")
        wakeTarget = tv.str("wake_target")
        reachable = tv.bool("reachable")
        notPaired = tv["paired"] as? Bool == false
        power = tv.str("power")
        screenOff = tv.bool("screen_off")
        // sleep_at is the deadline itself; sleep_in was sampled before the TV answered
        sleepEnd = ISO8601DateFormatter().date(from: tv.str("sleep_at"))
            ?? (tv["sleep_in"] as? NSNumber).map { Date().addingTimeInterval($0.doubleValue) }
        app = tv.str("app")
        // beam names the app on screen, the same as on Omarchy; the bare id if it doesn't
        appName = tv.str("app_name").isEmpty ? (app == "?" ? "" : app) : tv.str("app_name")
        nowTitle = tv.obj("playing").str("title")
        if let hold = powerHold, hold > Date() {
            // keep the switch where the user put it until the TV catches up
        } else {
            powerHold = nil
            tvOn = tv.bool("on")
        }
        // "speaker" since HEOS and MusicCast came; "sonos" before (the same object)
        let sonos = s["speaker"] != nil ? s.obj("speaker") : s.obj("sonos")
        let reported = SpeakerOutput(sonos)
        selectedSpeakerID = SpeakerOutput.initialSelection(selectedSpeakerID, hasTVs: !tvs.isEmpty,
                                                            speakers: speakers, reported: reported)
        let shown: [String: Any] = !speakerMode ? tv : selectedSpeakerID == reported.entry.id ? sonos : [:]
        comingUp = ComingUp(shown.obj("schedule"))
        if speakerMode {
            if previousAudioTarget != nil { clearTVAudioHolds() }
            speakerOutput = selectedSpeakerID == reported.entry.id ? reported : nil
            if volumeTask == nil {
                volume = speakerOutput?.volume ?? 0
                muted = speakerOutput?.muted ?? false
                volumeReachable = speakerOutput?.reachable ?? false
            }
            apps = []
            return
        }
        speakerOutput = nil
        hasSonos = !sonos.str("host").isEmpty
        speakerBrand = ["heos": "HEOS", "musiccast": "MusicCast"][sonos.str("kind")] ?? "Sonos"
        // A status request can have sampled the volume before a newer pipe
        // notification. Its other fields remain useful, and another TV's
        // status should still populate its own level.
        let audioTarget = tvAudioTarget
        if audioTarget != previousAudioTarget || hasSonos != previouslyLinked { clearTVAudioHolds() }
        let audioIsCurrent = audioTarget == nil || audioTarget != previousAudioTarget || audioRevision == tvAudioRevision
        let holdingVolume = volumeChangePending && (hasSonos || audioTarget == nil || pendingVolumeTarget == audioTarget)
        if !holdingVolume {
            if hasSonos, sonos.bool("reachable") {
                volume = sonos.num("volume"); muted = sonos.bool("muted"); volumeReachable = true
            } else if audioIsCurrent {
                if reachable && stepVolumeOnly {
                    volumeReachable = true
                    muted = false // ECP does not report the mute state.
                } else if reachable, tv["volume"] != nil {
                    volume = tv.num("volume")
                    if !tvMuteInFlight { muted = tv.bool("muted") }
                    volumeReachable = true
                } else {
                    volumeReachable = false
                }
            }
        }
        scenes = s.list("scenes").map { Scene(name: $0.str("name"), description: $0.str("description")) }
        refreshApps()
    }

    /// The LG pipe reports the TV's own audio, immediately. The menu and
    /// remote may be on different TVs or speakers. Keep each local action's
    /// optimistic level or mute bit until its command ends.
    func applyTVVolume(_ event: TVPipeVolume, from target: TVAudioTarget) {
        guard tvAudioTarget == target, !hasSonos else { return }
        tvAudioRevision += 1
        if !volumeChangePending || pendingVolumeTarget != target { volume = event.level }
        if !tvMuteInFlight { muted = event.muted }
        volumeReachable = true
    }

    // MARK: app buttons

    private var appsFor = ""           // the TV the buttons are for
    private var appsAt = Date.distantPast
    private var appsChecked = false
    private var loadingApps = false
    private var appsMadeReachable = false   // the TV answered when the list was made
    private var forcePending = false        // asked for while one ran (BEAM_APPS may have changed)

    /// Your favourites (BEAM_APPS) the TV can open. Asked again when the TV changes, and while
    /// a window or the panel is open, when the TV answers after a list made without it or at
    /// most once a minute (beam keeps the TV's own list for 10 minutes). force: now, e.g.
    /// when the remote opens.
    func refreshApps(force: Bool = false) {
        guard !speakerMode else { return }
        let key = tvID + "/" + tvKind
        if key != appsFor { apps = [] }   // another TV: none of the old buttons may apply
        guard !missingCLI else { return }
        guard !loadingApps else { if force { forcePending = true }; return }
        // Once a minute; at once when a list made while the TV was away can now be checked
        // (not again and again for a TV that answers but won't list its apps)
        let stale = watching > 0 && (Date().timeIntervalSince(appsAt) > 60
                                     || (!appsChecked && reachable && !appsMadeReachable))
        guard force || key != appsFor || stale else { return }
        loadingApps = true
        let madeReachable = reachable
        // Pinned to the TV the status named, so a switch in the meantime can't answer for another
        let args = pinned(["apps", "--json"], to: tvID)
        Task {
            let r = await Shell.run("beam", args, timeout: 40)
            loadingApps = false
            let again = forcePending
            forcePending = false
            // The TV changed while this ran: its buttons are for the old one. Ask for the new one.
            guard !speakerMode else { return }
            guard key == tvID + "/" + tvKind else { refreshApps(force: true); return }
            defer { if again { refreshApps(force: true) } }
            appsFor = key
            appsAt = Date()
            appsMadeReachable = madeReachable
            guard r.ok, let s = JSON.object(r.out) else { return }
            appsChecked = s.bool("checked")
            let favourites: [AppButton] = s.list("apps").compactMap { a in
                guard a.bool("available"), !a.str("id").isEmpty else { return nil }
                return AppButton(id: a.str("id"), label: a.str("label").isEmpty ? a.str("name") : a.str("label"))
            }
            let shows: [AppButton] = s.list("shows").compactMap { item in
                let name = item.str("name"), service = item.str("service")
                guard !name.isEmpty, !service.isEmpty else { return nil }
                return AppButton(id: "show:\(name)", label: name.replacingOccurrences(of: "_", with: " "),
                                 show: name, room: key, service: service, appOnly: item.bool("app_only"))
            }
            apps = favourites + shows
        }
    }

    // MARK: what's on the TV

    /// Whether the TV said that this fits what's on it: "search_youtube" or "inputs"
    func offers(_ action: String) -> Bool {
        loaded && !speakerMode && !tvID.isEmpty && strip.target == tvID && strip.actions.contains(action)
    }

    private struct Source: Equatable {
        let tv: String, kind: String, app: String, strip: TVStrip
    }

    /// Another app, input or TV is another source, and what was asked of the one before is dropped.
    private var source: Source { Source(tv: tvID, kind: tvKind, app: app, strip: strip) }

    /// Something here begins to change what's on, until endChange
    func beginChange() -> UUID {
        let id = UUID()
        changing.insert(id)
        changes += 1
        strip = TVStrip()
        closeInputs()
        return id
    }

    func endChange(_ id: UUID) {
        guard changing.remove(id) != nil else { return }
        changes += 1
    }

    private func closeInputs() {
        inputs = []
        inputsAsked = nil
    }

    func toggleInputs() {
        if !inputs.isEmpty || inputsAsked != nil { closeInputs(); return }
        guard offers("inputs") else { return }
        newAction()
        let id = UUID()
        inputsAsked = id
        let args = pinned(["tv", "input", "--json"], to: tvID)
        Task {
            let r = await Shell.run("beam", args, timeout: 40)
            guard inputsAsked == id else { return }   // closed, or something else is on
            inputsAsked = nil
            guard r.ok else { failed(r.reason); return }
            inputs = JSON.array(r.out).compactMap(TVInput.init)
            if inputs.isEmpty { failed("The TV didn't list its inputs") }
        }
    }

    func chooseInput(_ input: TVInput) {
        guard offers("inputs") else { return }
        beam(pinned(["tv", "input", "--exact", input.id], to: tvID), saying: "Switching to \(input.label)…", changesTV: true)
    }

    // MARK: actions

    /// Runs `beam args...`, saying what it does meanwhile and why it failed after. changesTV: what's
    /// on the TV is another once it's done.
    func beam(_ args: [String], saying: String, changesTV: Bool = false, notice: String = "") {
        busy = saying
        lastError = ""
        newAction()
        let revision = selectionRevision
        let change = changesTV ? beginChange() : nil
        Task {
            let r = await Shell.run("beam", args, timeout: 120)
            if let change { endChange(change) }
            guard revision == selectionRevision else { return }
            busy = ""
            if !r.ok {
                failed(r.reason)
            } else if !notice.isEmpty {
                showNotice = notice
                showNoticeClear = Timer.scheduledTimer(withTimeInterval: 3, repeats: false) { [weak self] _ in
                    Task { @MainActor in self?.showNotice = "" }
                }
            }
            refresh()
        }
    }

    /// An action begins: an earlier one's failure is no longer said.
    func newAction() {
        showNotice = ""
        showNoticeClear?.invalidate()
        latestTVMuteToken = nil
        actionError.clear()
        actionErrorClear?.invalidate()
    }

    /// Says why an action failed until the next one, or for ActionError.lasts seconds.
    private func failed(_ why: String) {
        actionError.failed(why)
        actionErrorClear?.invalidate()
        actionErrorClear = Timer.scheduledTimer(withTimeInterval: ActionError.lasts, repeats: false) { [weak self] _ in
            Task { @MainActor in self?.actionError.clear() }
        }
    }

    func setPower(_ on: Bool) {
        tvOn = on
        screenOff = false
        if !on { sleepEnd = nil }   // beam tv off cancels the sleep timer
        powerHold = Date().addingTimeInterval(45)
        beam(tvArgs(["tv", on ? "on" : "off"]), saying: on ? "Turning the TV on…" : "Turning the TV off…", changesTV: true)
    }

    func setVolume(_ value: Double) {
        guard !speakerMode || (speakerOutput?.reachable == true && volumeReachable) else { return }
        newAction()
        if tvAudioTarget != nil && !hasSonos { tvAudioRevision += 1 }
        volume = value.rounded()
        let words = ["vol", String(Int(volume))]
        let args = speakerOutput?.args(words) ?? pinned(words, to: tvID)
        volumeTask?.cancel()
        pendingVolumeTarget = hasSonos ? nil : tvAudioTarget
        volumeTask = Task {
            try? await Task.sleep(nanoseconds: 150_000_000)
            guard !Task.isCancelled else { return }
            let result = await Shell.run("beam", args, timeout: 20)
            guard !Task.isCancelled else { return }
            volumeTask = nil
            pendingVolumeTarget = nil
            if !result.ok { failed(result.reason) }
            refresh(reconcile: true)
        }
    }

    // ECP has volume keys but no level. A linked speaker keeps its own slider.
    var stepVolumeOnly: Bool { !speakerMode && !hasSonos && volumeSteps }

    func nudgeVolume(_ delta: Double) {
        if stepVolumeOnly {
            guard volumeReachable, delta != 0 else { return }
            beam(tvArgs(["vol", delta > 0 ? "up" : "down"]), saying: "Volume…")
        } else {
            setVolume(min(100, max(0, volume + delta)))
        }
    }

    func toggleMute() {
        guard !speakerMode || (speakerOutput?.reachable == true && volumeReachable) else { return }
        if stepVolumeOnly {
            if volumeReachable { beam(tvArgs(["mute"]), saying: "Toggling mute…") }
            return
        }
        newAction()
        muted.toggle()
        let words = [muted ? "mute" : "unmute"]
        if let speakerOutput {
            beam(speakerOutput.args(words), saying: muted ? "Muting…" : "Unmuting…")
        } else if let target = tvAudioTarget, !hasSonos {
            // Mute may wait for the TV to confirm. Track every outstanding
            // request for this target, including rapid mute/unmute clicks.
            let token = UUID()
            let revision = selectionRevision
            let args = pinned(words, to: target.id)
            pendingTVMutes[token] = target
            latestTVMuteToken = token
            tvAudioRevision += 1
            Task {
                let result = await Shell.run("beam", args, timeout: 300)
                pendingTVMutes.removeValue(forKey: token)
                guard tvAudioTarget == target, !hasSonos else { return }
                if revision == selectionRevision, latestTVMuteToken == token, !result.ok { failed(result.reason) }
                refresh(reconcile: true)
            }
        } else {
            Shell.fire("beam", pinned(words, to: tvID))
        }
    }

    /// Screen Off (LG): the picture back, the sound as it was
    func screenOn() {
        screenOff = false
        beam(tvArgs(["tv", "screen", "on"]), saying: "Turning the TV screen on…")
    }

    func cancelSleep() {
        sleepEnd = nil
        beam(tvArgs(["tv", "off", "--cancel"]), saying: "Cancelling the sleep timer…")
    }

    func runScene(_ scene: Scene) { beam(tvArgs([scene.name]), saying: "\(scene.title)…", changesTV: true) }
    /// The independent speaker picker can return to the current TV. Changing the
    /// CLI's TV default remains the existing, separate TV selector.
    func selectDevice(_ selection: String) {
        guard selection != deviceSelection else { return }
        if let speaker = speakers.first(where: { "speaker:" + $0.id == selection }) {
            clearSelection()
            selectedSpeakerID = speaker.id
            boundTVID = nil
            refresh()
        } else if let tv = currentTV, selection == "tv:" + tv.id {
            clearSelection()
            selectedSpeakerID = nil
            if !pollWhenIdle { boundTVID = tv.id }
            loaded = false
            refresh()
        }
    }

    private func clearTVAudioHolds() {
        pendingTVMutes.removeAll()
        latestTVMuteToken = nil
        if pendingVolumeTarget != nil {
            volumeTask?.cancel()
            volumeTask = nil
            pendingVolumeTarget = nil
        }
    }

    private func clearSelection() {
        clearTVAudioHolds()
        selectionRevision += 1
        volumeTask?.cancel()
        volumeTask = nil
        pendingVolumeTarget = nil
        volumeReachable = false
        speakerOutput = nil
        comingUp = nil
        strip = TVStrip()
        closeInputs()
        changing.removeAll()   // a remote that's gone doesn't say when its video has started
        changes += 1
        busy = ""
        lastError = ""
        newAction()
    }

    func useTV(_ tv: TVEntry) { beam(["use", tv.id], saying: "Switching to \(tv.title)…", changesTV: true) }

    /// Go on watching on another TV (rimokon move). This one plays on until the other one does.
    func moveTo(_ tv: TVEntry) {
        guard !moving, moveTargets.contains(tv) else { return }
        moving = true
        moveFailed = false
        moveClear?.invalidate()
        moveSaid = "Moving to \(tv.title)… \(tvTitle) goes on until it plays there."
        let args = pinned(["move", "=" + tv.id], to: tvID)
        Task {
            let r = await Shell.run("beam", args, timeout: 240)
            moving = false
            moveFailed = !r.ok
            moveSaid = r.ok ? r.out.split(separator: "\n").last.map(String.init) ?? "" : r.reason
            moveClear = Timer.scheduledTimer(withTimeInterval: 20, repeats: false) { [weak self] _ in
                Task { @MainActor in self?.moveSaid = "" }
            }
            refresh()
        }
    }

    func playSpeaker(_ action: String) {
        guard let args = speakerOutput?.transportArgs(action), speakerMode else { return }
        beam(args, saying: action == "play" ? "Playing…" : "Pausing…")
    }
    /// On the TV its button was listed for (refreshApps pins the list the same way), saying
    /// why when it can't
    func openApp(_ app: AppButton) {
        if let name = app.show {
            guard !speakerMode, !tvID.isEmpty, app.room == appsFor, appsFor == tvID + "/" + tvKind,
                  apps.contains(app) else { return }
            let notice = app.appOnly ? (Locale.current.language.languageCode?.identifier == "ar"
                ? "يفتح تطبيق \(app.service) فقط. اختر العرض من داخله."
                : "Opening only \(app.service). Choose the show there.") : ""
            beam(pinned(["show", name], to: tvID), saying: "Opening \(app.label)…", changesTV: true, notice: notice)
            return
        }
        beam(pinned(["tv", "app", app.id], to: tvID), saying: "Opening \(app.label)…", changesTV: true)
    }
    func tvKey(_ action: String) {
        newAction()
        Shell.fire("beam", tvArgs(["tv", action]))
    }
    func setup() { Shell.inTerminal("\(Shell.which("rimokon") == nil ? "beam" : "rimokon") setup") }
}
