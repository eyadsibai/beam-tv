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
    static func which(_ name: String, searchPath: String = Shell.path) -> String? {
        if name == "beam", let preferred = which("rimokon", searchPath: searchPath) { return preferred }
        for dir in searchPath.split(separator: ":") {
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

    /// A pipe for a command's stdin. A write after the command has gone fails
    /// (EPIPE) instead of raising SIGPIPE, which would kill the app.
    static func inputPipe() -> Pipe {
        let pipe = Pipe()
        _ = fcntl(pipe.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
        return pipe
    }

    /// Writes `text` to a command's stdin, off the calling thread, and then closes it.
    static func feed(_ pipe: Pipe, _ text: String) {
        let handle = pipe.fileHandleForWriting
        DispatchQueue.global(qos: .userInitiated).async {
            try? handle.write(contentsOf: Data(text.utf8))
            try? handle.close()
        }
    }

    /// Runs `tool args...` off the main thread and returns what it printed. After
    /// `timeout` seconds it gives up: the command and everything it started are
    /// killed, and the result is status 124 (as timeout(1) has it).
    ///
    /// `input` goes to its stdin: a link, a path or a search goes there (with
    /// `--stdin`), never in `args`, which any program on the Mac can read (ps).
    static func run(_ tool: String, _ args: [String], timeout: TimeInterval = 60, input: String? = nil) async -> Result {
        await withCheckedContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                let out = Pipe(), err = Pipe()
                let inPipe = input == nil ? nil : Shell.inputPipe()
                let child: Child
                do {
                    child = try Child.spawn(tool, args, stdin: inPipe, stdout: out, stderr: err)
                } catch {
                    continuation.resume(returning: Shell.logged(tool, args, Result(status: 127, out: "", err: "\(tool): \(error.localizedDescription)")))
                    return
                }
                if let inPipe, let input { Shell.feed(inPipe, input) }

                // Done when it has exited and both pipes are at their end, or
                // when the timeout fires: whichever claims the result first.
                let decided = Once()
                let outBytes = Bytes(), errBytes = Bytes()
                let done = DispatchGroup()
                done.enter(); done.enter(); done.enter()
                out.stream({ outBytes.append($0) }, eof: { done.leave() })
                err.stream({ errBytes.append($0) }, eof: { done.leave() })
                child.wait { _ in done.leave() }

                // A child of the command we started may hold our pipes open, so
                // they would never reach their end.
                let killer = DispatchWorkItem {
                    // Claim before signalling: a command that exits 0 on SIGTERM
                    // would otherwise close its pipes and pass for a success.
                    guard decided.claim() else { return }
                    child.terminate()
                    let note = "\(([tool] + args.prefix(1)).joined(separator: " ")): timed out after \(Int(timeout))s"
                    let soFar = errBytes.string
                    continuation.resume(returning: Shell.logged(tool, args, Result(
                        status: 124, out: outBytes.string,
                        err: soFar.isEmpty || soFar.hasSuffix("\n") ? soFar + note : soFar + "\n" + note)))
                }
                DispatchQueue.global().asyncAfter(deadline: .now() + timeout, execute: killer)
                done.notify(queue: .global()) {
                    killer.cancel()
                    // The pipes are ours until both have ended.
                    withExtendedLifetime((out, err)) {}
                    guard decided.claim() else { return }
                    continuation.resume(returning: Shell.logged(
                        tool, args, Result(status: child.status ?? 0, out: outBytes.string, err: errBytes.string)))
                }
            }
        }
    }

    /// A failed command in beam's log: its command words only (never a file, a link, a
    /// search, nor what went on its stdin), its exit code and the last line of its stderr.
    static func logged(_ tool: String, _ args: [String], _ r: Result) -> Result {
        if !r.ok { BeamLog.write("mac", "WARN", safe: "\(BeamLog.words(tool, args)): exit \(r.status)", r.reason) }
        return r
    }

    /// Starts a command and forgets it. After `timeout` seconds, if it is still
    /// running, it and what it started are killed, so a stalled one-shot command
    /// (`cast play` waiting on a stuck daemon) doesn't linger. Pass nil for one
    /// that runs until the user ends it (`beam tv peek` keeps its window open).
    /// `input` goes to its stdin, as for run.
    static func fire(_ tool: String, _ args: [String], timeout: TimeInterval? = 300, input: String? = nil) {
        let inPipe = input == nil ? nil : inputPipe()
        guard let child = try? Child.spawn(tool, args, stdin: inPipe, stdout: nil, stderr: nil) else { return }
        if let inPipe, let input { feed(inPipe, input) }
        // The waiting thread holds it until it exits, and reaps it.
        child.wait { _ in }
        if let timeout {
            DispatchQueue.global().asyncAfter(deadline: .now() + timeout) {
                if !child.exited { child.terminate() }
            }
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
    // What the TV can do ("can_cast"). An older rimokon that does not say so can.
    func can(_ what: String) -> Bool { (self["can_" + what] as? Bool) ?? true }
    func num(_ key: String) -> Double {
        if let n = self[key] as? NSNumber { return n.doubleValue }
        if let s = self[key] as? String, let n = Double(s.trimmingCharacters(in: .whitespaces)) { return n }
        return 0
    }
    func obj(_ key: String) -> [String: Any] { (self[key] as? [String: Any]) ?? [:] }
    func list(_ key: String) -> [[String: Any]] { (self[key] as? [[String: Any]]) ?? [] }
}

/// What a box holds when a link is pasted into it, by the same tests as Beam's other copies
/// (core/internal/shared/youtube): a YouTube video plays in the TV's YouTube app, any other link
/// is cast, and a YouTube link with no video in it (a playlist, a channel) is said to be one.
enum PastedLink: Equatable {
    case notLink, web, youtube, youtubeNoVideo

    // core/internal/shared/youtube's rules: macos/test-shell.sh checks this copy on
    // the shared links (tests/link_cases.json).
    // The key is matched in any case, as the host is; the id keeps its case
    private static let ytKey = #"(?:[?&][vV]=|[yY][oO][uU][tT][uU]\.[bB][eE]/|/[sS][hH][oO][rR][tT][sS]/|/[eE][mM][bB][eE][dD]/|/[lL][iI][vV][eE]/)"#
    private static let ytHost = #"^\s*https?://([a-z0-9-]+\.)*(youtube\.com|youtu\.be|youtube-nocookie\.com)(:[0-9]+)?([/?#]|\s*$)"#
    private static let cutRe = try! NSRegularExpression(pattern: ytKey + "([A-Za-z0-9_-]+)")
    private static let idRe = try! NSRegularExpression(pattern: ytKey + #"([A-Za-z0-9_-]{11})(?![A-Za-z0-9_-])"#)

    static func kind(_ text: String) -> PastedLink {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard has(t, #"^https?://\S+$"#) else { return .notLink }
        guard has(t, ytHost) else { return .web }
        return videoID(t) != nil ? .youtube : .youtubeNoVideo
    }

    private static func has(_ t: String, _ pattern: String, caseless: Bool = true) -> Bool {
        t.range(of: pattern, options: caseless ? [.regularExpression, .caseInsensitive] : .regularExpression) != nil
    }

    /// The video id in a YouTube link, or nil. Ids are ASCII; /embed/videoseries is a playlist.
    static func videoID(_ t: String) -> String? {
        let ns = t as NSString
        for m in idRe.matches(in: t, range: NSRange(location: 0, length: ns.length)) {
            let id = ns.substring(with: m.range(at: 1))
            if id != "videoseries" { return id }
        }
        return nil
    }

    /// Why a YouTube link has no video: playlist, channel, cut (its id is cut short or garbled),
    /// page (YouTube's home, a feed or another page) or other (not a YouTube link)
    static func noVideoReason(_ t: String) -> String {
        if !has(t, ytHost) { return "other" }
        if has(t, #"[?&]list="#, caseless: false) { return "playlist" }
        if has(t, #"youtube\.com/(@|channel/|c/|user/)"#) { return "channel" }
        let ns = t as NSString
        for m in cutRe.matches(in: t, range: NSRange(location: 0, length: ns.length))
        where ns.substring(with: m.range(at: 1)) != "videoseries" {
            return "cut"
        }
        return "page"
    }

    /// Why a link has no video to play, as youtube.NoVideo says it, never quoting it
    static func noVideo(_ t: String) -> String {
        switch noVideoReason(t) {
        case "playlist": return "That YouTube link is a playlist with no video picked: open a video in it and copy that link"
        case "channel": return "That YouTube link is a channel, not a video: open one of its videos and copy that link"
        case "cut": return "That YouTube link's video id is cut short or garbled: copy the whole link again"
        case "page": return "That YouTube link isn't a video: open the video and copy its link"
        default: return "Can't find a YouTube video id in the link"
        }
    }

    /// Whether a TV of this kind (beam status's backend) has a YouTube app to open a video in
    static func hasYouTubeApp(_ kind: String) -> Bool { kind != "dlna" && kind != "cec" }
}
