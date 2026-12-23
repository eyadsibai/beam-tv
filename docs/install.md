# Installing Beam

The quick way is in the [README](../README.md#install). This page has the details: what Beam needs, tab completion, and moving from `omarchy-tv-remote`.

## What you need

Only the bar widget needs Omarchy. Pick the parts that match your setup:

| You have | What works |
|---|---|
| Any Linux and an LG, Samsung or Android/Google TV on your network | The remote, volume, apps, YouTube, scenes |
| A Chromecast or Nest display | Casting, volume, YouTube (Google Cast) |
| …plus `ffmpeg`, and optional `yt-dlp` for web links | Casting files and links (most smart TVs, and Google Cast devices) |
| …plus Hyprland, Sunshine, and Moonlight on an LG TV (needs LG Developer Mode) or an Android TV | `beam screen extend` and `beam screen mirror` ([setup](wireless-screen.md#the-tv-as-a-wireless-screen)) |
| …plus `adb`, and network debugging on an Android TV | Screenshots, every app on the TV's home screen, what's playing and seeking ([network debugging](using-beam.md#android-tv-network-debugging-adb)) |
| …plus any desktop with MPRIS (GNOME, KDE, Hyprland with playerctl) | Media keys and the desktop's player widget control the TV (`beam mpris`) |
| Linux, and a TV plugged into this computer by HDMI, with a CEC adapter (below) and `libcec` | The TV's power, volume and keys, and switching it to this computer, with no network (HDMI-CEC). No apps, YouTube, typing or casting |
| …plus [Quickshell](https://quickshell.org) (Arch, Omarchy, Nix, or anywhere else it's installed) | The remote and caster windows (`beam remote --window`, `beam cast --window`). A remote for Ubuntu, Debian and Fedora is planned separately ([#162](https://github.com/eyadsibai/beam-tv/issues/162)) |
| An optional Nerd Font on standalone Linux (for example `ttf-jetbrains-mono-nerd` on Arch) | Icon glyphs in the remote and caster windows; Omarchy already includes a suitable font |
| …plus Omarchy (4.6 or newer) | The `eyad.rimokon` bar widget, which opens those windows, and the TV submenu |
| A Mac instead (macOS 13 or newer) | The remote, casting (with hardware encoding), scenes, and the [menu-bar app](omarchy-and-mac.md#on-a-mac-the-menu-bar-app). Not the wireless screen or media keys |

Packages:

- **Required:** the standalone Go executable. FFmpeg is needed for casting. Beam itself requires neither a Python interpreter nor jq.
- **Optional web extraction:** `yt-dlp` for casting web links and listing YouTube search results. `beam youtube search --on-tv` searches directly in the LG TV’s YouTube app.
- **Building from source:** [Go](https://go.dev/dl/) 1.24 or newer. `install.sh` uses it to build the Go executable `beam`; without Go, `install.sh` stops and installs nothing. The packages (Homebrew, the AUR, Nix) build or bring it for you
- **Optional:** `avahi` (finds an LG TV by itself; macOS does this with Bonjour), `sunshine` and Moonlight (for `beam screen`), `ufw` (only if you run a firewall; see `beam firewall`), `libcec` (`cec-client`, for [a TV over HDMI-CEC](#a-tv-over-hdmi-cec), Linux only), `adb` (an Android TV's [network debugging](using-beam.md#android-tv-network-debugging-adb), from Android's platform-tools: `sudo pacman -S android-tools` on Arch, `brew install android-platform-tools` on a Mac, `nix profile install nixpkgs#android-tools`, `sudo apt install adb` on Debian and Ubuntu). A Sonos, a Denon/Marantz (HEOS) or a Yamaha MusicCast speaker needs nothing extra: Beam speaks to it itself

Beam and `beam doctor` suggest how to install a missing tool on your system. If Beam can't identify your distribution, it shows the commands it knows for that tool.

The Homebrew formula, the AUR package and the Nix flake bring Beam and FFmpeg. The Debian and RPM packages recommend FFmpeg and yt-dlp. What each program is for:

### What each program is for

| Program | Needed for | Arch (`pacman`) | Homebrew | Nix flake |
|---|---|---|---|---|
| `go` ≥ 1.24 | building the standalone `beam` executable from source; the packages build it | `go` (build only) | `go` (build only) | (build only) |
| `bash` ≥ 4 | checkout installer only (macOS ships 3.2) | `bash` | `bash` | — |
| `ffmpeg`, `ffprobe` | casting (probing, transcoding, subtitles, thumbnails) | `ffmpeg` | `ffmpeg` | `ffmpeg-headless` |
| `yt-dlp` | optional: casting web links and listing YouTube search results | `yt-dlp` | `yt-dlp` | `yt-dlp` (optional) |
| `ip` | optional: Linux neighbour lookup fallback for Wake-on-LAN | `iproute2` | built in | `iproute2` (optional) |
| `avahi-resolve` | optional: finding an LG TV as `LGwebOSTV.local` | `avahi` | Bonjour, built in | — |
| `cec-client` | optional: [a TV over HDMI-CEC](#a-tv-over-hdmi-cec) (Linux) | `libcec` | — | — |
| `adb` | optional: an Android TV's [network debugging](using-beam.md#android-tv-network-debugging-adb) (installed apps, what's playing) | `android-tools` | `android-platform-tools` | — |
| `sunshine`, `hyprctl`, `pactl` | optional: the TV as a wireless screen (Linux) | `sunshine`, `hyprland` | — | — |
| `ufw` | optional: `beam firewall` | `ufw` | — | — |
| `mpv` | optional: `beam peek`, watching the TV's screen | `mpv` | `mpv` | — |
| `ssh` | optional: `beam devmode fetch` reads LG Developer Mode's token | `openssh` | built in | — |
| `qrencode` | optional: the QR code `beam web` shows | `qrencode` | `qrencode` | — |
| `sonos` (soco-cli) | optional: `beam sonos` commands beyond volume, relative volume, mute, playback, state, play, pause, stop and track (only proven read-only delegated commands when Sonos [volume limits](configuration.md#volume-limits) are configured) | `soco-cli` | — | — |

The AUR package lists the optional ones as optional dependencies; with Homebrew or Nix, install the ones you want alongside. FFmpeg remains a default dependency in Homebrew, AUR and Nix. Some distributions, including Arch, may bring Python through FFmpeg’s other dependencies.

**Updating or rolling back on Omarchy:** When you upgrade from a release whose menu entries use jq, keep jq installed until each affected user has run `beam menu install` as their normal user. This regenerates the persisted TV menu with the new Beam and removes the jq requirement. If you roll back to an older release, reinstall jq (`sudo pacman -S --needed jq`) and run `beam menu install` with that release as your normal user to restore its predicates.

On Arch / Omarchy:

```sh
sudo pacman -S --needed ffmpeg avahi go
```

On macOS, [Homebrew](https://brew.sh) installs the required and casting packages for you (see [Install](../README.md#install)). Installing from source instead, `install.sh` needs a newer Bash than the 3.2 macOS ships:

```sh
brew install bash ffmpeg go
```

On a Mac, allow incoming connections for `beam` when macOS asks so the TV can fetch the file.

## Ubuntu, Debian, Fedora

If you previously installed Beam from source, remove that installation before installing a package. If a sleep timer is set, let it end first, or cancel it (`beam tv off --cancel`) and set it again with the new program: it runs the old one, so it would never turn the TV off. Then remove the old installation using `./install.sh --uninstall` from your saved old checkout. This keeps your settings, keys and state, and removes the source-installed links and menu entries. After installing the native package, check `command -v rimokon` and `command -v beam`: both should resolve under `/usr/bin`, without older links in `~/.local/bin` taking precedence. Keep your configuration and pairing files.

The `.deb` and `.rpm` packages come with v0.13.0; until it is out, use one of the other install routes below. From then on, install them from the [release page](https://github.com/eyadsibai/beam-tv/releases/latest). Download the file for your machine (`rimokon-linux-amd64` for x86-64, `rimokon-linux-arm64` for 64-bit ARM, with the corresponding package suffix) and the release's `SHA256SUMS`. From the download directory, verify the file before installing. Run `rimokon setup` only if this is a new installation:

**Ubuntu or Debian:**

```sh
sha256sum --check --ignore-missing SHA256SUMS && sudo apt install ./rimokon-linux-amd64.deb
rimokon setup
```

**Fedora:**

```sh
sha256sum --check --ignore-missing SHA256SUMS && sudo dnf install ./rimokon-linux-amd64.rpm
rimokon setup
```

The release RPM is unsigned. If Fedora refuses it under its [RPM signature policy](https://fedoraproject.org/wiki/Changes/Enforcing_signature_checking_by_default), verify the checksum again and use `sha256sum --check --ignore-missing SHA256SUMS && sudo rpm -U --nosignature ./rimokon-linux-amd64.rpm`. This installs or updates that file with RPM's digest and dependency checks still enabled. Install any optional media tools separately using DNF.

Use the arm64 filename on an ARM machine. The packages install the standalone Go binary as `/usr/bin/rimokon` (with the `beam` compatibility link), its command aliases, shell completions, agent skill and systemd user services. They list FFmpeg and yt-dlp in package recommends. FFmpeg is required for casting, and yt-dlp is optional for web links and listed YouTube search. They can be omitted from installation on a machine used only as a remote (use `apt install --no-install-recommends` or `dnf install --setopt=install_weak_deps=False`). Ubuntu and Debian frequently offer an older yt-dlp; install a current [standalone yt-dlp release binary](https://github.com/yt-dlp/yt-dlp/releases/latest) for your architecture (the `yt-dlp_linux` or `yt-dlp_linux_aarch64` file) as executable `~/.local/bin/yt-dlp`, and keep it on your PATH. Reinstall the newer binary or update it using `yt-dlp -U` when needed. Beam itself doesn't require Python or jq, including on older Ubuntu or Debian.

**What isn't in them yet:** the remote and caster windows. `rimokon remote --window` and `rimokon cast --window` say so; adding them is [#773](https://github.com/eyadsibai/beam-tv/issues/773). What does work: the remote in the terminal (`rimokon remote`), single commands (`rimokon tv off`), casting (`rimokon cast`), the media keys, and `rimokon web`, a remote in the browser of your computer or phone. The Nix and Homebrew packages (below) have the windows, for a computer with [Quickshell](https://quickshell.org).

The packages install the media keys service and the LG Developer Mode renewal unit without starting or enabling either. On a desktop using systemd user services, enable media keys with `systemctl --user enable --now rimokon-mpris.service` (the old `beam-mpris.service` name still resolves to it). If you copied the service in for an earlier source install, remove that copy first: it would be used instead of the package's, and it runs a program that's no longer there. `rm ~/.config/systemd/user/beam-mpris.service && systemctl --user daemon-reload`. If you use LG Developer Mode, enable the existing renewal timer with `systemctl --user enable --now lgtv-devmode-renew.timer`. Neither service is required for ordinary remote control.

CI installs these packages in fresh Ubuntu 24.04, Debian stable and Fedora latest containers, on both architectures. Package updates use the file from a new release. An apt repository or Fedora COPR is possible future work.

Other install routes:

- **[Nix](../README.md#with-nix)**: `nix profile install github:eyadsibai/beam-tv` brings Beam and FFmpeg. Install Nix first with [its installer](https://nixos.org/download/), and turn on flakes ([Determinate's installer](https://determinate.systems/nix-installer/) does that for you).
- **[Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux)**: `brew install eyadsibai/tap/beam-tv` brings Beam and FFmpeg too, as on a Mac.
- **From source, with `install.sh`**: use your distribution’s packages, as below.

CI also runs the two source-install blocks below, as they are, in fresh `ubuntu:24.04`, `debian:stable` and `fedora:latest` containers on every change (`scripts/distro-check`).

**Ubuntu 24.04 or newer, Debian 13 or newer** (Debian 12: see below the block):

<!-- distro-check: apt -->
```sh
sudo apt update
sudo apt install git curl ca-certificates ffmpeg golang-go
git clone https://github.com/eyadsibai/beam-tv.git ~/dev/beam-tv
~/dev/beam-tv/install.sh
export PATH="$HOME/.local/bin:$PATH"
beam setup
```

Ubuntu 24.04's `golang-go` is Go 1.22; the first build fetches the Go 1.24 toolchain Beam needs by itself (Go's own `GOTOOLCHAIN`), which takes a minute once. Debian 12's `golang-go` is Go 1.19, too old to do that: leave `golang-go` out of the `apt install` line and install Go from [go.dev/dl](https://go.dev/dl/) instead: download the current `linux-amd64` archive (`linux-arm64` on a 64-bit Raspberry Pi OS, `linux-armv6l` on a 32-bit one), then, as go.dev says, `sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf go*.linux-*.tar.gz`, and put `export PATH="/usr/local/go/bin:$PATH"` in your shell's profile, or from `bookworm-backports` (`sudo apt install -t bookworm-backports golang-go`, once backports is in your apt sources).

**Fedora:**

<!-- distro-check: dnf -->
```sh
sudo dnf install git ffmpeg-free golang
git clone https://github.com/eyadsibai/beam-tv.git ~/dev/beam-tv
~/dev/beam-tv/install.sh
export PATH="$HOME/.local/bin:$PATH"
beam setup
```

Fedora's own `ffmpeg-free` leaves out some patent-encumbered codecs, HEVC (H.265) among them, so some files won't cast. For the full ffmpeg, turn on [RPM Fusion](https://rpmfusion.org/Configuration) and swap it in:

```sh
sudo dnf install https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm
sudo dnf swap ffmpeg-free ffmpeg --allowerasing
```

Either way:

- **If you install from source, `~/.local/bin` on your `PATH`.** `install.sh` links the commands there. Fedora's, Ubuntu's and Debian's default shell setup add it once the folder exists, so open a new terminal after the first install.
- **Optional web extraction and listed YouTube search.** Keep yt-dlp current as described above. For a YouTube link processed by yt-dlp, it also needs a JavaScript runtime: [Deno](https://docs.deno.com/runtime/getting_started/installation/) (`curl -fsSL https://deno.land/install.sh | sh`). Without it, a YouTube link may cast in a lower quality or not at all; other sites and your own files don't need it.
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

Then `beam setup` offers it, as "HDMI-CEC", next to the TVs on your network, and saves it as a `[tv.<name>]` table with `kind = "cec"` and `host = "auto"` ([Configuration](configuration.md#configuration)). `beam adapters` lists the adapters, and `beam doctor` checks the adapter's permissions.

What works depends on the TV: power, volume and switching the TV to this computer (`beam input`) work on most, the arrows, OK and Back on many. `beam vol 20` sets a level only through a linked Sonos, or an audio system (a soundbar or receiver on the HDMI chain) that reports one, with libcec 7.1.1 or newer; `beam vol up` and `beam vol down` work either way. One program at a time can use the adapter, so Kodi, say, has to let it go.

This is new and hasn't been tried on real hardware yet. [Tell us how it went](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml) with your TV and adapter.

## install.sh

To update: `git pull && ./install.sh`. This rebuilds the Go executable, refreshes the plugin and updates the checkout links. The caster's background service restarts on its own after an update once it is no longer playing.

- First it builds `beam` into the checkout's `.local/bin`, with links `cast`, `dlna` and `tv-screen`. Without Go 1.24 or newer, or if the build fails, the installer stops before installing anything. Existing checkout links to `.local/bin/beam` continue to work after rebuilding. A checkout managed by home-manager can use `./install.sh --build-only` after pulling, before using the new binary.
- It **never overwrites** a file that isn't already its own: it skips it and tells you. `./install.sh --force` replaces such files, keeping the old one as `<file>.bak`.
- Running it again removes files that were deleted from the repo, including the former `beam-core` link. Use `beam` in any custom scripts or managed links.
- `./install.sh --dev` links the plugin's files instead of copying them, so your edits show up on the bar as you save (for working on the plugin).
- `./install.sh --uninstall` removes what it installed, menu entries included. Your settings in `~/.config/beam` are kept.
- `./install.sh --build-only` only builds the Go program into the checkout's `.local/bin`, and touches nothing in your home folder: for a setup (such as home-manager) that links the checkout's files itself, to run after a `git pull`.

## Tab completion

Every command completes its subcommands, remote keys, and your TV, speaker and scene names on Tab (`beam -t <Tab>`, `beam tv key <Tab>`), in bash, zsh and fish. `beam tv <Tab>` offers the commands of the TV it would talk to. `beam help <Tab>` offers every command topic, plus `all` and `config`.

- **fish** finds the files by itself (Homebrew, the AUR package, or `install.sh`).
- **bash** needs the `bash-completion` package, which most Linux distributions have on. On a Mac, `brew install bash-completion@2` and add the line Homebrew prints to `~/.bash_profile`. Without it, load the file from `~/.bashrc`: `source ~/.local/share/bash-completion/completions/beam` (or `$(brew --prefix)/etc/bash_completion.d/beam` for a Homebrew install).
- **zsh** loads completions through `compinit`. Homebrew's and the AUR package's files are found once it runs. After `install.sh`, add their folder first; in `~/.zshrc`:

  ```sh
  fpath=(~/.local/share/zsh/site-functions $fpath)
  autoload -Uz compinit && compinit
  ```

  (If your `~/.zshrc` already runs `compinit`, as Oh My Zsh does, put the `fpath` line before it.)

## Coming from `omarchy-tv-remote`

The `media` command is now `beam`, and the plugin is `eyad.rimokon` (`omarchy plugin enable eyad.rimokon`); after updating to v0.13.0, run `rimokon --widget-migrate` to move the former `eyad.beam` widget while keeping its place and settings. Old IPC shortcuts remain compatible. Beam no longer imports settings, pairing keys or scenes automatically from the directories used before Beam. If you already have the previous plain `~/.config/beam/config`, run `beam settings migrate` once, or use `beam settings migrate --print` for a managed config. Both modes leave the old file untouched. The normal mode creates TOML. With print mode, review the output and install it as a new `config.toml` at `~/.config/beam/config.toml`, or link a new managed file there. Keep the old `config` in its original form as the backup. If you have already converted a linked plain file using ordinary migration, copy the new TOML file into your dotfiles and remove the regular local TOML file before `home-manager switch`. See [Configuration](configuration.md#upgrading-to-v0110). If you only have the earlier omarchy-tv-remote settings, set up your devices using `beam setup`. The converter will be removed in a later release.
