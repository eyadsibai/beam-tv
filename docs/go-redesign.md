# One `beam`: the Go redesign

Status: **approved 2026-12-11.** Nothing below is built yet, except the LG code that becomes the first driver.

## Goal

Today Beam is two layers: `beam` on top, and a tool per device kind underneath (`lgtv`, `samsungtv`, `androidtv`, `cectv`, `cast`, `dlna`, `tv-screen`). Each tool repeats connecting, pairing, volume, apps and keys in its own way, and they disagree:
- `input` with nothing after it does three different things;
- `apps --json` has three shapes;
- `status` uses different words and exit codes.

The redesign makes Beam **one program, `beam`, written in Go**:
- **Drivers:** a driver per device kind sits behind one interface. The same command means the same thing on every TV.
- **Shared parts:** discovery, pairing, settings, connections and errors are written once.
- **No second layer.** The per-device tools go away.

## The command set

`beam <command>` acts on the current device: the one `beam use <name>` chose, or the only one. To act on
another, name it first: `beam bedroom vol 20`, `beam kitchen-sonos vol 30` (a unique prefix works:
`beam bed off`). `-t <name>` and `BEAM_TV` still work, for scripts. A command always wins over a
device name in that first word, so a device named like a command (`setup`, `use`, ...) is only
reached through `beam use <name>`, `-t <name>` or `BEAM_TV`, which take any saved name. `beam setup`
refuses such a name for a new device, and `beam doctor` points out existing ones and how to
rename them (`beam forget` and set up again). Volume follows the sound: on a TV linked
to a speaker (`beam link`), `beam vol` sets the speaker. Every command that prints data takes `--json`, with one shape for every TV kind.

### Every TV (each driver supports these or says clearly that it can't)

| Command | Meaning | Replaces |
|---|---|---|
| `beam status` | power, app, volume, input, what's playing | `lgtv status`, `samsungtv status`, … |
| `beam on` / `beam off [--in 45m]` | power (Wake-on-LAN where needed) | `beam tv on/off`, `lgtv on/off`, … |
| `beam vol [N\|up\|down]`, `beam mute` / `unmute` | volume, through the linked speaker if there is one | `lgtv vol`, `beam vol`, … |
| `beam play` / `pause` / `stop` / `ff` / `rew` / `next` / `prev` | media keys | `lgtv play`, … |
| `beam key <name>…` | one shared key vocabulary, translated per driver (LG too) | `lgtv key`, … |
| `beam apps`, `beam app <name>`, `beam close [<app>]` | list, open, close and go back to what was on | `lgtv apps/app/close`, … |
| `beam input [<n\|name>]` | no argument: **list** the inputs; with one, switch | `lgtv input`, `samsungtv input`, … |
| `beam open <url>`, `beam youtube <url\|id>`, `beam youtube search [--on-tv] <q>` | links and YouTube (`--on-tv`: the LG YouTube app's own results page, a launch with a search link) | `lgtv open/youtube/ytsearch [--on-tv]`, … |
| `beam type [--enter] <text>` | type into the TV (grid typing when that's what the app needs) | `lgtv type/gridtype`, `androidtv type` |
| `beam remote` | the terminal remote | `lgtv remote`, … |
| `beam pair` | pair again | `lgtv pair`, `samsungtv pair`, … |

### When the TV can (optional features: the driver declares them)

| Command | LG | Samsung | Android TV | CEC | Chromecast | DLNA |
|---|---|---|---|---|---|---|
| `beam shot [file]`, `beam peek` | ✓ | | ✓ (ADB) | | | |
| `beam notify <msg>` | ✓ | | | | | |
| `beam screen-off` / `screen-on` (panel only) | ✓ | | | | | |
| `beam playing`, `beam seek <t>` on the TV's app | YouTube | | ✓ (ADB) | | ✓ | ✓ |
| pointer (remote, bar touchpad) | ✓ | | D-pad | | | |

A command the TV can't do fails with one message for every driver: `beam: the <tv> (<kind>) can't <thing>`, exit code 2. Unknown commands exit 1.

### Casting, the screen, setup and the rest (already `beam`'s own)

- **Casting:** `beam cast <file|dir|url>…` plus `beam cast pause|resume|next|prev|seek|stop|add|jump|…`, `beam library`, `beam videos`. The `cast` and `dlna` tools fold in here.
- **The wireless screen:** `beam screen setup|extend|mirror|pair|audio|off|status`. `tv-screen` folds in.
- **Setup and devices:** `beam setup`, `beam discover`, `beam tvs`, `beam use`, `beam forget`, `beam speakers`, `beam link`, `beam sonos …`.
- **Integrations:** `beam doctor`, `beam firewall`, `beam scenes`, `beam web`, `beam mcp`, `beam mpris`, `beam menu`, `beam gui`.

### Extras only one kind has

Plain commands like any other; a TV without the feature gives the usual "can't" message:
- `beam devmode renew|status|fetch|set|gui` (LG Developer Mode)
- `beam adb setup|pair|connect|status|off` (Android TV network debugging)
- `beam adapters` (HDMI-CEC adapters)

### For the bar, the Mac app and the web remote

`beam pipe` is one JSON-lines protocol for every TV kind (it replaces `lgtv pipe`, `androidtv pipe` and `cectv pipe`):
- **In:** keys, pointer, text, and `wake`.
- **Out:** power, app, keyboard, playing, and grid typing.

`beam cast watch` stays as the cast status stream.

## Inside: the Go program

```
core/
  cmd/beam/            one binary; old tool names, if kept, are links to it (see Retiring)
  internal/cli/        commands, flags, --json, the one error and exit-code style
  internal/device/     the Driver interface, capabilities, typed errors, the registry
  internal/drivers/
    lg/  samsung/  android/  cec/  chromecast/  dlna/  roku/  firetv/
  internal/shared/
    ws/          WebSocket client (from the LG work)
    connect/     staggered connect, retry, "refused" vs "no answer"
    wol/         Wake-on-LAN
    discover/    mDNS, SSDP, port probe, MAC from the ARP table
    pair/        pair on first connect, key storage per TV
    previous/    "what was on before" store, per TV, for close
    image/       screenshot decoding, black-screen check
    youtube/     DIAL + YouTube lounge (LG, Android TV, Chromecast)
    config/      settings and TVs (from phase 1), locked writes
  internal/cast/       the cast queue, the server, transcoding (from cast + dlna)
  internal/screen/     the wireless monitor (from tv-screen)
```

**The driver interface.** It's small and required. Optional features are separate interfaces that a driver implements only if its TV can do them:

```go
type Driver interface {
    Info() Info                          // kind, name, address
    Connect(ctx, PairMode) (Session, error)
}
type Session interface {
    Status(ctx) (Status, error)          // one shape for every TV
    Power(ctx, on bool) error
    Volume(ctx) (Volume, error); SetVolume(ctx, VolumeChange) error; Mute(ctx, bool) error
    Key(ctx, Key) error                  // shared vocabulary, translated by the driver
    Apps(ctx) ([]App, error); Launch(ctx, App, Params) error; Foreground(ctx) (App, error)
    Quit(ctx, App) error                 // close an app; `beam close` then reopens what was on before
    Inputs(ctx) ([]Input, error); SetInput(ctx, Input) error
    Close() error
}
// optional
type Pointer interface{ Move(...); Click(...); Scroll(...) }
type Typer interface{ Type(ctx, text string, enter bool) error }
type Screenshotter interface{ Shot(ctx) (image.Image, error) }
type Notifier interface{ Notify(ctx, msg string) error }
type Events interface{ Subscribe(ctx) (<-chan Event, error) }   // power, app, keyboard, playing
type Seeker interface{ Playing(ctx) (Playing, error); Seek(ctx, time.Duration) error }
```

**Errors are typed:** `ErrOff`, `ErrUnreachable`, `ErrNoAnswer`, `ErrRefused`, `ErrNotPaired` and `ErrCantDo`. `beam` turns them into the same messages for every TV.

## Retiring the old tools

Removed at once, not kept as aliases (decided: Beam is early, few users depend on the old names).
- **Callers move as each step lands.** Each step switches the callers it covers to `beam`
  commands: step 2 the Omarchy bar and the Mac app, step 4 what uses `cast` and `tv-screen`,
  step 5 the web remote, MCP, mpris, doctor and screen setup. Until a step lands, its callers
  keep using the old tools, which still exist.
- **The old names go in one release, after step 5,** when nothing calls them any more: the
  device tools, their completions and their packaging entries together. `beam menu install`
  rewrites old menu rows, and the release notes list old → new commands.

## Tests

- The contract tests move from `lgtv …` to `beam …`. Each driver runs the **same suite** against its own simulator: LG, Roku and Samsung's (to write), and the Android TV emulator. That's how "the same command means the same thing" is enforced.
- Every test runs with a scratch HOME and can't see the real config (see the Wake-on-LAN incident).
- Real-TV checks come last, after the simulator passes. Any difference becomes a simulator fix plus a test.

## Order of work

1. **Skeleton.** `cmd/beam`, `cli`, `device`, `shared/config`, `shared/connect`, `ws`, `wol`, plus `beam status/on/off/vol/mute` end to end. The LG driver comes from the go-lgtv work, reshaped. The Python `beam` still handles everything else, so users see no change.
2. **LG driver complete.** Every LG command through `beam`, and `beam pipe` for LG. The bar and the Mac app switch to `beam`.
3. **Android TV, then Samsung, then CEC, Chromecast and DLNA,** each behind the same suite.
4. **Cast and the screen:** `cast`, `dlna` and `tv-screen` move into `beam cast` and `beam screen`.
5. **Setup, doctor, the web remote, MCP and mpris** move into Go. Python leaves.
6. **Roku and Fire TV** arrive as new drivers. They're Go-first, so there's no Python to port.

**Progress.**
- Step 1 is done. `beam status [--json]`, `on`, `off`, `vol`, `mute` and `unmute` (and `beam tv on|off`) run in Go for an LG TV, as `beam-core beam`. A first word can name the device (`beam bedroom vol 20`, or a unique prefix), and a command word always wins over a device named like it.
- The binary is still `cmd/beam-core`, not `cmd/beam`, until step 5. The bash `beam` owns the name `beam`, and every package already installs `beam-core` beside it. The bash `beam` runs `beam-core beam` for those commands; whatever Go can't do yet is handed back to the bash `beam` (`BEAM_CORE_DECLINED`, see CONTRIBUTING). Output stays byte for byte as before, including the `lgtv:` prefix on errors, and `beam status` exiting 0 with the TV off.
- Step 2 has begun. `beam pipe` and `beam remote` (and `beam <device> pipe|remote`) run in Go for an LG TV, linked speaker or not; the output is the Python `lgtv`'s byte for byte. Pipe still says `{"power": "off"}` first when the TV doesn't answer within 0.7 s (the driver's optional `Knocker`). For now the pipe and the remote are optional `Piper` and `Remoter` sessions in the LG driver, ported from `lgtv`. When a second driver gets a pipe, the protocol moves into `beam`, on `Events`, `Pointer` and `Typer`. The remote reads keys as a stream: several keys in one read and a sequence cut between two reads both work, and it stops at once, with the terminal put back, when the TV goes away while it's idle. The Python one missed those keys, and noticed a lost TV only at the next key press. The bar and the web remote still run `beam tv pipe` (still the Python `lgtv`) until they switch to `beam pipe`.
- `beam app [<name>] [--params JSON]`, `beam close [--home] <app>`, `beam input [<n|name>]`, `beam key <key>…` and `beam notify <msg>` (and `beam <device> …` for each) run in Go for an LG TV, linked speaker or not; the output is the Python `lgtv`'s byte for byte. They're written in `cli` on the `Session` (`Apps`, `Launch`, `Quit`, `Foreground`, `Inputs`, `SetInput`, `Key`) and the optional `Notifier`, so the next driver gets them as they are. `close` quits through `Session.Quit`, then goes back to what was on before through the optional `Recaller` (the driver's "what was on before" store; LG's is `lg-previous.json`, as before); an optional `AppLabeler` names inputs and system apps (HDMI 2, Live TV). A session now keeps LG's pointer socket open for all of a command's keys. One difference: `--params` must be a JSON object (`lgtv` sent any non-empty JSON).
- Decided: `beam apps` stays the favourites list (`BEAM_APPS`, and which of them the TV can open; still Python), in the shape the bar, the Mac app and `beam web` read as `beam apps --json`. `beam apps --all [--json]` lists the apps on the TV: in Go for an LG TV (the same table as `beam app` with no name; `--json` is `[{"id", "title"}]`), in Go for Samsung too (only the TV's own list: its fallback of known IDs is refused) and Android TV (with network debugging, the apps with a launcher entry; without it, the apps Beam knows by name), and "can't list its apps" (exit 2) for the kinds with no app list. `beam tv app`, `input`, … run in Go too for an LG TV, as the web remote, MCP and scenes call them (step 2e), and for a Samsung one (#98, part 5).
- `beam open <url>`, `beam type [--enter] <text>`, `beam gridtype [--replace] <text>`, `beam shot [file|-]`, `beam peek [secs]`, `beam play|pause|stop|ff|rew`, `beam pair` and `beam devmode [renew [--quiet]|status|fetch|set <token>|gui]` (and `beam <device> …` for each) run in Go for an LG TV, linked speaker or not; the output is the Python `lgtv`'s byte for byte. They're written in `cli` on the optional `Opener`, `Typer` (with `Keyboarder`, for the warning when the TV's keyboard isn't open), `GridTyper`, `Screenshotter` (now the TV's own file and its pixels, so a `.jpg` is the TV's JPEG as it came), `MediaKeys` and the driver's `DevModer`; `pair` is `Connect` with `PairAgain`. `beam devmode renew` with no TV named renews every LG TV with a token saved, as the bash `beam` did. The other kinds go to the bash `beam`, which now has these verbs too (passed to the TV's tool). `type` and `gridtype` stay two commands for now, as in `lgtv`. Differences, all where `lgtv` printed a Python traceback: a screenshot the TV answers without its link, `shot` failing to write its file, and a screenshot that can't be fetched or read twice in a row now say so in one line (`lgtv: shot failed: 'imageUri'`, `lgtv: [Errno 2] No such file or directory: 'x.png'`), exit 1; `peek` holds its interval to a million seconds (a longer or infinite one overflowed Python's `time.sleep`); `peek` on SIGTERM or SIGHUP closes `mpv` and ends by the signal (`lgtv` peek closed it too, with exit 130, but the bash `beam` that ran it didn't pass the signal on). A failed call to LG's Developer Mode server never names the link, whose query is the token, nor the token itself in any spelling (Go's errors would have; the Python one's don't either), even when LG's refusal says it back (`lgtv` now takes it out there too); one whose answer is cut short says `lgtv: couldn't reach developer.lge.com (IncompleteRead)`, exit 1, where `lgtv` printed a traceback (`http.client.IncompleteRead`). A scene named like one of the new command words (`play`, `pause`, `open`, …) is now shadowed by the command; `beam scenes` and `beam doctor` say so and how to rename it, as for `notify` in step 2b.
- `beam youtube <url|id>` and `beam youtube search [--on-tv] <query>` (and `beam <device> …` for each) run in Go for an LG TV, linked speaker or not; the output, errors, exit codes and stdin handling are the bash `beam`'s and the Python `lgtv`'s byte for byte. Playing is the driver's optional `YouTubePlayer` (DIAL and YouTube's lounge, no session; a TV that's off is woken first, and what was on is noted for `beam close`). A search listed here runs `yt-dlp` from Go (`shared/youtube`, the search on its stdin, never on a command line), whatever the TV, though Go takes it only for an LG TV for now; `--on-tv` is the driver's `AwaitOner` (wake a TV that's off and wait for it) and the session's `YouTubeSearcher`. Neither prints or logs the search or a link: `yt-dlp`'s errors say "the search" and "the link" instead (`searchError`, tvcommon's `search_error`), and its stderr goes to the log at DEBUG with the lines about the search left out (`hideSearch`). Differences: `yt-dlp` answering with something that isn't JSON says `beam: yt-dlp's answer isn't JSON`, exit 2 as before (the bash `beam` said `beam: Expecting value: …`; only `lgtv ytsearch` printed a traceback); and, where Python printed a traceback, `yt-dlp` running past a minute says `beam: Command 'yt-dlp' timed out after 60 seconds`; a malformed saved MAC address says why, exit 1. Ctrl-C while `--on-tv` wakes the TV ends it quietly, as it already did once connected (`lgtv` printed a traceback while waking). A line of white space only is judged as bash judged it, in the locale (`LC_ALL`, `LC_CTYPE`, `LANG`): in a UTF-8 one Unicode's spaces count, except the no-break ones, as glibc's.
- Step 2e: every LG command is in Go, and nothing runs the Python `lgtv`. `beam tv <command>` (what the bar, the Mac app, the web remote, MCP, `cast` and `mpris` run) is the Go `beam`'s for an LG TV, whatever speaker is linked, with what was left of `lgtv`: `screen off|on` (the optional `Blanker`), `host` (the driver's `Locator`), `foreground`, `apps [--json]` (lgtv's table, and `[{"id", "name"}]` on one line), `ytsearch [--on-tv]`, `cast` and `--help`. The bash `beam`'s own LG work (scenes, `setup`, `wait-tv`, `firewall`) runs `beam-core tv <command>`, which takes the TV the bash `beam` resolved and never hands back; `tv-screen`, `beam apps` (tvapps.py), `beam screen setup` and `beam doctor` run `beam tv ...`. `beam-core` is required: `install.sh` needs Go. `beam` and `beam-core` agree by an API number (`BEAM_CORE_API` in the script, `beam-core --api`), raised only when the script needs something new of `beam-core`; with a different one `beam` warns once, saying to rebuild it, and goes on; only what that `beam-core` lacks fails. The LG contract suites (`test_lg*.py`) run against `beam-core tv` with `BEAM_IMPL=go` and pass unchanged but for the help text and where an unknown command points (`beam tv --help`).
- The Python `lgtv` is gone, with `lggrid.py`, `ytlounge.py`, its lock, completions and unit tests: an LG TV's commands are `beam tv <command>` (the table is in [using-beam.md](using-beam.md#coming-from-lgtv)). The LG contract suites run with `BEAM_IMPL=go` only and keep the Python one's output as their expectations; its error prefix `lgtv:` stays until the wording table changes it, and its hints now name `beam tv` commands. The checks only its unit tests made moved to Go (`drivers/lg/host_test.go`: which address an LG TV is at, and a key paired through `LGTV_HOST`) and to the contract suite (`devmode fetch`'s ssh options).

- Samsung (phase 3, #98) is in Go: every `beam` command (and `beam <device> …` for each, and `beam tv on|off`) runs in Go for a Samsung TV, as for LG (`pipe`, which Samsung hasn't, says so), in the `samsung` driver, but `devmode` and `youtube search` (whose `--on-tv` the bash `beam` refuses for any TV but LG's); the output is the Python `samsungtv`'s byte for byte, `samsungtv:` prefix included. A session is lazy: status, volume and power use REST and DLNA only, so they never make the pairing prompt appear; a key, the app list or a launch opens the remote WebSocket, pairing on first use as before. Volume and mute go to the TV's DLNA in-process, where `samsungtv` ran `dlna`. `beam input` with no argument opens the TV's source menu, as Samsung can't list its inputs (the driver's `InputMenu`); `beam input <n>` is HDMI n. Its TLS is what Python's took: TLS 1.2 at least, forward-secret suites only (not the RSA key exchange old LG TVs need), and a TV that says nothing in 10 s, paired or pairing, has timed out, as with samsungtvws. Differences: `beam app <name> --params JSON` says the TV can't open an app with `--params` (exit 2), before it looks the app up (no request reaches the TV, so no pairing prompt), where `samsungtv` took the words and the JSON as the app's name; a refusal at the TV is said with its event and sender only (`{'event': 'ms.channel.unauthorized', 'from': 'host'}`), never anything else it sent; a TV whose REST answers but whose DLNA doesn't leaves the status's `volume:` line out, where `samsungtv` printed `volume: ` with no end of line before dlna's error; an address Beam can't make a URL of (a stray `%`, a space) says "the TV's address isn't one Beam can connect to"; `beam key` waits nothing after the last key, as `samsungtv` did (the driver spaces keys itself: `KeyPacer`). Part 4 added `youtube` and `open` (the YouTube app by deep link, the browser, over the remote WebSocket's `ed.apps.launch`; the link is never said in an error or the log), the media keys, `remote` (samsungtv's help and keys; the WebSocket opens at the first key), and `pair` (the driver's `Pairer`: the TV is checked over REST, the token replaced only once it lets Beam in). What Samsung can't do (#98's Q2) is a deliberate change: `notify`, `pipe`, `close`, `type`, `gridtype`, `shot` and `peek` say `beam: the <tv> (samsung) can't <what>`, exit 2, whatever they were given and before anything reaches the TV, where `samsungtv` said `notify isn't available on Samsung TVs` or `unknown command '<cmd>'`, exit 1. `beam remote` ends at the end of its input (a terminal that went away, which Linux may say with an EIO first), exit 0, where samsungtv read nothing on and on; a read that fails any other way says `samsungtv: can't read the terminal: <why>`, exit 1. Ctrl-C, SIGTERM or SIGHUP during `beam pair` ends it by the signal after its clean-up (the file it paired into goes); one that comes once the TV has paired doesn't undo it (exit 0). What goes to the TV is written as samsungtvws's `json.dumps` wrote it (its separators and key order, `\uXXXX` past ASCII, `&`, `<` and `>` as they are).

- Samsung's part 5: `beam tv <command>` is in Go for a Samsung TV as for an LG one, whatever speaker is linked, with what was left of `samsungtv` (`status`, `apps [--json]`, `host`, `cast`, `--help`) and `beam pair <address>` (the driver's `AddressPairer`: the TV there is checked, paired, then added to the config and made the current one, so a pairing that fails, or can't be saved, changes nothing; when a read-only config's own `BEAM_TV` still picks another TV, it says so; a kind with no `AddressPairer` refuses the address and names `beam setup <ip>`, where `lgtv pair` ignored it and paired the current TV). The bash `beam`'s own Samsung work (scenes, `setup`, `wait-tv`, `firewall`) runs `beam-core tv <command>`, so `BEAM_CORE_API` is 2 and `beam-core` is required for a Samsung TV too. Nothing runs the Python `samsungtv`, which is gone with its lock, its completions and samsungtvws's ten packages ([what replaces each command](using-beam.md#coming-from-samsungtv)); its saved tokens, `SAMSUNGTV_HOST` and the old `~/.config/samsungtv` migration stay. The contract suite runs with `BEAM_IMPL=go` only and keeps the Python one's output as its expectations; the checks only its unit tests made moved to Go (`drivers/samsung/lost_checks_test.go`). Differences, all deliberate: the hints and usage lines name `beam` commands (`usage: beam tv key ...`, `Try: beam on`, `Run: beam setup`), `--help` is beam's own list; `beam tv screen` says `beam: the <tv> (samsung) can't turn its screen off or on`, and `beam tv notify|close|type|gridtype|shot|peek|pipe` say theirs, exit 2, where `samsungtv` exited 1; `beam tv find` is `beam discover` (`samsungtv find` swept the network itself, and printed its own table); and without `beam-core`, a Samsung TV's commands say so in one line.

- HDMI-CEC (phase 7, #102, parts 2 to 4): `beam status [--json]`, `on`, `off`, `input`, `vol [N|up|down]`, `mute`, `unmute`, `key`, `play|pause|stop|ff|rew`, `pipe`, `remote` and `beam tv [<command>]` (`cectv`'s, with `next`, `prev`, `find [--json]`, `host` and `--help`) run in Go for an HDMI-CEC TV on Linux, through the `cec` driver, which still drives libcec's `cec-client` (behind a small `bus` interface, so a kernel `/dev/cecN` one can follow). The output, exit codes and what `cec-client` is sent are `cectv`'s byte for byte, `cectv:` prefix and all; except what HDMI-CEC can't do (`app`, `open`, `type`, …, `pair`, `close`), which is now beam's "can't", exit 2, as for every kind (`beam: the desk (cec) can't open apps`; `cectv` said "app isn't available over HDMI-CEC", or "unknown command 'pair'", exit 1). (`beam screen`, the TV as a second screen, runs `tv-screen`, not `cectv`, as for every kind; only `beam tv screen` reached `cectv`, and it gets the "can't" now too.) One `cec-client` at a time: the Go driver takes `cectv`'s own adapter lock (`shared/runtime`, held to `tvcommon.runtime_dir` by a test), so the Python bar pipe and a Go `beam status` never share the adapter. `beam input` takes no argument there: it makes this computer the active source (`ActiveSourcer`). `beam pipe` (and `beam tv pipe`, the bar's) is beam's own, in `cli`, for any driver without a `Piper` (`PowerPoller`: `key`, `enter`, `wake` in; `power`, `ready` out); it lets the adapter go after 3 s unused (`Idler`), as `cectv` pipe did, and `remote` does the same. `beam key` presses keys back to back, as `cectv` did (`KeyPacer`). With a speaker linked to the TV, `beam vol`, `mute` and `unmute` are the speaker's; the pipe, the remote and `beam tv vol|mute|unmute` are still the TV's. Differences: the pipe no longer writes its "pipe: opened"/"closed" lines to the log, as LG's Go pipe doesn't; the remote ends when the terminal's input does (`cectv`'s spun on the empty reads); a SIGTERM to the remote puts the terminal back (`cectv` left it raw); a `cec-client` that's installed but that the system can't run is said in one line by `beam on`, `off`, `input` and `beam tv find` (`cectv: [Errno 8] Exec format error: '/usr/bin/cec-client'`, exit 1), where `cectv` printed a traceback; and `beam tv find` given output from `cec-client -l` that isn't UTF-8 says so in one line (`cectv: cec-client -l said something that isn't UTF-8`, exit 1), where `cectv` printed a traceback. (What's said here of the Python `cectv` is as it was until part 5.)

- HDMI-CEC, part 5: the Python `cectv` is gone, with its completions and unit tests: an HDMI-CEC TV's commands are `beam tv <command>` (the table is in [using-beam.md](using-beam.md#coming-from-cectv)), and nothing it did waited for phase 8, as `beam setup` and `beam doctor` ask `beam-core`. `beam adapters [--json]` lists this computer's HDMI-CEC adapters (what `cectv find` printed; `beam tv find` stays), with no TV set up, and even with a config that can't be read; its errors start with `beam:`, and arguments it doesn't know are a usage error, exit 2. The bash `beam`'s own HDMI-CEC work (scenes, `wait-tv`, `beam setup`'s check, `BEAM_NO_CORE=1`) runs `beam-core tv <command>`, as an LG or Samsung TV's does, and `beam tv <command>` is in Go whatever speaker is linked. That makes the API number 3: with an older `beam-core`, `beam` warns, and `beam adapters` says it isn't in it. The contract suite keeps `cectv`'s output as its expectations, the `cectv:` error prefix included (until the wording table changes it). Differences: hints and usage lines name `beam` commands (`see: beam adapters`, `usage: beam tv vol [N|up|down]`); `beam tv --help` is beam's text for HDMI-CEC; what HDMI-CEC can't do is the "can't", exit 2, from a scene and with `BEAM_NO_CORE=1` too; a SIGTERM stops `cec-client` and puts the terminal back there too; without `beam-core`, an HDMI-CEC TV's commands say what's missing, and `beam setup` says why it doesn't offer the adapter. Off Linux the Go `beam` says HDMI-CEC needs Linux, in `cectv`'s words, for every command of the TV's but `--help` (the driver's optional `Supporter`). `beam doctor` points out systemd user units that still run `cectv`.

- Android TV (phase 5, #100, parts 3 and 4): every `beam` command (and `beam <device> …` for each) and `beam tv [<command>]` run in Go for an Android TV, but `youtube search` (whose `--on-tv` the bash `beam` refuses for any TV but LG's), through the `androidtv` driver: the remote over `remotev2`, and what needs the TV's network debugging (`shot`, `peek`, `apps`, `close`, `playing`, `seek`, `type --adb`, `moonlight`, and `adb status|setup|pair|connect|off`) over the `adb` program. The output, exit codes, keys and `adb` runs are the Python `androidtv`'s byte for byte. Commands that only need adb never open the remote's connection, as before, so they're on the `Driver` (`AppLister`, `AppCloser`, `Screenshotter`, `Seeker`, …), not the `Session`. (The bash `beam`'s own Android TV work is part 5's, below.) Where Go differs, on purpose:
  - a TV whose certificate has another MAC address than the one saved at pairing is refused: `a different device answers at <ip> than the one saved for <name>. If it's the right TV, pair it again with: beam -t <name> pair`, exit 1 (but `beam status`, which exits 0 whatever the TV says, as for every kind). With no MAC saved, or none in the certificate, it connects as before;
  - what the TV reports as an error is said by its field alone (`the TV reported an error (it refused remote_key_inject)`): `androidtv` printed the refused request whole, link or typed text included (`beam type` and the pipe too);
  - `beam pair <address>` (`beam tv pair <address>` too) saves the MAC address on that TV's line. `androidtv` saved it on the TV that was current before, so its line may hold another TV's: the command above puts that right;
  - with two lines at one address (a box that's an Android TV and a Chromecast), `beam <device> pair` saves to that device's line, and `beam pair <address>` to an Android TV's there if there is one. `androidtv` rewrote the first line at the address, whatever its kind. Either way, as before, the TV paired becomes the current one;
  - when a read-only config (home-manager's, say) sets another `mac=` for the TV, `beam pair` pairs, then says which `mac=` to put in the config, exit 1: the config's own wins over the one Beam learns, so the TV would still be refused. `androidtv` said `paired.`;
  - `beam app <link>` that the TV refuses says `the TV couldn't open the link`, not the link, with or without `//` (`spotify:track:...`);
  - a certificate without its key says `not paired yet…`, where `androidtv` said the TV doesn't know this machine any more, though it never asked the TV;
  - `beam app <name> --params JSON` says the TV can't open an app with `--params` (exit 2), where `androidtv` took the words and the JSON as the app's name;
  - `beam vol N` goes to 100 at most, as on every TV Go does, where `androidtv` went to the TV's own most (some say more than 100);
  - `beam input 04` says `unknown key 'TV_INPUT_HDMI_04'`, where `androidtv` ended in a traceback (and the same for a digit of another script, `beam input ١`);
  - a connection lost partway through `beam vol N` or `beam key ...` says `the connection to the TV closed`, exit 1, where `androidtv` exited 0 with keys missing;
  - `beam key text:...` (also with a space or `KEYCODE_` before it) is an unknown key, its text left out of the error, where `androidtv` typed the text, in capitals (`beam type` does that). So is `key text:...` in the pipe;
  - in the pipe, `move` with other than two numbers says how many values it got, where `androidtv` named the first that isn't a number when there was one; and a pipe that ends straight after `seek` ends without starting adb, where `androidtv` started it, then ended without seeking either;
  - what Android TV can't do (`notify`, `gridtype`, `beam tv screen`) is beam's "can't", exit 2, as for every kind (`beam: the living (androidtv) can't show a message`), where `androidtv` said why, exit 1;
  - a connection lost while `beam pipe` or `beam remote` is open ends it, with `the connection to the TV closed`, exit 1: `androidtv`'s pipe went on taking commands that went nowhere, and its remote noticed at the next key;
  - `beam remote` puts the terminal back on a SIGTERM or a SIGHUP too, and `beam peek` closes mpv;
  - what adb, or the TV over adb, says in an error is shown without its control characters (`adb connect`'s failure, a wrong pairing code's, Moonlight's, and the text a TV sends in place of a screenshot), so no escape sequence of the TV's reaches the terminal;
  - more than 64 MB from adb is an error (`the TV sent more than 64 MB over adb, ...`), never a screenshot cut short;
  - a playback position too big to be one (past 64 bits) is 0:00, where `androidtv` printed it;
  - when adb can't tell `beam status` what plays in time (4 s, as `androidtv` gave it), the title is left out as before, and now the reason is in the log, at `DEBUG`. Those 4 s are for all that `status` does over adb (`androidtv` gave what plays 4 s, after up to 3 s for each call before it), so a wireless port that changed may be left for the next command that isn't `status` to find;
  - `beam status` waits 4 s for a TV that doesn't answer (one that's off), where `androidtv` waited 10 s: the bar asks every 5 s. Other commands still wait 10 s;
  - Ctrl-C ends a command by the signal, as for LG and Samsung, where `androidtv` exited 0: `beam pair` at the TV's code too, so `beam setup` and a script's loop don't go on as if the TV were paired. In `beam remote` Ctrl-C is a key that quits, exit 0.

- Android TV, part 5: the Python `androidtv` is gone, with `atvadb.py`, its lock, its completions and androidtvremote2 (with protobuf, cryptography and what they need): an Android TV's commands are `beam tv <command>` ([what replaces each command](using-beam.md#coming-from-androidtv)). The bash `beam`'s own Android TV work (scenes, `setup`, `wait-tv`, the TV's half of `status` and `pipe` with a speaker linked, `BEAM_NO_CORE=1`) runs `beam-core tv <command>`, as an LG TV's does, and `beam tv <command>` is in Go whatever speaker is linked; `tv-screen` and `beam screen setup` run `beam tv`. So `BEAM_CORE_API` is 7 and `beam-core` is required for an Android TV too: without it, or with an older one, `beam` says so. A paired TV stays paired: the certificate and key (`keys/androidtv-cert.pem`, `androidtv-key.pem`), `mac=`, `adb=1 adbport=N`, the learned file and `ANDROIDTV_HOST` are read as `androidtv` wrote them, which a contract test checks with the config and learned file it made (`tests/fixtures/androidtv-python`). One case does pair again, once: `androidtv pair <ip>` for a second TV could save its `mac=` on the first one's line (with `BEAM_TV` in the environment, or in the learned file when the config is read-only). That line is refused, as Beam can't tell it from two TVs that swapped addresses, and the message gives the command that puts it right (`beam -t <name> pair`). Messages keep the `androidtv:` prefix; the commands their hints name are `beam`'s, with the TV's name (`beam -t <name> pair`, `beam -t <name> tv adb setup`), as the TV may not be the current one; `beam pair <address>` on a TV that takes no address names the TV set up there, if there is one. The hint for an app it doesn't know says "that Beam knows". `beam off --in 5m` (and `beam tv off --in 5m`) sets a sleep timer, as for every TV, where `androidtv off --in 5m` turned the TV off at once. `beam doctor` flags a user unit that still runs `androidtv`. androidtvremote2 stays in one place, CI's check of the protocol's golden bytes (`tests/fixtures/atvremote/make.py`).

- Google Cast (step 3's Chromecast) has begun. `beam status [--json]`, `on`, `vol [N|up|down]`, `mute`, `unmute`, `play`, `pause`, `stop` and `youtube <url|id>` (and `beam tv <each>`, which `chromecast_tv` took the same way) run in Go for a `chromecast` device, as the `chromecast` driver over `shared/castv2`: a Cast sender written on the standard library (TLS to port 8009, `CastMessage` by hand and held to pychromecast's own frames, the heartbeat, the receiver, media and YouTube MDX namespaces, and `eureka_info`'s name). The output is `chromecast.py`'s and `chromecast_tv`'s byte for byte, its quirks included (#180): a device whose `eureka_info` has no name is "Unknown Chromecast", and `play` or `pause` with nothing playing says pychromecast's "Failed to execute play.". One difference: `status`, and `play`, `pause` or `stop` with no media app on the device, no longer start the Default Media Receiver on it to find out (`chromecast.py` did, through pychromecast). `beam youtube` tells YouTube's lounge from Go too (`shared/youtube`, moved out of the LG driver), once, as pychromecast's casttube did: it binds as casttube did (its fixed id, `pairing_type=cast`) and sends `setPlaylist`, with no wait for the app to say it plays (LG's driver keeps its wait and resend). Its requests time out after 15 s, as pychromecast's did. Differences: the remote the TV shows is called Beam (casttube said "Python"), a failure says urllib's words without the link (requests' named it), and a YouTube app that never says its screen id is said so after the same 10 s (pychromecast went on to the lounge without one, which failed). What a device gives as its reason for refusing is never printed: Beam says "the device refused it". A refused volume or mute is an error, exit 1 (`the Cast device didn't change its volume (the device refused it)`): pychromecast took any answer as done, so `chromecast.py` exited 0 with nothing changed. `shared/urlopen`, which LG's YouTube and Developer Mode use too, follows the redirects urllib does, except that a request with a query, a body or a header of its own isn't followed to another origin (another scheme, host or port), so no token can go there: it fails with `HTTP Error 302: Found`. urllib took a request's headers along. Not in Go yet for Cast: `beam youtube search`, and the `beam cast` service itself.

- The search for Google Cast devices (phase 6, #101, part 5) is in Go as a library, `shared/discover`, which `beam discover` and `beam setup` use (phase 8, #103, part A3, below). It reads an answer as `discover.py` did, held to it by the answers in `testdata/cast_answers.json`, and searches differently, on purpose (#186):
  - It asks three times, 0.3 s apart, by multicast and at each address, reads from the first request on, and listens for 3.4 s in all. `discover.py` asked once, in one burst, read only afterwards, and stopped 2.5 s later.
  - Each socket sends 128 requests at most. `discover.py`'s one socket was full after about 220, as Linux holds what's sent to an address nobody has, so the last addresses of a network were never asked.
  - At most 512 addresses, of all this computer's networks together, are asked in any 3 s. Linux has one list of who has which address, 1024 long, for the whole computer, and an address nobody has is on it for 3 s: a search that filled it would keep every program from reaching a new address. The rest are asked 4 s later, so a search of more than 512 (a /22, or several networks) takes 7.4 s. It asks 1024 at most (`Browse` says how many that leaves), starting at another place in each network every time, and each round of a search starts at another place too; the multicast goes to every network in any case. An address on two of this computer's interfaces is asked from each in turn, not from both each time.
  - The multicast goes out on each network searched, not only where the default route points (which may be a VPN).
  - Only private networks (10/8, 172.16/12, 192.168/16) and link-local ones are searched; Python's `is_private` took a few other reserved ranges too. A point-to-point interface (a VPN's, whatever its name) is left out, an answer from an address on none of those networks is dropped, and so is what one address says past 8 different answers that name a device (the groups of speakers it's in don't count).
  - A name longer than DNS allows (255 bytes) makes an answer malformed; of one answer, 16 devices' services are read at most, and 32 keys of each. `discover.py` had no such limits, and forged answers could use hundreds of megabytes.
  - It reads the interfaces itself, without `ip` or `ifconfig`.
  - When nothing could be sent, that's an error, not an empty network.

- Google Cast's helper for `beam cast` is in Go too: `cast` (still Python) sends videos to a Cast device (a `chromecast`, or an Android TV with `cast=`) through `beam-core chromecast-pipe <host>` when `beam-core` is beside it, and through `chromecast.py pipe` with uv when it isn't (or with `BEAM_NO_CORE=1`), so casting there no longer needs uv or pychromecast. Nothing else in `cast` changed. The JSON lines in and out, the errors and the exit codes are `chromecast.py`'s byte for byte (`test_cast_pipe.py` runs both), as is a connection that drops being made again, once (and again and again, a second apart, while the device takes the connection but says nothing). `BEAM_CORE_API` is 4 from here: with a `beam-core` from before it, `beam` warns, and casting to a Cast device fails with `cast` saying to rebuild it. Where it differs, on purpose:
  - `status`, `play`, `pause`, `stop` and `seek` on a device with no media app no longer start the Default Media Receiver on it (#180, as the driver's), so with nothing on it they answer at once, not after 3 s.
  - A refused volume or mute is an error, as the driver's (`the Cast device didn't change its volume (the device refused it)`), where `chromecast.py` answered `ok`.
  - A refused video says the answer's type (`LOAD_FAILED`) or a reason Google documents (`INVALID_PARAMS`); any other reason is the device's own text, and the type is said instead.
  - A request while the connection is down says `the connection to it was lost` in place of pychromecast's words (often none: `the Cast device didn't take the video ()`), and so does one cut off by it, where a video said `refused the video (refused)`. `stop` then is an error too; `chromecast.py` said `ok`, having forgotten what was playing. The helper shows the device as connected again once it has its status, not as soon as it has a connection, and waits a second before connecting again to a device that hung up within a second.
  - A `load` is checked before anything reaches the device: a `mime`, `title` or `subs` that isn't text is a bad request (`bad request ('title' isn't text)`), and so is a `start` that isn't a number, before the media player is opened. A time that isn't a finite number (`seek` too), a line that isn't UTF-8 (which could end `chromecast.py` with a traceback), and JSON with `NaN` or `Infinity` in it are refused; half of a surrogate pair in an `id` or a `cmd` comes back as U+FFFD.
  - YouTube: the lounge is told as the driver tells it (above). A second link after another app took over opens the YouTube app again (`chromecast.py` told the lounge only).
  - While a device is silent for long (30 s and more), `state` is `?`, as for any lost connection, until it speaks again, where `chromecast.py` said `TRANSITIONING`. `cast` takes `?` for a lost TV, so it gives up on a device silent for about 65 s.
  - An `idleReason` the device leaves empty is `null` in `idle_reason`, not `""`.
  - With whoever reads its replies gone, it ends with exit 0 (Python's 120).
  - Opening an app takes 15 s at most, its second try included, so `cast`, which waits 45 s for a video, always hears why one failed.
  - `CAST_DEBUG=1` adds no library log from the helper; `BEAM_LOG_DEBUG=1` has its start and lost connections, never a link or a video's id.

- Speakers (phase 4, #99) are in Go, and the Python `sonos.py` and `speaker.py` are gone (what's said of them here is what they did): `beam vol [N|up|down]`, `mute` and `unmute` through a Sonos (linked to the TV or picked with `-s`) run in Go for any kind of TV, or none, and so do `beam sonos volume|relative_volume|mute|playback` and its speaker-choice errors (none set up, which speaker, not a Sonos), and an unknown `-s` speaker for any command. The output is `sonos.py`'s and the bash `beam`'s byte for byte. Speakers have their own `device.Speaker` interface and registry; the Sonos driver is `drivers/sonos`. Where it differs, on purpose: it never goes through an HTTP proxy in the environment (`sonos.py`'s urllib did; a speaker is on the LAN, and `speaker.py` and the TV tools never used one), and it follows no redirect (urllib followed a 301, 302 or 303 as a GET; the driver takes any status that isn't 2xx as a refusal, and goes nowhere the speaker points). A number past ±9223372036854775807 (what Go's `int` holds: a `relative_volume` step, or a volume in the speaker's reply) is a usage error or a reply without the value, where Python's `int()` took any size and the speaker refused it; and a reply whose volume is a digit that isn't decimal (`²`) is a clean "no CurrentVolume", where `sonos.py` crashed with a traceback. The speaker's error text (which can quote the speaker) reaches stderr only; the log gets Beam's own words. `vol`, `mute` and `unmute` through a HEOS (Denon/Marantz) or MusicCast (Yamaha) speaker run in Go the same way, with `speaker.py`'s output byte for byte (`drivers/heos`, `drivers/musiccast`). Where they differ, on purpose: a volume of 0 prints `0` (`speaker.py` printed an empty line); a reply only Python's parsers took is "answered something that isn't HEOS" (or "MusicCast"): JSON with `NaN` or `Infinity` in it, in UTF-16 or nested more than 10000 deep, and for MusicCast HTTP headers that aren't well formed (a line without a colon, a `Content-Length` that isn't a number) or a chunked body cut short (`speaker.py` said `can't reach <host> (MusicCast): IncompleteRead(…)`); a MusicCast reply with 100 header lines or more, a 1xx reply before it (but 100 and 101) or an `HTTP/2.0` status line is read (`speaker.py` gave up on each), and one with a `Transfer-Encoding` other than `chunked` (`identity` too), chunks on HTTP/1.0, two different `Content-Length`s, a last chunk without its final line break, or more than 64 KiB of headers in all isn't MusicCast's (`speaker.py` read on, or had words of its own for some); a MusicCast volume or range past 2^1000 is an answer without one, where `speaker.py`'s arithmetic could crash with a traceback; half of a surrogate pair in a speaker's text (`\ud800`) shows as U+FFFD, where `speaker.py` left it out; a `max_volume` of `true` is 1, where `speaker.py` could send `volume=True`; and the 4 s a command has include looking up the speaker's name, which Python's didn't. `beam status [--json]` with a speaker (asked while the TV is), the pipe and the remote with one linked, and `beam sonos`'s passthrough to soco-cli are Go's too, the output the bash `beam`'s byte for byte. The passthrough differs on purpose in what it does with a signal (below) and in this: what soco-cli prints comes through as it writes it, where bash's filter held back what went into a pipe until it had a few KiB. What the bash `beam` still does with a speaker (`status` for a kind of TV Go doesn't have, and everything with `BEAM_NO_CORE=1`) it does with `beam-core speaker <kind> <host> <command>`, a hidden tool with the command lines, output and exit codes of `sonos.py` and `speaker.py`, whose help differs and whose log lines are Beam's. So a speaker needs `beam-core`: without one `beam` says where it should be, one from before `beam-core speaker` (an API number below 5, which is what this needs) is said to be too old, with how to rebuild it, and not asked, and one of any other number is asked after the one warning. `beam status` says the same on stderr when the speaker's line has nothing (`--json` only `reachable: false`), and a scene with a line for the speaker stops before its first line. An LG, Samsung, Android or HDMI-CEC TV's commands are checked the same way, each by the number that brought them (1, 2, 7 and 3), so `beam wait-tv` says it at once, where it waited its whole time. `beam doctor` fails when it's missing and a speaker is set up. A wrong number of arguments for one of `beam sonos`'s own commands is answered with that command's usage (`sonos: usage: beam sonos mute [on|off]`), where `sonos.py` named itself. `beam sonos`'s other commands still need soco-cli, when it's installed. A Sonos at a link-local address (`fe80::1%eth0`) is reached as by `sonos.py`, with two differences: the request's `Host` leaves the interface out (RFC 6874), and an interface given by a number that reads as a URL escape (`%99`) works, where Python failed. A Sonos whose line has no address is refused (the bash `beam` ran soco-cli with `null` for one; now it refuses it too).
  A signal that stops `beam sonos <soco-cli command>` ends `beam` by that signal once soco-cli has ended, whatever soco-cli exits with, so a script or a loop running it stops, as with the bash `beam`; one ignored since the start (`nohup`'s SIGHUP, the SIGINT of a script's background command) stays ignored. What differs from the bash `beam`:
  - a SIGTERM or SIGHUP, and a SIGINT when `beam` isn't in its terminal's foreground, goes on to soco-cli at once, where bash waited for soco-cli to end by itself;
  - a SIGINT sent to `beam` alone while it's in the foreground (`kill -INT`) isn't passed on, as it can't be told from a Ctrl-C, which has reached soco-cli already: `beam` ends by it when soco-cli ends, as bash did;
  - what soco-cli prints after a Ctrl-C is shown, where the Ctrl-C ended bash's filter;
  - a SIGTERM ignored since the start ends it, and a SIGQUIT (Ctrl-\\) ends it with Go's own trace and exit 2, as with every Go command: Go's runtime takes both.
- Ctrl-C, for every kind of TV. A command that catches it to tidy up (`pipe`, `peek`, `beam pair` on a Samsung or an Android TV, `beam youtube search --on-tv`, every HDMI-CEC command) then ends by that signal, so a script or a loop running it stops too, and so does one a SIGTERM or a SIGHUP (its terminal was closed) stops: `beam remote`, `peek`, `beam pair` on a Samsung TV and every HDMI-CEC command tidy up for those too. The Python tools exited 130 or with a traceback, and the script went on. The log's line has the same exit code as before for a Ctrl-C (130), with "stopped by a signal" as the reason; for a SIGTERM it's 143, where `beam remote`, `peek` and a Samsung TV's `pair` had 130. A signal that comes as a command ends counts too. Two still end as they did, with exit 0: Ctrl-C in `beam remote`, where it's a key; and in `dlna cast` once the cast has started, which stops the TV. A SIGINT or SIGHUP ignored since the start (a script's `dlna cast film.mkv &`, `nohup`) stays ignored, as it did in Python.
- Names only the system's resolver knows. A release is built without cgo, so on Linux Go's resolver reads `/etc/hosts` and asks DNS servers, and a device set up as `den.local` (mDNS), or by a name systemd-resolved or another source in `/etc/nsswitch.conf` has, couldn't be reached (#211). `shared/netdial` now dials for every driver and for `dlna`. In such a build it asks `getent ahosts` for a name Go can't resolve, and asks it first for a `.local` name, which DNS has no business with. An address written as only the C library reads it (`127.1`, `2130706433`, `0x7f.1`) needs neither: `netdial` reads it itself, in every build, as Go's own resolver (used with cgo too, unless `/etc/nsswitch.conf` calls for the C library) takes none of them. An IP address, and any other name in `/etc/hosts` or DNS, goes the way it did. When DNS doesn't answer at all, `getent`, which knows this computer's own name and others without it, is asked after a second (or half the command's time, if that's less). Builds with cgo, and every macOS build, use the system's resolver already. What's found, the connection and the error's words are the Python tools', with these differences: the lookup counts in the command's time limit (Python waited for it, however long, so a slow one could end in "Name or service not known" or "Temporary failure in name resolution" where Go says it timed out); a glibc whose `getent` exits 2 for any failure makes a `.local` name looked up offline "Name or service not known", where Python said "Temporary failure in name resolution"; a `.local` name `getent` doesn't have is asked of DNS too, whatever the system's settings say; a DNS server that takes more than that second is asked the question again, by `getent`, in the time that's left; an IPv6 address whose `%zone` isn't an interface here is an "Invalid argument" where Python said "Name or service not known"; and without `getent` on the PATH only Go's own resolver is asked.

- The settings and the log (phase 8, #103, part A2): `beam tvs [--json]`, `speakers [--json]`, `use`, `link`, `forget`, `log` and `logs` (with `--bundle`, `-f` and `--debug-on|--debug-off`) run in Go, and the move from the layout before Beam when one of them is the first command. The output, exit codes, files and log lines are the bash `beam`'s and `tvcommon.py`'s byte for byte, but for the list below; `tvcommon.py` goes on changing the same files, with the same lock (`~/.local/state/beam/settings.lock`), and both move a finished file into place. The shell completions ask `beam` for the TVs and speakers, not `tvcommon.py`.

  The config stays a shell script until part A6. Go reads one only when every line is blank, a comment or one plain assignment that it reads exactly as bash does (`plain.go`; `TestPlainLinesAsBash` compares them): quotes, escapes, `export`, a comment after the value, and `$NAME` or `${NAME}` for `HOME`, `USER`, `LOGNAME`, the `XDG_` folders or a name an earlier line sets, unless a line after it sets that again. With anything else in it (`$(...)`, an `if`, a line that goes on, two assignments on a line, Windows line ends, a BOM), bash reads it: the bash `beam` does `tvs` and `speakers` as before, and for `use`, `link` and `forget` Go has bash run the config as the bash `beam` does (`shell.go`). With `BEAM_NO_CORE=1` the bash `beam` does all of them. So its code for them stays until A6 too. `log` and `logs` work whatever the config says.

  A change to a config only a shell reads is checked before it counts. The new file is written beside the old one; the line changed must be a command of its own (not part of a quote, a heredoc or a command that goes on), which bash says without running anything; then bash runs the old and the new file, and the setting must have the value asked for, or be gone, with every other setting of Beam and its tools as it was. Only then is it moved into place, with the settings lock held throughout, and not if something else (an editor) changed the file meanwhile. **So such a change runs what's in the config once more than before**: `TOKEN=$(...)` runs twice for `beam use`, though what the config prints is shown once. `logs --debug-on` and a learned address didn't run it at all, and now run it twice. It's refused, nothing changed, when bash takes more than a minute. A plain config runs nothing, unless one of its lines uses the setting that changes (`BEAM_TV_attic="$BEAM_TV_den ..."` and `beam forget den`).

  On purpose, not as before:
  - a change that would break a config only a shell reads, or not count, isn't made: `beam: <config> isn't changed: line 3 would still decide BEAM_TV; edit it there`, exit 2. That's a line in a branch that isn't run, the only line of a branch, one that a later line overrules, or one that holds more than the setting (`BEAM_TV=a; H=b`, `BEAM_TV_a="lg $(...)"`). A plain line that follows the current TV (`CAST_HOST="$BEAM_TV"`) is there for that, so `beam use` and `beam forget` go ahead. `tvcommon.py` made the refused changes: they did nothing, left an `else` with nothing in it, or lost the rest of the line. With `BEAM_NO_CORE=1`, and in the Python tools, they're still made. `beam logs --debug-on` is refused too when bash can't read the config at all, which every other command says;
  - a setting another line uses can't go: `line 2 uses BEAM_TV_den; edit it there`, exit 2. `tvcommon.py` took it out, and from then on every command stopped with bash's `unbound variable`;
  - the address a TV answers at is saved the same way by the LG, Samsung and Android TV drivers. When it's refused, the log says why once a run, at INFO (`lg: the TV's address isn't saved, so it may be looked for each time: ...`);
  - a form feed or another of Unicode's line ends inside a line stays as it is, where `tvcommon.py` ended the line there, so the end of a comment could become a setting;
  - `beam forget` takes the TV out of the learned file as well as the config, and `beam link none` the speaker. What was learned while the config was read-only came back otherwise: `forgot den`, and `den` was still set up;
  - `beam use`, `link` and `forget` work with a current TV of a kind Beam doesn't know (a misspelt one), where every command stopped, `beam forget` included;
  - `beam tvs` or `beam speakers` with anything but `--json` after it says `usage: beam tvs [--json]`, not `tvcommon.py`'s own commands (exit 2, as before);
  - a config that isn't UTF-8 text is said with its name and the line (`can't read <config>: it isn't UTF-8 text (byte 0xff on line 1)`, exit 2), and one that can't be read too (`can't read <config>: permission denied`, exit 1, where bash named a line of its own script);
  - the move from the old layout goes on when `lgtv/config.json` isn't an object, where `tvcommon.py` ended in a traceback, and what it says is shown by `use` and `forget` too;
  - `beam logs -f` is silent when the log moves aside (`tail` said so on stderr), shows whole lines only, and looks for new ones four times a second. A log that can't be read is an error, not nothing;
  - with DEBUG lines on, a command that fails has one line in the log, where `tvcommon.py` added its own with the same error;
  - a bundle's stand-ins skip the names you use yourself: with a TV called `tv1`, the first stand-in is `tv2`. `tvcommon.py` didn't, so with TVs `tv2` and `living`, both became `tv1`;
  - a bundle has stand-ins for more: the name in a setting's (`BEAM_TV_den`, for any TV or speaker, set up or not), an address or a host name before a full stop, a host name in capitals or with a `_`, and a MAC address written with spaces. A TV or speaker named only in shell code (in an `if`, with `declare`) is known too. A host name that has a TV's name in it is replaced as a whole. When the settings can't be read, so their names aren't known, the bundle's head says those are still in it;
  - why a change was refused names the setting on the terminal only: the log's line says `a setting`, as a TV's name is in it. Nor does the line of a name that's nobody's list the TVs or speakers there are;
  - the config keeps its group when it's written, where that's one of yours;
  - a bundle's second line names Go's version, where it named Python's;
  - a long message with no spaces is redacted at once, where the bash `beam` took seconds for a few thousand characters.

- The search of the network (phase 8, #103, part A3): `beam discover [--json]` runs in Go, and `discover.py` is gone. The bash `beam`, which still does `beam setup`, `beam tv find` on a Samsung TV and `beam discover` with a config only a shell reads, runs `beam-core discover` for the search. What's found, its order, the table and the JSON are as before, but for the list below.

  On purpose, not as before:
  - without `beam-core`, `beam discover` and `beam setup` stop at once, before anything is asked or written, and say how to get it (exit 1). With Python they searched, and `setup` warned that it couldn't offer an HDMI-CEC TV;
  - SSDP, as the search for Cast devices above, asks three times, by multicast on each network and at each address, reads from the first request on, and goes on for 3.4 s in all, where `discover.py` asked once and stopped after 2.5 s. So a search takes about 4 s, not 3 (about 8 on networks of more than 512 addresses, asked in two halves), and finds devices that miss the first request (#186);
  - the TVs' own ports (3001, 8001, 6466) get 1.3 s to answer, long enough for a lost first request, where they had 0.6 s. They're tried at the same addresses as the searches ask, at the same time, so the system's list of neighbours has room for all of it;
  - every SSDP request still goes out from the casting port (`DLNA_PORT`, 8765), which `beam firewall` opens for the TV, though it takes several sockets now. They share it with each other and with no other program. When another one has the port, the search goes out from any free one, as before; now that's a DEBUG line in the log, and when nothing was found, a line on stderr, since a firewall may have hidden an LG TV;
  - a device's description is asked for straight from the device, where Python's urllib took a proxy the environment names, and over http only, as UPnP has it, where https was tried too. As before, only the address that answered is asked, no redirect is followed and 256 KiB is read at most;
  - an odd answer still counts: a description whose headers give a wrong length, or aren't proper HTTP, is read for what came of it. Python's `http.client` let most of these pass, but a length longer than the page lost the whole description, and with it a TV that can only be cast to;
  - an answer from an address that's on none of this computer's networks is dropped, where `discover.py` took it. In a home where a router passes searches on between networks, a TV on another one was listed, and isn't now. An answer that says it comes from elsewhere is easy to forge, and Beam would fetch whatever page it names. `beam setup <address>` adds such a TV (next point);
  - `beam setup <address>` asks that one address alone (and by multicast too, when it's on this computer's network, for a TV that answers only that), also when it's on another network than this computer, where it searched everything and then kept what came from there, so a TV on another network was rarely found, and on a large network (more than 1024 addresses) one outside the part that's searched wasn't either. The address has to be a private one. Where the way there is a VPN's, it's asked through the VPN: somebody named it. A VPN's network is never searched all the same. What isn't an address in numbers (`tv.local`, `192.168.1.020`) is said at once (exit 1), where everything was searched and then it `didn't answer`; spaces around one don't matter. A network's own broadcast address is asked nothing;
  - a name, maker or model from any device is cut at 128 characters, as a Cast device's was;
  - when nothing could be asked, `beam: couldn't search the network: ...` says why on stderr. It was `nothing found`. With no network up it says so, and on a network of more than 1024 addresses, where only the 256 around this computer's own are asked one by one, it says how many weren't, and to use `beam setup <address>` for a device that's missing: another search asks the same ones;
  - a list that can't be written (a full disk) is exit 1 for the bash `beam` and the Go one, and a signal during the search ends `beam discover` at once, with its line in the log;
  - `beam discover` with anything but `--json` after it says `usage: beam discover [--json]` (exit 2), where it was ignored.

Each step is a PR. Main keeps working throughout, because the Python `beam` handles whatever Go doesn't do yet.

## The caster in Go

Phase 8's track C: what `cast` does moves to Go in five parts. Nothing uses the Go code until the last, as one background service does all of it, and it can't be half Go.

| Part | What |
|---|---|
| C1 | Contract tests for `cast` (`tests/contract/test_caster.py`, `test_caster_media.py`), which the Go one has to pass |
| C2 | Getting a video ready (`internal/caster`): what it is, how it's converted, subtitles, links, saved positions |
| C3 | Serving it to the TV, and the relay a link is read through |
| C4 | The background service and its client, then the player and the queue (two PRs) |
| C5 | Several TVs at once; then the switch, a PR by itself that's easy to undo |

The switch comes with a contract case for a Python service that's still running, and waits for a check on real TVs.

**Where C2 differs from `cast`.** ffmpeg's and yt-dlp's arguments are the Python's byte for byte, but for a start written `-ss 90.0` where `cast` wrote `90` in a broadcast (ffmpeg reads both the same). `oracle_test.go` compares them on 25,500 videos (codecs, pixel formats, sizes, frame rates, sound, containers, and every encoder), on links, a media library's videos and broadcasts, and keeps the Python's answers for when it's gone. After that, `BEAM_GOLDEN=write` stores Go's own, so a change made on purpose shows in the file's diff; the file says whose answers it holds. The differences:

- A program's output that isn't what it should be is said in words (`can't read film.mkv: ffprobe's answer isn't JSON`, `yt-dlp's answer isn't JSON`, `yt-dlp said nothing about the link`, `yt-dlp found no video at the link`), where `cast` showed Python's own error. Text in it that isn't UTF-8 is shown as U+FFFD, where `cast` failed.
- An answer of ffprobe's that is JSON but not of the usual shape (no list of streams, a size or a frame rate that isn't a number) counts as not saying, and the video is converted or sent by the rest of it. `cast` failed on some of these.
- A link that isn't `http://` or `https://`, or whose video yt-dlp finds anywhere but there (`file://`, `rtmp://`), is refused with a message. `cast` left that to the relay.
- A positions file that isn't a JSON object, or an entry in it that isn't one, counts as nothing remembered, where `cast` failed on each command.
- ffmpeg, ffprobe and yt-dlp are ended as soon as a newer command takes over, where `cast` let them finish.

**Decided for the parts to come**

1. The service listens only on the addresses that face the TVs it casts to, one listener for each, added when a TV joins. (`cast` listens on every address.) Anyone but those TVs and this computer still gets a 403. When an address can't be listened on, that TV fails with a message that says so; the service never falls back to every address.
2. A link's headers (below).
3. `jump two` gets a message of Beam's own with the same exit code, and `clear` clears the duration in the status too. `seek 1:30` stays refused.
4. On Linux the client holds the old service by a pidfd before it ends it, so a process id used again is never signalled.

**A link's headers.** yt-dlp gives headers with the addresses it finds, and some hold a token; a media library's video comes with the library's token. The relay reads playlists too, and follows redirects, so it's often sent to another server. One rule covers all of it.

Two hosts are a stream's own: the one in its media address (what yt-dlp found, or the library's address for the video), and the one in the page the user gave. A link's picture and its sound are two streams, each with its own address and headers: the picture's never go to the sound's host for being the sound's, nor the other way round.

- `User-Agent`, `Referer`, `Origin`, `Range` and `Accept*` (but `Accept-Encoding`) go to every server. Header names match in any case.
- When ffmpeg asks for a part, its own `Range` goes, not one that yt-dlp gave.
- `Accept-Encoding` is always the relay's: `identity`. It can't unpack a compressed playlist.
- Every other header, whatever it's called, goes only to the stream's own two hosts. Hosts are compared exactly, the port included: which names belong to one site can't be told without a list of public suffixes. `https://nas` and `https://nas:443` are the same host, and so are names that differ only in capitals (of A to Z).
- The one exception to the port's rule goes upwards: from `http://nas` (port 80) to `https://nas` (port 443), the same name. That's a Jellyfin or Plex server behind a proxy that asks for HTTPS.
- Never downwards: such a header doesn't go to the media's host over HTTP when the media address is HTTPS, nor to the page's host over HTTP when the page is. A page on HTTPS whose media address is HTTP is another matter: yt-dlp gave the headers for that address, so they go to it, as they do with `cast`. A redirect from HTTPS down to HTTP never takes them along, whatever the first address was.
- A link with a name and password in it (`https://me:secret@nas/film.mkv`) plays: they go to that server, as an `Authorization` header, for the addresses that have them, and to no other. `cast` took them for a part of the server's name and failed.
- Once a redirect has led to a server that such a header doesn't go to, it stays away for the rest of that chain, even if the chain comes back.
- The `Referer` and `Origin` yt-dlp gave go as they are, but without a name and password (`https://me:secret@nas/page`), which `cast` sent to every server. One of Beam's own to another site would be the origin only, as a browser's is.
- A redirect's address is followed as it is, with its query: it's the server's choice. Only to `http://` and `https://`.
- An address in a playlist that isn't on one of the stream's own hosts is asked for without a library's token in its query: `apikey`, `api_key`, `x-plex-token`, `x-emby-token` and `x-mediabrowser-token`, in any case. That holds for any link, as with `cast`.
- A header or an address with a line break in it is refused.
- When a header was held back and the answer is 401 or 403, the log says so at DEBUG: the header's name and the host, never its value.

`cast` holds back only the names it knows (`Authorization`, `Cookie` and the media libraries' tokens), and takes their parameters out of a redirect's address.

These sites' headers aren't on the short list (yt-dlp 2026.12.12, by reading its code; nothing was sent):

| Site | Header | With this rule |
|---|---|---|
| BrilliantPala | `X-Key`, for its key server | not played, as today: yt-dlp gives the key's address apart (`hls_aes`), which neither `cast` nor Go reads |
| SonyLIV | `x-playback-session-id` | reaches the playlist's host; segments on another host go without it |
| ShemarooMe | `stream_key` | the same |
| PeerTube | `x-peertube-video-password` | reaches the server; files it keeps elsewhere go without it |
| ESPN | `Authorization` | reaches the playlist's host only, as today |

C3's cases: the same host, the page's host, a third host, a redirect from each to each, HTTPS to HTTP, port 80 up to 443 and back down, another port, an HTTPS page with HTTP media, a picture and its sound on two hosts, a playlist within a playlist, a key's address, `Accept-Encoding`, and whose `Range` goes.

**Where C3 differs from `cast`.**

- The server listens only at the addresses above, and stops listening with the last TV there, or the last link being read. `cast` listened on every address for as long as its service ran. A port that's taken is said at once: `can't listen on 192.0.2.5 port 8765 (Address already in use); is something else casting?`
- The relay answers only a request that names it by its own address (`Host: 127.0.0.1:<port>`), so a web page that points a name of its own at this computer gets a 403.
- It never listens on every address, whatever it's given: without one address that faces the TV, the cast fails with `can't tell which of this computer's addresses the TV can reach`.
- A stranger is told 403 as it connects, before it has asked; with `CAST_DEBUG=1` the log names its address. A request's headers have to come within 10 seconds, and be under 16 KB or so.
- A conversion ends when its TV's door closes. When the TV has shut its side of the connection, it also ends once ffmpeg has had nothing to send for 30 seconds: the TV has probably hung up. `cast` noticed only when it next sent something, so an ffmpeg that waited for a silent server was left running.
- A playlist with too many addresses (over 20,000, or 16 MiB of them, as with `cast`) is refused as soon as that shows, and so is one with over 80,000 entries. `cast` counted at the end, when a small playlist could already have taken gigabytes.
- ffmpeg's last line is in the log without any address in it: the relay's has its key.
- `Access-Control-Allow-Origin: *` goes to Cast devices only, whose player needs it. It's on their SRT subtitles too, where `cast` had it on WebVTT alone.
- A start that isn't a time (`?t=x`), or subtitles that have gone, is a 404, where `cast` dropped the connection.
- A playlist that starts with a byte order mark plays. `cast` took its first line for an address.
- With `CAST_DEBUG=1` the log has each request's line once, with its answer, and not the second line `cast` added for an error; a conversion that ended says `ffmpeg ended` or `the TV hung up`, without ffmpeg's exit code.

**The riskiest behaviours**, as C1 found them:

1. One ffmpeg feeding several TVs: a late TV gets the start that was kept, a slow one mustn't hold up the others, and the leader can change.
2. A newer command taking over from one that's still getting ready. Every slow step has to look whether it has been replaced.
3. Telling a video that ended from one somebody stopped. DLNA never says, so it's a guess from the position and several looks, and real TVs differ from the simulator.
4. Starting, reusing and replacing the service: two clients at once, an upgrade while it plays, and a Python service still running when the Go one arrives. A service that loses the start can still get the lock and the port once the winner has quit (just after `cast quit`, say), so one that's slow to start has to look again whether it's still wanted, or end: which of the two is C4's to choose.
5. The end of ffmpeg: the TV hangs up, a seek, a stop, or a graphics card that fails and hands over to the CPU. None may be left running.
6. The relay: tokens across redirects and playlists, and who may connect.

**What the contract tests can't reach**, so Go's unit tests have to, with a clock of their own: the service's idle end (an hour) and its start deadline (60 s); in a broadcast, the 30 s its start is kept and the 20 s a stuck TV is given; a library server the TV fetches from itself (a loopback address always goes through the relay); the Cast device's YouTube app (starting it goes through YouTube's servers); and NVENC and VideoToolbox.

**The older tests that import the Python.** They can't check Go, so before the switch each is matched with a case, one by one:

| Tests | Become |
|---|---|
| `test_cast_service`: RealService. `test_stdin`: `beam cast --stdin`. e2e: the three that cast | nothing to do: they run `cast` from outside already |
| `test_beam`: CastPlan, CastQueue, CastLinkStart, CastTarget, CastRobustness. `test_stdin`: CastRelay, RelaySecrets, CastClient. `test_chromecast`: CastServicePiece, CastLink, CastPlayer. `test_library`: CastLibrary, and the positions of SetupTests and BrowseTests. `test_cast_service`: ServiceFromAnotherInstall. `test_links`: CastsCopy. `test_log`: the two about `cast`. `test_broadcast`: BroadcastOnSimulators | contract cases (C1 has most) |
| `test_broadcast`: GroupPieces, SharedStream, Client. `test_beam`: CastThumb, and the VideoToolbox plan (C2's table has it). `test_chromecast`: CastTimeout, Control | Go unit tests |
| `test_cast_sim` | stays: it's the simulator's own |

## Decided

1. The old tool names are removed at once, not kept as aliases.
2. Top-level verbs (`beam vol 20`), with the device named first when it isn't the current one.
3. Brand-only features are plain commands (`beam devmode`, `beam adb`).
