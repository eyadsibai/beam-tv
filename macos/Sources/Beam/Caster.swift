import AppKit
import Foundation

struct Video: Identifiable, Hashable {
    /// A file's path, or a library item's `library:<name>:<id>`: what `cast play` takes
    let path: String
    let name: String
    let folder: String
    let size: Double
    let position: Double
    var thumb: String
    /// From a Jellyfin or Plex library (`beam library`), not a file here
    var library = false
    var episode = false
    var duration: Double = 0
    var id: String { path }

    /// "Holiday.mkv" shows as "Holiday"; a library item's title stays as it is
    var title: String {
        library ? name : name.replacingOccurrences(of: #"\.[A-Za-z0-9]{2,4}$"#, with: "", options: .regularExpression)
    }

    /// A `beam library search --json` row
    init(libraryRow r: [String: Any]) {
        let isEpisode = r.str("type") == "episode"
        var place = ""
        if isEpisode, r["season"] is NSNumber, r["episode"] is NSNumber {
            place = "S\(Int(r.num("season"))) E\(Int(r.num("episode")))"
        } else if r.num("year") > 0 {
            place = String(Int(r.num("year")))
        }
        let show = r.str("show")
        self.init(path: r.str("src"), name: isEpisode && !show.isEmpty ? "\(show) · \(r.str("title"))" : r.str("title"),
                  folder: place, size: 0, position: r.num("position"), thumb: r.str("thumb"),
                  library: true, episode: isEpisode, duration: r.num("duration"))
    }

    init(path: String, name: String, folder: String, size: Double, position: Double, thumb: String,
         library: Bool = false, episode: Bool = false, duration: Double = 0) {
        self.path = path
        self.name = name
        self.folder = folder
        self.size = size
        self.position = position
        self.thumb = thumb
        self.library = library
        self.episode = episode
        self.duration = duration
    }
}

/// One TV in a broadcast, as `cast watch` lists it
struct GroupTV: Hashable {
    let name: String
    let state: String
    let message: String
}

/// The caster's state (`cast watch`), the video library (`cast videos`) and its
/// thumbnails (`cast thumbs`), and the cast commands.
@MainActor
final class Caster: ObservableObject {
    private let store: Store

    init(store: Store) { self.store = store }

    @Published var state = "idle"
    /// The queue only waits, paused, for someone to go on with it: no TV has its video yet
    @Published var waiting = false
    @Published var title = ""
    @Published var src = ""
    @Published var position: Double = 0
    @Published var duration: Double = 0
    @Published var queue: [String] = []
    @Published var index = -1
    @Published var videos: [Video] = []
    @Published var error = ""
    /// A broadcast: the TVs picked to play on at once (`cast play --to`/`--all`); none, the
    /// current TV. It plays one video from this Mac or a link: no queue, folder or library.
    @Published var castTo: [String] = []
    /// The TVs a video can go to (not one over HDMI-CEC): all of them is `--all`
    var castable: [String] = []
    /// Each TV in the broadcast playing, if one is
    @Published var group: [GroupTV] = []
    var broadcasting: Bool { !castTo.isEmpty && source.isEmpty }
    private var broadcastArgs: [String] {
        guard broadcasting else { return [] }
        return Set(castTo) == Set(castable) ? ["--all"] : ["--to", castTo.joined(separator: ",")]
    }
    @Published var ytStatus = ""            // a YouTube link starting on the TV
    private var youtube: LineProcess?
    private var ytRun = 0
    /// Jellyfin and Plex libraries (`beam library`): their names, the one shown ("" for this
    /// Mac's videos), and what it last answered
    @Published var libraries: [String] = []
    @Published var source = "" {
        didSet {  // a search still running for the last source mustn't fill this one
            guard source != oldValue else { return }
            libAsked += 1
            libItems = []
            libError = ""
            libBusy = false
            libQuery = nil
            libPending = nil
        }
    }
    @Published var libItems: [Video] = [] {
        didSet { for v in libItems { libSeen[v.path] = v } }
    }
    /// Every library row shown, by path: what's playing keeps its thumbnail after it leaves the results
    private(set) var libSeen: [String: Video] = [:]
    @Published var libBusy = false
    @Published var libError = ""
    /// The query libItems answer ("" for what's recent); nil until one has
    @Published var libQuery: String?
    /// Why `beam library list` failed, last time; the list it had before stays
    @Published var libListError = ""
    private var libAsked = 0
    /// The source and query of the search running, so asking again for the same one waits for it
    private var libPending: String?

    var active: Bool { ["preparing", "starting", "playing", "paused"].contains(state) }
    var playing: Bool { state == "playing" }
    /// The caster refuses a jump in a video that only waits to start
    var canSeek: Bool { active && !waiting }

    private var watcher: LineProcess?
    private var thumbs: LineProcess?
    private var watchers = 0

    func watch(_ on: Bool) {
        watchers += on ? 1 : -1
        if watchers > 0, watcher == nil {
            let w = LineProcess(onLine: { [weak self] line in self?.take(line) },
                                onExit: { [weak self] _, _ in self?.watcher = nil })
            watcher = w
            w.start("cast", ["watch"])
        } else if watchers <= 0 {
            watchers = 0
            watcher?.stop()
            watcher = nil
            thumbs?.stop()
        }
    }

    private func take(_ line: String) {
        guard let s = JSON.object(line) else { return }
        state = s.str("state").isEmpty ? "idle" : s.str("state")
        waiting = s.bool("waiting")  // an older service doesn't say
        title = s.str("title")
        src = s.str("src")
        position = s.num("position")
        duration = s.num("duration")
        index = Int(s.num("index"))
        queue = s.list("queue").map { $0.str("title") }
        error = state == "error" ? s.str("error") : ""
        group = s.list("group").map { GroupTV(name: $0.str("name"), state: $0.str("state"), message: $0.str("message")) }
    }

    func loadVideos() {
        Task {
            let r = await Shell.run("cast", ["videos"], timeout: 60)
            guard r.ok else { error = r.reason; return }
            videos = JSON.array(r.out).map {
                Video(path: $0.str("path"), name: $0.str("name"), folder: $0.str("folder"),
                      size: $0.num("size"), position: $0.num("position"), thumb: $0.str("thumb"))
            }
            if videos.contains(where: { $0.thumb.isEmpty }) { makeThumbs() }
        }
    }

    func loadLibraries() {
        Task {
            let r = await Shell.run("beam", ["library", "list", "--json"], timeout: 30)
            guard r.ok else {  // not an empty list: keep what we had, and say so
                libListError = r.reason.replacingOccurrences(of: "beam: ", with: "")
                return
            }
            libListError = ""
            libraries = JSON.array(r.out).map { $0.str("name") }.filter { !$0.isEmpty }
            if !source.isEmpty, !libraries.contains(source) { source = "" }
        }
    }

    /// What was added last to the library shown, or what matches `query` there; the server searches.
    func searchLibrary(_ query: String) {
        guard !source.isEmpty else { return }
        let q = query.trimmingCharacters(in: .whitespaces)
        let key = "\(source)\n\(q)"
        if libBusy, libPending == key { return }  // already asking for just this: its answer will do
        libPending = key
        libAsked += 1
        let asked = libAsked, name = source
        // A search goes on stdin, never in the arguments, which any program on the Mac can read
        let args = q.isEmpty ? ["library", "recent", "--json", "--library", name]
                             : ["library", "search", "--json", "--library", name, "--stdin"]
        libBusy = true
        Task {
            let r = await Shell.run("beam", args, timeout: 60, input: q.isEmpty ? nil : q + "\n")
            guard asked == libAsked, name == source else { return }  // a newer search took over
            libBusy = false
            libPending = nil
            libQuery = q
            if r.ok {
                libItems = JSON.array(r.out).map { Video(libraryRow: $0) }
                libError = ""
            } else {
                libItems = []
                libError = r.reason.replacingOccurrences(of: "beam: ", with: "")
            }
        }
    }

    private func makeThumbs() {
        guard thumbs?.running != true else { return }
        let t = LineProcess(onLine: { [weak self] line in
            guard let self, let m = JSON.object(line) else { return }
            if let i = self.videos.firstIndex(where: { $0.path == m.str("path") }) {
                self.videos[i].thumb = m.str("thumb")
            }
        })
        thumbs = t
        t.start("cast", ["thumbs"])
    }

    func command(_ args: [String], input: String? = nil) {
        store.newAction()
        Task {
            let r = await Shell.run("cast", args, timeout: 120, input: input)
            if !r.ok { error = r.reason }
        }
    }

    /// `cast play|add` with files, folders or links: they go on its stdin, one a
    /// line, never in its arguments, which any program on the Mac can read.
    func cast(_ args: [String], _ targets: [String]) {
        guard !targets.isEmpty else { return }
        // One a line: a name with a line break in it would become two
        // (by scalar: "\r\n" is one Character, which contains("\n") wouldn't find)
        if targets.contains(where: { path in path.unicodeScalars.contains { $0 == "\n" || $0 == "\r" } }) {
            store.newAction()
            error = "A file name with a line break in it can't be cast from here; use rimokon cast in Terminal"
            return
        }
        command(args + ["--stdin"], input: targets.joined(separator: "\n") + "\n")
    }

    /// A YouTube link: the video plays in the TV's YouTube app (on stdin, never in the
    /// arguments). How it goes shows in ytStatus: the TV turning on, "pick an account". A newer
    /// one stops it, and its end is then ignored, so it can't overwrite the newer one's status.
    func playYouTube(_ link: String) {
        store.newAction()
        error = ""
        ytStatus = "Starting it on the TV…"
        ytRun += 1
        let run = ytRun
        let p = LineProcess(onLine: { [weak self] line in
            guard let self, run == self.ytRun else { return }
            if line.contains("turning it on") {
                self.ytStatus = "The TV is off: turning it on, then starting the video…"
            } else if line.contains("who's watching") {
                self.ytStatus = "Waiting for YouTube on the TV: if it asks who's watching, pick an account"
            }
        }, onExit: { [weak self] code, reason in
            guard let self, run == self.ytRun else { return }
            self.ytStatus = ""
            if code != 0 { self.error = reason.isEmpty ? "Couldn't start the video" : reason }
        })
        youtube?.stop()
        youtube = p
        p.start("beam", ["tv", "youtube", "--stdin"], input: link + "\n")
    }

    /// fromStart: whatever is remembered of it.
    func play(_ video: Video, folder: Bool = false, fromStart: Bool = false) {
        cast((folder && !broadcasting ? ["play", "--folder"] : ["play"]) + (fromStart ? ["--from-start"] : []) + broadcastArgs, [video.path])
    }

    func playLink(_ link: String) { cast(["play"] + broadcastArgs, [link]) }

    func add(_ video: Video) {
        guard !broadcasting else { return }  // a broadcast has no queue
        cast(["add"], [video.path])
    }

    func openFiles() {
        let panel = NSOpenPanel()
        // A broadcast plays one video: the panel picks one file, not a folder
        panel.allowsMultipleSelection = !broadcasting
        panel.canChooseDirectories = !broadcasting
        panel.message = broadcasting ? "Choose a video to play on the TVs picked" : "Choose videos to play on the TV"
        bringForward()
        if panel.runModal() == .OK {
            cast(["play"] + broadcastArgs, panel.urls.map(\.path))
        }
    }

    static func time(_ secs: Double) -> String {
        let s = Int(max(0, secs))
        let h = s / 3600, m = s / 60 % 60, sec = s % 60
        return h > 0 ? String(format: "%d:%02d:%02d", h, m, sec) : String(format: "%d:%02d", m, sec)
    }

    static func size(_ bytes: Double) -> String {
        ByteCountFormatter.string(fromByteCount: Int64(bytes), countStyle: .file)
    }
}
