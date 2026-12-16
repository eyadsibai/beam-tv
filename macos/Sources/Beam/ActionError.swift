import Foundation

/// Why an action (an app that didn't open, the TV that didn't turn on) failed, said for a while:
/// until the next action, or `lasts` seconds. The status poll doesn't clear it, as it does the
/// status's own error, so it's there to be read (#303).
struct ActionError: Equatable {
    static let lasts: TimeInterval = 8
    private(set) var why = ""
    private var until = Date.distantPast

    mutating func failed(_ why: String, at now: Date = Date()) {
        self.why = why
        until = now.addingTimeInterval(Self.lasts)
    }

    mutating func clear() { self = ActionError() }

    /// What to say at `now`: the reason, or "" once it has been said long enough.
    func shown(at now: Date = Date()) -> String { now < until ? why : "" }
}
