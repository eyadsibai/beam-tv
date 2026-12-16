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

- **Required:** `python3` ≥ 3.11 and `jq`. Beam uses no Python libraries, so there is nothing to `pip install`
- **Casting:** `ffmpeg`, and `yt-dlp` for web links and YouTube search
- **Building from source:** [Go](https://go.dev/dl/) 1.24 or newer. `install.sh` uses it to build `beam-core`, Beam's Go core, which runs every LG, Samsung, Android, Google Cast and HDMI-CEC TV command, the speakers and `dlna`; without Go, `install.sh` stops and installs nothing. The packages (Homebrew, the AUR, Nix) build or bring it for you
- **Optional:** `avahi` (finds an LG TV by itself; macOS does this with Bonjour), `sunshine` and Moonlight (for `beam screen`), `ufw` (only if you run a firewall; see `beam firewall`), `libcec` (`cec-client`, for [a TV over HDMI-CEC](#a-tv-over-hdmi-cec), Linux only), `adb` (an Android TV's [network debugging](using-beam.md#android-tv-network-debugging-adb), from Android's platform-tools: `sudo pacman -S android-tools` on Arch, `brew install android-platform-tools` on a Mac, `nix profile install nixpkgs#android-tools`, `sudo apt install adb` on Debian and Ubuntu). A Sonos, a Denon/Marantz (HEOS) or a Yamaha MusicCast speaker needs nothing extra: Beam speaks to it itself

Beam and `beam doctor` suggest how to install a missing tool on your system. If Beam can't identify your distribution, it shows the commands it knows for that tool.

The Homebrew formula, the AUR package and the Nix flake install the same required programs. What each one is for:

### What each program is for

| Program | Needed for | Arch (`pacman`) | Homebrew | Nix flake |
|---|---|---|---|---|
| `python3` ≥ 3.11 | every tool but the bash dispatcher | `python` | `python@3.13` | `python3` |
| `go` ≥ 1.24 | building from source: `beam-core`, Beam's Go core (every LG, Samsung, Android, Google Cast and HDMI-CEC TV command, the speakers and `dlna`); the packages build it | `go` (build only) | `go` (build only) | (build only) |
| `jq` | JSON in `beam` | `jq` | `jq` | `jq` |
| `bash` ≥ 4 | `beam` (macOS ships 3.2) | `bash` | `bash` | `bash` |
| `ffmpeg`, `ffprobe` | casting (probing, transcoding, subtitles, thumbnails) | `ffmpeg` | `ffmpeg` | `ffmpeg-headless` |
| `yt-dlp` | casting web links, YouTube search | `yt-dlp` | `yt-dlp` | `yt-dlp` |
| `ip` | finding the local network, and a TV's MAC for Wake-on-LAN (Linux; macOS uses its own `ifconfig` and `arp`) | `iproute2` | built in | `iproute2` |
| `avahi-resolve` | optional: finding an LG TV as `LGwebOSTV.local` | `avahi` | Bonjour, built in | — |
| `cec-client` | optional: [a TV over HDMI-CEC](#a-tv-over-hdmi-cec) (Linux) | `libcec` | — | — |
| `adb` | optional: an Android TV's [network debugging](using-beam.md#android-tv-network-debugging-adb) (installed apps, what's playing) | `android-tools` | `android-platform-tools` | — |
| `sunshine`, `hyprctl`, `pactl` | optional: the TV as a wireless screen (Linux) | `sunshine`, `hyprland` | — | — |
| `ufw` | optional: `beam firewall` | `ufw` | — | — |
| `mpv` | optional: `beam peek`, watching the TV's screen | `mpv` | `mpv` | — |
| `ssh` | optional: `beam devmode fetch` reads LG Developer Mode's token | `openssh` | built in | — |
| `qrencode` | optional: the QR code `beam web` shows | `qrencode` | `qrencode` | — |
| `sonos` (soco-cli) | optional: `beam sonos` commands beyond volume, mute and playback | `soco-cli` | — | — |

The AUR package lists the optional ones as optional dependencies; with Homebrew or Nix, install the ones you want alongside.

On Arch / Omarchy:

```sh
sudo pacman -S --needed python jq ffmpeg yt-dlp avahi go
```

On macOS, [Homebrew](https://brew.sh) installs the required and casting packages for you (see [Install](../README.md#install)). Installing from source instead, `beam` needs a newer bash than the 3.2 macOS ships:

```sh
brew install bash python jq ffmpeg yt-dlp go
```

On a Mac, however you install, the first time Beam casts a video, macOS asks whether `python3` may accept incoming connections: allow it, or the TV can't fetch the file.

## Ubuntu, Debian, Fedora

There's no `.deb` or `.rpm` yet ([#105](https://github.com/eyadsibai/beam-tv/issues/105)). Three routes work today:

- **[Nix](../README.md#with-nix)**: `nix profile install github:eyadsibai/beam-tv` brings everything, casting included. Install Nix first with [its installer](https://nixos.org/download/), and turn on flakes ([Determinate's installer](https://determinate.systems/nix-installer/) does that for you).
- **[Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux)**: `brew install eyadsibai/tap/beam-tv` brings everything too, as on a Mac.
- **From source, with `install.sh`**: below. Your distribution's packages, plus a current [`yt-dlp`](https://github.com/yt-dlp/yt-dlp), which its archive doesn't have (apt's falls behind YouTube's changes). The commands below install it with [`uv`](https://docs.astral.sh/uv/) (Beam itself doesn't need uv; on Ubuntu and Debian it isn't in the archive either), into `~/.local/bin`, for you alone; `uv tool upgrade yt-dlp` updates it.

CI runs the two blocks below, as they are, in fresh `ubuntu:24.04`, `debian:stable` and `fedora:latest` containers on every change (`scripts/distro-check`).

**Ubuntu 24.04 or newer, Debian 13 or newer** (Debian 12: see below the block):

<!-- distro-check: apt -->
```sh
sudo apt update
sudo apt install git curl ca-certificates python3 jq ffmpeg iproute2 golang-go
curl -LsSf https://astral.sh/uv/install.sh | sh     # uv, into ~/.local/bin
. ~/.local/bin/env                                  # puts ~/.local/bin on PATH (or open a new terminal)
uv tool install 'yt-dlp[default]'                   # a current yt-dlp; apt's is too old for YouTube
git clone https://github.com/eyadsibai/beam-tv.git ~/dev/beam-tv
~/dev/beam-tv/install.sh
beam setup
```

Ubuntu 24.04's `golang-go` is Go 1.22; the first build fetches the Go 1.24 toolchain Beam needs by itself (Go's own `GOTOOLCHAIN`), which takes a minute once. Debian 12's `golang-go` is Go 1.19, too old to do that: leave `golang-go` out of the `apt install` line and install Go from [go.dev/dl](https://go.dev/dl/) instead: download the current `linux-amd64` archive (`linux-arm64` on a 64-bit Raspberry Pi OS, `linux-armv6l` on a 32-bit one), then, as go.dev says, `sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf go*.linux-*.tar.gz`, and put `export PATH="/usr/local/go/bin:$PATH"` in your shell's profile, or from `bookworm-backports` (`sudo apt install -t bookworm-backports golang-go`, once backports is in your apt sources). On Ubuntu 22.04 and Debian 11, `python3` is older than the 3.11 Beam needs: use Nix or Homebrew there. If you'd rather not pipe a script into `sh`, install uv with pipx instead: in place of the `curl` and `. ~/.local/bin/env` lines, run `sudo apt install pipx`, `pipx install uv` and `export PATH="$HOME/.local/bin:$PATH"` (pipx puts uv in the same folder, and updates it with `pipx upgrade uv` rather than `uv self update`).

**Fedora:**

<!-- distro-check: dnf -->
```sh
sudo dnf install git python3 jq uv ffmpeg-free iproute golang
uv tool install 'yt-dlp[default]'                   # a current yt-dlp, into ~/.local/bin
git clone https://github.com/eyadsibai/beam-tv.git ~/dev/beam-tv
~/dev/beam-tv/install.sh
beam setup
```

Fedora's own `ffmpeg-free` leaves out some patent-encumbered codecs, HEVC (H.265) among them, so some files won't cast. For the full ffmpeg, turn on [RPM Fusion](https://rpmfusion.org/Configuration) and swap it in:

```sh
sudo dnf install https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm
sudo dnf swap ffmpeg-free ffmpeg --allowerasing
```

Either way:

- **`~/.local/bin` on your `PATH`.** `install.sh` links the commands there. Fedora's, Ubuntu's and Debian's default shell setup add it once the folder exists, so open a new terminal after the first install; the uv installer also adds it to your shell's startup file.
- **YouTube** also wants a JavaScript runtime for yt-dlp: [Deno](https://docs.deno.com/runtime/getting_started/installation/) (`curl -fsSL https://deno.land/install.sh | sh`). Without it, a YouTube link may cast in a lower quality or not at all; other sites and your own files don't need it.
- **Without Omarchy, `install.sh`** links the commands and their tab completion for bash, zsh and fish. It also copies the Omarchy bar plugin into `~/.config/omarchy/plugins`, which nothing reads unless you run Omarchy, and leaves out the Omarchy menu and the bar restart when Omarchy isn't there. Nothing it installs needs Hyprland; only `beam screen` (`tv-screen`) does, with Sunshine.
- **Optional extras** from the [table above](#what-each-program-is-for): on Ubuntu and Debian, `sudo apt install avahi-utils adb cec-utils mpv qrencode`; on Fedora, `sudo dnf install avahi-tools android-tools libcec mpv qrencode`.

## A TV over HDMI-CEC

HDMI-CEC is the channel in the HDMI cable that a TV's own remote uses to control a soundbar or a games console. Beam can use it to control the TV this computer is plugged into, with no network: on Linux only, through libcec's `cec-client`.

1. **A CEC adapter.** Most PC graphics cards don't wire CEC to their HDMI port. What works:
   - [Pulse-Eight's USB-CEC adapter](https://www.pulse-eight.com/p/104/usb-hdmi-cec-adapter), between the computer and the TV (it shows up as `/dev/ttyACM0`).
   - A Raspberry Pi, and other boards whose HDMI port has CEC (`/dev/cec0`).
   - A USB-C or DisplayPort to HDMI adapter that passes CEC through, which Linux shows as `/dev/cec0` too.
2. **libcec**, for `cec-client`: `sudo pacman -S libcec` on Arch, `sudo apt install cec-utils` on Debian and Ubuntu, `pkgs.libcec` on NixOS.
3. **Permission to use the adapter.** `ls -l /dev/cec* /dev/ttyACM*` shows the group that owns it (`video` for `/dev/cec*` on most distributions; `uucp` on Arch or `dialout` on Debian and Ubuntu for the USB adapter). Add yourself to that group, then log out and in again: `sudo usermod -aG <group> $USER` (`beam doctor` prints the command with the right group).
4. **CEC on, in the TV's settings.** Each brand names it its own way: Anynet+ (Samsung), SimpLink (LG), Bravia Sync (Sony), EasyLink (Philips), CEC (Hisense, TCL).

Then `beam setup` offers it, as "HDMI-CEC", next to the TVs on your network, and saves it as `BEAM_TV_<name>="cec auto"` ([Configuration](configuration.md#configuration)). `beam adapters` lists the adapters, and `beam doctor` checks the adapter's permissions.

What works depends on the TV: power, volume and switching the TV to this computer (`beam input`) work on most, the arrows, OK and Back on many. `beam vol 20` sets a level only through a linked Sonos, or an audio system (a soundbar or receiver on the HDMI chain) that reports one, with libcec 7.1.1 or newer; `beam vol up` and `beam vol down` work either way. One program at a time can use the adapter, so Kodi, say, has to let it go.

This is new and hasn't been tried on real hardware yet. [Tell us how it went](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml) with your TV and adapter.

## install.sh

To update: `git pull && ./install.sh`. The commands update with the pull; running `install.sh` again refreshes the plugin and rebuilds `beam-core`. Until it does, `beam` goes on with the `beam-core` it has; when a pull needs a newer one, `beam` says so once and runs what that one can. However Beam was installed, the caster's background service restarts on its own after an update, so a cast never runs on the old version (while something is playing, it waits for the next cast).

- First it builds `beam-core` (Beam's Go core, in `core/`) into the checkout's `.local/bin`, where `beam`, `cast` and `dlna` find it. `beam` runs it for every LG, Samsung, Android, Google Cast and HDMI-CEC TV command and every speaker, and `cast` to send a video over Google Cast, so it's required: without Go 1.24 or newer, or when the build fails, `install.sh` says so and installs nothing. `BEAM_NO_CORE=1` skips the build (for tests), and makes `dlna` use its Python version; `beam` then can't reach an LG, Samsung, Android, Google Cast or HDMI-CEC TV, or a speaker. `beam screen` needs `beam-core` too, also to turn a screen off; without it, stop one by hand: `systemctl --user stop tv-sunshine; hyprctl output remove TV`.
- It **never overwrites** a file that isn't already its own: it skips it and tells you. `./install.sh --force` replaces such files, keeping the old one as `<file>.bak`.
- Running it again removes files that were deleted from the repo.
- `./install.sh --dev` links the plugin's files instead of copying them, so your edits show up on the bar as you save (for working on the plugin).
- `./install.sh --uninstall` removes what it installed, menu entries included. Your settings in `~/.config/beam` are kept.
- `./install.sh --build-only` only builds the Go program into the checkout's `.local/bin`, and touches nothing in your home folder: for a setup (such as home-manager) that links the checkout's files itself, to run after a `git pull`.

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
