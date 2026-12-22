/// beam's arguments for one TV: `-t =<tv>` first, so the command goes to the TV it was meant
/// for even when the current one changes meanwhile. No TV named: as they are (beam's own).
func pinned(_ args: [String], to tv: String) -> [String] {
    tv.isEmpty ? args : ["-t", "=" + tv] + args
}
