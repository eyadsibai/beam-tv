# Installing Rimokon

The quick way is in the [README](../README.md#install). This page has the details: what Rimokon needs, tab completion, and [moving from Beam](#coming-from-beam).

After installing, try [`rimokon demo`](using-beam.md#try-it-without-a-tv) before setup. It starts a simulated TV and speaker on your computer. The bundled clip plays offline with no extra tools. The optional tools below are for your own devices and media.

## Roku TV or streaming player

The [Roku remote](using-beam.md#roku-tvs-and-players) uses the built-in local control protocol. No extra package or pairing code is needed. Enable **Control by mobile apps** on the Roku if it refuses commands. Tested on the simulator only.

## What you need

Only the bar widget needs Omarchy. Pick the parts that match your setup:

| You have | What works |
|---|---|
| Any Linux and an LG, Samsung or Android/Google TV on your network | The remote, volume, apps, YouTube, scenes |
| A Chromecast or Nest display | Casting, volume, YouTube (Google Cast) |
| …plus `ffmpeg`, and optional `yt-dlp` for web links | Casting files and links (most smart TVs, and Google Cast devices) |
| …plus Hyprland, Sunshine, and Moonlight on an LG TV (needs LG Developer Mode) or an Android TV | `rimokon screen extend` and `rimokon screen mirror` ([setup](wireless-screen.md#the-tv-as-a-wireless-screen)) |
| …plus `adb`, and network debugging on an Android TV | Screenshots, every app on the TV's home screen, what's playing and seeking ([network debugging](using-beam.md#android-tv-network-debugging-adb)) |
| …plus any desktop with MPRIS (GNOME, KDE, Hyprland with playerctl) | Media keys and the desktop's player widget control the TV (`rimokon mpris`) |
| Linux, and a TV plugged into this computer by HDMI, with a CEC adapter (below) and `libcec` | The TV's power, volume and keys, and switching it to this computer, with no network (HDMI-CEC). No apps, YouTube, typing or casting |
| …plus [Quickshell](https://quickshell.org) ([how to get it](#ubuntu-debian-fedora) on Ubuntu, Debian and Fedora) | The remote and caster windows (`rimokon remote --window`, `rimokon cast --window`). A remote app that doesn't need Quickshell is planned ([#162](https://github.com/eyadsibai/rimokon/issues/162)) |
| An optional Nerd Font on standalone Linux (for example `ttf-jetbrains-mono-nerd` on Arch) | Icon glyphs in the remote and caster windows; Omarchy already includes a suitable font |
| …plus Omarchy (4.6 or newer) | The `eyad.rimokon` bar widget, which opens those windows, and the TV submenu |
| A Mac instead (macOS 13 or newer) | The remote, casting (with hardware encoding), scenes, and the [menu-bar app](omarchy-and-mac.md#on-a-mac-the-menu-bar-app). Not the wireless screen or media keys |

Packages:

- **Required:** the standalone Go executable and FFmpeg for casting. Rimokon itself requires neither a Python interpreter nor jq.
- **Optional web extraction:** `yt-dlp` for casting web links and listing YouTube search results. `rimokon youtube search --on-tv` searches directly in the LG TV’s YouTube app.
- **Building from source:** [Go](https://go.dev/dl/) 1.24 or newer. `install.sh` uses it to build the Go executable `rimokon`; without Go, `install.sh` stops and installs nothing. The packages (Homebrew, the AUR, Nix) build or bring it for you
- **Optional:** `avahi` (finds an LG TV by itself; macOS does this with Bonjour), `sunshine` and Moonlight (for `rimokon screen`), `ufw` (only if you run a firewall; see `rimokon firewall`), `libcec` (`cec-client`, for [a TV over HDMI-CEC](#a-tv-over-hdmi-cec), Linux only), `adb` (an Android TV's [network debugging](using-beam.md#android-tv-network-debugging-adb), from Android's platform-tools: `sudo pacman -S android-tools` on Arch, `brew install android-platform-tools` on a Mac, `nix profile install nixpkgs#android-tools`, `sudo apt install adb` on Debian and Ubuntu). A Sonos, a Denon/Marantz (HEOS) or a Yamaha MusicCast speaker needs nothing extra: Rimokon speaks to it itself

Rimokon and `rimokon doctor` suggest how to install a missing tool on your system. If Rimokon can't identify your distribution, it shows the commands it knows for that tool.

The Homebrew formula, the AUR package and the Nix flake bring Rimokon and FFmpeg. The `.deb` and `.rpm` recommend FFmpeg and yt-dlp.

### What each program is for

| Program | Needed for | Arch (`pacman`) | Homebrew | Nix flake |
|---|---|---|---|---|
| `go` ≥ 1.24 | building the standalone `rimokon` executable from source; the packages build it | `go` (build only) | `go` (build only) | (build only) |
| `bash` ≥ 4 | checkout installer only (macOS ships 3.2) | `bash` | `bash` | — |
| `ffmpeg`, `ffprobe` | casting (probing, transcoding, subtitles, thumbnails) | `ffmpeg` | `ffmpeg` | `ffmpeg-headless` |
| FFmpeg with libass | optional: [a full-screen message](using-beam.md#show-a-full-screen-message) on the TV | `ffmpeg` | `ffmpeg-full`, beside `ffmpeg` | `ffmpeg-headless` |
| FFmpeg with `zscale` and `tonemap` | optional: [HDR to SDR when converting video](using-beam.md#hdr-when-casting) | Check `ffmpeg -filters` | Check `ffmpeg -filters` | Check `ffmpeg -filters` |
| `yt-dlp` | optional: casting web links and listing YouTube search results | `yt-dlp` | `yt-dlp` | `yt-dlp` (optional) |
| `pdfinfo`, `pdftoppm` | optional: [presenting](using-beam.md#present-photos-a-pdf-or-slides) a PDF or slides | `poppler` | `poppler` | `poppler-utils` (optional) |
| `soffice` | optional: presenting slides (`.pptx`, `.odp`) | `libreoffice-fresh` | `libreoffice` (a cask) | `libreoffice` (optional) |
| `ip` | optional: Linux neighbour lookup fallback for Wake-on-LAN, and the doctor's check of the route to the TV | `iproute2` | built in | `iproute2` (optional) |
| `avahi-resolve` | optional: finding an LG TV as `LGwebOSTV.local` | `avahi` | Bonjour, built in | — |
| `cec-client` | optional: [a TV over HDMI-CEC](#a-tv-over-hdmi-cec) (Linux) | `libcec` | — | — |
| `adb` | optional: an Android TV's [network debugging](using-beam.md#android-tv-network-debugging-adb) (installed apps, what's playing) | `android-tools` | `android-platform-tools` | — |
| `sunshine`, `hyprctl`, `pactl` | optional: the TV as a wireless screen (Linux) | `sunshine`, `hyprland` | — | — |
| `ufw` | optional: `rimokon firewall` | `ufw` | — | — |
| `mpv` | optional: `rimokon peek`, watching the TV's screen | `mpv` | `mpv` | — |
| `ssh` | optional: `rimokon devmode fetch` reads LG Developer Mode's token, `rimokon devmode install moonlight` installs Moonlight | `openssh` | built in | — |
| `qrencode` | optional: the QR code `rimokon web` shows | `qrencode` | `qrencode` | — |
| `sonos` (soco-cli) | optional: `rimokon sonos` commands beyond volume, relative volume, mute, playback, state, play, pause, stop and track (with [volume limits](configuration.md#volume-limits) for a Sonos, only those that read) | `soco-cli` | — | — |

The AUR package lists the optional ones as optional dependencies; with Homebrew or Nix, install the ones you want alongside. FFmpeg remains a default dependency in Homebrew, AUR and Nix. Some distributions, including Arch, may bring Python through FFmpeg’s other dependencies.

**Updating or rolling back on Omarchy:** When you upgrade from a release whose menu entries use jq, keep jq installed until each affected user has run `rimokon menu install` as their normal user. This writes the TV menu again and removes the jq requirement. If you roll back to an older release, reinstall jq (`sudo pacman -S --needed jq`) and run `rimokon menu install` with that release as your normal user to restore its predicates.

On Arch / Omarchy:

```sh
sudo pacman -S --needed ffmpeg avahi go
```

On macOS, [Homebrew](https://brew.sh) installs the required and casting packages for you (see [Install](../README.md#install)). Installing from source instead, `install.sh` needs a newer Bash than the 3.2 macOS ships:

```sh
brew install bash ffmpeg go
```

On a Mac, allow incoming connections for `rimokon` when macOS asks so the TV can fetch the file.

## Verify a download

Starting with **v0.14.0**, you can check which GitHub workflow produced a download before installing it. Each binary, package and Mac ZIP has a GitHub attestation. The checksum file has its own attestation too. For earlier releases, use the checksums published with that release.

Download the file and `SHA256SUMS` from the same [release](https://github.com/eyadsibai/rimokon/releases). In that folder, use a recent, signed-in GitHub CLI (`gh`). Set `tag` to the exact release and `file` to the original filename. For example, on Ubuntu or Debian:

```sh
tag=v0.14.0
file=rimokon-linux-amd64.deb
repo=eyadsibai/rimokon
verify() {
  gh attestation verify "$1" --repo "$repo" \
    --cert-identity "https://github.com/$repo/.github/workflows/release.yml@refs/tags/$tag" \
    --cert-oidc-issuer https://token.actions.githubusercontent.com \
    --source-ref "refs/tags/$tag" --predicate-type https://slsa.dev/provenance/v1 \
    --deny-self-hosted-runners
}
verify SHA256SUMS && verify "$file" &&
  entry=$(awk -v file="$file" '$2 == file {print; n++} END {if (n != 1) exit 1}' SHA256SUMS) &&
  if command -v shasum >/dev/null; then printf '%s\n' "$entry" | shasum -a 256 -c -
  else printf '%s\n' "$entry" | sha256sum -c -; fi
```

Install only if both attestations verify and the last line says `OK`. If you have the full commit SHA from an independent trusted source, add `--source-digest "$sha" --signer-digest "$sha"` to the `gh` command with `sha` set to that commit.

## Ubuntu, Debian, Fedora

Since v0.13.0, Rimokon has a `.deb` and an `.rpm`. Download the one for your computer and the file `SHA256SUMS` from the [release page](https://github.com/eyadsibai/rimokon/releases/latest): `rimokon-linux-amd64` is for 64-bit Intel and AMD, `rimokon-linux-arm64` for 64-bit ARM. Then, in the download folder (for ARM, write `arm64` instead of `amd64`, both times):

**Ubuntu or Debian:**

```sh
grep ' rimokon-linux-amd64\.deb$' SHA256SUMS | sha256sum --check && sudo apt install ./rimokon-linux-amd64.deb
rimokon setup
```

**Fedora:**

```sh
grep ' rimokon-linux-amd64\.rpm$' SHA256SUMS | sha256sum --check && sudo dnf install ./rimokon-linux-amd64.rpm
rimokon setup
```

The `.rpm` isn't signed. If Fedora refuses it for that ([its signature policy](https://fedoraproject.org/wiki/Changes/Enforcing_signature_checking_by_default)), check the sum again and install it with `grep ' rimokon-linux-amd64\.rpm$' SHA256SUMS | sha256sum --check && sudo rpm -U --nosignature ./rimokon-linux-amd64.rpm`. Install the media tools separately then.

**Did you install from source before?** Take that out first:

1. If a sleep timer is set, let it end, or cancel it with `beam tv off --cancel` and set it again afterwards. It runs the old program, so without it the TV wouldn't turn off.
2. Run `./install.sh --uninstall` in your old checkout. It removes the links and menu entries, and keeps your settings, keys and state.
3. If you copied our services into `~/.config/systemd/user/` yourself, turn off the ones you used: `systemctl --user disable --now beam-mpris.service` (or `rimokon-mpris.service`) for the media keys, `systemctl --user disable --now lgtv-devmode-renew.timer` for LG's Developer Mode.
4. Save any changes you made to those copies, then remove them, or they'd be used instead of the package's: `rm -f ~/.config/systemd/user/{beam-mpris,rimokon-mpris}.service ~/.config/systemd/user/lgtv-devmode-renew.{service,timer} && systemctl --user daemon-reload`.
5. Install the package. `command -v rimokon` and `command -v beam` should both answer with `/usr/bin`. If they say `~/.local/bin`, an old link is still there.
6. Turn on the services you used again: `systemctl --user enable --now rimokon-mpris.service`, and for LG's Developer Mode `systemctl --user enable --now lgtv-devmode-renew.timer`.

**What's in them:** the program, tab completion, the agent skill and two user services, which are off until you turn them on: the media keys (`systemctl --user enable --now rimokon-mpris.service`) and the renewal of LG's Developer Mode (`systemctl --user enable --now lgtv-devmode-renew.timer`).

**The remote and caster windows** (`rimokon remote --window` and `rimokon cast --window`) are in the packages since v0.14.0. They need [Quickshell](https://quickshell.org) and a font for their icons, which you install yourself:

| System | How to get them |
|---|---|
| Fedora | `sudo dnf install quickshell cascadia-mono-nf-fonts` |
| Debian 13 | Turn on [Debian's backports](https://backports.debian.org/Instructions/), then `sudo apt install -t trixie-backports quickshell qml6-module-qtquick-controls qml6-module-qtquick-layouts`, and the font below |
| Ubuntu 26.04 | `sudo add-apt-repository ppa:avengemedia/danklinux`, then `sudo apt install quickshell qml6-module-qtquick-controls qml6-module-qtquick-layouts`, and the font below. The archive isn't Ubuntu's: it's the one [Quickshell's own guide](https://quickshell.org/docs/v0.3.2/guide/install-setup/) names. It stays on for later updates too; to take it off again: `sudo add-apt-repository --remove ppa:avengemedia/danklinux` |
| Ubuntu 24.04 | There's no package of Quickshell for it |

The font, on Debian and Ubuntu: download [NerdFontsSymbolsOnly.tar.xz](https://github.com/ryanoasis/nerd-fonts/releases/latest/download/NerdFontsSymbolsOnly.tar.xz) and unpack it into `~/.local/share/fonts`. Without it, the windows show empty boxes in place of the icons. If no window opens although Quickshell is there, the two Qt modules (`qml6-module-…`) are missing.

Once Quickshell is there, your desktop also shows Rimokon among its apps. Without it you still have the remote in the terminal (`rimokon remote`), casting (`rimokon cast`) and `rimokon web`, a remote in the browser of your computer or phone.

**FFmpeg and yt-dlp** come along as recommended packages. FFmpeg is needed for casting, and yt-dlp for web links and for listing YouTube search results. On a Fedora that hasn't been updated for a while, FFmpeg can stay out without a word: run `sudo dnf upgrade` before you install Rimokon, or `sudo dnf install ffmpeg-free` afterwards. To install without the two: `sudo apt install --no-install-recommends ./rimokon-linux-amd64.deb`, or `sudo dnf install --setopt=install_weak_deps=False ./rimokon-linux-amd64.rpm`. Ubuntu's and Debian's yt-dlp is often too old. If web links fail, put a [current one](https://github.com/yt-dlp/yt-dlp/releases/latest) (`yt-dlp_linux`, or `yt-dlp_linux_aarch64`) at `~/.local/bin/yt-dlp`, make it executable, and update it with `yt-dlp -U`.

**To update,** install the file of the new release the same way. CI tries both packages in fresh Ubuntu 24.04, Debian stable and Fedora containers, on both kinds of computer.

There are three other ways:

- **[Nix](../README.md#with-nix)**: `nix profile install github:eyadsibai/rimokon` brings Rimokon and FFmpeg. Install Nix first with [its installer](https://nixos.org/download/), and turn on flakes ([Determinate's installer](https://determinate.systems/nix-installer/) does that for you).
- **[Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux)**: `brew install eyadsibai/tap/rimokon` brings Rimokon and FFmpeg too, as on a Mac.
- **From source, with `install.sh`**: use your distribution’s packages, as below.

CI also runs the two source-install blocks below, as they are, in fresh `ubuntu:24.04`, `debian:stable` and `fedora:latest` containers on every change (`scripts/distro-check`).

**Ubuntu 24.04 or newer, Debian 13 or newer** (Debian 12: see below the block):

<!-- distro-check: apt -->
```sh
sudo apt update
sudo apt install git curl ca-certificates ffmpeg golang-go
git clone https://github.com/eyadsibai/rimokon.git ~/dev/rimokon
~/dev/rimokon/install.sh
export PATH="$HOME/.local/bin:$PATH"
rimokon setup
```

Ubuntu 24.04's `golang-go` is Go 1.22; the first build fetches the Go 1.24 toolchain Rimokon needs by itself (Go's own `GOTOOLCHAIN`), which takes a minute once. Debian 12's `golang-go` is Go 1.19, too old to do that: leave `golang-go` out of the `apt install` line and install Go from [go.dev/dl](https://go.dev/dl/) instead: download the current `linux-amd64` archive (`linux-arm64` on a 64-bit Raspberry Pi OS, `linux-armv6l` on a 32-bit one), then, as go.dev says, `sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf go*.linux-*.tar.gz`, and put `export PATH="/usr/local/go/bin:$PATH"` in your shell's profile, or from `bookworm-backports` (`sudo apt install -t bookworm-backports golang-go`, once backports is in your apt sources).

**Fedora:**

<!-- distro-check: dnf -->
```sh
sudo dnf install git ffmpeg-free golang
git clone https://github.com/eyadsibai/rimokon.git ~/dev/rimokon
~/dev/rimokon/install.sh
export PATH="$HOME/.local/bin:$PATH"
rimokon setup
```

Fedora's own `ffmpeg-free` leaves out some patent-encumbered codecs, HEVC (H.265) among them, so some files won't cast. For the full ffmpeg, turn on [RPM Fusion](https://rpmfusion.org/Configuration) and swap it in:

```sh
sudo dnf install https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm
sudo dnf swap ffmpeg-free ffmpeg --allowerasing
```

Either way:

- **From source, `~/.local/bin` on your `PATH`.** `install.sh` links the commands there. Fedora's, Ubuntu's and Debian's default shell setup add it once the folder exists, so open a new terminal after the first install.
- **Optional web extraction and listed YouTube search.** Install a current [yt-dlp](https://github.com/yt-dlp/yt-dlp#installation) if you want these features. Arch and Homebrew offer `yt-dlp` separately. For a YouTube link processed by yt-dlp, it also needs a JavaScript runtime: [Deno](https://docs.deno.com/runtime/getting_started/installation/) (`curl -fsSL https://deno.land/install.sh | sh`). Without it, a YouTube link may cast in a lower quality or not at all; other sites and your own files don't need it.
- **Without Omarchy, `install.sh`** links the commands and their tab completion for bash, zsh and fish. It also copies the Omarchy bar plugin into `~/.config/omarchy/plugins`, which nothing reads unless you run Omarchy, and leaves out the Omarchy menu and the bar restart when Omarchy isn't there. Nothing it installs needs Hyprland; only `rimokon screen` (`tv-screen`) does, with Sunshine.
- **Optional extras** from the [table above](#what-each-program-is-for): on Ubuntu and Debian, `sudo apt install avahi-utils adb cec-utils mpv qrencode`; on Fedora, `sudo dnf install avahi-tools android-tools libcec mpv qrencode`.

## A TV over HDMI-CEC

HDMI-CEC is the channel in the HDMI cable that a TV's own remote uses to control a soundbar or a games console. Rimokon can use it to control the TV this computer is plugged into, with no network: on Linux only, through libcec's `cec-client`.

1. **A CEC adapter.** Most PC graphics cards don't wire CEC to their HDMI port. What works:
   - [Pulse-Eight's USB-CEC adapter](https://www.pulse-eight.com/p/104/usb-hdmi-cec-adapter), between the computer and the TV (it shows up as `/dev/ttyACM0`).
   - A Raspberry Pi, and other boards whose HDMI port has CEC (`/dev/cec0`).
   - A USB-C or DisplayPort to HDMI adapter that passes CEC through, which Linux shows as `/dev/cec0` too.
2. **libcec**, for `cec-client`: `sudo pacman -S libcec` on Arch, `sudo apt install cec-utils` on Debian and Ubuntu, `pkgs.libcec` on NixOS.
3. **Permission to use the adapter.** `ls -l /dev/cec* /dev/ttyACM*` shows the group that owns it (`video` for `/dev/cec*` on most distributions; `uucp` on Arch or `dialout` on Debian and Ubuntu for the USB adapter). Add yourself to that group, then log out and in again: `sudo usermod -aG <group> $USER` (`rimokon doctor` prints the command with the right group).
4. **CEC on, in the TV's settings.** Each brand names it its own way: Anynet+ (Samsung), SimpLink (LG), Bravia Sync (Sony), EasyLink (Philips), CEC (Hisense, TCL).

Then `rimokon setup` offers it, as "HDMI-CEC", next to the TVs on your network, and saves it as a `[tv.<name>]` table with `kind = "cec"` and `host = "auto"` ([Configuration](configuration.md#configuration)). `rimokon adapters` lists the adapters, and `rimokon doctor` checks the adapter's permissions.

What works depends on the TV: power, volume and switching the TV to this computer (`rimokon input`) work on most, the arrows, OK and Back on many. `rimokon vol 20` sets a level only through a linked Sonos, or an audio system (a soundbar or receiver on the HDMI chain) that reports one, with libcec 7.1.1 or newer; `rimokon vol up` and `rimokon vol down` work either way. One program at a time can use the adapter, so Kodi, say, has to let it go.

This is new and hasn't been tried on real hardware yet. [Tell us how it went](https://github.com/eyadsibai/rimokon/issues/new?template=tv_report.yml) with your TV and adapter.

## install.sh

To update: `git pull && ./install.sh`. This rebuilds the Go executable, refreshes the plugin and updates the checkout links. The caster's background service restarts on its own after an update once it is no longer playing.

- First it builds the program into the checkout's `.local/bin`, with links `rimokon`, `cast`, `dlna` and `tv-screen`. Without Go 1.24 or newer, or if the build fails, the installer stops before installing anything. Links you made to the checkout's `.local/bin/beam` continue to work after rebuilding. A checkout managed by home-manager can use `./install.sh --build-only` after pulling, before using the new binary.
- It **never overwrites** a file that isn't already its own: it skips it and tells you. `./install.sh --force` replaces such files, keeping the old one as `<file>.bak`.
- Running it again removes files that were deleted from the repo. Use `rimokon` in your own scripts and links.
- `./install.sh --dev` links the plugin's files instead of copying them, so your edits show up on the bar as you save (for working on the plugin).
- `./install.sh --build-only` only builds the Go program into the checkout's `.local/bin`, and touches nothing in your home folder: for a setup (such as home-manager) that links the checkout's files itself, to run after a `git pull`.
- `./install.sh --uninstall` disarms saved schedules and stops the timer owned by this installation. It removes the files and menu entries it installed and keeps your settings in `~/.config/rimokon`.

## Removing Rimokon

Before removing a **Linux package**, run `rimokon schedule list` as the user who enabled the schedules. Run `rimokon schedule disable ID` or `rimokon schedule remove ID` for each one. Disabling the last active schedule stops the timer.

If the **checkout uninstaller** warns that it could not disarm the timer, check that the timer belongs to this installation. If another settings profile owns it, stop it from that profile. For your own timer, stop it before disabling it so systemd still has its unit file when it stops.

```sh
systemctl --user stop rimokon-schedule.timer && systemctl --user disable rimokon-schedule.timer
```

Review the saved schedules before reinstalling.

| Installed with | Remove it with |
|---|---|
| Homebrew | `brew uninstall --formula rimokon`, and the menu-bar app with `brew uninstall --cask rimokon` |
| The AUR | `yay -R rimokon-bin` (or `rimokon`) |
| The `.deb` | `sudo apt remove rimokon` |
| The `.rpm` | `sudo dnf remove rimokon` |
| Nix | `nix profile remove rimokon` |
| `install.sh` | `./install.sh --uninstall` in your checkout |

Your settings and pairings stay, so a later install finds them again.

## Tab completion

Every command completes its subcommands, remote keys, and your TV, speaker and scene names on Tab (`rimokon -t <Tab>`, `rimokon tv key <Tab>`), in bash, zsh and fish. `rimokon tv <Tab>` offers the commands of the TV it would talk to. `rimokon help <Tab>` offers every command topic, plus `all` and `config`.

- **fish** finds the files by itself (Homebrew, the AUR package, or `install.sh`).
- **bash** needs the `bash-completion` package, which most Linux distributions have on. On a Mac, `brew install bash-completion@2` and add the line Homebrew prints to `~/.bash_profile`. Without it, load the file from `~/.bashrc`: `source ~/.local/share/bash-completion/completions/beam` (or `$(brew --prefix)/etc/bash_completion.d/beam` for a Homebrew install).
- **zsh** loads completions through `compinit`. Homebrew's and the AUR package's files are found once it runs. After `install.sh`, add their folder first; in `~/.zshrc`:

  ```sh
  fpath=(~/.local/share/zsh/site-functions $fpath)
  autoload -Uz compinit && compinit
  ```

  (If your `~/.zshrc` already runs `compinit`, as Oh My Zsh does, put the `fpath` line before it.)

## Coming from Beam

Beam is now called Rimokon. It's the same program: your TVs stay paired, and your settings and scenes keep working. The `beam` command still works too, and reminds you of the new name. Update it the way you installed it:

- **The AUR:** update as you always do. The `beam-tv-bin` and `beam-tv` packages go on getting every release, now with the `rimokon` command too. To move to the new name whenever you like: `yay -S rimokon-bin` (or `rimokon`, to build it from source). Type `y` when it asks to remove the old package: just pressing Enter means no.
- **Homebrew:**

  ```sh
  brew update
  brew trust eyadsibai/tap
  brew upgrade
  ```

  Newer versions of Homebrew skip packages from a tap you haven't trusted, and don't tell you: without the second line you may stay on v0.12.0. You need it only once. It lets Homebrew use the package files from Rimokon's tap. From v0.14.0 on, `rimokon doctor` says so when the tap isn't trusted. The `beam-tv` formula and the `beam` cask go on getting updates. To move to the new names, with your settings and TVs as they are:

  ```sh
  brew uninstall --formula --force beam-tv
  brew install --formula eyadsibai/tap/rimokon
  ```

  With the menu-bar app, run these four instead:

  ```sh
  brew uninstall --cask beam
  brew uninstall --formula --force beam-tv
  brew install --formula eyadsibai/tap/rimokon
  brew install --cask eyadsibai/tap/rimokon
  ```

- **Nix:** `nix profile remove beam-tv`, then `nix profile install github:eyadsibai/rimokon`. In your own flake, change the input's address to that one.
- **`install.sh`:** in your checkout, run `git remote set-url origin https://github.com/eyadsibai/rimokon.git`, then `git pull && ./install.sh`.
- **The Omarchy bar widget:** it has a new home, so an update alone doesn't move you. Update Rimokon first, then run `omarchy plugin update eyad.beam`, open the widget's panel, and run the command it shows. Your widget keeps its place and settings.
- **If the Mac app starts at login:** remove Beam in System Settings > General > Login Items, and add Rimokon. The Mac keeps the old entry, which no longer opens anything.

When you like, run `rimokon settings move` once to give your settings folder the new name too. [What it does, and what else has a new name](configuration.md#the-new-name-rimokon).

A few old names stay on purpose, so that nothing has to be set up again. On a Samsung TV, for example, the list of allowed devices still says "Beam".

## Coming from `omarchy-tv-remote`

That was the name before Beam. Its `media` command is now `rimokon`, and its plugin is `eyad.rimokon`. Rimokon doesn't read that program's settings, pairing keys or scenes: set up your TVs again with `rimokon setup`.

If you have a settings file called `config` from Beam v0.10 or older, convert it once with `rimokon settings migrate`. If your dotfiles manage that file, use `rimokon settings migrate --print` instead: check what it prints, and save it as a new `config.toml` at `~/.config/rimokon/config.toml`, or link one there. Either way your old `config` isn't touched, so keep it as a backup. [All the steps](configuration.md#upgrading-to-v0110). A later release will remove this converter.
