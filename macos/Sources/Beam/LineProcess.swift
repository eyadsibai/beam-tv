import Foundation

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
