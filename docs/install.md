# Installing Beam

The quick way is in the [README](../README.md#install). This page has the details: what Beam needs, tab completion, and moving from `omarchy-tv-remote`.

## What you need

Only the bar widget needs Omarchy. Pick the parts that match your setup:

| You have | What works |
|---|---|
| Any Linux and an LG, Samsung or Android/Google TV on your network | The remote, volume, apps, YouTube, scenes |
| A Chromecast or Nest display | Casting, volume, YouTube (Google Cast) |
| …plus `ffmpeg`, and `yt-dlp` for links | Casting files and links (most smart TVs, and Google Cast devices) |
| …plus Hyprland, Sunshine, and Moonlight on an LG TV (needs LG Developer Mode) or an Android TV | `beam screen extend` and `beam screen mirror` ([setup](wireless-screen.md#the-tv-as-a-wireless-screen)) |
| …plus `adb`, and network debugging on an Android TV | Screenshots, every app on the TV's home screen, what's playing and seeking ([network debugging](using-beam.md#android-tv-network-debugging-adb)) |
| …plus any desktop with MPRIS (GNOME, KDE, Hyprland with playerctl) | Media keys and the desktop's player widget control the TV (`beam mpris`) |
| Linux, and a TV plugged into this computer by HDMI, with a CEC adapter (below) and `libcec` | The TV's power, volume and keys, and switching it to this computer, with no network (HDMI-CEC). No apps, YouTube, typing or casting |
| …plus Omarchy (4.6 or newer) | The `eyad.beam` bar widget, the remote and caster windows, the TV submenu |
| A Mac instead (macOS 13 or newer) | The remote, casting (with hardware encoding), scenes, and the [menu-bar app](omarchy-and-mac.md#on-a-mac-the-menu-bar-app). Not the wireless screen or media keys |

Packages:

- **Required:** `python3` ≥ 3.11, [`uv`](https://docs.astral.sh/uv/) and `jq`. Beam fetches its few Python libraries itself the first time it needs them, at the versions locked in the repo (the `.lock` file beside each tool), so there is nothing to `pip install`
- **Casting:** `ffmpeg`, and `yt-dlp` for web links and YouTube search
- **Building from source:** [Go](https://go.dev/dl/) 1.24 or newer, optional. `install.sh` uses it to build `beam-core`, the faster Go version of `dlna`; without Go (and no `beam-core` built before), `dlna` runs its Python version. The packages (Homebrew, the AUR, Nix) build it for you
- **Optional:** `avahi` (finds an LG TV by itself; macOS does this with Bonjour), `sunshine` and Moonlight (for `beam screen`), `ufw` (only if you run a firewall; see `beam firewall`), `libcec` (`cec-client`, for [a TV over HDMI-CEC](#a-tv-over-hdmi-cec), Linux only), `adb` (an Android TV's [network debugging](using-beam.md#android-tv-network-debugging-adb), from Android's platform-tools: `sudo pacman -S android-tools` on Arch, `brew install android-platform-tools` on a Mac, `nix profile install nixpkgs#android-tools`, `sudo apt install adb` on Debian and Ubuntu). A Sonos needs nothing extra: Beam speaks to it itself

The Homebrew formula, the AUR package and the Nix flake install the same required programs. What each one is for:

### What each program is for

| Program | Needed for | Arch (`pacman`) | Homebrew | Nix flake |
|---|---|---|---|---|
| `python3` ≥ 3.11 | every tool but the bash dispatcher | `python` | `python@3.13` | `python3` |
| `go` ≥ 1.24 | optional, building from source: `beam-core`, the faster Go `dlna` (the packages build it) | `go` (build only) | `go` (build only) | (build only) |
| `uv` | runs `lgtv`, `samsungtv`, `androidtv` and `beam mpris`, and installs their locked Python libraries on first use | `uv` | `uv` | `uv` |
| `jq` | JSON in `beam` and `tv-screen` | `jq` | `jq` | `jq` |
| `bash` ≥ 4 | `beam` (macOS ships 3.2) | `bash` | `bash` | `bash` |
| `ffmpeg`, `ffprobe` | casting (probing, transcoding, subtitles, thumbnails) | `ffmpeg` | `ffmpeg` | `ffmpeg-headless` |
| `yt-dlp` | casting web links, YouTube search | `yt-dlp` | `yt-dlp` | `yt-dlp` |
| `ip` | finding the local network, and a TV's MAC for Wake-on-LAN (Linux; macOS uses its own `ifconfig` and `arp`) | `iproute2` | built in | `iproute2` |
| `avahi-resolve` | optional: finding an LG TV as `LGwebOSTV.local` | `avahi` | Bonjour, built in | — |
| `cec-client` | optional: [a TV over HDMI-CEC](#a-tv-over-hdmi-cec) (Linux) | `libcec` | — | — |
| `adb` | optional: an Android TV's [network debugging](using-beam.md#android-tv-network-debugging-adb) (installed apps, what's playing) | `android-tools` | `android-platform-tools` | — |
| `sunshine`, `hyprctl`, `pactl` | optional: the TV as a wireless screen (Linux) | `sunshine`, `hyprland` | — | — |
| `ufw` | optional: `beam firewall` | `ufw` | — | — |
| `mpv` | optional: `lgtv peek`, watching the TV's screen | `mpv` | `mpv` | — |
| `ssh` | optional: `lgtv devmode` reads LG Developer Mode's token | `openssh` | built in | — |
| `qrencode` | optional: the QR code `beam web` shows | `qrencode` | `qrencode` | — |
| `sonos` (soco-cli) | optional: `beam sonos` commands beyond volume, mute and playback | `soco-cli` | — | — |

The AUR package lists the optional ones as optional dependencies; with Homebrew or Nix, install the ones you want alongside.

On Arch / Omarchy:

```sh
sudo pacman -S --needed python uv jq ffmpeg yt-dlp avahi go
```

On macOS, [Homebrew](https://brew.sh) installs the required and casting packages for you (see [Install](../README.md#install)). Installing from source instead, `beam` needs a newer bash than the 3.2 macOS ships:

```sh
brew install bash python uv jq ffmpeg yt-dlp go
```

On a Mac, however you install, the first time Beam casts a video, macOS asks whether `python3` may accept incoming connections: allow it, or the TV can't fetch the file.

## A TV over HDMI-CEC

HDMI-CEC is the channel in the HDMI cable that a TV's own remote uses to control a soundbar or a games console. Beam can use it to control the TV this computer is plugged into, with no network: on Linux only, through libcec's `cec-client`.

1. **A CEC adapter.** Most PC graphics cards don't wire CEC to their HDMI port. What works:
   - [Pulse-Eight's USB-CEC adapter](https://www.pulse-eight.com/p/104/usb-hdmi-cec-adapter), between the computer and the TV (it shows up as `/dev/ttyACM0`).
   - A Raspberry Pi, and other boards whose HDMI port has CEC (`/dev/cec0`).
   - A USB-C or DisplayPort to HDMI adapter that passes CEC through, which Linux shows as `/dev/cec0` too.
2. **libcec**, for `cec-client`: `sudo pacman -S libcec` on Arch, `sudo apt install cec-utils` on Debian and Ubuntu, `pkgs.libcec` on NixOS.
3. **Permission to use the adapter.** `ls -l /dev/cec* /dev/ttyACM*` shows the group that owns it (`video` for `/dev/cec*` on most distributions; `uucp` on Arch or `dialout` on Debian and Ubuntu for the USB adapter). Add yourself to that group, then log out and in again: `sudo usermod -aG <group> $USER` (`beam doctor` prints the command with the right group).
4. **CEC on, in the TV's settings.** Each brand names it its own way: Anynet+ (Samsung), SimpLink (LG), Bravia Sync (Sony), EasyLink (Philips), CEC (Hisense, TCL).

Then `beam setup` offers it, as "HDMI-CEC", next to the TVs on your network, and saves it as `BEAM_TV_<name>="cec auto"` ([Configuration](configuration.md#configuration)). `cectv find` lists the adapters, and `beam doctor` checks the adapter's permissions.

What works depends on the TV: power, volume and switching the TV to this computer (`beam tv input`) work on most, the arrows, OK and Back on many. `beam vol 20` sets a level only through a linked Sonos, or an audio system (a soundbar or receiver on the HDMI chain) that reports one, with libcec 7.1.1 or newer; `beam vol up` and `beam vol down` work either way. One program at a time can use the adapter, so Kodi, say, has to let it go.

This is new and hasn't been tried on real hardware yet. [Tell us how it went](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml) with your TV and adapter.

## install.sh

To update: `git pull && ./install.sh`. The commands update with the pull; running `install.sh` again refreshes the plugin and rebuilds `beam-core` (if that build fails, it removes the old one and `dlna` runs its Python version). However Beam was installed, the caster's background service restarts on its own after an update, so a cast never runs on the old version (while something is playing, it waits for the next cast).

- With Go installed, it builds `beam-core` (Beam's Go core, in `core/`) into the checkout's `.local/bin`, where `dlna` finds it. Without Go it says so, and `dlna` runs its Python version, unless a `beam-core` built earlier is still there: that one stays, so remove it (`.local/bin/beam-core`) or set `BEAM_NO_CORE=1` to use Python. `BEAM_NO_CORE=1` skips the build, and makes `dlna` use Python even when `beam-core` is there.
- It **never overwrites** a file that isn't already its own: it skips it and tells you. `./install.sh --force` replaces such files, keeping the old one as `<file>.bak`.
- Running it again removes files that were deleted from the repo.
- `./install.sh --dev` links the plugin's files instead of copying them, so your edits show up on the bar as you save (for working on the plugin).
- `./install.sh --uninstall` removes what it installed, menu entries included. Your settings in `~/.config/beam` are kept.

## Tab completion

Every command completes its subcommands, remote keys, and your TV, speaker and scene names on Tab (`beam -t <Tab>`, `beam tv key <Tab>`), in bash, zsh and fish. `beam tv <Tab>` offers the commands of the TV it would talk to.

- **fish** finds the files by itself (Homebrew, the AUR package, or `install.sh`).
- **bash** needs the `bash-completion` package, which most Linux distributions have on. On a Mac, `brew install bash-completion@2` and add the line Homebrew prints to `~/.bash_profile`. Without it, load the file from `~/.bashrc`: `source ~/.local/share/bash-completion/completions/beam` (or `$(brew --prefix)/etc/bash_completion.d/beam` for a Homebrew install).
- **zsh** loads completions through `compinit`. Homebrew's and the AUR package's files are found once it runs. After `install.sh`, add their folder first; in `~/.zshrc`:

  ```sh
  fpath=(~/.local/share/zsh/site-functions $fpath)
  autoload -Uz compinit && compinit
  ```

  (If your `~/.zshrc` already runs `compinit`, as Oh My Zsh does, put the `fpath` line before it.)

## Coming from `omarchy-tv-remote`

The first `beam` command copies your settings, pairing keys and scenes from `~/.config/media`, `~/.config/lgtv` and `~/.config/samsungtv` into `~/.config/beam` (your TV is named after its kind, e.g. `lg`, and your Sonos `sonos`). The `media` command is now `beam`, and the plugin is `eyad.beam` (`omarchy plugin enable eyad.beam`).
