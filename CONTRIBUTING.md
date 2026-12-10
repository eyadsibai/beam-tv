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
| `dlna` | A small UPnP/DLNA client and HTTP Range server, with no dependencies |
| `tv-screen` | The TV as a wireless screen, with Sunshine and Moonlight: **extend** (a 4K@60 extra Hyprland monitor with its own workspaces) or **mirror** (the TV shows your screen). Opens Moonlight on the TV straight into the stream, switches layouts live, routes the audio, and puts the TV back on what it was showing when you stop. [Setup](docs/wireless-screen.md) |
| `eyad.beam` | The [Omarchy bar widget](docs/omarchy-and-mac.md#on-the-omarchy-bar), with a floating remote and a caster, plus a **TV** submenu in the Omarchy menu. In English and Arabic |
| `Beam.app` | The [macOS menu-bar app](docs/omarchy-and-mac.md#on-a-mac-the-menu-bar-app): power, volume, scenes and the TV picker in the menu bar, and the same remote and caster windows |

`beam tv` picks the tool from the kind of the current TV (`BEAM_TV_<name>="lg ..."`, `samsung`, `androidtv`, `dlna` or `cec`); `.local/share/beam/tvcommon.py` resolves names, kinds and settings for all of them. The Python tools declare their libraries in PEP 723 script headers, and `uv` fetches them on first run.

## Tests

```sh
python3 -B -m unittest discover -s tests -v
```

CI also runs `shellcheck`, `ruff`, a QML syntax check, the checks `omarchy plugin validate` makes, a translation check, and an install/uninstall round-trip. The completion tests check every subcommand in each command's `--help` against the bash, fish and zsh completions, so a new subcommand needs adding to all three (they skip fish and zsh when those shells aren't installed; `tests/zsh_complete.zsh` drives zsh's completion on a pty). `cectv`'s tests run it against a stand-in `cec-client` (`tests/stubs/cec_client.py`) that prints what libcec's does and records what it's sent. The skill test checks that every command [the agent skill](skills/beam/SKILL.md) mentions is in its tool's `--help`.

Before opening a PR, also run `uvx ruff check .local/bin/{androidtv,cast,cectv,dlna,lgtv,samsungtv} .local/share/beam tests`.

### Testing against emulators and simulators

The unit tests replace every TV with a stub. `scripts/tv-emulator` runs things that speak the real protocols instead, so Beam can be tested end to end, on your machine (Linux) and in CI ([emulators.yml](.github/workflows/emulators.yml)):

```sh
scripts/tv-emulator all start      # or: dlna | lg | samsung, each start|stop|status
scripts/tv-emulator run python3 -B -m unittest discover -s tests/emulator -v
scripts/tv-emulator stop
```

| Device | What it is | What it checks | Address |
|---|---|---|---|
| `dlna` | [gmrender-resurrect](https://github.com/hzeller/gmrender-resurrect), a real UPnP MediaRenderer, playing into GStreamer at real speed with no picture or sound | Discovery, setup, `dlna`, and `cast`'s queue: play, pause, seek, next, the end of a video, stop, volume and mute | 192.0.2.10 |
| `lg` | [tests/sim/lgtv_sim.py](tests/sim/lgtv_sim.py), a simulator of webOS's SSAP API | Pairing and the client key, volume, power, apps, inputs, keys on the pointer socket, typing, toasts, `lgtv pipe`'s subscriptions, turning off and Wake-on-LAN | 192.0.2.20 |
| `samsung` | [tests/sim/samsungtv_sim.py](tests/sim/samsungtv_sim.py), a simulator of Tizen's remote WebSocket and REST API, with the DLNA volume Samsung TVs answer | Pairing and the token, keys, apps (listed or not), deep links, `samsungtv find`, standby and Wake-on-LAN | 192.0.2.30 |

The simulators test Beam's side of each protocol, not the TVs' firmware: they answer in the shapes the client libraries expect ([aiowebostv](https://github.com/home-assistant-libs/aiowebostv), [PyWebOSTV](https://github.com/supersaiyanmode/PyWebOSTV), [samsungtvws](https://github.com/xchwarze/samsung-tv-ws-api)), so a change in a real TV's behaviour still needs a real TV. LG's own emulator (a 1.3 GB VirtualBox image behind a licence click, discontinued after webOS 6) and Samsung's Tizen Studio emulator aren't documented to run the control API Beam uses, and webOS OSE doesn't include it.

Everything runs in a network namespace of its own (`unshare`, no root) that holds only dummy interfaces on 192.0.2.0/24, a range no real network uses; this computer is 192.0.2.1 there. Nothing in it can reach your network or the internet, so a test can't touch a real TV, while discovery, SSDP and Wake-on-LAN behave as at home. The tests run only inside it (`scripts/tv-emulator run` enters it) and skip everywhere else. You need util-linux, iproute2, python3, uv and openssl, and ffmpeg with H.264 and AAC encoders (libx264) for the test videos, without which the `dlna` tests skip; for `dlna`, `gmediarender` on your PATH or Nix (which builds it from the flake's nixpkgs, about 880 MB with GStreamer the first time). Ubuntu 24.04 confines unprivileged namespaces: allow them with `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`. `GET http://<address>:<port>/_sim/state` shows a simulator's state (port 1817 for LG, 9197 for Samsung).

CI also tests HDMI-CEC on a virtual bus: the kernel's `vivid` driver with `cec-follower` playing the TV ([test_cec_vivid.py](tests/emulator/test_cec_vivid.py)). Loading `vivid` needs root, so that runs only in CI, never through `tv-emulator`. Sonos, HEOS, MusicCast and Google Cast have no emulator to test against.
