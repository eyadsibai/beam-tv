# Adding a driver to the Go beam

A driver is one kind of TV or speaker (`lg`, `samsung`, `androidtv`, `cec`, `cast`, ...) inside the one Go `beam`. This page says how to add one. Read [docs/go-redesign.md](../docs/go-redesign.md) first for why the code is shaped this way. Read `internal/drivers/lg` for a complete example.

All current TV and speaker drivers are Go. Preserve the existing CLI contract when changing a driver. One wording for every TV comes after that, in its own PR.

The [v0.12 remote design](../docs/design/remote-controls.md#a-small-shared-contract-before-a-daemon) explains how clients should distinguish unsupported controls from temporarily unavailable ones. Document what the driver can report, especially when it can step the volume but cannot read the level.

## 1. The package

`internal/drivers/<kind>/`, registered from `init`:

```go
func init() {
	device.Register("samsung", device.Kind{New: New, PairWords: pairWords, WakeOnLAN: true, Ports: []int{8002, 8001}, InfoPort: 8001,
		Name: "Samsung", SetupWords: "Samsung: full control", Key: tokenKey,
		Remote: true, MediaKeys: true, OpensApps: true, ListsApps: true, YouTube: true})
}

func New(c device.Config) device.Driver { ... } // c: kind, host and fields from [tv.<name>]
```

`device.Kind` is what Rimokon has to know of the kind without opening a TV: facts that are the same for each TV of the kind. `device.About(kind)` reads them. What takes the open TV, or its settings, is an interface (section 2). A yes or no there (`Alerts`, `YouTube`, `QuickPipe`, ...) says that the driver or its session has the interface, for the commands that have to know before there is one: set it with the interface. One that's left out means "no", so a kind that doesn't say `Remote` is something to cast to, and no more. `Key` or `SharedKeys` names what pairing leaves on this computer (`device.Paired`). `internal/drivers/kinds_test.go` holds the facts against what the driver does.

`cli` imports each driver for its side effect (`_ ".../drivers/lg"` in `cli.go`). Add yours beside it, and the kind to `OwnKinds` and `TVKinds` in `shared/config`. A test that asks about a kind has to import its driver: `About` stops it otherwise.

No other code asks which kind a TV is: it asks `device.About(kind)` what it can do. The few places that still name one are listed with their reasons in `internal/ci/kind_names_test.go`, which fails for a new one.

Build only on what's shared, and add to `shared/` whatever a second driver would also need:

| Package | What it gives a driver |
|---|---|
| `device` | the interfaces below, the typed errors, the registry |
| `dlna` | `Volume`, `SetVolume`, `GetMute`, `SetMute`, `State`, `Seek` on any DLNA renderer. They return errors and never exit; an error's text is what the dlna tool says after `dlna: ` |
| `shared/apps` | the apps Beam knows by name and their IDs per kind (`Find`, `Known`, `App.IDs`); the favourites (`apps` in config.toml) and which of them a TV can open (`Check`); what to call the app on a TV's screen (`ScreenName`) |
| `shared/term` | the raw terminal for a remote: `Get`, `Set` (at once: it never waits for output nobody reads), `MakeRaw`, `Readable`, `Interruptible` |
| `shared/ws`, `ws/wstest` | WebSocket client (TLS with self-signed certificates and the RSA suites old TVs need), and a fake server for tests |
| `shared/netdial` | every connection and name lookup: `Dialer` for `net.Dialer`, `DialTLS` for `tls.Dialer`, `LookupIPAddr`, `ResolveUDP4`. A release has no cgo, and Go alone doesn't find a `.local` name on Linux; a test fails if `net` or `tls` dials anywhere else |
| `shared/wol`, `shared/discover` | Wake-on-LAN, and BEAM_NO_DISCOVERY's switch: `discover.Off()` turns off mDNS (`discover.MDNS`) and any search for a device Beam wasn't given the address of; `discover.Allowed(addr)` gates broadcasts (`wol.Send` sends only to loopback when it's off). Neither gates a unicast connection to an address that's set up: the driver's own WebSocket and REST, `dlna`'s SSDP and SOAP. A driver that adds a search or a broadcast must check them itself |
| `shared/follow` | finds a device whose address changed. `Way.Use` for one that proves who it is while connecting (LG, Samsung, Android TV); `Known` for one that only gives an id: it's followed when the id and the MAC address both match, and `Known.Where` is asked before anything is sent. Status passes `look` false: it never searches |
| `shared/pair`, `config.WritePrivate` | `pair.Path(kind, tv, what)` for keys and tokens, written 0600 |
| `config.AddressVariable`, `config.OtherAddress` | the variable that gives a kind of TV another address for one command (`LGTV_HOST`, ...), and what it says: a new kind's goes in that table |
| `shared/connect`, `shared/previous`, `shared/image` | staggered connect, the "what was on before" store, screenshots |
| `shared/youtube` | pasted YouTube links (`ParseID`, `Start`, tvcommon's rules), the `yt-dlp` search, and YouTube's lounge: `PlayOn(screen, ...)` tells the app with that screen id what to play, until it says it plays (LG); `PlayOnce(screen, vid)` tells it once, as casttube did (Google Cast). Finding the screen id is the driver's (LG: DIAL; Google Cast: MDX) |
| `shared/urlopen` | HTTP as the Python tools' `urllib.request.urlopen`: its error words (`HTTP Error 404: Not Found`, `<urlopen error ...>`), a per-operation timeout, never the link in an error (`Scrub`), and urllib's redirects (a POST isn't sent again on a 307 or 308), except that a request with a query, a body or a header of its own is never followed to another scheme, host or port |
| `shared/castv2`, `castv2/casttest` | a Google Cast sender: TLS to port 8009, `CastMessage` by hand, heartbeat, virtual connections, request ids, the receiver, media and YouTube MDX namespaces, and eureka_info's name and model; and a fake device for tests |
| `shared/runtime` | `Dir(name)`: a private folder for sockets and locks, as `tvcommon.runtime_dir` makes it (`$XDG_RUNTIME_DIR/<name>`, else a checked `/tmp/<name>-<uid>`); `Lock(path, wait)` (`LockContext` to give up with a ctx): an `flock` the Python tools' locks on the same file exclude, `ErrBusy` once `wait` has passed |
| `shared/pbwire` | the protobuf wire format, by hand: `Append*` for fields (the `3` forms leave a proto3 zero value out), `Parse` into fields, and `AppendFrame`/`ReadFrame` for varint-framed messages on a stream. Write fields in the order the `.proto` numbers them and the bytes match protobuf's own; hold them to golden bytes from the reference library |
| `shared/rimokonlog` | `LogSafe(component, level, safe, message)`: our own words in `safe`, anything from the TV or the network in `message` (redacted) |

## 2. The interfaces

`Driver` (`Info`, `Connect`) and `Session` (status, power, volume, keys, apps, inputs, `Close`) are required.

Report failures with the typed errors. `cli` turns them into words and exit codes in one place (`report` in `internal/cli/commands.go`), so a driver never prints:

- **`ErrUnsupported`**: the kind of TV can't do this at all (Samsung can't list its inputs). Return `device.Unsupported("list its inputs")`, from any method, `Connect` included. `beam` says `beam: the <tv> (<kind>) can't list its inputs`, exit 2, the same line for every kind. A kind with no apps, inputs or keys at all can embed `device.NoApps`, `device.NoInputs` or `device.NoKeys` in its session instead of writing those methods (CEC, Chromecast and DLNA do); a method the driver defines itself wins.
- **`ErrCantDo`**: the TV can't do it now, for a reason the user can fix (no MAC address saved yet, no media control by that name). Said in the kind's voice, exit 1.
- **`ErrSaid`**: the driver has said it all on its output (`beam tv adb status` when it isn't set up): exit 1, nothing more printed.
- **`ErrOff`, `ErrUnreachable`, `ErrNoAnswer`, `ErrRefused`, `ErrBadReply`, `ErrNotPaired`, `ErrBusy`**: said in the kind's voice, exit 1. `ErrBusy` is another command using what only one can use at a time (HDMI-CEC's adapter); the pipe asks again later. A refused or unanswered request reads `<tool>: <command> failed: <why>` when the voice says so (section 3).
- **`ErrUnconfirmed`, `ErrSuperseded`**: `Mute` sent the change but the TV hasn't confirmed it (said, exit 0), or a later mute or unmute replaced it (said, exit 1).
- **Nobody typed it** (`pair.ByItself` on the context: the phone's page, an AI app, `rimokon mpris`, a timer, and `status --json` and `apps --json`): before a driver has the TV ask whether to pair, it looks at `pair.MayAsk(ctx)`, and returns `ErrNotPaired` when it mayn't. A key that the TV has refused (`pair.Refused`, noted beside the key for that key and address) isn't shown again then: `pair.NotPaired` says so. A TV that's silent or hangs up hasn't refused anything. What an app or a page runs again and again (`pair.IsOverAgain`: `status --json` and `apps --json`) waits a while before it shows the key to a silent TV once more (`pair.WaitForSilent`), and nothing else does. A TV that answers its status without pairing sets `Status.NotPaired` when it's known not to take keys.
- **`ErrAdapterTimeout`**: an HDMI-CEC adapter that stalled, under an `ErrNoAnswer`. **`ErrPairPromptTimeout`**: nobody answered the TV's pairing prompt; it is an `ErrNotPaired` too.

`cli` imports a driver only to register it (`internal/ci` checks this), so an error that a command has to know apart belongs in `device`.

Use `device.Errorf(kind, msg)` or `device.Wrap(kind, msg, err)`; `msg` is what the user reads. While a port keeps a Python tool's words, a failure that tool let another tool say (samsungtv ran `dlna`, whose `dlna: ...` came through) is a `*device.ToolError{Tool, Err}`: `beam` says `<Tool>: <Err>`, exit 1.

A `Status` from a TV that answers but isn't on (Samsung's standby) comes with `ErrOff`: `beam` prints its lines and nothing on stderr, as the power line says it.

The optional features are separate interfaces. Implement one only when the TV can do it (all are in `internal/device/device.go`):

- **On the Driver** (they work without a session):
  - `Waker`: turn on a TV that's off.
  - `PowerOff`: turn off without a session (`TurnOff(ctx) (msg, err)`). For a TV whose power key toggles: check it's on first, and say `already off` if it isn't. `beam off` uses it instead of `Session.Power(false)`, after `Prompter`, as for a connect.
  - `Prompter`: where pairing prompts go while connecting.
  - `Knocker`, `DevModer`, `YouTubePlayer`, `AwaitOner`, `MessageWaker`.
  - `ToolCommander`: commands of the TV's kind that beam has no word of its own for (HDMI-CEC's `find` and `host`), run by `beam tv <verb>` without a session.
  - `Supporter`: whether the kind works on this computer at all (HDMI-CEC needs Linux). `beam` asks before anything else about the command, so every command but `--help` says the same.
  - `ActiveSourcer`: a TV that can only be switched to this computer (HDMI-CEC); `beam input` does that, without a session.
  - `AppOpener`, `AppCloser`, `AppLister`, `TextTyper`, `Seeker`: `beam app <words>`, `close`, `apps --all`, `type`, and `beam tv playing` and `seek`, for a TV that does them without a session of beam's, because it finds the app before connecting, or goes over something else (Android TV's network debugging). `beam` checks the arguments and prints; the driver does the rest. `AppLister` returns a note when the list is only the apps Beam knows.
  - `Screenshotter` and `Remoter` may be on the Driver too, for the same reason: `Shot` then gives a PNG file with no pixels (`Data` alone), and `Remote` checks the terminal before it connects. `PeekChecker` says, before `beam peek` opens its window, that there'd be nothing to show.
  - `KeyChecker`: check every key's name before any is sent (`beam key up nope` sends nothing).
- **On the Session:**
  - `FallbackApps`: the apps Beam knows IDs for on a TV that won't list its own (`Apps` is `ErrUnsupported`): `beam app` with no name lists those (Samsung). `beam apps --all` still says the TV can't list its apps.
  - `KeyPacer`: a driver that spaces key presses itself: `beam key` adds no 150 ms wait of its own after each key (Samsung's keyGap).
  - `NoQuit`: a TV that can't close an app: `beam close` says so before it asks the TV anything (Samsung). The other commands a TV can't do (`notify`, `type`, `gridtype`, `shot`, `peek`, `pipe`) check for their interface first, so they say "can't" whatever they were given.
  - `Pairer` (on the Driver): a pairing of the driver's own: `beam pair` runs `Pair`, which may tell the user something first, and prints the line it returns (Samsung: the TV checked over REST, the token replaced only once it lets Beam in). Without it, `beam pair` connects with `PairAgain` and says `paired.`.
  - `CodePairer` (on the Driver): pairing with a code the TV shows (Android TV): `beam pair [address]` runs `PairWithCode`, which asks for the code on `out`, reads it from `in`, and returns the line to print. Ctrl-C ends its context, and `beam` then ends by the signal.
  - `NoLaunchParams`: a TV that can't open an app with parameters: `beam app <name> --params` says so before the app is looked up, so nothing reaches the TV (Samsung).
  - `InputMenu`: a TV that can't list its inputs but has its own menu of them (Samsung's source menu): `beam input` with no argument opens it. On a TV that can't list its inputs, `beam input <n>` asks `SetInput` for an `Input` whose ID is `HDMI_<n>`.
  - `AppResolver`: find the app the user named your own way (`Resolve(ctx, words)`). For example: the TV's list, then the IDs in `shared/apps` the TV says it has, then the words as an ID. `beam` says "no app named" for blank words before asking it. An app it can't find is an `ErrRefused` whose message is the sentence to say. Without it, `beam app` matches on `Apps()`.
  - `Leveler`: a volume set a step at a time, which may stop short; `beam vol N` prints the level reached.
  - `PowerPoller`: whether the TV is on, asked quickly and often. With it, a session that isn't a `Piper` gets beam's own `beam pipe` (`internal/cli/pipe.go`): `key NAME`, `enter` and `wake` in; `{"power": "Active"|"Standby"}` when it changes, and `{"ready": true, "keyboard": false}`, out. The ready line adds `"info": false` for an `InfoKeyer` whose TV doesn't act on INFO. LG keeps its own `Piper` until its pointer and keyboard move onto `Events`, `Pointer` and `Typer`.
  - `InfoKeyer`: whether the TV acts on beam's INFO key, the remotes' ⓘ. `InfoKey() == false` (HDMI-CEC: no TV is documented to act on DISPLAY_INFORMATION) has beam's pipe say `"info": false`, and the remotes grey their ⓘ. INFO is still sent when asked for.
  - `Idler`: a session that holds what other commands need (HDMI-CEC's adapter): beam's pipe calls `Release` once it hasn't used it for `IdleAfter`, and the session's next call takes it again.
  - A remote's key must never reach the TV late (`Remoter`, `Piper`, and `Key` under beam's own pipe). The press comes in the context: call `keypress.Go(ctx)` just before the key goes to the TV, after every wait (for a connection, an answer, a lock), and send nothing when it returns an error. Don't ask it before a key's release or for text: those always go. Connecting is wrapped in `keypress.Opening(ctx)`, also where a driver connects only when a key needs it: a key pressed before it's done gets 3 s, not 1. A single command's key has no press, so `Go` lets it through. `rimokon web` sends a press through the pipe with a number and its age (`@7:850 key UP`), and the pipe answers `{"id": 7, "sent": true}` only once the TV's system has it (`keypress.Line`): a `Piper` calls `line.Answer(ctx, err, links...)` after each line. For a kind without a pipe, and for volume, mute and play/pause, it runs a command, which has the press in its context too: it's cancelled after 3 s unless `Go` let the key through, so `Key`, `Media` and `SetVolume` must heed the context and return an error when a press didn't arrive (`keypress.Arrived`, or the `Link`'s). The remotes of a new kind go into `internal/contract/latekeys`, whose tests hold the simulated TV behind a `simkit.Gate`.
  - Over the network, ask the connection's `keypress.Link` instead (`link.Send(ctx, write)`, around the write itself), for text too. The system keeps what it couldn't deliver and sends it once the network is back, so a Link has it end the connection when a key goes unacknowledged for a second, or text for 10. Make it with the connection (`keypress.NewLink`), and call `End` when reading fails, before the connection is closed. If the remote ends with its connection, wrap the error in `keypress.Ended`, which says when text was lost. Add the kind to `internal/drivers/lostnet`.
  - `AppLabeler`, `Recaller`, `Remoter`, `Piper`, `Notifier`, `Opener`, `Typer`, `Keyboarder`, `GridTyper`, `MediaKeys`, `Screenshotter`, `Pointer`, `Events`, `YouTubeSearcher`.

`Status.Name` is the TV's own name and model, printed as the `tv:` line. Leave it `""` if the TV's tool never printed one (LG's didn't).

Keep a session **lazy** when connecting can show a prompt on the TV. `Status`, volume and power should never make a pairing prompt appear.

## 3. The wording table

`internal/cli/voice.go` holds each kind's **voice**: how its Python tool worded things. Add an entry when you port a kind:

```go
"samsung": {tool: "samsungtv", command: "beam tv", usages: map[string]string{
    "key":   "key UP|DOWN|ENTER|RETURN|HOME|... (several allowed)",
    "input": "input [N]   (N = HDMI number)",
}},
```

- `tool` is the prefix of every message (`samsungtv: ...`), and `command` what the usage lines name, once the Python tool is gone (`usage: beam tv key ...`).
- `failedAs: true` makes a refused or unanswered request read `<tool>: <command> failed: <why>` (LG). With `false`, the driver's error is the whole sentence (`<tool>: <why>`, Samsung). Word your errors to match.
- `usages` holds only the usage lines that differ from the shared ones (`usages` in `voice.go`).
- A kind whose tool sat behind a function of the bash `beam`'s own (Google Cast's) also keeps what that function said itself, as `beam: ...`: its catch-all for the commands it didn't pass on (`wrapper`, `wraps`, said without connecting), its line when `beam on` finds the TV not answering (`notOn`), and its check of `beam youtube`'s arguments (`youtubeUsage`). `badVolume` is a tool that printed the level alone and refused anything but N, up and down (chromecast.py); `noAppList` is a kind whose `apps --all` the bash `beam` refused without connecting.
- `plainVolume: true` prints the volume as the `dlna` tool did (`N` from `vol`, `volume: N` in status), as `samsungtv` let it.
- The rest say how the tool behaved where it differed from `lgtv`: `argsFirst` (it checked a command's arguments before reaching the TV), `levelOnly` (`vol` printed the level alone), `joinedVolume` (no space after the level in `volume:  20`), `usageFirst` (the commands that checked their arguments before reaching the TV, when not all did), `verbs` (its own commands: any other is "unknown command '<verb>'; see: <tool> --help", exit 1, as it said), `cant` (the commands it refused by name, and what beam says the TV can't do for each: `beam: the desk (cec) can't open apps`, exit 2), and `help` (`beam tv --help`, and `beam tv` alone: the tool's own help).

A kind with no Python tool (Roku, say) needs no entry. It speaks as `beam`.

Register the new kind and its aliases in `shared/config` and its driver in `cli.go`; every driver is called directly by the Go dispatcher. Add its supported operations and help to the CLI and its completion, and keep the exit codes consistent with the other drivers. A kind whose session holds a process or a device (HDMI-CEC's `cec-client`) goes in `stoppable`: its commands then run until SIGINT, SIGTERM, SIGHUP or SIGPIPE, the session's calls must give up when ctx is done, and `Close` must stop what it holds.

## 3a. Speakers

A speaker (Sonos, HEOS, MusicCast) isn't a TV: `beam` asks it its volume, sets it, mutes it, and asks what it plays. So it has its own small interface and registry in `device` (`speaker.go`), not a `Driver` and a `Session`:

```go
func init() {
	device.RegisterSpeaker("sonos", device.SpeakerKind{New: New, Port: defaultPort, ID: ID, Search: Search, Transport: true})
}

func New(c device.SpeakerConfig) (device.Speaker, error) { ... } // c: kind, host and fields from [speaker.<name>]
```

- `ID` asks the speaker at an address for the id it keeps for good, and `Search` is the UPnP device type it answers to: with both, `shared/follow` finds it again after its address changed. A speaker that gives no such id has `Knock` in place of `ID`: whether it takes a connection, made as its commands make theirs. It's then known by its MAC address alone. Leave all three out for a speaker that shouldn't be followed.
- `Speaker`: `Info`, `Volume`, `SetVolume` (a level, or `Step` in **points** of volume: `cli` passes ±5 for `vol up|down`, where a TV's step is one key press), `Mute` and `Status` (volume, mute and playback, any part of which may be missing). Each call is a request of its own; there's no session.
- A Denon/Marantz `denon-avr` reports `ReceiverStatus` with native dB, minimum, power, input and sound mode. Its optional `ReceiverSpeaker` exposes explicit dB control. The `Speaker` percentage methods refuse percentage writes for this kind. `ReceiverLinkPower` may run only for an exact configured TV link with explicit power opt-in. Linked wake may select its configured input. One-shot IP Control cannot establish receiver continuity, so TV off leaves the receiver alone and no durable power claim is recorded.
- Optional: `SpeakerReader` (the mute, and what plays, each asked alone), which every kind has for direct speaker commands, and `SonosCommander` (that and `beam sonos`'s own `relative_volume`).
- Errors are `*device.Error` whose `Msg` is the whole sentence, in the kind's voice (`speakerVoices` in `cli/speaker.go`: the prefix, and how a bad volume is said). That sentence may quote the speaker, so it goes to stderr only. The log gets Beam's own words from the error's kind: `ErrNoAnswer` (no reply), `ErrRefused` (the speaker said no), `ErrBadReply` (it answered without what was asked), `ErrCantDo` (it can't be used as it's set up).
- A setup the driver can't use at all (a bad `port=` or `pid=`) is `New`'s error, a plain sentence: for HEOS and MusicCast `cli` says it in the kind's voice, after checking the volume asked for, and exits 2 (`saysSetup`). What's found out only when it's used (a bad address or `zone=`) is an `ErrCantDo` from the methods, exit 1.
- What the drivers share is in `drivers/speaker`: an HTTP transport that goes to the speaker and nowhere else, the address and `port=` checks, `Printable` (a speaker's text on its way to the terminal), and Python's words for a failed connection. Their tests start from `speaker/speakertest` (a scratch home, and a dial held to loopback).
- HEOS (`drivers/heos`) is a line of text a command over TCP 1255; MusicCast (`drivers/musiccast`) is JSON over HTTP. Both hold a whole command to 4 s, connecting and every request included, and a reply to 256 KiB. An error never holds Go's own text for a reply it couldn't read, which quotes the speaker.
- The Sonos driver differs from `sonos.py`, the Python Beam had before it, on purpose in a few places, kept to the minimum: no HTTP proxy from the environment, no redirects followed (urllib followed 301, 302 and 303 as a GET; here a 3xx is a refusal like any other status that isn't 2xx), a number past Go's `int` is refused (Python's `int()` had no limit), and a non-decimal digit in a reply (`²`) is a clean error where `sonos.py` crashed. Everything else, error wording included, is byte for byte (urllib wraps only a failure while connecting or sending in `<urlopen error ...>`; one while waiting for the reply is bare, and `soap.go` tells them apart with an `httptrace` hook).
- A speaker needs no TV of a Go kind: `beam vol`, `mute` and `unmute` with a speaker go to it whatever the TV (`cli.run` resolves the speaker before the TV kind check), and `beam sonos` needs no TV at all. `beam status` asks the speaker while it asks the TV; a speaker that fails is a `?` in its line (`reachable: false` in the JSON) and a DEBUG line in the log, never an error. Everything else is the TV's, whatever speaker is linked.

Each kind is added to `speakerVoices` (`cli/speaker.go`) in the PR that lands it, with its Go simulator under `internal/sim` and contract coverage in `internal/contract/speakers`.

## 4. The contract tests

A contract test runs the real `beam`, in a scratch home whose TV is a simulator, and checks stdout, stderr, the exit code and what the TV got, byte for byte. Write a new kind's in Go, as below. The kinds that came from Python have theirs in `tests/contract/` until each moves ([#197](https://github.com/eyadsibai/rimokon/issues/197)); that's the second half of this section.

### In Go

Two pieces:

- **The simulator**, `internal/sim/<kind>`: a pretend TV for the driver to talk to, with `Start(Options)`. It satisfies `contract.Simulator`, so every kind's is asked and changed the same way: `GET /_sim/state` is what it shows and what it was sent, and `POST /_sim/set` changes it, the ways a TV goes wrong included. `internal/sim/atvremote` is one. (HDMI-CEC has no TV to talk to: `internal/sim/cecclient` stands in for the program the driver runs.)
- **The suite**, `internal/contract/<kind>`. It starts as one file:

```go
//go:build linux || darwin

package roku

import (
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	rokusim "github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

// newTV is a home whose only TV is a simulator of its own.
func newTV(t *testing.T) (*contract.Home, *contract.Sim) {
	t.Helper()
	t.Parallel() // nothing is shared, so the tests run side by side
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return rokusim.Start(rokusim.Options{Host: contract.Loopback(t, rokusim.Ports...)})
	})
	h := contract.New(t)
	h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'roku'\nhost = '" + sim.Host() + "'\n")
	return h, sim
}

func TestMute_TellsTheTV(t *testing.T) {
	h, sim := newTV(t)
	h.Beam("mute").Want(0, "", "")
	var tv struct{ Muted bool } // only the fields this test looks at
	if sim.State(&tv); !tv.Muted {
		t.Error("the TV isn't muted")
	}
}

func TestStatus_ATVThatRefuses(t *testing.T) {
	h, sim := newTV(t)
	sim.Set(map[string]any{"refuse": true})
	h.Beam("status").Want(1, "", "beam: the TV said no\n")
}
```

The rest of what a test needs:

| For | Use |
|---|---|
| another environment, or something to read on stdin | `h.With("NAME=value").Beam(...)`, `h.Input("text\n").Beam(...)` |
| text that isn't the same everywhere | `WantMatch(code, outPattern, errPattern)`; a pattern is for the whole text |
| long output | `Golden(t, "help.txt")`, from the suite's `testdata` |
| a second simulator in one test, at an address of its own or on a TV's own ports | skip first with `if contract.OneLoopback() { t.Skip(contract.TwoSimulators) }`: macOS has only 127.0.0.1, and the second would wait for the first's turn forever (the harness fails it at once). `RIMOKON_TEST_ONE_LOOPBACK=1 go test ...` checks this on Linux |
| `beam pipe`, or a command to interrupt | `p := h.Start("pipe")`, then `p.Write`, `p.Out`, `p.Signal`, `p.CtrlC`, `p.Wait` |
| output nobody reads, as after `\| head -1` | `h.Unread("status")`, a `Process` as `Start`'s |
| `beam remote` | `tm := h.Terminal("remote")`, then `tm.WaitFor`, `tm.WaitRaw`, `tm.Type`, `tm.WantEnd` (the exit code, and the terminal's settings put back) |
| something that takes a moment | `h.Until("the TV to be off", func() bool { ... })`, never a sleep; `h.Within(10*time.Second, ...)` where how soon matters |
| another program `beam` runs | `h.Stub(name, script)`; or one in Go, which `Main` is given and `h.Install(name)` puts on the `PATH` (the CEC suite's `cec-client`) |

When a suite's tests say the same few things about the TV, give them a `home` type of their own with those checks (`wantSent`, `wantUntouched`), as [internal/contract/cec](internal/contract/cec/cec_test.go) does. Name a test for what it shows: `TestVolume_StopsOncePastIt`. One that holds `beam` to something it shouldn't do, until that's fixed, has Today in its name and says what should happen: `TestClientGone_Today_TheBashBeamsStatusGoesOn`.

Run them as CI does, where what a test lacks fails it rather than skips it:

```sh
RIMOKON_CONTRACT_STRICT=1 go test -race ./internal/contract/...
```

To see that a suite would catch a mistake, make one: change a line of the driver and run it. A change that nothing catches is a test to write.

### A new device contract

Add a sealed Go contract suite under `core/internal/contract/<kind>` using a simulator or local stand-in. Test the real `beam` CLI, including output, exit status, device requests, pairing and refusal cases. Set `RIMOKON_BIN` to the absolute path of a packaged executable when checking an artifact; use `-count=1`. Keep historical fixture expectations stable and use Go tests for new Go behavior.

## 5. Hermetic tests (strict)

A Go test once woke a real TV through the real config, so these rules are not optional:

- **Every Go test package that can read settings has a `TestMain`** that points `HOME` and every `XDG_*` at a temporary folder. It also sets `BEAM_TV=""`, your `<KIND>_HOST=""` and `BEAM_NO_DISCOVERY=1`. Copy `internal/drivers/lg/main_test.go`.
- **Nothing leaves loopback.**
  - Fakes are `httptest` servers or `ws/wstest` on `127.0.0.1`, or a `127.x.y.z` address of the test's own (Linux only; skip elsewhere).
  - `discover.Off()` is on in test binaries, but it only stops searches and broadcasts (section 1): a unicast connection in a test must go to a fake on loopback.
  - `wol.Send` only reaches loopback there; set `BEAM_TEST_NO_WOL=1` to build the packet and send nothing.
  - In a test of something else, a slow computer mustn't make a key too old to send: set `BEAM_TEST_KEY_WAIT=3600` (the contract homes do). With `0`, every key is too old.
  - A real broadcast runs only inside `scripts/tv-emulator run` or the sealed network ([native lab checks](internal/contract/labcheck_test.go)).
- **No secrets in output.** Never put a token, key, MAC, link or a TV's raw reply in an error or a log message. Build errors from your own words plus the net/TLS error. Give TV replies to `rimokonlog` only as its redacted `message`. Add a Go contract case to the relevant suite under `internal/contract` that fails if any of them shows up.
- **Never against a real TV.** The simulators are the target. Checks on a real TV are deliberate and done by hand, never by a test.
- `go test -race ./...`, `gofmt -l .` (empty) and `go vet ./...` must pass.

## 6. One PR per part

Port in mergeable parts, each with no change in behaviour until its own:

1. contract tests and simulator modes;
2. shared groundwork;
3. the core commands;
4. the rest;
5. switch the callers and remove the Python tool.

Each PR updates the docs it affects (README, `skills/beam`, `docs/`, the site).
