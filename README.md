<h1 align="center">
  <a name="beam" href="https://eyadsibai.github.io/beam-tv/#demo">
    <picture>
      <source media="(max-width: 600px)" srcset="assets/readme-mobile.png">
      <img src="assets/readme.png" width="100%" alt="Beam — Your computer is the remote.">
    </picture>
  </a>
</h1>

<p align="center">
  <strong>Control your TV from Linux or macOS.</strong><br>
  Cast a film, turn down the soundbar or use your TV as a second screen.<br>
  Beam connects directly to TVs and speakers on your home network.
</p>

<p align="center">
  <a href="https://eyadsibai.github.io/beam-tv/#demo"><strong>Demo</strong></a> ·
  <a href="#install">Install</a> ·
  <a href="#will-it-work-with-my-tv">TVs</a> ·
  <a href="#design-preview">Design</a> ·
  <a href="#learn-more">Docs</a> ·
  <a href="#roadmap">Roadmap</a>
</p>

<p align="center">
  <a href="https://github.com/eyadsibai/beam-tv/releases"><img src="https://img.shields.io/github/v/release/eyadsibai/beam-tv?label=release&labelColor=15120F&color=FCBA43" alt="Latest release"></a>
  <a href="https://github.com/eyadsibai/beam-tv/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/eyadsibai/beam-tv/ci.yml?branch=main&label=CI&labelColor=15120F" alt="CI status on main"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-FCBA43?labelColor=15120F" alt="MIT license"></a>
</p>

## Design preview

In the **v0.12 preview**, the Omarchy panel and Mac menu bar put Previous, Play/Pause and Next beside the title. The Windows tray is a [future concept](#roadmap). These previews use simulated devices.

<p align="center">
  <a href="docs/design/remote/omarchy-panel.png"><img src="docs/design/remote/omarchy-panel.png" width="29%" alt="Omarchy preview with The Last Crossing playing in Living room and volume routed to Sonos Arc"></a>
  <a href="docs/design/remote/mac-menu.png"><img src="docs/design/remote/mac-menu.png" width="35%" alt="Mac menu preview with Plex playing on the Bedroom TV and previous, pause and next controls"></a>
  <a href="docs/design/remote/windows-tray.png"><img src="docs/design/remote/windows-tray.png" width="31%" alt="Windows concept showing the tray flyout with playback, volume and the two window shortcuts"></a>
  <br>
  <sub>Try <a href="https://eyadsibai.github.io/beam-tv/remote-study.html">Omarchy</a> · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html?platform=mac&amp;setup=tv">macOS</a> · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html?platform=windows&amp;theme=light">Windows tray concept</a></sub>
</p>

[Remote](#a-full-remote-driven-by-your-keyboard) · [Beam Cast](#cast-files-and-links-subtitles-included) · [Browser extension](#send-a-video-from-your-browser) · [Try the controls](https://eyadsibai.github.io/beam-tv/remote-study.html)

## Install

Choose one method, then [pair your TV](#first-run). Already set up? [Start a film](#cast-files-and-links-subtitles-included) or [build a movie scene](#movie-night-in-four-lines).

### On a Mac, with Homebrew

On macOS 13 or later, choose one of these two Homebrew packages. The menu-bar app includes the commands.

```sh
brew install --cask eyadsibai/tap/beam
```

Or install only the commands.

```sh
brew install eyadsibai/tap/beam-tv
```

Allow incoming connections when macOS asks so the TV can fetch your video.

### On Arch / Omarchy, from the AUR

```sh
yay -S beam-tv-bin
```

Use `paru` if you prefer. Choose [`beam-tv-bin`](https://aur.archlinux.org/packages/beam-tv-bin) for the prebuilt release or [`beam-tv`](https://aur.archlinux.org/packages/beam-tv) to build locally. On **Omarchy 4.6+**, setup offers to add the [bar widget](docs/omarchy-and-mac.md#on-the-omarchy-bar).

### With Nix

```sh
nix profile install github:eyadsibai/beam-tv
```

To try Beam without installing it, run `nix run github:eyadsibai/beam-tv -- setup`.

<details>
<summary><strong>Ubuntu, Debian, Fedora, source builds and other install options</strong></summary>

### On Ubuntu, Debian or Fedora

Use [Nix](#with-nix), [Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux) with `brew install eyadsibai/tap/beam-tv`, or the [tested commands for your distribution](docs/install.md#ubuntu-debian-fedora). Beam has no `.deb` or `.rpm` package yet.

### From source (Linux, or a Mac)

Install the [build requirements](docs/install.md#what-you-need), including Go 1.24+ and Bash 4+. Put `~/.local/bin` on your `PATH`.

```sh
git clone https://github.com/eyadsibai/beam-tv.git ~/dev/beam-tv
~/dev/beam-tv/install.sh
```

To update a source install, run `git pull && ./install.sh` inside the checkout. See [what the installer changes](docs/install.md#installsh).

**Widget first on Omarchy** · Run `omarchy plugin add https://github.com/eyadsibai/omarchy-beam-plugin --enable` and choose **Install Beam** in the panel.

**Nix flakes** · `overlays.default` provides `pkgs.beam-tv` on x86_64 and aarch64 Linux and macOS. The flake includes FFmpeg and shell completions. Add [optional tools](docs/install.md#what-each-program-is-for) such as `yt-dlp` separately.

</details>

## First run

**Upgrading to v0.11?** If you have a plain `config` file, run [`beam settings migrate`](docs/configuration.md#upgrading-to-v0110) first to create `config.toml`. The converter arrived in v0.11.0 and will be removed in a later release.

Connect your TV or speaker to the same home network as your computer. Turn the TV on before pairing.

```sh
beam setup
```

Choose your TV, accept the prompt or enter the pairing code, and give it a name. If a soundbar already plays the TV’s audio, select it during setup so Beam sends volume changes there.

```sh
beam tvs       # the star marks the selected TV
beam status    # check power, app and volume
beam remote    # open the terminal remote
```

You can also set up speakers without a TV. Choose one in the Mac app’s device picker for volume, mute and supported playback controls, or use `beam -s <speaker> vol 20`. In a speaker-only home, ordinary volume and mute commands and the Omarchy panel audio controls go to the first configured speaker. The panel hides TV controls until a TV is set up or an explicit TV host answers.

If discovery misses a device, [pair by IP address](docs/using-beam.md#first-run) or run `beam doctor`. [Check what Beam does on your network](docs/configuration.md#security-notes).

## Will it work with my TV?

| Device | What you can do |
| --- | --- |
| **LG webOS** · 2014+ | Control power, inputs, apps and volume. Type, move the pointer, cast or [extend a Linux desktop](#your-tv-as-a-wireless-4k-monitor). |
| **Samsung Tizen** · 2016+ | Use the terminal remote, apps and YouTube. Most models support casting. Typing is unavailable. |
| **Android TV / Google TV** | Control apps, type and navigate. Cast with Chromecast built-in. Optional [network debugging](docs/using-beam.md#android-tv-network-debugging-adb) adds screenshots and playback details. |
| **Chromecast / Nest displays** | Cast files and links, adjust volume and play YouTube. |
| **Other DLNA TVs** | Cast media and, on most models, adjust volume during playback. |
| **HDMI-CEC** · Linux | Control power, volume and supported keys over HDMI with [a CEC adapter and `libcec`](docs/install.md#a-tv-over-hdmi-cec). |

**Speakers** · Setup discovers Sonos, Denon and Marantz HEOS, and Yamaha MusicCast. [Link a speaker](docs/using-beam.md#several-tvs-and-speakers) for volume and mute. The TV’s audio connection stays as it is.

[Compare features by TV](https://eyadsibai.github.io/beam-tv/#tvs) · [Report your model](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml)

<details>
<summary><strong>Full compatibility table and hardware test coverage</strong></summary>

| Feature | LG webOS (2014+) | Samsung Tizen (2016+) | Android TV / Google TV | Chromecast, Nest displays | Other DLNA TVs | Plugged in, over HDMI-CEC (Linux) | Needs |
|---|---|---|---|---|---|---|---|
| Found automatically by `beam setup` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ with a CEC adapter | TV on the same home network. [HDMI-CEC](docs/install.md#a-tv-over-hdmi-cec) needs `libcec` and an adapter |
| Power, inputs, apps, keys, terminal remote | ✅ | ✅ | ✅ | No | No | Power, keys and switching to this computer. No apps | Pair once by prompt or code. HDMI-CEC needs no pairing |
| Volume and mute | ✅ | ✅ | ✅ | ✅ | Most, while casting | Up, down and mute. Levels via an audio system | Nothing extra |
| Turn on from the laptop | ✅ | ✅ | ✅ most models | Casting turns the TV on (HDMI-CEC) | No | ✅ | The TV's "Turn on via Wi-Fi / network standby" setting, or CEC on in its settings |
| Typing into the TV's search boxes | ✅ | No | ✅ | No | No | No | Nothing extra |
| Remote window on the Omarchy bar | ✅ (touchpad too) | No | ✅ (touchpad moves the focus) | No | No | ✅ (keys) | Omarchy |
| YouTube playback | ✅ with live position and seeking | ✅ | ✅ | ✅ in its YouTube app, with position and seeking | No | No | Nothing extra |
| What's playing and where, in any app, and seeking (`beam tv playing`, `seek`) | YouTube only | No | ✅ with ADB. Uses the app’s seek steps without a duration or seek bar | No | No | No | Network debugging on Android TV (ADB) |
| List the installed apps, open any by name | ✅ | Some models | ✅ with ADB (without it, the apps Beam knows) | No | No | No | Network debugging on Android TV (ADB) |
| Cast files and web links (`beam cast`) | ✅ | ✅ most models | ✅ over Google Cast with Chromecast built-in (most), or DLNA on some (Sony, Philips, TCL) | ✅ over Google Cast | ✅ most models | No | FFmpeg comes with Homebrew, AUR and Nix packages. For source builds, see [What you need](docs/install.md#what-you-need) |
| Type on Plex / Prime Video / Shahid's own keyboards (`gridtype`) | ✅ | No | Use ordinary typing in app search fields | No | No | No | Layouts tuned to current app versions |
| A message on the TV's screen (`beam notify`) | ✅ | No | No. Pop-ups require an app on the TV | No | No | No | Nothing extra |
| See the TV's screen on the laptop (`beam shot`, `beam peek`) | ✅ | No | ✅ with ADB | No | No | No | `mpv` with `--input-ipc-client` support for `peek`. Protected video shows black. Network debugging on Android TV (ADB) |
| Wireless display (`beam screen`) | ✅ | No | ✅ (with ADB, straight into the stream) | No | No | No | Linux with Hyprland and Sunshine, Moonlight on the TV ([setup](docs/wireless-screen.md#the-tv-as-a-wireless-screen)) |

On Android TV, `beam tv adb setup` connects to the TV’s optional network debugging service. See [how to enable ADB](docs/using-beam.md#android-tv-network-debugging-adb).

Beam has been tested on a physical LG webOS TV with an Intel Arc laptop running Omarchy. Automated tests use Google’s TV emulator, a DLNA renderer, simulators of the LG and Samsung APIs and, where available, a virtual CEC bus. Physical Android TV, HDMI-CEC, HEOS and MusicCast setups still need confirmation. Reports from Google Cast devices are especially useful.

[How the tests work](CONTRIBUTING.md#testing-against-emulators-and-simulators) · [Test your own TV](docs/testing-on-a-real-tv.md)

</details>

## What it does

### A full remote, driven by your keyboard

Open the remote from the [Omarchy bar](docs/omarchy-and-mac.md#on-the-omarchy-bar), the [Mac menu bar](docs/omarchy-and-mac.md#on-a-mac-the-menu-bar-app) or a terminal with `beam remote`. Use the arrows to move, <kbd>Enter</kbd> to select and <kbd>?</kbd> for shortcuts.

<p align="center">
  <a href="docs/design/remote/linux-remote.png"><img src="docs/design/remote/linux-remote.png" width="33%" alt="Linux Remote preview with a navigation ring and dedicated power, volume, Apps, Type and Cast buttons"></a>
  <a href="docs/design/remote/mac-remote.png"><img src="docs/design/remote/mac-remote.png" width="33%" alt="Mac Remote preview with a playback strip above the navigation ring"></a>
  <a href="docs/design/remote/phone-remote.png"><img src="docs/design/remote/phone-remote.png" width="29%" alt="Phone Remote preview with Remote and Cast tabs above the controls"></a>
  <br>
  <sub>v0.12 preview · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html?platform=linux#remote">Linux</a> · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html?platform=mac#remote">macOS</a> · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html?platform=phone">Phone</a> · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html?platform=phone&amp;lang=ar">العربية</a></sub>
</p>

- **Type a search.** Use a real keyboard on LG and Android TV. The touchpad moves the pointer on LG and moves focus on Android TV.
- **Pick a room.** `beam bedroom on` wakes one TV. `beam use bedroom` makes it the default for future commands.
- **Pass the remote around.** Run `beam web` and open its private link on a [phone or tablet](docs/using-beam.md#from-your-phone). Keep the link private and use Wi-Fi you trust.
- **Set a sleep timer.** `beam tv off --in 45m` keeps counting after you close the terminal. Cancel it from the bar or your phone.

<details>
<summary><strong>Current release · Compare the three remotes, watch the recording and see more shortcuts</strong></summary>

<p align="center">
  <a href="site/img/remote-still.png"><img src="site/img/remote-still.png" width="28%" alt="Omarchy remote with touchpad, apps and navigation ring"></a>
  <a href="assets/mac-remote.png"><img src="assets/mac-remote.png" width="31%" alt="Mac remote with scenes, YouTube search and playback controls"></a>
  <a href="assets/web-remote.png"><img src="assets/web-remote.png" width="22%" alt="Phone remote with a TV picker, volume and navigation keys"></a>
  <br>
  <sub><a href="docs/omarchy-and-mac.md#on-the-omarchy-bar">Omarchy</a> · <a href="docs/omarchy-and-mac.md#on-a-mac-the-menu-bar-app">macOS</a> · <a href="docs/using-beam.md#from-your-phone">Phone</a></sub>
</p>

<p align="center">
  <img src="assets/remote.gif" width="300" alt="The Omarchy remote switches to the touchpad and shows its keyboard shortcuts">
</p>

- [Choose favourite apps](docs/using-beam.md#app-buttons-your-favourites) for the desktop and phone remotes. `beam apps --all` lists installed apps where supported.
- On LG, `beam gridtype` can type on the letter grids in Plex, Prime Video and Shahid in English and Arabic. Use <kbd>Shift</kbd> + <kbd>Enter</kbd> to [show YouTube search results on the TV](docs/using-beam.md#youtube-search-on-the-tv-lg).
- On LG, or on Android TV with ADB, [`beam shot` and `beam peek`](docs/using-beam.md#see-the-tvs-screen-from-the-laptop) show what’s on the TV. Protected video may appear black.
- On Linux, connect your [media keys](docs/using-beam.md#media-keys) with `beam mpris` for Play/Pause, Previous and Next.

</details>

### Cast files and links, subtitles included

Play a file or folder, paste a supported video link, or search [Jellyfin and Plex](docs/using-beam.md#from-jellyfin-or-plex). Beam saves the queue and your place in the film between sessions.

```sh
beam cast ~/Videos/movie.mkv
```

<p align="center">
  <a href="docs/design/remote/cast-queue.png"><img src="docs/design/remote/cast-queue.png" width="34%" alt="Beam Cast preview on Omarchy with the playing destination, seek bar and three videos in the queue"></a>
  <a href="docs/design/remote/cast-library.png"><img src="docs/design/remote/cast-library.png" width="31%" alt="Beam Cast library preview on macOS with a plus button to queue each title"></a>
  <a href="docs/design/remote/phone-cast.png"><img src="docs/design/remote/phone-cast.png" width="30%" alt="Phone Cast preview with timeline and queue for Living room"></a>
  <br>
  <sub>Beam Cast · v0.12 preview · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html#cast">Omarchy queue</a> · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html?platform=mac&amp;view=library#cast">Mac library</a> · <a href="https://eyadsibai.github.io/beam-tv/remote-study.html?platform=phone&amp;view=cast">Phone</a></sub>
</p>

In the preview, the film stays in Living room while you use Remote in Bedroom. [Try two rooms](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=linux&setup=switch) and pause the film from Cast.

<details>
<summary><strong>Current release · Beam Cast on Omarchy and macOS</strong></summary>

<p align="center">
  <a href="assets/omarchy-cast.png"><img src="assets/omarchy-cast.png" width="680" alt="Cast on Omarchy with the library, current video, timeline and queue"></a>
  <br>
  <sub>Cast on Omarchy · <a href="assets/mac-cast.png">See Cast on macOS</a></sub>
</p>

</details>

**On one TV**, use `beam cast pause`, `beam cast next` or `beam seek 0:30`. Beam reads embedded subtitles and `.srt` files, and can convert video as it streams. Use `--transcode` to force conversion.

**For several TVs**, run `beam cast movie.mkv --to living,bedroom` or use `--all` for every compatible TV. Each TV buffers independently. Use `beam cast resync` if they drift apart. [Group playback](docs/using-beam.md#one-video-on-several-tvs) takes one file or link at a time and has no queue.

### Send a video from your browser

Pair the [Send to TV extension](extension/README.md) with `beam web` in Chrome, Edge, Brave or Firefox. Choose a TV and play the current page or add it to the queue. On YouTube, you can start at the current timestamp. Other browsers can use the [bookmarklet](extension/README.md#the-bookmarklet).

<p align="center">
  <a href="docs/design/remote/send.png"><img src="docs/design/remote/send.png" width="49%" alt="Proposed Send to TV popup with a YouTube video starting at 1:23 in Living room"></a>
  <a href="docs/design/remote/send-switch.png"><img src="docs/design/remote/send-switch.png" width="43%" alt="Bedroom selected while the queue is in Living room. Adding to the wrong queue is disabled."></a>
  <br>
  <sub>Extension design preview · <a href="https://eyadsibai.github.io/beam-tv/send-study.html">YouTube timestamp</a> · <a href="https://eyadsibai.github.io/beam-tv/send-study.html?example=other">Two rooms</a></sub>
</p>

The [proposed popup](docs/design/remote-controls.md#send-to-tv-in-the-browser) shows where a video will play. If another room owns the queue, it asks before stopping that cast.

<details>
<summary><strong>Current release · See the extension popup and casting requirements</strong></summary>

<p align="center">
  <img src="site/img/extension.png" width="340" alt="Send to TV with a sample video, destination, start time and queue option">
  <br>
  <sub>Current extension with a sample page and devices</sub>
</p>

Load the extension from the repository using the [browser setup guide](docs/using-beam.md#from-the-browser). Right-click a link or video to send it directly. A YouTube link with a start time keeps it on LG and Android TV.

FFmpeg handles casting. Add [`yt-dlp`](docs/install.md#what-each-program-is-for) for web extraction and YouTube search results. Conversion can reach 4K with hardware HEVC encoding or 1080p otherwise. Beam scales video for smaller Cast displays. If YouTube autoplays another video on a Cast device, Beam may keep tracking it as the original video.

</details>

### Your TV as a wireless 4K monitor

On **Linux with Hyprland**, use `beam screen extend` for a separate workspace or `beam screen mirror` to show your laptop screen. Beam can route audio to the TV and restore the previous app when you stop.

Run [`beam screen setup`](docs/wireless-screen.md) to pair Sunshine on your computer with Moonlight on an LG or Android TV. LG requires Developer Mode.

Use `beam` in scripts and managed links; the former `beam-core` compatibility name was retired in v0.12.0.

Run `beam --help` (or just `beam`) for a short guide grouped by task. Use `beam help cast` or `beam cast --help` for one command’s options, `beam help all` for every command, and `beam help config` for the TOML settings.

### Movie night in four lines

Save this scene as `~/.config/beam/scenes/movie`. Create the directory if needed, choose a comfortable volume and change `plex` if you want to launch a different app.

```text
tv on
wait-tv
vol 28
tv app plex
```

Run **`beam movie`** to wake the TV, wait for it to respond, set the volume and launch the app. You can also run [scenes](docs/using-beam.md#scenes) from the bar, your phone or an [AI agent](docs/using-beam.md#from-an-ai-agent) using the [Beam skill](skills/beam/SKILL.md) or `beam mcp`.

## Roadmap

**v0.12** · The [implementation plan](docs/design/remote-controls.md#implementation-order) starts with device selection, then covers the panel, Remote and Beam Cast. The [acceptance checks](docs/design/remote-controls.md#acceptance-checks) include two-room playback, keyboard navigation and Arabic layouts.

[Try the simulated controls](https://eyadsibai.github.io/beam-tv/remote-study.html) · [Read the design](docs/design/remote-controls.md) · [Milestones](https://github.com/eyadsibai/beam-tv/milestones)

The [Windows tray preview](docs/design/remote-controls.md#windows-tray-preview) explores a future port. See the tray, Remote and Beam Cast in [light](docs/design/remote/windows.png) or [dark mode](docs/design/remote/windows-dark.png). Track [Windows support in #24](https://github.com/eyadsibai/beam-tv/issues/24).

## Learn more

| Task | Guides |
| --- | --- |
| Set up a new computer | [Installation and tab completion](docs/install.md) · [Omarchy and macOS](docs/omarchy-and-mac.md) |
| Find a command | [Command reference](docs/using-beam.md#everything-beam-does) · [Scenes](docs/using-beam.md#scenes) · [AI agents and MCP](docs/using-beam.md#from-an-ai-agent) |
| Configure a room | [TVs and speakers](docs/using-beam.md#several-tvs-and-speakers) · [Settings and security](docs/configuration.md) |
| Fix a connection | [Troubleshooting](docs/troubleshooting.md) · [Reading the log](docs/using-beam.md#the-log) |

For a bug report, run `beam version` to identify the build, `beam doctor` to check setup and `beam logs` to see what failed.

## Privacy

No Beam account, cloud relay or analytics. Beam connects directly to your TVs and speakers. YouTube searches, video IDs, thumbnails and playback session requests go to YouTube. Web video links are resolved and fetched from their sites using yt-dlp and FFmpeg. A configured Jellyfin or Plex server receives library requests and its token. LG Developer Mode status and renewal send the session token to LG. Installation and updates contact the relevant software repositories, and TV apps can contact their own services. See [security notes](docs/configuration.md#security-notes).

## Contributing

[Report a TV model](https://github.com/eyadsibai/beam-tv/issues/new?template=tv_report.yml), [share a keyboard layout](https://github.com/eyadsibai/beam-tv/issues/new?template=grid_layout.yml) or [test on a real TV](docs/testing-on-a-real-tv.md). Reports of both working and failing setups help.

See [contributor jobs](CONTRIBUTING.md#contributor-jobs) for open issues suitable for new contributors. Please comment before starting.

Before opening a PR, run `gofmt -l core`, then `go vet ./...` and `GOOS=darwin go vet ./...` from `core/`. Follow the [contributor guide](CONTRIBUTING.md) for isolated tests and documentation updates. For changes to the controls, check the [v0.12 acceptance criteria](docs/design/remote-controls.md#acceptance-checks).

## License

Beam is free and open source under the [MIT license](LICENSE).

Beam is independent and not affiliated with, sponsored or endorsed by the makers of the TVs and speakers it supports.
