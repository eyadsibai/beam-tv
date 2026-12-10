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

`beam tv` picks the tool from the kind of the current TV (`BEAM_TV_<name>="lg ..."`, `samsung`, `androidtv`, `dlna` or `cec`); `.local/share/beam/tvcommon.py` resolves names, kinds and settings for all of them. Sonos speakers are `.local/share/beam/sonos.py`, which speaks their UPnP with the standard library.

## Tests

```sh
python3 -B -m unittest discover -s tests -v
```

CI also runs `shellcheck`, `ruff`, a QML syntax check, the checks `omarchy plugin validate` makes, a translation check, and an install/uninstall round-trip. The completion tests check every subcommand in each command's `--help` against the bash, fish and zsh completions, so a new subcommand needs adding to all three (they skip fish and zsh when those shells aren't installed; `tests/zsh_complete.zsh` drives zsh's completion on a pty). `cectv`'s tests run it against a stand-in `cec-client` (`tests/stubs/cec_client.py`) that prints what libcec's does and records what it's sent. The skill test checks that every command [the agent skill](skills/beam/SKILL.md) mentions is in its tool's `--help`.

Before opening a PR, also run the linters CI runs, at the versions it runs them, which [`requirements-dev.txt`](requirements-dev.txt) pins (the one place they're pinned; the tests need nothing from it):

```sh
pin() { sed -n "s/^\($1==[^ ]*\).*/\1/p" requirements-dev.txt; }
uvx "$(pin ruff)" check .local/bin/{androidtv,cast,cectv,dlna,lgtv,samsungtv} .local/share/beam tests
uvx --from "$(pin shellcheck-py)" shellcheck .local/bin/beam .local/bin/tv-screen install.sh .local/share/bash-completion/completions/beam
```

CI also has Qt's `qmlformat` (from apt) for the QML check, and fish and zsh for the completion tests; without them those checks are skipped locally.

## Dependencies

Each kind of dependency is declared in one place:

| What | Where | Who gets it |
|---|---|---|
| Python libraries of the uv scripts (`lgtv`, `samsungtv`, `androidtv`, `mpris.py`) | each script's PEP 723 header, with an upper bound, and its lock beside it (`lgtv.lock`, `mpris.py.lock`, ...) | users: uv installs the locked versions on a tool's first run |
| Programs (python, uv, jq, ffmpeg, yt-dlp, ...) | `packaging/aur/PKGBUILD`, `packaging/homebrew/beam-tv.rb` and `flake.nix`, kept the same; [docs/install.md](docs/install.md#what-each-program-is-for) says what each is for | users |
| Dev tools (uv for CI, ruff, ShellCheck) | `requirements-dev.txt` | contributors and CI only |

After changing a script's `dependencies`, lock it again and commit the lock: `uv lock --script .local/bin/lgtv` (CI fails on a stale lock; `tests/test_locks.py` checks it offline). To move a lock to newer versions within the header's bounds, `uv lock --script FILE --upgrade`. Every packaging channel installs the locks beside the scripts, since uv reads a script's lock from beside the path it runs.
