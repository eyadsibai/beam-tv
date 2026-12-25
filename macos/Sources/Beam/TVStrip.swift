import Foundation

/// What fits what's on the TV, for the Remote's strip: `contextual` in
/// `rimokon status --json --remote-controls`. Empty when the TV doesn't say what's on, and from an
/// older rimokon: then the strip has its usual keys alone.
struct TVStrip: Equatable {
    var mode = ""       // "hdmi" while an input shows
    var target = ""     // the TV it's about
    var actions: [String] = []

    init() {}

    init(_ row: [String: Any]) {
        guard row.str("route") == "tv" else { return }
        mode = row.str("mode")
        target = row.str("target")
        actions = row.list("controls").filter { $0.bool("enabled") }.map { $0.str("action") }
    }
}

/// One of the TV's inputs, from `rimokon tv input --json`.
struct TVInput: Identifiable, Equatable {
    let id: String
    let label: String
    let connected: Bool

    var title: String { connected ? label : label + " (nothing connected)" }

    init?(_ row: [String: Any]) {
        id = row.str("id")
        guard !id.isEmpty else { return nil }
        label = row.str("label").isEmpty ? id : row.str("label")
        connected = row["connected"] as? Bool ?? true
    }
}
