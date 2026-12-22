import Foundation

@main
struct VolumePipeTests {
    @MainActor
    static func main() async {
        // The Go contract supplies an isolated home, a local Beam binary, a
        // paired LG simulator and no discovery. Refuse to run a different CLI.
        let env = ProcessInfo.processInfo.environment
        guard env["BEAM_NO_DISCOVERY"] == "1", let home = env["HOME"],
              Shell.which("beam") == home + "/bin/beam" else {
            print("FAIL isolated Beam executable required")
            exit(1)
        }
        let store = Store(pollWhenIdle: false)
        guard await eventually(10, { store.loaded && store.volume == 12 && !store.muted }) else {
            print("FAIL initial simulator volume")
            exit(1)
        }
        let session = RemoteSession()
        session.store = store
        session.start()
        let ok = await eventually(10) { session.connected }
        if !ok {
            session.stop()
            print("FAIL pipe did not connect")
            exit(1)
        }
        // Wait for the test's simulator mutation, with status polling disabled.
        print("READY")
        fflush(stdout)
        let changed = await eventually(3) { store.volume == 32 && store.muted }
        session.stop()
        print(changed ? "PASS volume and mute from pipe" : "FAIL volume and mute from pipe (\(store.volume), \(store.muted))")
        exit(changed ? 0 : 1)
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
