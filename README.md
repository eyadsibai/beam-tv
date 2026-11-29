# omarchy-livingroom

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

## Quick Start

```sh
git clone https://github.com/eyadsibai/omarchy-livingroom.git ~/dev/omarchy-livingroom
~/dev/omarchy-livingroom/install.sh

# Pair your TV once (accept the prompt on the TV):
lgtv pair                      # or: samsungtv find && samsungtv pair <ip>

# Open the firewall port (TCP/UDP 8765) from your TV IP for DLNA casting:
media firewall

# Optional: configure Sonos IP or custom video folders in ~/.config/media/config
cp ~/dev/omarchy-livingroom/examples/config ~/.config/media/config
```

Note: when `MEDIA_SONOS` is left unset, `media vol` / `mute` / `unmute` automatically control the TV's own speakers!

## Requirements

- `python3` (>= 3.11) and `uv` (`lgtv` and `samsungtv` fetch `websockets`, `pillow`, and `samsungtvws` automatically via PEP 723 `uv run --script` headers)
- `jq`, `ffmpeg` (`ffprobe`), `yt-dlp` (for casting web links)
- Optional:
  - `soco-cli` (`sonos`, when `MEDIA_SONOS=<ip>` is configured)
  - `sunshine` + Hyprland + `moonlight-tv` on webOS (for `media screen` wireless 4K monitor)
  - `avahi` (`avahi-resolve`, for automatic `LGwebOSTV.local` discovery when `LGTV_HOST` isn't set)
  - Omarchy Quickshell bar (for the `eyad.media` bar panel, remote, and caster windows)

## Tests

```sh
python3 -B -m unittest discover -s tests -v
```
