# omarchy-tv-remote

[![CI](https://github.com/eyadsibai/omarchy-tv-remote/actions/workflows/ci.yml/badge.svg)](https://github.com/eyadsibai/omarchy-tv-remote/actions/workflows/ci.yml) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Control your living-room **LG webOS** or **Samsung Tizen** TV, **Sonos** soundbar, **DLNA queue/transcoding caster**, and **wireless 4K@60 extended desktop** (Sunshine + Moonlight) from Linux — both from the terminal and from a full [Omarchy](https://omarchy.org) Quickshell bar remote (`eyad.media`).

## What's Inside

| Tool | What It Does |
|---|---|
| `lgtv` | LG webOS SSAP CLI: Wake-on-LAN, volume/inputs/apps, YouTube DIAL + Lounge playback & live position tracking, interactive terminal remote (keyboard + mouse pointer), **computer-vision letter-grid typing** (`gridtype`) for Plex, Prime Video, and Shahid (English + Arabic), and automatic LG Developer Mode 1000h renewal (`devmode`) |
| `samsungtv` | Matching CLI for Samsung Tizen TVs (2016+): subnet discovery, pairing, Wake-on-LAN, keys, apps, YouTube deep-linking, and interactive terminal remote |
| `cast` | Background DLNA caster daemon with persistent queue, automatic position resume, sidecar/embedded SRT subtitle extraction, `yt-dlp` URL streaming, and **VA-API / NVENC 4K 10-bit HEVC hardware transcoding** (with automatic `libx264` CPU fallback) |
| `dlna` | Standalone zero-dependency UPnP/DLNA AVTransport & RenderingControl client + HTTP Range server |
| `tv-screen` | Turns your TV into a wireless **4K@60 extended Hyprland monitor** via a headless Wayland output + Sunshine + Moonlight, with live PipeWire audio routing (`tv-screen audio tv\|local\|toggle`) and automatic local-speaker restore on disconnect |
| `media` | Unified entrypoint (`media status`, `media tv`, `media cast`, `media screen`, `media vol`, `media firewall`, and user-defined `~/.config/media/scenes/<name>`) |
| `eyad.media` | Quickshell bar widget + floating **Remote Window** (endless touchpad, hardware buttons, live typing, YouTube search, scenes) + **Caster Window** (local video library, URLs, queue, resume) |

## What You Need

Not everything needs Omarchy. Pick the parts that match your setup:

| You have | What works |
|---|---|
| Any Linux + an LG webOS or Samsung Tizen TV on your LAN | `lgtv` / `samsungtv`, `media`, scenes |
| …plus `ffmpeg` | `cast` / `dlna` (DLNA-capable TVs — most LG and Samsung sets) |
| …plus Hyprland, Sunshine, and Moonlight on the TV (LG Developer Mode) | `tv-screen` wireless monitor |
| …plus Omarchy | The `eyad.media` bar widget, Remote and Caster windows |

Packages:

- **Required:** `python3` ≥ 3.11, [`uv`](https://docs.astral.sh/uv/) (`lgtv`/`samsungtv` fetch `websockets`, `pillow`, `samsungtvws` on first run via PEP 723 script headers), `jq`
- **Casting:** `ffmpeg` (with `ffprobe`), `yt-dlp` for web links
- **Optional:** `soco-cli` (`sonos`, for `MEDIA_SONOS`), `avahi` (`avahi-resolve`, finds `LGwebOSTV.local` automatically), `sunshine` + `moonlight-tv` (for `tv-screen`), `ufw` (only if you run a firewall; see `media firewall`)

On Arch / Omarchy:

```sh
sudo pacman -S --needed python uv jq ffmpeg yt-dlp avahi
```

## Install

```sh
git clone https://github.com/eyadsibai/omarchy-tv-remote.git ~/dev/omarchy-tv-remote
~/dev/omarchy-tv-remote/install.sh
```

`install.sh` symlinks the repo's `.local/` and `.config/` files into your home directory, so `git pull` updates everything in place. Make sure `~/.local/bin` is on your `PATH`.

- It **never overwrites** a file that isn't already its own link: it skips it and tells you. `./install.sh --force` replaces such files, keeping the old one as `<file>.bak`.
- Re-running it removes links to files that were deleted from the repo.
- `./install.sh --uninstall` removes every link pointing into the repo. Your settings in `~/.config/media`, `~/.config/lgtv`, and `~/.config/samsungtv` are kept.

## First Run

```sh
# Pair your TV once (accept the prompt on the TV):
lgtv pair                      # or: samsungtv find && samsungtv pair <ip>

# Using a samsung? Tell media which backend to use:
mkdir -p ~/.config/media && cp ~/dev/omarchy-tv-remote/examples/config ~/.config/media/config
#   then set MEDIA_TV=samsung in that file

# If you run ufw, let the TV reach this machine for casting (TCP/UDP 8765):
media firewall

# Try it:
media status
media tv vol 20
cast play ~/Videos/some-movie.mkv
```

When `MEDIA_SONOS` is unset, `media vol` / `mute` / `unmute` control the TV's own speakers.

### Scenes

A scene is a file in `~/.config/media/scenes/` with one `media` command per line; run it with `media <name>`. See [`examples/scenes/movie`](examples/scenes/movie):

```sh
mkdir -p ~/.config/media/scenes && cp ~/dev/omarchy-tv-remote/examples/scenes/movie ~/.config/media/scenes/
media movie
```

### Keeping LG Developer Mode alive (for `tv-screen` / Moonlight)

Sideloaded apps on LG TVs stop working when the 1000-hour Developer Mode session expires. First save the TV's Developer Mode token, either with `lgtv devmode fetch` (reads it over SSH; set up webOS Dev Manager first, `lgtv devmode gui`) or `lgtv devmode set <token>`. When `lgtv devmode status` shows the session, install the weekly renewal timer:

```sh
mkdir -p ~/.config/systemd/user
cp ~/dev/omarchy-tv-remote/examples/systemd/lgtv-devmode-renew.* ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now lgtv-devmode-renew.timer
```

## Configuration

Settings go in `~/.config/media/config` (shell syntax, see [`examples/config`](examples/config)) or the environment. `media` exports everything in that file to the tools it runs, so `media cast …` uses your `DLNA_PORT` and `CAST_HWENC`; running `cast` or `tv-screen` directly only sees the environment. The caster runs in the background, so after changing its settings stop it with `cast quit` and it restarts with them on the next cast.

| Variable | Default | Meaning |
|---|---|---|
| `MEDIA_TV` | `lg` | `lg` or `samsung` |
| `MEDIA_SONOS` | unset | Sonos speaker IP; unset means TV speakers |
| `MEDIA_VIDEO_DIRS` | `~/Videos:~/Downloads:~/Movies` | Where the caster looks for videos |
| `LGTV_HOST` | auto | LG TV address (otherwise mDNS `LGwebOSTV.local`, then the last one connected) |
| `SAMSUNGTV_HOST` | last paired | Samsung TV address; no mDNS, so if the TV's IP changes run `samsungtv pair <new-ip>` (or reserve its IP in your router) |
| `CAST_HOST` | the paired TV | DLNA renderer to cast to |
| `CAST_HWENC` | `auto` | `auto`, `vaapi`, `nvenc`, or `off` (CPU `libx264`) |
| `DLNA_PORT` | `8765` | Port the caster serves video on |
| `TV_SCREEN_MODE` / `_SCALE` / `_POS` / `_AUDIO` | `3840x2160@60` / `2` / `auto-right` / `tv` | Wireless monitor settings |

## Security Notes

- Pairing keys and tokens are stored in `~/.config/lgtv/` and `~/.config/samsungtv/`, readable only by you (`0600`, folder `0700`). Anyone with the LG client key can control your TV.
- TVs use self-signed certificates on the LAN, so TLS certificate checks are off for TV connections.
- While casting, `cast` serves the current video on port 8765 at an unguessable URL, and answers only the TV it's casting to (and this machine).
- `lgtv devmode` talks to LG's developer servers to renew the session; nothing else leaves your LAN except YouTube and `yt-dlp` requests you ask for.

## Troubleshooting

| Problem | Try |
|---|---|
| `TV at … not reachable` | The TV is off or in deep standby: `lgtv on` (needs Wake-on-LAN enabled in the TV's network settings, and one successful connection so the MAC is known) |
| `can't find the TV (LGwebOSTV.local)` | Install/start `avahi-daemon`, or `export LGTV_HOST=<tv-ip>` once and run `lgtv pair` |
| Pairing prompt times out | Accept it on the TV within 2 minutes; `lgtv pair` asks again |
| The TV can't load a cast video | Your firewall blocks the TV: `media firewall` (ufw), or allow TCP/UDP 8765 from the TV's IP |
| Video stutters or won't play | `cast play --transcode <file>`; check `CAST_HWENC` and that `ffmpeg -encoders` lists `hevc_vaapi`/`hevc_nvenc` |
| `gridtype` presses the wrong keys | The app's letter-grid layout changed; open an issue with an `lgtv` screenshot (the layouts live in `.local/share/media/lggrid.py`) |
| Moonlight disappeared from the TV | Developer Mode expired: re-enable it in the LG Developer app, then set up the renewal timer above |
| A file was "skipped" by `install.sh` | It already exists (maybe managed by another dotfiles tool); remove it or use `--force` |

## Tests

```sh
python3 -B -m unittest discover -s tests -v
```

CI also runs `shellcheck`, `ruff`, a QML syntax check, and an install/uninstall round-trip.

## Contributing

Issues and pull requests are welcome, especially letter-grid layouts for more apps, other TV brands, and reports of which TV models work. Please run the tests and `uvx ruff check .local/bin/{cast,dlna,lgtv,samsungtv} .local/share/media tests` before opening a PR.

## License

[MIT](LICENSE)
