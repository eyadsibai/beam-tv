<p align="center">
  <img src="assets/logo.svg" width="112" alt="Beam logo: a laptop beaming light onto a TV">
</p>

<h1 align="center">Beam</h1>

<p align="center">
  <b>Your computer is the remote.</b><br>
  Control LG, Samsung and Android TVs from the terminal, the Omarchy bar, the Mac menu bar, or an AI agent.<br>
  <b>Linux and macOS. <a href="#from-an-ai-agent">Ready for AI agents.</a></b>
</p>

<p align="center">
  <a href="https://eyadsibai.github.io/beam-tv/"><b>Website</b></a> ·
  <a href="#what-it-does">What it does</a> ·
  <a href="#will-it-work-with-my-tv">Will it work with my TV?</a> ·
  <a href="#install">Install</a> ·
  <a href="#first-run">First run</a>
  <br>
  <a href="#using-beam">Using Beam</a> ·
  <a href="#from-an-ai-agent">AI agents</a> ·
  <a href="#on-the-omarchy-bar">Omarchy bar</a> ·
  <a href="#on-a-mac-the-menu-bar-app">Mac app</a> ·
  <a href="#the-tv-as-a-wireless-screen">Wireless screen</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#security-notes">Security</a> ·
  <a href="#troubleshooting">Troubleshooting</a>
</p>

<p align="center">
  <a href="https://github.com/eyadsibai/beam-tv/actions/workflows/ci.yml"><img src="https://github.com/eyadsibai/beam-tv/actions/workflows/ci.yml/badge.svg" alt="CI status"></a>
  <a href="https://github.com/eyadsibai/beam-tv/releases"><img src="https://img.shields.io/github/v/release/eyadsibai/beam-tv?label=release" alt="Latest release"></a>
  <img src="https://img.shields.io/badge/platform-Linux%20%7C%20macOS-informational" alt="Platforms: Linux and macOS">
  <a href="#from-an-ai-agent"><img src="https://img.shields.io/badge/AI%20agents-skill%20included-8A2BE2" alt="AI agents: skill included"></a>
  <a href="#on-a-mac-with-homebrew"><img src="https://img.shields.io/badge/Homebrew-eyadsibai%2Ftap-orange?logo=homebrew" alt="Homebrew: eyadsibai/tap"></a>
  <a href="https://aur.archlinux.org/packages/beam-tv-git"><img src="https://img.shields.io/aur/version/beam-tv-git?label=AUR" alt="AUR package: beam-tv-git"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License: MIT"></a>
</p>

Cast video files with their subtitles, play YouTube, set the volume on a Sonos, and on Linux use an LG TV as a wireless 4K monitor. Beam talks to the TV over your home network, with no phone app in between.

```sh
beam setup                       # find your TVs and Sonos speakers, pair and name them
beam tv on                       # wake the TV
beam -t bedroom tv on            # or another one, by name
beam cast ~/Videos/movie.mkv     # play a file on it (subtitles, seeking, resume)
beam tv youtube dQw4w9WgXcQ      # or a YouTube video
beam vol 25                      # set the volume (on a Sonos too)
beam screen extend               # make it a wireless 4K monitor
```

Beam runs on any Linux and on macOS. It covers **LG webOS**, **Samsung Tizen** and **Android TV / Google TV** sets (Sony, Philips, TCL, Hisense, Chromecast with Google TV, Nvidia Shield, ...), can cast to any other **DLNA** TV, and sets the volume on a **Sonos** soundbar. [What works on each TV](#will-it-work-with-my-tv).

| You have | Install with |
|---|---|
| macOS 13 or newer | `brew install eyadsibai/tap/beam-tv` |
| Arch or Omarchy | `yay -S beam-tv-git` |
| Any other Linux | [`install.sh`, from a clone](#from-source-linux-or-a-mac) |

Then `beam setup` finds your TVs in about 3 seconds. See [Install](#install) for the Mac app, the Omarchy widget and installing from source, and [What you need](#what-you-need) for the packages.

On [Omarchy](https://omarchy.org) Beam adds a bar widget, and on a Mac a menu-bar app, each with a full remote (a touchpad, typing, YouTube search) and a caster window:

<table align="center">
  <tr>
    <td align="center"><img src="assets/remote.gif" width="300" alt="A recording of the remote window on Omarchy: scenes, a search box, a touchpad, app buttons and a round D-pad. The touchpad turns on, and ? lists every key"></td>
    <td align="center"><img src="assets/mac-remote.png" width="384" alt="The same remote in the Mac app: scenes, a YouTube search box, the touchpad, app buttons and a round D-pad"></td>
  </tr>
  <tr>
    <td align="center"><sub>Linux: the Omarchy bar's remote</sub></td>
    <td align="center"><sub>macOS: the menu-bar app's remote</sub></td>
  </tr>
</table>

## What it does

### A full remote, driven by your keyboard

The same remote window on both desktops, and one in the terminal. Arrow keys drive the round D-pad, and <kbd>?</kbd> lists every key.

- **A touchpad for the TV's pointer** (LG). Drag to move, click to select.
- **Type on the TV from a real keyboard** (LG, Android TV), into the TV's search boxes. On LG, `gridtype` also types on Plex's, Prime Video's and Shahid's own letter grids by computer vision, in English and Arabic.
- **YouTube** (LG, Samsung, Android TV). Play any video on the TV. The remote window searches YouTube, and on LG you also get the live position and seeking.
- **See the TV's screen from your desk** (LG). `beam tv shot` saves a screenshot of the TV, and `beam tv peek` opens a window that follows its screen.
- **Media keys** (Linux). While something plays on the TV, your keyboard's play/pause, next and previous control it.

Power, inputs, apps and keys work on LG, Samsung and Android TV, each with a remote in the terminal. On the Omarchy bar, the remote window works with LG (touchpad too) and Android TV (keys and typing).

### Cast files and links, subtitles included

Casting works with most smart TVs, even ones Beam has no remote for, and plays in the background while you work.

- **A queue that survives restarts**, and it resumes where you stopped.
- **Subtitles** from `.srt` files or the video itself.
- **Web links**: YouTube and most video sites, not just files.
- **Plays almost any video**: formats TVs commonly can't play are converted as they stream, up to 4K, on your graphics card when it can encode video, and on the processor otherwise. If a file still won't play, `beam cast --transcode` converts it anyway.

<p align="center">
  <img src="assets/mac-cast.png" width="640" alt="Beam's Cast window on a Mac: a video library with thumbnails, now playing and the queue">
  <br>
  <sub>The Cast window, here on a Mac: your videos, now playing, the queue</sub>
</p>

### An LG TV as a wireless 4K monitor

`beam screen` streams your desktop to the TV over Wi-Fi.

- **extend**: a separate 4K@60 monitor beside yours, with its own workspaces. Needs Hyprland.
- **mirror**: the TV shows the same thing as your screen.

It opens Moonlight straight into the stream, routes the audio, and puts the TV back on what it was showing when you stop. This part needs Linux and LG Developer Mode on the TV: see [the one-time setup](#the-tv-as-a-wireless-screen).

### Your TVs, your scenes, plain settings

Every TV and speaker has a name, your settings are [one plain file](#configuration) you can keep with your dotfiles, and a [scene](#scenes) is a few lines of `beam` commands ([everything Beam does](#everything-beam-does)):

```sh
# ~/.config/beam/scenes/movie: run it with `beam movie`
tv on
wait-tv
vol 28
tv app plex
```

## Will it work with my TV?

`beam setup` finds every TV on your network and tells you which of these it gets:

| Feature | LG webOS (2014+) | Samsung Tizen (2016+) | Android TV / Google TV | Other DLNA TVs | Needs |
|---|---|---|---|---|---|
| Found automatically by `beam setup` | ✅ | ✅ | ✅ | ✅ | TV on, same network (not a guest network) |
| Power, inputs, apps, keys, terminal remote | ✅ | ✅ | ✅ | No | Pair once (accept the prompt, or type the code, on the TV) |
| Volume and mute | ✅ | ✅ | ✅ | Most, while casting | Nothing extra |
| Turn on from the laptop | ✅ | ✅ | ✅ most models | No | The TV's "Turn on via Wi-Fi / network standby" setting |
| Typing into the TV's search boxes | ✅ | No | ✅ | No | Nothing extra |
| Remote window on the Omarchy bar | ✅ (touchpad too) | No | ✅ (keys and typing) | No | Omarchy |
| YouTube playback | ✅ with live position and seeking | ✅ | ✅ | No | Nothing extra |
| Cast files and web links (`beam cast`) | ✅ | ✅ most models | Many models (Sony, Philips, TCL) | ✅ most models | Comes with the Homebrew and AUR packages; from source, see [What you need](#what-you-need) |
| Type on Plex / Prime Video / Shahid's own keyboards (`gridtype`) | ✅ | No | No | No | Layouts tuned to current app versions |
| See the TV's screen on the laptop (`beam tv shot`, `beam tv peek`) | ✅ | No | No | No | `mpv` for `peek`; protected video shows black |
| The TV as a wireless screen (`beam screen`) | ✅ | No | No | No | Sunshine on the laptop, Moonlight on the TV ([setup below](#the-tv-as-a-wireless-screen)) |

Tested on an LG webOS TV with an Intel Arc laptop on Omarchy; the Android TV support is new. Tried another model? Please [report it](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml), working or not.

## What you need

Only the bar widget needs Omarchy. Pick the parts that match your setup:

| You have | What works |
|---|---|
| Any Linux and an LG, Samsung or Android/Google TV on your network | The remote, volume, apps, YouTube, scenes |
| …plus `ffmpeg`, and `yt-dlp` for links | Casting files and links (most smart TVs) |
| …plus Sunshine, and Moonlight on an LG TV (needs LG Developer Mode) | `beam screen mirror`; with Hyprland also `beam screen extend` ([setup](#the-tv-as-a-wireless-screen)) |
| …plus any desktop with MPRIS (GNOME, KDE, Hyprland with playerctl) | Media keys and the desktop's player widget control the TV (`beam mpris`) |
| …plus Omarchy (4.6 or newer) | The `eyad.beam` bar widget, the remote and caster windows, the TV submenu |
| A Mac instead (macOS 13 or newer) | The remote, casting (with hardware encoding), scenes, and the [menu-bar app](#on-a-mac-the-menu-bar-app). Not the wireless screen or media keys |

Packages:

- **Required:** `python3` ≥ 3.11, [`uv`](https://docs.astral.sh/uv/) and `jq`. Beam fetches its few Python libraries itself the first time it needs them, so there is nothing to `pip install`
- **Casting:** `ffmpeg`, and `yt-dlp` for web links and YouTube search
- **Optional:** `soco-cli` (`sonos`, for `BEAM_SONOS`), `avahi` (finds an LG TV by itself), `sunshine` and Moonlight (for `beam screen`), `ufw` (only if you run a firewall; see `beam firewall`)

On Arch / Omarchy:

```sh
sudo pacman -S --needed python uv jq ffmpeg yt-dlp avahi
```

On macOS, [Homebrew](https://brew.sh) installs the required and casting packages for you (see [Install](#install)). Installing from source instead, `beam` needs a newer bash than the 3.2 macOS ships:

```sh
brew install bash python uv jq ffmpeg yt-dlp
```

On a Mac, however you install, the first time Beam casts a video, macOS asks whether `python3` may accept incoming connections: allow it, or the TV can't fetch the file.

## Install

Pick the way that fits your system, then go to [First run](#first-run). To see what Beam does on your network before you run it, read the [security notes](#security-notes).

### On a Mac, with Homebrew

```sh
brew install eyadsibai/tap/beam-tv          # the commands
brew install --cask eyadsibai/tap/beam      # and the menu-bar app
beam setup
```

Homebrew brings the packages Beam needs, and `brew upgrade` keeps both current. More about [the menu-bar app](#on-a-mac-the-menu-bar-app).

### On Arch / Omarchy, from the AUR

```sh
yay -S beam-tv-git                          # or paru -S beam-tv-git
beam setup
# on Omarchy, the bar widget:
omarchy plugin add https://github.com/eyadsibai/beam-tv-plugin --enable
```

[`beam-tv-git`](https://aur.archlinux.org/packages/beam-tv-git) builds the latest `main`. It installs the commands system-wide, a copy of the bar plugin and example settings under `/usr/share/beam-tv`, and the systemd user units; the install message lists the optional steps (the Omarchy menu entries, media keys, LG Developer Mode). Your AUR helper's upgrade (`yay -Syu --devel`) keeps it current.

### From source (Linux, or a Mac)

Install the packages under [What you need](#what-you-need) first, then:

```sh
git clone https://github.com/eyadsibai/beam-tv.git ~/dev/beam-tv
~/dev/beam-tv/install.sh
beam setup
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

### Coming from `omarchy-tv-remote`

The first `beam` command copies your settings, pairing keys and scenes from `~/.config/media`, `~/.config/lgtv` and `~/.config/samsungtv` into `~/.config/beam` (your TV is named after its kind, e.g. `lg`, and your Sonos `sonos`). The `media` command is now `beam`, and the plugin is `eyad.beam` (`omarchy plugin enable eyad.beam`).

## First run

Turn the TV on, then:

```sh
beam setup
```

It searches your network (about 3 seconds), lists the TVs and Sonos speakers it finds, and sets up the one you pick:

```text
searching the network for TVs and speakers...

  1) LG webOS TV OLED83C1PVA — 192.168.1.20  (LG webOS: full control)
  2) BRAVIA 4K VH2 — 192.168.1.31  (Android/Google TV: full control)

Which TV? [1-2] 1
connecting (if the TV asks whether to allow this machine, accept it)...
use the Sonos Arc Ultra at 192.168.1.40 for volume? [Y/n]
your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo) [Y/n]
done. Try: beam status
```

- **Accept the prompt on the TV** the first time. An Android TV shows a code to type instead.
- Setup gives each TV a short name (you can pick your own, like `living_room`), saves every Sonos speaker under its room name, and asks which speaker plays each TV's sound.
- It writes it all to `~/.config/beam/config` ([Configuration](#configuration)).
- It works with a host firewall on, and it is safe to run again, to add another TV, say.
- Nothing found? See [Troubleshooting](#troubleshooting); you can also give the TV's address: `beam setup 192.168.1.20`. `beam discover` just lists what's on the network.

Then try:

```sh
beam status
beam tv vol 20
beam cast ~/Videos/some-movie.mkv
```

## Using Beam

### Several TVs and speakers

Set up as many TVs and Sonos speakers as you have; `beam setup` offers to do all the TVs it finds at once. Commands go to one TV, the current one, and its linked speaker:

```sh
beam tvs                   # what's set up; * marks the current TV
beam -t bedroom tv on      # one command to another TV (a unique start of its name is enough)
beam use bedroom           # make it the current TV
beam link kitchen          # play the current TV's sound through the kitchen Sonos (or: none)
beam -s kitchen vol 20     # one command to another speaker
beam forget bedroom        # remove a TV and its pairing key
```

When `BEAM_SONOS` is unset (no speaker is linked or picked), `beam vol` / `mute` / `unmute` control the TV's own speakers.

On the Omarchy bar, the panel shows a switcher once there's more than one TV. Scenes can name TVs too: a line in a scene is any `beam` command, so `-t bedroom tv off` works there.

### Scenes

A scene is a file in `~/.config/beam/scenes/` with one `beam` command per line; run it with `beam <name>`. See [`examples/scenes/movie`](examples/scenes/movie):

```sh
mkdir -p ~/.config/beam/scenes
cp ~/dev/beam-tv/examples/scenes/movie ~/.config/beam/scenes/   # from a source checkout
beam movie
```

The packages carry the examples too: `/usr/share/beam-tv/examples` from the AUR, `$(brew --prefix)/share/beam-tv/examples` from Homebrew.

### See the TV's screen from the laptop

On an LG TV, `beam tv shot` saves a screenshot to `~/Pictures` (`beam tv shot - | wl-copy` copies it instead), and `beam tv peek` opens a window that follows the TV's screen at about two frames a second (it needs `mpv`). The camera and eye buttons at the top of the Remote window do the same. The TV hides protected video (Netflix, Prime Video, live TV, HDMI inputs) from both, so those come out black.

### Media keys

On Linux, while something plays on the TV (an app like YouTube or Netflix is open) or is being cast, it shows up as a media player named after your TV: play/pause, next and previous on the keyboard, and your desktop's player widget (Omarchy's media widget, for one), control it. When nothing plays on the TV it disappears, so the keys go back to the laptop.

This is `beam mpris`. On Omarchy, the bar widget runs it for you; turn it off with the widget's *Media keys control the TV* setting. Without Omarchy, run it as a user service.

**From the AUR package**, which installs the service, just enable it:

```sh
systemctl --user enable --now beam-mpris.service
```

(A copy in `~/.config/systemd/user/` from an earlier source install would override the package's and run a `beam` that's no longer there: remove it, `rm ~/.config/systemd/user/beam-mpris.service`, then `systemctl --user daemon-reload && systemctl --user restart beam-mpris.service` so the running one is the package's.)

**From a source checkout**, copy it in first:

```sh
mkdir -p ~/.config/systemd/user
cp ~/dev/beam-tv/examples/systemd/beam-mpris.service ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now beam-mpris.service
```

LG, Samsung and Android TVs don't say whether an app is playing or paused, so for apps the player's state follows the keys you press; casting reports the real position, and seeking works.

### From your phone

`beam web` turns any phone or tablet on your Wi-Fi into a remote, with nothing to install: power, the TV switcher, volume, scenes, the D-pad, play and pause, the app buttons, typing on the TV, YouTube search, links to cast, and what's casting. It prints a private link (and a QR code, if `qrencode` is installed); open it on the phone and add the page to the home screen. Ctrl+C stops it.

<p align="center">
  <img src="assets/web-remote.png" width="260" alt="Beam's remote on a phone: the TV's power, two TVs, the speaker volume, scenes, what's casting and a round D-pad">
</p>

- Only the link opens it: it carries a key, kept in `~/.local/state/beam/web-token`. `beam web --new-token` makes a new one and signs every phone out; open the new link and add the page to the home screen again.
- It listens on this machine's address on your network, port 8770 (`--port` to change it). If ufw is on, allow your network, e.g. `sudo ufw allow from 192.168.1.0/24 to any port 8770 proto tcp`. On a Mac, allow Python's incoming connections when macOS asks.
- `beam -t bedroom web` keeps the page on one TV; otherwise it follows the current TV and can switch.
- Typing and YouTube search need an LG or Android TV.

### From an AI agent

Beam comes with an [agent skill](skills/beam/SKILL.md), so you can ask an AI agent instead of typing: *"put the movie scene on"*, *"bedroom TV to 15"*, *"find the new Veritasium video and play it on the living room TV"*. The skill teaches the agent Beam's commands, how to find your TVs, speakers and scenes, and which commands to ask you about first (forgetting a TV, the firewall, the wireless screen). It doesn't give the agent anything new: it runs the same `beam` commands you would, on your machine.

In Claude Code:

```text
/plugin marketplace add eyadsibai/beam-tv
/plugin install beam@beam-tv
```

For other agents that read `SKILL.md` files, `npx skills add eyadsibai/beam-tv`, or copy the `skills/beam` folder into the agent's skills folder: it's in the repo, at `/usr/share/beam-tv/skills/beam` from the AUR, and at `$(brew --prefix)/share/beam-tv/skills/beam` from Homebrew. Beam itself has to be installed and set up (`beam setup`) first.

## Everything Beam does

| Area | Commands |
|---|---|
| Setting up | `beam setup` finds, pairs and names your TVs and Sonos speakers; `beam tvs`, `beam use`, `beam link`, `beam forget` |
| The remote | `beam tv on`, `off`, `vol`, `input`, `app`, `key`, `type`, `youtube`, and `beam tv remote`, a full remote in the terminal (with a mouse pointer on LG). `beam tv --help` lists what your TV can do |
| Casting | `beam cast` plays files, folders and links with subtitles, in a queue that resumes; `beam seek` jumps |
| Sound | `beam vol`, `beam mute`: the TV's speaker, or the Sonos linked to it |
| Seeing the TV | `beam tv shot` saves a screenshot, `beam tv peek` follows the screen in a window (LG) |
| The wireless screen | `beam screen extend` or `mirror`, `beam screen off` (Linux and LG; [setup](#the-tv-as-a-wireless-screen)) |
| Scenes | `beam movie` runs `~/.config/beam/scenes/movie`; `beam scenes` lists them |
| Media keys | `beam mpris` puts the TV in your desktop's media keys and player widget (Linux) |
| Phones | `beam web` serves a remote page to phones and tablets on your Wi-Fi ([more](#from-your-phone)) |
| AI agents | Ask Claude Code or another agent to do any of this; [the skill](#from-an-ai-agent) teaches it the commands |
| Windows | The [Omarchy bar widget](#on-the-omarchy-bar) with a floating remote and caster, in English and Arabic, and the [Mac menu-bar app](#on-a-mac-the-menu-bar-app) |

<details>
<summary>Every <code>beam</code> command, as <code>beam --help</code> prints them</summary>

```text
beam [-t TV] [-s SONOS] <command>
                            -t picks a TV and -s a Sonos speaker by name for this command
                            (or BEAM_TV= / BEAM_SONOS= in the environment)

beam setup [ip]             find the TVs and speakers on the network, pair, name and save them
beam tvs | speakers         what's set up (* marks the TV commands go to)
beam use <tv>               make this the TV commands go to
beam link <sonos|none>      play the current TV's sound through this speaker (for beam vol)
beam forget <tv>            remove a TV and its pairing key
beam discover [--json]      just list the TVs and speakers found on the network
beam status [--json]        TV power/app/volume + Sonos volume (--json: for the bar widget)
beam tv <args>              the remote: on, off, key, app, input, youtube, ... (beam tv --help)
beam sonos <soco-cli args>  Sonos control, e.g. beam sonos volume 30
beam vol [N|up|down]        volume: the TV's speaker, or the Sonos linked to it
beam mute | unmute
beam cast <file|dir|url>... play videos on the TV, with subtitles, in a queue that resumes
beam seek <secs|H:MM:SS>    jump to a point in what's being cast
beam videos                 recent videos to cast, as JSON (for the bar widget)
beam gui                    open the caster window (library, queue, links)
beam screen [on|off|toggle|extend|mirror|audio|headless|status|pair]
                            the TV as a wireless 4K extra screen, or mirroring this one (Sunshine + Moonlight)
beam headless [on|off|toggle]
                            toggle just the virtual Hyprland `TV` monitor
beam devmode [renew|status|fetch|set <tok>|gui]
                            LG Developer Mode session renewal & webOS Dev Manager
beam wait-tv [secs]         wait until the TV answers (default 40s)
beam firewall [remove]      let the TV reach this machine for casting (asks for sudo)
beam <scene>                run ~/.config/beam/scenes/<scene> (one beam command per line)
beam scenes                 list scenes
beam mpris                  show TV playback and casting as a media player (MPRIS), so
                            media keys and the desktop's player widget control the TV
beam menu [install|remove]  add a TV submenu to the Omarchy menu (Super+Space)
beam web [--port N] [--new-token]
                            a remote for phones and tablets on your network: prints a
                            private link (and a QR code with qrencode); Ctrl+C stops it
```

</details>

## On the Omarchy bar

On [Omarchy](https://omarchy.org) (4.6 or newer), the `eyad.beam` plugin puts the TV on the bar: a widget with its panel, a floating **remote** (touchpad, buttons, live typing, YouTube search, scenes, a TV screenshot and live view) and a **caster** (your video library, links, the queue, resume), plus a **TV** submenu in the Omarchy menu.

After `install.sh`, which copied the plugin in, put the widget on the bar once:

```sh
omarchy plugin enable eyad.beam
```

Already have the commands (from the AUR package, say) and only want the widget? Install it from its own repo; `omarchy plugin update eyad.beam` keeps it current:

```sh
omarchy plugin add https://github.com/eyadsibai/beam-tv-plugin --enable
```

Until a TV is set up, the widget's panel offers **Set up your TV**, which runs `beam setup` for you.

### <a name="keys-the-menu-and-the-media-keys"></a>Keys and the menu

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

The widget also puts the TV in your [media keys](#media-keys).

### Languages

The bar widget, remote and caster follow the language picked under *Setup > Region > Language*, and are translated into **English** and **Arabic** (right-to-left, with the touchpad, arrows and seek bars kept the way the TV sees them). Adding a language is one file: copy [`i18n/en.json`](.config/omarchy/plugins/eyad.beam/i18n/en.json) to `i18n/<code>.json` (codes as in Omarchy, e.g. `de`, `pt-BR`), translate the values, keep every `%1`, and run the tests; anything missing falls back to English.

## On a Mac: the menu-bar app

**Beam for macOS** is a native menu-bar app over the same commands. The menu bar has the TV's power, volume, scenes and a TV picker; from it open the same **Remote** (round D-pad, touchpad, typing, YouTube search, the same keys) and **Cast** (your videos with thumbnails, now playing, the queue) windows. Both are pictured above.

<p align="center">
  <img src="assets/mac-panel.png" width="300" alt="Beam's menu-bar panel on a Mac: power, two TVs, volume, scenes, what's casting">
</p>

`brew install --cask eyadsibai/tap/beam` installs it (with the commands). From a source checkout, `macos/build-app.sh --install` builds `~/Applications/Beam.app` instead (needs Xcode's command-line tools); it isn't notarized, so the first time, right-click it and choose Open. `open beam://remote` and `open beam://cast` open its windows from scripts and Shortcuts.

## The TV as a wireless screen

`beam screen` streams your desktop to the TV over Wi-Fi with [Sunshine](https://github.com/LizardByte/Sunshine) on the laptop and [Moonlight](https://github.com/mariotaku/moonlight-tv) on the TV. It needs Linux and an LG webOS TV; it is not on macOS. There are two layouts:

| Layout | `beam screen extend` (default) | `beam screen mirror` |
|---|---|---|
| What the TV shows | A **separate, extra monitor** beside yours (4K, scale 2), with its own workspaces | **The same thing as your screen** |
| Good for | Movies or a browser on the TV while you keep working | Showing people what's on your laptop |
| Windows | Move a window or workspace to the `TV` monitor to put it on the TV | Everything on your screen appears on the TV |
| Needs | Hyprland | Any Wayland desktop Sunshine can capture |

`beam screen status` (and the bar) always says which one is on: `extra screen TV, streaming` or `mirroring eDP-1, streaming`. Switch at any time with `beam screen mirror` / `beam screen extend`, or the bar's screen row (`x` key); `beam screen off` stops streaming and puts the TV back on what it was showing.

### One-time setup (LG)

1. **Sunshine on the laptop.** On Omarchy: `sudo pacman -S sunshine`. Elsewhere, see [Sunshine's install guide](https://docs.lizardbyte.dev/projects/sunshine/).
2. **Developer Mode on the TV.** Install *Developer Mode* from the LG Content Store, sign in with a free [LG developer account](https://webostv.developer.lge.com/), turn it on, and let the TV restart.
3. **Moonlight on the TV.** Install it from the [Homebrew Channel](https://repo.webosbrew.org/apps/com.limelight.webos/), or with webOS Dev Manager (`beam devmode gui` opens it).
4. **Pair once.** Run `beam screen on`. Moonlight shows a PIN on the TV; open <https://localhost:47990> on the laptop, accept its self-signed certificate, and enter the PIN under *PIN*. From then on, `beam screen on` opens Moonlight straight into the stream, with nothing to click on the TV.
5. **Keep Developer Mode alive** with the timer below; otherwise Moonlight disappears after 1000 hours.

### Keeping LG Developer Mode alive

Sideloaded apps on LG TVs stop working when the 1000-hour Developer Mode session expires. First save the TV's Developer Mode token, either with `beam devmode fetch` (reads it over SSH; set up webOS Dev Manager first, `beam devmode gui`) or `beam devmode set <token>`. When `beam devmode status` shows the session, install the weekly renewal timer.

**From the AUR package**, which installs the timer, just enable it:

```sh
systemctl --user enable --now lgtv-devmode-renew.timer
```

(A copy in `~/.config/systemd/user/` from an earlier source install would override the package's and run a `beam` that's no longer there: remove it, `rm ~/.config/systemd/user/lgtv-devmode-renew.*`, then `systemctl --user daemon-reload`.)

**From a source checkout**, copy the units in first:

```sh
mkdir -p ~/.config/systemd/user
cp ~/dev/beam-tv/examples/systemd/lgtv-devmode-renew.* ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now lgtv-devmode-renew.timer
```

**On a Mac**, the same with launchd. Copy the agent in, from Homebrew:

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

- `beam setup` writes the TV and speaker lines, and the tools update a TV's address and MAC there when they change.
- Pairing keys are in `~/.config/beam/keys/`, one per TV and readable only by you, so keep them out of your dotfiles and commit just `config`.
- If `config` is read-only (a link from home-manager, say), what the tools learn goes to `~/.local/state/beam/learned` instead, and your file still wins.
- Any setting can also come from the environment, which wins over both.
- The caster runs in the background, so after changing its settings stop it with `cast quit`; it restarts with them on the next cast.

| Setting | Default | Meaning |
|---|---|---|
| `BEAM_TV` | the first TV | The current TV, by name. In the environment (or `beam -t NAME`), it picks a TV for one command |
| `BEAM_TV_<name>` | set by `beam setup` | A TV: `<kind> <address> [mac=...] [sonos=<speaker>]`, kind `lg`, `samsung`, `androidtv` or `dlna` (casting only). LG TVs are also found by mDNS if their address changes; for others, reserve the TV's IP in your router or run `beam setup` again |
| `BEAM_SONOS_<name>` | set by `beam setup` | A Sonos speaker's address |
| `BEAM_SONOS` | the TV's `sonos=` | Environment only (or `beam -s NAME`): a speaker by name or address for one command |
| `BEAM_VIDEO_DIRS` | `~/Videos:~/Downloads:~/Movies` | Where the caster looks for videos |
| `CAST_HWENC` | `auto` | `auto`, `vaapi`, `nvenc`, `videotoolbox` (on a Mac), or `off` (CPU `libx264`) |
| `DLNA_PORT` | `8765` | Port the caster serves video on |
| `TV_SCREEN_LAYOUT` | `extend` | What `beam screen on` does: `extend` or `mirror` |
| `TV_SCREEN_MODE` / `_SCALE` / `_POS` / `_AUDIO` | `3840x2160@60` / `2` / `auto-right` / `tv` | The extra screen's mode, scale and position, and where its audio plays |
| `LGTV_HOST`, `SAMSUNGTV_HOST`, `ANDROIDTV_HOST`, `CAST_HOST` | — | Environment only: an address for one command, bypassing the config |
| `CAST_DEBUG` | unset | `1` logs what the TV requests to `~/.local/state/cast/daemon.log` (restart with `cast quit`) |

## Security notes

- Pairing keys, tokens and the Android TV certificate are stored in `~/.config/beam/keys/`, readable only by you (`0600`, folder `0700`). Anyone with them can control your TV.
- TVs use self-signed certificates on the LAN, so TLS certificate checks are off for TV connections.
- While casting, Beam shares only the video that's playing, on port 8765 at an unguessable URL, and answers only the TV it's casting to (and this machine).
- `beam web` answers only requests that carry its key (from the link it prints, then a cookie on the phone), runs only a fixed list of Beam commands, and can't open or list files on this machine. It's plain HTTP, so anyone who can watch your Wi-Fi traffic could see the key; use it on a network you trust, and `beam web --new-token` if the link leaks.
- `beam devmode` talks to LG's developer servers to renew the session. Besides installing, and the few Python libraries Beam downloads the first time it needs them, nothing else leaves your LAN except the YouTube and web-video requests you ask for. While the remote window is open and an LG TV is showing YouTube, Beam links to YouTube the way a phone's cast button does, to show what's playing and where.

## Troubleshooting

| Problem | Try |
|---|---|
| `beam setup` finds no TV | The TV must be on (not in standby) and on the same network as this machine: not a guest network, and some mesh/"client isolation" settings hide devices from each other. Try `beam setup <tv ip>` (the IP is in the TV's network settings) |
| `beam setup` finds the TV but pairing fails | Accept the prompt on the TV within 2 minutes; on LG, "LG Connect Apps" / "Mobile TV On" must be allowed in the TV's network settings. An Android TV shows a code instead: type it in the terminal |
| `TV at … not reachable` | The TV is off or in deep standby: `beam tv on` (needs Wake-on-LAN enabled in the TV's network settings, and one successful connection so the MAC is known) |
| `can't find the TV (LGwebOSTV.local)` | Install/start `avahi-daemon`, or run `beam setup <tv-ip>` |
| Pairing prompt times out | Accept it on the TV within 2 minutes; `beam tv pair` asks again |
| The TV can't load a cast video | Your firewall blocks the TV: `beam firewall` (ufw), or allow TCP/UDP 8765 from the TV's IP |
| Video stutters or won't play | `beam cast --transcode <file>`; check `CAST_HWENC` and that `ffmpeg -encoders` lists `hevc_vaapi`/`hevc_nvenc` |
| `gridtype` presses the wrong keys | The app's letter-grid layout changed; open an issue with a screenshot from `beam tv shot` (the layouts live in `.local/share/beam/lggrid.py`) |
| Moonlight disappeared from the TV | Developer Mode expired: re-enable it in the LG Developer app, then set up [the renewal timer](#keeping-lg-developer-mode-alive) |
| Moonlight shows "Offline" | Sunshine isn't running or is blocked: run `beam screen on` again (it restarts the stream), check `journalctl --user -u tv-sunshine`, and allow Sunshine's ports (TCP 47984, 47989, 48010; UDP 47998–48000) if you run a firewall |
| Moonlight opens on its app list instead of the desktop | It isn't paired yet ([step 4 of the setup](#one-time-setup-lg)), or your Moonlight version is too old to accept launch parameters; update it |
| The TV is empty in `extend` | That's an extra screen: move a window or workspace onto the `TV` monitor, or use `beam screen mirror` |
| The TV screen looks blurry or runs at 1080p | `beam screen status` and `hyprctl monitors` show the `TV` mode; a saved monitor profile (hyprmoncfg) for `TV` wins over `TV_SCREEN_MODE`. In Moonlight's settings on the TV, set the resolution to 4K and raise the bitrate |
| A file was "skipped" by `install.sh` | It already exists (maybe managed by another dotfiles tool); remove it or use `--force` |
| The widget says the beam command isn't installed | The plugin is there but the commands aren't on the bar's `PATH`: run `install.sh` (or install the AUR package), check `~/.local/bin` is on your `PATH` at login, then right-click the widget |
| Play/pause on the keyboard went to the TV, not the laptop | The TV had something playing first. Pause it from the TV's player in Omarchy's media widget, or turn off *Media keys control the TV* in the widget's settings |

Still stuck? [Open an issue](https://github.com/eyadsibai/beam-tv/issues/new/choose), or ask in the [discussions](https://github.com/eyadsibai/beam-tv/discussions).

## Contributing

Issues and pull requests are welcome, especially [reports of which TV models work](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml) (Android TV ones most of all), [letter-grid layouts for more apps](https://github.com/eyadsibai/beam-tv/issues/new?template=grid_layout.yml), and more TV brands (Roku and Fire TV are next). Please run the tests and `uvx ruff check .local/bin/{androidtv,cast,dlna,lgtv,samsungtv} .local/share/beam tests` before opening a PR. A change people will notice also updates the README, [the agent skill](skills/beam/SKILL.md) and, if it shows there, [the website](site/index.html), in the same PR. [CONTRIBUTING.md](CONTRIBUTING.md) explains how Beam is put together and how it's tested.

## License

[MIT](LICENSE)
