# Using Beam

Setting up, several TVs and speakers, scenes, media keys, your phone as a remote, AI agents, and every command.

## First run

Turn the TV on, then:

```sh
beam setup
```

It searches your network (about 4 seconds), lists the TVs and speakers (Sonos, Denon/Marantz HEOS, Yamaha MusicCast) it finds, and sets up the one you pick:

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
- Setup gives each TV a short name (you can pick your own, like `living_room`), saves every speaker under its room name, and asks which speaker plays each TV's sound.
- It writes it all to `~/.config/beam/config` ([Configuration](configuration.md#configuration)).
- It works with a host firewall on, and it is safe to run again, to add another TV, say.
- Nothing found? See [Troubleshooting](troubleshooting.md#troubleshooting); you can also give the TV's address: `beam setup 192.168.1.20`. `beam discover` just lists what's on the network.
- On Linux with `libcec` installed, it also offers the TV this computer is plugged into, over HDMI-CEC, with no network ([what that needs](install.md#a-tv-over-hdmi-cec)).

Then try:

```sh
beam status
beam tv vol 20
beam cast ~/Videos/some-movie.mkv
```

## Using Beam

### Several TVs and speakers

Set up as many TVs and speakers as you have; `beam setup` offers to do all the TVs it finds at once. A speaker is set up the same way, even with the TV off (`beam setup <speaker ip>` works too): it's saved, and the current TV is offered the link. Commands go to one TV, the current one, and its linked speaker:

```sh
beam tvs                   # what's set up; * marks the current TV
beam bedroom on            # one command to another TV (a unique start of its name is enough)
beam -t bedroom vol 20     # the same with -t (also: BEAM_TV=bedroom beam vol 20)
beam -t bedroom cast a.mkv # cast to it: what was playing on the other TV stops
beam use bedroom           # make it the current TV
beam link kitchen          # send the current TV's volume and mute to the kitchen speaker (or: none)
beam -s kitchen vol 20     # one command to another speaker
beam forget bedroom        # remove a TV, its pairing key and its sleep timer
```

`beam use`, `beam forget` and `-t` take a TV's name or a unique start of it. A name that isn't set up, or the start of several, is refused: Beam lists the TVs there are (or the ones that match), exits 2 and changes nothing. `beam use` and `beam forget` work even when the current TV in your config is gone, so they can put that right.

Linking doesn't move the TV's sound: the speaker must already play it (an HDMI ARC soundbar or receiver, or a TV that streams to it); `beam link` only sends `beam vol` / `mute` / `unmute` there. When no speaker is linked or picked, `beam vol` / `mute` / `unmute` control the TV's own speakers. A Sonos, a Denon or Marantz (HEOS) or a Yamaha (MusicCast) needs nothing extra: Beam speaks to each itself. `beam speakers` lists them with their kind, and `beam sonos ...` passes any command beyond volume, mute and playback to `soco-cli` for a Sonos, when it's installed.

On the Omarchy bar, the panel shows a switcher once there's more than one TV. Scenes can name TVs too: a line in a scene is any `beam` command, so `-t bedroom tv off` works there.

### One video on several TVs

A broadcast plays one video, a file or a link, on several TVs at once, whatever their make:

```sh
beam cast movie.mkv --to living,bedroom   # these TVs (a unique start of a name is enough)
beam cast movie.mkv --all                 # every TV set up
beam cast pause                           # pause, resume, seek and stop go to all of them
beam cast resync                          # every TV to where the leader is
beam cast status                          # each TV and what it's doing
```

Each TV is reached its own way: LG, Samsung, Android TV and other DLNA TVs over DLNA, and a Chromecast or a Google TV with Chromecast built-in over Google Cast. A TV over HDMI-CEC can't take a video, so it's skipped, and said so. A TV that's off is woken where its kind can be (LG, Samsung, Android TV); one that still doesn't answer, or refuses the video, is listed as failed, and the others play on.

The video is made once for all of them: a file the TVs play as it is goes to each of them as it is, and one that needs converting is converted once for the DLNA TVs and once for the Google Cast ones, however many there are. A YouTube link opens in the YouTube app of each LG, Samsung and Google Cast TV (pause and resume reach those; seeking reaches a Google Cast one), and the other TVs get it through yt-dlp.

A TV that starts late (one that had to be woken, or was slow to answer) joins where the leader is, not at the start: a file seeks there once it plays, and a converted video gets a conversion of its own from that point, as the shared one has moved on. A TV still getting ready when the broadcast is stopped never starts, and one getting ready while it's paused waits, then joins on resume. If the conversion fails partway, the TVs playing it say so (failed, not finished), and the place is kept for next time.

The TVs aren't kept in step frame by frame: each buffers on its own, so expect a second or two between them. `beam cast resync` seeks every TV to where the *leader* is: the first TV in `--to`'s order (or the config's, for `--all`) that's playing, not counting one in its own YouTube app. A converted stream starts again from that point on every TV. `beam cast status --json` has a `group` list (each TV's `name`, `kind`, `state`, `message` and `position`) and the `leader`.

A broadcast has no queue: playing something on one TV ends it, and `beam cast next` and the like say so. Libraries (Jellyfin, Plex) and folders play on one TV. In the Cast window on Omarchy and the Mac, the TV buttons (or the *Play on* menu) above the search box pick several TVs, or *All TVs*; `beam web` has *On all TVs* for a pasted link, and its Send to TV page has *All TVs at once*.

### App buttons: your favourites

The remotes (on the Omarchy bar, in the Mac app and `beam web`) have a button for each of your favourite apps, the same list everywhere. Pick them in `~/.config/beam/config`, comma-separated, in any case:

```sh
BEAM_APPS="Netflix, YouTube, Shahid, Plex"
```

Without it you get Netflix, YouTube, Prime Video and Plex. A remote shows only the buttons the current TV can open, and changes them when you switch TVs:

| TV | Which favourites it can open |
|---|---|
| LG | Any app installed on it. Beam asks the TV, and remembers the answer for 10 minutes |
| Samsung | What the TV lists. Many 2020 and newer models won't list their apps; then the apps Beam knows the IDs of |
| Android TV | The apps Beam knows by name, and any package name you put in the list (`com.example.app`), since the protocol can't list what's installed |
| DLNA (casting only) | None |

Beam knows Netflix, YouTube, Prime Video, Plex, Shahid, OSN+, Disney+, Max, Apple TV, Crunchyroll, Paramount+, Hulu, DAZN, Pluto TV, MUBI, Twitch, Spotify, Anghami, YouTube Music, Jellyfin, Kodi, VLC and Moonlight, among others; not every one on every kind of TV. `beam apps` shows what the current TV can open, and why not when it can't (`beam -t bedroom apps` for another TV; `--refresh` asks the TV again; `--json` is what the remotes read):

```text
$ beam apps
favourites (BEAM_APPS) on living_room (lg)
  ok  Netflix          netflix
  ok  YouTube          youtube.leanback.v4
  ok  Shahid           net.mbc.shahid-lgapp
  --  Plex             not installed on the TV
```

`beam app NAME` opens any app the same way, favourite or not. `beam apps --all` lists the apps on the TV (`--json`: `[{"id", "title"}]`), and on LG `beam app` alone does too. On LG that's every app. On Samsung it's the TV's own list, and when the TV won't give one, `beam apps --all` says it can't list its apps rather than guess. On Android TV it needs network debugging (`beam tv adb setup`) and lists the apps with a TV launcher entry (before Android 9, the apps installed beside the system's); without it, `beam apps --all` lists only the apps Beam knows by name, and `--json` fails.

### Scenes

A scene is a file in `~/.config/beam/scenes/` with one `beam` command per line; run it with `beam <name>`. Give it a name that isn't one of beam's commands (`status`, `web`, `mcp`, `youtube`, ...): the command would run instead. `beam scenes` and `beam doctor` say when a scene's name is a command (newer ones include `app`, `close`, `input`, `key`, `notify`, `pipe` and `remote`), so you can rename it. A scene called `youtube`, from before that was a command, still runs as `beam youtube` with nothing after it. See [`examples/scenes/movie`](../examples/scenes/movie):

```sh
mkdir -p ~/.config/beam/scenes
cp ~/dev/beam-tv/examples/scenes/movie ~/.config/beam/scenes/   # from a source checkout
beam movie
```

The packages carry the examples too: `/usr/share/beam-tv/examples` from the AUR, `$(brew --prefix)/share/beam-tv/examples` from Homebrew.

### A sleep timer

`beam tv off --in 45m` turns the TV off in 45 minutes. The time is `90s`, `45m`, `1h30m`, or a plain number of minutes (up to a day). `beam tv off --cancel` stops it, and setting a new one replaces it. Turning the TV off through Beam in any other way (`beam tv off`, a scene, the Off switch on the bar, the Mac app or the phone remote) cancels its timer too, so a TV you turn back on later isn't switched off in the middle of a show.

```sh
beam tv off --in 45m             # off in 45 minutes
beam -t bedroom tv off --in 1h   # the bedroom TV, in an hour
beam tv off --cancel             # never mind
```

The timer keeps running after you close the terminal. On Linux it's a systemd user timer (`systemctl --user list-timers 'beam-sleep-*'` shows it), set for a clock time so it still fires when the laptop wakes from sleep. On a Mac, or without systemd, a small background process waits instead. Each TV has its own timer, and it turns off the TV it was set for, even if you switch the default TV with `beam use` meanwhile. `beam forget` stops the timer of the TV it removes. A timer turns off only the TV it was set for: when no TV has exactly that name any more, or the name is another TV's by then, it turns nothing off, and [the log](#the-log) says so. A TV with a new address is still the same one when Beam has its MAC address. A timer ends when you log out or restart.

`beam status` shows it (`sleep:   off in 32 min`), and so does `beam status --json`, as `sleep_at` (when, with the time zone) and `sleep_in` (seconds left) on the TV. While it runs, the Omarchy panel, the Mac menu-bar app and the phone remote say *Off in 32 min* and can cancel it.

### See the TV's screen from the laptop

On an LG TV, or an Android TV with [network debugging](#android-tv-network-debugging-adb), `beam shot` saves a screenshot to `~/Pictures` (`beam shot - | wl-copy` copies it instead), and `beam peek` opens a window that follows the TV's screen at about one frame a second (it needs `mpv`). The camera and eye buttons at the top of the Remote window do the same. The TV hides protected video (Netflix, Prime Video, live TV, HDMI inputs) from both, so those come out black.

### Android TV: network debugging (ADB)

An Android TV works without anything extra: power, keys, apps, typing and YouTube go over the protocol Google's own phone remote uses. Turning on the TV's **network debugging** adds more, the way LG's Developer Mode does for LG. It's optional; `beam setup` asks about it after pairing, and `beam tv adb setup` walks you through it any time:

| With network debugging | Command |
|---|---|
| Screenshots, and a window that follows the screen | `beam shot`, `beam peek` |
| The apps on the TV's home screen (its launcher; an app without a TV launcher entry isn't listed), and any of them by name | `beam tv apps`, `beam app jellyfin` |
| What's playing in any app that says (YouTube, Netflix, Plex, Spotify, ...): title, state and position | `beam tv playing`, `beam status`, the remote's playbar |
| Jumping in what's playing | `beam tv seek +60`, `beam tv seek 42:00` |
| Typing into a field the remote's keyboard misses | `beam type --adb "text"` (it falls back by itself) |
| Moonlight straight into the stream | `beam screen` ([wireless screen](wireless-screen.md#by-hand-android-tv)) |
| Stopping an app | `beam close netflix` |

To turn it on:

1. On the TV, open **Settings > System > About** (on some TVs, *Device Preferences > About*) and press OK on **Android TV OS build** (or *Build*) seven times, until it says you're a developer.
2. In **Settings > System > Developer options**, turn on **USB debugging**, then **Wireless debugging** if it's there (Android 11 and newer: Google TV Streamer, recent Sony and TCL sets) or **Network debugging** (Android 9 and 10, Nvidia Shield). A Chromecast with Google TV needs only USB debugging.
3. Run `beam tv adb setup`. With Wireless debugging, choose *Pair device with pairing code* on the TV and type the port and the 6-digit code it shows. Then Beam needs the *connection* port, which is another one: the one after the address under *IP address & Port* on the Wireless debugging screen. It finds it by itself on most networks, and asks when it can't. `beam tv adb pair <pairing port> <code>` does the pairing without questions; if it then says to connect, run `beam tv adb connect <connection port>`. Otherwise Beam connects on port 5555 and the TV asks **Allow USB debugging?**: tick *Always allow from this computer* and choose OK.

It needs `adb`, from Android's platform-tools ([install](install.md#what-you-need)). Beam saves `adb=1` on the TV's line in the config; adb keeps its own key in `~/.android`, and nothing else is stored. `beam tv adb status` checks it, and `beam tv adb off` stops Beam using it (turn it off on the TV too if nothing else needs it: anyone on your network who gets the TV to accept their computer can control it this way).

What to expect:

- **Positions without a length.** Android tells which app plays what and where, but not how long it is, so the remote shows the title and the position, without a seek bar.
- **Seeking steps.** Android has no command to jump to a time, so `beam tv seek` presses fast-forward or rewind, checks where the app landed, and repeats, a few rounds at most. That's best effort: it gets within a few seconds of a nearby time, but an app that jumps 10 seconds a press can't cross an hour this way, so a long jump may end short; Beam then says where it got to (run it again, or seek in the app). An app that doesn't skip with those keys can't be sought this way, and Beam says so.
- **App names.** Android only gives app names to programs on the TV, so Beam names the apps it knows (Netflix, Plex, ...) and makes the rest from the package (`com.hbo.hbonow` is "Hbonow"); `beam tv apps` lists both.
- **Typing over adb** takes plain ASCII; other text goes through the remote's keyboard path.
- **Notifications** (`notify`) stay LG's: Android TV shows no pop-up for a notification posted from outside an app, and Beam installs nothing on the TV.

### The touchpad on an Android TV

Android TV has no pointer, so in the Remote window (on Omarchy and the Mac) the touchpad moves the focus instead: swipe for arrow keys, click for OK, right-click for Back, and scroll a row at a time. The speed (`[` and `]`) sets how far a swipe goes for each arrow. It needs nothing extra.

### Closing an app (LG)

`beam close netflix` closes an app. If it was on screen and Beam opened it (`beam app`, `beam youtube`, or a link with `beam open`) over another app or an HDMI input, the TV goes back to that one, as long as that was in the last 12 hours. That is best effort: if the TV didn't say what was on when the app opened, or won't reopen it, it stays at Home. Otherwise the TV shows its Home screen, as it does when you close an app with the remote. `beam close --home netflix` doesn't go back, so the TV stays on Home. Closing an app that runs in the background leaves what's on screen as it is, with or without `--home`. Beam keeps what was on before in `~/.local/state/beam/lg-previous.json`, readable only by you.

### YouTube search on the TV (LG)

The remote window searches YouTube on the computer and lists the results in the remote. To see them on the TV instead, full screen, the way the TV's own search shows them, press **Shift+Enter** in the remote's type box (or its **Search on TV** button): the TV's YouTube app opens its results page for what you typed, and the remote goes back to its keys, so the arrows and Enter pick a video there. The Mac app has the same button (Shift-Return), and `beam web` a **Search on TV** button.

From the terminal:

```sh
beam youtube search --on-tv "nature documentary"
printf '%s\n' "$QUERY" | beam youtube search --on-tv --stdin   # kept out of the process list
beam tv key DOWN ENTER                                         # then pick one
```

It works on LG TVs: their YouTube app takes a search link when it's launched. If YouTube wasn't open, it starts it and asks again once it's up (about ten seconds), unless you've switched to another app by then; if the TV is off and its MAC address is saved, it wakes it first. Other kinds of TV say it isn't supported (exit status 2). A link isn't searched for: pasted into the remote's box, it plays (a YouTube video in the TV's YouTube app), and `--on-tv` refuses one. Without `--on-tv`, `beam youtube search "query"` lists the results in the terminal, one JSON line per video, with any kind of TV or none (it needs only yt-dlp).

### Screen off (LG)

`beam tv screen off` darkens an LG TV's panel and keeps the sound playing. While the screen is off, the TV counts as on: `beam status --json` says `"on": true` with `"screen_off": true`. The Omarchy panel and its remote say *TV on · screen off*; the Mac menu-bar app and the phone remote say *On · screen off*. Their power switch stays on and turns the TV off, and the volume still works. `beam tv screen on` or `beam tv on` brings the picture back, and so do the screen row in the Omarchy panel and the Mac app and the screen button in the Omarchy remote.

### Coming from `lgtv`

Beam used to install `lgtv`, a Python command for LG TVs. It's gone: every LG command now runs in Beam's Go core, through `beam`. Error messages still start with `lgtv:`, and settings, pairing keys, `LGTV_HOST` and the `lgtv-devmode-renew` timer stay as they were. In scripts, scenes and shortcuts:

| `lgtv` (removed) | `beam` |
|---|---|
| `lgtv <command> ...` | `beam tv <command> ...`: every command, with the same arguments and output |
| `lgtv status`, `on`, `off`, `vol`, `mute`, `unmute` | `beam status`, `beam on`, ... (with a speaker linked, `beam vol` and `beam mute` are the speaker's; `beam tv vol` is still the TV's) |
| `lgtv app`, `close`, `input`, `key`, `notify`, `open`, `type`, `gridtype`, `shot`, `peek`, `play`, `pause`, `stop`, `ff`, `rew`, `pair`, `remote`, `pipe` | `beam app`, `beam close`, ... (or `beam tv app`, ...) |
| `lgtv youtube <url\|id>` | `beam youtube <url\|id>` |
| `lgtv ytsearch [--on-tv] <query>` | `beam youtube search [--on-tv] <query>` (or `beam tv ytsearch`) |
| `lgtv devmode renew\|status\|fetch\|set <token>\|gui` | `beam devmode ...` (`beam devmode renew` renews every LG TV's session) |
| `lgtv apps` | `beam tv apps` (`beam apps --all` lists them too; `beam apps` is your favourites) |
| `lgtv screen off\|on`, `lgtv host`, `lgtv foreground` | `beam tv screen off\|on`, `beam tv host`, `beam tv foreground` (`beam screen` is the wireless screen) |
| `lgtv cast <file>` | `beam cast <file>` |
| `LGTV_HOST=<ip> lgtv ...` | `LGTV_HOST=<ip> beam tv ...`: `LGTV_HOST` still picks an LG TV by address |

The output is the same but for two things: `beam tv --help` is beam's own list, and the hints in messages name `beam tv` commands (`see: beam tv apps`, ``run `beam tv devmode fetch` ``). `beam doctor` points out a systemd user unit of yours that still runs `lgtv`.

### Coming from `samsungtv`

`samsungtv`, the Python command for Samsung TVs, is gone too: every Samsung command now runs in Beam's Go core, through `beam`. You don't have to pair again. Error messages still start with `samsungtv:`, and settings, the saved pairing and `SAMSUNGTV_HOST` stay as they were. In scripts, scenes and shortcuts:

| `samsungtv` (removed) | `beam` |
|---|---|
| `samsungtv <command> ...` | `beam tv <command> ...`: every command, with the same arguments and output, but for those below |
| `samsungtv status`, `on`, `off`, `vol`, `mute`, `unmute` | `beam status`, `beam on`, ... (with a speaker linked, `beam vol` and `beam mute` are the speaker's; `beam tv vol` is still the TV's) |
| `samsungtv app`, `input`, `key`, `open`, `youtube`, `play`, `pause`, `stop`, `ff`, `rew`, `pair`, `remote` | `beam app`, `beam input`, ... (or `beam tv app`, ...) |
| `samsungtv pair <ip>` | `beam setup <ip>` for a first Samsung TV. With one as the current TV, `beam pair <ip>` also works: it pairs the TV there, adds it and makes it the current one (with an LG TV as the current one, it says to use `beam setup <ip>`) |
| `samsungtv find` | `beam discover` (`beam tv find` runs it): every TV and speaker, in `beam discover`'s format |
| `samsungtv apps` | `beam tv apps` (`beam apps --all` lists the TV's own list only; `beam apps` is your favourites) |
| `samsungtv host` | `beam tv host` |
| `samsungtv cast <file>` | `beam cast <file>` |
| `SAMSUNGTV_HOST=<ip> samsungtv ...` | `SAMSUNGTV_HOST=<ip> beam tv ...`, with a Samsung as the current TV: `SAMSUNGTV_HOST` still points it at another address |

`samsungtv` was always a Samsung TV's; `beam tv` is the current TV's, whatever its kind. With several TVs, name the Samsung: `beam -t <name> tv <command>`.

Two things differ besides the help and the hints, which name `beam` commands: `find` is `beam discover`, and what a Samsung TV can't do (`notify`, `screen`, `close`, `type`, `gridtype`, `shot`, `peek`, `pipe`) says so as `beam: the <tv> (samsung) can't ...`, exit 2, where `samsungtv` exited 1. `beam doctor` points out a systemd user unit of yours that still runs `samsungtv`.

### Coming from `cectv`

Beam used to install `cectv`, a Python command for a TV over HDMI-CEC. It's gone: its commands now run in Beam's Go core, through `beam`. Error messages still start with `cectv:`, and settings (`BEAM_TV_<name>="cec ..."`) and `CECTV_ADAPTER` stay as they were. In scripts, scenes and shortcuts:

| `cectv` (removed) | `beam` |
|---|---|
| `cectv <command> ...` | `beam tv <command> ...`: every command, with the same arguments and output |
| `cectv find [--json]` | `beam adapters [--json]`, which needs no TV set up (`beam tv find` works too, on an HDMI-CEC TV) |
| `cectv status`, `on`, `off`, `vol`, `mute`, `unmute` | `beam status`, `beam on`, ... (with a speaker linked, `beam vol` and `beam mute` are the speaker's; `beam tv vol` is still the TV's) |
| `cectv input`, `key`, `play`, `pause`, `stop`, `ff`, `rew`, `remote`, `pipe` | `beam input`, `beam key`, ... (or `beam tv input`, ...) |
| `cectv next`, `prev`, `host` | `beam tv next`, `beam tv prev`, `beam tv host` |
| `CECTV_ADAPTER=<port> cectv ...` | `CECTV_ADAPTER=<port> beam tv ...`, with an HDMI-CEC TV picked |

What differs: what HDMI-CEC can't do (apps, links, typing) is said as for any other TV, with exit code 2 (`beam: the desk (cec) can't open apps`), and the hints in messages name `beam` commands. `beam doctor` points out a systemd user unit of yours that still runs `cectv`.

### Coming from `androidtv`

`androidtv`, the Python command for Android TV and Google TV, is gone too: every command now runs in Beam's Go core, through `beam`. You don't have to pair again (but for the case below), or set up network debugging again: the certificate and key in `~/.config/beam/keys`, the TV's `mac=`, `adb=1` and `adbport=`, and `ANDROIDTV_HOST` are used as they were. Error messages still start with `androidtv:`. In scripts, scenes and shortcuts:

| `androidtv` (removed) | `beam` |
|---|---|
| `androidtv <command> ...` | `beam tv <command> ...`: every command, with the same arguments, but for those below |
| `androidtv status`, `on`, `off`, `vol`, `mute`, `unmute` | `beam status`, `beam on`, ... (with a speaker linked, `beam vol` and `beam mute` are the speaker's; `beam tv vol` is still the TV's) |
| `androidtv app`, `close`, `input`, `key`, `open`, `type`, `youtube`, `shot`, `peek`, `play`, `pause`, `stop`, `ff`, `rew`, `remote`, `pipe` | `beam app`, `beam close`, ... (or `beam tv app`, ...) |
| `androidtv pair` | `beam -t <name> pair` (`beam pair` with it as the current TV) |
| `androidtv pair <ip>` | `beam setup <ip>`. With an Android TV as the current TV, `beam pair <ip>` also works: it pairs the TV there, adds it and makes it the current one |
| `androidtv apps` | `beam tv apps` (`beam apps --all` lists them too; `beam apps` is your favourites) |
| `androidtv ytsearch <query>` | `beam youtube search <query>` (or `beam tv ytsearch`) |
| `androidtv adb setup\|status\|pair\|connect\|off` | `beam tv adb ...` |
| `androidtv playing`, `seek`, `next`, `prev`, `moonlight`, `foreground`, `host` | `beam tv playing`, ... |
| `androidtv cast <file>` | `beam cast <file>` |
| `ANDROIDTV_HOST=<ip> androidtv ...` | `ANDROIDTV_HOST=<ip> beam tv ...`, with an Android TV as the current TV: `ANDROIDTV_HOST` still points it at another address |

One case where you do pair again: `androidtv pair <ip>`, for a second TV, could save that TV's MAC address on the first one's line. Beam now checks the MAC address, so it says `a different device answers at <ip> than the one saved for <name>`. If it's the right TV, run the command it gives (`beam -t <name> pair`) once. Beam can't tell this from two TVs that swapped addresses, so it asks rather than guess.

The output is the same but for a few errors, which are said as for every other TV: what an Android TV can't do (`beam notify`, `gridtype`, `beam tv screen off`) is `beam: the <name> (androidtv) can't ...` with exit 2, a connection lost partway is an error rather than a silent success, `beam vol` goes to 100 at most, and links and typed text are never repeated in an error. `beam off --in 5m` sets a sleep timer, where `androidtv off --in 5m` turned the TV off at once. `beam doctor` points out a systemd user unit of yours that still runs `androidtv`.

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

### From Jellyfin or Plex

Beam casts from a Jellyfin or Plex server as well as from your own files. Set the server up once:

```sh
beam library add jellyfin http://192.168.1.10:8096   # asks for your user and password, once
beam library add jellyfin http://192.168.1.10:8096 --api-key   # or paste an API key (Dashboard > API Keys)
beam library add plex http://192.168.1.11:32400      # asks for a Plex token
```

- **Jellyfin**: the password is typed without echo, sent to the server only, and never saved; Beam keeps the token the server hands back. With `--api-key`, add `--user NAME` to see that user's resume points.
- **Plex**: Beam needs a Plex token. In Plex Web, open any movie, pick *Get Info* from its `...` menu, then *View XML*: the address that opens ends in `X-Plex-Token=...`, and that's the token ([Plex's own guide](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/)). Plex calls a token found this way temporary: if the library stops answering (*refused Beam's sign-in*), run `beam library add plex URL` again with a fresh one. To revoke it, sign the device out under *Authorized Devices* on plex.tv.
- `--name NAME` names the library (it defaults to `jellyfin` or `plex`), so you can add more than one. `beam library list` shows them, `beam library remove NAME` forgets one and its token (and signs a password sign-in out of Jellyfin).

Then:

```sh
beam library search arrival        # movies and episodes; a show brings its episodes
beam library recent                # what was added last
beam cast --library jellyfin:5c0e…  # play one (the id from the first column)
beam cast --folder --library jellyfin:5c0e…   # an episode, then the rest of its season
```

`--json` gives each item's `id`, `src` (what `beam cast` and `cast play` take: `library:<name>:<id>`), `title`, `year`, `show`, `season`, `episode`, `duration`, `position` (where you stopped), `subtitles`, `thumb` (a thumbnail Beam saved in `~/.cache/beam/thumbs`), `added` (when it was added to the server, in Unix seconds) and `stream` (the server's direct-play address, without the token). A query that starts with `-` goes after `--`: `beam library search -- -30-`. With `--stdin`, the query is the first line of stdin instead, kept out of the process list (the Omarchy caster and the Mac app search that way).

When the TV can play the file as it is, it fetches it from the server itself, so seeking is as quick as with a file of your own; anything else, and anything from an `https://` server (TVs' players rarely speak HTTPS) or one added as `localhost`, streams through Beam and is converted as for a link. External subtitles come along. Playing an item again resumes where you stopped in Beam, or else where the server says you stopped (Beam doesn't report your position back to the server). In the Cast window on Omarchy and the Mac, the switch above the search box picks *This computer* or a library (`l` on Omarchy), and the search goes to the server. If the caster was running when you updated Beam to a version with libraries, run `beam cast quit` once, so the new one takes over.

### From your phone

`beam web` turns any phone or tablet on your Wi-Fi into a remote, with nothing to install: power, the TV switcher, volume, scenes, the D-pad, play and pause, the app buttons, typing on the TV, YouTube search, links to play (a YouTube video in the TV's YouTube app, any other link cast), what's casting, and the sleep timer, if one runs (with a button to cancel it). It prints a private link (and a QR code, if `qrencode` is installed); open it on the phone and add the page to the home screen. Ctrl+C stops it.

<p align="center">
  <img src="../assets/web-remote.png" width="260" alt="Beam's remote on a phone: the TV's power, two TVs, the speaker volume, scenes, what's casting and a round D-pad">
</p>

- Only the link opens it: it carries a key, kept in `~/.local/state/beam/web-token`. `beam web --new-token` makes a new one and signs every phone out, even while `beam web` is already running in another terminal: the running server takes the new key on the next request, and the command prints the new link. Open it and add the page to the home screen again.
- It listens on this machine's address on your network, port 8770 (`--port` to change it, `--host` for another address; with `--host 0.0.0.0` it listens on every network and the link uses this machine's address on yours). If ufw is on, allow your network, e.g. `sudo ufw allow from 192.168.1.0/24 to any port 8770 proto tcp`. On a Mac, allow Python's incoming connections when macOS asks.
- `beam -t bedroom web` keeps the page on one TV; otherwise it follows the current TV and can switch.
- Typing and YouTube search need an LG or Android TV; **Search on TV**, which shows the results on the TV itself, an LG TV. A TV over HDMI-CEC gets the D-pad, power, volume and play/pause, without the app buttons.

### From the browser

The **Send to TV** extension, for Firefox and Chrome (and Edge, Brave and other Chromium browsers), sends the page you're on to the TV in a click: a YouTube video, any site yt-dlp plays, or a plain video file. Its button picks the TV and plays now or adds to the queue, and on a YouTube video it can start where you are. Right-click a link or a video for **Send to TV** or **Add to the TV's queue**.

It goes through `beam web`, so that must be running, on this computer or another one on the Wi-Fi:

1. Load the extension from the repo's [`extension`](../extension/README.md) folder (it isn't in the add-on stores yet): in Chrome, `chrome://extensions`, **Developer mode**, **Load unpacked**; in Firefox, `about:debugging`, **Load Temporary Add-on**, `extension/manifest.json`.
2. Run `beam web` and paste the link it prints into the extension's options page. It checks the link and lists your TVs.

When `beam web` isn't running, the extension says so (*start it with `beam web`*); after `beam web --new-token` it says the pairing was rejected, and you paste the new link. The key stays in the browser's extension storage and goes only to the `beam web` you paired, in a header; the page's link goes in the request's body, and `beam web` hands it to `cast` on stdin, never on a command line. The extension asks for no access to your sites: only to the tab you click it on, when you click.

**The bookmarklet**, for a browser without the extension: after pairing, the options page shows a **Send to TV** link to drag to the bookmarks bar. Clicking it opens a small window from `beam web` with the page and the same choices. It carries no key: open `beam web`'s link once in that browser, which signs it in as it does a phone.

Scripts can use the same endpoint, `POST /cast` with the key in the `X-Beam-Token` header and a JSON body `{"url": ..., "mode": "now"|"queue", "tv": NAME, "start": SECONDS}` (or `"all": true` instead of `tv`: every TV at once); [the extension's README](../extension/README.md#the-api-it-uses) has the details. A YouTube link's own `t=` (`t=90`, `t=1m30s`) also works with `beam cast`: the video starts there.

### From an AI agent

Beam comes with an [agent skill](../skills/beam/SKILL.md), so you can ask an AI agent instead of typing: *"put the movie scene on"*, *"bedroom TV to 15"*, *"find the new Veritasium video and play it on the living room TV"*. The skill teaches the agent Beam's commands, how to find your TVs, speakers and scenes, and which commands to ask you about first (forgetting a TV, the firewall, the wireless screen). It doesn't give the agent anything new: it runs the same `beam` commands you would, on your machine.

In Claude Code:

```text
/plugin marketplace add eyadsibai/beam-tv
/plugin install beam@beam-tv
```

For other agents that read `SKILL.md` files, `npx skills add eyadsibai/beam-tv`, or copy the `skills/beam` folder into the agent's skills folder: it's in the repo, at `/usr/share/beam-tv/skills/beam` from the AUR, and at `$(brew --prefix)/share/beam-tv/skills/beam` from Homebrew. Beam itself has to be installed and set up (`beam setup`) first.

#### Any MCP app: `beam mcp`

Apps that don't load skills, such as Claude Desktop, Cursor and VS Code, can use Beam through MCP instead. `beam mcp` is a small MCP server that the app starts itself; you don't run it. It gives the app these tools: `status`, `list_tvs`, `list_speakers`, `power_on`, `power_off`, `volume`, `open_app`, `press_key`, `type_text`, `run_scene`, `cast`, `cast_control` (pause, resume, next, prev, stop, status), `youtube_search` and `youtube_play`. `list_tvs` and `list_speakers` take no arguments, and `cast_control` acts on the one cast queue wherever it plays; the others take an optional `tv`, the name of one of your TVs. Each one runs the matching `beam` command and checks its arguments first: only your own TVs and scenes, keys from the remote's list, volume 0 to 100, and a video file to cast that exists (or a web link).

Turning a TV off (`power_off`) and running a scene carry MCP's hint that they change things, which apps use to decide when to ask you first; whether yours asks depends on the app and its settings. Turning the TV on, the volume and casting don't carry it. There are no tools for the wireless screen, Developer Mode, setup or the firewall.

Use the full path to `beam` (`command -v beam` prints it) when the app doesn't start from a terminal, as Claude Desktop and Cursor don't: their `PATH` may not have it.

Claude Desktop, in `claude_desktop_config.json` (Settings > Developer > Edit Config):

```json
{
  "mcpServers": {
    "beam": { "command": "/full/path/to/beam", "args": ["mcp"] }
  }
}
```

Cursor, in `~/.cursor/mcp.json` (or `.cursor/mcp.json` in a project): the same `mcpServers` block.

VS Code, in `.vscode/mcp.json`:

```json
{
  "servers": {
    "beam": { "type": "stdio", "command": "/full/path/to/beam", "args": ["mcp"] }
  }
}
```

Claude Code (the skill above does more there, but MCP works too):

```sh
claude mcp add beam -- beam mcp
```

`beam -t bedroom mcp` makes the bedroom TV the default for every tool. The server speaks MCP 2026-07-28, and the earlier versions that start with `initialize` (2024-11-05 to 2025-11-25).

## Everything Beam does

| Area | Commands |
|---|---|
| Setting up | `beam setup` finds, pairs and names your TVs and speakers; `beam tvs`, `beam use`, `beam link`, `beam forget` |
| Checking | `beam doctor` checks the whole setup (tools, config, pairing, each TV and speaker, casting and the firewall, the wireless screen) and says what to fix; it changes nothing |
| The remote | `beam on`, `off`, `vol`, `input`, `app`, `close`, `key`, `notify`, `play`, `pause`, `stop`, `ff`, `rew`, `type` (and on LG `gridtype`, for Plex's, Prime Video's and Shahid's own letter grid), `open <url>` (the TV's browser), `pair`, `beam youtube`, and `beam remote`, a full remote in the terminal (with a mouse pointer on LG). `beam tv --help` lists what your TV can do. Over HDMI-CEC (Linux): power, volume, keys and `beam input`, which switches the TV to this computer |
| App buttons | `beam apps` lists your favourite apps (`BEAM_APPS`) and which of them the current TV can open ([more](#app-buttons-your-favourites)); `beam apps --all` lists the apps on the TV (on Android TV, with network debugging) |
| Casting | `beam cast` plays files, folders and links with subtitles, in a queue that resumes, over DLNA or Google Cast; `beam cast pause`, `resume`, `next`, `prev`, `seek`, `status`, `stop` and `quit` control it (to cast a file with one of those names, write `./next`). `--to living,bedroom` or `--all` plays one video on several TVs at once ([more](#one-video-on-several-tvs)) |
| Media servers | `beam library add jellyfin URL` or `beam library add plex URL` once, then `beam library search`, `beam library recent` and `beam cast --library ID` ([more](#from-jellyfin-or-plex)) |
| Sleep timer | `beam tv off --in 45m` turns the TV off later (`90s`, `45m`, `1h30m`, or a number of minutes), even after the terminal closes; `beam tv off --cancel` stops it ([more](#a-sleep-timer)) |
| Sound | `beam vol`, `beam mute`: the TV's speaker, or the speaker linked to it (Sonos, HEOS, MusicCast). On an LG TV, `beam mute` and `beam unmute` wait (up to 3 seconds) until the TV says it took the change, so a mute and an unmute straight after it end unmuted; when the TV doesn't say in time, they print `mute sent; the TV hasn't confirmed it yet` |
| Seeing the TV | `beam shot` saves a screenshot, `beam peek` follows the screen in a window (LG, and Android TV with [network debugging](#android-tv-network-debugging-adb)) |
| What's playing | `beam tv playing`, `beam tv seek` (Android TV with network debugging; on LG, YouTube's position shows in the remote) |
| The wireless screen | `beam screen extend` or `mirror`, `beam screen off` (Linux, and an LG or Android TV; `beam screen setup` checks and pairs; [setup](wireless-screen.md#the-tv-as-a-wireless-screen)) |
| Scenes | `beam movie` runs `~/.config/beam/scenes/movie`; `beam scenes` lists them |
| Media keys | `beam mpris` puts the TV in your desktop's media keys and player widget (Linux) |
| Phones | `beam web` serves a remote page to phones and tablets on your Wi-Fi ([more](#from-your-phone)) |
| Browsers | The Send to TV extension and bookmarklet send the page you're on to the TV through `beam web` ([more](#from-the-browser)) |
| AI agents | Ask Claude Code or another agent to do any of this; [the skill](#from-an-ai-agent) teaches it the commands, and `beam mcp` serves them to MCP apps such as Claude Desktop and Cursor |
| Windows | The [Omarchy bar widget](omarchy-and-mac.md#on-the-omarchy-bar) with a floating remote and caster, in English and Arabic, and the [Mac menu-bar app](omarchy-and-mac.md#on-a-mac-the-menu-bar-app) |

<details>
<summary>Every <code>beam</code> command, as <code>beam --help</code> prints them</summary>

```text
beam [-t TV] [-s SPEAKER] <command>
                            -t picks a TV and -s a speaker by name for this command
                            (or BEAM_TV= / BEAM_SPEAKER= in the environment; BEAM_SONOS= too)
beam <tv> <command>         the same, naming the TV first: beam bedroom vol 20 (the start
                            of its name does, when no other TV's starts the same: beam bed off)

beam setup [ip]             find the TVs and speakers on the network, pair, name and save them
beam tvs | speakers         what's set up (* marks the TV commands go to)
beam use <tv>               make this the TV commands go to
beam link <speaker|none>    send the current TV's volume and mute to this speaker
beam forget <tv>            remove a TV, its pairing key and its sleep timer
beam discover [--json]      just list the TVs and speakers found on the network
beam adapters [--json]      list this computer's HDMI-CEC adapters (Linux)
beam status [--json]        TV power/app/volume + speaker volume (--json: for the bar widget)
beam doctor [--json]        check the whole setup and say what to fix (changes nothing)
beam on | off               turn the TV on (Wake-on-LAN where it needs it) or off
beam tv <args>              the remote: on, off, key, app, input, youtube, ... (beam tv --help)
beam tv off --in <time>     a sleep timer: turn the TV off in 90s, 45m, 1h30m or N minutes,
                            even after the terminal closes (a new one replaces it)
beam tv off --cancel        stop the TV's sleep timer
beam youtube <url|id>       play a YouTube video on the TV (--stdin: the link on stdin)
beam youtube search [--on-tv] <query>
                            search YouTube: one JSON line per video, or with --on-tv, in the
                            TV's own YouTube app, its results filling the screen to pick with
                            the arrows (LG); --stdin takes the search from stdin
beam apps [--json] [--refresh]
                            your favourite apps (BEAM_APPS) and which of them this TV can open
beam apps --all [--json]    the apps on the TV (--json: [{"id", "title"}]; Android TV: with network debugging)
beam app [<name|id>] [--params JSON]
                            open an app on the TV (beam app netflix); on LG, with no name,
                            list the TV's apps
beam close [--home] <app>   close an app; when it was on screen, go back to what was on
                            before beam opened it (--home: stay on the Home screen)
beam input [<n|name>]       list the TV's inputs, or switch to one (beam input 2: HDMI 2)
beam key <key>...           press remote keys: up, down, left, right, enter, back, home, ...
beam notify <message>       show a message on the TV (LG)
beam sonos <command>        Sonos control: volume [N], relative_volume N, mute [on|off],
                            playback; with soco-cli installed, any of its commands too
beam vol [N|up|down]        volume: the TV's own, or the speaker linked to it
                            (Sonos, Denon/Marantz HEOS or Yamaha MusicCast)
beam mute | unmute
beam remote                 a remote in this terminal: arrows, OK, back, home, volume,
                            typing where the TV takes it, and on LG its pointer (q quits)
beam pipe                   one connection driven from stdin, for the bar widget: keys,
                            pointer and text in, what changes on the TV out as JSON lines
beam cast <file|dir|url>... play videos on the TV, with subtitles, in a queue that resumes
                            (--stdin: one a line on stdin, kept out of beam's and cast's
                            command lines; ffprobe and ffmpeg still get a file's path)
beam cast --library <id>... play from a Jellyfin or Plex library (ids from beam library)
beam cast <file|url> --to A,B | --all
                            one video on several TVs at once, or on every TV, of any make;
                            pause, seek, stop then go to all of them, and resync lines them up
beam seek <secs|H:MM:SS>    jump to a point in what's being cast
beam videos                 recent videos to cast, as JSON (for the bar widget)
beam gui                    open the caster window (library, queue, links)
beam library add <jellyfin|plex> <url>
                            set up a Jellyfin or Plex server to cast from (signs in once)
beam library search <query> [--json]
                            find movies and episodes there, to play with beam cast --library
beam library recent [--json]  what was added last; beam library list, remove <name>
beam screen [on|off|toggle|extend|mirror|audio|headless|status|pair]
                            an LG or Android TV as a wireless 4K extra screen, or mirroring
                            this one (Sunshine + Moonlight)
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
beam web [--port N] [--host ADDR] [--new-token]
                            a remote for phones and tablets on your network: prints a
                            private link (and a QR code with qrencode); Ctrl+C stops it
beam mcp                    an MCP server on stdin/stdout, so AI apps (Claude Desktop,
                            Cursor, VS Code, ...) can control the TV; the app starts it
```

</details>

## The log

Every part of Beam writes one log, `~/.local/state/beam/beam.log` (under `$XDG_STATE_HOME` when it's set; the same path on a Mac), readable only by you. Past 1 MB it moves to `beam.log.1`, and one older file is kept. Each line is one event:

```text
2026-12-11T15:48:11.120+0300 beam INFO [4242] tv youtube: exit 0 in 3.02s
2026-12-11T15:49:02.513+0300 beam ERROR [4310] tv volume: exit 1 in 4.10s: the TV doesn't answer; is it on?
2026-12-11T15:49:02.400+0300 plugin WARN [2210] beam tv volume: exit 1: lgtv: the TV doesn't answer; is it on?
2026-12-11T15:50:10.004+0300 cast INFO [5120] playing (url, 1 of 3)
2026-12-11T15:51:00.871+0300 web INFO [6001] POST /api/key 200 in 0.31s from 192.168.1.50
```

The time, the part of Beam (`beam`, `beam-core`, `lgtv`, `samsungtv`, `androidtv` and `cectv` (what an LG, Samsung, Android or HDMI-CEC TV's commands log as), `cast`, `dlna`, `web`, `web-page`, `mcp`, `mpris`, `sonos`, `speaker`, `sleep`, `library`, `plugin`, `mac`, ...), the level, the process and what happened. Each `beam` command gets a line as it ends, whoever ran it (you, the bar, a remote, `beam web`, an AI app through `beam mcp`): its command words, exit code and time, and its last error when it failed. Commands the bar asks every few seconds (`beam status`, `beam tv status`) get one only when they fail. The tools add their errors, crashes with their tracebacks, and events such as a cast starting or stopping; `beam web` adds a line per request (its path without the query) and errors in the page.

```bash
beam logs                       # the last 50 lines
beam logs -f                    # and what comes, as it comes
beam logs -n 200 --level WARN   # the last 200 warnings and errors
beam logs --component cast      # just the caster
beam logs --bundle              # for a bug report: ~/beam-log-<time>.txt, with addresses and names taken out
beam logs --bundle --keep-ips   # the same, keeping the IPv4 addresses
beam logs --debug-on            # DEBUG lines too, until beam logs --debug-off
BEAM_DEBUG=1 beam tv ytsearch cats   # DEBUG lines for one command
```

DEBUG lines add detail: yt-dlp's errors, the LG connection's timings, the requests the page polls with. `beam logs --debug-on` keeps them on with `BEAM_LOG_DEBUG=1` in your config. A read-only config (one home-manager writes, say) can't be changed this way: it says so, and you set `BEAM_LOG_DEBUG=1` where the config comes from.

**Never in the log:** links, searches, text typed on the TV, file names and paths (of videos, subtitles, screenshots or anything else), library titles, quoted text, anything sent on stdin, pairing keys, tokens (the web link's included), passwords or MAC addresses. How:

- A line is built from Beam's own words (a command's words, `tv youtube`, never what followed; a state; a count; the web's method and path) and, where it says why something failed, free text: an error's message, a tool's last line on stderr, what the bar or the Mac app sends.
- Free text always goes through one redactor, the same in every part of Beam (bash, Python, Go and the Mac app, held to one table of cases in `tests/redact_corpus.json`). It replaces links (percent-encoded ones too) with "the link" and a video's id (`?v=…`, `[youtube] …:`) with "an id"; quoted text (`'…'`, `"…"`, `“…”`, `‘…’`, `«…»`) with the quotes around "…"; paths and file names with "a file"; what follows "no such file", "can't read", "can't open", "no videos in", "has no file for" and the like, up to the next `: `, with "…"; MAC addresses (any form) with "the MAC"; long keys and tokens with "a key"; the value of any `token=` or `token%3D` (a Samsung TV's connection link has its pairing token there), and a token-like value after `token:` (6 or more letters, digits, `_` or `-`, with a digit), with "…"; and, in Python and Go, the TV pairing keys and tokens kept in `~/.config/beam/keys/` (a link there to a file elsewhere, as sops-nix and agenix make, is followed) wherever they appear, even next to an escape such as `%22` or `\n`, so a Samsung TV's 8-digit token is "a key" too, while other numbers (sizes, PINs, times) stay. Media-library tokens (`keys/library/`) aren't part of that: `library.py` takes them out of its own messages, and the `token=` rule covers them in links. It keeps the text to one line (control characters and Unicode line breaks become spaces) and cuts it at 500 characters.
- Where Beam knows a message names a file or a video (a file it can't read, a link it can't play), the log gets fixed words instead ("can't read the file", "the link couldn't be played"); the full message is only in `beam cast status`.
- A crash's traceback names code files (Beam's, and Python's own such as `threading.py`), lines and functions only (`trace: cast:2296 in main`), never a folder; the error's message is redacted like any other.
- The same line again within a minute is left out, and so is the same crash (its traceback and all), so a failure that repeats every few seconds doesn't fill the log.

IP addresses and TV names are in the log. `beam logs --bundle` redacts every line again, writes your home folder as `~`, and replaces your user name, IP addresses, host names and TV and speaker names with `user`, `ip1`, `host1`, `tv1` and so on; `--keep-ips` keeps the IPv4 addresses, which can help with a network problem (IPv6 addresses are always replaced: they can carry the MAC). The caster keeps its detailed log of each stream (ffmpeg, what the TV asked for) in `~/.local/state/cast/daemon.log` as before.
