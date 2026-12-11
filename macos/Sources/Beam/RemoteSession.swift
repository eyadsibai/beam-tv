import Foundation

struct YouTubeResult: Identifiable, Hashable {
    let id: String
    let title: String
    let channel: String
}

/// The remote's connection to the TV: one `beam tv pipe` held open while the
/// window is, so pointer moves don't start a process each. Lines in are keys,
/// pointer moves and text; lines out say whether it's ready and what plays.
@MainActor
final class RemoteSession: ObservableObject {
    @Published var connected = false
    @Published var tvKeyboard = false
    @Published var error = ""
    @Published var playingTitle = ""
    /// "pointer": the touchpad moves the TV's pointer (LG). "dpad": a TV without one (Android
    /// TV), where `beam tv pipe` turns swipes into arrow keys, a click into OK, scrolling into rows.
    @Published var padKind = "pointer"
    @Published var paused = false
    @Published var lit = ""                 // the key that lights up for a moment
    @Published var speed: Double = 1
    @Published var ytResults: [YouTubeResult] = []
    @Published var ytStatus = ""

    let speeds: [Double] = [0.6, 1, 1.5, 2.2, 3]
    private var pipe: LineProcess?
    private var search: LineProcess?
    private var pendingX: Double = 0
    private var pendingY: Double = 0
    private var flush: Timer?
    private var sentText = ""
    private var wanted = false
    // Whether to wake the TV is decided once per opening, on its first power report. After
    // that a TV turned off with the remote open stays off, and isn't woken again and again.
    private var wakeDecided = false

    func start() {
        wanted = true
        guard pipe == nil || !(pipe?.running ?? false) else { return }
        let p = LineProcess(onLine: { [weak self] line in self?.take(line) },
                            onExit: { [weak self] code, reason in self?.ended(code, reason) })
        pipe = p
        p.start("beam", ["tv", "pipe"], stdin: true)
        flush = Timer.scheduledTimer(withTimeInterval: 0.03, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.flushPointer() }
        }
    }

    func stop() {
        wanted = false
        flush?.invalidate()
        flush = nil
        pipe?.stop()
        pipe = nil
        wakeDecided = false
        search?.stop()
        connected = false
    }

    private func take(_ line: String) {
        guard let m = JSON.object(line) else { return }
        if m["ready"] != nil {
            connected = true
            error = ""
            padKind = m.str("pad").isEmpty ? "pointer" : m.str("pad")
        }
        if let power = m["power"] as? String, !wakeDecided {
            wakeDecided = true
            // With Quick Start+ an off TV still answers; opening the remote wakes it
            if power != "Active" {
                Shell.fire("beam", ["tv", "on"])
                send("wake")
            }
        }
        if let k = m["keyboard"] as? Bool { tvKeyboard = k }
        if let playing = m["playing"] as? [String: Any] {
            var parts = [playing.str("title").isEmpty ? playing.str("app") : playing.str("title"), playing.str("channel")]
            // No length to draw a bar against (Android TV's media sessions don't say): where it is
            let position = (playing["position"] as? NSNumber)?.intValue ?? 0
            let duration = (playing["duration"] as? NSNumber)?.intValue ?? 0
            if duration == 0 && position > 0 { parts.append(RemoteSession.clock(position)) }
            playingTitle = parts.filter { !$0.isEmpty }.joined(separator: " · ")
            paused = playing.str("state") == "paused"
        } else if m.keys.contains("playing") {
            playingTitle = ""
        }
    }

    static func clock(_ secs: Int) -> String {
        let h = secs / 3600, m = secs / 60 % 60, s = secs % 60
        return h > 0 ? String(format: "%d:%02d:%02d", h, m, s) : String(format: "%d:%02d", m, s)
    }

    private func ended(_ code: Int32, _ reason: String) {
        connected = false
        if code != 0 && wanted { error = reason.isEmpty ? "Lost the TV" : reason }
    }

    func send(_ line: String) { pipe?.write(line) }

    func key(_ name: String) {
        light(name)
        send("key \(name)")
    }

    func light(_ name: String) {
        lit = name
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.16) { [weak self] in
            if self?.lit == name { self?.lit = "" }
        }
    }

    func playPause() {
        key(paused ? "PLAY" : "PAUSE")
        light("PLAYPAUSE")
        paused.toggle()
    }

    // MARK: pointer

    /// Slow drags move about 1:1 for small targets; fast flicks cross the screen.
    func move(dx: Double, dy: Double, pxPerMs: Double) {
        let gain = speed * (0.9 + 2.4 * min(pxPerMs, 1.5))
        pendingX += dx * gain
        pendingY += dy * gain
    }

    private func flushPointer() {
        let dx = pendingX.rounded(.towardZero), dy = pendingY.rounded(.towardZero)
        if dx != 0 || dy != 0 {
            send("move \(Int(dx)) \(Int(dy))")
            pendingX -= dx
            pendingY -= dy
        }
    }

    func click() { send("click") }
    func scroll(_ steps: Int) { if steps != 0 { send("scroll \(steps)") } }

    func stepSpeed(_ dir: Int) {
        let i = speeds.firstIndex(of: speed) ?? 1
        speed = speeds[max(0, min(speeds.count - 1, i + dir))]
    }

    // MARK: typing

    /// The text box types on the TV as it changes: deletions, then what was added.
    func syncText(_ text: String) {
        let common = zip(sentText, text).prefix { $0 == $1 }.count
        let removed = sentText.count - common
        let added = String(text.dropFirst(common))
        if removed > 0 { send("del \(removed)") }
        if !added.isEmpty { send("text \(added)") }
        sentText = text
    }

    func resetText() { sentText = "" }

    // MARK: YouTube

    func searchYouTube(_ query: String) {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { return }
        // A link isn't searched for (yt-dlp would find junk): it plays
        if PastedLink.kind(q) != .notLink { playLink(q); return }
        ytResults = []
        ytStatus = "Searching YouTube…"
        search?.stop()
        let s = LineProcess(onLine: { [weak self] line in
            guard let self, let m = JSON.object(line), !m.str("id").isEmpty else { return }
            self.ytResults.append(YouTubeResult(id: m.str("id"), title: m.str("title"), channel: m.str("channel")))
            self.ytStatus = ""
        }, onExit: { [weak self] code, reason in
            guard let self else { return }
            if code != 0 { self.ytStatus = reason.isEmpty ? "The search failed" : reason }
            else if self.ytResults.isEmpty { self.ytStatus = "Nothing found" }
        })
        search = s
        s.start("beam", ["tv", "ytsearch", "--stdin"], input: q + "\n")  // not in the arguments: see Shell.run
    }

    func playYouTube(_ id: String) {
        ytResults = []
        ytStatus = "Starting it on the TV…"
        Task {
            let r = await Shell.run("beam", ["tv", "youtube", "--stdin"], timeout: 120, input: id + "\n")
            ytStatus = r.ok ? "" : r.reason
        }
    }

    /// A pasted link: a YouTube video in the TV's YouTube app (where the TV has one), any other
    /// link cast. It goes on stdin, never in the arguments: a link may carry a token.
    func playLink(_ text: String, youTubeApp: Bool = true) {
        let link = text.trimmingCharacters(in: .whitespacesAndNewlines)
        search?.stop()
        ytResults = []
        switch PastedLink.kind(link) {
        case .notLink:
            return
        case .youtubeNoVideo:
            ytStatus = PastedLink.noVideo
        case .youtube where youTubeApp:
            ytStatus = "Starting it on the TV…"
            Task {
                let r = await Shell.run("beam", ["tv", "youtube", "--stdin"], timeout: 120, input: link + "\n")
                ytStatus = r.ok ? "" : r.reason
            }
        default:
            ytStatus = "Casting the link…"
            Task {
                let r = await Shell.run("cast", ["play", "--stdin"], timeout: 120, input: link + "\n")
                ytStatus = r.ok ? "" : r.reason
            }
        }
    }

    func clearYouTube() {
        search?.stop()
        ytResults = []
        ytStatus = ""
    }
}
