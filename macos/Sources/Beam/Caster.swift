import AppKit
import Foundation

struct Video: Identifiable, Hashable {
    let path: String
    let name: String
    let folder: String
    let size: Double
    let position: Double
    var thumb: String
    var id: String { path }

    /// "Holiday.mkv" shows as "Holiday"
    var title: String { name.replacingOccurrences(of: #"\.[A-Za-z0-9]{2,4}$"#, with: "", options: .regularExpression) }
}

/// The caster's state (`cast watch`), the video library (`cast videos`) and its
/// thumbnails (`cast thumbs`), and the cast commands.
@MainActor
final class Caster: ObservableObject {
    @Published var state = "idle"
    @Published var title = ""
    @Published var src = ""
    @Published var position: Double = 0
    @Published var duration: Double = 0
    @Published var queue: [String] = []
    @Published var index = -1
    @Published var videos: [Video] = []
    @Published var error = ""

    var active: Bool { ["preparing", "starting", "playing", "paused"].contains(state) }
    var playing: Bool { state == "playing" }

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
        title = s.str("title")
        src = s.str("src")
        position = s.num("position")
        duration = s.num("duration")
        index = Int(s.num("index"))
        queue = s.list("queue").map { $0.str("title") }
        error = state == "error" ? s.str("error") : ""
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
            error = "A file name with a line break in it can't be cast from here; use beam cast in Terminal"
            return
        }
        command(args + ["--stdin"], input: targets.joined(separator: "\n") + "\n")
    }

    func play(_ video: Video, folder: Bool = false) {
        cast(folder ? ["play", "--folder"] : ["play"], [video.path])
    }

    func add(_ video: Video) { cast(["add"], [video.path]) }

    func openFiles() {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = true
        panel.canChooseDirectories = true
        panel.message = "Choose videos to play on the TV"
        bringForward()
        if panel.runModal() == .OK {
            cast(["play"], panel.urls.map(\.path))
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
