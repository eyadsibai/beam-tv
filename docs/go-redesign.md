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
- Step 1 is done. `beam status [--json]`, `on`, `off`, `vol`, `mute` and `unmute` (and `beam tv on|off`) run in Go for an LG TV with no linked speaker, as `beam-core beam`. A first word can name the device (`beam bedroom vol 20`, or a unique prefix), and a command word always wins over a device named like it.
- The binary is still `cmd/beam-core`, not `cmd/beam`, until step 5. The bash `beam` owns the name `beam`, and every package already installs `beam-core` beside it. The bash `beam` runs `beam-core beam` for those commands; whatever Go can't do yet is handed back to the bash `beam` (`BEAM_CORE_DECLINED`, see CONTRIBUTING). Output stays byte for byte as before, including the `lgtv:` prefix on errors, and `beam status` exiting 0 with the TV off.
- Step 2 has begun. `beam pipe` and `beam remote` (and `beam <device> pipe|remote`) run in Go for an LG TV with no linked speaker; the output is the Python `lgtv`'s byte for byte. Pipe still says `{"power": "off"}` first when the TV doesn't answer within 0.7 s (the driver's optional `Knocker`). For now the pipe and the remote are optional `Piper` and `Remoter` sessions in the LG driver, ported from `lgtv`. When a second driver gets a pipe, the protocol moves into `beam`, on `Events`, `Pointer` and `Typer`. The remote reads keys as a stream: several keys in one read and a sequence cut between two reads both work, and it stops at once, with the terminal put back, when the TV goes away while it's idle. The Python one missed those keys, and noticed a lost TV only at the next key press. The bar and the web remote still run `beam tv pipe` (still the Python `lgtv`) until they switch to `beam pipe`.
- `beam app [<name>] [--params JSON]`, `beam close [--home] <app>`, `beam input [<n|name>]`, `beam key <key>…` and `beam notify <msg>` (and `beam <device> …` for each) run in Go for an LG TV, linked speaker or not; the output is the Python `lgtv`'s byte for byte. They're written in `cli` on the `Session` (`Apps`, `Launch`, `Quit`, `Foreground`, `Inputs`, `SetInput`, `Key`) and the optional `Notifier`, so the next driver gets them as they are. `close` quits through `Session.Quit`, then goes back to what was on before through the optional `Recaller` (the driver's "what was on before" store; LG's is `lg-previous.json`, as before); an optional `AppLabeler` names inputs and system apps (HDMI 2, Live TV). A session now keeps LG's pointer socket open for all of a command's keys. One difference: `--params` must be a JSON object (`lgtv` sent any non-empty JSON).
- Decided: `beam apps` stays the favourites list (`BEAM_APPS`, and which of them the TV can open; still Python), in the shape the bar, the Mac app and `beam web` read as `beam apps --json`. `beam apps --all [--json]` lists the apps on the TV: in Go for an LG TV (the same table as `beam app` with no name; `--json` is `[{"id", "title"}]`), in Go for Samsung too (only the TV's own list: its fallback of known IDs is refused) and Android TV (with network debugging, the apps with a launcher entry; without it, the apps Beam knows by name), and "can't list its apps" (exit 2) for the kinds with no app list. `beam tv app`, `input`, … still run the Python `lgtv`, as the web remote, MCP and scenes call them, until those callers move.
- `beam open <url>`, `beam type [--enter] <text>`, `beam gridtype [--replace] <text>`, `beam shot [file|-]`, `beam peek [secs]`, `beam play|pause|stop|ff|rew`, `beam pair` and `beam devmode [renew [--quiet]|status|fetch|set <token>|gui]` (and `beam <device> …` for each) run in Go for an LG TV, linked speaker or not; the output is the Python `lgtv`'s byte for byte. They're written in `cli` on the optional `Opener`, `Typer` (with `Keyboarder`, for the warning when the TV's keyboard isn't open), `GridTyper`, `Screenshotter` (now the TV's own file and its pixels, so a `.jpg` is the TV's JPEG as it came), `MediaKeys` and the driver's `DevModer`; `pair` is `Connect` with `PairAgain`. `beam devmode renew` with no TV named renews every LG TV with a token saved, as the bash `beam` did. The other kinds go to the bash `beam`, which now has these verbs too (passed to the TV's tool). `type` and `gridtype` stay two commands for now, as in `lgtv`. Differences, all where `lgtv` printed a Python traceback: a screenshot the TV answers without its link, `shot` failing to write its file, and a screenshot that can't be fetched or read twice in a row now say so in one line (`lgtv: shot failed: 'imageUri'`, `lgtv: [Errno 2] No such file or directory: 'x.png'`), exit 1; `peek` holds its interval to a million seconds (a longer or infinite one overflowed Python's `time.sleep`); `peek` on SIGTERM closes `mpv` and exits 130 (`lgtv` peek did too, but the bash `beam` that ran it didn't pass the signal on). A failed call to LG's Developer Mode server never names the link, whose query is the token, nor the token itself in any spelling (Go's errors would have; the Python one's don't either), even when LG's refusal says it back (`lgtv` now takes it out there too); one whose answer is cut short says `lgtv: couldn't reach developer.lge.com (IncompleteRead)`, exit 1, where `lgtv` printed a traceback (`http.client.IncompleteRead`). A scene named like one of the new command words (`play`, `pause`, `open`, …) is now shadowed by the command; `beam scenes` and `beam doctor` say so and how to rename it, as for `notify` in step 2b.
- `beam youtube <url|id>` and `beam youtube search [--on-tv] <query>` (and `beam <device> …` for each) run in Go for an LG TV, linked speaker or not; the output, errors, exit codes and stdin handling are the bash `beam`'s and the Python `lgtv`'s byte for byte. Playing is the driver's optional `YouTubePlayer` (DIAL and YouTube's lounge, no session; a TV that's off is woken first, and what was on is noted for `beam close`). A search listed here runs `yt-dlp` from Go (`shared/youtube`, the search on its stdin, never on a command line), whatever the TV, though Go takes it only for an LG TV for now; `--on-tv` is the driver's `AwaitOner` (wake a TV that's off and wait for it) and the session's `YouTubeSearcher`. Neither prints or logs the search or a link: `yt-dlp`'s errors say "the search" and "the link" instead (`searchError`, tvcommon's `search_error`), and its stderr goes to the log at DEBUG with the lines about the search left out (`hideSearch`). Differences: `yt-dlp` answering with something that isn't JSON says `beam: yt-dlp's answer isn't JSON`, exit 2 as before (the bash `beam` said `beam: Expecting value: …`; only `lgtv ytsearch` printed a traceback); and, where Python printed a traceback, `yt-dlp` running past a minute says `beam: Command 'yt-dlp' timed out after 60 seconds`; a malformed saved MAC address says why, exit 1. Ctrl-C while `--on-tv` wakes the TV exits 130 quietly, as it already did once connected (`lgtv` printed a traceback while waking). A line of white space only is judged as bash judged it, in the locale (`LC_ALL`, `LC_CTYPE`, `LANG`): in a UTF-8 one Unicode's spaces count, except the no-break ones, as glibc's.
- Samsung (phase 3, #98) is in Go but for its callers (part 5): every `beam` command (and `beam <device> …` for each, and `beam tv on|off`) runs in Go for a Samsung TV, as for LG (status, volume, mute and `remote` with no linked speaker; `pipe`, which Samsung hasn't, says so with one or without), but `devmode` and `youtube search` (whose `--on-tv` the bash `beam` refuses for any TV but LG's), `beam pair <address>` (which adds the TV at it), and `beam tv <command>` but `on` and `off`, which still go to `samsungtv` until part 5, in the `samsung` driver; the output is the Python `samsungtv`'s byte for byte, `samsungtv:` prefix included. A session is lazy: status, volume and power use REST and DLNA only, so they never make the pairing prompt appear; a key, the app list or a launch opens the remote WebSocket, pairing on first use as before. Volume and mute go to the TV's DLNA in-process, where `samsungtv` ran `dlna`. `beam input` with no argument opens the TV's source menu, as Samsung can't list its inputs (the driver's `InputMenu`); `beam input <n>` is HDMI n. Its TLS is what Python's took: TLS 1.2 at least, forward-secret suites only (not the RSA key exchange old LG TVs need), and a TV that says nothing in 10 s, paired or pairing, has timed out, as with samsungtvws. Differences: `beam app <name> --params JSON` says the TV can't open an app with `--params` (exit 2), before it looks the app up (no request reaches the TV, so no pairing prompt), where `samsungtv` took the words and the JSON as the app's name; a refusal at the TV is said with its event and sender only (`{'event': 'ms.channel.unauthorized', 'from': 'host'}`), never anything else it sent; a TV whose REST answers but whose DLNA doesn't leaves the status's `volume:` line out, where `samsungtv` printed `volume: ` with no end of line before dlna's error; an address Beam can't make a URL of (a stray `%`, a space) says "the TV's address isn't one Beam can connect to"; `beam key` waits nothing after the last key, as `samsungtv` did (the driver spaces keys itself: `KeyPacer`). Part 4 added `youtube` and `open` (the YouTube app by deep link, the browser, over the remote WebSocket's `ed.apps.launch`; the link is never said in an error or the log), the media keys, `remote` (samsungtv's help and keys; the WebSocket opens at the first key), and `pair` (the driver's `Pairer`: the TV is checked over REST, the token replaced only once it lets Beam in). What Samsung can't do (#98's Q2) is a deliberate change: `notify`, `pipe`, `close`, `type`, `gridtype`, `shot` and `peek` say `beam: the <tv> (samsung) can't <what>`, exit 2, whatever they were given and before anything reaches the TV, where `samsungtv` said `notify isn't available on Samsung TVs` or `unknown command '<cmd>'`, exit 1 (`beam tv screen` still says samsungtv's line, until part 5). `beam remote` ends at the end of its input (a terminal that went away), where samsungtv read nothing on and on; a read that fails says `samsungtv: can't read the terminal: <why>` (an EIO: `[Errno 5] Input/output error`), exit 1. Ctrl-C or SIGTERM during `beam pair` ends it with exit 130 after its clean-up (the file it paired into goes); one that comes once the TV has paired doesn't undo it (exit 0). What goes to the TV is written as samsungtvws's `json.dumps` wrote it (its separators and key order, `\uXXXX` past ASCII, `&`, `<` and `>` as they are).
- HDMI-CEC (phase 7, #102, parts 2 and 3): `beam status [--json]`, `on`, `off`, `input`, `vol [N|up|down]`, `mute`, `unmute`, `key`, `play|pause|stop|ff|rew` and `beam tv <command>` (`cectv`'s, with `next` and `prev`) run in Go for an HDMI-CEC TV on Linux, through the `cec` driver, which still drives libcec's `cec-client` (behind a small `bus` interface, so a kernel `/dev/cecN` one can follow). The output, exit codes and what `cec-client` is sent are `cectv`'s byte for byte, `cectv:` prefix and all; so are the commands it refused by name (`app`, `open`, `type`, … "isn't available over HDMI-CEC", exit 1; `pair`, `close`: "unknown command"), which part 4 turns into beam's "can't", exit 2. One `cec-client` at a time: the Go driver takes `cectv`'s own adapter lock (`shared/runtime`, held to `tvcommon.runtime_dir` by a test), so the Python bar pipe and a Go `beam status` never share the adapter. `beam input` takes no argument there: it makes this computer the active source (`ActiveSourcer`). `beam pipe` has a generic version in `cli` for any driver without a `Piper` (`PowerPoller`: `key`, `enter`, `wake` in; `power`, `ready` out); CEC moves to it in part 4, with `remote` and `beam adapters`, until then they (and `beam tv find|host|--help`) run `cectv`. Off Linux, an HDMI-CEC TV still goes to `cectv`, which says it needs Linux.
- Android TV (phase 5, #100, part 3): `beam status [--json]`, `on`, `off`, `vol [N|up|down]`, `mute`, `unmute`, `key`, `input`, `app <name|package|link>`, `open`, `youtube <url|id>`, `play|pause|stop|ff|rew` and `pair [address]` (and `beam <device> …` for each, and `beam tv on|off`) run in Go for an Android TV, through the `androidtv` driver over `remotev2`, with the Python `androidtv`'s output, exit codes and keys byte for byte. What needs network debugging stays with `androidtv` until part 4: `type`, `pipe`, `remote`, `shot`, `peek`, `close`, `apps --all`, what Android TV can't do, `status` and `app` on a TV with `adb=1` (the driver's `Partial`), and `beam tv <command>` but `on` and `off`. Both use the same certificate and config, so a TV paired by one is paired for the other. The driver makes that certificate under a lock, replaces it only when it's missing or can't be used (never when a file just couldn't be read), and takes other users' access off it and its folder. Differences:
  - a TV whose certificate has another MAC address than the one saved at pairing is refused: `a different device answers at <ip>; pair it again with: beam <name> pair`, exit 1. With no MAC saved, or none in the certificate, it connects as before;
  - what the TV reports as an error is said by its field alone (`the TV reported an error (it refused remote_key_inject)`): `androidtv` printed the refused request whole, link or typed text included;
  - `beam pair <address>` saves the MAC address on that TV's line. `androidtv` saved it on the TV that was current before, so its line may hold another TV's: the command above puts that right;
  - `beam app <link>` that the TV refuses says `the TV couldn't open the link`, not the link, with or without `//` (`spotify:track:...`);
  - a certificate without its key says `not paired yet…`, where `androidtv` said the TV doesn't know this machine any more, though it never asked the TV;
  - `beam app <name> --params JSON` says the TV can't open an app with `--params` (exit 2), where `androidtv` took the words and the JSON as the app's name;
  - `beam vol N` goes to 100 at most, as on every TV Go does, where `androidtv` went to the TV's own most (some say more than 100);
  - `beam input 04` says `unknown key 'TV_INPUT_HDMI_04'`, where `androidtv` ended in a traceback;
  - a connection lost partway through `beam vol N` or `beam key ...` says `the connection to the TV closed`, exit 1, where `androidtv` exited 0 with keys missing;
  - `beam key text:...` is an unknown key, its text left out of the error, where `androidtv` typed the text, in capitals (`beam type` does that);
  - Ctrl-C ends every command but `beam pair` by the signal, as for LG and Samsung, where `androidtv` exited 0. `beam pair` still ends quietly, exit 0.
- Not in Go yet: the speaker path, and the rest of the LG commands (`screen`), which sit in `drivers/lg` for the rest of step 2. `beam tv youtube` and `beam tv ytsearch` still run the Python `lgtv`, as the web remote and MCP call them, until those callers move.

Each step is a PR. Main keeps working throughout, because the Python `beam` handles whatever Go doesn't do yet.

## Decided

1. The old tool names are removed at once, not kept as aliases.
2. Top-level verbs (`beam vol 20`), with the device named first when it isn't the current one.
3. Brand-only features are plain commands (`beam devmode`, `beam adb`).
