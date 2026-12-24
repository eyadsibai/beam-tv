import Foundation

@main
struct VolumePipeTests {
    @MainActor
    static func main() async {
        do {
            try await scenario()
            print("PASS volume and mute from pipe")
        } catch {
            print("FAIL \(error.localizedDescription)")
            exit(1)
        }
    }

    @MainActor
    static func scenario() async throws {
        // The Go contract supplies an isolated home, a local rimokon binary, a
        // paired LG simulator and no discovery. Refuse to run a different CLI.
        let env = ProcessInfo.processInfo.environment
        guard env["BEAM_NO_DISCOVERY"] == "1", let home = env["HOME"],
              Shell.which("beam") == home + "/bin/rimokon" else {
            throw failure("isolated rimokon executable required")
        }
        try check(TVPipeVolume(["volume": 32, "muted": true]) != nil, "valid pipe volume line")
        let malformed: [[String: Any]] = [
            ["volume": true, "muted": false], ["volume": 32, "muted": 1],
            ["volume": 101, "muted": false], ["volume": -1, "muted": true],
            ["volume": 1.5, "muted": false], ["volume": 32],
        ]
        for bad in malformed {
            try check(TVPipeVolume(bad) == nil, "malformed pipe volume line accepted")
        }
        let remote = Store(pollWhenIdle: false)
        let menu = Store(pollWhenIdle: false)
        try check(await eventually(10) {
            remote.loaded && menu.loaded && remote.volume == 12 && menu.volume == 12 && !remote.muted && !menu.muted
        }, "initial simulator volume")
        let session = RemoteSession()
        session.store = remote
        session.menuStore = menu
        session.start()
        defer { session.stop() }
        try check(await eventually(10) { session.connected }, "pipe did not connect")

        // Polling stays disabled. Every subsequent change is the real simulator
        // notification, driven by Go after the matching marker.
        marker("READY")
        try check(await eventually(3) { remote.volume == 32 && remote.muted && menu.volume == 32 && menu.muted },
                  "volume and mute from pipe (remote \(remote.volume), \(remote.muted); menu \(menu.volume), \(menu.muted))")

        // Hold a real status result from before the next pipe event. Applying
        // its stale volume would make the visible level jump backwards.
        marker("STALE_POLL")
        try check(await eventually(5) { FileManager.default.fileExists(atPath: home + "/poll-ready") }, "status fixture ready")
        remote.refresh()
        try check(await eventually(5) { remote.volume == 33 && menu.volume == 33 }, "pipe while status result is held")
        marker("POLL_SAW_PIPE")
        try check(await eventually(5) { !remote.refreshing }, "old poll returned")
        try check(remote.volume == 33 && remote.muted, "old status overwrote newer pipe event")

        // The remote may still be looking at one TV while the menu is on another.
        menu.tvID = "other"
        menu.volume = 88
        menu.muted = false
        marker("DIFFERENT_TARGET")
        try check(await eventually(3) { remote.volume == 34 }, "second TV volume notification")
        try check(menu.volume == 88 && !menu.muted, "volume event changed another TV's menu")

        // The same TV can have a linked speaker. Pin a model snapshot of that
        // output and use the TV remote as the witness that a new event arrived.
        menu.tvID = remote.tvID
        menu.hasSonos = true
        menu.volume = 55
        menu.muted = false
        marker("LINKED_SPEAKER")
        try check(await eventually(3) { remote.volume == 35 }, "third TV volume notification")
        try check(menu.volume == 55 && !menu.muted, "TV volume event overwrote linked speaker")

        menu.hasSonos = false
        marker("RESTORED")
        try check(await eventually(3) { remote.volume == 36 && menu.volume == 36 && remote.muted && menu.muted },
                  "restored TV output gets events")

        // The simulator deliberately delays taking the mute request. A volume
        // event carries the TV's old mute bit while the command is in flight.
        remote.toggleMute()
        marker("UNMUTE_PENDING")
        try check(await eventually(3) { remote.volume == 37 && menu.volume == 37 }, "volume event during unmute")
        try check(!remote.muted && menu.muted, "old TV mute bit undid remote's pending unmute")
        marker("UNMUTE_HELD")
        try check(await eventually(6) { !menu.muted && !remote.tvMuteInFlight }, "TV took the unmute")

        menu.toggleMute()
        marker("MUTE_PENDING")
        try check(await eventually(3) { remote.volume == 38 && menu.volume == 38 }, "volume event during mute")
        try check(menu.muted && !remote.muted, "old TV mute bit undid menu's pending mute")
        marker("MUTE_HELD")
        try check(await eventually(6) { remote.muted && !menu.tvMuteInFlight }, "TV took the mute")

        // The volume slider's debounced write must retain its chosen value
        // while an earlier TV notification arrives, even before the write starts.
        guard let target = remote.tvAudioTarget, let earlier = TVPipeVolume(["volume": 38, "muted": true]) else {
            throw failure("missing TV target or valid event")
        }
        remote.setVolume(49)
        remote.applyTVVolume(earlier, from: target)
        try check(remote.volume == 49, "pipe event overwrote pending slider level")
        remote.tvID = "other"
        guard let different = remote.tvAudioTarget, let otherLevel = TVPipeVolume(["volume": 29, "muted": false]) else {
            throw failure("missing different TV target or valid event")
        }
        remote.applyTVVolume(otherLevel, from: different)
        try check(remote.volume == 29, "pending slider on one TV hid another TV's volume")
        remote.tvID = target.id
        remote.volume = 49
        remote.muted = true
        try check(await eventually(6) {
            menu.volume == 49 && !remote.volumeChangePending && !remote.refreshing && !menu.refreshing
        }, "TV took the slider level and status settled")

        session.stop()
        marker("STOPPED")
        try check(await eventually(5) { FileManager.default.fileExists(atPath: home + "/stopped-event") }, "stopped pipe fixture")
        try check(remote.volume == 49 && menu.volume == 49, "stopped pipe still changed a store")
        session.start()
        try check(await eventually(10) { session.connected }, "replacement pipe did not connect")
        marker("RECONNECTED")
        try check(await eventually(3) { remote.volume == 51 && menu.volume == 51 && remote.muted && menu.muted }, "replacement pipe missed new volume")

        // A status snapshot can confirm a different effective endpoint without
        // changing the saved record. The actual A pipe must not update B.
        marker("ALTERNATE_MENU")
        try check(await eventually(5) { exists(home, "alternate-menu-ready") }, "alternate menu fixture")
        menu.refresh()
        try check(await eventually(5) { !menu.refreshing && menu.tvAudioTarget?.endpoint == "receiver-b:3001" }, "alternate endpoint sampled")
        try check(menu.tvID == remote.tvID && menu.tvs == remote.tvs, "effective endpoint changed the inventory")
        marker("ALTERNATE_MENU_SAMPLED")
        try check(await eventually(3) { remote.volume == 52 }, "actual A event")
        try check(menu.volume == 88 && !menu.muted, "A overwrote B's audio")
        marker("ALTERNATE_MENU_REJECTED")
        menu.refresh()
        try check(await eventually(5) { !menu.refreshing && menu.tvAudioTarget == remote.tvAudioTarget }, "menu restored to A")

        marker("ALTERNATE_REMOTE")
        try check(await eventually(5) { exists(home, "alternate-remote-ready") }, "alternate remote fixture")
        remote.refresh()
        try check(await eventually(5) { !remote.refreshing && remote.tvAudioTarget?.endpoint == "receiver-b:3001" }, "remote sampled B")
        marker("ALTERNATE_REMOTE_SAMPLED")
        try check(await eventually(3) { menu.volume == 53 }, "old A pipe still reports A")
        try check(remote.volume == 88 && !remote.muted, "old A overwrote remote B")
        marker("ALTERNATE_REMOTE_REJECTED")
        // The replacement also resolves to A while the status sample keeps
        // reporting B. It may relay A's audio to the matching menu but cannot
        // control A from the remote that displays B.
        session.tvKeyboard = true
        session.rebindAudio(to: remote.tvAudioTarget)
        try check(session.typingNeedsFreshStart, "rebind forgot an active TV text field")
        try check(await eventually(10) { session.pipeReady && !remote.refreshing && remote.tvAudioTarget?.endpoint == "receiver-b:3001" }, "replacement transport connected while status still says B")
        session.rebindAudio(to: remote.tvAudioTarget)
        try check(!session.connected, "an unverified replacement was ready for controls")
        session.key("HOME")
        session.click()
        session.move(dx: 10, dy: 10, pxPerMs: 1)
        session.resetText()
        session.syncText("ambiguous draft")
        try check(session.typingNeedsFreshStart, "unverified text write did not invalidate typing")
        marker("MISMATCH_WRITES")
        try check(await eventually(5) { exists(home, "match-ready") }, "matching status fixture")
        remote.refresh()
        try check(await eventually(5) { !remote.refreshing && remote.tvAudioTarget == menu.tvAudioTarget }, "actual A confirmed")
        session.rebindAudio(to: remote.tvAudioTarget)
        try check(session.connected, "matching endpoint did not enable controls")
        session.resetText()
        try check(!session.typingNeedsFreshStart, "start fresh did not clear the typing hold")
        guard let arrow = session.press("UP") else { throw failure("LG press refused") }
        try check(session.lit == "UP", "the LG arrow must go out synchronously on key-down")
        marker("MATCHED_KEY")
        try check(await eventually(5) { exists(home, "arrow-received") }, "the TV must receive Up before key-up")
        session.release(arrow)

        // A refused foreground query does not erase the established socket's
        // identity. The pipe still supplies the TV's own audio.
        marker("PARTIAL_STATUS")
        try check(await eventually(5) { exists(home, "partial-ready") }, "partial status fixture")
        remote.refresh()
        try check(await eventually(5) { !remote.refreshing && !remote.reachable && remote.tvAudioTarget == menu.tvAudioTarget }, "partial status lost established endpoint")
        session.rebindAudio(to: remote.tvAudioTarget)
        try check(session.connected, "partial status refused the live verified pipe")
        marker("PARTIAL_SAMPLED")
        try check(await eventually(3) { remote.volume == 54 && menu.volume == 54 && menu.muted }, "partial status missed the live volume")
        marker("REBOUND")

        marker("SELECTION_UNMUTE")
        try check(await eventually(5) { exists(home, "selection-ready") }, "selection command fixture")
        menu.toggleMute()
        try check(await eventually(5) { exists(home, "selection-unmute-waiting") }, "pending old unmute")
        menu.selectDevice("speaker:arc")
        try check(await eventually(5) { menu.speakerMode && !menu.refreshing && menu.volume == 25 && !menu.muted }, "standalone speaker status")
        menu.selectDevice("tv:living")
        try check(await eventually(5) { !menu.speakerMode && !menu.refreshing && menu.volume == 54 && menu.muted }, "returning to TV inherited an old hold")
        try check(!menu.tvMuteInFlight, "old mute token survived speaker selection")
        marker("SELECTION_RESTORED")
        try check(await eventually(6) { !menu.muted && !remote.muted && !menu.refreshing }, "old command reconciled current TV status")

        marker("OLD_MUTE")
        try check(await eventually(5) { exists(home, "old-mute-ready") }, "old failure fixture")
        menu.toggleMute()
        try check(await eventually(5) { exists(home, "old-mute-held") }, "old mute held")
        menu.toggleMute()
        try check(await eventually(6) { !menu.tvMuteInFlight && !menu.refreshing }, "both mute commands settled")
        try check(!menu.muted && menu.actionError.shown().isEmpty, "older mute error overwrote the newer action")

        marker("RECONCILE")
        try check(await eventually(5) { exists(home, "reconcile-ready") }, "reconcile fixture")
        remote.refresh()
        try check(await eventually(5) { exists(home, "reconcile-sampled") }, "earlier status sampled")
        remote.setVolume(62)
        try check(await eventually(6) { menu.volume == 62 && !remote.volumeChangePending && remote.refreshing }, "volume command completed during earlier status")
        marker("RECONCILE_WRITTEN")
        try check(await eventually(6) { exists(home, "reconcile-ran") && !remote.refreshing && remote.volume == 62 }, "completion refresh was dropped")

        marker("LEGACY")
        try check(await eventually(5) { exists(home, "legacy-ready") }, "legacy status fixture")
        let legacy = Store(pollWhenIdle: false)
        try check(await eventually(5) { legacy.loaded && !legacy.refreshing && legacy.tvKind == "lg" && !legacy.pipeTargetSupported && legacy.volume == 62 }, "old CLI status and volume still load")
        let legacyRemote = RemoteSession()
        legacyRemote.store = legacy
        legacyRemote.start()
        try check(!legacyRemote.connected && !legacyRemote.pipeReady && legacyRemote.error.contains("Update Rimokon"), "old CLI enabled an unverified LG pipe")
        legacyRemote.stop()
    }

    static func exists(_ home: String, _ file: String) -> Bool {
        FileManager.default.fileExists(atPath: home + "/" + file)
    }

    static func failure(_ message: String) -> NSError {
        NSError(domain: "VolumePipeTests", code: 1, userInfo: [NSLocalizedDescriptionKey: message])
    }

    static func check(_ condition: Bool, _ message: String) throws {
        if !condition { throw failure(message) }
    }

    static func marker(_ text: String) {
        print(text)
        fflush(stdout)
    }

    @MainActor
    static func eventually(_ seconds: Double, _ condition: () -> Bool) async -> Bool {
        let end = Date().addingTimeInterval(seconds)
        while Date() < end {
            if condition() { return true }
            try? await Task.sleep(nanoseconds: 30_000_000)
        }
        return condition()
    }
}
