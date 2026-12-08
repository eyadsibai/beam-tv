<p align="center">
  <img src="assets/logo.svg" width="128" alt="Beam logo: a laptop beaming light onto a TV">
</p>

<h1 align="center">Beam</h1>

<p align="center">
  <b>Your computer is the remote.</b><br>
  Control the TV, cast videos to it, and use it as a wireless 4K screen, from the terminal, your Linux desktop's bar, or the Mac's menu bar.<br>
  <a href="https://eyadsibai.github.io/beam-tv/">eyadsibai.github.io/beam-tv</a>
</p>

<p align="center">
  <a href="https://github.com/eyadsibai/beam-tv/actions/workflows/ci.yml"><img src="https://github.com/eyadsibai/beam-tv/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License: MIT"></a>
  <img src="https://img.shields.io/badge/TVs-LG%20%C2%B7%20Samsung%20%C2%B7%20Android%2FGoogle%20%C2%B7%20DLNA-8B5CF6" alt="TVs: LG, Samsung, Android/Google, DLNA">
  <img src="https://img.shields.io/badge/runs%20on-Linux%20%C2%B7%20macOS-0EA5E9" alt="Runs on Linux and macOS">
  <a href="https://aur.archlinux.org/packages/beam-tv-git"><img src="https://img.shields.io/aur/version/beam-tv-git?label=AUR" alt="AUR: beam-tv-git"></a>
</p>

```sh
beam setup                       # find your TVs and Sonos speakers, pair and name them
beam tv on                       # wake the TV
beam -t bedroom tv on            # or another one, by name
beam cast ~/Videos/movie.mkv     # play a file on it (subtitles, seeking, resume)
beam tv youtube dQw4w9WgXcQ      # or a YouTube video
beam vol 25                      # set the volume (on a Sonos too)
beam screen extend               # make it a wireless 4K monitor
```

Beam works on any Linux and on macOS. It covers **LG webOS**, **Samsung Tizen** and **Android TV / Google TV** sets (Sony, Philips, TCL, Hisense, Chromecast with Google TV, Nvidia Shield, ...), can cast to any other **DLNA** TV, and sets the volume on a **Sonos** soundbar. On [Omarchy](https://omarchy.org) it adds a bar widget, and on a Mac a menu-bar app, each with a full remote (a touchpad, typing, YouTube search) and a caster window.

<table align="center">
  <tr>
    <td align="center"><img src="assets/remote.gif" width="340" alt="The remote on Omarchy: arrow keys light the round D-pad, the touchpad turns on, and ? lists every key"></td>
    <td align="center"><img src="assets/mac-remote.png" width="380" alt="The same remote in the Mac app"></td>
  </tr>
  <tr>
    <td align="center"><sub>Linux: the Omarchy bar's remote</sub></td>
    <td align="center"><sub>macOS: the menu-bar app's remote</sub></td>
  </tr>
</table>

## What's Inside

| Tool | What It Does |
|---|---|
| `beam` | One command for all of it: `beam setup`, `status`, `tv`, `cast`, `vol`, `screen`, `firewall`, and scenes you write (`beam movie`). `beam mpris` puts the TV in your desktop's media keys and player widget |
| `lgtv` | LG webOS: Wake-on-LAN, volume, inputs and apps, YouTube with live position and seeking, an interactive terminal remote (keyboard and mouse pointer), TV screenshots and a live view of the screen (`shot`, `peek`), **typing on Plex, Prime Video and Shahid's own letter grids** by computer vision (`gridtype`, English and Arabic), and automatic renewal of LG Developer Mode's 1000-hour timer (`devmode`) |
| `samsungtv` | Samsung Tizen (2016+): discovery, pairing, Wake-on-LAN, keys, apps, YouTube, and a terminal remote |
| `androidtv` | Android TV and Google TV: pairing with the code on the TV, power, volume, keys, apps by name, links, YouTube, typing into search boxes, and a terminal remote. Uses the protocol Google's phone remote uses, so no developer mode or ADB |
| `cast` | A background DLNA caster: a queue that survives restarts, resume where you stopped, subtitles from `.srt` files or the video itself, web links through `yt-dlp`, and **hardware 4K 10-bit HEVC transcoding** (VA-API or NVENC, with a CPU fallback) |
| `dlna` | A small UPnP/DLNA client and HTTP Range server, with no dependencies |
| `tv-screen` | The TV as a wireless screen, with Sunshine and Moonlight: **extend** (a 4K@60 extra Hyprland monitor with its own workspaces) or **mirror** (the TV shows your screen). Opens Moonlight on the TV straight into the stream, switches layouts live, routes the audio, and puts the TV back on what it was showing when you stop |
| `eyad.beam` | The Omarchy bar widget, a floating **remote** (touchpad, buttons, live typing, YouTube search, scenes, a TV screenshot and live view) and a **caster** (your video library, links, the queue, resume), plus a **TV** submenu in the Omarchy menu. In English and Arabic |
| `Beam.app` | The macOS menu-bar app: power, volume, scenes and the TV picker in the menu bar, and the same **remote** and **caster** windows (`brew install --cask eyadsibai/tap/beam`) |

## Will It Work With My TV?

`beam setup` finds every TV on your network and tells you which of these it gets:

| Feature | LG webOS (2014+) | Samsung Tizen (2016+) | Android TV / Google TV | Other DLNA TVs | Needs |
|---|---|---|---|---|---|
| Found automatically by `beam setup` | ✅ | ✅ | ✅ | ✅ | TV on, same network (not a guest network) |
| Power, inputs, apps, keys, terminal remote | ✅ | ✅ | ✅ | — | Pair once (accept the prompt, or type the code, on the TV) |
| Volume and mute | ✅ | ✅ | ✅ | Most, while casting | — |
| Turn on from the laptop | ✅ | ✅ | ✅ most models | — | The TV's "Turn on via Wi-Fi / network standby" setting |
| Typing into the TV's search boxes | ✅ | — | ✅ | — | — |
| Remote window on the Omarchy bar | ✅ (touchpad too) | — | ✅ (keys and typing) | — | Omarchy |
| YouTube playback | ✅ with live position and seeking | ✅ | ✅ | — | — |
| Cast files and web links (`cast`) | ✅ | ✅ most models | Many models (Sony, Philips, TCL) | ✅ most models | `ffmpeg`; `yt-dlp` for links |
| Type on Plex / Prime Video / Shahid's own keyboards (`gridtype`) | ✅ | — | — | — | Layouts tuned to current app versions |
| See the TV's screen on the laptop (`lgtv shot`, `lgtv peek`) | ✅ | — | — | — | `mpv` for `peek`; protected video shows black |
| The TV as a wireless screen (`tv-screen`) | ✅ | — | — | — | Sunshine on the laptop, Moonlight on the TV ([setup below](#the-tv-as-a-wireless-screen)) |

Tested on an LG webOS TV with an Intel Arc laptop on Omarchy; the Android TV support is new. Tried another model? Please [report it](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml), working or not.

## What You Need

Only the bar widget needs Omarchy. Pick the parts that match your setup:

| You have | What works |
|---|---|
| Any Linux and an LG, Samsung or Android/Google TV on your network | `beam`, `lgtv` / `samsungtv` / `androidtv`, scenes |
| …plus `ffmpeg` | `cast` / `dlna` (most smart TVs) |
| …plus Sunshine, and Moonlight on an LG TV (needs LG Developer Mode) | `tv-screen mirror`; with Hyprland also `tv-screen extend` ([setup](#the-tv-as-a-wireless-screen)) |
| …plus any desktop with MPRIS (GNOME, KDE, Hyprland with playerctl) | Media keys and the desktop's player widget control the TV (`beam mpris`) |
| …plus Omarchy (4.6 or newer) | The `eyad.beam` bar widget, the remote and caster windows, the TV submenu |
| A Mac instead (macOS 13 or newer) | `beam`, `lgtv` / `samsungtv` / `androidtv`, scenes and `cast` (with VideoToolbox hardware encoding), and the [menu-bar app](#on-a-mac-the-menu-bar-app). Not `beam screen` or `beam mpris` |

Packages:

- **Required:** `python3` ≥ 3.11, [`uv`](https://docs.astral.sh/uv/) and `jq`. `lgtv`, `samsungtv` and `androidtv` fetch their few Python libraries on first run (PEP 723 script headers), so there is nothing to `pip install`
- **Casting:** `ffmpeg` (with `ffprobe`); `yt-dlp` for web links and YouTube search
- **Optional:** `soco-cli` (`sonos`, for `BEAM_SONOS`), `avahi` (finds `LGwebOSTV.local` by itself), `sunshine` and Moonlight (for `tv-screen`), `ufw` (only if you run a firewall; see `beam firewall`)

On Arch / Omarchy:

```sh
sudo pacman -S --needed python uv jq ffmpeg yt-dlp avahi
```

On macOS, [Homebrew](https://brew.sh) installs all of these for you (see [Install](#install)). Installing from source instead, `beam` needs a newer bash than the 3.2 macOS ships:

```sh
brew install bash python uv jq ffmpeg yt-dlp
```

The first time `cast` serves a video, macOS asks whether `python3` may accept incoming connections: allow it, or the TV can't fetch the file.

## Install

### On a Mac, with Homebrew

```sh
brew install eyadsibai/tap/beam-tv          # the commands
brew install --cask eyadsibai/tap/beam      # and the menu-bar app
beam setup
```

`brew upgrade` keeps both current.

### On Arch / Omarchy, from the AUR

```sh
yay -S beam-tv-git                          # or paru -S beam-tv-git
beam setup
omarchy plugin add https://github.com/eyadsibai/beam-tv-plugin --enable   # on Omarchy, the bar widget
```

[`beam-tv-git`](https://aur.archlinux.org/packages/beam-tv-git) builds the latest `main`. It installs the commands system-wide, a copy of the bar plugin and example settings under `/usr/share/beam-tv`, and the systemd user units; the install message lists the optional steps (the Omarchy menu entries, media keys, LG Developer Mode). Your AUR helper's upgrade (`yay -Syu --devel`) keeps it current.

### From source (Linux, or a Mac)

```sh
git clone https://github.com/eyadsibai/beam-tv.git ~/dev/beam-tv
~/dev/beam-tv/install.sh
```

`install.sh` links the commands into `~/.local/bin` and copies the bar plugin into `~/.config/omarchy/plugins/eyad.beam` (Omarchy won't validate or update a plugin made of links). Make sure `~/.local/bin` is on your `PATH`. On Omarchy it also adds a **TV** submenu to the Omarchy menu.

To update: `git pull && ./install.sh`. The commands update with the pull; running `install.sh` again refreshes the plugin.

- It **never overwrites** a file that isn't already its own: it skips it and tells you. `./install.sh --force` replaces such files, keeping the old one as `<file>.bak`.
- Running it again removes files that were deleted from the repo.
- `./install.sh --dev` links the plugin's files instead of copying them, so your edits show up on the bar as you save (for working on the plugin).
- `./install.sh --uninstall` removes what it installed, menu entries included. Your settings in `~/.config/beam` are kept.

### Tab completion

Every command completes its subcommands, remote keys, and your TV, speaker and scene names on Tab (`beam -t <Tab>`, `beam tv key <Tab>`), in bash, zsh and fish. `beam tv <Tab>` offers the commands of the TV it would talk to.

- **fish** finds the files by itself (Homebrew, the AUR package, or `install.sh`).
- **bash** needs the `bash-completion` package, which most Linux distributions have on. On a Mac, `brew install bash-completion@2` and add the line Homebrew prints to `~/.bash_profile`. Without it, load the file from `~/.bashrc`: `source ~/.local/share/bash-completion/completions/beam` (or `$(brew --prefix)/etc/bash_completion.d/beam` for a Homebrew install).
- **zsh** loads completions through `compinit`. Homebrew's and the AUR package's files are found once it runs. After `install.sh`, add their folder first; in `~/.zshrc`:

  ```sh
  fpath=(~/.local/share/zsh/site-functions $fpath)
  autoload -Uz compinit && compinit
  ```

  (If your `~/.zshrc` already runs `compinit`, as Oh My Zsh does, put the `fpath` line before it.)

Coming from `omarchy-tv-remote`? The first `beam` command copies your settings, pairing keys and scenes from `~/.config/media`, `~/.config/lgtv` and `~/.config/samsungtv` into `~/.config/beam` (your TV is named after its kind, e.g. `lg`, and your Sonos `sonos`). The `media` command is now `beam`, and the plugin is `eyad.beam` (`omarchy plugin enable eyad.beam`).

### On a Mac: the menu-bar app

**Beam for macOS** is a native menu-bar app over the same commands. The menu bar has the TV's power, volume, scenes and a TV picker; from it open the same **Remote** (round D-pad, touchpad, typing, YouTube search, the same keys) and **Cast** (your videos with thumbnails, now playing, the queue) windows.

<p align="center">
  <img src="assets/mac-panel.png" width="300" alt="Beam's menu-bar panel on a Mac: power, two TVs, volume, scenes, what's casting">
  &nbsp;
  <img src="assets/mac-cast.png" width="520" alt="Beam's Cast window on a Mac: a video library with thumbnails, now playing and the queue">
</p>

`brew install --cask eyadsibai/tap/beam` installs it (with the commands). From a source checkout, `macos/build-app.sh --install` builds `~/Applications/Beam.app` instead (needs Xcode's command-line tools); it isn't notarized, so the first time, right-click it and choose Open. `open beam://remote` and `open beam://cast` open its windows from scripts and Shortcuts.

### On the Omarchy bar

Put the widget on the bar once:

```sh
omarchy plugin enable eyad.beam
```

Until a TV is set up, its panel offers **Set up your TV**, which runs `beam setup` for you.

Already have the commands (from the AUR package, say) and only want the widget? `omarchy plugin add https://github.com/eyadsibai/beam-tv-plugin --enable` installs it from its own repo, and `omarchy plugin update eyad.beam` keeps it current.

## First Run

Turn the TV on, then:

```sh
beam setup
```

It searches your network (about 3 seconds), lists the TVs and Sonos speakers it finds, and sets up the one you pick:

```
searching the network for TVs and speakers...

  1) LG webOS TV OLED83C1PVA — 192.168.1.20  (LG webOS: full control)
  2) BRAVIA 4K VH2 — 192.168.1.31  (Android/Google TV: full control)

Which TV? [1-2] 1
connecting (if the TV asks whether to allow this machine, accept it)...
use the Sonos Arc Ultra at 192.168.1.40 for volume? [Y/n]
your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo) [Y/n]
done. Try: beam status
```

Accept the prompt on the TV the first time (an Android TV shows a code to type instead). Setup gives each TV a short name (you can pick your own, like `living_room`), saves every Sonos speaker under its room name, asks which speaker plays each TV's sound, and writes it all to `~/.config/beam/config`. It works with a host firewall on and is safe to run again, to add another TV, say. Nothing found? See [Troubleshooting](#troubleshooting); you can also give the TV's address: `beam setup 192.168.1.20`. `beam discover` just lists what's on the network.

Then try:

```sh
beam status
beam tv vol 20
beam cast ~/Videos/some-movie.mkv
```

### Several TVs and speakers

Set up as many TVs and Sonos speakers as you have; `beam setup` offers to do all the TVs it finds at once. Commands go to one TV, the current one, and its linked speaker:

```sh
beam tvs                         # what's set up; * marks the current TV
beam -t bedroom tv on            # one command to another TV (a unique start of its name is enough)
beam use bedroom                 # make it the current TV
beam link kitchen                # play the current TV's sound through the kitchen Sonos (or: none)
beam -s kitchen vol 20           # one command to another speaker
beam forget bedroom              # remove a TV and its pairing key
```

On the Omarchy bar, the panel shows a switcher once there's more than one TV. Scenes can name TVs too: a line in a scene is any `beam` command, so `-t bedroom tv off` works there.

To see what's on the TV from the laptop, `lgtv shot` saves a screenshot to `~/Pictures` (`lgtv shot - | wl-copy` copies it instead), and `lgtv peek` opens a window that follows the TV's screen at about two frames a second. The camera and eye buttons at the top of the Remote window do the same. The TV hides protected video (Netflix, Prime Video, live TV, HDMI inputs) from both, so those come out black.

When `BEAM_SONOS` is unset, `beam vol` / `mute` / `unmute` control the TV's own speakers.

### Scenes

A scene is a file in `~/.config/beam/scenes/` with one `beam` command per line; run it with `beam <name>`. See [`examples/scenes/movie`](examples/scenes/movie):

```sh
mkdir -p ~/.config/beam/scenes
cp ~/dev/beam-tv/examples/scenes/movie ~/.config/beam/scenes/   # from a source checkout
beam movie
```

The packages carry the examples too: `/usr/share/beam-tv/examples` from the AUR, `$(brew --prefix)/share/beam-tv/examples` from Homebrew.

### Keys, the menu and the media keys

Bind the remote to a key in `~/.config/hypr/bindings.lua`:

```lua
o.bind("SUPER + SHIFT + R", "TV remote", "omarchy-shell eyad.beam remote")
```

Anything the widget does can be bound the same way, with `omarchy-shell eyad.beam <command>`:

| Command | Does |
|---|---|
| `remote` / `caster` | Open (or close) the remote / the caster window |
| `toggle` / `open` / `close` | The bar panel |
| `togglePower` | TV on or off |
| `volumeUp` / `volumeDown` / `toggleMute` | Sonos volume (the TV's when no Sonos is set up) |
| `toggleScreen` / `mirrorScreen` / `extendScreen` / `toggleHeadless` | The TV as a wireless screen |
| `scene <name>` | Run a scene |
| `setup` | Run `beam setup` in a terminal |
| `status` / `refresh` | Print the summary / ask the TV again |

The **TV** submenu in the Omarchy menu (Super+Space) has the remote, casting, power, the wireless screen, setup and, when they apply, LG Developer Mode and the firewall. `beam menu install` / `beam menu remove` add or take it away (it lives in `~/.config/omarchy/extensions/omarchy-menu.jsonc`, between marker comments).

**Media keys.** While something plays on the TV (an app like YouTube or Netflix is open) or is being cast, it shows up as a media player named after your TV: play/pause, next and previous on the keyboard, and Omarchy's media widget, control it. When nothing plays on the TV it disappears, so the keys go back to the laptop. The bar widget runs this (`beam mpris`) for you; turn it off with the widget's *Media keys control the TV* setting. Without Omarchy, run it as a user service. The AUR package installs one, so there just enable it:

```sh
systemctl --user enable --now beam-mpris.service
```

(A copy in `~/.config/systemd/user/` from an earlier source install would override the package's and run a `beam` that's no longer there: remove it, `rm ~/.config/systemd/user/beam-mpris.service`, then `systemctl --user daemon-reload && systemctl --user restart beam-mpris.service` so the running one is the package's.)

From a source checkout, copy it in first:

```sh
mkdir -p ~/.config/systemd/user
cp ~/dev/beam-tv/examples/systemd/beam-mpris.service ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now beam-mpris.service
```

LG, Samsung and Android TVs don't say whether an app is playing or paused, so for apps the player's state follows the keys you press; casting reports the real position, and seeking works.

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

Sideloaded apps on LG TVs stop working when the 1000-hour Developer Mode session expires. First save the TV's Developer Mode token, either with `lgtv devmode fetch` (reads it over SSH; set up webOS Dev Manager first, `lgtv devmode gui`) or `lgtv devmode set <token>`. When `lgtv devmode status` shows the session, install the weekly renewal timer. The AUR package installs it, so there just enable it:

```sh
systemctl --user enable --now lgtv-devmode-renew.timer
```

(A copy in `~/.config/systemd/user/` from an earlier source install would override the package's and run a `beam` that's no longer there: remove it, `rm ~/.config/systemd/user/lgtv-devmode-renew.*`, then `systemctl --user daemon-reload`.)

From a source checkout, copy the units in first:

```sh
mkdir -p ~/.config/systemd/user
cp ~/dev/beam-tv/examples/systemd/lgtv-devmode-renew.* ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now lgtv-devmode-renew.timer
```

On a Mac, the same with launchd. Copy the agent in, from Homebrew:

```sh
mkdir -p ~/Library/LaunchAgents
cp "$(brew --prefix)/share/beam-tv/examples/launchd/tv.beam.devmode-renew.plist" ~/Library/LaunchAgents/
```

or from a source checkout:

```sh
mkdir -p ~/Library/LaunchAgents
cp ~/dev/beam-tv/examples/launchd/tv.beam.devmode-renew.plist ~/Library/LaunchAgents/
```

then load it:

```sh
launchctl load ~/Library/LaunchAgents/tv.beam.devmode-renew.plist
```

## Configuration

Everything lives in one file, `~/.config/beam/config` (shell syntax; see [`examples/config`](examples/config)):

```sh
BEAM_TV=living_room                                          # the current TV
BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
BEAM_TV_bedroom="androidtv 192.168.1.31"
BEAM_SONOS_arc=192.168.1.40
```

`beam setup` writes the TV and speaker lines, and the tools update a TV's address and MAC there when they change. Pairing keys are in `~/.config/beam/keys/`, one per TV and readable only by you, so keep them out of your dotfiles and commit just `config`. If `config` is read-only (a link from home-manager, say), what the tools learn goes to `~/.local/state/beam/learned` instead, and your file still wins. Any setting can also come from the environment, which wins over both.

The caster runs in the background, so after changing its settings stop it with `cast quit`; it restarts with them on the next cast.

| Setting | Default | Meaning |
|---|---|---|
| `BEAM_TV` | the first TV | The current TV, by name. In the environment (or `beam -t NAME`), it picks a TV for one command |
| `BEAM_TV_<name>` | set by `beam setup` | A TV: `<kind> <address> [mac=...] [sonos=<speaker>]`, kind `lg`, `samsung`, `androidtv` or `dlna` (casting only). LG TVs are also found by mDNS if their address changes; for others, reserve the TV's IP in your router or run `beam setup` again |
| `BEAM_SONOS_<name>` | set by `beam setup` | A Sonos speaker's address |
| `BEAM_SONOS` | the TV's `sonos=` | Environment only (or `beam -s NAME`): a speaker by name or address for one command |
| `BEAM_VIDEO_DIRS` | `~/Videos:~/Downloads:~/Movies` | Where the caster looks for videos |
| `CAST_HWENC` | `auto` | `auto`, `vaapi`, `nvenc`, or `off` (CPU `libx264`) |
| `DLNA_PORT` | `8765` | Port the caster serves video on |
| `TV_SCREEN_LAYOUT` | `extend` | What `tv-screen on` does: `extend` or `mirror` |
| `TV_SCREEN_MODE` / `_SCALE` / `_POS` / `_AUDIO` | `3840x2160@60` / `2` / `auto-right` / `tv` | The extra screen's mode, scale and position, and where its audio plays |
| `LGTV_HOST`, `SAMSUNGTV_HOST`, `ANDROIDTV_HOST`, `CAST_HOST` | — | Environment only: an address for one command, bypassing the config |
| `CAST_DEBUG` | unset | `1` logs what the TV requests to `~/.local/state/cast/daemon.log` (restart with `cast quit`) |

## Languages

The bar widget, remote and caster follow the language picked under *Setup > Region > Language*, and are translated into **English** and **Arabic** (right-to-left, with the touchpad, arrows and seek bars kept the way the TV sees them). Adding a language is one file: copy [`i18n/en.json`](.config/omarchy/plugins/eyad.beam/i18n/en.json) to `i18n/<code>.json` (codes as in Omarchy, e.g. `de`, `pt-BR`), translate the values, keep every `%1`, and run the tests; anything missing falls back to English.

## Security Notes

- Pairing keys, tokens and the Android TV certificate are stored in `~/.config/beam/keys/`, readable only by you (`0600`, folder `0700`). Anyone with them can control your TV.
- TVs use self-signed certificates on the LAN, so TLS certificate checks are off for TV connections.
- While casting, `cast` serves the current video on port 8765 at an unguessable URL, and answers only the TV it's casting to (and this machine).
- `lgtv devmode` talks to LG's developer servers to renew the session; nothing else leaves your LAN except YouTube and `yt-dlp` requests you ask for.

## Troubleshooting

| Problem | Try |
|---|---|
| `beam setup` finds no TV | The TV must be on (not in standby) and on the same network as this machine: not a guest network, and some mesh/"client isolation" settings hide devices from each other. Try `beam setup <tv ip>` (the IP is in the TV's network settings) |
| `beam setup` finds the TV but pairing fails | Accept the prompt on the TV within 2 minutes; on LG, "LG Connect Apps" / "Mobile TV On" must be allowed in the TV's network settings. An Android TV shows a code instead: type it in the terminal |
| `TV at … not reachable` | The TV is off or in deep standby: `beam tv on` (needs Wake-on-LAN enabled in the TV's network settings, and one successful connection so the MAC is known) |
| `can't find the TV (LGwebOSTV.local)` | Install/start `avahi-daemon`, or run `beam setup <tv-ip>` |
| Pairing prompt times out | Accept it on the TV within 2 minutes; `lgtv pair` asks again |
| The TV can't load a cast video | Your firewall blocks the TV: `beam firewall` (ufw), or allow TCP/UDP 8765 from the TV's IP |
| Video stutters or won't play | `cast play --transcode <file>`; check `CAST_HWENC` and that `ffmpeg -encoders` lists `hevc_vaapi`/`hevc_nvenc` |
| `gridtype` presses the wrong keys | The app's letter-grid layout changed; open an issue with a screenshot from `lgtv shot` (the layouts live in `.local/share/beam/lggrid.py`) |
| Moonlight disappeared from the TV | Developer Mode expired: re-enable it in the LG Developer app, then set up the renewal timer above |
| Moonlight shows "Offline" | Sunshine isn't running or is blocked: run `tv-screen on` again (it restarts the stream), check `journalctl --user -u tv-sunshine`, and allow Sunshine's ports (TCP 47984, 47989, 48010; UDP 47998–48000) if you run a firewall |
| Moonlight opens on its app list instead of the desktop | It isn't paired yet (step 4 above), or your Moonlight version is too old to accept launch parameters; update it |
| The TV is empty in `extend` | That's an extra screen: move a window or workspace onto the `TV` monitor, or use `tv-screen mirror` |
| The TV screen looks blurry or runs at 1080p | `tv-screen status` and `hyprctl monitors` show the `TV` mode; a saved monitor profile (hyprmoncfg) for `TV` wins over `TV_SCREEN_MODE`. In Moonlight's settings on the TV, set the resolution to 4K and raise the bitrate |
| A file was "skipped" by `install.sh` | It already exists (maybe managed by another dotfiles tool); remove it or use `--force` |
| The widget says the beam command isn't installed | The plugin is there but the commands aren't on the bar's `PATH`: run `install.sh` (or install the AUR package), check `~/.local/bin` is on your `PATH` at login, then right-click the widget |
| Play/pause on the keyboard went to the TV, not the laptop | The TV had something playing first. Pause it from the TV's player in Omarchy's media widget, or turn off *Media keys control the TV* in the widget's settings |

## Tests

```sh
python3 -B -m unittest discover -s tests -v
```

CI also runs `shellcheck`, `ruff`, a QML syntax check, the checks `omarchy plugin validate` makes, a translation check, and an install/uninstall round-trip. The completion tests check every subcommand in each command's `--help` against the bash, fish and zsh completions, so a new subcommand needs adding to all three (they skip fish and zsh when those shells aren't installed; `tests/zsh_complete.zsh` drives zsh's completion on a pty).

## Contributing

Issues and pull requests are welcome, especially reports of which TV models work (Android TV ones most of all), letter-grid layouts for more apps, and more TV brands (Roku and Fire TV are next). Please run the tests and `uvx ruff check .local/bin/{androidtv,cast,dlna,lgtv,samsungtv} .local/share/beam tests` before opening a PR.

## License

[MIT](LICENSE)
