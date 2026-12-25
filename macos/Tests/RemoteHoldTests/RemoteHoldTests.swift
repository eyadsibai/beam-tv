import Foundation

/// The Go contract advances the test only when the simulated TV has actually
/// received each key. Never run the user's copy of Rimokon or use their home.
@main
struct RemoteHoldTests {
    @MainActor
    static func main() async {
        let env = ProcessInfo.processInfo.environment
        guard env["BEAM_NO_DISCOVERY"] == "1", let home = env["HOME"],
              Shell.which("beam") == home + "/bin/rimokon" else { fatalError("isolated Rimokon required") }
        let remote = RemoteSession()
        defer { remote.stop() }
        func received(_ key: String) -> Bool { FileManager.default.fileExists(atPath: home + "/" + key) }
        remote.start()
        await until("pipe ready") { remote.connected }
        let tap = remote.press("ENTER")!
        precondition(remote.lit != "ENTER", "native key-down sent an extra tap")
        remote.release(tap)
        await until("one tap") { received("tap") }
        let abandoned = remote.press("LEFT")!
        remote.cancelHold()
        remote.release(abandoned)
        let homeKey = remote.press("HOME")!
        await until("native hold") { received("home") }
        remote.cancelHold()
        remote.release(homeKey)
        await until("one release") { received("released") }
        let old = remote.press("UP")!
        await until("second hold") { received("up") }
        remote.stop()
        await until("release at close") { received("closed") }
        remote.start()
        await until("new pipe") { remote.connected }
        let fresh = remote.press("ENTER")!
        remote.release(old)
        await until("new hold survives stale key-up") { received("fresh") }
        remote.release(fresh)
        await until("new release") { received("end") }
    }

    @MainActor
    static func until(_ name: String, _ condition: () -> Bool) async {
        let deadline = Date().addingTimeInterval(8)
        while !condition() {
            if Date() >= deadline { fatalError("Timed out waiting for \(name)") }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
    }
}
