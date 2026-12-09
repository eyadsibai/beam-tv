# Installing Beam

The quick way is in the [README](../README.md#install). This page has the details: what Beam needs, tab completion, and moving from `omarchy-tv-remote`.

## What you need

Only the bar widget needs Omarchy. Pick the parts that match your setup:

| You have | What works |
|---|---|
| Any Linux and an LG, Samsung or Android/Google TV on your network | The remote, volume, apps, YouTube, scenes |
| A Chromecast or Nest display | Casting, volume, YouTube (Google Cast) |
| …plus `ffmpeg`, and `yt-dlp` for links | Casting files and links (most smart TVs, and Google Cast devices) |
| …plus Hyprland, Sunshine, and Moonlight on an LG TV (needs LG Developer Mode) | `beam screen extend` and `beam screen mirror` ([setup](wireless-screen.md#the-tv-as-a-wireless-screen)) |
| …plus any desktop with MPRIS (GNOME, KDE, Hyprland with playerctl) | Media keys and the desktop's player widget control the TV (`beam mpris`) |
| …plus Omarchy (4.6 or newer) | The `eyad.beam` bar widget, the remote and caster windows, the TV submenu |
| A Mac instead (macOS 13 or newer) | The remote, casting (with hardware encoding), scenes, and the [menu-bar app](omarchy-and-mac.md#on-a-mac-the-menu-bar-app). Not the wireless screen or media keys |

Packages:

- **Required:** `python3` ≥ 3.11, [`uv`](https://docs.astral.sh/uv/) and `jq`. Beam fetches its few Python libraries itself the first time it needs them, so there is nothing to `pip install`
- **Casting:** `ffmpeg`, and `yt-dlp` for web links and YouTube search
- **Optional:** `soco-cli` (`sonos`, for `BEAM_SONOS`), `avahi` (finds an LG TV by itself; macOS does this with Bonjour), `sunshine` and Moonlight (for `beam screen`), `ufw` (only if you run a firewall; see `beam firewall`)

On Arch / Omarchy:

```sh
sudo pacman -S --needed python uv jq ffmpeg yt-dlp avahi
```

On macOS, [Homebrew](https://brew.sh) installs the required and casting packages for you (see [Install](../README.md#install)). Installing from source instead, `beam` needs a newer bash than the 3.2 macOS ships:

```sh
brew install bash python uv jq ffmpeg yt-dlp
```

On a Mac, however you install, the first time Beam casts a video, macOS asks whether `python3` may accept incoming connections: allow it, or the TV can't fetch the file.

## install.sh

To update: `git pull && ./install.sh`. The commands update with the pull; running `install.sh` again refreshes the plugin.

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
