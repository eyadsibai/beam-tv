import Foundation

struct SpeakerEntry: Identifiable, Hashable {
    let id: String
    let kind: String

    var title: String { id.replacingOccurrences(of: "_", with: " ").capitalized }
    var brand: String {
        ["sonos": "Sonos", "heos": "HEOS", "musiccast": "MusicCast"][kind] ?? kind
    }

    init(_ row: [String: Any]) {
        id = row.str("id").isEmpty ? row.str("name") : row.str("id")
        kind = row.str("kind")
    }
}

/// A selected independent speaker, from the speaker object in beam status --json.
struct SpeakerOutput {
    let entry: SpeakerEntry
    let reachable: Bool
    let volume: Double
    let muted: Bool
    let playback: String
    let canPlayPause: Bool

    init(_ row: [String: Any]) {
        entry = SpeakerEntry(row)
        reachable = row.bool("reachable")
        volume = row.num("volume")
        muted = row.bool("muted")
        playback = row.str("playback")
        canPlayPause = row.bool("can_play_pause") && entry.kind == "sonos"
    }

    func args(_ words: [String]) -> [String] { ["-s", "=" + entry.id] + words }

    func transportArgs(_ action: String) -> [String]? {
        guard canPlayPause, ["play", "pause"].contains(action) else { return nil }
        return args(["sonos", action])
    }

    static func statusArgs(_ selected: String?) -> [String] {
        (selected.map { ["-s", "=" + $0] } ?? []) + ["status", "--json"]
    }

    static func initialSelection(_ selected: String?, hasTVs: Bool,
                                 speakers: [SpeakerEntry], reported: SpeakerOutput) -> String? {
        if let selected { return selected }
        guard !hasTVs else { return nil }
        return speakers.first(where: { $0.id == reported.entry.id })?.id ?? speakers.first?.id
    }
}
