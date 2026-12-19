# Contributing to Beam

Issues and pull requests are welcome, especially [reports of which TV models work](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml), [letter-grid layouts for more apps](https://github.com/eyadsibai/beam-tv/issues/new?template=grid_layout.yml), and more TV brands.

A change people will notice also updates the README or [the guides](docs/), [the agent skill](skills/beam/SKILL.md) and, if it shows there, [the website](site/index.html), in the same PR. They describe what Beam does; how it does it belongs here.

A change to how the website, the logo or the README looks follows [the design system](docs/design.md): the colours, the type and the rules for using them.

## How Beam is put together

The single Go executable `beam` handles every TV, speaker, caster and screen command. Compatibility names also work as links to the same executable and list their commands with `--help`:

| Tool | What it does |
|---|---|
| `beam` | One command for all of it: `beam setup`, `status`, `tv`, `cast`, `vol`, `screen`, `firewall`, and scenes you write (`beam movie`). `beam mpris` puts the TV in your desktop's media keys and player widget |
| `cast` | A background DLNA caster: a queue that survives restarts, resume where you stopped, subtitles from `.srt` files or the video itself, web links through `yt-dlp`, and hardware 4K 10-bit HEVC transcoding (VA-API or NVENC, VideoToolbox on a Mac, with a CPU fallback) |
| `dlna` | A small UPnP/DLNA client and HTTP Range server, with no dependencies. Written in Go, in `beam` |
| `tv-screen` | The compatibility name for `beam screen`. The TV as a wireless screen, with Sunshine and Moonlight: **extend** (a 4K@60 extra Hyprland monitor with its own workspaces) or **mirror** (the TV shows your screen). Opens Moonlight on the TV straight into the stream, switches layouts live, routes the audio, and puts the TV back on what it was showing when you stop. [Setup](docs/wireless-screen.md) |
| `apps/linux` | The [remote app for Linux](docs/omarchy-and-mac.md#the-remote-and-the-caster-on-linux): the floating remote and the caster, a [Quickshell](https://quickshell.org) app that `beam remote --window` and `beam cast --window` open. Its own `Beam/` style and widgets follow the Omarchy theme inside Omarchy. In English and Arabic; `core/internal/contract/linuxapp` loads it offscreen |
| `eyad.beam` | The [Omarchy bar widget](docs/omarchy-and-mac.md#on-the-omarchy-bar): its panel opens the remote app. Plus a **TV** submenu in the Omarchy menu. In English and Arabic |
| `Beam.app` | The [macOS menu-bar app](docs/omarchy-and-mac.md#on-a-mac-the-menu-bar-app): power, volume, scenes and the TV picker in the menu bar, and the same remote and caster windows |

Each TV kind is a Go driver in `core/internal/drivers` and its public commands are in `beam tv`. The shared config package resolves device names, kinds and settings. `dlna` provides UPnP for casting-only TVs; the speaker drivers are `sonos`, `heos` and `musiccast`. The command entry point is `core/cmd/beam`.

## Logging

All of Beam writes one log, `~/.local/state/beam/beam.log`, in one line format: time, component, level, pid, message ([what users see](docs/using-beam.md#the-log)). New code logs through the helper for its language, never its own file:

| Where | How |
|---|---|
| Go | `beamlog.LogSafe("beam-core", "INFO", "safe words", err.Error())` (`core/internal/shared/beamlog`) |
| QML, the Mac app | `svc.log(level, message)` and `logFailure` (through `beam log plugin LEVEL --stdin`, which redacts it all); `BeamLog.write("mac", "WARN", safe: ..., message)` in `Shell.swift` |

Levels: `ERROR` something failed, `WARN` something odd that Beam got past, `INFO` what happened (a command, a connection, a cast starting), `DEBUG` detail for a bug hunt, written only with `BEAM_DEBUG=1` or `BEAM_LOG_DEBUG=1`. Something that runs every few seconds logs at `DEBUG`.

Never log a link, a search, typed text, a file name or path, a library title, anything from stdin, a key, a token or a MAC address. Every helper takes two parts:

- **safe**: words your code chose, kept as they are. Only Beam's own words go here: a command's verb, a state, a count, an IP address, a TV's name, a path from a fixed set. Never an argument, a file name, an error's message or anything a person typed.
- **message**: anything else (an exception's text, a tool's stderr), which always goes through the redactor (`beamlog.Redact`, `BeamLog.redact`). It takes out links, quoted text, paths and file names, MACs, keys and any `token=` value (and, the TV pairing keys and tokens in `~/.config/beam/keys/` wherever they are; library tokens are the library code's to scrub), but it can't know a title or a search that's neither quoted nor a path: when free text may hold one, log your own words instead (as `LibraryError`'s and cast's `NamedError`'s `log_message` do).

The Go and Swift redactors have the same rules. Change them together, with a case in `tests/redact_corpus.json`, which both run (the Swift one in CI's macOS job). The Go logging contracts and the retained `tests/test_log.py` cases run flows with secrets in their input (links, searches, typed text, file names, library titles, the bundle) and fails if one reaches the log; add a flow there when you add one that takes private input. The Go contracts for [MCP](core/internal/contract/mcp) and the [web remote](core/internal/contract/web) check their logs and command lines for private input.

## The Go core

Beam is implemented as one Go `beam` program with a driver per TV kind ([the design](docs/go-redesign.md), [#81](https://github.com/eyadsibai/beam-tv/issues/81)), for fast starts and standalone packaging. `core/` is one Go module, standard library only:

| Path | What it is |
|---|---|
| `core/cmd/beam` | The entry point; runs the public command or a compatibility alias according to its invocation name |
| `core/internal/cli` | The Go `beam`: its options, which device a command goes to, the commands it has so far, and each ported kind's wording (`voice.go`) |
| `core/internal/device` | What every driver offers: `Driver` and `Session`, the optional interfaces (`Waker`, `PowerOff`, `AppResolver`, `Pointer`, ...), the errors every driver returns (`ErrOff`, `ErrUnreachable`, `ErrNoAnswer`, `ErrRefused`, `ErrNotPaired`, `ErrCantDo`), and the registry of drivers by kind |
| `core/internal/drivers/lg` | LG webOS: the `Driver` and `Session`, with grid typing, `pipe`, `remote`, Developer Mode, YouTube and the screen, every LG command (`beam tv <command>`) |
| `core/internal/drivers/samsung` | Samsung Tizen: REST for what the TV is and its apps, the remote WebSocket (pairing, keys, the app list), and DLNA for the volume |
| `core/internal/shared/...` | What drivers share: `ws` (a WebSocket client), `connect` (the staggered connect), `wol`, `discover` (mDNS, the MAC from the neighbour table), `pair` (pairing keys), `previous` (what was on before an app), `image` (screenshots), `youtube`, `apps` (the apps Beam knows, your favourites among them and which a TV can open, and what to call the app on a TV's screen), `term` (the raw terminal for remotes), `library` (the Jellyfin and Plex servers Beam plays from), and `config`, which reads `~/.config/beam/config` and the learned file exactly as `tvcommon.py` does, with a `tvcommon` tool for `tvcommon.py`'s read-only commands |
| `core/internal/screensetup` | `beam screen setup` (each check and what to do next, and what it does after a yes) and `beam screen pair` (the PIN and the login go to Sunshine on this computer only, once its certificate is checked, and into no log or command line) |
| `core/internal/doctor` | `beam doctor`'s checks, which only look: no check writes a file, asks a TV anything past a connection on its port, or waits without a limit. What a piece of Beam still needs of Python is named there (`needPython`), and goes as each piece moves |
| `core/internal/sleeptimer` | The sleep timer: a systemd user timer, or a process that waits, and the record that says which TV it's for. Only `beam`'s `main` gives it the program to start (`Self`), so a test can't start itself over and over; a package whose tests could be started as `beam` has a `TestMain` that exits at once when they are |
| `core/internal/mcp` | `beam mcp`, the MCP server for AI apps. `mcp.json` is what it says of its tools, and what it checks their arguments against. It runs `beam` for each, with `shared/command` |
| `core/internal/web` | `beam web`, the remote for phones, and what the browser extension talks to. `web.html` and `send.html` are its pages, built into the program. `actions.go` is all that the page may have Beam do: each action checks its whole request and runs one `beam` or `cast` command |
| `core/internal/dlna` | `dlna`, and the DLNA library the drivers call (volume, mute, state, seek), which returns errors instead of exiting |
| `core/internal/py` | The bits of Python's behaviour the output depends on (`repr`, `str.lower`, `shlex.quote`, `json.dumps`, `urljoin`, how an `OSError` prints, ...), so Go prints the same bytes |

To add a TV or speaker driver, start from [core/DRIVERS.md](core/DRIVERS.md): the interfaces, the wording table, the contract tests and the rules that keep tests off real devices.

`install.sh` builds `.local/bin/beam` from `core/cmd/beam`. `beam-core`, `cast`, `dlna` and `tv-screen` are relative compatibility links. Rebuild a source checkout after pulling. The Go contract and package smoke tests exercise the actual binary.

## Tests

```sh
python3 -B -m unittest discover -s tests -v
```

**No test may find a device on your network.** Every test runs with `BEAM_NO_DISCOVERY=1`, which turns off each way Beam looks for a device it wasn't given the address of: an LG TV's mDNS lookup of `LGwebOSTV.local`, `beam discover` and `beam setup`'s search (SSDP, Cast mDNS and the port sweep, which also find Sonos, HEOS and MusicCast speakers), an Android TV's adb mDNS lookup (and `ADB_MDNS=0` for an adb server it starts), and Wake-on-LAN broadcasts past loopback (a TV on 127.x still gets its packet on loopback). With it set, those find nothing and fail with their usual "can't find the TV" error; addresses from the config or `LGTV_HOST` and the like, and simulators on loopback, work as before. Any value but empty or `0` turns it on. It exists because blanking a TV's address, as every test does, is exactly what sends `lgtv` looking for a TV on the LAN: once, a test played a video on a real TV that way.

So a new test sets it: each `tests/**/test_*.py` sets `os.environ["BEAM_NO_DISCOVERY"] = "1"` at the top or runs its tools through a harness that sets it (`harness.py` and `lg_harness.py`, `e2e.py`, `livingroom.py`), every environment a test builds from scratch adds it, a Go test binary has it on unless a test sets `BEAM_NO_DISCOVERY=0` itself (unset or empty keep it on: `discover.Off`), and CI, the Nix `checkPhase` and the AUR `check()` set it as well. Only the sealed suites turn it off, because discovery and Wake-on-LAN are what they test: `tests/e2e/run`, `scripts/tv-emulator run`, and `core/internal/contract/discover` and `core/internal/contract/setup` (in `contract.Lab`, which checks the same in Go, `labcheck.go`). A network namespace alone isn't sealed: the host's Unix sockets still work in it, and through avahi-daemon (nss-mdns), the system D-Bus (`avahi-resolve`), systemd-resolved, nscd or mDNSResponder an mDNS lookup would still go out on your real network. So they also run in a mount namespace with an empty tmpfs over `/run/avahi-daemon`, `/run/dbus`, `/run/systemd/resolve`, `/run/nscd`, `/run/samba/winbindd` and `/run/mdnsd` (mDNSResponder's socket, covered with `/dev/null`), and turn discovery back on only after [`tests/sealed_network.py`](tests/sealed_network.py) confirms that every interface is loopback or a dummy, every address is loopback, TEST-NET-1 (192.0.2.0/24) or IPv6 link-local, and none of those sockets answers. The e2e real mode, which you ask for by hand, runs as installed. `tests/test_no_discovery.py` guards it: it runs `beam discover`, `beam tv find`, adb's mDNS lookup and Wake-on-LAN with no address, under an audit hook that refuses and records any packet or name lookup past loopback, and runs `beam-core` (an LG TV with no address: `beam vol`, `beam youtube`, `beam tv youtube`, `beam tv on`) in the same kind of sealed namespace, checking that each tool really ran. A meta-test checks that every test module sets the variable or uses a harness that does.

CI also runs `shellcheck`, `ruff`, a QML syntax check, the checks `omarchy plugin validate` makes, a translation check, an install/uninstall round-trip, and the [Ubuntu, Debian and Fedora install](docs/install.md#ubuntu-debian-fedora) in fresh containers (`scripts/distro-check` runs that section's commands as written, so a change to them is tested; try it with `podman run --rm -v "$PWD:/src:ro" fedora:latest /src/scripts/distro-check`, never outside a container). The completion tests check every subcommand in each command's `--help` against the bash, fish and zsh completions, so a new subcommand needs adding to all three (they skip fish and zsh when those shells aren't installed; `tests/zsh_complete.zsh` drives zsh's completion on a pty). The skill test checks that every command [the agent skill](skills/beam/SKILL.md) mentions is in its tool's `--help`. The [browser extension](extension/README.md) is plain JavaScript with no build step and no dependencies: `tests/test_extension.py` checks that its manifest asks for only the permissions it needs, and, with Node installed, its pairing and bookmarklet code. The web contract suites drive `beam web`'s `/cast` and `/tvs` over HTTP with a stand-in `cast`.

Before opening a PR, also run the linters CI runs, at the versions it runs them, which [`requirements-dev.txt`](requirements-dev.txt) pins (the one place they're pinned; the tests need nothing from it):

```sh
pin() { sed -n "s/^\($1==[^ ]*\).*/\1/p" requirements-dev.txt; }
uvx "$(pin ruff)" check tests
uvx --from "$(pin shellcheck-py)" shellcheck scripts/tv-emulator scripts/distro-check install.sh .local/share/bash-completion/completions/beam
```

CI also has Qt's `qmlformat` (from apt) for the QML check, and fish and zsh for the completion tests; without them those checks are skipped locally.

A failed manually run workflow must be fixed and rerun successfully for the PR's current head before merging, even when a later check with the same name passes.

For the Go core, also `cd core && gofmt -l . && go vet ./... && GOOS=darwin go vet ./... && go test -count=1 ./...` (`go test` checks the Python-compatible helpers against `python3` itself when it's installed). The Go test result cache can miss edits to QML, Swift, examples and workflow files outside `core/`. Use `-count=1` for those source checks, as CI does.

### Contract tests

The Go suites in [core/internal/contract](core/internal/contract/contract.go) run the real installed CLI in scratch homes. Each test checks the user-visible output, exit status and observable simulator or stand-in effects. They seal network access and reject non-loopback fixture addresses. A new Go command or device uses Go tests. Historical expected strings and settings files are preserved in fixtures even though the old implementations have been removed.

```sh
cd core
BEAM_CONTRACT_STRICT=1 go test ./internal/contract/...
BEAM_CONTRACT_STRICT=1 BEAM_BIN=/absolute/path/to/beam go test -count=1 ./internal/contract/...
```

`BEAM_BIN` selects a packaged binary for the contract tests. Without it, the harness builds `core/cmd/beam` with the release's Go settings. `BEAM_TEST_ONE_LOOPBACK=1` exercises the single-address path used on macOS. On Linux, use the namespace-backed harness for simulator commands, and never grant real network access to a routine test. See [Adding a driver](core/DRIVERS.md) for the network and process helpers.

- Devices: [LG](core/internal/contract/lg), [Samsung](core/internal/contract/samsung), [Android TV](core/internal/contract/androidtv), [Cast](core/internal/contract/chromecast), [DLNA](core/internal/contract/dlna), [CEC](core/internal/contract/cec) and [speakers](core/internal/contract/speakers). Android TV uses the remote-v2 simulator and a stand-in for `adb`; its protocol golden vectors are in `tests/fixtures/atvremote`.
- Settings, lifecycle, discovery and CLI: [settings](core/internal/contract/settings), [plain config and upgrade migration](core/internal/contract/config), [discovery](core/internal/contract/discover), [setup](core/internal/contract/setup), [scenes](core/internal/contract/scenes), [status](core/internal/contract/status), [logs](core/internal/contract/logs), [doctor and menu](core/internal/contract/beam), [refusals](core/internal/contract/refusals) and [last act](core/internal/contract/lastact).
- Apps and private input: [apps](core/internal/contract/apps), [app buttons](core/internal/contract/appbuttons), [Info key](core/internal/contract/infokey), [MCP](core/internal/contract/mcp), [web](core/internal/contract/web) and [media libraries](core/internal/contract/library).
- Casting and screen: [caster launcher](core/internal/contract/castlauncher), [desktop screen](core/internal/contract/screen), [screen on the TV](core/internal/contract/screentv), [screen setup](core/internal/contract/screensetup) and [MPRIS](core/internal/contract/mpris).

Remaining Python development tests in `tests/contract` also drive the installed Go executable. They still include caster, apps, YouTube, library, and other coverage being moved to Go (#197). Run them with the same packaged binary when testing a distribution artifact:

```sh
BEAM_CONTRACT_STRICT=1 BEAM_BIN=/absolute/path/to/beam python3 -B -m unittest discover -s tests/contract -v
```

On pushes to main and nightly CI, selected LG and DLNA Go simulator contracts run in two independent processes on the same runner against the packaged executable. Their required private networks keep the fixed ports isolated when runs overlap (#143).

The three native macOS contract jobs split the Go packages by their measured durations and each tests the packaged executable. The planner discovers every package, including newly added ones. Run `go run ./cmd/contract-shards list job:0/3` from `core/` to inspect the first shard. The package durations in the planner are refreshed from native CI logs. A separate focused test covers the harness's source-build and installation path.

### End-to-end tests

`tests/e2e` runs whole journeys through `beam` as you would at the terminal, and checks what you'd see: beam's output and the TV's state. Power off, `status` and the bar's `pipe` saying off, Wake-on-LAN back on; volume, mute and unmute; the sleep timer, set, cancelled and fired; inputs and apps, opened and closed; keys, `remote` on a pty, typing, a toast, a screenshot; casting a file and a link, and stopping; `beam web`'s `/tvs` and `/cast` with the token; which TV a command goes to (`beam <tv> ...` by name or prefix, `-t`, `BEAM_TV`, `beam use`); and `beam devmode status`. Each journey uses the packaged Go binary. Set `BEAM_E2E_BEAM` to its absolute path for a specific build. `beam screen` isn't covered, as it changes your desktop.

The speaker journeys (`test_speaker_journeys.py`) link the TV to a Sonos (`sonos=den` on its line): `beam vol up`, `down` and `N`, `mute` and `unmute` change the speaker and leave the TV alone (both simulators are checked); `-s`, `--speaker`, `--sonos`, `BEAM_SPEAKER` and `BEAM_SONOS` pick another speaker, by name or prefix, with or without a link; `beam sonos volume`, `relative_volume`, `mute` and `playback` (Beam's own) and `play`, `pause`, `stop`, `state` and `track` (handed to [soco-cli](https://github.com/avantrec/soco-cli), the pinned one, fetched by uv); `beam status` and `--json` with the speaker's volume, mute and playback, and with it not answering; and what the bar and the remote show for volume, as `Service.qml` reads it from `status --json` (the test checks the QML still reads it that way). The packaged Beam journeys check the speaker’s requests came from Go (`Go-http-client`), or from soco-cli for its commands.

Against the [Python LG simulator](tests/sim/lgtv_sim.py) (with `--dlna`, the DLNA renderer `beam cast` sends to) and two [Go Sonos simulators](core/cmd/sonos-sim) (UPnP on port 1400: RenderingControl, AVTransport, ZoneGroupTopology, DeviceProperties and the device description; each on a loopback address of its own, as soco-cli only uses 1400; started only for the speaker journeys, so where they can't start, off Linux where both would need 127.0.0.1:1400, only those skip), in a scratch home whose only TV and speakers are on loopback addresses. Neither `beam` nor soco-cli discovers a speaker here: both are given its address, so nothing goes out on SSDP:

```sh
tests/e2e/run -v                                     # in a network namespace of its own (Linux): everything
python3 -B -m unittest discover -s tests/e2e -v      # the same without it; Wake-on-LAN skips
```

Even with a prebuilt Beam selected by `BEAM_E2E_BEAM`, the simulator journeys need the native `sonos-sim` executable. Set `BEAM_SIM_DIR=/absolute/path/to/simulators` with an executable `sonos-sim` in that directory, or have Go available to build it offline.

`tests/e2e/run` prepares the Python LG simulator and soco-cli (using uv where needed), and stages or resolves the Go Sonos simulator before running the tests in an `unshare` namespace holding only loopback and a dummy interface, with the host's avahi, D-Bus, resolved, nscd and mDNSResponder sockets hidden by a mount namespace, so even Wake-on-LAN's broadcast comes back to the simulator and goes nowhere else, and no mDNS lookup gets out (on Ubuntu 24.04, allow it with `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`). CI runs it strict. In the simulator mode the scratch config has the simulator's MAC only inside the namespace, so outside it nothing can send a wake packet; plain HTTP and HTTPS go to a proxy that isn't there (loopback is reached directly), and `LGTV_DEVMODE_URL` points `devmode status` at the simulator's stand-in for LG's server. A journey also turns off a simulated TV with Quick Start+, which stays in standby, answering. Casting needs ffmpeg (and yt-dlp for a link); On the simulator nothing reaches the internet, so `beam tv youtube` (YouTube's servers) skips there; closing a YouTube a phone cast to (a DIAL launch) runs there. The individually selected real YouTube playback and Developer Mode status journeys use their external services. The directed LG runner uses the TV app’s native search. Typing skips on a real TV, as it needs a text field open there.

Against a real LG TV, only when explicitly opted in with an exact address and packaged executable (never in CI):

```sh
python3 -B tests/e2e/e2e.py --dry-run-real-config   # what it would copy and contact; connects to nothing
BEAM_E2E_BEAM=/absolute/path/to/beam BEAM_E2E_REAL=1 BEAM_E2E_WOL=1 BEAM_E2E_HOST=192.168.1.20 python3 -B tests/e2e/run-real-lg.py
BEAM_E2E_BEAM=/absolute/path/to/beam BEAM_E2E_REAL=1 BEAM_E2E_HOST=192.168.1.20 BEAM_E2E_SPEAKER=arc python3 -B -m unittest discover -s tests/e2e -v   # and its Sonos
```

`run-real-lg.py` runs the directed LG acceptance journeys. It requires the saved pairing key, a literal IPv4 address and the selected LG's saved MAC for the opt-in wake packets. Discovery remains disabled, and casting asks that renderer directly. The runner omits screenshots, speaker commands, the desktop-changing screen journeys and external service checks. It reports the mute/unmute command times and makes an unsuccessful final restoration fail the run.

Real mode copies just that TV's line (address and MAC; no linked speaker, and no speaker at all unless `BEAM_E2E_SPEAKER` names one; no other TV), its pairing key and, unless `BEAM_E2E_SKIP_DEVMODE=1`, its Developer Mode token from your config into a scratch home. Before the first test it saves the TV's power, volume, mute and what's on screen (an app or an input). With `BEAM_E2E_WOL=1`, a TV that's off or in standby (with Quick Start+ it may still answer) is woken for the run. Without this opt-in the TV must already be on and power-off journeys skip. If preparation fails, no test runs. One in Screen Off (on, the panel dark) has its screen turned on, and off again at the end. After each test the volume, mute and app are put back (and the TV woken, if a test left it off); at the end all of it, and a TV that was off or in standby is turned off again, never woken just for that: if a wake is still booting it, restore waits up to a minute for it and turns it off. That also happens on a failure, at exit, and on Ctrl-C, SIGTERM or SIGHUP, which then end the run at once, so no later test touches the TV. Each step of putting it back is tried on its own, and any that fails is named on stderr. The available hardware journeys use the volume set to its level (moved into 2-98 first), one step up and one down, then 2 above it, and back; mute and unmute; a toast; the TV's Web Browser opened and closed; an input switched and back; arrow, Home and Back keys and the same through `remote`; a screenshot to the scratch home; a 6-second test clip cast from this computer, as a file and as a link (port 8765, which `beam firewall` opens; the cast tests skip if your own cast service holds it); a 19-second public YouTube video; `beam tv off --cancel` (no sleep timer is set, as a run killed outright would leave it to fire); the TV turned off and woken (when its MAC is saved); and `devmode status`, which only reads. No purchases, settings, system menus or Developer Mode installs.

With `BEAM_E2E_SPEAKER` too (a Sonos's name as in your config; the dry run takes it as well), the speaker journeys run on that Sonos. Its definition is copied into the scratch config beside the TV's line; the TV must be linked to it (or to no speaker), and only the speaker journeys link it, so the other journeys still go to the TV's own volume. The TV must be on already, or nothing runs, and the power journeys (turning it off, waking it) skip: a soundbar on the TV's HDMI eARC hears those over HDMI-CEC, which can switch its source, stop its music or put it in standby. The TV's own volume steps can reach it over CEC as well (a TV that passes its volume to the soundbar), so the soundbar's level may move with them during a test; the speaker's own restore after every test (below) puts it back. Before the first test the speaker's volume and mute are saved using `beam -s <name> sonos` on its scratch profile. After every test, and at the end, also after a failure, at exit and on SIGINT, SIGTERM or SIGHUP, the speaker is sent SetVolume and SetMute with those saved values: first, then again after the TV is put back, so they are always the last it's told. The TV's volume and mute are put back with the speaker unlinked first, so they reach the TV. On a signal, each `beam` a journey was running is killed with its whole process group before anything is put back, so nothing it started (a speaker's SetVolume) lands afterwards. `test_real_restore.py` drills all that on the simulators: a SIGTERM and a SIGINT mid speaker journey, a SIGTERM with a `beam vol` still in flight (its process group must be gone, and it must never reach the speaker), a speaker journey that fails, and a TV that's off (refused); their TV restore ends with a step that reaches the speaker, so the speaker is seen to be put back after it. Only `beam -s <name> sonos volume` and `mute` are used to put it back, and soco-cli is fenced in real mode (neither uv nor soco-cli is run for it). All that's done to it: its volume moved by 2 (or set to its level ±2) and back, mute and unmute, and reads (`status`, `playback`). Never grouping, play, pause or stop, the queue or a playlist, or its settings: the journeys that would (`vol up`/`down`, which step by 5; soco-cli's play, pause and stop) skip, and so do the simulator-only parts of the status and bar journeys (a muted or silent speaker set on the simulator, no speaker linked), each reported as a skipped subtest.

## Dependencies

Each kind of dependency is declared in one place:

| What | Where | Who gets it |
|---|---|---|
| Programs (python, jq, ffmpeg, yt-dlp, ...) | `packaging/aur/*/PKGBUILD` (all three), `packaging/homebrew/beam-tv.rb` and `flake.nix`, kept the same; [docs/install.md](docs/install.md#what-each-program-is-for) says what each is for | users |
| Dev tools (uv for CI, ruff, ShellCheck) | `requirements-dev.txt` | contributors and CI only |
| The Go toolchain (`beam`; standard library only, no modules) | `core/go.mod` | whoever builds it: `install.sh` with Go installed, and the packages |

Python and uv are development tools for the remaining tests, fixture generators and CI only. Runtime dependency cleanup is covered by #130.

### Testing against emulators and simulators

The unit tests replace every TV with a stub. `scripts/tv-emulator` runs things that speak the real protocols instead, so Beam can be tested end to end, on your machine (Linux) and in CI ([emulators.yml](.github/workflows/emulators.yml)):

```sh
scripts/tv-emulator all start      # or: dlna | lg | samsung | roku, each start|stop|status
scripts/tv-emulator run python3 -B -m unittest -v tests/emulator/test_dlna_renderer.py tests/emulator/test_lg_sim.py tests/emulator/test_samsung_sim.py tests/emulator/test_roku_sim.py
scripts/tv-emulator stop
```

| Device | What it is | What it checks | Address |
|---|---|---|---|
| `dlna` | [gmrender-resurrect](https://github.com/hzeller/gmrender-resurrect), a real UPnP MediaRenderer, playing into GStreamer at real speed with no picture or sound | Discovery, setup, `dlna`, and `cast`'s queue: play, pause, seek, next, the end of a video, stop, volume and mute | 192.0.2.10 |
| `lg` | [tests/sim/lgtv_sim.py](tests/sim/lgtv_sim.py), a simulator of webOS's SSAP API | Pairing and the client key, volume, power, apps, inputs, keys on the pointer socket, typing, toasts, screenshots (`beam tv shot`, grid typing), a dropped connect handshake, `beam tv pipe`'s subscriptions, turning off and Wake-on-LAN, and the read-only calls a real TV answers | 192.0.2.20 |
| `samsung` | [tests/sim/samsungtv_sim.py](tests/sim/samsungtv_sim.py), a simulator of Tizen's remote WebSocket and REST API, with the DLNA volume Samsung TVs answer | Pairing and the token, keys, apps (listed or not), deep links, `beam tv find`, standby and Wake-on-LAN | 192.0.2.30 |
| `roku` | [tests/sim/roku_sim.py](tests/sim/roku_sim.py), a simulator of Roku's [External Control Protocol](https://developer.roku.com/docs/developer-program/dev-tools/external-control-api.md) (HTTP on port 8060), a Roku TV or a streaming stick | SSDP discovery (`roku:ecp`) on the network; the endpoints themselves are checked on 127.0.0.1 in the ordinary suite. Ground for `rokutv` ([#13](https://github.com/eyadsibai/beam-tv/issues/13)), which doesn't exist yet | 192.0.2.40 |

The simulators test Beam's side of each protocol, not the TVs' firmware: they answer in the shapes the client libraries expect ([aiowebostv](https://github.com/home-assistant-libs/aiowebostv), [PyWebOSTV](https://github.com/supersaiyanmode/PyWebOSTV), [samsungtvws](https://github.com/xchwarze/samsung-tv-ws-api)), so a change in a real TV's behaviour still needs a real TV. LG's own emulator (a 1.3 GB VirtualBox image behind a licence click, discontinued after webOS 6) and Samsung's Tizen Studio emulator aren't documented to run the control API Beam uses, and webOS OSE doesn't include it.

Everything runs in a network namespace of its own (`unshare`, no root) that holds only dummy interfaces on 192.0.2.0/24, a range no real network uses; this computer is 192.0.2.1 there. The devices share its network stack, so a routing rule has the DLNA renderer answer searches from its own address (192.0.2.10), as a TV does. A mount namespace hides the host's avahi, D-Bus, resolved, nscd and mDNSResponder sockets, which an mDNS lookup would otherwise go out through. Nothing in it can reach your network or the internet, so a test can't touch a real TV, while discovery, SSDP and Wake-on-LAN behave as at home. The tests run only inside it (`scripts/tv-emulator run` enters it) and skip everywhere else. You need util-linux, iproute2, python3, uv and openssl, and ffmpeg with H.264 and AAC encoders (libx264) for the test videos, without which the `dlna` tests skip; for `dlna`, `gmediarender` on your PATH or Nix (which builds it from the flake's nixpkgs, about 880 MB with GStreamer the first time). Ubuntu 24.04 confines unprivileged namespaces: allow them with `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`. `GET http://<address>:<port>/_sim/state` shows a simulator's state (port 1817 for LG, 9197 for Samsung, 8060 for Roku). `POST` a JSON object to `/_sim/set` on the same port to change it, as the tests do: for the LG simulator, for example, `{"screenshot": [r, g, b]}` (or a base64 JPEG or PNG) sets what `executeOneShot` captures, `{"stall_handshakes": N}` leaves the next N WebSocket handshakes unanswered, as a real TV now and then does, `{"sound_output": "external_arc"}` sends the sound to a soundbar, `{"power": "Active Standby"}` sets the state an "off" TV with Quick Start+ answers with, and `{"errors": {"<uri>": "401 insufficient permissions"}}` refuses a request as current firmware refuses some. [lgtv_sim.py](tests/sim/lgtv_sim.py)'s docstring lists them all.

The simulators are moving to Go ([#197](https://github.com/eyadsibai/beam-tv/issues/197)). Samsung's is [core/internal/sim/samsung](core/internal/sim/samsung/sim.go): a Go test starts one with `samsung.Start(samsung.Options{})` (on Linux each has a loopback address of its own, so many run at once), steers it with `Set` and looks at it with `State`; `core/cmd/samsung-sim` is the same as a program, with the Python one's options and first line. What simulators share is in `core/internal/sim/simkit`. `tests/sim/samsungtv_sim.py` stays until nothing starts it, and the two must answer alike: `TestParity_*` plays both the same traffic (the whole Samsung contract suite's, recorded, and edge cases) and compares all that comes back with `testdata/*.txt`, which is what the Python one said. `go test` checks the Go one; with `BEAM_PYTHON_SIM="uv run -q --with $(grep -o '^aiohttp==[0-9.]*' ../requirements-dev.txt) --script"` in its environment (run in `core`), `go test ./internal/sim/samsung` checks the Python one too, as CI does: on the aiohttp pinned there, since what it answers to broken requests changes between versions. `-args -update` writes the transcripts again from it. The comment at the top of `parity_test.go` lists where they differ on purpose.

LG's is [core/internal/sim/lg](core/internal/sim/lg/sim.go), the same way: `lg.Start(lg.Options{})`, `Set` and `State`, and `core/cmd/lg-sim` with `lgtv_sim.py`'s options and first line. Its `TestParity_*` play both the traffic of the Python LG contract suites, recorded, and edge cases of their own (pairing, requests, messages, the pointer socket and power, screenshots, YouTube and DIAL, Developer Mode, SSDP and DLNA), and `go test ./internal/sim/lg` with `BEAM_PYTHON_SIM` set checks `tests/sim/lgtv_sim.py` too. It stays until nothing starts it.

Roku's is [core/internal/sim/roku](core/internal/sim/roku/sim.go), the same way: `roku.Start(roku.Options{})`, `Set` and `State`, and `core/cmd/roku-sim` with `roku_sim.py`'s options and first line (`--port 0 --ssdp-port 0` picks free ports, and the line says which). Its `TestParity_*` play both the traffic of `tests/test_roku_sim.py`, recorded, and edge cases of their own (every query and method, keys and typing, launches and their queries, *Control by mobile apps*, `/_sim/set`, SSDP). `roku_sim.py` needs only Python's standard library, so `BEAM_PYTHON_SIM="python3 -B" go test ./internal/sim/roku` checks it too. It stays until nothing starts it.

Sonos's is [core/internal/sim/sonos](core/internal/sim/sonos/sim.go), the same way: `sonos.Start(sonos.Options{})`, `Set` and `State`, and `core/cmd/sonos-sim` with `sonos_sim.py`'s options and first line (`--port 0` picks a free port, and the line says which). Its `TestParity_*` play both the traffic of the speakers' contract suite and the log's, recorded, and edge cases of their own (every action and its arguments, how SOAPACTION and the body are written, the descriptions and paths, `/_sim/set`, and each way to misbehave). `sonos_sim.py` needs only Python's standard library, so `BEAM_PYTHON_SIM="python3 -B" go test ./internal/sim/sonos` checks it too. It stays until nothing starts it.

HEOS's is [core/internal/sim/heos](core/internal/sim/heos/sim.go), the same way: `heos.Start(heos.Options{})`, `Set` and `State`, and `core/cmd/heos-sim` with `heos_sim.py`'s options and first line (free ports by default, and the line says which). Its CLI is lines over TCP, which simtest plays as a connection of lines (`line` steps). Its `TestParity_*` play both the traffic of the speakers' contract suite, the log's and `tests/test_heos_sim.py`, recorded, and edge cases of their own (every command and its arguments, how a command line is written, `/_sim/set`, each mode and the paths). `BEAM_PYTHON_SIM="python3 -B" go test ./internal/sim/heos` checks `heos_sim.py` too. It stays until nothing starts it.

MusicCast's is [core/internal/sim/musiccast](core/internal/sim/musiccast/sim.go), the same way: `musiccast.Start(musiccast.Options{})`, `Set` and `State`, and `core/cmd/musiccast-sim` with `musiccast_sim.py`'s options and first line (a free port by default, and the line says which). Its `TestParity_*` play both the traffic of the speakers' contract suite and the log's, recorded, and edge cases of their own (every call and its arguments, `/_sim/set`, each mode and the paths), on port 8080 for both. `BEAM_PYTHON_SIM="python3 -B" go test ./internal/sim/musiccast` checks `musiccast_sim.py` too. It stays until nothing starts it.

Google Cast's simulator is [core/internal/sim/cast](core/internal/sim/cast/sim.go), with `cast.Start(cast.Options{})`, `Set` and `State`, and `core/cmd/cast-sim --host 127.0.0.1`. It serves CASTV2 TLS on 8009, Eureka HTTPS on 8443 and HTTP/control on 8008. `TestParity_Cast` compares the retained transcript from the former Python simulator, including literal JSON from both Eureka ports and the Cast wire replies, media sessions, broadcasts, malformed/refused connections and the playback clock. To repeat the live differential comparison, run this from `core` with the absolute path to the old checkout:

```sh
BEAM_PYTHON_CAST_SIM=/absolute/path/to/old-checkout/tests/sim/cast_sim.py \
  go test -count=1 -run '^TestParity_Cast$' ./internal/sim/cast
```

The shared CastMessage codec is held byte for byte to pychromecast's generated `tests/sim/cast_frames.json`, including the old Python codec's cases.

`roku_sim.py` needs only Python's standard library, so it also runs outside that network: `python3 tests/sim/roku_sim.py --port 0 --ssdp-port 0` serves on 127.0.0.1 with free ports and prints them. `tests/test_roku_sim.py` runs it that way in the ordinary suite, and [docs/design/roku.md](docs/design/roku.md#the-contract) lists what `rokutv` must do against it, case by case: status, power (a stick can't turn off), keys, volume steps and mute, inputs, apps by name, YouTube links, typing, and a clear error when the Roku's *Control by mobile apps* setting refuses. Roku goes straight to the Go core, so those cases become a Go contract suite with the driver. Its knobs (`POST /_sim/set`) switch between a TV and a stick, the control setting, power, the app on screen and the app list; [docs/design/roku.md](docs/design/roku.md) has the plan.

CI also tests HDMI-CEC on a virtual bus: the kernel's `vivid` driver with `cec-follower` playing the TV ([test_cec_vivid.py](tests/emulator/test_cec_vivid.py)). Loading `vivid` needs root, so that runs only in CI, never through `tv-emulator`. Sonos, HEOS, MusicCast and Google Cast have no emulator to test against.

## The Android TV emulator

Beam can be tested against a real Google TV: Google's own TV system image in the Android emulator, which ships the Android TV Remote Service that Beam talks to. `scripts/android-tv-emulator` sets it up in `~/.cache/beam-atv-emulator` (nothing is installed system-wide, and your own `~/.android` isn't touched): with Nix, the emulator and adb come from nixpkgs' `androidenv`; without it, from Google's packages on dl.google.com. The image is `system-images;android-36;google-tv;x86`: the remote service carries 32-bit ARM code, which the x86 image runs through its ARM translation and the x86_64 image refuses (the service isn't installed there). The first start downloads about 1.3 GB (the system image is about 1 GB of it) and unpacks to about 9 GB. On Linux it needs KVM (`/dev/kvm`); the emulator takes about 3.5 GB of memory. On an Arm machine (an Apple Silicon Mac, an Arm Linux box) the script takes the `arm64-v8a` image instead, which is untested: CI runs the x86 one on Linux.

```sh
scripts/android-tv-emulator start            # add --headless for no window; prints the config line
BEAM_EMULATOR=1 uvx --with pytest pytest -v tests/emulator
scripts/android-tv-emulator stop
```

`start` returns once the TV is really ready, not only booted: the package manager answers, the remote service is installed and listening, the home screen is in front, and the Play Store has updated itself. A first boot with a network updates the Play Store about half a minute in, which kills whatever it was showing; tests that ran into that failed now and then. An image whose Play Store doesn't update (no network, or already current) waits `BEAM_ATV_SETTLE_TIMEOUT` (150 s) for it, then goes on.

The suite drives the TV with real top-level `beam` commands (`beam status`, `beam key`, `beam app`, `beam type`, `beam vol`, `beam mute`, `beam pipe`, `beam off` and `beam on`; pairing is `beam tv pair`), as the contract tests do, with `BEAM_IMPL=go` (the default: the Go `beam`) or `BEAM_IMPL=python` (the bash `beam` keeps each command, and has `beam-core tv` do the TV's part). `beam-core` is `$BEAM_CORE`, or built from `core/`, behind a shim that logs each run, and every command checks it was asked. It pairs with the emulator (it reads the code off the TV's screen with `scripts/android-tv-emulator pair-code`), then checks each command from inside the TV with adb: keys through the focused view and the activity in front, `app`, typing into a text field, volume and mute through the audio service, `off` and `on` through the power manager, `beam status --json`, and the bar remote's `pipe`. It uses a scratch config whose only TV is the emulator at 127.0.0.1, so it never reaches a TV on your network. `BEAM_EMULATOR_HOME=<folder>` keeps that config, and the pairing, for the next run. Without `BEAM_EMULATOR=1` it's skipped.

To try Beam by hand against it, add the line `start` prints (`BEAM_TV_emulator="androidtv 127.0.0.1"`) to your config and run `beam -t emulator tv pair`; the emulator shows the code. The remote's ports appear on 127.0.0.1:6466 and 6467, through the emulator's own port redirection (not `adb forward`: the remote service hangs up on connections that reach it from the TV's own loopback); if those are taken, export `BEAM_ATV_API_PORT` and `BEAM_ATV_PAIR_PORT` (different ports) for both `start` and the suite, which asks the script for the config line, and the line gets `api_port=` and `pair_port=`. `scripts/android-tv-emulator adb ...` runs adb against the emulator, and `--help` lists the other settings.

CI runs the suite in its own workflow (`.github/workflows/android-tv-emulator.yml`) on pull requests that touch `core/`, the contract tests or the suite, once they're ready for review (not as drafts), and on demand. It runs the suite twice per boot on one pairing: the Go `beam` (which pairs), then the bash one's way.
