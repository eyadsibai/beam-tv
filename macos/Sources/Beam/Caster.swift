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
    var container = false
    var dlna = false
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
        self.init(path: r.str("type") == "container" ? r.str("id") : r.str("src"), name: isEpisode && !show.isEmpty ? "\(show) · \(r.str("title"))" : r.str("title"),
                  folder: place, size: 0, position: r.num("position"), thumb: r.str("thumb"),
                  library: true, episode: isEpisode, duration: r.num("duration"))
        container = r.str("type") == "container"
        dlna = r.str("server") == "dlna"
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

/// The caster's state (`cast watch`), the video library (`cast videos`) and its
/// thumbnails (`cast thumbs`), and the cast commands.
@MainActor
final class Caster: ObservableObject {
    private let store: Store

    init(store: Store) { self.store = store }

    /// What the caster said last
    @Published private(set) var status = CastState()
    var state: String { status.state }
    var title: String { status.title }
    var src: String { status.src }
    var position: Double { status.position }
    var duration: Double { status.duration }
    var queue: [String] { status.queue }
    var index: Int { status.index }
    @Published var videos: [Video] = []
    /// Why something asked for here didn't work (a refused file name, a jump, the videos' list).
    /// It stays until the next thing asked for, or until another cast begins: the caster's lines come
    /// every second while it plays, and its own reason for a failed cast is in status.message.
    @Published var error = ""
    /// A broadcast: the TVs picked to play on at once (`cast play --to`/`--all`); none, the
    /// current TV. It plays one video from this Mac or a link: no queue, folder or library.
    @Published var castTo: [String] = []
    /// The TVs a video can go to (not one over HDMI-CEC): all of them is `--all`
    var castable: [String] = []
    /// Each TV in the broadcast playing, if one is
    var group: [GroupTV] { status.group }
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
    @Published private(set) var directories: Set<String> = []
    private struct SavedPage {
        let previous: [Int]
        let offset: Int
    }
    @Published private(set) var pages: [(id: String, label: String)] = []
    private var parentPages: [SavedPage] = []
    @Published private(set) var nextOffset: Int?
    var browsingDLNA: Bool { directories.contains(source) }

    func openContainer(_ row: Video?) {
        guard !libBusy else { return }
        if let row {
            parentPages.append(SavedPage(previous: pageHistory, offset: pageOffset))
            pages.append((row.path, row.title))
        } else if !pages.isEmpty {
            pages.removeLast()
            if let parent = parentPages.popLast() {
                pageHistory = parent.previous
                pageOffset = parent.offset
                libQuery = nil
                libItems = []
                searchLibrary("")
                return
            }
        }
        loadPage()
    }

    func loadPage(_ offset: Int? = nil) {
        if let n = offset {
            if n >= 0 {
                pageHistory.append(pageOffset)
                pageOffset = n
            } else {
                pageOffset = pageHistory.popLast() ?? 0
            }
        } else {
            pageHistory = []
            pageOffset = 0
        }
        libQuery = nil
        libItems = []
        searchLibrary("")
    }
    private var pageHistory: [Int] = []
    @Published private(set) var pageOffset = 0

    @Published var source = "" {
        didSet {  // a search still running for the last source mustn't fill this one
            guard source != oldValue else { return }
            pages = []
            parentPages = []
            pageHistory = []
            pageOffset = 0
            nextOffset = nil
            libAsked += 1
            libItems = []
            libError = ""
            libBusy = false
            libQuery = nil
            libPending = nil
        }
    }
    @Published var libItems: [Video] = [] {
        didSet { for v in libItems where !v.container && !v.path.isEmpty { libSeen[v.path] = v } }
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

    var active: Bool { status.active }
    var playing: Bool { state == "playing" }
    /// The caster refuses a jump in a video that only waits to start
    var canSeek: Bool { active && !status.waiting && !status.live }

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
        guard let now = CastState(line: line) else { return }
        if now.begins(after: status.state) { error = "" }
        status = now
    }

    func loadVideos() {
        error = ""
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
            let rows = JSON.array(r.out)
            directories = Set(rows.filter { $0.str("kind") == "dlna" }.map { $0.str("name") })
            libraries = rows.map { $0.str("name") }.filter { !$0.isEmpty }
            if !source.isEmpty, !libraries.contains(source) { source = "" }
        }
    }

    /// What was added last to the library shown, or what matches `query` there; the server searches.
    func searchLibrary(_ query: String) {
        guard !source.isEmpty else { return }
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let browse = browsingDLNA && q.isEmpty
        let parent = pages.last?.id ?? "0"
        let key = "\(source)\n\(q)\n\(parent):\(pageOffset)"
        if libBusy, libPending == key { return }  // already asking for just this: its answer will do
        libPending = key
        libAsked += 1
        let asked = libAsked, name = source
        // A search goes on stdin, never in the arguments, which any program on the Mac can read
        let args = browse ? ["library", "browse", "--json", "--library", name, "--container", parent, "--offset", String(pageOffset)]
                             : q.isEmpty ? ["library", "recent", "--json", "--library", name]
                             : ["library", "search", "--json", "--library", name, "--stdin"]
        libBusy = true
        Task {
            let r = await Shell.run("beam", args, timeout: 60, input: q.isEmpty ? nil : q + "\n")
            guard asked == libAsked, name == source else { return }  // a newer search took over
            libBusy = false
            libPending = nil
            libQuery = q
            nextOffset = nil
            let page = browse ? JSON.object(r.out) : nil
            if r.ok && (!browse || page?["items"] is [[String: Any]]) {
                let rows = page?["items"] as? [[String: Any]] ?? JSON.array(r.out)
                nextOffset = (page?["next_offset"] as? NSNumber)?.intValue
                libItems = rows.map { Video(libraryRow: $0) }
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

    func command(_ args: [String], input: String? = nil, with tool: String = "cast") {
        store.newAction()
        error = ""
        Task {
            let r = await Shell.run(tool, args, timeout: 120, input: input)
            if !r.ok { error = r.reason }
        }
    }

    /// The Remote's buttons for the cast: they go to the TV that has it. Next, say, would otherwise
    /// bring the film to the current TV.
    func control(_ args: [String]) {
        if status.tv.isEmpty { command(args) } else { command(pinned(["cast"] + args, to: status.tv), with: "beam") }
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
        if video.container && !folder { openContainer(video); return }
        guard !video.path.isEmpty, !video.container || !broadcasting else { return }
        let src = video.container ? "library:" + video.path : video.path
        cast((folder && !broadcasting ? ["play", "--folder"] : ["play"]) + (fromStart ? ["--from-start"] : []) + broadcastArgs, [src])
    }

    func playLink(_ link: String) { cast(["play"] + broadcastArgs, [link]) }

    func add(_ video: Video) {
        guard !video.container, !video.path.isEmpty else { return }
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
