<p align="center">
  <img src="assets/logo.svg" width="112" alt="Beam logo: a beam of light landing on a TV screen">
</p>

<h1 align="center">Beam</h1>

<p align="center">
  <b>Your computer is the remote.</b><br>
  Control all the TVs and speakers at home from Linux or macOS.<br>
  Cast a film to one TV or to every TV, with subtitles. Start movie night with one command.
</p>

<p align="center">
  <a href="https://eyadsibai.github.io/beam-tv/#demo"><b>Try the demo</b></a> ·
  <a href="#will-it-work-with-my-tv">Will it work with my TV?</a> ·
  <a href="#install">Install</a> ·
  <a href="#first-run">First run</a> ·
  <a href="#what-it-does">What it does</a> ·
  <a href="#learn-more">Guides</a>
</p>

<p align="center">
  <a href="https://github.com/eyadsibai/beam-tv/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/eyadsibai/beam-tv/ci.yml?branch=main&label=CI&labelColor=15120F" alt="CI status"></a>
  <a href="https://github.com/eyadsibai/beam-tv/releases"><img src="https://img.shields.io/github/v/release/eyadsibai/beam-tv?label=release&labelColor=15120F&color=FCBA43" alt="Latest release"></a>
  <img src="https://img.shields.io/badge/platform-Linux%20%7C%20macOS-FCBA43?labelColor=15120F" alt="Platforms: Linux and macOS">
  <a href="docs/using-beam.md#from-an-ai-agent"><img src="https://img.shields.io/badge/AI%20agents-skill%20included-FCBA43?labelColor=15120F" alt="AI agents: skill included"></a>
  <a href="#on-a-mac-with-homebrew"><img src="https://img.shields.io/badge/Homebrew-eyadsibai%2Ftap-FCBA43?logo=homebrew&logoColor=F4F0E7&labelColor=15120F" alt="Homebrew: eyadsibai/tap"></a>
  <a href="https://aur.archlinux.org/packages/beam-tv-bin"><img src="https://img.shields.io/aur/version/beam-tv-bin?label=AUR&labelColor=15120F&color=FCBA43" alt="AUR package: beam-tv-bin"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-FCBA43?labelColor=15120F" alt="License: MIT"></a>
</p>

**One command for movie night.** With the [movie scene](#movie-night-in-four-lines) below, `beam movie` wakes the living room TV, sets the volume on its linked soundbar and opens Plex. Run the same scene from the Omarchy bar, the Mac menu bar or [your phone's browser](docs/using-beam.md#from-your-phone). You can also [ask an AI agent](docs/using-beam.md#from-an-ai-agent) to run it.

Beam is free and open source. It talks straight to your TVs and speakers over your home network, with no phone app in between. Send a film to [several TVs at once](docs/using-beam.md#one-video-on-several-tvs), search your [Jellyfin or Plex library](docs/using-beam.md#from-jellyfin-or-plex) or use a compatible TV as a [wireless 4K monitor](docs/wireless-screen.md) on Linux with Hyprland.

## First run

Install Beam with `brew install eyadsibai/tap/beam-tv` on macOS, `yay -S beam-tv-bin` on Arch or `nix profile install github:eyadsibai/beam-tv` with Nix. See [Install](#install) for other Linux distributions, the Mac app and building from source.

If you are upgrading from an earlier version with a plain config, [convert it once](docs/configuration.md#upgrading-to-v0110) with `beam settings migrate` before using settings-dependent commands. The converter arrived in v0.11.0 and will be removed in a later release.

Turn on your TVs and run `beam setup`: it searches for your TVs and speakers, then pairs and names the one you pick. The discovery scan usually takes a few seconds, with a twelve-second network search budget. Run it again for each of the others. Then check which TV Beam controls when you don't name one.

This scan combines SSDP, Android TV, Cast, Sonos and HEOS mDNS, and bounded queries to nearby device ports. Directed discovery covers a connected network up to a /22 and checks reachable Sonos, HEOS and MusicCast descriptions, so it can find supported TVs and speakers even when the firewall drops some SSDP replies. Casting still requires the TV to reach this computer.

```sh
beam tvs       # see which TV is selected
beam status    # check its power, app and volume
```

You can also set up speakers without a TV. Choose one in the Mac app’s device picker for its volume, mute and supported playback controls, or use `beam -s <speaker> vol 20` at the command line. In a home with only speakers, ordinary volume and mute commands and the Omarchy panel's audio controls go to the first configured speaker. The panel hides TV controls until a TV is set up or an explicit TV host answers.

If setup missed your TV, try its address directly with `beam setup <TV IP>`. Run `beam version` to identify your installed build, `beam doctor` to check your setup or [`beam logs`](docs/using-beam.md#the-log) to see what failed.

Use `beam` in scripts and managed links; the former `beam-core` compatibility name was retired in v0.12.0.

Run `beam --help` (or just `beam`) for a short guide grouped by task. Use `beam help cast` or `beam cast --help` for one command’s options, `beam help all` for every command, and `beam help config` for the TOML settings. Append `--help` or `-h` to a command to see its options without running it.

Check which device a command will reach using `beam explain bedroom vol 20`. It reads the settings and reports the route without contacting the TV or speaker. `--json` gives a versioned plan for other tools.

Preview a local video with `beam cast --plan movie.mp4` (add `--to living,bedroom` or `--all` to compare TVs). The plan reads local media metadata and explains direct playback, repackaging or conversion. `--json` returns the versioned plan. Put `--plan` immediately after `cast`. Queue controls reject it.

### Movie night in four lines

Beam keeps your TV and speaker names in [one TOML settings file](docs/configuration.md#configuration), `~/.config/beam/config.toml`. A [scene](docs/using-beam.md#scenes) is a separate text file with one Beam command per line.

For a TV with Plex installed, save these four lines in `~/.config/beam/scenes/movie`. Create the directory if needed and pick a comfortable volume for your room.

```text
tv on
wait-tv
vol 28
tv app plex
```

Now run `beam movie`. Beam waits for the TV to wake before it sets the volume and opens Plex. If a [linked speaker](docs/using-beam.md#several-tvs-and-speakers) plays the TV's sound, `vol` controls that speaker. Otherwise it controls the TV. Set optional [quiet-hour limits and app startup levels](docs/configuration.md#volume-limits) to keep volume changes within the levels you choose. An app with a configured startup level opens only after Beam confirms that level. Each TV or speaker has its own volume-policy lock. Direct mute and native volume down remain available even when that output is busy.

## What it does

```sh
beam on                          # wake the selected TV
beam bedroom on                  # or another one, by name
beam cast ~/Videos/movie.mkv     # play a file with subtitles, seeking and resume
beam cast movie.mkv --all        # or play it on every TV that can cast
beam youtube dQw4w9WgXcQ         # play a YouTube video
beam vol 25                      # set the volume
beam screen extend               # add a wireless screen on Linux with Hyprland
```

On Linux Beam has a remote app (`beam remote --window`, with [Quickshell](https://quickshell.org): Arch, Omarchy, Nix), which the [Omarchy](https://omarchy.org) bar widget opens, and on a Mac a menu-bar app, each with a full remote (a touchpad, typing, YouTube search) and a caster window. A remote for Ubuntu, Debian and Fedora is planned separately ([#162](https://github.com/eyadsibai/beam-tv/issues/162)):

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

### A full remote, driven by your keyboard

The same remote window on both desktops, and one in the terminal (`beam remote`). Arrow keys drive the round D-pad, and <kbd>?</kbd> lists every key.

While the desktop remote is connected to an LG TV, its own remote's volume and mute changes appear at once. The Mac menu panel also updates when it shows that TV. Linked speaker controls continue to show the speaker's level.

- **A touchpad for the TV's pointer** (LG). Drag to move, click to select. On Android TV, which has no pointer, swipes move the focus and a click is OK.
- **Type on the TV from a real keyboard** (LG, Android TV), into the TV's search boxes. On LG, `gridtype` also types on Plex's, Prime Video's and Shahid's own letter grids by computer vision, in English and Arabic.
- **Your favourite apps, one tap away** (LG, Samsung, Android TV). Pick them once (`apps = ["Netflix", "YouTube", "Shahid", "Plex"]`) and the Omarchy remote, the Mac app and `beam web` show the same buttons, only for the apps the current TV can open. `beam apps` says which; `beam apps --all` lists the apps on the TV (on Android TV, with network debugging set up; without it, only the apps Beam knows by name). On LG, search by part of an app name, including dots, or give a full ID to open Home or an HDMI input even if it is missing from the launcher. [More](docs/using-beam.md#app-buttons-your-favourites).
- **YouTube** (LG, Samsung, Android TV). Play any video on the TV. The remote window searches YouTube, and a YouTube link pasted into any of its boxes (or the caster's, or `beam web`'s) opens in the TV's YouTube app (from its `t=` start time, on LG and Android TV), and on LG you also get the live position and seeking, and can show a search's results on the TV itself, full screen, to pick with the arrows (Shift+Enter in the remote, or `beam youtube search --on-tv "query"`). On an Android TV with network debugging, the position of whatever plays, in any app, and seeking.
- **See the TV's screen from your desk** (LG, Android TV with network debugging). `beam shot` saves a screenshot of the TV, and `beam peek` opens a window that follows its screen.
- **A sleep timer**. `beam tv off --in 45m` turns the TV off later, even after you close the terminal; the bar widget, the Mac app and the phone remote show it and can cancel it.
- **Media keys** (Linux). While something plays on the TV, your keyboard's play/pause, next and previous control it.

Power, inputs, apps and keys work on LG, Samsung and Android TV, each with a remote in the terminal. On Linux and the Omarchy bar, the remote window works with LG and Android TV, touchpad included. Over HDMI-CEC, power, volume and the keys the TV accepts work through the cable.

An Android TV does more with its **network debugging** (ADB) turned on, the way an LG does with Developer Mode: screenshots, every app on the TV's home screen, what's playing and where, and seeking. It's optional, and `beam setup` asks; see [Android TV: network debugging](docs/using-beam.md#android-tv-network-debugging-adb).

### Cast files and links, subtitles included

Casting works with most smart TVs, even ones Beam has no remote for, and plays in the background while you work. It speaks DLNA, and Google Cast to a Chromecast, a Nest display, or a Google TV / Android TV with Chromecast built-in. A Cast device that can't play 4K gets it converted to 1080p (720p for a Nest Hub, and 30 frames a second for a Hub Max). When a YouTube link plays in a Cast device's YouTube app and the app goes on to the next video by itself, Beam doesn't notice and follows that one as if it were yours.

- **A queue that survives restarts**, and it resumes where you stopped. Control it from any terminal: `beam cast pause`, `beam cast next`, `beam cast status`.
- **Several TVs at once**, of any make: `beam cast movie.mkv --to living,bedroom`, or `--all` for every configured TV that can cast. When conversion is needed, TVs that start together share a stream per protocol (DLNA or Google Cast). `beam cast pause`, `seek` and `stop` then go to every TV, and `beam cast resync` lines them up again: each TV buffers on its own, so they drift a second or two apart. A YouTube link opens in the YouTube app of each LG, Samsung or Google Cast TV, and the others get a cast. The Cast windows and `beam web` have an *All TVs* choice.
- **Subtitles** from `.srt` files or the video itself.
- **Web links**: YouTube and most video sites, not just files. On a Google Cast device, YouTube links open in its own YouTube app.
- **Send to TV from the browser**: a Firefox and Chrome [extension](extension/README.md) (and a bookmarklet) sends the page you're on, or a link or video on it, to the TV or its queue in a click, through `beam web`. On YouTube it starts where you are.
- **Your Jellyfin or Plex library**: search it in the Cast window or with `beam library search arrival`, and play movies and episodes with the same queue, resume and subtitles.
- **Plays almost any video**: formats TVs commonly can't play are converted as they stream: up to 4K on a graphics card that can encode HEVC, and up to 1080p on other graphics cards or the processor. If a file still won't play, `beam cast --transcode movie.mkv` converts it anyway.
- Use `beam seek 0:30` to jump to thirty seconds. After an LG TV wakes, Beam allows time for its casting renderer and audio controls to become ready.

<p align="center">
  <img src="assets/omarchy-cast.png" width="640" alt="Beam's Cast window on Omarchy: a video library with thumbnails and keyboard hints, now playing with a seek bar, and the queue">
  <br>
  <sub>The Cast window on Omarchy: your videos, now playing, the queue, with keyboard shortcuts</sub>
  <br><br>
  <img src="assets/mac-cast.png" width="640" alt="Beam's Cast window on a Mac: a video library with thumbnails, now playing and the queue">
  <br>
  <sub>The same window in the Mac app</sub>
</p>

Check the physical TV panel for burn-in and stuck pixels with [`beam test-screen`](docs/using-beam.md#check-the-tv-panel-visually). It shows solid colours and a moving pattern for you to inspect.

### Your TV as a wireless 4K monitor

`beam screen` streams your desktop to an LG or Android TV over Wi-Fi.

- **extend**: a separate 4K@60 monitor beside yours, with its own workspaces.
- **mirror**: the TV shows the same thing as your screen.

It opens Moonlight straight into the stream, routes the audio, and puts the TV back on what it was showing when you stop. Either way it needs Linux with Hyprland, and Moonlight on the TV: on LG through Developer Mode, on Android TV from Google Play. For the one-time setup, run `beam screen setup`: it checks each piece, says what to do next, and pairs Moonlight from the terminal ([details](docs/wireless-screen.md#the-tv-as-a-wireless-screen)).

## Will it work with my TV?

Beam runs on any Linux and on macOS. It covers **LG webOS**, **Samsung Tizen** and **Android TV / Google TV** sets (Sony, Philips, TCL, Hisense, Chromecast with Google TV, Nvidia Shield, ...), casts to a **Chromecast**, a Nest display or any other **DLNA** TV, and sets the volume on a **Sonos**, **Denon / Marantz (HEOS)** or **Yamaha MusicCast** speaker. On Linux it can also control the TV your computer is plugged into, over **HDMI-CEC**, with no network.

| Feature | LG webOS (2014+) | Samsung Tizen (2016+) | Android TV / Google TV | Chromecast, Nest displays | Other DLNA TVs | Plugged in, over HDMI-CEC (Linux) | Needs |
|---|---|---|---|---|---|---|---|
| Found automatically by `beam setup` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ with a CEC adapter | TV on, same network (not a guest network); for HDMI-CEC, `libcec` and an adapter ([setup](docs/install.md#a-tv-over-hdmi-cec)) |
| Power, inputs, apps, keys, terminal remote | ✅ | ✅ | ✅ | No | No | Power, keys, and switching to this computer; no apps | Pair once (accept the prompt, or type the code, on the TV); HDMI-CEC needs no pairing |
| Volume and mute | ✅ | ✅ | ✅ | ✅ | Most, while casting | Up, down and mute; a level through an audio system | Nothing extra |
| Turn on from the laptop | ✅ | ✅ | ✅ most models | Casting turns the TV on (HDMI-CEC) | No | ✅ | The TV's "Turn on via Wi-Fi / network standby" setting, or CEC on in its settings |
| Typing into the TV's search boxes | ✅ | No | ✅ | No | No | No | Nothing extra |
| Remote window on Linux | ✅ (touchpad too) | No | ✅ (touchpad moves the focus) | No | No | ✅ (keys) | Quickshell |
| YouTube playback | ✅ with live position and seeking | ✅ | ✅ | ✅ in its YouTube app, with position and seeking | No | No | Nothing extra |
| What's playing and where, in any app, and seeking (`beam tv playing`, `seek`) | YouTube only | No | ✅ with ADB (no length, so no seek bar; seeks in the app's steps) | No | No | No | Android TV: network debugging (ADB) |
| List the installed apps, open any by name | ✅ | Some models | ✅ with ADB (without it, the apps Beam knows) | No | No | No | Android TV: network debugging (ADB) |
| Cast files and web links (`beam cast`) | ✅ | ✅ most models | ✅ over Google Cast with Chromecast built-in (most); else DLNA on some (Sony, Philips, TCL) | ✅ over Google Cast | ✅ most models | No | Comes with the Homebrew, AUR and Nix packages; from source, see [What you need](docs/install.md#what-you-need) |
| Type on Plex / Prime Video / Shahid's own keyboards (`gridtype`) | ✅ | No | Not needed: typing reaches the apps' search fields | No | No | No | Layouts tuned to current app versions |
| A toast, or a small window with an OK button (`beam notify`, `beam alert`, LG already paired and screen on) | ✅ | No | No: Android TV shows no pop-up without an app on it | No | No | No | Nothing extra |
| See the TV's screen on the laptop (`beam shot`, `beam peek`) | ✅ | No | ✅ with ADB | No | No | No | `mpv` with `--input-ipc-client` support for `peek`; protected video shows black. Android TV: network debugging (ADB) |
| The TV as a wireless screen (`beam screen`) | ✅ | No | ✅ (with ADB, straight into the stream) | No | No | No | Linux, Sunshine on the laptop, Moonlight on the TV ([setup below](docs/wireless-screen.md#the-tv-as-a-wireless-screen)) |

ADB is an Android TV's **network debugging**, in its Developer options: optional, and set up once with `beam tv adb setup` (it needs `adb`, from Android's platform-tools). [What it adds and how to turn it on](docs/using-beam.md#android-tv-network-debugging-adb).

And the speakers a TV's sound can play through, for `beam vol`, `beam mute`, the bar and the Mac app:

| Speaker | Found by `beam setup` | Volume and mute | Needs |
|---|---|---|---|
| Sonos | ✅ | ✅ | Nothing extra (Beam speaks to it itself; `soco-cli` only for other `beam sonos` commands) |
| Denon / Marantz (HEOS) | ✅ | ✅ | Nothing extra (the HEOS CLI, TCP port 1255) |
| Yamaha MusicCast | ✅ | ✅ | Nothing extra (Yamaha Extended Control, HTTP) |

Tested on an LG webOS TV with an Intel Arc laptop on Omarchy. The Android TV support is tested on every change against Google's own Google TV emulator (pairing, status, keys, apps, typing, volume and mute, standby and back, and the bar remote), but not yet on a real Android TV set; the Google Cast support is new, and HDMI-CEC and the HEOS and MusicCast speakers haven't been tried on real hardware yet. Every change is also tested in CI against a real DLNA renderer (casting, the queue, volume), against simulators of LG's and Samsung's control APIs, which check Beam's side of those protocols but not the TVs' own software, and, when the CI machine allows it, against a virtual HDMI-CEC bus ([how](CONTRIBUTING.md#testing-against-emulators-and-simulators)). Tried another model? Please [report it](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml), working or not.

## Install

Pick the way that fits your system, then go to [First run](#first-run). To see what Beam does on your network before you run it, read the [security notes](docs/configuration.md#security-notes).

### On a Mac, with Homebrew

```sh
brew install eyadsibai/tap/beam-tv          # the commands
brew install --cask eyadsibai/tap/beam      # and the menu-bar app
beam setup
```

Homebrew brings the packages Beam needs, and `brew upgrade` keeps both current. More about [the menu-bar app](docs/omarchy-and-mac.md#on-a-mac-the-menu-bar-app).

### On Arch / Omarchy, from the AUR

```sh
yay -S beam-tv-bin                          # or paru -S beam-tv-bin
beam setup                                  # on Omarchy, it offers to add the bar widget
```

On Omarchy, Beam and its bar widget can come in either order. Install Beam first and `beam setup` offers to put the widget on the bar (it asks first). Or add the widget first, with `omarchy plugin add https://github.com/eyadsibai/omarchy-beam-plugin --enable`: until the CLI is there, its panel shows **Install Beam**, which runs `yay -S --needed beam-tv-bin` in a terminal (or `paru`, or Nix or Homebrew off Arch). From v0.13.0, `rimokon --widget-migrate` moves the old widget to the new one, with its place and settings.

There are two packages; pick one:

- [`beam-tv-bin`](https://aur.archlinux.org/packages/beam-tv-bin): the latest release, prebuilt. Nothing is compiled on your machine, so it installs in seconds.
- [`beam-tv`](https://aur.archlinux.org/packages/beam-tv): the latest release, built from its source (needs Go to build).

Each installs the commands system-wide, a copy of the bar plugin and example settings under `/usr/share/beam-tv`, and the systemd user units; the install message lists the optional steps (the Omarchy menu entries, media keys, LG Developer Mode). `yay -Syu` keeps it current.

### With Nix

```sh
nix profile install github:eyadsibai/beam-tv
beam setup
```

To try it without installing: `nix run github:eyadsibai/beam-tv -- setup`. In your own flake, `overlays.default` adds `pkgs.beam-tv`.

The flake (x86_64 and aarch64, Linux and macOS) brings the Go executable, ffmpeg (the headless build), and tab completion for bash, zsh and fish. Examples and the agent skill are under `share/beam-tv`. On Linux it also has the systemd user units under `share/systemd/user` and a copy of the bar plugin under `share/beam-tv/omarchy-plugin`. The optional extras (yt-dlp for web extraction and listed YouTube search, avahi, Sunshine for `tv-screen`, libcec for HDMI-CEC, [and the rest](docs/install.md#what-each-program-is-for)) aren't included: install them alongside if you want them.

### On Ubuntu, Debian or Fedora

There's no `.deb` or `.rpm` yet. Use Nix (above), [Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux) (`brew install eyadsibai/tap/beam-tv`), or `install.sh` with your distribution's packages: [the exact commands](docs/install.md#ubuntu-debian-fedora) for Ubuntu 24.04+, Debian 12+ (Debian 12 with Go from go.dev or backports) and Fedora, which CI runs in fresh containers of each.

### From source (Linux, or a Mac)

Install the packages under [What you need](docs/install.md#what-you-need) first, then:

```sh
git clone https://github.com/eyadsibai/beam-tv.git ~/dev/beam-tv
~/dev/beam-tv/install.sh
beam setup
```

`install.sh` links the commands into `~/.local/bin` and copies the bar plugin into `~/.config/omarchy/plugins/eyad.rimokon` (Omarchy won't validate or update a plugin made of links). Make sure `~/.local/bin` is on your `PATH`. On Omarchy it also adds a **TV** submenu to the Omarchy menu.

`install.sh` needs [Go](https://go.dev/dl/) 1.24 or newer: it builds the single Go executable `beam`, including all TV and speaker drivers and the caster. Without Go it stops and installs nothing.

To update: `git pull && ./install.sh`; the caster's background service picks up the new version by itself. More in [Installing Beam](docs/install.md#installsh).

## Learn more

- **[AI agents](docs/using-beam.md#from-an-ai-agent)**: a skill and an MCP server for Claude Desktop, Cursor and VS Code
- **[The website](https://eyadsibai.github.io/beam-tv/)**: the tour, with a demo
- **[Installing Beam](docs/install.md)**: what it needs, tab completion, moving from `omarchy-tv-remote`
- **[Using Beam](docs/using-beam.md)**: several TVs and speakers, scenes, media keys, your phone as a remote, AI agents, every command
- **[On Linux, Omarchy and a Mac](docs/omarchy-and-mac.md)**: the remote app, the bar widget, keys, languages, the menu-bar app
- **[The v0.12 remote design](docs/design/remote-controls.md)** previews the planned panel, Remote and Cast with simulated devices, including a [future Windows tray](docs/design/remote-controls.md#windows-tray-preview)
- **[The TV as a wireless screen](docs/wireless-screen.md)**: the one-time LG setup
- **[Configuration and security](docs/configuration.md)**: every setting, and what Beam does on your network
- **[Troubleshooting](docs/troubleshooting.md)**: `beam doctor`, and `beam logs` for what failed
- **[Testing on a real TV](docs/testing-on-a-real-tv.md)**: the automated checks on your own TV, and what to check by eye and ear

## Contributing

Issues and pull requests are welcome, especially [reports of which TV models work](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml) (Android TV ones most of all), [letter-grid layouts for more apps](https://github.com/eyadsibai/beam-tv/issues/new?template=grid_layout.yml), and more TV brands (Roku and Fire TV are next). Before opening a PR, check formatting with `gofmt -l core`, run `go vet ./...` and `GOOS=darwin go vet ./...` from `core/`, and follow the sealed race and contract test instructions in CONTRIBUTING.md. A change people will notice also updates the README or [the guides](docs/), [the agent skill](skills/beam/SKILL.md) and, if it shows there, [the website](site/index.html), in the same PR. [CONTRIBUTING.md](CONTRIBUTING.md) explains how Beam is put together and how it's tested.

## License

[MIT](LICENSE)
