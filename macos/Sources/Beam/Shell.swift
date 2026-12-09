import Foundation

/// Runs Beam's commands. A menu-bar app starts with launchd's bare PATH, so the
/// places Homebrew and install.sh put things are searched first.
enum Shell {
    static let path: String = {
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        let first = ["\(home)/.local/bin", "/opt/homebrew/bin", "/usr/local/bin"]
        let rest = (ProcessInfo.processInfo.environment["PATH"] ?? "/usr/bin:/bin:/usr/sbin:/sbin")
            .split(separator: ":").map(String.init)
        var seen = Set<String>()
        return (first + rest).filter { seen.insert($0).inserted }.joined(separator: ":")
    }()

    static var environment: [String: String] {
        var env = ProcessInfo.processInfo.environment
        env["PATH"] = path
        return env
    }

    /// The full path of a command on our PATH, or nil.
    static func which(_ name: String) -> String? {
        for dir in path.split(separator: ":") {
            let candidate = "\(dir)/\(name)"
            if FileManager.default.isExecutableFile(atPath: candidate) { return candidate }
        }
        return nil
    }

    struct Result {
        let status: Int32
        let out: String
        let err: String
        var ok: Bool { status == 0 }
        /// The last line of stderr, for showing why it failed.
        var reason: String {
            err.split(separator: "\n").last.map(String.init) ?? "exited with \(status)"
        }
    }

    /// Runs `tool args...` off the main thread and returns what it printed. After
    /// `timeout` seconds it gives up: the command and everything it started are
    /// killed, and the result is status 124 (as timeout(1) has it).
    static func run(_ tool: String, _ args: [String], timeout: TimeInterval = 60) async -> Result {
        await withCheckedContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                let process = Process()
                process.executableURL = URL(fileURLWithPath: "/usr/bin/env")
                process.arguments = [tool] + args
                process.environment = environment
                let out = Pipe(), err = Pipe()
                process.standardOutput = out
                process.standardError = err
                process.standardInput = FileHandle.nullDevice

                // Done when it has exited and both pipes are at their end, or
                // when the timeout fires, whichever is first.
                let resumed = Once()
                func finish(_ result: Result) {
                    if resumed.claim() { continuation.resume(returning: result) }
                }
                let outBytes = Bytes(), errBytes = Bytes()
                let done = DispatchGroup()
                done.enter(); done.enter(); done.enter()
                out.stream({ outBytes.append($0) }, eof: { done.leave() })
                err.stream({ errBytes.append($0) }, eof: { done.leave() })
                process.terminationHandler = { _ in done.leave() }
                do {
                    try process.run()
                } catch {
                    out.fileHandleForReading.readabilityHandler = nil
                    err.fileHandleForReading.readabilityHandler = nil
                    finish(Result(status: 127, out: "", err: "\(tool): \(error.localizedDescription)"))
                    return
                }

                // Not just the process we started: `beam` is a bash script, and
                // what it runs (lgtv, via uv and python) holds our pipes open, so
                // they would never reach their end.
                let pid = process.processIdentifier
                let killer = DispatchWorkItem {
                    ProcessTree.terminate(pid)
                    let note = "\(([tool] + args.prefix(1)).joined(separator: " ")): timed out after \(Int(timeout))s"
                    let soFar = errBytes.string
                    finish(Result(status: 124, out: outBytes.string,
                                  err: soFar.isEmpty || soFar.hasSuffix("\n") ? soFar + note : soFar + "\n" + note))
                }
                DispatchQueue.global().asyncAfter(deadline: .now() + timeout, execute: killer)
                done.notify(queue: .global()) {
                    killer.cancel()
                    finish(Result(status: process.terminationStatus, out: outBytes.string, err: errBytes.string))
                }
            }
        }
    }

    /// Starts a command and forgets it. No timeout: some run until the user ends
    /// them (`beam tv peek` keeps its window open), and run's would kill them.
    static func fire(_ tool: String, _ args: [String]) {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/env")
        process.arguments = [tool] + args
        process.environment = environment
        process.standardInput = FileHandle.nullDevice
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        // The handler holds the process until it exits, then lets it go.
        process.terminationHandler = { _ in process.terminationHandler = nil }
        do {
            try process.run()
        } catch {
            process.terminationHandler = nil
        }
    }

    /// Opens Terminal running a command (for `beam setup`, which asks questions).
    static func inTerminal(_ command: String) {
        let escaped = command.replacingOccurrences(of: "\\", with: "\\\\").replacingOccurrences(of: "\"", with: "\\\"")
        let script = "tell application \"Terminal\"\nactivate\ndo script \"\(escaped)\"\nend tell"
        fire("osascript", ["-e", script])
    }
}

/// Bytes from a pipe, appended on one queue and read on another.
private final class Bytes: @unchecked Sendable {
    private let lock = NSLock()
    private var data = Data()

    func append(_ chunk: Data) {
        lock.lock(); defer { lock.unlock() }
        data.append(chunk)
    }

    var string: String {
        lock.lock(); defer { lock.unlock() }
        return String(decoding: data, as: UTF8.self)
    }
}

/// True the first time `claim()` is called, from any thread; false after that.
private final class Once: @unchecked Sendable {
    private let lock = NSLock()
    private var claimed = false

    func claim() -> Bool {
        lock.lock(); defer { lock.unlock() }
        if claimed { return false }
        claimed = true
        return true
    }
}

private extension Pipe {
    /// Hands over each chunk of output as it comes, then calls `eof` once, at the
    /// end (when every process holding the write end has closed it).
    func stream(_ chunk: @escaping (Data) -> Void, eof: @escaping () -> Void) {
        let ended = Once()
        fileHandleForReading.readabilityHandler = { handle in
            let data = handle.availableData
            if !data.isEmpty { chunk(data); return }
            handle.readabilityHandler = nil
            if ended.claim() { eof() }
        }
    }
}

/// Kills a process and everything it started.
enum ProcessTree {
    /// SIGTERM to `pid`, its process group if it leads one, and all its
    /// descendants; SIGKILL to whatever is left after `grace` seconds. The
    /// descendants are listed first, since once their parent dies they move to
    /// launchd and can't be found from it any more.
    static func terminate(_ pid: pid_t, grace: TimeInterval = 2) {
        guard pid > 0 else { return }
        let pids = [pid] + descendants(of: pid)
        let leader = getpgid(pid) == pid && pid != getpgrp()
        func send(_ sig: Int32, to pids: [pid_t]) {
            if leader { kill(-pid, sig) }
            for p in pids { kill(p, sig) }
        }
        send(SIGTERM, to: pids)
        DispatchQueue.global().asyncAfter(deadline: .now() + grace) {
            let alive = pids.filter { kill($0, 0) == 0 }
            send(SIGKILL, to: alive + alive.flatMap { ProcessTree.descendants(of: $0) })
        }
    }

    /// Every process below `pid`: children, their children, and so on.
    static func descendants(of pid: pid_t) -> [pid_t] {
        var children: [pid_t: [pid_t]] = [:]
        for (child, parent) in parents() { children[parent, default: []].append(child) }
        var found: [pid_t] = []
        var queue = children[pid] ?? []
        while let next = queue.popLast() {
            guard !found.contains(next) else { continue }
            found.append(next)
            queue += children[next] ?? []
        }
        return found
    }

    /// Each running process's parent, from the kernel's process table.
    private static func parents() -> [pid_t: pid_t] {
        var mib: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_ALL]
        var size = 0
        guard sysctl(&mib, u_int(mib.count), nil, &size, nil, 0) == 0, size > 0 else { return [:] }
        let stride = MemoryLayout<kinfo_proc>.stride
        // Room for a few more, in case some start between the two calls
        var procs = [kinfo_proc](repeating: kinfo_proc(), count: size / stride + 32)
        size = procs.count * stride
        guard sysctl(&mib, u_int(mib.count), &procs, &size, nil, 0) == 0 else { return [:] }
        var map: [pid_t: pid_t] = [:]
        for p in procs.prefix(size / stride) { map[p.kp_proc.p_pid] = p.kp_eproc.e_ppid }
        return map
    }
}

/// A long-running command whose stdout arrives a line at a time (`beam tv pipe`,
/// `cast watch`, `cast thumbs`), optionally with a stdin to write to. Once it is
/// stopped or restarted, the old run's lines and onExit are dropped: the owner
/// already knows it ended.
final class LineProcess {
    private var process: Process?
    /// Which run is current; stop() moves it on, so callbacks from an old run see a mismatch.
    private var run = 0
    private var input: FileHandle?
    private var buffer = Data()
    private let onLine: (String) -> Void
    private let onExit: (Int32, String) -> Void

    init(onLine: @escaping (String) -> Void, onExit: @escaping (Int32, String) -> Void = { _, _ in }) {
        self.onLine = onLine
        self.onExit = onExit
    }

    var running: Bool { process?.isRunning ?? false }

    func start(_ tool: String, _ args: [String], stdin: Bool = false) {
        stop()
        let run = self.run
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/env")
        process.arguments = [tool] + args
        process.environment = Shell.environment
        let out = Pipe(), err = Pipe()
        process.standardOutput = out
        process.standardError = err
        if stdin {
            let inPipe = Pipe()
            // A write after the command has gone fails (EPIPE) instead of
            // raising SIGPIPE, which would kill the app.
            _ = fcntl(inPipe.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
            process.standardInput = inPipe
            input = inPipe.fileHandleForWriting
        } else {
            process.standardInput = FileHandle.nullDevice
        }
        // onExit comes once it has exited and both pipes are at their end, so
        // the last lines and all of stderr are in by then.
        let errBytes = Bytes()
        let ended = DispatchGroup()
        ended.enter(); ended.enter(); ended.enter()
        out.stream({ [weak self] chunk in
            DispatchQueue.main.async {
                guard let self, self.run == run else { return }
                self.take(chunk)
            }
        }, eof: { ended.leave() })
        err.stream({ errBytes.append($0) }, eof: { ended.leave() })
        process.terminationHandler = { _ in ended.leave() }
        ended.notify(queue: .main) { [weak self] in
            guard let self, self.run == run else { return }
            let lastErr = errBytes.string.split(separator: "\n").last.map(String.init) ?? ""
            self.onExit(process.terminationStatus, lastErr)
        }
        do {
            try process.run()
            self.process = process
        } catch {
            out.fileHandleForReading.readabilityHandler = nil
            err.fileHandleForReading.readabilityHandler = nil
            process.terminationHandler = nil
            input = nil
            onExit(127, "\(tool): \(error.localizedDescription)")
        }
    }

    private func take(_ chunk: Data) {
        buffer.append(chunk)
        while let nl = buffer.firstIndex(of: 0x0A) {
            let line = String(decoding: buffer[buffer.startIndex..<nl], as: UTF8.self)
            buffer.removeSubrange(buffer.startIndex...nl)
            if !line.isEmpty { onLine(line) }
        }
    }

    func write(_ line: String) {
        guard running, let input else { return }
        do {
            try input.write(contentsOf: Data((line + "\n").utf8))
        } catch {
            // It stopped reading: treat it as gone. Unlike stop(), the owner
            // hears about it, from onExit.
            end()
        }
    }

    /// Stops it without telling the owner, which asked for it.
    func stop() {
        run += 1
        end()
        process = nil
        buffer.removeAll()
    }

    private func end() {
        if let process, process.isRunning { ProcessTree.terminate(process.processIdentifier) }
        try? input?.close()
        input = nil
    }

    deinit { stop() }
}

/// JSON helpers: the commands print JSON, and a field may be missing or null.
enum JSON {
    static func object(_ text: String) -> [String: Any]? {
        guard let data = text.data(using: .utf8) else { return nil }
        return (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
    }

    static func array(_ text: String) -> [[String: Any]] {
        guard let data = text.data(using: .utf8) else { return [] }
        return ((try? JSONSerialization.jsonObject(with: data)) as? [[String: Any]]) ?? []
    }
}

extension Dictionary where Key == String, Value == Any {
    func str(_ key: String) -> String { (self[key] as? String) ?? "" }
    func bool(_ key: String) -> Bool { (self[key] as? Bool) ?? false }
    func num(_ key: String) -> Double {
        if let n = self[key] as? NSNumber { return n.doubleValue }
        if let s = self[key] as? String, let n = Double(s.trimmingCharacters(in: .whitespaces)) { return n }
        return 0
    }
    func obj(_ key: String) -> [String: Any] { (self[key] as? [String: Any]) ?? [:] }
    func list(_ key: String) -> [[String: Any]] { (self[key] as? [[String: Any]]) ?? [] }
}
