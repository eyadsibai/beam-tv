import Foundation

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
