# Contributing to Beam

Issues and pull requests are welcome, especially [reports of which TV models work](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml), [letter-grid layouts for more apps](https://github.com/eyadsibai/beam-tv/issues/new?template=grid_layout.yml), and more TV brands.

A change people will notice also updates the README or [the guides](docs/), [the agent skill](skills/beam/SKILL.md) and, if it shows there, [the website](site/index.html), in the same PR. They describe what Beam does; how it does it belongs here.

A change to how the website, the logo or the README looks follows [the design system](docs/design.md): the colours, the type and the rules for using them.

## How Beam is put together

People only ever type `beam`. Underneath, it hands each job to a small tool, and each of these also works on its own and lists its commands with `--help`:

| Tool | What it does |
|---|---|
| `beam` | One command for all of it: `beam setup`, `status`, `tv`, `cast`, `vol`, `screen`, `firewall`, and scenes you write (`beam movie`). `beam mpris` puts the TV in your desktop's media keys and player widget |
| `lgtv` | LG webOS: Wake-on-LAN, volume, inputs and apps, YouTube with live position and seeking, an interactive terminal remote (keyboard and mouse pointer), TV screenshots and a live view of the screen (`shot`, `peek`), typing on Plex, Prime Video and Shahid's own letter grids by computer vision (`gridtype`, English and Arabic), and automatic renewal of LG Developer Mode's 1000-hour timer (`devmode`) |
| `samsungtv` | Samsung Tizen (2016+): discovery, pairing, Wake-on-LAN, keys, apps, YouTube, and a terminal remote |
| `androidtv` | Android TV and Google TV: pairing with the code on the TV, power, volume, keys, apps by name, links, YouTube, typing into search boxes, and a terminal remote. Uses the protocol Google's phone remote uses, so no developer mode or ADB |
| `cectv` | HDMI-CEC, for the TV this computer is plugged into (Linux): power, volume, keys and switching the TV to this computer, through libcec's `cec-client`, with no network. One `cec-client` at a time holds the adapter (a lock in the runtime folder), and the remote lets it go between bursts of keys |
| `cast` | A background DLNA caster: a queue that survives restarts, resume where you stopped, subtitles from `.srt` files or the video itself, web links through `yt-dlp`, and hardware 4K 10-bit HEVC transcoding (VA-API or NVENC, VideoToolbox on a Mac, with a CPU fallback) |
| `dlna` | A small UPnP/DLNA client and HTTP Range server, with no dependencies. Written in Go, in `beam-core`; its Python version (`.local/share/beam/dlna.py`) is the fallback without Go, and `cast` uses its functions |
| `tv-screen` | The TV as a wireless screen, with Sunshine and Moonlight: **extend** (a 4K@60 extra Hyprland monitor with its own workspaces) or **mirror** (the TV shows your screen). Opens Moonlight on the TV straight into the stream, switches layouts live, routes the audio, and puts the TV back on what it was showing when you stop. [Setup](docs/wireless-screen.md) |
| `apps/linux` | The [remote app for Linux](docs/omarchy-and-mac.md#the-remote-and-the-caster-on-linux): the floating remote and the caster, a [Quickshell](https://quickshell.org) app that `beam remote --window` and `beam cast --window` open. Its own `Beam/` style and widgets follow the Omarchy theme inside Omarchy. In English and Arabic; `tests/test_linux_app.py` loads it offscreen |
| `eyad.beam` | The [Omarchy bar widget](docs/omarchy-and-mac.md#on-the-omarchy-bar): its panel opens the remote app. Plus a **TV** submenu in the Omarchy menu. In English and Arabic |
| `Beam.app` | The [macOS menu-bar app](docs/omarchy-and-mac.md#on-a-mac-the-menu-bar-app): power, volume, scenes and the TV picker in the menu bar, and the same remote and caster windows |

`beam tv` picks the tool from the kind of the current TV (`BEAM_TV_<name>="lg ..."`, `samsung`, `androidtv`, `dlna` or `cec`); `.local/share/beam/tvcommon.py` resolves names, kinds and settings for all of them. Sonos speakers are `.local/share/beam/sonos.py`, which speaks their UPnP with the standard library.

## Logging

All of Beam writes one log, `~/.local/state/beam/beam.log`, in one line format: time, component, level, pid, message ([what users see](docs/using-beam.md#the-log)). New code logs through the helper for its language, never its own file:

| Where | How |
|---|---|
| bash `beam` | `log -s "safe words" LEVEL "free text"` (`log -c tv-screen ...` for another component); `die` already logs, and each command's line is written as it ends |
| Python | `tvcommon.log("lgtv", "INFO", str(e), safe=f"connected to {host}")`; a tool's `__main__` runs `tvcommon.run_logged("lgtv", main)`, which logs its `sys.exit("lgtv: why")` errors and crashes with tracebacks |
| Go | `beamlog.LogSafe("beam-core", "INFO", "safe words", err.Error())` (`core/internal/shared/beamlog`) |
| QML, the Mac app | `svc.log(level, message)` and `logFailure` (through `beam log plugin LEVEL --stdin`, which redacts it all); `BeamLog.write("mac", "WARN", safe: ..., message)` in `Shell.swift` |

Levels: `ERROR` something failed, `WARN` something odd that Beam got past, `INFO` what happened (a command, a connection, a cast starting), `DEBUG` detail for a bug hunt, written only with `BEAM_DEBUG=1` or `BEAM_LOG_DEBUG=1`. Something that runs every few seconds logs at `DEBUG`.

Never log a link, a search, typed text, a file name or path, a library title, anything from stdin, a key, a token or a MAC address. Every helper takes two parts:

- **safe**: words your code chose, kept as they are. Only Beam's own words go here: a command's verb, a state, a count, an IP address, a TV's name, a path from a fixed set. Never an argument, a file name, an error's message or anything a person typed.
- **message**: anything else (an exception's text, a tool's stderr), which always goes through the redactor (`tvcommon.redact`, `log_redact` in `beam`, `beamlog.Redact`, `BeamLog.redact`). It takes out links, quoted text, paths and file names, MACs and keys, but it can't know a title or a search that's neither quoted nor a path: when free text may hold one, log your own words instead (as `LibraryError`'s and cast's `NamedError`'s `log_message` do).

The four redactors have the same rules. Change them together, with a case in `tests/redact_corpus.json`, which all four run (the Swift one in CI's macOS job). A test in `tests/test_log.py` runs the main flows with secrets in their input (links, searches, typed text, file names, library titles, malformed web requests, MCP calls, the bundle) and fails if one reaches the log; add a flow there when you add one that takes private input.

## The Go core

Beam is being rebuilt in Go as one `beam` program with a driver per TV kind ([the design](docs/go-redesign.md), [#81](https://github.com/eyadsibai/beam-tv/issues/81)), for fast starts and no Python libraries to fetch. `core/` is one Go module, standard library only:

| Path | What it is |
|---|---|
| `core/cmd/beam-core` | One program, BusyBox style: run as `dlna` (a link, or `beam-core dlna ...`) it is `dlna`, and `beam-core beam ...` is the Go `beam`. A tool that isn't ported yet says so. It becomes `beam` itself once the bash `beam` has nothing left to do |
| `core/internal/cli` | The Go `beam`: its options, which device a command goes to, and the commands it has so far |
| `core/internal/device` | What every driver offers: `Driver` and `Session`, the optional interfaces (`Waker`, `Pointer`, ...), the errors every driver returns (`ErrOff`, `ErrUnreachable`, `ErrNoAnswer`, `ErrRefused`, `ErrNotPaired`, `ErrCantDo`), and the registry of drivers by kind |
| `core/internal/drivers/lg` | LG webOS: the `Session`, and the rest of the Python `lgtv`'s commands (grid typing, `pipe`, `remote`, Developer Mode, YouTube) for the steps to come |
| `core/internal/shared/...` | What drivers share: `ws` (a WebSocket client), `connect` (the staggered connect), `wol`, `discover` (mDNS, the MAC from the neighbour table), `pair` (pairing keys), `previous` (what was on before an app), `image` (screenshots), `youtube`, and `config`, which reads `~/.config/beam/config` and the learned file exactly as `tvcommon.py` does, with a `tvcommon` tool for `tvcommon.py`'s read-only commands |
| `core/internal/dlna` | `dlna` |
| `core/internal/py` | The bits of Python's behaviour the output depends on (`repr`, `str.lower`, `shlex.quote`, `json.dumps`, `urljoin`, how an `OSError` prints, ...), so Go prints the same bytes |

`.local/bin/dlna` is a small sh script: it runs `beam-core` when it's built beside its real file, and the Python `dlna` otherwise (or with `BEAM_NO_CORE=1`). `install.sh` builds `beam-core` when Go (1.24 or newer) is installed; the Homebrew, AUR and Nix packages always do. To build it by hand: `cd core && go build -o ../.local/bin/beam-core ./cmd/beam-core`.

The bash `beam` runs the Go one the same way, for the commands Go has: `status [--json]`, `on`, `off`, `vol`, `mute`, `unmute`, `pipe`, `remote`, `app`, `close`, `input`, `key` and `notify` (and `beam tv on|off`), and a first word that may name a TV. It runs `beam-core beam ...` with `BEAM_SCRIPT` set to itself. When the Go `beam` can't do the command (another kind of TV, a linked speaker, a command it hasn't got, a setting it can't read), it runs `BEAM_SCRIPT` again with the same arguments and `BEAM_CORE_DECLINED=1`, and the bash `beam` does it as before. So nothing changes for users but the speed, and each step moves more into Go. `BEAM_NO_CORE=1` keeps everything in bash. The Python `lgtv` is unchanged, and still what the rest of the bash `beam`, the bar and the web remote (`beam tv pipe`) run.

## Tests

```sh
python3 -B -m unittest discover -s tests -v
```

**No test may find a device on your network.** Every test runs with `BEAM_NO_DISCOVERY=1`, which turns off each way Beam looks for a device it wasn't given the address of: `lgtv`'s mDNS lookup of `LGwebOSTV.local` (Python and Go), `beam discover` and `beam setup`'s search (SSDP, Cast mDNS and the port sweep, which also find Sonos, HEOS and MusicCast speakers), `samsungtv find`, `androidtv`'s adb mDNS lookup (and `ADB_MDNS=0` for an adb server it starts), and Wake-on-LAN broadcasts past loopback (a TV on 127.x still gets its packet on loopback). With it set, those find nothing and fail with their usual "can't find the TV" error; addresses from the config or `LGTV_HOST` and the like, and simulators on loopback, work as before. Any value but empty or `0` turns it on. It exists because blanking a TV's address, as every test does, is exactly what sends `lgtv` looking for a TV on the LAN: once, a test played a video on a real TV that way.

So a new test sets it: each `tests/**/test_*.py` sets `os.environ["BEAM_NO_DISCOVERY"] = "1"` at the top or runs its tools through a harness that sets it (`harness.py` and `lg_harness.py`, `e2e.py`, `livingroom.py`), every environment a test builds from scratch adds it, a Go test binary has it on unless a test sets `BEAM_NO_DISCOVERY=0` itself (unset or empty keep it on: `discover.Off`), and CI, the Nix `checkPhase` and the AUR `check()` set it as well. Only the two sealed suites turn it off, because discovery and Wake-on-LAN are what they test: `tests/e2e/run` and `scripts/tv-emulator run`. A network namespace alone isn't sealed: the host's Unix sockets still work in it, and through avahi-daemon (nss-mdns), the system D-Bus (`avahi-resolve`), systemd-resolved, nscd or mDNSResponder an mDNS lookup would still go out on your real network. So both also run in a mount namespace with an empty tmpfs over `/run/avahi-daemon`, `/run/dbus`, `/run/systemd/resolve`, `/run/nscd` and `/run/mdnsd` (mDNSResponder's socket, covered with `/dev/null`), and turn discovery back on only after [`tests/sealed_network.py`](tests/sealed_network.py) confirms that every interface is loopback or a dummy, every address is loopback, TEST-NET-1 (192.0.2.0/24) or IPv6 link-local, and none of those sockets answers. The e2e real mode, which you ask for by hand, runs as installed. `tests/test_no_discovery.py` guards it: it runs `lgtv`, `samsungtv find`, `discover.py`, `beam discover`, adb's mDNS lookup and Wake-on-LAN with no address, under an audit hook that refuses and records any packet or name lookup past loopback, and runs `beam-core` in the same kind of sealed namespace, checking that each tool really ran. A meta-test checks that every test module sets the variable or uses a harness that does.

CI also runs `shellcheck`, `ruff`, a QML syntax check, the checks `omarchy plugin validate` makes, a translation check, an install/uninstall round-trip, and the [Ubuntu, Debian and Fedora install](docs/install.md#ubuntu-debian-fedora) in fresh containers (`scripts/distro-check` runs that section's commands as written, so a change to them is tested; try it with `podman run --rm -v "$PWD:/src:ro" fedora:latest /src/scripts/distro-check`, never outside a container). The completion tests check every subcommand in each command's `--help` against the bash, fish and zsh completions, so a new subcommand needs adding to all three (they skip fish and zsh when those shells aren't installed; `tests/zsh_complete.zsh` drives zsh's completion on a pty). `cectv`'s tests run it against a stand-in `cec-client` (`tests/stubs/cec_client.py`) that prints what libcec's does and records what it's sent. The skill test checks that every command [the agent skill](skills/beam/SKILL.md) mentions is in its tool's `--help`. The [browser extension](extension/README.md) is plain JavaScript with no build step and no dependencies: `tests/test_extension.py` checks that its manifest asks for only the permissions it needs, and, with Node installed, its pairing and bookmarklet code; `tests/contract/test_web_send.py` drives `beam web`'s `/cast` and `/tvs` over HTTP with a stand-in `cast`.

Before opening a PR, also run the linters CI runs, at the versions it runs them, which [`requirements-dev.txt`](requirements-dev.txt) pins (the one place they're pinned; the tests need nothing from it):

```sh
pin() { sed -n "s/^\($1==[^ ]*\).*/\1/p" requirements-dev.txt; }
uvx "$(pin ruff)" check .local/bin/{androidtv,cast,cectv,lgtv,samsungtv} .local/share/beam tests
uvx --from "$(pin shellcheck-py)" shellcheck .local/bin/beam .local/bin/dlna .local/bin/tv-screen scripts/tv-emulator scripts/distro-check install.sh .local/share/bash-completion/completions/beam
```

CI also has Qt's `qmlformat` (from apt) for the QML check, and fish and zsh for the completion tests; without them those checks are skipped locally.

For the Go core, also `cd core && gofmt -l . && go vet ./... && go test ./...` (`go test` checks the Python-compatible helpers against `python3` itself when it's installed).

### Contract tests

`tests/contract` holds the tests a tool must pass whatever language it's written in. Each runs the real command as a subprocess, in a scratch home (never your `~/.config/beam`), against a stub on 127.0.0.1, and checks stdout and stderr byte for byte, the exit code, and what the stub received. `dlna`'s stub renderer answers SSDP on 127.0.0.1:1900, so nothing reaches the LAN. The settings tests run `tvcommon.py`'s read-only commands over tricky config files.

A tool moves to Go in two steps: first its contract tests, passing against the Python tool; then the Go port, which must pass the same suite unchanged. The suite runs against either:

```sh
python3 -B -m unittest discover -s tests/contract -v                  # the Python tools (also part of the full run)
BEAM_IMPL=go python3 -B -m unittest discover -s tests/contract -v     # beam-core, built from core/ with go build
BEAM_IMPL=go BEAM_CORE=path/to/beam-core python3 -B -m unittest discover -s tests/contract -v
```

CI runs both, with `BEAM_CONTRACT_STRICT=1` so a taken port 1900 fails the run instead of skipping the dlna tests.

`lgtv`'s suite (`test_lg.py`, `test_lg_screen.py` and `test_lg_local.py`, with [lg_harness.py](tests/contract/lg_harness.py)) runs it against the [LG simulator](tests/sim/lgtv_sim.py), started once for the whole run. `lgtv` only talks to a TV's own ports (3000, 3001, and DIAL's 36866), so the simulator gets a loopback address of its own: a free one in 127.0.0.0/8 on Linux, so it can't clash with anything on 127.0.0.1, and 127.0.0.1 elsewhere when those ports are free (when they aren't, the tests skip, or fail under `BEAM_CONTRACT_STRICT=1`). It covers pairing (and a refusal), the staggered connect, power and its states, volume, apps and `close` going back to what was on, inputs, keys and the pointer, typing, toasts, links, screenshots and `peek` (with a stub mpv), `pipe` and `remote`, YouTube links and search (with a stub yt-dlp), DIAL as a real LG has it (a YouTube started over SSAP has no screen id until a DIAL launch re-attaches it; one DIAL launched, SSAP's close refuses with a 403, so `close` stops it over DIAL), `cast`, Developer Mode's local side, and the errors: the TV off, a refused or unanswered request, bad arguments. `lgtv` runs with a `PATH` of its own, where mDNS finds nothing, and HTTPS goes to a proxy that isn't there, so no test reaches the network. Not covered: playing a YouTube video (YouTube's lounge servers: those tests stop `lgtv` once DIAL has given it a screen id), walking an app's letter grid (the simulator can't draw one), Developer Mode's renewal at LG and `devmode fetch` (ssh to the TV), and `lgtv on` outside CI on Linux and `scripts/tv-emulator run`, as it broadcasts a real Wake-on-LAN packet. The Python `lgtv` runs through uv, as installed; with `BEAM_IMPL=go` the suite skips, as `beam-core` has no `lgtv`: its commands come to Go as `beam` commands.

`beam`'s own contract on an LG TV is `test_beam_lg.py`: `status` and `status --json`, `on`, `off` (and the sleep timer it cancels), `vol`, `mute` and `unmute`, which TV a command goes to (the current one, `beam <tv> <command>` by name or prefix, `-t`, `BEAM_TV`, a command word over a TV named like it, two simulators), and what the Go `beam` hands back to the bash one; `test_beam_lg_pipe.py` holds `beam pipe` and `beam remote` (in a pseudo-terminal) to the same, and `test_beam_lg_apps.py` `beam app`, `close` (going back to what was on), `input`, `key` and `notify`. It runs the real `beam`, installed in a scratch home: by default the bash `beam` alone (`BEAM_NO_CORE=1`) with the Python `lgtv`; with `BEAM_IMPL=go` with `beam-core` beside it, where each test also checks that the Python `lgtv` didn't run, and the handed-back commands are compared with the bash `beam`'s run byte for byte.

### End-to-end tests

`tests/e2e` runs whole journeys through `beam` as you would at the terminal, and checks what you'd see: beam's output and the TV's state. Power off, `status` and the bar's `pipe` saying off, Wake-on-LAN back on; volume, mute and unmute; the sleep timer, set, cancelled and fired; inputs and apps, opened and closed; keys, `remote` on a pty, typing, a toast, a screenshot; casting a file and a link, and stopping; `beam web`'s `/tvs` and `/cast` with the token; which TV a command goes to (`beam <tv> ...` by name or prefix, `-t`, `BEAM_TV`, `beam use`); and `beam devmode status`. Each journey runs twice: with `beam-core` beside `beam` (built from `core/`, or `BEAM_CORE=`), and with `BEAM_NO_CORE=1`. Not everything has a Go side yet: `beam cast` and `beam web`'s `/cast` go through the Python `cast`, which uses the Python DLNA client in-process either way, so the Go DLNA client (`beam-core dlna`) isn't reached by these journeys; its own contract tests (`tests/contract/test_dlna.py`) cover it. `beam screen` isn't covered, as it changes your desktop.

The speaker journeys (`test_speaker_journeys.py`) link the TV to a Sonos (`sonos=den` on its line): `beam vol up`, `down` and `N`, `mute` and `unmute` change the speaker and leave the TV alone (both simulators are checked); `-s`, `--speaker`, `--sonos`, `BEAM_SPEAKER` and `BEAM_SONOS` pick another speaker, by name or prefix, with or without a link; `beam sonos volume`, `relative_volume`, `mute` and `playback` (Beam's own `sonos.py`) and `play`, `pause`, `stop`, `state` and `track` (handed to [soco-cli](https://github.com/avantrec/soco-cli), the pinned one, fetched by uv); `beam status` and `--json` with the speaker's volume, mute and playback, and with it not answering; and what the bar and the remote show for volume, as `Service.qml` reads it from `status --json` (the test checks the QML still reads it that way). The Go `beam` has no speakers yet: with one linked or picked it hands the command back to the bash `beam`, and the Go journeys check that it was asked and that only `sonos.py` spoke to the speaker.

Against the [LG simulator](tests/sim/lgtv_sim.py) (with `--dlna`, the DLNA renderer `beam cast` sends to) and two [Sonos simulators](tests/sim/sonos_sim.py) (UPnP on port 1400: RenderingControl, AVTransport, ZoneGroupTopology, DeviceProperties and the device description; each on a loopback address of its own, as soco-cli only uses 1400; started only for the speaker journeys, so where they can't start, off Linux where both would need 127.0.0.1:1400, only those skip), in a scratch home whose only TV and speakers are on loopback addresses. Neither `beam` nor soco-cli discovers a speaker here: both are given its address, so nothing goes out on SSDP:

```sh
tests/e2e/run -v                                     # in a network namespace of its own (Linux): everything
python3 -B -m unittest discover -s tests/e2e -v      # the same without it; Wake-on-LAN skips
```

`tests/e2e/run` fetches what uv and Go need, then runs the tests in an `unshare` namespace holding only loopback and a dummy interface, with the host's avahi, D-Bus, resolved, nscd and mDNSResponder sockets hidden by a mount namespace, so even Wake-on-LAN's broadcast comes back to the simulator and goes nowhere else, and no mDNS lookup gets out (on Ubuntu 24.04, allow it with `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`). CI runs it strict. In the simulator mode the scratch config has the simulator's MAC only inside the namespace, so outside it nothing can send a wake packet; plain HTTP and HTTPS go to a proxy that isn't there (loopback is reached directly), and `LGTV_DEVMODE_URL` points `devmode status` at the simulator's stand-in for LG's server. A journey also turns off a simulated TV with Quick Start+, which stays in standby, answering. Casting needs ffmpeg (and yt-dlp for a link); On the simulator nothing reaches the internet, so `beam tv youtube` (YouTube's servers) skips there; closing a YouTube a phone cast to (a DIAL launch) runs there. Real mode does use the internet: `beam tv youtube` plays a public video, and `devmode status`, when the TV has a Developer Mode token, asks LG's server how long the session has left. Typing skips on a real TV, as it needs a text field open there.

Against a real LG TV, only when you ask for it with both variables (never in CI):

```sh
python3 -B tests/e2e/e2e.py --dry-run-real-config   # what it would copy and contact; connects to nothing
BEAM_E2E_REAL=1 BEAM_E2E_HOST=192.168.1.20 python3 -B -m unittest discover -s tests/e2e -v
BEAM_E2E_REAL=1 BEAM_E2E_HOST=192.168.1.20 BEAM_E2E_SPEAKER=arc python3 -B -m unittest discover -s tests/e2e -v   # and its Sonos
```

Real mode copies just that TV's line (address and MAC; no linked speaker, and no speaker at all unless `BEAM_E2E_SPEAKER` names one; no other TV), its pairing key and its Developer Mode token from your config into a scratch home. Before the first test it saves the TV's power, volume, mute and what's on screen (an app or an input). A TV that's off, or in standby (with Quick Start+ an "off" TV still answers, as Active Standby or Suspend), is woken for the run; if that fails, no test runs. One in Screen Off (on, the panel dark) has its screen turned on, and off again at the end. After each test the volume, mute and app are put back (and the TV woken, if a test left it off); at the end all of it, and a TV that was off or in standby is turned off again, never woken just for that: if a wake is still booting it, restore waits up to a minute for it and turns it off. That also happens on a failure, at exit, and on Ctrl-C, SIGTERM or SIGHUP, which then end the run at once, so no later test touches the TV. Each step of putting it back is tried on its own, and any that fails is named on stderr. What the tests do there is harmless: the volume set to its level (moved into 2-98 first), one step up and one down, then 2 above it, and back; mute and unmute; a toast; the TV's Web Browser opened and closed; an input switched and back; arrow, Home and Back keys and the same through `remote`; a screenshot to the scratch home; a 6-second test clip cast from this computer, as a file and as a link (port 8765, which `beam firewall` opens; the cast tests skip if your own cast service holds it); a 19-second public YouTube video; `beam tv off --cancel` (no sleep timer is set, as a run killed outright would leave it to fire); the TV turned off and woken (when its MAC is saved); and `devmode status`, which only reads. No purchases, settings, system menus or Developer Mode installs.

With `BEAM_E2E_SPEAKER` too (a Sonos's name as in your config; the dry run takes it as well), the speaker journeys run on that Sonos. Its definition is copied into the scratch config beside the TV's line; the TV must be linked to it (or to no speaker), and only the speaker journeys link it, so the other journeys still go to the TV's own volume. The TV must be on already, or nothing runs, and the power journeys (turning it off, waking it) skip: a soundbar on the TV's HDMI eARC hears those over HDMI-CEC, which can switch its source, stop its music or put it in standby. The TV's own volume steps can reach it over CEC as well (a TV that passes its volume to the soundbar), so the soundbar's level may move with them during a test; the speaker's own restore after every test (below) puts it back. Before the first test the speaker's volume and mute are saved (read by Beam's `sonos.py` at its address). After every test, and at the end, also after a failure, at exit and on SIGINT, SIGTERM or SIGHUP, the speaker is sent SetVolume and SetMute with those saved values: first, then again after the TV is put back, so they are always the last it's told. The TV's volume and mute are put back with the speaker unlinked first, so they reach the TV. On a signal, each `beam` a journey was running is killed with its whole process group before anything is put back, so nothing it started (a `sonos.py` SetVolume) lands afterwards. `test_real_restore.py` drills all that on the simulators: a SIGTERM and a SIGINT mid speaker journey, a SIGTERM with a `beam vol` still in flight (its process group must be gone, and it must never reach the speaker), a speaker journey that fails, and a TV that's off (refused); their TV restore ends with a step that reaches the speaker, so the speaker is seen to be put back after it. Only Beam's `sonos.py` `volume` and `mute` are used to put it back, and soco-cli is fenced in real mode (neither uv nor soco-cli is run for it). All that's done to it: its volume moved by 2 (or set to its level ±2) and back, mute and unmute, and reads (`status`, `playback`). Never grouping, play, pause or stop, the queue or a playlist, or its settings: the journeys that would (`vol up`/`down`, which step by 5; soco-cli's play, pause and stop) skip, and so do the simulator-only parts of the status and bar journeys (a muted or silent speaker set on the simulator, no speaker linked), each reported as a skipped subtest.

## Dependencies

Each kind of dependency is declared in one place:

| What | Where | Who gets it |
|---|---|---|
| Python libraries of the uv scripts (`lgtv`, `samsungtv`, `androidtv`, `mpris.py`) | each script's PEP 723 header, with an upper bound, and its lock beside it (`lgtv.lock`, `mpris.py.lock`, ...) | users: uv installs the locked versions on a tool's first run |
| Programs (python, uv, jq, ffmpeg, yt-dlp, ...) | `packaging/aur/*/PKGBUILD` (all three), `packaging/homebrew/beam-tv.rb` and `flake.nix`, kept the same; [docs/install.md](docs/install.md#what-each-program-is-for) says what each is for | users |
| Dev tools (uv for CI, ruff, ShellCheck) | `requirements-dev.txt` | contributors and CI only |
| The Go core's toolchain (`beam-core`; standard library only, no modules) | `core/go.mod` | whoever builds it: `install.sh` with Go installed, and the packages |

After changing a script's `dependencies`, lock it again and commit the lock: `uv lock --script .local/bin/lgtv` (CI fails on a stale lock; `tests/test_locks.py` checks it offline). To move a lock to newer versions within the header's bounds, `uv lock --script FILE --upgrade`. Every packaging channel installs the locks beside the scripts, since uv reads a script's lock from beside the path it runs.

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
| `lg` | [tests/sim/lgtv_sim.py](tests/sim/lgtv_sim.py), a simulator of webOS's SSAP API | Pairing and the client key, volume, power, apps, inputs, keys on the pointer socket, typing, toasts, screenshots (`lgtv shot`, grid typing), a dropped connect handshake, `lgtv pipe`'s subscriptions, turning off and Wake-on-LAN, and the read-only calls a real TV answers | 192.0.2.20 |
| `samsung` | [tests/sim/samsungtv_sim.py](tests/sim/samsungtv_sim.py), a simulator of Tizen's remote WebSocket and REST API, with the DLNA volume Samsung TVs answer | Pairing and the token, keys, apps (listed or not), deep links, `samsungtv find`, standby and Wake-on-LAN | 192.0.2.30 |
| `roku` | [tests/sim/roku_sim.py](tests/sim/roku_sim.py), a simulator of Roku's [External Control Protocol](https://developer.roku.com/docs/developer-program/dev-tools/external-control-api.md) (HTTP on port 8060), a Roku TV or a streaming stick | SSDP discovery (`roku:ecp`) on the network; the endpoints themselves are checked on 127.0.0.1 in the ordinary suite. Ground for `rokutv` ([#13](https://github.com/eyadsibai/beam-tv/issues/13)), which doesn't exist yet | 192.0.2.40 |

The simulators test Beam's side of each protocol, not the TVs' firmware: they answer in the shapes the client libraries expect ([aiowebostv](https://github.com/home-assistant-libs/aiowebostv), [PyWebOSTV](https://github.com/supersaiyanmode/PyWebOSTV), [samsungtvws](https://github.com/xchwarze/samsung-tv-ws-api)), so a change in a real TV's behaviour still needs a real TV. LG's own emulator (a 1.3 GB VirtualBox image behind a licence click, discontinued after webOS 6) and Samsung's Tizen Studio emulator aren't documented to run the control API Beam uses, and webOS OSE doesn't include it.

Everything runs in a network namespace of its own (`unshare`, no root) that holds only dummy interfaces on 192.0.2.0/24, a range no real network uses; this computer is 192.0.2.1 there. A mount namespace hides the host's avahi, D-Bus, resolved, nscd and mDNSResponder sockets, which an mDNS lookup would otherwise go out through. Nothing in it can reach your network or the internet, so a test can't touch a real TV, while discovery, SSDP and Wake-on-LAN behave as at home. The tests run only inside it (`scripts/tv-emulator run` enters it) and skip everywhere else. You need util-linux, iproute2, python3, uv and openssl, and ffmpeg with H.264 and AAC encoders (libx264) for the test videos, without which the `dlna` tests skip; for `dlna`, `gmediarender` on your PATH or Nix (which builds it from the flake's nixpkgs, about 880 MB with GStreamer the first time). Ubuntu 24.04 confines unprivileged namespaces: allow them with `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`. `GET http://<address>:<port>/_sim/state` shows a simulator's state (port 1817 for LG, 9197 for Samsung, 8060 for Roku). `POST` a JSON object to `/_sim/set` on the same port to change it, as the tests do: for the LG simulator, for example, `{"screenshot": [r, g, b]}` (or a base64 JPEG or PNG) sets what `executeOneShot` captures, `{"stall_handshakes": N}` leaves the next N WebSocket handshakes unanswered, as a real TV now and then does, `{"sound_output": "external_arc"}` sends the sound to a soundbar, `{"power": "Active Standby"}` sets the state an "off" TV with Quick Start+ answers with, and `{"errors": {"<uri>": "401 insufficient permissions"}}` refuses a request as current firmware refuses some. [lgtv_sim.py](tests/sim/lgtv_sim.py)'s docstring lists them all.

The Roku simulator needs only Python's standard library, so it also runs outside that network: `python3 tests/sim/roku_sim.py --port 0 --ssdp-port 0` serves on 127.0.0.1 with free ports and prints them. `tests/test_roku_sim.py` runs it that way in the ordinary suite, and `tests/contract/test_roku.py` describes what `rokutv` must do against it: status, power (a stick can't turn off), keys, volume steps and mute, inputs, apps by name, YouTube links, typing, and a clear error when the Roku's *Control by mobile apps* setting refuses. Roku goes straight to the Go core, so those tests skip until `rokutv` exists; `BEAM_IMPL=go` (with `BEAM_CORE=path/to/beam-core`) or `BEAM_ROKUTV=path/to/rokutv` runs them against an implementation. Its knobs (`POST /_sim/set`) switch between a TV and a stick, the control setting, power, the app on screen and the app list; [docs/design/roku.md](docs/design/roku.md) has the plan.

CI also tests HDMI-CEC on a virtual bus: the kernel's `vivid` driver with `cec-follower` playing the TV ([test_cec_vivid.py](tests/emulator/test_cec_vivid.py)). Loading `vivid` needs root, so that runs only in CI, never through `tv-emulator`. Sonos, HEOS, MusicCast and Google Cast have no emulator to test against.

## The Android TV emulator

`androidtv` can be tested against a real Google TV: Google's own TV system image in the Android emulator, which ships the Android TV Remote Service that Beam talks to. `scripts/android-tv-emulator` sets it up in `~/.cache/beam-atv-emulator` (nothing is installed system-wide, and your own `~/.android` isn't touched): with Nix, the emulator and adb come from nixpkgs' `androidenv`; without it, from Google's packages on dl.google.com. The image is `system-images;android-36;google-tv;x86`: the remote service carries 32-bit ARM code, which the x86 image runs through its ARM translation and the x86_64 image refuses (the service isn't installed there). The first start downloads about 1.3 GB (the system image is about 1 GB of it) and unpacks to about 9 GB. On Linux it needs KVM (`/dev/kvm`); the emulator takes about 3.5 GB of memory. On an Arm machine (an Apple Silicon Mac, an Arm Linux box) the script takes the `arm64-v8a` image instead, which is untested: CI runs the x86 one on Linux.

```sh
scripts/android-tv-emulator start            # add --headless for no window; prints the config line
BEAM_EMULATOR=1 uvx --with pytest pytest -v tests/emulator
scripts/android-tv-emulator stop
```

`start` returns once the TV is really ready, not only booted: the package manager answers, the remote service is installed and listening, the home screen is in front, and the Play Store has updated itself. A first boot with a network updates the Play Store about half a minute in, which kills whatever it was showing; tests that ran into that failed now and then. An image whose Play Store doesn't update (no network, or already current) waits `BEAM_ATV_SETTLE_TIMEOUT` (150 s) for it, then goes on.

The suite pairs the real `androidtv` with the emulator (it reads the code off the TV's screen with `scripts/android-tv-emulator pair-code`), then checks each command from inside the TV with adb: keys through the focused view and the activity in front, `app`, typing into a text field, volume and mute through the audio service, `off` and `on` through the power manager, `beam status --json`, and the bar remote's `pipe`. It uses a scratch config whose only TV is the emulator at 127.0.0.1, so it never reaches a TV on your network. Without `BEAM_EMULATOR=1` it's skipped.

To try Beam by hand against it, add the line `start` prints (`BEAM_TV_emulator="androidtv 127.0.0.1"`) to your config and run `beam -t emulator tv pair`; the emulator shows the code. The remote's ports appear on 127.0.0.1:6466 and 6467, through the emulator's own port redirection (not `adb forward`: the remote service hangs up on connections that reach it from the TV's own loopback); if those are taken, export `BEAM_ATV_API_PORT` and `BEAM_ATV_PAIR_PORT` (different ports) for both `start` and the suite, which asks the script for the config line, and the line gets `api_port=` and `pair_port=`. `scripts/android-tv-emulator adb ...` runs adb against the emulator, and `--help` lists the other settings.

CI runs the suite in its own workflow (`.github/workflows/android-tv-emulator.yml`) on pull requests that touch `androidtv`, `beam`, `tvcommon.py` or the suite, and on demand.
