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

/// A favourite app (BEAM_APPS) the current TV can open, from `beam apps --json`.
struct AppButton: Identifiable, Hashable {
    let id: String      // what `beam tv app` takes to open it
    let label: String
}

struct TVEntry: Identifiable, Hashable {
    let id: String
    let kind: String
    let host: String
    let current: Bool
    var title: String { id.replacingOccurrences(of: "_", with: " ").capitalized }
}

/// What `beam status --json` says, and the actions the panel and windows take.
/// The same commands the Omarchy bar widget runs.
@MainActor
final class Store: ObservableObject {
    @Published var missingCLI = Shell.which("beam") == nil
    @Published var configured = true
    @Published var tvID = ""
    @Published var tvKind = ""
    @Published var reachable = false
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
    @Published var busy = ""          // what's being done, shown under the TV's name
    @Published var lastError = ""
    /// Why the last action failed, for a while (ActionError); apply() leaves it be
    @Published var actionError = ActionError()
    private var actionErrorClear: Timer?
    @Published var loaded = false
    /// When the sleep timer (`beam tv off --in 45m`) turns the TV off, or nil
    @Published var sleepEnd: Date?

    /// Poll every 5 s while a window or the panel is open, else every minute.
    var watching = 0 { didSet { schedule() } }
    private var timer: Timer?
    private var volumeTask: Task<Void, Never>?
    private var powerHold: Date?    // after a power press, trust it over the TV for a while

    init() {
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
        if missingCLI { return "The beam command isn't installed" }
        if !busy.isEmpty { return busy }
        if !actionError.shown().isEmpty { return actionError.shown() }
        if !lastError.isEmpty { return lastError }
        if !loaded { return "Looking for the TV…" }
        if !reachable { return "Can't reach the TV" }
        if !tvOn { return "Off" }
        if screenOff { return "On · screen off" }
        let what = nowTitle.isEmpty ? appName : nowTitle
        return what.isEmpty ? "On" : "On · \(what)"
    }

    private func schedule() {
        timer?.invalidate()
        let interval: TimeInterval = watching > 0 ? 5 : 60
        timer = Timer.scheduledTimer(withTimeInterval: interval, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.refresh() }
        }
        if watching > 0 { refresh() }
    }

    private var refreshing = false
    func refresh() {
        missingCLI = Shell.which("beam") == nil
        guard !missingCLI, !refreshing else { return }
        refreshing = true
        Task {
            let r = await Shell.run("beam", ["status", "--json"], timeout: 20)
            refreshing = false
            guard r.ok, let s = JSON.object(r.out) else {
                if !r.ok { lastError = r.reason }
                return
            }
            apply(s)
        }
    }

    private func apply(_ s: [String: Any]) {
        loaded = true
        lastError = ""
        configured = s.obj("setup")["configured"] as? Bool ?? true
        let tv = s.obj("tv")
        tvID = tv.str("id")
        tvKind = tv.str("backend")
        reachable = tv.bool("reachable")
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
        hasSonos = !sonos.str("host").isEmpty
        speakerBrand = ["heos": "HEOS", "musiccast": "MusicCast"][sonos.str("kind")] ?? "Sonos"
        if volumeTask == nil {
            if hasSonos, sonos.bool("reachable") {
                volume = sonos.num("volume"); muted = sonos.bool("muted"); volumeReachable = true
            } else if reachable, tv["volume"] != nil {
                volume = tv.num("volume"); muted = tv.bool("muted"); volumeReachable = true
            } else {
                volumeReachable = false
            }
        }
        scenes = s.list("scenes").map { Scene(name: $0.str("name"), description: $0.str("description")) }
        tvs = s.list("tvs").map { TVEntry(id: $0.str("id"), kind: $0.str("kind"), host: $0.str("host"), current: $0.bool("current")) }
        refreshApps()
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
            guard key == tvID + "/" + tvKind else { refreshApps(force: true); return }
            defer { if again { refreshApps(force: true) } }
            appsFor = key
            appsAt = Date()
            appsMadeReachable = madeReachable
            guard r.ok, let s = JSON.object(r.out) else { return }
            appsChecked = s.bool("checked")
            apps = s.list("apps").compactMap { a in
                guard a.bool("available"), !a.str("id").isEmpty else { return nil }
                return AppButton(id: a.str("id"), label: a.str("label").isEmpty ? a.str("name") : a.str("label"))
            }
        }
    }

    // MARK: actions

    /// Runs `beam args...`, saying what it does meanwhile and why it failed after.
    func beam(_ args: [String], saying: String) {
        busy = saying
        lastError = ""
        newAction()
        Task {
            let r = await Shell.run("beam", args, timeout: 120)
            busy = ""
            if !r.ok { failed(r.reason) }
            refresh()
        }
    }

    /// An action begins: an earlier one's failure is no longer said.
    private func newAction() {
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
        beam(["tv", on ? "on" : "off"], saying: on ? "Turning the TV on…" : "Turning the TV off…")
    }

    func setVolume(_ value: Double) {
        newAction()
        volume = value.rounded()
        volumeTask?.cancel()
        volumeTask = Task {
            try? await Task.sleep(nanoseconds: 150_000_000)
            guard !Task.isCancelled else { return }
            _ = await Shell.run("beam", ["vol", String(Int(volume))], timeout: 20)
            volumeTask = nil
        }
    }

    func nudgeVolume(_ delta: Double) { setVolume(min(100, max(0, volume + delta))) }

    func toggleMute() {
        newAction()
        muted.toggle()
        Shell.fire("beam", [muted ? "mute" : "unmute"])
    }

    /// Screen Off (LG): the picture back, the sound as it was
    func screenOn() {
        screenOff = false
        beam(["tv", "screen", "on"], saying: "Turning the TV screen on…")
    }

    func cancelSleep() {
        sleepEnd = nil
        beam(["tv", "off", "--cancel"], saying: "Cancelling the sleep timer…")
    }

    func runScene(_ scene: Scene) { beam([scene.name], saying: "\(scene.title)…") }
    func useTV(_ tv: TVEntry) { beam(["use", tv.id], saying: "Switching to \(tv.title)…") }
    /// On the TV its button was listed for (refreshApps pins the list the same way), saying
    /// why when it can't
    func openApp(_ app: AppButton) {
        beam(pinned(["tv", "app", app.id], to: tvID), saying: "Opening \(app.label)…")
    }
    func tvKey(_ action: String) {
        newAction()
        Shell.fire("beam", ["tv", action])
    }
    func setup() { Shell.inTerminal("beam setup") }
}
