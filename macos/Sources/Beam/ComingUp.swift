import Foundation

/// What `rimokon schedule` does next to a TV or a speaker: `schedule` in rimokon status --json. The
/// words are the Omarchy panel's (service.schedule in its i18n/en.json); ShellTests compares them.
struct ComingUp: Equatable {
    let at: Date
    let what: String

    private static let days = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"]
    private static let words = ["on": "turn on", "off": "turn off", "wait-tv": "wait for the TV", "message": "show a message"]

    /// Nil when there's none.
    init?(_ row: [String: Any]) {
        let scene = row.str("scene"), command = row.str("command")
        guard let at = ISO8601DateFormatter().date(from: row.str("at")), !scene.isEmpty || !command.isEmpty else { return nil }
        self.at = at
        if !scene.isEmpty {
            what = "scene " + scene
        } else if command == "vol" {
            what = "volume \(Int(row.num("level")))"
        } else if command == "app" {
            what = "open " + row.str("app")
        } else {
            what = Self.words[command] ?? command
        }
    }

    /// "Next: turn off · tomorrow 23:00", with the time as this Mac writes it. It's at most a week ahead.
    func line(now: Date = Date(), calendar: Calendar = .current, locale: Locale = .current) -> String {
        let clock = DateFormatter()
        clock.locale = locale
        clock.timeZone = calendar.timeZone
        clock.dateStyle = .none
        clock.timeStyle = .short
        var time = clock.string(from: at)
        // By the calendar: a day is 23 or 25 hours long when the clocks change
        let ahead = calendar.dateComponents([.day], from: calendar.startOfDay(for: now), to: calendar.startOfDay(for: at)).day ?? 0
        if ahead == 1 {
            time = "tomorrow " + time
        } else if ahead > 1 {
            time = Self.days[calendar.component(.weekday, from: at) - 1] + " " + time
        }
        return "Next: \(what) · \(time)"
    }
}
