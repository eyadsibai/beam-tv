// How the app reads the caster's own lines (core/internal/caster/testdata/watch-lines.jsonl, which a
// Go test keeps as the caster writes them). Built with Sources/Beam/CastState.swift alone, by
// macos/test-shell.sh; it needs nothing of macOS.
import Foundation

var failures = 0
func check<T: Equatable>(_ got: T, _ want: T, _ what: String) {
    if got == want { print("ok   \(what)"); return }
    print("FAIL \(what): \(got), want \(want)")
    failures += 1
}

let text = try String(contentsOfFile: CommandLine.arguments[1], encoding: .utf8)
let states = text.split(separator: "\n").map { CastState(line: String($0))! }
check(states.count, 6, "every line is read")

let preparing = states[0]
check(preparing.line, "Getting ready…", "preparing: what the caster says")
check(preparing.active, true, "preparing: a cast is on")
check(preparing.failed, false, "preparing: not an error")

let refused = states[1]
check(refused.line, "Playing · The TV didn't take the jump to 3:20", "playing: the message is beside the state")
check(refused.title, "a.mp4", "playing: the title")
check(refused.src, "/videos/a.mp4", "playing: the source")
check(refused.duration, 600, "playing: the length")
check(refused.queue, ["a.mp4"], "playing: the queue")
check(refused.index, 0, "playing: the place in it")
check(refused.waiting, false, "playing: it isn't waiting")

let failed = states[2]
check(failed.line, "can't read broken.mp4: broken: Invalid data found", "failed: why")
check(failed.failed, true, "failed: an error")
check(failed.active, false, "failed: no cast is on")

let oneOfTwo = states[3]
check(oneOfTwo.line, "Playing", "a broadcast: its own state")
check(oneOfTwo.group.map(\.line), ["a · playing", "b · error · The TV refused the video"], "a broadcast: why, with the TV")
check(oneOfTwo.group.map(\.failed), [false, true], "a broadcast: which TV failed")

let none = states[4]
check(none.line, "No TV could play it: Lost the TV", "a broadcast that failed: why")
check(none.group.map(\.line), ["a · error · Lost the TV", "b · error · The TV refused the video"], "a broadcast that failed: each TV")

// When a failure from before is over: as another cast begins, not at each line of this one
check(preparing.begins(after: failed.state), true, "a cast begins after one that failed")
check(preparing.begins(after: preparing.state), false, "it begins once")
check(refused.begins(after: preparing.state), false, "it has begun when it plays")
check(refused.begins(after: refused.state), false, "a second later it's the same cast")

let radio = states[5]
check(radio.live, true, "a radio station: it's live")
check(radio.line, "Playing · Live", "and says so")
check(refused.live, false, "a video isn't")

// In a remote: which TV has it, when it's another than the remote's
check(refused.tv, "tv1", "playing: its TV")
check(refused.elsewhere("tv1"), "", "a cast on the remote's TV")
check(refused.elsewhere("den"), "tv1", "a cast on another TV")
check(refused.elsewhere(""), "", "a remote that doesn't know its TV yet")
check(oneOfTwo.elsewhere("den"), "", "a broadcast has no TV of its own")
check(refused.line(on: "tv1"), refused.line, "on the remote's TV: how it is")
check(refused.line(on: "den"), "Casting on Tv1 · The TV didn't take the jump to 3:20", "playing on another TV")
check(preparing.line(on: "den"), "Casting on Tv1 · Getting ready…", "on its way to another TV")
check(failed.line(on: "den"), "Tv1 · can't read broken.mp4: broken: Invalid data found", "failed on another TV")
check(radio.line(on: "den"), "Casting on Tv1 · Live", "a radio station on another TV")

// What the file hasn't
func read(_ line: String) -> CastState? { CastState(line: line) }
let second = #"{"state": "paused", "tv": "living_room", "index": 1, "subtitles": true, "queue": [{"title": "a"}, {"title": "b"}, {"title": "c"}]}"#
check(read(second)?.line(on: "living_room"), "Paused · 2 of 3 · subtitles", "in a remote: its place in the queue, and subtitles")
check(read(second)?.line(on: "den"), "Casting on Living Room · Paused · 2 of 3 · subtitles", "and on another TV")
check(read(#"{"state": "playing"}"#)?.elsewhere("den"), "", "an older service doesn't say which TV")
check(read(#"{"state": "paused", "message": "The TV didn't take the jump to 3:20", "waiting": true}"#)?.line,
      "Paused · The TV didn't take the jump to 3:20", "paused: the message is beside the state")
check(read(#"{"state": "paused", "waiting": true}"#)?.waiting, true, "a queue that only waits, paused")
check(read(#"{"state": "playing", "position": 12, "group": [{"name": "living_room", "state": "starting", "message": "Starting on the TV…"}]}"#)?.group.map(\.line),
      ["living room · Starting on the TV…"], "a TV that starts says so once")
check(read(#"{"state": "idle", "message": "Finished"}"#)?.line, "Finished", "at the end")
check(read(#"{"state": "error", "message": ""}"#)?.line, "Error", "an error without a message")
check(read("{}")?.line, "Idle", "a line without a state")
check(read("{}")?.index, -1, "and without a queue")
check(read(#"{"state": 5, "title": null, "queue": "x", "group": {}}"#)?.state, "idle", "fields of another type")
check(read("cast: no") == nil, true, "a line that isn't JSON")

if failures > 0 { print("\(failures) failed"); exit(1) }
print("the cast's state is read as the caster writes it")
