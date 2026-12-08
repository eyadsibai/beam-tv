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

    /// Runs `tool args...` off the main thread and returns what it printed.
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
                do {
                    try process.run()
                } catch {
                    continuation.resume(returning: Result(status: 127, out: "", err: "\(tool): \(error.localizedDescription)"))
                    return
                }
                let killer = DispatchWorkItem { if process.isRunning { process.terminate() } }
                DispatchQueue.global().asyncAfter(deadline: .now() + timeout, execute: killer)
                let errBox = DataBox()
                let group = DispatchGroup()
                group.enter()
                DispatchQueue.global().async {
                    errBox.data = err.fileHandleForReading.readDataToEndOfFile()
                    group.leave()
                }
                let outData = out.fileHandleForReading.readDataToEndOfFile()
                group.wait()
                process.waitUntilExit()
                killer.cancel()
                continuation.resume(returning: Result(status: process.terminationStatus,
                                                      out: String(decoding: outData, as: UTF8.self),
                                                      err: String(decoding: errBox.data, as: UTF8.self)))
            }
        }
    }

    /// Starts a command and forgets it.
    static func fire(_ tool: String, _ args: [String]) {
        Task.detached { _ = await run(tool, args, timeout: 300) }
    }

    /// Opens Terminal running a command (for `beam setup`, which asks questions).
    static func inTerminal(_ command: String) {
        let escaped = command.replacingOccurrences(of: "\\", with: "\\\\").replacingOccurrences(of: "\"", with: "\\\"")
        let script = "tell application \"Terminal\"\nactivate\ndo script \"\(escaped)\"\nend tell"
        fire("osascript", ["-e", script])
    }
}

private final class DataBox: @unchecked Sendable {
    var data = Data()
}

/// A long-running command whose stdout arrives a line at a time (`beam tv pipe`,
/// `cast watch`, `cast thumbs`), optionally with a stdin to write to.
final class LineProcess {
    private var process: Process?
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
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/env")
        process.arguments = [tool] + args
        process.environment = Shell.environment
        let out = Pipe(), err = Pipe()
        process.standardOutput = out
        process.standardError = err
        if stdin {
            let inPipe = Pipe()
            process.standardInput = inPipe
            input = inPipe.fileHandleForWriting
        } else {
            process.standardInput = FileHandle.nullDevice
        }
        let errBox = DataBox()
        err.fileHandleForReading.readabilityHandler = { handle in
            let chunk = handle.availableData
            if !chunk.isEmpty { errBox.data.append(chunk) }
        }
        out.fileHandleForReading.readabilityHandler = { [weak self] handle in
            let chunk = handle.availableData
            guard !chunk.isEmpty else { handle.readabilityHandler = nil; return }
            DispatchQueue.main.async { self?.take(chunk) }
        }
        process.terminationHandler = { [weak self] p in
            out.fileHandleForReading.readabilityHandler = nil
            err.fileHandleForReading.readabilityHandler = nil
            let lastErr = String(decoding: errBox.data, as: UTF8.self)
                .split(separator: "\n").last.map(String.init) ?? ""
            DispatchQueue.main.async { self?.onExit(p.terminationStatus, lastErr) }
        }
        do {
            try process.run()
            self.process = process
        } catch {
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
        try? input.write(contentsOf: Data((line + "\n").utf8))
    }

    func stop() {
        if let process, process.isRunning { process.terminate() }
        try? input?.close()
        process = nil
        input = nil
        buffer.removeAll()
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
