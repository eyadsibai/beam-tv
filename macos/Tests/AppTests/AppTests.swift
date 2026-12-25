import AppKit
import Darwin
import Foundation
import SwiftUI

// What the app does (#864): its real Store, menu panel and remote window, with a rimokon that writes
// down each command it gets and answers what the test says. The commands and the controls that are
// there count, not how the source is written. core/internal/contract/frontend/mac_app_darwin_test.go
// builds and runs it.

// These two are in BeamApp.swift, whose own @main can't be here too.
func bringForward() {}
func closePanel() {}

@main
struct AppTests {
    @MainActor
    static func main() {
        // Never the user's own rimokon
        let env = ProcessInfo.processInfo.environment
        guard env["BEAM_NO_DISCOVERY"] == "1", let home = env["HOME"],
              Shell.which("beam") == home + "/bin/rimokon" else { fatalError("isolated rimokon required") }
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        Task { @MainActor in
            var failed = false
            for (name, test) in tests {
                say("START " + name)
                do {
                    Fake.reset()
                    try await test()
                    say("PASS " + name)
                } catch {
                    failed = true
                    say("FAIL " + name + ": " + error.localizedDescription)
                }
            }
            exit(failed ? 1 : 0)
        }
        app.run()
    }

    static let tests: [(String, @MainActor () async throws -> Void)] = [
        ("a TV's mute and volume", muteAndVolumeOfATV),
        ("a TV without a pipe target", muteOfAnotherTV),
        ("a speaker's mute, volume and playback", speakerControls),
        ("choosing a speaker and going back", choosing),
        ("a speaker that's gone", speakerGone),
        ("another speaker's answer", anotherSpeakersAnswer),
        ("another TV's answer", anotherTVsAnswer),
        ("what a schedule does next", comingUp),
        ("moving to another TV", move),
        ("the panel for a TV and for a speaker", panel),
        ("the remote window for a speaker", remoteForASpeaker),
        ("the remote window for a TV", remoteForATV),
    ]

    // MARK: the Store

    @MainActor
    static func muteAndVolumeOfATV() async throws {
        let store = try await opened()
        try check(store.volume == 12 && !store.muted, "the volume isn't the TV's")
        Fake.answer(volume: 12, muted: true) // as the TV has it after that
        store.toggleMute()
        try check(store.muted, "mute doesn't show at once")
        try await until("mute to be sent and confirmed") { Fake.actions() == ["-t =living mute"] && settled(store) }
        try check(store.muted, "mute isn't shown any more")
        Fake.answer(volume: 12, muted: false)
        store.toggleMute()
        try await until("unmute") { Fake.actions() == ["-t =living mute", "-t =living unmute"] && settled(store) }
        try check(!store.muted, "unmute isn't shown")
        Fake.answer(volume: 49)
        store.setVolume(49)
        try await until("the level") { Fake.actions().last == "-t =living vol 49" && settled(store) }
        try check(store.volume == 49, "the level isn't shown")
    }

    @MainActor
    static func muteOfAnotherTV() async throws {
        Fake.answer(kind: "androidtv", volume: 12)
        let store = try await opened()
        store.toggleMute()
        try await until("mute") { Fake.actions() == ["-t =living mute"] }
        store.toggleMute()
        try await until("unmute") { Fake.actions() == ["-t =living mute", "-t =living unmute"] }
    }

    @MainActor
    static func speakerControls() async throws {
        Fake.answer(volume: 12, speaker: Fake.kitchen(volume: 20))
        let store = try await opened(speaker: "kitchen")
        try check(Fake.calls().first == "-s =kitchen status --json --target", "it asks about \(Fake.calls().first ?? "nothing")")
        try check(store.speakerMode && store.volumeReachable && store.volume == 20, "the level isn't the speaker's")
        Fake.answer(volume: 12, speaker: Fake.kitchen(volume: 20, muted: true))
        store.toggleMute()
        try await until("mute") { Fake.actions() == ["-s =kitchen mute"] && settled(store) }
        Fake.answer(volume: 12, speaker: Fake.kitchen(volume: 20))
        store.toggleMute()
        try await until("unmute") { Fake.actions().last == "-s =kitchen unmute" && settled(store) }
        Fake.answer(volume: 12, speaker: Fake.kitchen(volume: 35))
        store.setVolume(35)
        try await until("the level") { Fake.actions().last == "-s =kitchen vol 35" && settled(store) }
        store.playSpeaker("play")
        try await until("play") { Fake.actions().last == "-s =kitchen sonos play" && settled(store) }
        try check(!Fake.calls().contains { $0.hasPrefix("-t") }, "a TV got a command")
    }

    /// Which TV is the current one is only changed by the TV picker (rimokon use).
    @MainActor
    static func choosing() async throws {
        let menu = try await opened()
        let remote = try await opened(polls: false)
        Fake.answer(volume: 12, speaker: Fake.kitchen(volume: 20))
        remote.selectDevice("speaker:kitchen")
        try await until("the speaker") { settled(remote) && remote.volume == 20 }
        try check(remote.speakerMode && !menu.speakerMode && menu.volume == 12, "the panel changed with the remote")
        Fake.clear()
        Fake.answer(volume: 14)
        remote.selectDevice("tv:living")
        try check(!remote.speakerMode && !remote.loaded, "the TV's controls are there before it answers")
        try await until("the TV") { settled(remote) && remote.loaded && remote.volume == 14 }
        let asked = Fake.calls().first(where: { $0.contains("status") })
        try check(asked == "-t =living status --json --target", "a remote that went back to a TV isn't tied to it: \(Fake.calls())")
        remote.setPower(true)
        try await until("power") { Fake.actions() == ["-t =living tv on"] && settled(remote) }

        menu.selectDevice("speaker:kitchen")
        menu.selectDevice("tv:living")
        try await until("the panel's TV") { settled(menu) && menu.loaded }
        try check(!Fake.calls().contains { $0.hasPrefix("use ") }, "choosing an output changed the current TV")
        menu.useTV(menu.tvs[0])
        try await until("the TV picker") { Fake.actions().last == "use living" && settled(menu) }
    }

    /// The choice stays, with nothing to control, until the user makes another.
    @MainActor
    static func speakerGone() async throws {
        Fake.answer(volume: 12, speaker: Fake.kitchen(volume: 20))
        let store = try await opened(speaker: "kitchen")
        Fake.fail(2, speakers: [["id": "den", "kind": "heos"]])
        store.refresh()
        try await until("the speaker to be gone") { settled(store) && store.lastError.contains("no longer configured") }
        try nothingToControl(store)
        try check(store.speakers.map(\.id) == ["den"], "the speakers there are aren't offered")
    }

    @MainActor
    static func anotherSpeakersAnswer() async throws {
        Fake.answer(volume: 12, speaker: Fake.speaker("den", volume: 77))
        let store = try await opened(speaker: "kitchen")
        try check(store.lastError.contains("Couldn't verify"), "it says \(store.lastError)")
        try nothingToControl(store)
    }

    @MainActor
    static func nothingToControl(_ store: Store) throws {
        try check(store.speakerMode && store.selectedSpeakerID == "kitchen", "another output was chosen")
        try check(!store.volumeReachable && store.speakerOutput == nil, "the speaker's controls work")
        Fake.clear()
        store.toggleMute()
        store.setVolume(50)
        store.playSpeaker("play")
        try check(!store.volumeChangePending && store.busy.isEmpty && Fake.actions().isEmpty, "a command was sent")
    }

    @MainActor
    static func anotherTVsAnswer() async throws {
        let remote = try await opened(polls: false)
        remote.selectDevice("speaker:kitchen")
        try await until("the speaker") { settled(remote) }
        Fake.answer(tv: "bedroom", volume: 14)
        remote.selectDevice("tv:living")
        try await until("the other TV's answer") { settled(remote) && !remote.lastError.isEmpty }
        try check(!remote.loaded && remote.volume != 14, "another TV's answer was taken for the one chosen")
    }

    /// The TV's, or the chosen speaker's, and never another device's.
    @MainActor
    static func comingUp() async throws {
        let store = try await opened()
        try check(store.comingUp == nil, "something is coming up without a schedule")
        Fake.answer(volume: 12, schedule: ["id": "1", "at": "2026-12-25T23:00:00Z", "command": "off"])
        store.refresh()
        try await until("the TV's schedule") { store.comingUp?.what == "turn off" }
        var kitchen = Fake.kitchen(volume: 20)
        kitchen["schedule"] = ["id": "2", "at": "2026-12-25T08:00:00Z", "command": "vol", "level": 20] as [String: Any]
        Fake.answer(volume: 12, speaker: kitchen, schedule: ["id": "1", "at": "2026-12-25T23:00:00Z", "command": "off"])
        store.selectDevice("speaker:kitchen")
        try check(store.comingUp == nil, "the TV's schedule is still shown for the speaker")
        try await until("the speaker's schedule") { settled(store) && store.comingUp?.what == "volume 20" }
        Fake.answer(volume: 12)
        store.refresh()
        try await until("another device's answer") { settled(store) && !store.lastError.isEmpty }
        try check(store.comingUp == nil, "a schedule is shown for a speaker that didn't answer")
    }

    // MARK: the panel and the window

    @MainActor
    static func panel() async throws {
        let store = try await opened()
        let shown = Shown(PanelView().environmentObject(store).environmentObject(Caster(store: store)))
        defer { shown.close() }
        try await until("the TV's power switch and volume") {
            shown.all(NSSwitch.self).first?.state == .on && shown.level() == 12
        }
        Fake.answer(volume: 12, speaker: Fake.kitchen(volume: 20))
        store.selectDevice("speaker:kitchen")
        try await until("the speaker's volume, and no power switch") {
            shown.all(NSSwitch.self).isEmpty && shown.level() == 20
        }
    }

    @MainActor
    static func remoteForASpeaker() async throws {
        let menu = try await opened()
        Fake.answer(volume: 12, speaker: Fake.kitchen(volume: 20))
        let shown = Shown(RemoteWindow(initialSpeakerID: "kitchen", menuStore: menu))
        defer { shown.close() }
        try await until("the speaker's volume") { shown.level() == 20 }
        try check(!Fake.calls().contains { $0.contains("tv pipe") }, "a remote for a speaker opened the TV's pipe")
        try check(!menu.speakerMode, "the panel changed with the remote")
    }

    @MainActor
    static func remoteForATV() async throws {
        let menu = try await opened()
        let shown = Shown(RemoteWindow(initialSpeakerID: nil, menuStore: menu))
        defer { shown.close() }
        try await until("the TV's pipe") { Fake.pipe() != nil }
        try check(Fake.calls().contains { $0.hasPrefix("-t =living tv pipe --target") }, "the pipe isn't tied to its TV: \(Fake.calls())")
        // The pipe says 32 and muted; rimokon status still says 12
        try await until("the panel to follow the pipe") { menu.volume == 32 && menu.muted }
        let pid = Fake.pipe()!
        shown.close()
        try await until("the pipe to end with the window") { kill(pid, 0) != 0 }
    }

    /// The other TVs are offered, and all that the move said is shown.
    @MainActor
    static func move() async throws {
        Fake.answer(volume: 12)
        let alone = try await opened()
        try check(alone.moveTargets.isEmpty, "a move is offered with one TV")
        Fake.answer(volume: 12, others: ["den", "guest_room"])
        let store = try await opened()
        try check(store.moveTargets.map(\.id) == ["den", "guest_room"], "it offers \(store.moveTargets.map(\.id))")
        Fake.move(0, "Moving playback from living to den…\nNetflix is open on den. living is paused.\n")
        store.moveTo(store.tvs[0])
        store.moveTo(store.moveTargets[0])
        try check(store.moving && store.moveSaid == "Moving to Den… Living goes on until it plays there.", "it says \(store.moveSaid)")
        store.moveTo(store.moveTargets[1]) // one at a time
        try await until("the move") { !store.moving }
        try check(Fake.actions() == ["-t =living move =den"], "it ran \(Fake.actions())")
        try check(store.moveSaid == "Netflix is open on den. living is paused." && !store.moveFailed, "it says \(store.moveSaid)")
        Fake.move(1, "")
        store.moveTo(store.moveTargets[1])
        try await until("the refusal") { !store.moving }
        try check(store.moveFailed && store.moveSaid == "exited with 1", "it says \(store.moveSaid)")
    }

    // MARK: helpers

    @MainActor
    static func opened(speaker: String? = nil, polls: Bool = true) async throws -> Store {
        let store = Store(initialSpeakerID: speaker, pollWhenIdle: polls)
        try await until("the first status") { settled(store) && store.loaded }
        return store
    }

    @MainActor
    static func settled(_ store: Store) -> Bool {
        !store.refreshing && store.busy.isEmpty && !store.tvMuteInFlight && !store.volumeChangePending
    }

    @MainActor
    static func until(_ what: String, _ condition: () -> Bool) async throws {
        let end = Date().addingTimeInterval(10)
        while !condition() {
            if Date() > end { throw failure("still waiting for " + what + "; it ran \(Fake.calls())") }
            try await Task.sleep(nanoseconds: 30_000_000)
        }
    }

    static func check(_ condition: Bool, _ message: String) throws {
        if !condition { throw failure(message) }
    }

    static func failure(_ message: String) -> NSError {
        NSError(domain: "AppTests", code: 1, userInfo: [NSLocalizedDescriptionKey: message])
    }

    static func say(_ line: String) {
        FileHandle.standardOutput.write(Data((line + "\n").utf8))
    }
}

/// A view on screen, as a window has it.
@MainActor
final class Shown {
    private final class Switch: ObservableObject { @Published var on = true }

    private struct Frame: View {
        @ObservedObject var open: Switch
        let content: AnyView
        var body: some View {
            if open.on { content }
        }
    }

    private let window: NSWindow
    private let open = Switch()

    init<Content: View>(_ content: Content) {
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 400, height: 720), styleMask: [.titled],
                          backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.contentView = NSHostingView(rootView: Frame(open: open, content: AnyView(content)))
        window.orderFrontRegardless()
    }

    func close() {
        open.on = false
        window.orderOut(nil)
    }

    /// The controls of one kind. SwiftUI's sliders and switches are AppKit's on a Mac.
    func all<Control: NSView>(_ kind: Control.Type) -> [Control] {
        var found: [Control] = []
        var left = window.contentView.map { [$0] } ?? []
        while let view = left.popLast() {
            if let control = view as? Control { found.append(control) }
            left += view.subviews
        }
        return found
    }

    /// Where the volume slider is, 0 to 100, when there's just one.
    func level() -> Double? {
        let sliders = all(NSSlider.self)
        guard sliders.count == 1, let slider = sliders.first, slider.maxValue > slider.minValue else { return nil }
        return ((slider.doubleValue - slider.minValue) / (slider.maxValue - slider.minValue) * 100).rounded()
    }
}

/// The stand-in rimokon (in mac_app_darwin_test.go): files in the test's home hold its answers and
/// the commands it got.
enum Fake {
    static let home = ProcessInfo.processInfo.environment["HOME"] ?? "/nonexistent"

    static func reset() {
        clear()
        try? FileManager.default.removeItem(atPath: home + "/pipe.pid")
        answer(volume: 12)
    }

    static func clear() { write("calls", "") }

    static func calls() -> [String] { read("calls").split(separator: "\n").map(String.init) }

    /// The commands that do something, without the questions.
    static func actions() -> [String] { calls().filter { !$0.contains(" --json") && !$0.contains("tv pipe") } }

    /// The running pipe's process.
    static func pipe() -> pid_t? { pid_t(read("pipe.pid").trimmingCharacters(in: .whitespacesAndNewlines)) }

    static func speaker(_ id: String, volume: Int, muted: Bool = false) -> [String: Any] {
        ["id": id, "kind": "sonos", "host": "speaker", "reachable": true, "volume": volume, "muted": muted,
         "playback": "PLAYING", "can_play_pause": true]
    }

    static func kitchen(volume: Int, muted: Bool = false) -> [String: Any] { speaker("kitchen", volume: volume, muted: muted) }

    /// What rimokon status says from now on. The living room's TV is the current one, and the speaker,
    /// if any, isn't linked to it.
    static func answer(tv: String = "living", kind: String = "lg", volume: Int, muted: Bool = false,
                       speaker: [String: Any] = [:], schedule: [String: Any] = [:], others: [String] = []) {
        var set: [String: Any] = ["id": tv, "backend": kind, "reachable": true, "on": true, "power": "Active",
                                  "volume": volume, "muted": muted]
        if kind == "lg" {
            set["endpoint"] = "receiver-a:3001"
            set["wake_target"] = ""
        }
        if !schedule.isEmpty { set["schedule"] = schedule }
        let tvs: [[String: Any]] = [["id": "living", "kind": kind, "host": "tv", "current": true]]
            + others.map { id -> [String: Any] in ["id": id, "kind": kind, "host": id, "current": false] }
        let speakers: [[String: Any]] = [["id": "kitchen", "kind": "sonos"]]
        let status: [String: Any] = ["setup": ["configured": true] as [String: Any], "tv": set, "speaker": speaker,
                                     "tvs": tvs, "speakers": speakers, "scenes": [String]()]
        write("status.json", status)
        write("status-code", "0")
    }

    /// How the next moves go: the exit code, and what's said.
    static func move(_ code: Int, _ says: String) {
        write("move-says", says)
        write("move-code", String(code))
    }

    /// rimokon status fails from now on, as for a speaker that was removed.
    static func fail(_ code: Int, speakers: [[String: Any]]) {
        write("speakers.json", speakers)
        let tvs: [[String: Any]] = [["id": "living", "kind": "lg", "host": "tv", "current": true]]
        write("tvs.json", tvs)
        write("status-code", String(code))
    }

    private static func read(_ name: String) -> String {
        (try? String(contentsOfFile: home + "/" + name, encoding: .utf8)) ?? ""
    }

    private static func write(_ name: String, _ value: Any) {
        let data = (value as? String).map { Data($0.utf8) } ?? (try? JSONSerialization.data(withJSONObject: value))
        do {
            guard let data else { throw CocoaError(.coderInvalidValue) }
            try data.write(to: URL(fileURLWithPath: home + "/" + name), options: .atomic)
        } catch {
            fatalError("can't write \(name): \(error)")
        }
    }
}
