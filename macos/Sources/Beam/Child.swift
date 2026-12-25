import Foundation

/// True the first time `claim()` is called, from any thread; false after that.
final class Once: @unchecked Sendable {
    private let lock = NSLock()
    private var claimed = false

    func claim() -> Bool {
        lock.lock(); defer { lock.unlock() }
        if claimed { return false }
        claimed = true
        return true
    }
}

extension Pipe {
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
final class Child: @unchecked Sendable {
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
