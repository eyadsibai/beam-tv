# Dependency audit and compiled-core plan

This is the plan for [#81](https://github.com/eyadsibai/beam-tv/issues/81). It changes no code. It lists every package and program Beam depends on, measures what they cost, gives a verdict for each, and recommends whether and how to move the control path to a compiled language. The user decides before any rewrite starts.

Measured on 2026-12-10 against `origin/main` at `3fa4adf`, on an x86_64 laptop with 4 cores running Arch (Omarchy), Python 3.14.10, uv 0.13.12, Go 1.27.4 and hyperfine 2.0.0. Every command ran with a scratch `HOME` and `XDG_*` directories and talked only to the simulators from #76 on 127.0.0.1. Nothing touched a real TV, speaker or the user's config. Section 2 has the method. Anything not verified is marked **(unverified)**.

## Summary

**Recommendation: trim first, then move the control path to Go, one TV kind at a time.**

1. **Phase 0, the trims (about a week, no new language). Done: see [section 4.4.1](#441-phase-0-what-was-done).** Use `ffmpeg-headless` in the Nix package (the closure drops from 1296 MiB to 792 MiB). Load Pillow in `lgtv` only to read a screenshot (it stays a dependency: decoding with ffmpeg instead was tried and turned down, see 4.4.1). Replace soco-cli with the UPnP SOAP that `dlna` already speaks (27 MB, 26 packages, FastAPI and uvicorn, for 4 calls). Pin the uv scripts' versions. Fix the 200 ms that samsungtvws sleeps after every key press.
2. **Then a single static Go binary** (`beam-core`, linked as `lgtv`, `samsungtv`, `androidtv` and so on), replacing one TV kind at a time: first the small `dlna`, to prove the build and the packaging, then LG. Each step keeps the same commands and the same `--json`, and is checked against the simulators and emulators before the Python tool is removed. After LG there is a go/no-go point.
3. **Python stays** for `cast` (the ffmpeg and yt-dlp glue, the queue, the HTTP server), `beam web`, `beam mcp`, `beam doctor`, `beam library` and `beam mpris`. tv-screen stays in bash, the Omarchy plugin stays QML, and the Mac app stays Swift and keeps calling the commands.

**Why.** Each command pays for its start, not for the network. Against the LG simulator, `lgtv vol` takes **126 ms**, and `beam tv vol` takes **180 ms**. The same SSAP exchange as a 6.9 MB static Go binary takes **4.8 ms**. A stdlib-only Python client, with no uv, no asyncio and no websockets, takes **33 ms**. The bar and the Mac app poll `beam status --json` every 5 s while their panel is open, and each poll costs **293 ms** and about 420 ms of CPU. The first run of each uv tool downloads its libraries from PyPI: **2.3 to 3.0 s** cold, with 47 MB in uv's cache, and it **fails with no network** (section 2.3).

**What a Go core costs.** About 12 to 17 developer-weeks for all TV kinds (section 4.5). The packaging needs a Go toolchain at build time in the AUR and Homebrew, and `buildGoModule` in Nix. Beam must also own the Android TV Remote v2 and Cast v2 protocols, which `androidtvremote2` and `pychromecast` handle today. In return, the TV control no longer runs uv or fetches packages at runtime, and works offline from the first run.

| Dependency | What Beam uses it for | Cost (measured) | Health | Verdict |
|---|---|---|---|---|
| uv | runs the 4 uv scripts and fetches their libraries | 47 MiB (Arch), 103 MiB Nix closure; first run 2.3 to 3.0 s and needs PyPI | very active (Astral) | keep for now; gone from the control path with the Go core |
| Python ≥ 3.11 | every tool; `beam` and `tv-screen` are bash but call it | 74 MiB (Arch), 213 MiB Nix closure; 11 ms per start | — | keep (cast, web, mcp, doctor, library stay Python) |
| websockets | LG SSAP connection (`lgtv`) | 0.9 MB, 0 deps; Python start plus import 68 ms | 1 main maintainer, very active | keep while `lgtv` is Python; Go core replaces it |
| Pillow | reading pixels for LG letter-grid typing (`lggrid.py`) | 19.6 MB of `lgtv`'s 21 MB | very active | **replace**: decode the screenshot with ffmpeg (already required). Not done: Pillow stays, imported only to read a screenshot ([4.4.1](#441-phase-0-what-was-done)) |
| samsungtvws | Samsung keys, app list and launch (`samsungtv`) | 5.8 MB, 10 packages; 200 ms sleep per key | 2 maintainers, active, used by Home Assistant | **replace** in the Go core (small protocol); fix the sleep now |
| androidtvremote2 | Android TV Remote v2: pairing, keys, apps, text, volume (`androidtv`) | 18 MB, 6 packages (cryptography is 14.9 MB) | 1 maintainer, active, used by Home Assistant | keep until its Go phase; hardest protocol to own |
| dbus-fast | `beam mpris` (desktop media keys) | 2.5 MB, 0 deps | active (Home Assistant's maintainers) | keep (mpris stays Python) |
| soco-cli (`sonos`) | Sonos volume, mute, playback | 27 MB, 26 packages incl. FastAPI, uvicorn, pydantic, lxml; 110 ms per call | 1 maintainer; AUR copy lags (0.4.82 vs 0.5.0) | **replace** with SOAP (as `dlna`); keep `beam sonos …` passthrough optional |
| pychromecast (#75) | Google Cast media and volume | 8.1 MB, 10 packages; Python start plus import 111 ms | Home Assistant libs, 156 open issues and PRs; pulls `casttube` (last release 2020) | keep for #75; replace with Cast v2 in Go later |
| aiohttp (#76) | the LG and Samsung simulators, tests only | 12 MB, 9 packages | very active | keep (test only) |
| ffmpeg | `cast` transcoding, subtitles, thumbnails | Arch 50 MiB; Nix closure 984 MiB (full) vs 314 MiB (headless) | very active | keep; **trim Nix to `ffmpeg-headless`** |
| yt-dlp | `cast` links, YouTube search (`tvcommon.py`) | Arch 32 MiB; Nix closure 705 MiB (with deno and ffmpeg-headless) | very active | keep |
| jq | JSON in `beam` and `tv-screen` (bash) | 0.5 MiB | active | keep; goes away as `beam` moves to Go |
| cec-client (libcec) | `cectv`, HDMI-CEC | 1.4 MiB, optional | 1 main maintainer | keep |
| Sunshine, hyprctl, pactl | `tv-screen` (wireless screen) | optional, Linux only | active | keep |
| adb (#78) | Android TV extras over network debugging | 8.7 MiB, optional | Google | keep (optional) |
| avahi-resolve, mpv, ssh, qrencode | LG mDNS name, `lgtv peek`, LG Developer Mode token, web QR code | optional | — | keep (optional) |
| Swift packages | none: `macos/Package.swift` has no dependencies | — | — | nothing to do |

## 1. Inventory

### 1.1 Python packages in the uv script headers

Four scripts on `main` declare dependencies in a PEP 723 header and run through `uv run -q --script`. uv resolves the newest versions that match, because there is no lock file. The versions below are what it resolved on 2026-12-10 (with `uv pip compile` for Python 3.13; installing them on 3.14 got the same top-level versions).

| Script | Header | Resolves to (direct plus transitive) | Installed size |
|---|---|---|---|
| `.local/bin/lgtv` | `websockets>=13`, `pillow` | websockets 17.4, pillow 13.0.0 | 21 MB (pillow.libs 14.0, PIL 5.6, websockets 0.9) |
| `.local/bin/samsungtv` | `samsungtvws>=3` | samsungtvws 3.0.7, websocket-client 1.9.2, requests 2.34.2, urllib3, certifi, idna, charset-normalizer, yarl 1.25.1, multidict, propcache (10) | 5.8 MB |
| `.local/bin/androidtv` | `androidtvremote2>=0.2` | androidtvremote2 0.3.3, protobuf 7.37.0, cryptography 51.0.1, cffi, pycparser, aiofiles (6) | 18 MB (cryptography 14.9) |
| `.local/share/beam/mpris.py` | `dbus-fast>=2.21` | dbus-fast 5.2.0 (1) | 2.5 MB |

Sizes are each package set installed alone into a scratch venv with copies, not links (`UV_LINK_MODE=copy`), on CPython 3.14 x86_64. In uv's cache the four environments share one 47 MB archive through hard links, plus 12 MB of package index cache.

**websockets** (`lgtv`): the SSAP connection on `wss://TV:3001` and the pointer-input socket (`.local/bin/lgtv` lines 197-266). Beam uses `connect`, `send`, `recv` and `close`. The SSAP protocol itself is Beam's own code. It has no dependencies. Health: release 17.4 on 2026-10-30, 1 open issue, and 194 commits in the last year by one maintainer (aaugustin) against a handful by others. Risk: low. The header has no upper bound, though, so a future major release with API changes would reach users on their next first run; it should cap the major version.

**Pillow** (`lgtv`, via `.local/share/beam/lggrid.py`): only for typing on the letter grids that Plex, Prime Video and Shahid draw. It opens the TV's screenshot and reads pixels (`getpixel`, `convert("L")`, `ImageChops.difference`, lines 76, 105-120 and 196-204). The import is lazy, but uv installs it for every LG user, so everyone pays 19.6 MB for a feature few use. Health: very active (13.0.0 on 2026-10-16). Risk: low, but it's the biggest part of the LG install for the smallest part of its use.

**samsungtvws** (`samsungtv`): `SamsungTVWS(...).send_key`, `app_list`, `rest_app_run`, `run_app` and the pairing token file (`.local/bin/samsungtv` lines 137-141, 154-161, 290-340). Volume and mute don't use it: they go through `dlna` (line 165). Beam uses a small part of its 4530 lines: no art mode, no async API, no encrypted legacy API. Health: 3.0.7 on 2026-11-02, 15 open issues and PRs, two active maintainers (xchwarze 79 and chemelli74 78 commits in the last year), and Home Assistant's `samsungtv` integration pins it. Risk: medium. It pulls a second WebSocket client (websocket-client) and an HTTP stack (requests) for a few JSON messages. **Measured:** Beam's `connect()` (line 141) passes `key_press_delay=0.2`, and the library sleeps that long after every key, the last one included (`samsungtvws/connection.py` line 256). So `samsungtv key HOME` takes 396 ms, of which only 193 ms is CPU, where `samsungtv vol` takes 138 ms (section 2.2).

**androidtvremote2** (`androidtv`): the whole Android TV Remote v2 protocol: `async_generate_cert_if_missing`, `async_start_pairing`, `async_finish_pairing`, `async_connect`, `send_key_command`, `send_launch_app_command`, `send_text`, `volume_info`, `current_app`, `is_on` and `device_info` (`.local/bin/androidtv` lines 145-325). That is most of its 1369 lines (plus generated protobuf). Health: 0.3.3 on 2026-11-08, 2 open issues, all 26 commits in the last year by one maintainer (tronikos), pinned by Home Assistant's `androidtv_remote` integration. Risk: medium. It's a single maintainer, but Home Assistant depends on it, so breakage gets noticed fast. Its cost is `cryptography` (14.9 MB, a Rust-built wheel), used to make the self-signed client certificate once.

**dbus-fast** (`mpris.py`): exports the MPRIS media-player interface on the session bus (`.local/share/beam/mpris.py` lines 359-362). No dependencies. Health: 5.2.0 on 2026-10-02, maintained by Home Assistant's Bluetooth maintainers (bdraco). Risk: low.

### 1.2 Python packages the open PRs add

| PR | Branch | Adds | Notes |
|---|---|---|---|
| #75 Google Cast | `google-cast` | `pychromecast>=14,<15` in a new uv script, `.local/share/beam/chromecast.py` | resolves to pychromecast 14.1.1, protobuf, zeroconf 0.154.1, casttube 0.2.1, requests, urllib3, certifi, idna, charset-normalizer, ifaddr (10, 8.1 MB). Starting Python and importing it takes 111 ms. Uses `play_media`, `play`, `pause`, `stop`, `seek`, `update_status`, `block_until_active` and `YouTubeController`. Discovery doesn't use zeroconf: `discover.py` gets its own stdlib mDNS query for `_googlecast._tcp`. |
| #76 TV emulators | `tv-emulators` | `aiohttp>=3.9` in `tests/sim/lgtv_sim.py` and `tests/sim/samsungtv_sim.py` | test-only, 9 packages, 12 MB. Also `scripts/tv-emulator` needs `unshare` and `nsenter` (util-linux 2.38+), `ip`, and for DLNA gmrender-resurrect with GStreamer (about 880 MB from nixpkgs, per its header). The CEC test needs the `vivid` kernel module and `v4l-utils`. |
| #74 Android TV emulator | `atv-emulator` | none in Python | `scripts/android-tv-emulator` downloads the Android SDK emulator and the Google TV system image (about 1 GB to download, 9 GB unpacked, per its header). Test-only. |
| #78 Android TV ADB | `androidtv-adb` | none (`.local/share/beam/atvadb.py` is stdlib) | runs the `adb` binary (Android platform-tools) as an optional extra |
| #72 HEOS and MusicCast | `speaker-heos-musiccast` | none (`.local/share/beam/speaker.py` is stdlib) | HEOS CLI over TCP 1255 and Yamaha's HTTP JSON API, both written in Beam |
| #71 media library | `media-library` | none (`.local/share/beam/library.py` is stdlib) | Jellyfin and Plex over HTTP; one more ffmpeg call for subtitles |
| #69 app favourites | `app-favourites` | none (`.local/share/beam/tvapps.py` is stdlib) | |
| #79 args via stdin | `args-via-stdin` | none | passes links to yt-dlp with `--batch-file -` |

So after the open PRs merge, the Python packages are the five above plus pychromecast and the test-only aiohttp. Everything else new is stdlib.

**pychromecast** (#75): health 14.1.1 on 2026-11-03, 156 open issues and PRs, one main maintainer in the last year (elupus, 20 commits), pinned by Home Assistant's `cast` integration. Its `casttube` dependency (YouTube) had its last release in 2020 **(no commits found in the last year)**. Beam already speaks YouTube's lounge API itself in `.local/share/beam/ytlounge.py` for LG.

### 1.3 System programs

Found with a word search of `.local/bin`, `.local/share/beam`, the plugin, the Mac app and `install.sh`, then read at each call site.

| Program | Required? | Used by (files) | For | Install cost |
|---|---|---|---|---|
| `python3` ≥ 3.11 | required | `beam` (`PYTHON=`, line 67), `cast`, `cectv`, `dlna`, every `share/beam/*.py` | runs everything but the bash parts | Arch 74 MiB; Nix closure 213 MiB |
| `uv` | required | shebang of `lgtv`, `samsungtv`, `androidtv`; `beam` line 747 (`mpris`); `doctor.py` line 140 | runs the uv scripts and fetches their libraries | Arch 47 MiB; Nix closure 103 MiB; Homebrew no deps |
| `jq` | required | `beam` (37 uses), `tv-screen` (5), `install.sh` | JSON in bash: setup, status, tvs | Arch 0.5 MiB |
| `bash` ≥ 4 | required | `beam`, `tv-screen` | the dispatcher | macOS ships 3.2, so Homebrew's bash is a dependency |
| `ffmpeg`, `ffprobe` | required (casting) | `cast` lines 194-345, 1243, 1257; #71 `library.py` | probe, transcode (VA-API, NVENC, VideoToolbox, x264), subtitles, thumbnails | Arch 50 MiB with many libraries; Nix closure 984 MiB (`ffmpeg`) or 314 MiB (`ffmpeg-headless`) |
| `yt-dlp` | required (links) | `cast` line 345; `tvcommon.py` line 731 (search) | resolve links, YouTube search | Arch 32 MiB; Nix closure 705 MiB (pulls deno and ffmpeg-headless); Homebrew depends on python@3.15 |
| `ip` / `ifconfig`, `arp` | required | `discover.py` lines 62-65; `tvcommon.py` `mac_for` lines 688-700; `beam` | subnets for discovery, MAC for Wake-on-LAN | base system |
| `systemctl`, `systemd-run` | Linux | `sleep.py`, `tv-screen`, `beam firewall`, `web.py`, `doctor.py` | sleep timer, Sunshine unit, ufw check | base system |
| `sonos` (soco-cli) | optional | `beam` lines 465-468, 712, 722-733; `doctor.py` line 155 | Sonos volume, relative volume, mute, playback, and `beam sonos …` passthrough | 27 MB, 26 Python packages (below) |
| `cec-client` (libcec) | optional | `cectv` lines 175-436, `beam`, `doctor.py` | HDMI-CEC | Arch 1.4 MiB |
| `sunshine` | optional, Linux | `tv-screen` (25 uses) | wireless screen | AUR |
| `hyprctl`, `pactl` | optional, Linux | `tv-screen`, plugin `RemoteWindow.qml`, `doctor.py` | virtual monitor, audio routing | part of Hyprland, PipeWire |
| `adb` | optional (#78) | `atvadb.py` on #78 | Android TV screenshots, app list, playback position | Arch 8.7 MiB |
| `avahi-resolve` | optional | `lgtv` lines 109-113 | find `LGwebOSTV.local` without an address | Arch 1.9 MiB |
| `ssh` | optional | `lgtv` lines 1134-1150 | read LG Developer Mode's token | base system |
| `mpv` | optional | `lgtv` line 555 (`peek`) | show the TV's screen | — |
| `webos-dev-manager` | optional | `lgtv devmode gui` (line 1164) | LG Developer Mode GUI | — |
| `qrencode` | optional | `web.py` line 557 | QR code for `beam web` | — |
| `notify-send`, `xdg-open`, `xdg-user-dir`, `omarchy-shell` | optional | `beam`, `tv-screen`, `lgtv`, `mpris.py` | desktop glue | — |
| `ufw`, `sudo` | optional | `beam firewall`, `dlna`, `doctor.py`, `web.py` | open port 8765 for the TV | — |
| `osascript` | macOS | `macos/Sources/Beam/Shell.swift` line 111 | notifications from the Mac app | built in |

`wl-mirror` appears nowhere, on `main` or on any open PR branch. It isn't a dependency.

**soco-cli in detail:** `uv pip compile soco-cli` resolves 26 packages: soco 0.32.6, fastapi, starlette, uvicorn, pydantic, pydantic-core, lxml, anyio, h11, click, requests and others (27 MB; lxml 11.7 and pydantic-core 5.1). `sonos --version` alone takes 110 ms. `beam status` starts three of them at once (`beam` lines 466-468). Health: one maintainer (pwt, 70 of 72 commits in the last year, who also leads SoCo), 0 open issues, 0.5.0 on 2026-12-09. The AUR's `soco-cli` package, which the PKGBUILD's optdepends names, is at 0.4.82.

### 1.4 Swift packages

None. `macos/Package.swift` declares one executable target and no dependencies. The app (1979 lines in `macos/Sources/Beam`) runs `beam` and `cast` through `posix_spawn` of `/usr/bin/env` (`Shell.swift` line 237). It holds one `beam tv pipe` open for the remote (`RemoteSession.swift` line 42), and polls `beam status --json` every 5 s while watching and every 60 s otherwise (`Store.swift` lines 86-99).

### 1.5 Nix flake inputs

| Input | Locked | Used for |
|---|---|---|
| `nixpkgs` (nixos-unstable) | `f13cc22` | every system but Intel Macs |
| `nixpkgs-x86_64-darwin` (nixpkgs-26.05-darwin) | `a98cb21` | Intel Macs, which nixpkgs dropped after 26.05 |

There are no other inputs. The package (`flake.nix` lines 17-18) takes `bash python3 uv jq ffmpeg yt-dlp coreutils findutils gnugrep gnused gawk iproute2`. Its closure is **1296 MiB** (measured with `nix path-info -rS` on a fresh `nix build .#default`). By piece: `ffmpeg` (the full build, with ffplay; its closure holds SDL, PipeWire, GTK 4, libadwaita and zenity) 984 MiB, `yt-dlp` 705 MiB (it already brings `ffmpeg-headless`, deno and its own Python packages), python3 213 MiB, uv 103 MiB, jq 38 MiB. Switching the package's `ffmpeg` to `ffmpeg-headless`, which yt-dlp already pulls in, brings the closure to **792 MiB**. The headless build still has `hevc_vaapi`, `h264_vaapi`, `hevc_nvenc`, `h264_nvenc` and `libx264` (checked with `ffmpeg -encoders`), which is everything `cast` asks for on Linux. Without ffmpeg and yt-dlp, the closure would be 311 MiB.

The flake also makes uv fetch from PyPI at runtime (`UV_PYTHON` points at Nix's Python, line 67). So the Nix package isn't self-contained: the first `lgtv` on a NixOS machine still downloads websockets and Pillow.

### 1.6 What the AUR, Homebrew and Nix packages pull in

| Channel | File | Runtime dependencies | Optional |
|---|---|---|---|
| AUR `beam-tv-bin`, `beam-tv` | `packaging/aur/*/PKGBUILD` | python, uv, jq, bash, ffmpeg, yt-dlp | avahi, soco-cli, sunshine, hyprland, ufw, android-tools, libcec |
| Homebrew `beam-tv` | `packaging/homebrew/beam-tv.rb` | bash, ffmpeg (11 deps), jq, python@3.13, uv, yt-dlp (which depends on python@3.15, deno and curl-impersonate) | — |
| Homebrew cask `beam` | `packaging/homebrew/beam.rb` | the `beam-tv` formula, macOS 13+ | — |
| Nix | `flake.nix` | above | — |

All three install the same scripts, and all three leave the Python libraries for uv to fetch on first use.

Found along the way:
- The PKGBUILD lists `android-tools` as an optdepend "for apps list and text typing over ADB", but nothing on `main` calls `adb`. It only becomes true with #78.
- On a Mac, Homebrew ends up with two Pythons: python@3.13 for Beam and python@3.15 for yt-dlp (from `formulae.brew.sh` on 2026-12-10).

## 2. Measurements

### 2.1 Method

- `hyperfine -N` (no shell), with warmup runs. Each command ran through a wrapper (`env -i`) that sets a scratch `HOME`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` and `UV_CACHE_DIR`, and puts the worktree's `.local/bin` first on `PATH`.
- **Cold** means an empty `UV_CACHE_DIR` before every run (`--prepare 'rm -rf …'`), so uv resolves, downloads and installs, as on a user's first run. That includes PyPI download time on this connection, so it varies.
- **Warm** means uv's cache is filled.
- TV commands ran against the LG webOS and Samsung Tizen simulators from #76 (`tests/sim/lgtv_sim.py`, `tests/sim/samsungtv_sim.py`, read with `git show origin/tv-emulators:…`), bound to 127.0.0.1 and paired in the scratch config. The Android TV, Cast, CEC and Sonos paths have no 127.0.0.1 simulator, so only their `--help` start was measured.
- To see what a compiled or trimmed control path would cost, two throwaway probes did the same SSAP exchange as `lgtv vol` (connect over TLS, register with the saved client key, `ssap://audio/getVolume`): a 60-line Go program using `github.com/coder/websocket`, and a 37-line stdlib-only Python script with no asyncio. They live in the scratchpad, not in the repo.
- The machine was shared with other jobs. The final run waited for a load average below 2 and is in the tables (load average 1.8 at its start and its end). Earlier runs agreed with it within 5%, except one taken under heavy load.

### 2.2 Start and command times (warm)

| Command | Wall time (ms) | CPU, user + sys (ms) | Peak memory (MiB) |
|---|---|---|---|
| `/bin/true` (the floor for starting any process) | 1.6 | 1 | 4 |
| `python3 -c pass` | 10.5 | 10 | 9 |
| a uv script with no dependencies | 17.0 | 17 | 25 |
| Go probe `--help` | 2.3 | 2 | 5 |
| `beam help` | 54.7 | 54 | 24 |
| `beam tvs` | 102 | 101 | 24 |
| `lgtv --help` | 85.1 | 85 | 31 |
| `lgtv --help`, run by its environment's Python without uv | 77.0 | 76 | 31 |
| `samsungtv --help` | 73.5 | 73 | 27 |
| `androidtv --help` | 82.1 | 81 | 27 |
| `mpris.py --help` (uv) | 83.7 | 83 | 28 |
| `cast --help` | 63.9 | 63 | 29 |
| `dlna --help` | 53.1 | 53 | 25 |
| `cectv --help` | 54.3 | 54 | 24 |
| `tv-screen --help` | 57.3 | 57 | 24 |
| **`lgtv vol`** (LG simulator) | **125.6** | 123 | 36 |
| `lgtv vol`, without uv | 113.7 | 111 | 36 |
| **`beam tv vol`** (LG simulator) | **180.3** | 178 | 36 |
| **`beam status --json`** (LG simulator, no speaker) | **292.8** | 422 | 36 |
| **stdlib Python probe**, same SSAP `getVolume` | **33.1** | 31 | 20 |
| **Go probe**, same SSAP `getVolume` | **4.8** | 4 | 7 |
| `samsungtv vol` (Samsung simulator; goes through `dlna`) | 137.9 | 136 | 27 |
| `samsungtv key HOME` (Samsung simulator) | 395.7 | 193 | 38 |
| `beam tv key HOME` (Samsung simulator) | 448.3 | 245 | 38 |
| `sonos --version` (soco-cli, its own venv) | 110.4 | 110 | 44 |

40 runs each after 5 warmups; the standard deviation was under 9 ms for every row.

How the time splits, for `lgtv vol` against the simulator:
- Python's own start is about 11 ms, and `import tvcommon` (which brings in `ssl` and `asyncio`) adds about 32 ms.
- `uv run --script` adds 8 to 12 ms over running the same script with its environment's Python (`lgtv --help` 85 against 77 ms, `lgtv vol` 126 against 114 ms).
- What's left, about 37 ms, is importing websockets and doing the exchange. The exchange itself takes under 5 ms, as the Go probe shows.
- `beam tv vol` adds bash, `tvcommon.py env` (a second Python start to resolve the config), `readlink` and `dirname`: 9 processes in all, against 4 for `lgtv vol` (the script, uv, its Python, and `ip` for the MAC). Counted with `strace -f -e execve`, leaving out the measuring wrapper.
- `beam status --json` starts 47 processes: `lgtv` through uv, `tv-screen status` (with `systemctl` and `pactl`), four more Pythons, two jq, and sed, tr, cat, head and others. With a Sonos set up it starts three `sonos` processes as well (not in this measurement, since the scratch config had no speaker).

Where it matters: the remote windows (Omarchy, Mac, `beam web`) already keep one `beam tv pipe` open, so a key press there costs one message, not one start. The start cost lands on one-shot commands, scenes, the `beam mcp` tools (each runs `beam`), and the status polls of the bar and the Mac app.

### 2.3 First run (cold uv cache)

| Command | Wall time, mean ± σ (5 runs) | CPU (ms) | uv cache afterwards |
|---|---|---|---|
| `lgtv --help` | 2.30 ± 0.06 s | 344 | 23 MB |
| `samsungtv --help` | 2.47 ± 0.67 s | 473 | 11 MB |
| `androidtv --help` | 3.03 ± 0.85 s | 467 | 21 MB |
| `mpris.py --help` | 1.60 ± 0.06 s | 212 | — |
| a uv script with no dependencies | 0.056 ± 0.005 s | 55 | — |

The CPU column shows that most of the wall time is waiting on the network, so it depends on the connection. Python 3.14 was already installed, so uv didn't have to download one.

With no network, the first run fails: `UV_OFFLINE=1 lgtv --help` with an empty cache stops with "websockets was not found in the cache". So does any install whose first TV command runs before the machine is online.

### 2.4 Disk

| | Size |
|---|---|
| uv cache after the four `main` scripts ran once | 59 MB (47 MB archive, 12 MB index) |
| per script, installed alone | `lgtv` 21 MB, `samsungtv` 5.8 MB, `androidtv` 18 MB, `mpris` 2.5 MB |
| with #75 | `chromecast.py` 8.1 MB more |
| soco-cli (installed separately, often with `uv tool install`) | 27 MB |
| Nix closure of the package | 1296 MiB; 792 MiB with `ffmpeg-headless` |
| Go probe (TLS, WebSocket, JSON), static and stripped | 6.9 MB linux/amd64, 6.4 MB linux/arm64, 6.5 MB darwin/arm64 |

## 3. Verdict per dependency

### 3.1 How hard each protocol is to own

| Protocol | Where it is today | What owning it takes | Difficulty |
|---|---|---|---|
| LG SSAP (JSON over WebSocket, wss 3001, self-signed) plus the pointer socket | Beam's own code in `lgtv`; only the WebSocket client is a library | a WebSocket client with TLS that skips verification; Beam already writes every message | easy: already owned |
| Samsung Tizen remote (wss 8002 JSON, REST on 8001) | samsungtvws | open `wss://TV:8002/api/v2/channels/samsung.remote.control?name=…&token=…`, save the token the TV issues, send `ms.remote.control` key events and `ed.apps.launch`; REST `GET /api/v2/` for device info and `POST /api/v2/applications/<id>` to run an app. Beam supports 2016+ TVs, so the encrypted pre-2016 API isn't needed | easy to moderate |
| Android TV Remote v2 (TLS with a client certificate, protobuf, pairing) | androidtvremote2 | make a self-signed RSA client certificate; on port 6467, the "polo" pairing messages, where the secret is a SHA-256 over both certificates' modulus and exponent and the code's last 4 hex digits, checked against its first byte; on port 6466, length-delimited `RemoteMessage` protobufs: configure, set active, answer pings, key inject, app link launch, IME batch edits for text, volume and power state. Two .proto files, both in androidtvremote2 | hard: the most code, and pairing must be right on real TVs; the emulator (#74) can check it |
| Google Cast v2 (TLS 8009, protobuf framing) | pychromecast (#75) | one protobuf message (`CastMessage`: seven fields, one of them binary and unused here) behind a 4-byte length; JSON payloads on the connection, heartbeat, receiver and media namespaces; answer PING with PONG; launch the Default Media Receiver (CC1AD845) and LOAD, PLAY, PAUSE, SEEK, STOP, GET_STATUS, SET_VOLUME. YouTube can reuse `ytlounge.py`'s lounge code instead of casttube | moderate |
| UPnP/DLNA SOAP (SSDP, AVTransport, RenderingControl) | Beam's own code (`dlna`, `discover.py`) | already owned | easy: already owned |
| Sonos (UPnP SOAP on port 1400) | soco-cli | the same SOAP `dlna` speaks: RenderingControl `GetVolume`, `SetVolume`, `GetMute`, `SetMute`, and AVTransport `GetTransportInfo` for playback. Groups need care: soco-cli's `volume` acts on the one speaker (it has separate group commands), so the SOAP calls go to that speaker **(to check against a grouped Sonos)** | easy |
| HEOS (CLI protocol: JSON lines over TCP 1255) | Beam's own code in #72 | already owned | easy: already owned |
| Yamaha MusicCast (HTTP JSON) | Beam's own code in #72 | already owned | easy: already owned |
| HDMI-CEC | `cec-client` (libcec) | talking to `/dev/cec*` directly works only for kernel CEC drivers; Pulse-Eight USB adapters need libcec's userspace driver | keep cec-client |
| mDNS | Beam's own stdlib code (`discover.py`, and #75's `_googlecast._tcp` query); `avahi-resolve` for `LGwebOSTV.local` | already owned | easy |

### 3.2 Verdicts

| Dependency | Verdict | Why |
|---|---|---|
| uv | keep now; leaves the control path kind by kind from phase 2 | It's what makes "no pip install" work, but it puts PyPI on the first-run path and has no lock. Until the Go core: add `exclude-newer` or upper bounds to each header, so a new major can't break users overnight. When `mpris.py` is the last uv script, decide between keeping uv for it or vendoring dbus-fast **(not costed)**. |
| Python | keep | cast, web, mcp, doctor, library and mpris stay Python. The control path stops needing it. |
| websockets | keep, add `<18` | small, healthy, no dependencies. The Go core replaces it with LG. |
| Pillow | **replace now** | `ffmpeg -i shot.jpg -f rawvideo -pix_fmt gray -` gives the 960×540 grey bytes that `lggrid.py` reads with `getpixel`; ffmpeg is already required. Saves 19.6 MB, and the Pillow import (about 15 ms) on every grid-typing run. Tried in phase 0 and turned down: Pillow stays, imported lazily ([4.4.1](#441-phase-0-what-was-done)). |
| samsungtvws | **trim now, replace in phase 3** | Now: pass `key_press_delay` only between keys, not after the last, or send keys through one connection and close (saves about 200 ms per key command). Later: the Go core speaks the protocol (roughly 300 lines, estimated). |
| androidtvremote2 | keep until phase 5 | Hardest protocol, healthy library, Home Assistant depends on it. Owning it is worth it only as part of the Go core, which removes `cryptography` (14.9 MB) because Go's standard library makes certificates. |
| dbus-fast | keep | small and healthy, and mpris stays Python. |
| soco-cli | **replace now** | 27 MB and 26 packages for 4 SOAP calls that `dlna` already makes for TVs. A stdlib `sonos` path in Python (or in `speaker.py` from #72, next to HEOS and MusicCast) saves about 110 ms per call and three processes per `beam status`. Keep `beam sonos <args>` as a passthrough when soco-cli happens to be installed, since its other commands are user-visible. |
| pychromecast (#75) | keep for #75, replace in phase 6 | The PR is written and tested against it. In Go, Cast v2 is a moderate protocol with one protobuf message. |
| casttube (via pychromecast) | replace with `ytlounge.py` when Cast moves | last release 2020. |
| ffmpeg | keep; **Nix: use `ffmpeg-headless`** | cast needs it. The headless build has every encoder cast asks for and saves 504 MiB of closure. Homebrew's ffmpeg has 11 dependencies **(its closure size wasn't measured; no Mac here)**. |
| yt-dlp | keep | the reason links work; very active. |
| jq | keep while `beam` is bash | goes when `beam` moves to Go in phase 8. |
| cec-client, sunshine, hyprctl, pactl, adb, avahi-resolve, ssh, mpv, qrencode | keep, optional | each is the only way to do its job, and none is needed unless that feature is used. |
| PKGBUILD's `android-tools` optdepend | fix in phase 0, unless #78 merges first | it describes what #78 adds; until then it promises something `main` doesn't do. |

## 4. The compiled-core question

### 4.1 What is being compared

The control path: `lgtv`, `samsungtv`, `androidtv`, `cectv`, `dlna`, the Sonos, HEOS and MusicCast speakers, Cast control from #75, then `beam`'s dispatcher, `tvcommon.py`'s config and `discover.py`. Not the caster, the web remote, the MCP server, doctor or the media library.

| | Go | Rust | Swift | Python, trimmed |
|---|---|---|---|---|
| Start, measured | **2.3 ms** (`--help`), **4.8 ms** for a full SSAP `getVolume` | not measured; a static binary starts in the same few ms as Go **(unverified here)** | not measured on Linux **(unverified)** | **33 ms** for the same SSAP exchange, stdlib only, no uv |
| One static binary | yes, `CGO_ENABLED=0`; built and run here | yes, with musl on Linux; macOS links libSystem dynamically, as every Mac binary does | Linux: the static Linux SDK (musl) exists **(not tried)**; macOS: yes | no: needs Python ≥ 3.11 and, for Android TV, `cryptography` or an `openssl` call to make the certificate |
| Cross-compiling | trivial: linux/amd64, linux/arm64 and darwin/arm64 all built from this Linux machine in seconds | Linux targets easy; macOS from Linux needs the macOS SDK (cargo-zigbuild or osxcross), so in practice CI builds Mac binaries on macOS runners | Linux from a Mac with the SDK; Linux from Linux needs the Swift toolchain | nothing to compile |
| WebSocket | `github.com/coder/websocket` (1 module, no deps; 5.6k stars, active) | `tokio-tungstenite` (active) | swift-nio's WebSocket or URLSession's `URLSessionWebSocketTask` (Mac only) | websockets, or a 37-line client as in the probe |
| TLS with client certs, and making them | standard library (`crypto/tls`, `crypto/x509`) | `rustls` plus `rcgen` | Network.framework on Mac; swift-nio-ssl (BoringSSL) on Linux | `ssl` can use a cert but can't make one |
| protobuf | `google.golang.org/protobuf`, or `protowire` by hand for the few messages | `prost` | `swift-protobuf` | by hand, or the protobuf package (1.5 MB) |
| mDNS and SSDP | own code over `net` (Beam's Python already parses DNS); `hashicorp/mdns` exists | `mdns-sd` | Bonjour on Mac; nothing built in on Linux (Avahi via its C API) | own code, as now |
| AUR | `makedepends=(go)`, `go build`; or a `-bin` package from release assets | `makedepends=(cargo)`; slower builds | needs the Swift toolchain from the AUR (large) | as now |
| Homebrew | `depends_on "go" => :build` (common in homebrew-core) | `depends_on "rust" => :build` (common) | builds with Xcode's Swift; easy on Mac only | as now |
| Nix | `buildGoModule` with a `vendorHash` | `rustPlatform.buildRustPackage` with a `cargoHash` | `swiftPackages` in nixpkgs, Linux support thinner **(unverified)** | as now |
| Contributors | large pool, fast to read; Home Assistant-style TV hackers know Go or Python | large pool, steeper learning curve | small outside Apple platforms | largest pool, and the current code |
| Fit with the Mac app | the app runs the binary as it runs `beam` today | same | could share code with the app directly, but the app is fine calling a command, and sharing would put Swift on Linux | as now |

### 4.2 Recommendation: Go

Go is the right language for this core:

- It removes the costs measured here. Starts take a few ms, and there's no uv, no PyPI and no first-run download, so it works offline from the first command. It ships as one 7 MB static file per platform, with no Python packages behind it.
- Its standard library covers what the hard protocols need. Making and using TLS client certificates is the whole difficulty of Android TV Remote v2, and Go does it without `cryptography`. JSON, HTTP and UDP multicast are built in too.
- It cross-compiles from one machine to every target Beam supports, and all three package channels build Go projects routinely.
- Its pool of contributors and its readability suit a public repo where most changes are "my TV model does X differently".

Rust would work just as well at runtime, but costs more to build and cross-compile for no gain here. Swift is tempting because of the Mac app, but it's second-class on Linux, which is Beam's main platform. Trimmed Python is the cheapest option and gets about a 4x win (33 ms against 126 ms), but it keeps the uv and PyPI first run and the `cryptography` wheel, and it still pays tens of ms per start.

Staying on Python is a fair choice if the user decides startup isn't worth 12 to 17 weeks. In that case do phase 0, then replace websockets and samsungtvws with stdlib clients, and stop.

### 4.3 Shape of the Go core

- **One binary, many names.** `beam-core` is installed once, and `lgtv`, `samsungtv`, `androidtv`, `cectv` and `dlna` are symlinks to it that dispatch on `argv[0]`, as BusyBox does. The commands, the completions, the plugin's and the Mac app's calls, and the systemd units don't change.
- **Same config, same keys.** It reads `~/.config/beam/config` with a parser that matches `tvcommon.parse_settings` (a golden test runs both over the same files, including `examples/config`), and uses the same files in the keys directory, mode 0600, so a user can switch back and forth without pairing again.
- **Same output.** Every `--json` and every line `beam status`, the plugin, the Mac app and the MCP server read is pinned by golden files taken from today's Python tools against the simulators. The Go tool must produce the same bytes.
- **The Python tools still find it.** `cast` runs `beam tv host` and `beam tv on`. It keeps doing that and doesn't care which language answers.

### 4.4 Migration order

Each phase ends with the Python tool deleted, the packaging updated in all three channels, and CI green on the simulator or emulator for that kind. Each phase is one PR, or a small stack.

| Phase | What | Checked against | Why this order |
|---|---|---|---|
| 0 | The trims in section 3.2: `ffmpeg-headless` in Nix, Pillow imported only for screenshots, soco-cli out (with the passthrough kept), pinned uv headers, the Samsung key delay, the stale `android-tools` optdepend | existing tests plus the simulators | no new language; immediate wins |
| 1 | Go skeleton: the multi-call binary, the config parser and keys with golden tests, release builds for linux/amd64, linux/arm64, darwin/arm64 and darwin/amd64, and the AUR, Homebrew and Nix changes. Port `dlna` first (Beam's own protocol, small: 345 lines) | `tests/emulator/test_dlna_renderer.py` (#76, gmrender-resurrect) | proves packaging on a small tool |
| 2 | **LG** (`lgtv` 1242 lines, `lggrid.py` 351, `ytlounge.py` 280): SSAP, the pointer socket, grid typing (decoding the JPEG with Go's `image/jpeg`), the YouTube lounge, Developer Mode through `ssh` | `tests/emulator/test_lg_sim.py` (#76) | the main TV, already Beam's own protocol, and the best simulator |
| **go / no-go** | measure the real-use gain on the bar and the Mac app; decide whether to continue | | |
| 3 | **Samsung** (`samsungtv` 411 lines) | `tests/emulator/test_samsung_sim.py` (#76) | small, and drops samsungtvws's 10 packages |
| 4 | **Speakers**: Sonos, HEOS and MusicCast (`speaker.py` from #72, 402 lines) | a SOAP and TCP stub in the style of the simulators (to write) | all owned or easy protocols |
| 5 | **Android TV** (`androidtv` 533 lines, plus 781 and `atvadb.py` 502 from #78): Remote v2 pairing and the remote channel, with `adb` still called as a program | `tests/emulator/test_androidtv_emulator.py` (#74, the real Google TV image) | hardest protocol; the emulator exists for it |
| 6 | **Google Cast** (`chromecast.py` 365 lines from #75): Cast v2, the media channel, and YouTube through the lounge code | a Cast simulator (to write; none exists) **and** a real device before release | needs a new simulator |
| 7 | **CEC** (`cectv` 646 lines), still driving `cec-client` | `tests/emulator/test_cec_vivid.py` (#76) | the protocol stays in libcec; just the wrapper moves |
| 8 | **`beam` itself** (bash, 755 lines) and the parts of `tvcommon.py` (934), `discover.py` (291) and `sleep.py` (330) it needs: dispatch, `status --json`, `setup`, `discover`, `tvs`, `use`, `link`, `forget`, the sleep timer | `tests/test_beam.py` and the simulators | removes jq and the second Python start from every command; last, because everything above must be in Go first |

After phase 8, uv is only needed by `mpris.py` (dbus-fast). Python is still needed for `cast`, `web.py`, `mcp.py`, `doctor.py`, `library.py` (#71) and `tvapps.py` (#69). Those either keep calling `beam`, or import `tvcommon.py` for the config, which can stay until they move (if they ever do).

### 4.4.1 Phase 0: what was done

Phase 0 is done ([#88](https://github.com/eyadsibai/beam-tv/issues/88)), with two additions the user asked for: the uv scripts' versions are locked, and the dev tools are pinned in one place. Measured on the same machine as section 2, against the simulators on 127.0.0.1 where there is one.

| Trim | What changed | Result |
|---|---|---|
| `ffmpeg-headless` in Nix | `flake.nix` takes `ffmpeg-headless` (the build yt-dlp already pulls in) | closure **1296 MiB → 793 MiB** (`nix path-info -S` of `nix build`) |
| Pillow kept, loaded lazily | `lgtv` still declares Pillow (`pillow>=10,<14`, locked at 13.0.0), but `lggrid.py` imports it only when a screenshot is read (`shot`, `peek`, `gridtype`), never at import, so `vol`, `power`, `key`, `app` and the rest don't load it (a test checks `sys.modules` in a fresh interpreter). Screenshots come back as a small `Screenshot` class (the TV's JPEG, and its pixels as RGB). Without Pillow (the script run outside uv) ffmpeg decodes them once each, with scaler flags that match Pillow's colours to within 2 of 255; with neither, `shot`, `peek` and `gridtype` say so up front. `lgtv shot` writes the TV's JPEG as it came for a `.jpg` and a PNG otherwise, and refuses other extensions; `lgtv peek` hands mpv the TV's JPEG unchanged. Decoding every screenshot with ffmpeg instead (with one ffmpeg kept running for grid typing and `peek`) was tried first and turned down: it saved the download but made each screenshot slower and was a lot more code | First run, cold cache (`uv sync --script`, median of 5): **1.7 s** with Pillow, 0.7 s without; uv cache **21 MB** (pillow.libs 15 MB, PIL 5.6 MB, websockets 0.9 MB) against 1.1 MB. An ordinary command is unaffected: `lgtv --help` through uv, warm, 107 to 109 ms against 113 to 114 ms for the build without Pillow, and loading `lgtv` doesn't import PIL. A command that reads a screenshot pays Pillow's import once (about 30 ms), then decodes a 960×540 JPEG in **3.3 ms**, 1280×720 in 4.3 ms and 1920×1080 in 12 ms; the ffmpeg fallback takes 66, 77 and 91 ms. Pillow was used by five functions, not three: `shot`, `peek` and `looks_black` too |
| soco-cli replaced | `.local/share/beam/sonos.py`: stdlib UPnP to the speaker on port 1400 (RenderingControl `GetVolume`, `SetVolume`, `SetRelativeVolume`, `GetMute`, `SetMute`; AVTransport `GetTransportInfo`), with soco-cli's commands and output. `beam vol`, `mute`, `status` and `beam sonos volume\|relative_volume\|mute\|playback` use it; `beam sonos <anything else>` still passes through to soco-cli when it's installed. `beam doctor` no longer asks for soco-cli | no 27 MB, 26-package install for a Sonos. `beam status` asks the speaker from one process (all three values in parallel), not three. `sonos.py … volume` against a stand-in on 127.0.0.1: about 55 ms (soco-cli's start alone was 110 ms). Groups: like soco-cli's, these act on the one speaker (still to check against a real grouped Sonos) |
| uv scripts pinned | each header has an upper bound (`websockets>=13,<18`, `pillow>=10,<14`, `samsungtvws>=3,<4`, `androidtvremote2>=0.2,<0.4`, `dbus-fast>=2.21,<6`), and each script has a lock beside it (`uv lock --script`), which every channel installs beside the script (uv reads `<script>.lock` next to the path it runs, not next to a symlink's target, so the AUR and Homebrew run the uv scripts through a small `exec` script instead of a link) | users get the versions CI tested; CI runs `uv lock --script FILE --check`, and `tests/test_locks.py` checks the locks against the headers offline |
| samsungtvws's sleep | `samsungtv` passes `key_press_delay` 0.2 s between keys and 0 after the last | `samsungtv key HOME` against the Samsung simulator: **395 ms → 186 ms**; `key UP DOWN LEFT` 1028 → 822 ms. Every key still reached the simulator |
| `android-tools` optdepend | dropped from the PKGBUILD (nothing on `main` calls `adb`; #78 adds it back with the feature) | |

Also in this phase: the required programs are the same in the PKGBUILD, the Homebrew formula and the flake (python, uv, jq, bash, ffmpeg, yt-dlp, and `iproute2` on Linux), the optional ones are listed with what each is for in [docs/install.md](install.md#what-each-program-is-for), and the dev tools (CI's uv, ruff, ShellCheck) are pinned in `requirements-dev.txt`.

### 4.4.2 Phases 1 and 2: where they stand

Phase 1 is done ([#90](https://github.com/eyadsibai/beam-tv/pull/90)): `beam-core`, the config parser and `dlna`. Phase 2 ([#97](https://github.com/eyadsibai/beam-tv/issues/97)) runs in three steps:

1. Contract tests for `lgtv` against the LG simulator, run against either version ([#113](https://github.com/eyadsibai/beam-tv/pull/113)). Done.
2. `lgtv` in Go (`core/internal/lgtv`), standard library only: SSAP and the pointer socket over a WebSocket client of its own, the staggered connect, `close` going back to what was on (#96), grid typing with `image/jpeg` and `image/png`, the YouTube lounge, and Developer Mode through `ssh`. `.local/bin/lgtv` runs it when `beam-core` is built, and the Python one (now `.local/share/beam/lgtv.py`) otherwise. Both pass the same contract suite. `lgtv --help` starts in about **3 ms** against **93 ms** for the Python one through uv. Done.
3. Removing the Python `lgtv`, `lggrid.py`, `ytlounge.py` and websockets and Pillow with them, once the Go one has been used for a while. To do; until then, the Python one also moves a settings layout from before Beam over.

### 4.5 Effort

These are estimates for one developer who knows Go and has the simulators. They assume the golden-output harness is built in phase 1.

| Phase | Estimate |
|---|---|
| 0 trims | 3 to 5 days |
| 1 skeleton, config parity, packaging, `dlna` | 1.5 to 2 weeks |
| 2 LG | 2 to 3 weeks |
| 3 Samsung | 1 week |
| 4 speakers | 1 week |
| 5 Android TV | 2 to 3 weeks |
| 6 Google Cast (with a simulator) | 1.5 to 2 weeks |
| 7 CEC | 1 week |
| 8 `beam`, status, setup, discover, sleep | 2 to 3 weeks |
| **Total** | **about 12 to 17 weeks**, of which phase 0 to the go/no-go point is about 4 to 6 |

### 4.6 What stays in shell, Python, QML and Swift

- **Python:** `cast` (the queue, resume, the HTTP server the TV pulls from, and the ffmpeg and yt-dlp glue: probing, transcoding with VA-API, NVENC or VideoToolbox, subtitles, thumbnails), `beam web`, `beam mcp`, `beam doctor`, `beam library` (#71), `beam mpris` (dbus-fast) and `tvapps.py` (#69).
- **Bash:** `tv-screen` (Hyprland, Sunshine, PipeWire), and `install.sh`.
- **QML:** the Omarchy plugin, unchanged. It runs `beam`.
- **Swift:** the Mac app, unchanged. It runs `beam` and `cast`.

### 4.7 What is lost

- A second language in the repo, and a build step in every package channel.
- The Python tools are readable and patchable in place on a user's machine. A Go binary isn't.
- Owning Android TV Remote v2 and Cast v2 means owning their breakage. Home Assistant's users find a protocol change in androidtvremote2 and pychromecast within days. In Beam it would be its own users, so the emulators (#74, #76) and a Cast simulator become essential.

## 5. Not verified

- Rust and Swift start times, binary sizes and builds: not measured here; no toolchains on this machine.
- Homebrew closure sizes, and whether a cross-compiled `darwin/arm64` Go binary runs unsigned: no Mac here. The Go linker ad-hoc signs darwin/arm64 binaries, but this wasn't tried on a Mac.
- Android TV, Cast, CEC and Sonos command times against a device: no 127.0.0.1 simulator, and the real devices were off-limits. Only their starts were measured.
- casttube's maintenance: the GitHub API returned no commits in the last year; its last PyPI release is 2020-04-08.
- The effort estimates are judgement, not measurement.
