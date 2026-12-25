// Runs Shell.run and LineProcess against real commands. Built together with
// Sources/Beam/Shell.swift by macos/test-shell.sh (CI runs it on macOS).
import Foundation
import Darwin
import Dispatch

// A bounded child handles log FIFO regressions without risking a hung test runner.
if CommandLine.arguments.count == 2 && CommandLine.arguments[1] == "--beamlog-fifo-child" {
    var info = stat()
    guard lstat(BeamLog.path, &info) == 0, (info.st_mode & mode_t(S_IFMT)) == mode_t(S_IFIFO) else { exit(2) }
    BeamLog.write("mac", "INFO", "fifo record")
    exit(0)
}

// Report each case before entering it. FileHandle writes go straight to the
// runner even when stdout is a pipe. The watchdog uses a native thread (not
// the async executor or main queue that a hung test may be blocking).
func report(_ line: String) {
    FileHandle.standardOutput.write(Data((line + "\n").utf8))
}

final class ShellTestProgress: @unchecked Sendable {
    private let lock = NSLock()
    private var active = "startup"

    init(seconds: UInt32) {
        // A process-wide fallback still bounds the run if the diagnostic
        // thread itself cannot write or acquire its lock.
        _ = alarm(seconds + 30)
        Thread.detachNewThread { [self] in
            Thread.sleep(forTimeInterval: Double(seconds))
            lock.lock()
            let label = active
            lock.unlock()
            let message = "FAIL ShellTests watchdog timed out while running: \(label)\n"
            message.withCString { bytes in
                _ = Darwin.write(STDERR_FILENO, bytes, message.utf8.count)
            }
            _exit(124)
        }
    }

    func begin(_ label: String) {
        lock.lock()
        active = label
        lock.unlock()
        report("START \(label)")
    }
}

// Deliberately block a thread, including its queue, to prove the watchdog
// does not depend on the async executor for progress.
private func stallForWatchdogWitness() -> Never {
    DispatchSemaphore(value: 0).wait()
    exit(1)
}

// The wrapper requires this deliberate stall to report its active case and
// exit with 124 before it runs the real suite. It exercises the same watchdog.
if CommandLine.arguments.count == 2 && CommandLine.arguments[1] == "--watchdog-witness" {
    let progress = ShellTestProgress(seconds: 1)
    progress.begin("diagnostic stall witness")
    stallForWatchdogWitness()
}
let progress = ShellTestProgress(seconds: 180)

var failures = 0

func check(_ ok: Bool, _ what: String) {
    report(ok ? "ok   \(what)" : "FAIL \(what)")
    if !ok { failures += 1 }
}

/// Whether a process whose command line contains `pattern` is running.
func running(_ pattern: String) -> Bool {
    let p = Process()
    p.executableURL = URL(fileURLWithPath: "/usr/bin/pgrep")
    p.arguments = ["-f", pattern]
    p.standardOutput = FileHandle.nullDevice
    try? p.run()
    p.waitUntilExit()
    return p.terminationStatus == 0
}

/// Polls `cond` until it holds or `seconds` pass, letting the main queue run.
func eventually(_ seconds: Double, _ cond: () -> Bool) async -> Bool {
    let end = Date().addingTimeInterval(seconds)
    while Date() < end {
        if cond() { return true }
        try? await Task.sleep(nanoseconds: 100_000_000)
    }
    return cond()
}

// Even the first failing Shell.run must write only to a scratch log.
progress.begin("scratch log setup")
let logHome = NSTemporaryDirectory() + "beamlog-\(UUID().uuidString)"
let logPath = logHome + "/rimokon/beam.log"
try FileManager.default.createDirectory(atPath: logHome, withIntermediateDirectories: true,
                                      attributes: [.posixPermissions: 0o700])
guard setenv("XDG_STATE_HOME", logHome, 1) == 0, unsetenv("BEAM_LOG_MAX") == 0 else {
    report("FAIL could not set up the scratch log environment")
    exit(1)
}

// Both state-folder names may exist during the rename; new installs create
// only the new directory and old-only installs continue using their log.
let folders = logHome + "/folders"
try FileManager.default.createDirectory(atPath: folders, withIntermediateDirectories: true)
check(BeamLog.stateDirectory(base: folders) == folders + "/rimokon", "new state uses rimokon")
try FileManager.default.createDirectory(atPath: folders + "/beam", withIntermediateDirectories: false)
check(BeamLog.stateDirectory(base: folders) == folders + "/beam", "old-only state uses beam")
try Data("fixture".utf8).write(to: URL(fileURLWithPath: folders + "/beam/web-token"))
try FileManager.default.createDirectory(atPath: folders + "/rimokon", withIntermediateDirectories: false)
check(BeamLog.stateDirectory(base: folders) == folders + "/beam", "empty new state must not replace old pairing state")
try Data("fixture".utf8).write(to: URL(fileURLWithPath: folders + "/rimokon/beam.log"))
check(BeamLog.stateDirectory(base: folders) == folders + "/rimokon", "nonempty new state takes precedence")
let stateFiles = FileManager.default
let newState = folders + "/rimokon"
let oldState = folders + "/beam"
try stateFiles.removeItem(atPath: newState)
try stateFiles.createDirectory(atPath: folders + "/managed", withIntermediateDirectories: false)
try stateFiles.createSymbolicLink(atPath: newState, withDestinationPath: "managed")
check(BeamLog.stateDirectory(base: folders) == newState, "empty managed symlink takes precedence")
try stateFiles.removeItem(atPath: newState)
try stateFiles.createSymbolicLink(atPath: newState, withDestinationPath: "absent")
check(BeamLog.stateDirectory(base: folders) == newState, "dangling managed symlink takes precedence")
try stateFiles.removeItem(atPath: newState)
try stateFiles.createSymbolicLink(atPath: newState, withDestinationPath: "rimokon")
check(BeamLog.stateDirectory(base: folders) == oldState, "self-link move placeholder keeps old state")
try stateFiles.removeItem(atPath: newState)
try stateFiles.removeItem(atPath: oldState)
try stateFiles.createSymbolicLink(atPath: oldState, withDestinationPath: "absent")
check(BeamLog.stateDirectory(base: folders) == oldState, "dangling old state is recognized")
try stateFiles.removeItem(atPath: oldState)
try stateFiles.createDirectory(atPath: newState, withIntermediateDirectories: false)
try stateFiles.createSymbolicLink(atPath: oldState, withDestinationPath: "rimokon")
check(BeamLog.stateDirectory(base: folders) == newState, "aliases to same state directory choose new name")
try stateFiles.removeItem(atPath: oldState)
try stateFiles.removeItem(atPath: newState)
try Data("fixture".utf8).write(to: URL(fileURLWithPath: newState))
check(BeamLog.stateDirectory(base: folders) == newState, "new non-directory path still takes precedence")
let tools = logHome + "/tools"
try FileManager.default.createDirectory(atPath: tools, withIntermediateDirectories: false)
for tool in ["beam", "rimokon"] {
    let executable = tools + "/" + tool
    try Data("#!/bin/sh\nexit 0\n".utf8).write(to: URL(fileURLWithPath: executable))
    try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: executable)
    check(Shell.which("beam", searchPath: tools) == executable, "prefer available \(tool) CLI")
}

// Shell.run
progress.begin("Shell.run echo")
var r = await Shell.run("echo", ["hello"])
check(r.status == 0 && r.out == "hello\n", "echo: status 0, its output (got \(r.status), \(r.out.debugDescription))")

progress.begin("Shell.run false and scratch logging")
r = await Shell.run("false", [])
check(r.status == 1, "false: status 1 (got \(r.status))")
let earlyLog = (try? String(contentsOfFile: logPath, encoding: .utf8)) ?? ""
check(earlyLog.contains("] false: exit 1: exited with 1\n"), "the first failed command is logged in the scratch state folder")

progress.begin("Shell.run missing executable")
r = await Shell.run("beam-no-such-tool", [])
check(r.status == 127, "missing tool: status 127 (got \(r.status))")

progress.begin("Shell.run stderr")
r = await Shell.run("sh", ["-c", "echo one >&2; echo two >&2; exit 3"])
check(r.status == 3 && r.reason == "two", "stderr's last line is the reason (got \(r.status), \(r.reason.debugDescription))")

progress.begin("Shell.run timeout")
var start = Date()
r = await Shell.run("sleep", ["30"], timeout: 2)
var took = Date().timeIntervalSince(start)
check(r.status == 124 && took < 6, "sleep 30, timeout 2: 124 in \(String(format: "%.1f", took))s (got \(r.status))")
check(r.err.contains("timed out after 2s"), "timeout note in stderr (got \(r.err.debugDescription))")

progress.begin("Shell.run background process timeout")
start = Date()
r = await Shell.run("sh", ["-c", "sleep 6121 & wait"], timeout: 2)
took = Date().timeIntervalSince(start)
check(r.status == 124 && took < 6, "sh with a background sleep, timeout 2: 124 in \(String(format: "%.1f", took))s (got \(r.status))")
progress.begin("Shell.run wait for background process cleanup")
check(await eventually(5) { !running("sleep 6121") }, "the background sleep is killed with it")

// input: on stdin, never in the arguments
progress.begin("Shell.run stdin argv isolation")
r = await Shell.run("sh", ["-c", "read -r line; printf '%s|' \"$line\"; ps -o args= -p $$"],
                    input: "https://example.com/v?token=s3cret\n")
check(r.status == 0 && r.out.hasPrefix("https://example.com/v?token=s3cret|"), "input arrives on stdin (got \(r.out.debugDescription))")
check(!(r.out.split(separator: "|", maxSplits: 1).last ?? "").contains("s3cret"), "input isn't in the command's arguments (got \(r.out.debugDescription))")

progress.begin("Shell.run large stdin")
r = await Shell.run("cat", [], timeout: 5, input: String(repeating: "x", count: 200_000))
check(r.status == 0 && r.out.count == 200_000, "a large input is written whole, and stdin then closed (got \(r.status), \(r.out.count))")

// LineProcess
final class Seen {
    var lines: [String] = []
    var exit: (Int32, String)?
}

progress.begin("LineProcess lines and stderr")
do {
    let seen = Seen()
    let p = LineProcess(onLine: { seen.lines.append($0) }, onExit: { seen.exit = ($0, $1) })
    p.start("sh", ["-c", "echo a; echo b; echo warn >&2; printf 'last' >&2; exit 4"])
    check(await eventually(5) { seen.exit != nil }, "LineProcess: onExit comes")
    check(seen.lines == ["a", "b"], "LineProcess: its lines (got \(seen.lines))")
    check(seen.exit?.0 == 4 && seen.exit?.1 == "last", "LineProcess: status and stderr's last line (got \(String(describing: seen.exit)))")
}

progress.begin("LineProcess orphaned child")
do {
    let seen = Seen()
    let p = LineProcess(onLine: { seen.lines.append($0) }, onExit: { seen.exit = ($0, $1) })
    p.start("sh", ["-c", "echo started; sleep 6122 & exit 0"])
    check(await eventually(5) { seen.lines == ["started"] && !p.running }, "left behind: the wrapper exits")
    progress.begin("LineProcess check orphaned child")
    check(running("sleep 6122"), "left behind: its sleep is still running")
    try? await Task.sleep(nanoseconds: 500_000_000)
    check(seen.exit == nil, "left behind: no onExit while the sleep holds stdout")
    progress.begin("LineProcess end orphaned child")
    p.end()
    check(await eventually(5) { seen.exit != nil }, "left behind: onExit comes after end()")
    progress.begin("LineProcess wait for child cleanup")
    check(await eventually(5) { !running("sleep 6122") }, "left behind: end() kills the sleep")
    withExtendedLifetime(p) {}
}

progress.begin("LineProcess stdin")
do {
    let seen = Seen()
    let p = LineProcess(onLine: { seen.lines.append($0) }, onExit: { seen.exit = ($0, $1) })
    p.start("sh", ["-c", "while read -r l; do echo \"got $l\"; done; echo end"], input: "one\ntwo\n")
    check(await eventually(5) { seen.exit != nil }, "LineProcess input: stdin is closed after it, so the command ends")
    check(seen.lines == ["got one", "got two", "end"], "LineProcess input: its lines (got \(seen.lines))")
    withExtendedLifetime(p) {}
}

progress.begin("LineProcess missing executable")
do {
    let seen = Seen()
    let p = LineProcess(onLine: { seen.lines.append($0) }, onExit: { seen.exit = ($0, $1) })
    p.start("beam-no-such-tool", [])
    check(await eventually(5) { seen.exit != nil } && seen.exit?.0 == 127, "LineProcess: missing tool, 127 (got \(String(describing: seen.exit)))")
    withExtendedLifetime(p) {}
}

// BeamLog: beam's log, in a scratch state folder
progress.begin("BeamLog write and redact")
BeamLog.write("mac", "WARN", "beam tv youtube: exit 1: no TV at https://x.test/?token=s3cret (aa:bb:cc:dd:ee:ff)")
progress.begin("BeamLog failed command")
r = await Shell.run("sh", ["-c", "echo why >&2; exit 4"])
let logText = (try? String(contentsOfFile: logPath, encoding: .utf8)) ?? ""
check(logText.range(of: #"(?m)^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}[+-]\d{4} mac WARN \[\d+\] beam tv youtube: exit 1: no TV at the link \(the MAC\)\n"#,
                          options: .regularExpression) != nil && !logText.contains("s3cret"), "a log line, redacted (got \(logText.debugDescription))")
check(logText.contains("mac WARN") && logText.contains("] sh -c: exit 4: why\n"), "a failed command is logged (got \(logText.debugDescription))")
check(BeamLog.words("/opt/beam", ["-t", "living", "tv", "youtube", "--stdin"]) == "beam tv youtube"
      && BeamLog.words("cast", ["play", "/Users/me/secret.mkv"]) == "cast play", "a command's words, nothing past them")
progress.begin("BeamLog safe command words")
BeamLog.write("mac", "WARN", safe: "cast play: exit 1", "no such file: /Users/me/My Film.mkv")
let logText2 = (try? String(contentsOfFile: logPath, encoding: .utf8)) ?? ""
check(logText2.contains("] cast play: exit 1: no such file: …\n") && !logText2.contains("My Film"),
      "a message is redacted, its safe words kept (got \(logText2.debugDescription))")
// The one redactor's table, which the bash, Python and Go ones run too (test-shell.sh runs
// this in macos/)
progress.begin("BeamLog redaction corpus")
let corpusPath = FileManager.default.currentDirectoryPath + "/../tests/redact_corpus.json"
if let data = FileManager.default.contents(atPath: corpusPath),
   let corpus = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
   let cases = corpus["cases"] as? [[String: String]], cases.count >= 40 {
    var wrong = 0
    for c in cases {
        let got = BeamLog.redact(c["in"] ?? "")
        if got != c["out"] {
            wrong += 1
            report("     redact(\((c["in"] ?? "").debugDescription)) = \(got.debugDescription), want \((c["out"] ?? "").debugDescription)")
        }
    }
    check(wrong == 0, "the redactor gives the corpus's answers (\(wrong) of \(cases.count) wrong)")
} else {
    check(false, "the redactor's corpus at \(corpusPath)")
}
func logMode(_ path: String) -> Int? {
    (try? FileManager.default.attributesOfItem(atPath: path))?[.posixPermissions] as? Int
}
check(logMode(logPath) == 0o600, "the new log is 0600")

// Zero, negative or invalid overrides leave the normal limit in force.
for limit in ["0", "-1", "invalid"] {
    progress.begin("BeamLog limit \(limit)")
    setenv("BEAM_LOG_MAX", limit, 1)
    check(BeamLog.maxBytes == BeamLog.maxSize, "log limit \(limit) uses the default")
    let before = try String(contentsOfFile: logPath, encoding: .utf8)
    BeamLog.write("mac", "INFO", "limit \(limit)")
    let after = try String(contentsOfFile: logPath, encoding: .utf8)
    check(after.hasPrefix(before) && after.hasSuffix("] limit \(limit)\n"), "log limit \(limit) keeps the existing records")
}
check(!FileManager.default.fileExists(atPath: logPath + ".1"), "nonpositive limits do not rotate the log")
unsetenv("BEAM_LOG_MAX")

// Existing logs may have been created with looser permissions.
progress.begin("BeamLog permission repair")
let beforeAppend = try String(contentsOfFile: logPath, encoding: .utf8)
try FileManager.default.setAttributes([.posixPermissions: 0o644], ofItemAtPath: logPath)
progress.begin("BeamLog repair existing log")
BeamLog.write("mac", "INFO", "permission repair")
progress.begin("BeamLog inspect repaired log")
let afterAppend = try String(contentsOfFile: logPath, encoding: .utf8)
check(logMode(logPath) == 0o600 && afterAppend.hasPrefix(beforeAppend) && afterAppend.hasSuffix("] permission repair\n"),
      "appending repairs the existing log's mode and keeps its records")
try FileManager.default.setAttributes([.posixPermissions: 0o644], ofItemAtPath: logPath)
progress.begin("BeamLog repair repeated record")
BeamLog.write("mac", "INFO", "permission repair")
progress.begin("BeamLog inspect repeated record")
let afterRepeat = try String(contentsOfFile: logPath, encoding: .utf8)
check(logMode(logPath) == 0o600 && afterRepeat == afterAppend,
      "a repeated record repairs the log's mode without appending")
try FileManager.default.setAttributes([.posixPermissions: 0o200], ofItemAtPath: logPath)
progress.begin("BeamLog write-only append")
BeamLog.write("mac", "INFO", "write-only append")
progress.begin("BeamLog inspect write-only append")
let afterWriteOnlyAppend = try String(contentsOfFile: logPath, encoding: .utf8)
check(logMode(logPath) == 0o600 && afterWriteOnlyAppend.hasPrefix(afterAppend) && afterWriteOnlyAppend.hasSuffix("] write-only append\n"),
      "appending also repairs a write-only log")
try FileManager.default.setAttributes([.posixPermissions: 0o644], ofItemAtPath: logPath)
setenv("BEAM_LOG_MAX", "1", 1)
check(BeamLog.maxBytes == 1, "positive log limits still take effect")
progress.begin("BeamLog rotation")
BeamLog.write("mac", "INFO", "new log")
progress.begin("BeamLog inspect rotation")
let rotatedLog = try String(contentsOfFile: logPath + ".1", encoding: .utf8)
check(logMode(logPath) == 0o600 && logMode(logPath + ".1") == 0o600 && rotatedLog == afterWriteOnlyAppend,
      "rotation makes the existing log and the new one private")
let newLog = try String(contentsOfFile: logPath, encoding: .utf8)
check(newLog.hasSuffix("] new log\n"), "rotation keeps the new record")
try FileManager.default.setAttributes([.posixPermissions: 0o200], ofItemAtPath: logPath)
progress.begin("BeamLog write-only rotation")
BeamLog.write("mac", "INFO", "after write-only log")
progress.begin("BeamLog inspect write-only rotation")
let writeOnlyRotated = try String(contentsOfFile: logPath + ".1", encoding: .utf8)
check(logMode(logPath + ".1") == 0o600 && writeOnlyRotated == newLog,
      "rotation repairs a write-only log and keeps its records")
unsetenv("BEAM_LOG_MAX")

// A FIFO can have no other endpoint, a reader that isn't draining it, or a ready reader.
// All three log calls must return, and the last one should still deliver the record.
func testLogFIFO(_ name: String) async throws {
    progress.begin("BeamLog FIFO \(name) setup")
    let home = logHome + "/fifo-\(name)"
    let fifo = home + "/beam/beam.log"
    try FileManager.default.createDirectory(atPath: home + "/beam", withIntermediateDirectories: true,
                                            attributes: [.posixPermissions: 0o700])
    guard mkfifo(fifo, 0o600) == 0, chmod(fifo, 0o644) == 0 else {
        check(false, "could not create scratch log FIFO")
        return
    }
    var reader: Int32 = -1, writer: Int32 = -1
    defer {
        if writer >= 0 { close(writer) }
        if reader >= 0 { close(reader) }
    }
    if name != "no-peers" {
        reader = open(fifo, O_RDONLY | O_NONBLOCK | O_CLOEXEC)
        guard reader >= 0 else { check(false, "could not open FIFO reader"); return }
        writer = open(fifo, O_WRONLY | O_NONBLOCK | O_CLOEXEC)
        guard writer >= 0 else { check(false, "could not open FIFO writer"); return }
        if name == "full" {
            progress.begin("BeamLog FIFO \(name) fill")
            for size in [4096, 1] {
                let bytes = [UInt8](repeating: 0, count: size)
                while true {
                    let (n, e) = bytes.withUnsafeBufferPointer { b in
                        let n = Darwin.write(writer, b.baseAddress, b.count)
                        return (n, errno)
                    }
                    if n < 0 && (e == EAGAIN || e == EWOULDBLOCK) { break }
                    guard n > 0 else { check(false, "could not fill FIFO"); return }
                }
            }
        }
    }
    let child = Process()
    child.executableURL = URL(fileURLWithPath: CommandLine.arguments[0])
    child.arguments = ["--beamlog-fifo-child"]
    var env = ProcessInfo.processInfo.environment
    env["XDG_STATE_HOME"] = home
    child.environment = env
    progress.begin("BeamLog FIFO \(name) launch child")
    try child.run()
    progress.begin("BeamLog FIFO \(name) poll child")
    let finished = await eventually(4) { !child.isRunning }
    if !finished { _ = kill(child.processIdentifier, SIGKILL) }
    progress.begin("BeamLog FIFO \(name) wait for child exit")
    child.waitUntilExit()
    check(finished && child.terminationStatus == 0, "log FIFO \(name) returns without blocking")
    var info = stat()
    check(lstat(fifo, &info) == 0 && (info.st_mode & mode_t(S_IFMT)) == mode_t(S_IFIFO) && (info.st_mode & 0o7777) == 0o644,
          "log FIFO \(name) keeps its type and permissions")
    if name == "ready" && finished && child.terminationStatus == 0 {
        progress.begin("BeamLog FIFO \(name) read record")
        var bytes = [UInt8](repeating: 0, count: 1024)
        let n = bytes.withUnsafeMutableBufferPointer { b in Darwin.read(reader, b.baseAddress, b.count) }
        check(n > 0 && String(decoding: bytes.prefix(max(0, n)), as: UTF8.self).hasSuffix("] fifo record\n"),
              "a ready log FIFO receives the record")
    }
}
for name in ["no-peers", "full", "ready"] {
    try await testLogFIFO(name)
}

// PastedLink: what a pasted link does
progress.begin("PastedLink cases")
for (text, want) in [("https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1", PastedLink.youtube),
                     ("  https://youtu.be/dQw4w9WgXcQ\n", .youtube),
                     ("HTTPS://M.YOUTUBE.COM/shorts/dQw4w9WgXcQ", .youtube),
                     ("https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=RDx", .youtube),
                     ("https://www.youtube.com/playlist?list=PLabc", .youtubeNoVideo),
                     ("https://www.youtube.com/@someone", .youtubeNoVideo),
                     ("https://vimeo.com/123", .web),
                     ("https://example.com/?u=youtube.com/watch?v=dQw4w9WgXcQ", .web),
                     ("cats on youtube", PastedLink.notLink), ("see https://youtu.be/dQw4w9WgXcQ", .notLink)] {
    check(PastedLink.kind(text) == want, "PastedLink.kind(\(text.debugDescription)) is \(want) (got \(PastedLink.kind(text)))")
}
check(PastedLink.hasYouTubeApp("lg") && !PastedLink.hasYouTubeApp("dlna"), "a DLNA TV has no YouTube app")

// The shared cases (tests/link_cases.json): every copy of the link rules says the same
progress.begin("Shared link cases")
do {
    let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
    let data = try Data(contentsOf: root.appendingPathComponent("tests/link_cases.json"))
    let cases = try JSONSerialization.jsonObject(with: data) as? [[String: Any]] ?? []
    check(!cases.isEmpty, "tests/link_cases.json has cases")
    let kinds: [String: PastedLink] = ["": .notLink, "web": .web, "youtube": .youtube, "youtubeNoVideo": .youtubeNoVideo]
    for c in cases {
        let link = c["link"] as? String ?? "", kind = c["kind"] as? String ?? ""
        let t = link.trimmingCharacters(in: .whitespacesAndNewlines)
        check(PastedLink.kind(link) == kinds[kind], "PastedLink.kind(\(link.debugDescription)) is \(kind) (got \(PastedLink.kind(link)))")
        if kind == "youtube" {
            check(PastedLink.videoID(t) == c["id"] as? String, "PastedLink.videoID(\(link.debugDescription))")
        }
        if kind == "youtubeNoVideo" {
            let reason = c["reason"] as? String ?? ""
            check(PastedLink.noVideoReason(t) == reason,
                  "PastedLink.noVideoReason(\(link.debugDescription)) is \(reason) (got \(PastedLink.noVideoReason(t)))")
            check(!PastedLink.noVideo(t).contains("http"), "the no-video message never quotes the link")
        }
    }
} catch {
    check(false, "tests/link_cases.json: \(error)")
}

// pinned: an app button goes to the TV its list was made for (#303)
progress.begin("Pinned TV arguments")
check(pinned(["tv", "app", "com.netflix.ninja"], to: "living") == ["-t", "=living", "tv", "app", "com.netflix.ninja"],
      "pinned: -t and the TV first (got \(pinned(["tv", "app", "com.netflix.ninja"], to: "living")))")
check(pinned(["apps", "--json"], to: "") == ["apps", "--json"], "pinned: no TV named, beam's own (got \(pinned(["apps", "--json"], to: "")))")

// A speaker is an independent output. Status, volume and transport stay pinned to it.
progress.begin("Speaker output")
do {
    let arc = SpeakerOutput(["id": "arc", "kind": "sonos", "reachable": true, "volume": 25,
                             "can_play_pause": true, "playback": ""])
    let den = SpeakerOutput(["id": "den", "kind": "heos", "reachable": true, "volume": 30,
                             "can_play_pause": false, "playback": "PLAYING"])
    let study = SpeakerOutput(["id": "study", "kind": "musiccast", "reachable": true, "volume": 50,
                               "playback": "PLAYING"])
    check(arc.canPlayPause && arc.playback.isEmpty, "native transport works without a reported playback state")
    check(!den.canPlayPause && !study.canPlayPause, "playback state alone cannot enable transport")
    check(arc.args(["vol", "34"]) == ["-s", "=arc", "vol", "34"], "volume stays pinned to arc")
    check(den.args(["mute"]) == ["-s", "=den", "mute"], "mute stays pinned to den")
    check(arc.transportArgs("play") == ["-s", "=arc", "sonos", "play"], "play stays pinned to arc")
    check(arc.transportArgs("pause") == ["-s", "=arc", "sonos", "pause"], "pause stays pinned to arc")
    check(den.transportArgs("play") == nil && study.transportArgs("pause") == nil, "unsupported commands are unavailable")
    check(SpeakerOutput.statusArgs("arc") == ["-s", "=arc", "status", "--json"], "poll the selected speaker")
    check(SpeakerOutput.statusArgs(nil) == ["status", "--json"], "TV status is unchanged")
    check(SpeakerEntry(["name": "den", "kind": "heos"]).id == "den", "config-only speaker inventory uses name")
    check(SpeakerOutput.initialSelection(nil, hasTVs: false, speakers: [den.entry], reported: den) == "den",
          "a speaker-only setup selects the reported speaker")
    check(SpeakerOutput.initialSelection(nil, hasTVs: true, speakers: [den.entry], reported: den) == nil,
          "a linked speaker must not change the TV selection")
    check(SpeakerOutput.initialSelection("den", hasTVs: true, speakers: [den.entry], reported: arc) == "den",
          "a poll of another device must not replace a selected speaker")
    check(SpeakerOutput.initialSelection("arc", hasTVs: false, speakers: [den.entry], reported: den) == "arc",
          "a forgotten speaker keeps its identity until explicit selection")
    check(SpeakerOutput.initialSelection("arc", hasTVs: true, speakers: [den.entry], reported: den) == "arc",
          "a forgotten speaker in a mixed setup does not silently return to TV")
}

// ComingUp: what a schedule does next, in the Omarchy panel's own words (#271)
progress.begin("What a schedule does next")
do {
    let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
    let data = try Data(contentsOf: root.appendingPathComponent(".config/omarchy/plugins/eyad.rimokon/i18n/en.json"))
    let words = try JSONSerialization.jsonObject(with: data) as? [String: Any] ?? [:]
    func panel(_ key: String, _ args: String...) -> String {
        var text = words.str("service.schedule" + key)
        for (i, arg) in args.enumerated() { text = text.replacingOccurrences(of: "%\(i + 1)", with: arg) }
        return text
    }
    var calendar = Calendar(identifier: .gregorian)
    calendar.timeZone = TimeZone(identifier: "Europe/London")!
    let british = Locale(identifier: "en_GB")
    let friday = ISO8601DateFormatter().date(from: "2026-12-25T22:30:00Z")!
    func said(_ row: [String: Any], _ now: Date) -> String? {
        ComingUp(row)?.line(now: now, calendar: calendar, locale: british)
    }
    let whats: [([String: Any], String)] = [
        (["command": "on"], panel(".on")), (["command": "off"], panel(".off")),
        (["command": "mute"], panel(".mute")), (["command": "unmute"], panel(".unmute")),
        (["command": "play"], panel(".play")), (["command": "pause"], panel(".pause")), (["command": "stop"], panel(".stop")),
        (["command": "vol", "level": 0], panel(".vol", "0")), (["command": "app", "app": "Netflix"], panel(".app", "Netflix")),
        (["command": "wait-tv", "level": 60], panel(".wait-tv")), (["command": "message"], panel(".message")),
        (["scene": "movie"], panel(".scene", "movie")), (["command": "newer"], "newer"),
    ]
    for (row, what) in whats {
        var row = row
        row["at"] = "2026-12-25T23:00:00Z"
        let want = panel("", what, "23:00")
        check(said(row, friday) == want, "ComingUp says \(want) (got \(String(describing: said(row, friday))))")
    }
    let days: [(String, String)] = [
        ("2026-12-26T08:05:00Z", panel(".tomorrow", "08:05")),
        ("2026-12-26T00:30:00+01:00", "23:30"),  // the time zone is the Mac's, not the schedule's
        ("2026-12-27T23:00:00Z", panel(".onDay", panel(".day.0"), "23:00")),
        ("2026-12-28T23:00:00Z", panel(".onDay", panel(".day.1"), "23:00")),
        ("2026-12-29T23:00:00Z", panel(".onDay", panel(".day.2"), "23:00")),
        ("2026-12-30T23:00:00Z", panel(".onDay", panel(".day.3"), "23:00")),
        ("2026-12-31T23:00:00Z", panel(".onDay", panel(".day.4"), "23:00")),
        ("2027-01-01T23:00:00Z", panel(".onDay", panel(".day.5"), "23:00")),
        ("2027-01-02T23:00:00Z", panel(".onDay", panel(".day.6"), "23:00")),
    ]
    for (at, time) in days {
        let want = panel("", panel(".off"), time), got = said(["at": at, "command": "off"], friday)
        check(got == want, "ComingUp says \(want) (got \(String(describing: got)))")
    }
    // The clocks go forward that night: 23 hours on is still tomorrow
    let spring = ISO8601DateFormatter().date(from: "2027-03-27T23:00:00Z")!
    check(said(["at": "2027-03-28T21:30:00Z", "command": "off"], spring) == panel("", panel(".off"), panel(".tomorrow", "22:30")),
          "ComingUp counts days by the calendar")
    for none in [[:], ["at": "soon", "command": "off"], ["at": "2026-12-25T23:00:00Z"]] as [[String: Any]] {
        check(ComingUp(none) == nil, "ComingUp: nothing to say for \(none)")
    }
} catch {
    check(false, "the panel's words: \(error)")
}

// ActionError: an action's failure is said until the next action, or for 8 s; nothing else clears it (#303)
progress.begin("ActionError expiry and reset")
do {
    let t0 = Date()
    var e = ActionError()
    check(e.shown(at: t0) == "", "ActionError: nothing to say at first")
    e.failed("beam: no app com.example.app on living", at: t0)
    check(e.shown(at: t0.addingTimeInterval(1)) == "beam: no app com.example.app on living",
          "ActionError: said a second later (got \(e.shown(at: t0.addingTimeInterval(1)).debugDescription))")
    check(e.shown(at: t0.addingTimeInterval(7.9)) != "", "ActionError: still said at 7.9 s")
    check(e.shown(at: t0.addingTimeInterval(8.1)) == "", "ActionError: gone after 8 s")
    e.failed("again", at: t0)
    e.clear()
    check(e.shown(at: t0) == "", "ActionError: the next action clears it")
}

// LineProcess: stderr's lines as they come, to onErrLine, and its last to onExit (#305)
progress.begin("LineProcess live stderr")
do {
    let seen = Seen(), errs = Seen()
    let p = LineProcess(onLine: { seen.lines.append($0) }, onErrLine: { errs.lines.append($0) },
                        onExit: { seen.exit = ($0, $1) })
    p.start("sh", ["-c", "echo 'cectv pipe: key: no such key' >&2; echo a; printf 'last' >&2"])
    check(await eventually(5) { seen.exit != nil }, "LineProcess onErrLine: onExit comes")
    check(errs.lines == ["cectv pipe: key: no such key"], "LineProcess: stderr's whole lines, as they come (got \(errs.lines))")
    check(seen.lines == ["a"] && seen.exit?.1 == "last", "LineProcess: stdout and stderr's last line as before (got \(seen.lines), \(String(describing: seen.exit)))")
}

// pipeRefusal: what a pipe says when the TV refuses a command, and nothing else (#305)
progress.begin("Pipe refusal parsing")
for (line, want) in [("cectv pipe: key: unknown key 'x'", "unknown key 'x'"),
                     ("androidtv pipe: move: could not convert string to float: 'x'", "could not convert string to float: 'x'"),
                     ("beam: something else", nil), ("warning: a note: here", nil), ("lgtv pipe: key", nil)] as [(String, String?)] {
    check(pipeRefusal(line) == want, "pipeRefusal(\(line.debugDescription)) is \(String(describing: want)) (got \(String(describing: pipeRefusal(line))))")
}

progress.begin("scratch cleanup")
try? FileManager.default.removeItem(atPath: logHome)
report(failures == 0 ? "all passed" : "\(failures) failed")
exit(failures == 0 ? 0 : 1)
