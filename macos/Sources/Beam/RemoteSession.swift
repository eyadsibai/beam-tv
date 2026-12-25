import Foundation
import CoreFoundation

struct YouTubeResult: Identifiable, Hashable {
    let id: String
    let title: String
    let channel: String
}

/// JSONSerialization bridges both numbers and booleans as NSNumber, so
/// distinguish their actual types before applying the TV's audio event.
struct TVPipeVolume {
    let level: Double
    let muted: Bool

    init?(_ m: [String: Any]) {
        guard let volume = m["volume"] as? NSNumber, CFGetTypeID(volume) != CFBooleanGetTypeID(),
              let mute = m["muted"] as? NSNumber, CFGetTypeID(mute) == CFBooleanGetTypeID() else { return nil }
        let number = volume.doubleValue
        guard number.isFinite, (0...100).contains(number), number.rounded() == number else { return nil }
        level = number
        muted = mute.boolValue
    }
}

/// The remote's connection to the TV: one `beam tv pipe` held open while the
/// window is, so pointer moves don't start a process each. Lines in are keys,
/// pointer moves and text; lines out say whether it's ready, what plays and the TV's audio.
@MainActor
final class RemoteSession: ObservableObject {
    @Published var connected = false
    @Published var tvKeyboard = false
    @Published private(set) var typingNeedsFreshStart = false
    /// Whether the TV acts on Info: the pipe's ready line says "info": false for one that has
    /// nothing for it (HDMI-CEC), and the key greys out
    @Published var tvInfo = true
    /// What the pipe said last about a command the TV refused, while it went on, for a while
    @Published var keyError = ""
    private var keyErrorClear: Timer?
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
    private var youtube: LineProcess?
    private var linkRun = 0                 // the current video or link: older ones' ends are ignored
    /// The TV's kind (beam status's backend), from the view: whether it has a YouTube app
    var tvKind = ""
    weak var store: Store?
    weak var menuStore: Store?
    private var pendingX: Double = 0
    private var pendingY: Double = 0
    private var flush: Timer?
    private var sentText = ""
    private var wanted = false
    // Whether to wake the TV is decided once per opening, on its first power report. After
    // that a TV turned off with the remote open stays off, and isn't woken again and again.
    private var wakeDecided = false

    private var targetTVID = ""
    private var audioTarget: TVAudioTarget?
    private var pipeTVID = ""
    private var targetProtocol = false
    private(set) var pipeReady = false
    private var lastRebindTarget: TVAudioTarget?
    private var wakeOnOpen = true
    private func tvArgs(_ words: [String]) -> [String] { pinned(words, to: targetTVID) }
    private func pipeArgs(_ words: [String]) -> [String] { pinned(words, to: pipeTVID) }

    private var canSend: Bool {
        !targetProtocol || (wanted && pipeReady && audioTarget != nil && store?.tvAudioTarget == audioTarget)
    }

    private func updateControlReadiness() {
        connected = wanted && pipeReady && canSend
        if connected { error = "" }
        else if pipeReady && targetProtocol { error = "Can't verify the TV connection. Check the address." }
    }

    func start() {
        wanted = true
        guard pipe == nil || !(pipe?.running ?? false) else { return }
        if targetProtocol { discardLGInput() }
        pipe?.stop()
        flush?.invalidate()
        connected = false
        pipeReady = false
        targetTVID = store?.boundTVID ?? ""
        audioTarget = nil
        targetProtocol = store?.tvKind == "lg"
        if targetProtocol && store?.pipeTargetSupported != true {
            error = "Update Rimokon to verify this LG remote connection."
            return
        }
        pipeTVID = targetProtocol ? (store?.tvID ?? targetTVID) : targetTVID
        wakeOnOpen = store?.mayWakeOnPipeOpen ?? true
        let p = LineProcess(onLine: { [weak self] line in self?.take(line) },
                            onErrLine: { [weak self] line in self?.refused(line) },
                            onExit: { [weak self] code, reason in self?.ended(code, reason) })
        pipe = p
        var args = ["tv", "pipe"]
        if targetProtocol {
            args.append("--target")
            if wakeOnOpen && !wakeDecided, let token = store?.wakeTarget, !token.isEmpty {
                args += ["--wake-on-open", "--wake-target=" + token]
            }
        }
        p.start("beam", pipeArgs(args), stdin: true)
        guard p.running else { return }
        flush = Timer.scheduledTimer(withTimeInterval: 0.03, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.flushPointer() }
        }
    }

    func stop() {
        if targetProtocol { discardLGInput() }
        wanted = false
        flush?.invalidate()
        flush = nil
        pipe?.stop()
        pipe = nil
        pipeReady = false
        audioTarget = nil
        lastRebindTarget = nil
        wakeDecided = false
        search?.stop()
        connected = false
    }

    /// The Store only publishes an endpoint sampled from a real status connection.
    /// Replace the old pipe after a confirmed receiver change, without waking it
    /// or replaying writes from the old connection.
    func rebindAudio(to target: TVAudioTarget?) {
        guard targetProtocol else { return }
        updateControlReadiness()
        if !canSend { discardLGInput() }
        guard wanted, let target, let audioTarget else { return }
        if target == audioTarget { lastRebindTarget = nil; return }
        guard target != lastRebindTarget else { return }
        lastRebindTarget = target
        playingTitle = ""
        pipe?.stop()
        pipe = nil
        wakeDecided = true
        start()
    }

    private func discardLGInput() {
        if tvKeyboard || !sentText.isEmpty { typingNeedsFreshStart = true }
        sentText = ""
        tvKeyboard = false
        pendingX = 0
        pendingY = 0
    }

    private func take(_ line: String) {
        guard let m = JSON.object(line) else { return }
        if targetProtocol, let target = m["target"] as? [String: Any],
           target.str("id") == pipeTVID, !target.str("endpoint").isEmpty {
            let connectedTarget = TVAudioTarget(id: target.str("id"), endpoint: target.str("endpoint"))
            audioTarget = connectedTarget
            if store?.tvAudioTarget != connectedTarget { store?.refresh(reconcile: true) }
            else { lastRebindTarget = nil }
            if menuStore !== store, menuStore?.speakerMode == false, menuStore?.tvID == connectedTarget.id,
               menuStore?.tvAudioTarget != connectedTarget { menuStore?.refresh(reconcile: true) }
        }
        if m["ready"] != nil {
            pipeReady = true
            updateControlReadiness()
            padKind = m.str("pad").isEmpty ? "pointer" : m.str("pad")
            tvInfo = (m["info"] as? Bool) != false
        }
        if let power = m["power"] as? String, !wakeDecided {
            wakeDecided = true
            // With Quick Start+ an off TV still answers; opening the remote wakes it. In
            // Screen Off the TV is on with its panel dark (#131): that stays as it is
            if !targetProtocol && wakeOnOpen && power != "Active" && power != "Screen Off" {
                Shell.fire("beam", pipeArgs(["tv", "on"]))
                pipe?.write("wake")
            }
        }
        if let k = m["keyboard"] as? Bool { tvKeyboard = k }
        if wanted && pipeReady, let target = audioTarget, let event = TVPipeVolume(m) {
            store?.applyTVVolume(event, from: target)
            if menuStore !== store { menuStore?.applyTVVolume(event, from: target) }
        }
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

    /// A command the TV refused, said on stderr as the pipe goes on: "<tool> pipe: key: <why>"
    private func refused(_ line: String) {
        guard let why = pipeRefusal(line) else { return }
        keyError = why
        keyErrorClear?.invalidate()
        keyErrorClear = Timer.scheduledTimer(withTimeInterval: 5, repeats: false) { [weak self] _ in
            Task { @MainActor in self?.keyError = "" }
        }
    }

    static func clock(_ secs: Int) -> String {
        let h = secs / 3600, m = secs / 60 % 60, s = secs % 60
        return h > 0 ? String(format: "%d:%02d:%02d", h, m, s) : String(format: "%d:%02d", m, s)
    }

    private func ended(_ code: Int32, _ reason: String) {
        if targetProtocol { discardLGInput() }
        connected = false
        pipeReady = false
        audioTarget = nil
        flush?.invalidate()
        flush = nil
        tvInfo = true
        keyError = ""
        if code != 0 && wanted { error = reason.isEmpty ? "Lost the TV" : reason }
    }

    func send(_ line: String) {
        guard canSend else { return }
        store?.newAction()
        pipe?.write(line)
    }

    func key(_ name: String) {
        guard canSend else { return }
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
        guard canSend else { return }
        key(paused ? "PLAY" : "PAUSE")
        light("PLAYPAUSE")
        paused.toggle()
    }

    // MARK: pointer

    /// Slow drags move about 1:1 for small targets; fast flicks cross the screen.
    func move(dx: Double, dy: Double, pxPerMs: Double) {
        guard canSend else { return }
        let gain = speed * (0.9 + 2.4 * min(pxPerMs, 1.5))
        pendingX += dx * gain
        pendingY += dy * gain
    }

    private func flushPointer() {
        guard canSend else { pendingX = 0; pendingY = 0; return }
        let dx = pendingX.rounded(.towardZero), dy = pendingY.rounded(.towardZero)
        if dx != 0 || dy != 0 {
            pipe?.write("move \(Int(dx)) \(Int(dy))")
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
        guard !typingNeedsFreshStart else { return }
        guard canSend else {
            if !text.isEmpty || !sentText.isEmpty { typingNeedsFreshStart = true }
            sentText = ""
            return
        }
        let common = zip(sentText, text).prefix { $0 == $1 }.count
        let removed = sentText.count - common
        let added = String(text.dropFirst(common))
        if removed > 0 { send("del \(removed)") }
        if !added.isEmpty { send("text \(added)") }
        sentText = text
    }

    func resetText() { sentText = ""; typingNeedsFreshStart = false }

    // MARK: YouTube

    func searchYouTube(_ query: String) {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { return }
        // A link isn't searched for (yt-dlp would find junk): it plays
        if PastedLink.kind(q) != .notLink { playLink(q); return }
        store?.newAction()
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
        s.start("beam", tvArgs(["tv", "ytsearch", "--stdin"]), input: q + "\n")  // not in the arguments: see Shell.run
    }

    /// The TV's own YouTube app searches, and its results fill the TV's screen, to pick with
    /// the arrows (an LG TV: `beam youtube search --on-tv`).
    func searchYouTubeOnTV(_ query: String) {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { return }
        store?.newAction()
        search?.stop()
        ytResults = []
        ytStatus = "Searching in the TV's YouTube app…"
        Task {
            // Up to about 140 s: waking the TV, YouTube starting and settling
            let r = await Shell.run("beam", tvArgs(["youtube", "search", "--on-tv", "--stdin"]), timeout: 180, input: q + "\n")
            // Its last line says how it went: shown, the viewer left YouTube, or not known
            let said = r.out.split(separator: "\n").last.map(String.init) ?? ""
            ytStatus = !r.ok ? r.reason
                : said.contains("wasn't sent again") ? "You left YouTube on the TV, so the search wasn't sent"
                : said.contains("didn't say what's on screen") ? "Asked YouTube on the TV to search; check the TV"
                : "The results are on the TV: pick one with the arrows"
        }
    }

    func playYouTube(_ id: String) {
        ytResults = []
        startYouTube(id, status: "Starting it on the TV…")
    }

    /// `beam tv youtube`, showing what holds it up as it comes (the TV turning on, "pick an
    /// account"). A newer one stops it; anything newer makes its end ignored, so an older run
    /// can't overwrite a newer status.
    private func startYouTube(_ input: String, status: String) {
        store?.newAction()
        linkRun += 1
        let run = linkRun
        ytStatus = status
        let p = LineProcess(onLine: { [weak self] line in
            guard let self, run == self.linkRun else { return }
            if line.contains("turning it on") {
                self.ytStatus = "The TV is off: turning it on, then starting the video…"
            } else if line.contains("who's watching") {
                self.ytStatus = "Waiting for YouTube on the TV: if it asks who's watching, pick an account"
            }
        }, onExit: { [weak self] code, reason in
            guard let self, run == self.linkRun else { return }
            self.ytStatus = code == 0 ? "" : (reason.isEmpty ? "Couldn't start the video" : reason)
        })
        youtube?.stop()
        youtube = p
        p.start("beam", tvArgs(["tv", "youtube", "--stdin"]), input: input + "\n")  // not in the arguments: see Shell.run
    }

    /// A pasted link: a YouTube video in the TV's YouTube app (where the TV has one: tvKind),
    /// any other link cast. It goes on stdin, never in the arguments: a link may carry a token.
    func playLink(_ text: String) {
        let link = text.trimmingCharacters(in: .whitespacesAndNewlines)
        search?.stop()
        ytResults = []
        switch PastedLink.kind(link) {
        case .notLink:
            return
        case .youtubeNoVideo:
            store?.newAction()
            linkRun += 1   // what an older run says now would hide why
            ytStatus = PastedLink.noVideo(link)
        case .youtube where PastedLink.hasYouTubeApp(tvKind):
            startYouTube(link, status: "Starting it on the TV…")
        default:
            store?.newAction()
            linkRun += 1
            let run = linkRun
            ytStatus = "Casting the link…"
            Task {
                let target = tvArgs(["cast", "play", "--stdin"])
                let r: Shell.Result
                if target.first == "-t" {
                    r = await Shell.run("beam", target, timeout: 120, input: link + "\n")
                } else {
                    r = await Shell.run("cast", ["play", "--stdin"], timeout: 120, input: link + "\n")
                }
                guard run == linkRun else { return }   // a newer link or video since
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
