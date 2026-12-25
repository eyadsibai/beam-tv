import Foundation

/// A line of `cast watch`: what the caster does, and what it says of it. Foundation only, so that
/// Tests/CastStateTests can read the caster's own lines with it. The caster's names are in Fields,
/// and a Go test holds them against those lines on Linux too.
struct CastState {
    var state = "idle"
    /// Why a cast failed, how far it is while it starts, or what the TV didn't do while it plays
    var message = ""
    /// The queue only waits, paused, for someone to go on with it: no TV has its video yet
    var waiting = false
    /// A radio station, say: there's no jumping in it
    var live = false
    var title = ""
    var src = ""
    var position: Double = 0
    var duration: Double = 0
    var index = -1
    var queue: [String] = []
    var group: [GroupTV] = []
    var subtitles = false
    /// The TV that has it; none for a broadcast, and from an older service
    var tv = ""

    var failed: Bool { state == "error" }
    var active: Bool { ["preparing", "starting", "playing", "paused"].contains(state) }

    /// Another cast begins with this line, after one in state `last`
    func begins(after last: String) -> Bool { state == "preparing" && last != state }

    /// How it is, to show under the title
    var line: String {
        let name = state.prefix(1).uppercased() + state.dropFirst()
        guard ["playing", "paused"].contains(state) else { return message.isEmpty ? name : message }
        return [name, live ? "Live" : "", message].filter { !$0.isEmpty }.joined(separator: " · ")
    }

    /// The TV that has it, when that's another than the remote's
    func elsewhere(_ remote: String) -> String { remote.isEmpty || tv == remote ? "" : tv }

    /// How it is, in the remote of one TV: "Casting on Den · Paused · 2 of 3 · subtitles"
    func line(on remote: String) -> String {
        let other = elsewhere(remote).replacingOccurrences(of: "_", with: " ").capitalized
        var parts = [line]
        if !other.isEmpty {
            parts = failed ? [other, line]
                : state == "playing" ? ["Casting on " + other, live ? "Live" : "", message]
                : ["Casting on " + other, line]
        }
        if queue.count > 1 { parts.append("\(index + 1) of \(queue.count)") }
        if subtitles { parts.append("subtitles") }
        return parts.filter { !$0.isEmpty }.joined(separator: " · ")
    }
}

/// One TV in a broadcast
struct GroupTV: Hashable {
    var name = ""
    var state = ""
    var message = ""

    var failed: Bool { state == "error" }

    var line: String {
        let tv = name.replacingOccurrences(of: "_", with: " ")
        // "Starting on the TV…" says its state already
        let said = ["starting", "connecting"].contains(state) && !message.isEmpty ? [tv, message] : [tv, state, message]
        return said.filter { !$0.isEmpty }.joined(separator: " · ")
    }
}

extension CastState: Decodable {
    enum Fields: String, CodingKey {
        case state, message, waiting, live, title, src, position, duration, index, queue, group, name, subtitles, tv
    }

    /// Nil for a line that isn't the caster's
    init?(line: String) {
        guard let read = try? JSONDecoder().decode(CastState.self, from: Data(line.utf8)) else { return nil }
        self = read
    }

    init(from decoder: Decoder) throws {
        let o = try decoder.container(keyedBy: Fields.self)
        state = o.read(.state, state)
        if state.isEmpty { state = "idle" }
        message = o.read(.message, message)
        waiting = o.read(.waiting, waiting)  // an older service doesn't say
        live = o.read(.live, live)  // only said of one that is
        title = o.read(.title, title)
        src = o.read(.src, src)
        position = o.read(.position, position)
        duration = o.read(.duration, duration)
        index = o.read(.index, index)
        queue = o.read(.queue, [Queued]()).map(\.title)
        group = o.read(.group, group)
        subtitles = o.read(.subtitles, subtitles)
        tv = o.read(.tv, tv)
    }

    private struct Queued: Decodable {
        let title: String
        init(from decoder: Decoder) throws { title = try decoder.container(keyedBy: Fields.self).read(.title, "") }
    }
}

extension GroupTV: Decodable {
    init(from decoder: Decoder) throws {
        let o = try decoder.container(keyedBy: CastState.Fields.self)
        name = o.read(.name, name)
        state = o.read(.state, state)
        message = o.read(.message, message)
    }
}

private extension KeyedDecodingContainer {
    /// A field, or what it is without it: one that's missing or odd doesn't lose the others
    func read<T: Decodable>(_ key: Key, _ without: T) -> T { (try? decode(T.self, forKey: key)) ?? without }
}
