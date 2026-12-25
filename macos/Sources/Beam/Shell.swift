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

/// The last nonempty line of a stream, without keeping the rest: a watcher
/// can print the same warning for as long as it runs.
private final class LastLine: @unchecked Sendable {
    private let lock = NSLock()
    /// The last complete nonempty line, and what came after the last newline,
    /// each cut to its last `cap` bytes.
    private var last = Data(), partial = Data()
    private let cap = 4096

    func append(_ chunk: Data) {
        lock.lock(); defer { lock.unlock() }
        partial.append(chunk)
        if let nl = partial.lastIndex(of: 0x0A) {
            if let line = partial[..<nl].split(separator: 0x0A).last { last = Data(line.suffix(cap)) }
            partial = Data(partial[partial.index(after: nl)...])
        }
        if partial.count > cap { partial = Data(partial.suffix(cap)) }
    }

    var line: String {
        lock.lock(); defer { lock.unlock() }
        return String(decoding: partial.isEmpty ? last : partial, as: UTF8.self)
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

/// A command started as the leader of a process group of its own, so that it
/// and everything it starts can be signalled together, even once it has exited
/// and its workers have moved to launchd: they keep its group. It is spawned
/// directly because Foundation's Process doesn't say which group its child joins.
private final class Child: @unchecked Sendable {
    let pid: pid_t
    private let lock = NSLock()
    private var exitStatus: Int32?

    private init(pid: pid_t) { self.pid = pid }

    /// Its exit code, or the signal that killed it (as Process has it); nil while it runs.
    var status: Int32? {
        lock.lock(); defer { lock.unlock() }
        return exitStatus
    }

    var exited: Bool { status != nil }

    /// Runs `tool args...` through env, on our PATH, with the given pipes (or
    /// /dev/null for any that is nil). Our copies of the child's ends are closed after.
    static func spawn(_ tool: String, _ args: [String], stdin: Pipe? = nil, stdout: Pipe?, stderr: Pipe?) throws -> Child {
        var actions: posix_spawn_file_actions_t?
        posix_spawn_file_actions_init(&actions)
        defer { posix_spawn_file_actions_destroy(&actions) }
        if let stdin {
            posix_spawn_file_actions_adddup2(&actions, stdin.fileHandleForReading.fileDescriptor, 0)
        } else {
            posix_spawn_file_actions_addopen(&actions, 0, "/dev/null", O_RDONLY, 0)
        }
        for (pipe, fd) in [(stdout, Int32(1)), (stderr, Int32(2))] {
            if let pipe {
                posix_spawn_file_actions_adddup2(&actions, pipe.fileHandleForWriting.fileDescriptor, fd)
            } else {
                posix_spawn_file_actions_addopen(&actions, fd, "/dev/null", O_WRONLY, 0)
            }
        }

        var attr: posix_spawnattr_t?
        posix_spawnattr_init(&attr)
        defer { posix_spawnattr_destroy(&attr) }
        // A new group led by the child (group 0 means its own pid). Only the
        // three descriptors above stay open in it, so it can't hold another
        // command's pipes open. No signals blocked, the usual ones at default.
        posix_spawnattr_setflags(&attr, Int16(POSIX_SPAWN_SETPGROUP | POSIX_SPAWN_CLOEXEC_DEFAULT
                                               | POSIX_SPAWN_SETSIGMASK | POSIX_SPAWN_SETSIGDEF))
        posix_spawnattr_setpgroup(&attr, 0)
        var none = sigset_t(), defaults = sigset_t()
        sigemptyset(&none)
        sigemptyset(&defaults)
        for sig in [SIGPIPE, SIGINT, SIGTERM, SIGHUP, SIGQUIT, SIGCHLD] { sigaddset(&defaults, sig) }
        posix_spawnattr_setsigmask(&attr, &none)
        posix_spawnattr_setsigdefault(&attr, &defaults)

        let executable = tool == "beam" ? (Shell.which(tool) ?? tool) : tool
        let argv: [UnsafeMutablePointer<CChar>?] = (["/usr/bin/env", executable] + args).map { strdup($0) } + [nil]
        let envp: [UnsafeMutablePointer<CChar>?] = Shell.environment.map { strdup("\($0.key)=\($0.value)") } + [nil]
        defer { for p in argv + envp { free(p) } }

        var pid: pid_t = 0
        let rc = posix_spawn(&pid, "/usr/bin/env", &actions, &attr, argv, envp)
        guard rc == 0 else { throw POSIXError(POSIXErrorCode(rawValue: rc) ?? .EIO) }
        // The child has its own copies; ours would keep the pipes from ending.
        try? stdin?.fileHandleForReading.close()
        try? stdout?.fileHandleForWriting.close()
        try? stderr?.fileHandleForWriting.close()
        return Child(pid: pid)
    }

    /// Reaps it on a thread of its own and then calls `onExit` with its status.
    func wait(_ onExit: @escaping (Int32) -> Void) {
        Thread { [self] in
            var raw: Int32 = 0
            while waitpid(pid, &raw, 0) == -1 && errno == EINTR {}
            let code = raw & 0x7f == 0 ? (raw >> 8) & 0xff : raw & 0x7f
            lock.lock(); exitStatus = code; lock.unlock()
            onExit(code)
        }.start()
    }

    /// SIGTERM to its group and, while it runs, to its descendants (one may have
    /// moved to a group of its own); SIGKILL to whatever is left after `grace`
    /// seconds. Works after it has exited too: the group still reaches workers
    /// it left behind, which may be holding our pipes open.
    ///
    /// A descendant that started a session of its own has detached on purpose
    /// (the cast daemon, which `cast watch` starts when none is running) and is
    /// left alone, as it is when someone else started it.
    func terminate(grace: TimeInterval = 2) {
        // Listed now: once it dies they can't be found from it any more.
        let pids = exited ? [] : [pid] + attached(below: pid)
        signal(SIGTERM, to: pids)
        DispatchQueue.global().asyncAfter(deadline: .now() + grace) { [self] in
            let alive = pids.filter { kill($0, 0) == 0 }
            signal(SIGKILL, to: alive + alive.flatMap { attached(below: $0) })
        }
    }

    /// The descendants of `pid` still in our session (and so in its).
    private func attached(below pid: pid_t) -> [pid_t] {
        let session = getsid(0)
        return ProcessTree.descendants(of: pid).filter { getsid($0) == session }
    }

    private func signal(_ sig: Int32, to pids: [pid_t]) {
        // A group's id isn't handed out as a pid while the group has members. So
        // once it is reaped, a live process with its pid means the group is gone
        // and that process, and any group it leads, belong to someone else.
        let reused = exited && (kill(pid, 0) == 0 || errno == EPERM)
        if !reused { kill(-pid, sig) }
        for p in pids { kill(p, sig) }
    }
}

/// The process table, for finding what a command started.
enum ProcessTree {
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
    private var child: Child?
    /// Which run is current; stop() moves it on, so callbacks from an old run see a mismatch.
    private var run = 0
    private var input: FileHandle?
    private var buffer = Data()
    private var errBuffer = Data()
    private let onLine: (String) -> Void
    private let onErrLine: ((String) -> Void)?
    private let onExit: (Int32, String) -> Void

    /// onErrLine, when given, hears each line on stderr as it comes (a pipe that says why a
    /// command failed and goes on); onExit still gets the last one.
    init(onLine: @escaping (String) -> Void, onErrLine: ((String) -> Void)? = nil,
         onExit: @escaping (Int32, String) -> Void = { _, _ in }) {
        self.onLine = onLine
        self.onErrLine = onErrLine
        self.onExit = onExit
    }

    var running: Bool { child.map { !$0.exited } ?? false }

    /// With `stdin`, write() sends it lines; with `input`, that goes to its stdin,
    /// which is then closed (a search, kept out of `args`: see Shell.run).
    func start(_ tool: String, _ args: [String], stdin: Bool = false, input: String? = nil) {
        stop()
        let run = self.run
        let out = Pipe(), err = Pipe()
        let inPipe = stdin || input != nil ? Shell.inputPipe() : nil
        let child: Child
        do {
            child = try Child.spawn(tool, args, stdin: inPipe, stdout: out, stderr: err)
        } catch {
            // Nothing started, so there is nothing to wait for.
            onExit(127, "\(tool): \(error.localizedDescription)")
            return
        }
        self.child = child
        if let inPipe, let input {
            Shell.feed(inPipe, input)
        } else {
            self.input = inPipe?.fileHandleForWriting
        }

        // onExit comes once it has exited and both pipes are at their end, so
        // the last lines and stderr's last line are in by then.
        let lastErr = LastLine()
        let ended = DispatchGroup()
        ended.enter(); ended.enter(); ended.enter()
        out.stream({ [weak self] chunk in
            DispatchQueue.main.async {
                guard let self, self.run == run else { return }
                self.take(chunk)
            }
        }, eof: { ended.leave() })
        let errLines = onErrLine != nil
        err.stream({ [weak self] chunk in
            lastErr.append(chunk)
            guard errLines else { return }
            DispatchQueue.main.async {
                guard let self, self.run == run else { return }
                self.takeErr(chunk)
            }
        }, eof: { ended.leave() })
        child.wait { _ in ended.leave() }
        ended.notify(queue: .main) { [weak self] in
            // The pipes are ours until both have ended.
            withExtendedLifetime((out, err)) {}
            guard let self, self.run == run else { return }
            self.onExit(child.status ?? 0, lastErr.line)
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

    private func takeErr(_ chunk: Data) {
        errBuffer.append(chunk)
        while let nl = errBuffer.firstIndex(of: 0x0A) {
            let line = String(decoding: errBuffer[errBuffer.startIndex..<nl], as: UTF8.self)
            errBuffer.removeSubrange(errBuffer.startIndex...nl)
            if !line.isEmpty { onErrLine?(line) }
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
        child = nil
        buffer.removeAll()
        errBuffer.removeAll()
    }

    /// Ends it, and what it started, and the owner hears about it from onExit.
    func end() {
        // Even once it has exited: a worker it started may still hold the pipes
        // open, and then onExit would never come.
        child?.terminate()
        try? input?.close()
        input = nil
    }

    deinit { stop() }
}

/// Why, in a pipe's "<tool> pipe: <command>: <why>" line (a command the TV refused, said on
/// stderr as the pipe goes on); nil for any other line.
func pipeRefusal(_ line: String) -> String? {
    let parts = line.components(separatedBy: ": ")
    guard parts.count >= 3, parts[0].hasSuffix(" pipe"), !parts[0].dropLast(5).contains(" "),
          !parts[1].contains(" ") else { return nil }
    return parts[2...].joined(separator: ": ")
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

/// Beam's log, ~/.local/state/beam/beam.log (or under $XDG_STATE_HOME), which every part of
/// Beam writes in one format, read with `beam logs`. The Mac app writes its own lines
/// ("mac"): commands that failed, and its own errors. Each line is one write to the file
/// opened for appending, so lines from programs writing at once don't mix.
enum BeamLog {
    static let maxSize = 1024 * 1024

    static func stateDirectory(base: String) -> String {
        let new = (base as NSString).appendingPathComponent("rimokon")
        let old = (base as NSString).appendingPathComponent("beam")
        let files = FileManager.default
        // Mirror naming.Path in the Go CLI, including managed symlinks and
        // the self-link placeholder used during settings move.
        func there(_ path: String) -> Bool {
            if let target = try? files.destinationOfSymbolicLink(atPath: path),
               target == (path as NSString).lastPathComponent { return false }
            var info = stat()
            if lstat(path, &info) == 0 { return true }
            return errno != ENOENT && errno != ENOTDIR
        }
        func inUse(_ path: String) -> Bool {
            guard there(path) else { return false }
            var info = stat()
            if lstat(path, &info) != 0 || (info.st_mode & mode_t(S_IFMT)) != mode_t(S_IFDIR) { return true }
            guard let entries = try? files.contentsOfDirectory(atPath: path) else { return true }
            return !entries.isEmpty
        }
        func same(_ first: String, _ second: String) -> Bool {
            var a = stat(), b = stat()
            return stat(first, &a) == 0 && stat(second, &b) == 0 &&
                a.st_dev == b.st_dev && a.st_ino == b.st_ino
        }
        return !inUse(new) && there(old) && !same(old, new) ? old : new
    }

    static var path: String {
        let env = ProcessInfo.processInfo.environment
        let base = env["XDG_STATE_HOME"].flatMap { $0.isEmpty ? nil : $0 }
            ?? (NSHomeDirectory() as NSString).appendingPathComponent(".local/state")
        return (stateDirectory(base: base) as NSString).appendingPathComponent("beam.log")
    }

    /// The words of a command for the log: the tool, then those that are plainly command words
    static func words(_ tool: String, _ args: [String]) -> String {
        var out = [(tool as NSString).lastPathComponent]
        var skip = false
        for a in args {
            if skip { skip = false; continue }
            if a == "-t" || a == "-s" { skip = true; continue }
            guard out.count < 3, a.range(of: #"^-{0,2}[a-z][a-z0-9-]{0,23}$"#, options: .regularExpression) != nil else { break }
            out.append(a)
        }
        return out.joined(separator: " ")
    }

    // The redactor: held to tests/redact_corpus.json as the Go one is.
    static let exts = "m3u8|m3u|mkv|mka|mp4|m4v|m4a|m2v|mov|avi|webm|webp|wmv|wma|flv|flac|f4v|mpeg|mpg|m2ts|mts|ts|"
        + "3gp|ogv|ogg|oga|ogm|opus|vob|iso|rmvb|divx|xvid|asf|mxf|mp3|aac|ac3|eac3|dts|ape|aiff|aif|wav|"
        + "srt|ass|ssa|vtt|sub|sup|idx|jpeg|jpg|png|gif|heic|pls|cue|nfo|txt|pdf|zip|rar|7z|part|torrent"
    static let control = #"[\x00-\x1f\x7f-\x9f\u2028\u2029]+"#
    static let tail = #"(?i)(no such file or directory|no such subtitle file|no such directory|no such file|"#
        + #"has no file for|no videos in|no videos or music in|not a file|not a video|screenshot to|can't read|cannot read|couldn't read|"#
        + #"can't open|cannot open|couldn't open|can't play|couldn't play)(:? )"#
    // Keep the comma first: ICU reads a character class starting with [: as POSIX syntax.
    static let protocolWord = #"[ (](?:net/http|(?:HTTP|RTSP)/[0-9](?:\.[0-9x])?)[,;:.)]? "#
    static let textMax = 500

    /// Every match of `pattern` in `s`, left to right, replaced by what `f` makes of it
    static func sub(_ s: String, _ pattern: String, _ f: (NSTextCheckingResult, NSString) -> String) -> String {
        guard let re = try? NSRegularExpression(pattern: pattern) else { return s }
        let ns = s as NSString
        var out = "", last = 0
        for m in re.matches(in: s, range: NSRange(location: 0, length: ns.length)) {
            out += ns.substring(with: NSRange(location: last, length: m.range.location - last)) + f(m, ns)
            last = m.range.location + m.range.length
        }
        return out + ns.substring(from: last)
    }

    static func sub(_ s: String, _ pattern: String, _ with: String) -> String {
        sub(s, pattern) { _, _ in with }
    }

    static func cut(_ s: String) -> String {
        let scalars = Array(s.unicodeScalars)
        guard scalars.count > textMax else { return s }
        var out = String.UnicodeScalarView()
        out.append(contentsOf: scalars[..<textMax])
        return String(out) + "…"
    }

    static func trimSpaces(_ s: String) -> String {
        s.trimmingCharacters(in: CharacterSet(charactersIn: " "))
    }

    /// Free text (an error, a command's stderr) for the log: no file, path, link, quoted text,
    /// MAC, key or token left in it, on one line, cut short.
    static func redact(_ text: String) -> String {
        var t = String(String.UnicodeScalarView(text.unicodeScalars.prefix(4000)))
        t = sub(t, control, " ")
        t = sub(t, #"(?i)(token(?:=|%3d))[^ &]+"#) { m, ns in ns.substring(with: m.range(at: 1)) + "…" }
        t = sub(t, #"(?i)(token["']?:[ \t]*)(?=[A-Za-z0-9_-]*[0-9])[A-Za-z0-9_-]{6,}(?![A-Za-z0-9_-])"#) { m, ns in
            ns.substring(with: m.range(at: 1)) + "…"
        }
        t = sub(t, #"your config \([^\r\n]*?\) is read-only"#, "your config is read-only")
        // Only the complete diagnostic for a standard DRM render node can
        // keep its system device path, as in the Go redactor.
        if t.range(of: #"^hardware encoder: (?:h264|hevc|av1)_vaapi /dev/dri/renderD[0-9]{1,4}$"#,
                   options: .regularExpression) != nil {
            return t
        }
        // After each word that names a file, the text up to ": " (or the end) is "…"
        if let re = try? NSRegularExpression(pattern: tail) {
            var out = ""
            while true {
                let ns = t as NSString
                guard let m = re.firstMatch(in: t, range: NSRange(location: 0, length: ns.length)),
                      m.range.location + m.range.length < ns.length else { break }
                let end = m.range.location + m.range.length
                out += ns.substring(to: end) + "…"
                let after = ns.substring(from: end) as NSString
                let i = after.range(of: ": ")
                t = i.location == NSNotFound ? "" : after.substring(from: i.location)
            }
            t = out + t
        }
        t = sub(t, #"(\[[^\] ]+\] )[^ :]+:"#) { m, ns in ns.substring(with: m.range(at: 1)) + "an id:" }
        t = sub(t, #"(?<![A-Za-z0-9])(?:'[^']*'|"[^"]*"|“[^”]*”|‘[^’]*’|«[^»]*»)"#) { m, ns in
            let q = ns.substring(with: m.range)
            return String(q.unicodeScalars.first!) + "…" + String(q.unicodeScalars.last!)
        }
        t = sub(t, #"[A-Za-z][A-Za-z0-9+.-]*(?:://|%3[Aa]%2[Ff]%2[Ff])[^ ]+"#, "the link")
        t = sub(t, #"([?&])[vV]=[A-Za-z0-9_-]{6,}"#) { m, ns in ns.substring(with: m.range(at: 1)) + "v=an id" }
        // Keep these standalone protocol words through the path rules. Control characters
        // are already gone, so the temporary slash marker cannot occur in the input.
        let protectedSlash = "\u{1}"
        t = " " + t + " "
        // Two passes: the space at the end of a match can start the next word.
        for _ in 0..<2 {
            t = sub(t, protocolWord) { m, ns in
                ns.substring(with: m.range).replacingOccurrences(of: "/", with: protectedSlash, options: .literal)
            }
        }
        t = String(String.UnicodeScalarView(t.unicodeScalars.dropFirst().dropLast()))
        t = sub(t, #"(?i)(?:~/|/|[^ '"/]+/)[^'"]*\.(?:"# + exts + ")", "a file")
        t = sub(t, #"(?i)[^ '"/():,]+\.(?:"# + exts + ")", "a file")
        t = sub(t, #"[^ '"/]*/[^ '"]+|[^ '"/]+/"#, "a file")
        t = t.replacingOccurrences(of: protectedSlash, with: "/", options: .literal)
        t = sub(t, #"[0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){5}|[0-9A-Fa-f]{4}\.[0-9A-Fa-f]{4}\.[0-9A-Fa-f]{4}"#, "the MAC")
        t = sub(t, #"[A-Za-z0-9_-]{20,}"#) { m, ns in
            let k = ns.substring(with: m.range)
            let kinds = [k.range(of: "[a-z]", options: .regularExpression), k.range(of: "[A-Z]", options: .regularExpression),
                         k.range(of: "[0-9]", options: .regularExpression)].filter { $0 != nil }.count
            return kinds >= 2 ? "a key" : k
        }
        t = sub(t, #"[0-9A-Fa-f]{12,}"#) { m, ns in
            let h = ns.substring(with: m.range)
            if h.range(of: "^[0-9]+$", options: .regularExpression) != nil { return h }
            return h.count == 12 ? "the MAC" : "a key"
        }
        return cut(trimSpaces(t))
    }

    /// Beam's own words for a line (a command's words), on one line, cut short
    static func clean(_ text: String) -> String {
        cut(trimSpaces(sub(text, control, " ")))
    }

    private static let lock = NSLock()

    static var maxBytes: Int {
        guard let max = Int(ProcessInfo.processInfo.environment["BEAM_LOG_MAX"] ?? ""), max > 0 else { return maxSize }
        return max
    }

    /// Repair a regular log's mode on the open file, leaving nonregular targets alone.
    private static func privateLog(_ fd: Int32, _ info: stat) -> Bool {
        guard (info.st_mode & mode_t(S_IFMT)) == mode_t(S_IFREG) else { return true }
        return (info.st_mode & 0o7777) == 0o600 || fchmod(fd, 0o600) == 0
    }

    /// A full log moves to beam.log.1 under the lock every writer takes, beam.log.lock (a
    /// folder: see tvcommon._rotate), the size looked at again under it
    static func rotate(_ p: String) {
        let lockDir = p + ".lock"
        // Ones set aside by a writer that died there, a minute ago or more
        let dir = (p as NSString).deletingLastPathComponent, base = (lockDir as NSString).lastPathComponent + "."
        for name in (try? FileManager.default.contentsOfDirectory(atPath: dir)) ?? [] where name.hasPrefix(base) {
            let old = (dir as NSString).appendingPathComponent(name)
            if let made = (try? FileManager.default.attributesOfItem(atPath: old))?[.modificationDate] as? Date,
               Date().timeIntervalSince(made) > 60 {
                rmdir(old)
            }
        }
        if mkdir(lockDir, 0o700) != 0 {
            let made = (try? FileManager.default.attributesOfItem(atPath: lockDir))?[.modificationDate] as? Date
            guard let made, Date().timeIntervalSince(made) > 10 else { return }
            // Renamed aside (one writer gets it), looked at again there (one just taken goes
            // back) and broken (tvcommon._rotate)
            let aside = lockDir + ".\(getpid())"
            guard rename(lockDir, aside) == 0 else { return }
            let again = (try? FileManager.default.attributesOfItem(atPath: aside))?[.modificationDate] as? Date
            guard let again, Date().timeIntervalSince(again) > 10 else {
                // A lock just taken: held again (mkdir never replaces one taken meanwhile)
                _ = mkdir(lockDir, 0o700)
                rmdir(aside)
                return
            }
            rmdir(aside)
            guard mkdir(lockDir, 0o700) == 0 else { return }
        }
        defer { rmdir(lockDir) }
        var fd = open(p, O_RDONLY | O_NONBLOCK)
        if fd < 0 && (errno == EACCES || errno == EPERM) {
            // The owner may have made the existing log write-only.
            fd = open(p, O_WRONLY | O_NONBLOCK)
        }
        guard fd >= 0 else { return }
        defer { close(fd) }
        var info = stat()
        if fstat(fd, &info) == 0 && info.st_size >= Int64(maxBytes) && privateLog(fd, info) {
            _ = rename(p, p + ".1")
        }
    }

    /// What makes a line the same as another: component, level, message, but for a duration
    static func key(_ line: String) -> String? {
        guard let r = line.range(of: #"^\S+ (\S+ \S+) \[\d+\] "#, options: .regularExpression) else { return nil }
        let head = line[r].split(separator: " ")
        return "\(head[1]) \(head[2]) " + sub(String(line[r.upperBound...]), #" in \d+\.\d+s"#, "")
    }

    /// Whether `line` is the log's last line again, less than a minute after it (tvcommon._same_as_last).
    /// Repair the existing log here too, since a repeated entry will not open it for writing.
    static func sameAsLast(_ p: String, _ line: String, _ stamp: DateFormatter) -> Bool {
        let fd = open(p, O_RDONLY | O_NONBLOCK)
        guard fd >= 0 else { return false }
        var info = stat()
        guard fstat(fd, &info) == 0, (info.st_mode & mode_t(S_IFMT)) == mode_t(S_IFREG), privateLog(fd, info) else {
            close(fd)
            return false
        }
        let h = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        defer { try? h.close() }
        // The throwing calls: the old ones raise an Objective-C exception on an I/O error, which
        // would end the app. A log that can't be read is no repeat: the line is written.
        guard let end = try? h.seekToEnd(), (try? h.seek(toOffset: end > 4096 ? end - 4096 : 0)) != nil,
              let data = try? h.readToEnd() else { return false }
        let tail = String(decoding: data, as: UTF8.self)
        guard let last = tail.split(separator: "\n").last.map(String.init), let a = key(last), a == key(line) else { return false }
        stamp.dateFormat = "yyyy-MM-dd'T'HH:mm:ss"
        return String(last.prefix(19)) >= stamp.string(from: Date().addingTimeInterval(-60))
    }

    /// One line: `safe` (Beam's own words, kept) then `message` (free text, through redact)
    static func write(_ component: String, _ level: String, safe: String = "", _ message: String = "") {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd'T'HH:mm:ss.SSSZ"
        let m = redact(message), s = clean(safe)
        let text = s.isEmpty ? m : m.isEmpty ? s : s + ": " + m
        let line = "\(f.string(from: Date())) \(component) \(level) [\(getpid())] \(text)\n"
        lock.lock()
        defer { lock.unlock() }
        let p = path
        let dir = (p as NSString).deletingLastPathComponent
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true,
                                                 attributes: [.posixPermissions: 0o700])
        if let size = (try? FileManager.default.attributesOfItem(atPath: p))?[.size] as? Int, size >= maxBytes {
            rotate(p)
        }
        if sameAsLast(p, String(line.dropLast()), f) { return }
        let fd = open(p, O_WRONLY | O_APPEND | O_CREAT | O_NONBLOCK, 0o600)
        guard fd >= 0 else { return }
        defer { close(fd) }
        var info = stat()
        guard fstat(fd, &info) == 0, privateLog(fd, info) else { return }
        // A FIFO reader may disappear between open and write. Logging must not kill the app.
        if (info.st_mode & mode_t(S_IFMT)) == mode_t(S_IFIFO) {
            guard fcntl(fd, F_SETNOSIGPIPE, 1) == 0 else { return }
        }
        let data = Array(line.utf8)
        _ = data.withUnsafeBufferPointer { Darwin.write(fd, $0.baseAddress, $0.count) }
    }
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
