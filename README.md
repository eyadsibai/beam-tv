# omarchy-tv-remote

[![CI](https://github.com/eyadsibai/omarchy-tv-remote/actions/workflows/ci.yml/badge.svg)](https://github.com/eyadsibai/omarchy-tv-remote/actions/workflows/ci.yml) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Control your living-room **LG webOS** or **Samsung Tizen** TV, **Sonos** soundbar, **DLNA queue/transcoding caster**, and **wireless 4K@60 second screen or mirror** (Sunshine + Moonlight) from Linux — both from the terminal and from a full [Omarchy](https://omarchy.org) Quickshell bar remote (`eyad.media`).

## What's Inside

| Tool | What It Does |
|---|---|
| `lgtv` | LG webOS SSAP CLI: Wake-on-LAN, volume/inputs/apps, YouTube DIAL + Lounge playback & live position tracking, interactive terminal remote (keyboard + mouse pointer), **computer-vision letter-grid typing** (`gridtype`) for Plex, Prime Video, and Shahid (English + Arabic), and automatic LG Developer Mode 1000h renewal (`devmode`) |
| `samsungtv` | Matching CLI for Samsung Tizen TVs (2016+): subnet discovery, pairing, Wake-on-LAN, keys, apps, YouTube deep-linking, and interactive terminal remote |
| `cast` | Background DLNA caster daemon with persistent queue, automatic position resume, sidecar/embedded SRT subtitle extraction, `yt-dlp` URL streaming, and **VA-API / NVENC 4K 10-bit HEVC hardware transcoding** (with automatic `libx264` CPU fallback) |
| `dlna` | Standalone zero-dependency UPnP/DLNA AVTransport & RenderingControl client + HTTP Range server |
| `tv-screen` | Puts your desktop on the TV wirelessly with Sunshine + Moonlight: **extend** (the TV becomes a 4K@60 extra Hyprland monitor with its own workspaces) or **mirror** (the TV shows your screen). Opens Moonlight on the TV straight into the stream, switches between the two live, routes audio (`tv-screen audio tv\|local`), and puts the TV back on what it was showing when you stop |
| `media` | Unified entrypoint (`media status`, `media tv`, `media cast`, `media screen`, `media vol`, `media firewall`, and user-defined `~/.config/media/scenes/<name>`) |
| `eyad.media` | Quickshell bar widget + floating **Remote Window** (endless touchpad, hardware buttons, live typing, YouTube search, scenes) + **Caster Window** (local video library, URLs, queue, resume) |

## Will It Work With My TV?

`media setup` finds every TV on your network and tells you which of these it gets:

| Feature | LG webOS (2014+) | Samsung Tizen (2016+) | Other DLNA TVs (Sony, Philips, Hisense, …) | Needs |
|---|---|---|---|---|
| Found automatically by `media setup` | ✅ | ✅ | ✅ | TV on, same network (not a guest network) |
| Power, inputs, apps, keys, terminal remote | ✅ | ✅ | — | Pair once (accept the prompt on the TV) |
| Volume and mute | ✅ | ✅ | Most, while casting | — |
| Turn on from the laptop | ✅ | ✅ | — | TV setting "Turn on via Wi-Fi / Wake-on-LAN" |
| YouTube playback, live position and seeking | ✅ | Playback only | — | — |
| Cast files and web links (`cast`) | ✅ | ✅ most models | ✅ most models | `ffmpeg`; `yt-dlp` for links |
| Type on Plex / Prime Video / Shahid's own keyboards (`gridtype`) | ✅ | — | — | Layouts tuned to current app versions |
| The TV as a wireless screen (`tv-screen`) | ✅ | — | — | Sunshine on the laptop, Moonlight on the TV (LG Developer Mode, [setup below](#the-tv-as-a-wireless-screen)) |

Tested on an LG webOS TV with an Intel Arc laptop on Omarchy. Tried another model? Please [report it](https://github.com/eyadsibai/omarchy-tv-remote/issues/new?template=tv_report.yml), working or not.

## What You Need

Not everything needs Omarchy. Pick the parts that match your setup:

| You have | What works |
|---|---|
| Any Linux + an LG webOS or Samsung Tizen TV on your LAN | `lgtv` / `samsungtv`, `media`, scenes |
| …plus `ffmpeg` | `cast` / `dlna` (DLNA-capable TVs — most LG and Samsung sets) |
| …plus Sunshine, and Moonlight on an LG TV (needs LG Developer Mode) | `tv-screen mirror`; with Hyprland also `tv-screen extend` ([setup](#the-tv-as-a-wireless-screen)) |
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

Turn the TV on, then:

```sh
media setup
```

It searches your network (about 3 seconds), lists the TVs and Sonos speakers it finds, and sets up the one you pick:

```
searching the network for TVs and speakers...

  1) LG webOS TV OLED83C1PVA — 192.168.1.20  (LG webOS: full control)
  2) Bravia KD-55X85 — 192.168.1.31  (casting only)

Which TV? [1-2] 1
connecting (if the TV asks whether to allow this machine, accept it)...
use the Sonos Arc Ultra at 192.168.1.40 for volume? [Y/n]
your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo) [Y/n]
done. Try: media status
```

Accept the prompt on the TV the first time. Setup saves your choice in `~/.config/media/config`, works with a host firewall on, and is safe to run again (after you get a new TV, say). Nothing found? See [Troubleshooting](#troubleshooting); you can also name the TV: `media setup 192.168.1.20`. `media discover` just lists what's on the network.

Then try:

```sh
media status
media tv vol 20
media cast ~/Videos/some-movie.mkv
```

When `MEDIA_SONOS` is unset, `media vol` / `mute` / `unmute` control the TV's own speakers.

### Scenes

A scene is a file in `~/.config/media/scenes/` with one `media` command per line; run it with `media <name>`. See [`examples/scenes/movie`](examples/scenes/movie):

```sh
mkdir -p ~/.config/media/scenes && cp ~/dev/omarchy-tv-remote/examples/scenes/movie ~/.config/media/scenes/
media movie
```

## The TV as a Wireless Screen

`tv-screen` streams your desktop to the TV over Wi-Fi with [Sunshine](https://github.com/LizardByte/Sunshine) on the laptop and [Moonlight](https://github.com/mariotaku/moonlight-tv) on the TV. There are two layouts:

| | `tv-screen extend` (default) | `tv-screen mirror` |
|---|---|---|
| What the TV shows | A **separate, extra monitor** beside yours (4K, scale 2), with its own workspaces | **The same thing as your screen** |
| Good for | Movies or a browser on the TV while you keep working | Showing people what's on your laptop |
| Windows | Move a window or workspace to the `TV` monitor to put it on the TV | Everything on your screen appears on the TV |
| Needs | Hyprland | Any Wayland desktop Sunshine can capture |

`tv-screen status` (and the bar) always says which one is on: `extra screen TV, streaming` or `mirroring eDP-1, streaming`. Switch at any time with `tv-screen mirror` / `tv-screen extend`, or the bar's screen row (`x` key); `tv-screen off` stops streaming and puts the TV back on what it was showing.

### One-time setup (LG)

1. **Sunshine on the laptop.** On Omarchy: `sudo pacman -S sunshine`. Elsewhere, see [Sunshine's install guide](https://docs.lizardbyte.dev/projects/sunshine/).
2. **Developer Mode on the TV.** Install *Developer Mode* from the LG Content Store, sign in with a free [LG developer account](https://webostv.developer.lge.com/), turn it on, and let the TV restart.
3. **Moonlight on the TV.** Install it from the [Homebrew Channel](https://repo.webosbrew.org/apps/com.limelight.webos/), or with webOS Dev Manager (`lgtv devmode gui` opens it).
4. **Pair once.** Run `tv-screen on`. Moonlight shows a PIN on the TV; open <https://localhost:47990> on the laptop, accept its self-signed certificate, and enter the PIN under *PIN*. From then on, `tv-screen on` opens Moonlight straight into the stream, with nothing to click on the TV.
5. **Keep Developer Mode alive** with the timer below; otherwise Moonlight disappears after 1000 hours.

### Keeping LG Developer Mode alive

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
| `MEDIA_TV` | `lg` | `lg`, `samsung`, or `dlna` (any other TV, casting only); `media setup` sets it |
| `MEDIA_SONOS` | unset | Sonos speaker IP; unset means TV speakers |
| `MEDIA_VIDEO_DIRS` | `~/Videos:~/Downloads:~/Movies` | Where the caster looks for videos |
| `LGTV_HOST` | auto | LG TV address (otherwise mDNS `LGwebOSTV.local`, then the last one connected) |
| `SAMSUNGTV_HOST` | last paired | Samsung TV address; no mDNS, so if the TV's IP changes run `samsungtv pair <new-ip>` (or reserve its IP in your router) |
| `CAST_HOST` | the paired TV | DLNA renderer to cast to (the TV itself when `MEDIA_TV=dlna`) |
| `CAST_HWENC` | `auto` | `auto`, `vaapi`, `nvenc`, or `off` (CPU `libx264`) |
| `DLNA_PORT` | `8765` | Port the caster serves video on |
| `TV_SCREEN_LAYOUT` | `extend` | What `tv-screen on` does: `extend` or `mirror` |
| `TV_SCREEN_MODE` / `_SCALE` / `_POS` / `_AUDIO` | `3840x2160@60` / `2` / `auto-right` / `tv` | The extra screen's mode, scale and position, and where its audio plays |
| `CAST_DEBUG` | unset | `1` logs what the TV requests to `~/.local/state/cast/daemon.log` (restart with `cast quit`) |

## Security Notes

- Pairing keys and tokens are stored in `~/.config/lgtv/` and `~/.config/samsungtv/`, readable only by you (`0600`, folder `0700`). Anyone with the LG client key can control your TV.
- TVs use self-signed certificates on the LAN, so TLS certificate checks are off for TV connections.
- While casting, `cast` serves the current video on port 8765 at an unguessable URL, and answers only the TV it's casting to (and this machine).
- `lgtv devmode` talks to LG's developer servers to renew the session; nothing else leaves your LAN except YouTube and `yt-dlp` requests you ask for.

## Troubleshooting

| Problem | Try |
|---|---|
| `media setup` finds no TV | The TV must be on (not in standby) and on the same network as this machine: not a guest network, and some mesh/"client isolation" settings hide devices from each other. Try `media setup <tv ip>` (the IP is in the TV's network settings) |
| `media setup` finds the TV but pairing fails | Accept the prompt on the TV within 2 minutes; on LG, "LG Connect Apps" / "Mobile TV On" must be allowed in the TV's network settings |
| `TV at … not reachable` | The TV is off or in deep standby: `lgtv on` (needs Wake-on-LAN enabled in the TV's network settings, and one successful connection so the MAC is known) |
| `can't find the TV (LGwebOSTV.local)` | Install/start `avahi-daemon`, or `export LGTV_HOST=<tv-ip>` once and run `lgtv pair` |
| Pairing prompt times out | Accept it on the TV within 2 minutes; `lgtv pair` asks again |
| The TV can't load a cast video | Your firewall blocks the TV: `media firewall` (ufw), or allow TCP/UDP 8765 from the TV's IP |
| Video stutters or won't play | `cast play --transcode <file>`; check `CAST_HWENC` and that `ffmpeg -encoders` lists `hevc_vaapi`/`hevc_nvenc` |
| `gridtype` presses the wrong keys | The app's letter-grid layout changed; open an issue with an `lgtv` screenshot (the layouts live in `.local/share/media/lggrid.py`) |
| Moonlight disappeared from the TV | Developer Mode expired: re-enable it in the LG Developer app, then set up the renewal timer above |
| Moonlight shows "Offline" | Sunshine isn't running or is blocked: run `tv-screen on` again (it restarts the stream), check `journalctl --user -u tv-sunshine`, and allow Sunshine's ports (TCP 47984, 47989, 48010; UDP 47998–48000) if you run a firewall |
| Moonlight opens on its app list instead of the desktop | It isn't paired yet (step 4 above), or your Moonlight version is too old to accept launch parameters; update it |
| The TV is empty in `extend` | That's an extra screen: move a window or workspace onto the `TV` monitor, or use `tv-screen mirror` |
| The TV screen looks blurry or runs at 1080p | `tv-screen status` and `hyprctl monitors` show the `TV` mode; a saved monitor profile (hyprmoncfg) for `TV` wins over `TV_SCREEN_MODE`. In Moonlight's settings on the TV, set the resolution to 4K and raise the bitrate |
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
