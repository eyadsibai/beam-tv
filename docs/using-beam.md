# Using Beam

Setting up, several TVs and speakers, scenes, media keys, your phone as a remote, AI agents, and every command.

## First run

If you are upgrading from a previous plain settings file, [convert it first](configuration.md#upgrading-to-v0110) using `beam settings migrate`.

Turn the TV on, then:

```sh
beam setup
```

It searches your network (usually a few seconds), lists the TVs and speakers (Sonos, Denon/Marantz HEOS, Yamaha MusicCast) it finds, and sets up the one you pick:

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
- Setup gives each TV a short name (you can pick your own, like `living_room`; names are `a-z`, `0-9` and `_`, and accented letters become plain ones), saves every speaker under its room name (folding accents there too), and asks which speaker plays each TV's sound.
- It writes it all to `~/.config/beam/config.toml` ([Configuration](configuration.md#configuration)).
- It works with a host firewall on, and it is safe to run again, to add another TV, say.
- Nothing found? See [Troubleshooting](troubleshooting.md#troubleshooting); you can also give the TV's address: `beam setup 192.168.1.20`. `beam discover` just lists what's on the network.
- Plain `beam discover` and `beam setup` combine repeated SSDP and mDNS queries with a bounded probe of supported TV and speaker ports. A second search exits with status 1 while the first holds its lock, and does not print an empty result list. Android TVs can advertise their own remote service without Google Cast. If multicast is blocked, a reachable Cast device can also supply its name, model and display capability through its setup API. An audio-only Cast device is not listed as a TV. A display reported only by the setup API is identified by its address when you choose it, and its claimed UUID cannot stand in for confirmation of a saved TV's identity. Sonos and HEOS can also answer their own mDNS services. Sonos, HEOS and MusicCast are found by their own read-only descriptions when SSDP does not get through; an open port alone does not identify a speaker. Confirmed Sonos and HEOS groups appear once, and a saved speaker that the search did not find stays in your settings.
- On Linux with `libcec` installed, it also offers the TV this computer is plugged into, over HDMI-CEC, with no network ([what that needs](install.md#a-tv-over-hdmi-cec)).

Then try:

```sh
beam status
beam tv vol 20
beam cast ~/Videos/some-movie.mkv
```

### Check where a command would go

Run `beam explain bedroom vol 20` before changing the volume. Beam uses the same TV names, unique prefixes, default TV, linked speaker and `-t` / `-s` options as the actual command. For example, `beam explain bedroom tv vol 20` shows the TV's own volume route. `beam explain --json -t bedroom vol 20` prints the same plan in JSON.

Use `beam cast --plan movie.mp4` for a media plan, with `--to den,box` or `--all` for a broadcast. `--json` gives a versioned plan. It uses a bounded read-only ffprobe of a regular local video and reports direct playback, repackaging, conversion, known HDR and DASH, and the TVs requiring a shared stream conversion. Receiver models and playback limits, hardware encoder availability, folders, stdin, links, library items and manifests may leave the plan incomplete. Beam does not fetch them, contact devices, wake a TV, start the caster, or write settings or state. Arguments, addresses and raw settings and probe errors are omitted. Put `--plan` immediately after `cast`. A missing local file is a refusal, and a misplaced `--plan` flag is rejected before casting or queue control.

Command explanation reads the settings and uses the current environment. It never discovers, contacts, pairs, wakes or changes a device, runs a child command, or writes settings, learned state or a log. Media planning has the same restrictions, with one bounded local ffprobe invocation for a supported regular video. It reports an address override by its variable name and omits actual addresses, command arguments, links and secrets. An ambiguous or missing configured selection is a refusal. If a TV name is also a scene, put `-t TV` before `explain` or `cast --plan` to select the TV explicitly. Availability and arguments are checked during execution. When capability depends on runtime state, the plan is incomplete. Android TV remote pairing also requires verification at execution.

The JSON has schema version `1`, a `command` and `verb`, `complete`, and a list of `targets`. Each target gives its role, configured name (if known), kind, selection reason, address source and capability. An address override that points elsewhere also reports the originally selected name. Incomplete and refused plans have a false `complete`. The `notes` explain unknowns, and `error` describes a refusal. A media target also gives `mode`, `reason` and, when known, the TV names in `forced_by`. Known HDR or DASH sources have `hdr` or `dash` set to true. Keep the plan and execution separate when using it in automation.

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

A speaker on its own is a complete setup. Use `beam -s kitchen vol 20`, `beam -s kitchen mute` and `beam -s kitchen unmute` without a TV. In a speaker-only home, `beam status --json` reports `setup.configured: true`, all configured speakers in `speakers`, and the first configured speaker in `speaker` unless `-s` picks another. Ordinary `beam vol`, `beam mute` and `beam unmute` follow that same first speaker. An explicit `LGTV_HOST` still selects the TV. The `speaker.can_play_pause` flag reports whether native transport commands are available. The Mac app can select any configured speaker independently of the TV. With no saved TV and no reachable explicit TV host, the Omarchy panel offers audio controls and hides the TV remote.

For scripts that have saved a full device name, use `-t =living_room` or `-s =kitchen` to require that exact name. To save the default TV, `beam use =living_room` also requires the full name. If it is removed, Beam refuses the command instead of matching a different name by prefix.

`beam use`, `beam forget` and `-t` take a TV's name or a unique start of it. A name that isn't set up, or the start of several, is refused: Beam lists the TVs there are (or the ones that match), exits 2 and changes nothing. `beam use` and `beam forget` work even when the current TV in your config is gone, so they can put that right.

Linking doesn't move the TV's sound: the speaker must already play it (an HDMI ARC soundbar or receiver, or a TV that streams to it); `beam link` only sends `beam vol` / `mute` / `unmute` there. When no speaker is linked or picked, `beam vol` / `mute` / `unmute` control the TV's own speakers. A Sonos, a Denon or Marantz (HEOS) or a Yamaha (MusicCast) needs nothing extra: Beam speaks to each itself. `beam speakers` lists them with their kind, and `beam sonos ...` provides native volume, relative volume, mute, playback, state, play, pause, stop and track commands. The last five act through the coordinator when the selected Sonos room is grouped. Other Sonos commands pass through to the optional `soco-cli` executable.

On the Omarchy bar, the panel shows a switcher once there's more than one TV: it picks the TV the panel controls, and its **Make default** does what `beam use` does ([more](omarchy-and-mac.md#on-the-omarchy-bar)). Scenes can name TVs too: a line in a scene is any `beam` command, so `-t bedroom tv off` works there.

After a Beam upgrade, `beam cast add another.mkv` waits for the previous queued video to resume on its TV before adding the next one. If resuming fails, the add is refused. Use `beam cast status` to see what is playing. If an add goes unanswered, check the queue with `beam cast status` before retrying. An older service with a broadcast still playing keeps playing when you try to add. Use `beam cast stop` or explicitly start another video with `beam cast play movie.mkv` to replace it.

On an LG TV that has just woken, casting retries renderer discovery within a minute even when the TV already answers normal controls. For a minute after a Beam wake request, an audio write rejected with error 19 is retried for up to 15 seconds. Other refusals are reported immediately. A converted stream keeps showing its estimated playback position while the TV reports a frozen clock and continues fetching the stream. When its own clock moves again, Beam follows that clock. Use `beam seek 0:30` to jump to thirty seconds; seeking, pausing or advancing an empty queue reports that nothing is playing. If you pause a very short video on a Cast device before Beam has seen it play, and it's already over, the queue stops at the next one, paused, until you resume it. When the TV refuses a jump, the command says `the TV didn't take the jump` (a broadcast names the TVs) and ends with 1; the video goes on where it was. An LG TV can only start at a keyframe, so a jump may land some seconds before the time you asked for; `cast status` then goes to where the TV is. When a jump by so much forward, such as `beam cast seek +10`, lands before where you were, Beam takes the TV on once more; a broadcast's TVs stay where they land, together.

### One video on several TVs

A broadcast plays one video, a file or a link, on several TVs at once, whatever their make:

```sh
beam cast movie.mkv --to living,bedroom   # these TVs (a unique start of a name is enough)
beam cast movie.mkv --all                 # every configured TV that can cast
beam cast pause                           # pause, resume, seek and stop go to all of them
beam cast resync                          # every TV to where the leader is
beam cast status                          # each TV and what it's doing
```

Each TV is reached its own way: LG, Samsung, Android TV and other DLNA TVs over DLNA, and a Chromecast or a Google TV with Chromecast built-in over Google Cast. A TV over HDMI-CEC can't take a video, so it's skipped, and said so. A TV that's off is woken where its kind can be (LG, Samsung, Android TV); one that still doesn't answer, or refuses the video, is listed as failed, and the others play on.

A file the TVs can play directly goes to each of them as it is. When conversion is needed, the DLNA TVs share one converted stream and the Google Cast TVs share another, however many there are. A YouTube link opens in the YouTube app of each LG, Samsung and Google Cast TV (pause and resume reach those; seeking reaches a Google Cast one), and the other TVs get it through yt-dlp.

A TV that starts late (one that had to be woken, or was slow to answer) joins where the leader is, not at the start: a file seeks there once it plays, and a converted video gets a conversion of its own from that point, as the shared one has moved on. A TV still getting ready when the broadcast is stopped never starts, and one getting ready while it's paused waits, then joins on resume. If the conversion fails partway, the TVs playing it say so (failed, not finished), and the place is kept for next time.

The TVs aren't kept in step frame by frame: each buffers on its own, so expect a second or two between them. `beam cast resync` seeks every TV to where the *leader* is: the first TV in `--to`'s order (or the config's, for `--all`) that's playing, not counting one in its own YouTube app. A converted stream starts again from that point on every TV. `beam cast status --json` has a `group` list (each TV's `name`, `kind`, `state`, `message` and `position`) and the `leader`.

A broadcast has no queue: playing something on one TV ends it, and `beam cast next` and the like say so. Libraries (Jellyfin, Plex) and folders play on one TV. In the Cast window on Omarchy and the Mac, the TV buttons (or the *Play on* menu) above the search box pick several TVs, or *All TVs*; `beam web` has *On all TVs* for a pasted link, and its Send to TV page has *All TVs at once*.

### App buttons: your favourites

The remotes (on the Omarchy bar, in the Mac app and `beam web`) have a button for each of your favourite apps, the same list everywhere. Pick them in the root of `~/.config/beam/config.toml` before the first table, as an array of strings in any case:

```toml
apps = ["Netflix", "YouTube", "Shahid", "Plex"]
```

Without the key you get Netflix, YouTube, Prime Video and Plex. Use `apps = []` for no app buttons. A remote shows only the buttons the current TV can open, and changes them when you switch TVs:

| TV | Which favourites it can open |
|---|---|
| LG | Any app installed on it. Beam asks the TV, and remembers the answer for 10 minutes |
| Samsung | What the TV lists. Many 2020 and newer models won't list their apps; then the apps Beam knows the IDs of |
| Android TV | The apps Beam knows by name, and any package name you put in the list (`com.example.app`), since the protocol can't list what's installed |
| DLNA (casting only) | None |

Beam knows Netflix, YouTube, Prime Video, Plex, Shahid, OSN+, Disney+, Max, Apple TV, Crunchyroll, Paramount+, Hulu, DAZN, Pluto TV, MUBI, Twitch, Spotify, Anghami, YouTube Music, Jellyfin, Kodi, VLC and Moonlight, among others; not every one on every kind of TV. `beam apps` shows what the current TV can open, and why not when it can't (`beam -t bedroom apps` for another TV; `--refresh` asks the TV again; `--json` is what the remotes read):

```text
$ beam apps
favourites (apps) on living_room (lg)
  ok  Netflix          netflix
  ok  YouTube          youtube.leanback.v4
  ok  Shahid           net.mbc.shahid-lgapp
  --  Plex             not installed on the TV
```

`beam app NAME` opens any app the same way, favourite or not. `beam apps --all` lists the apps on the TV (`--json`: `[{"id", "title"}]`), and on LG `beam app` alone does too. On LG that includes the apps in the TV's launcher. Some system apps, including Home and HDMI inputs, can be omitted from that list. On Samsung it's the TV's own list, and when the TV won't give one, `beam apps --all` says it can't list its apps rather than guess. On Android TV it needs network debugging (`beam tv adb setup`) and lists the apps with a TV launcher entry (before Android 9, the apps installed beside the system's); without it, `beam apps --all` lists only the apps Beam knows by name, and `--json` fails.

On LG, `beam app com.webos.app.home` opens Home by ID, even if it is missing from the list. `beam app` and `beam close` use an exact listed name or ID first. Then they look for the text inside an app name. A single dotted token that matches no name is sent as the ID exactly as typed, before searching inside other IDs. Use an undotted part of an ID, such as `cdp-`, for ID search. Android TV similarly checks known display names before an explicit package name or link, and keeps other name spellings for subsequent lookup.

On Samsung, `beam app NAME` wakes a TV with a saved MAC address before looking up the app, and waits up to a minute for it to come on. If nothing answers at the TV's address even after the wake packet, it gives up after about 20 seconds: check the address, and that the TV is on the network. Turn on **Power On with Mobile** in the TV's network settings. Use `beam tv key --hold 1s RIGHT` to let the TV repeat a key for a second. The duration accepts units such as `ms` and `s`, up to 30 seconds.

If a Samsung pairing prompt doesn't appear, open **Settings > General > External Device Manager > Device Connect Manager > Device List**, remove Beam, then run `beam pair` again. Beam gives you up to 45 seconds to answer after the remote connection opens.

On Samsung models that provide an app inventory in Developer Mode, add `sdb = true` to the TV's table in the config to have `beam apps --all` read it. Put Tizen Studio's `sdb` on `PATH` and connect from that computer with `sdb connect TV_IP:26101` using the address in Beam's config. This uses your existing SDB connection. Some sideloaded apps have only a Tizen ID in the inventory.

### Volume limits and app startup levels

Set optional [quiet-hour rules](configuration.md#volume-limits) for each TV or speaker in `config.toml`. Beam refuses unsafe increases and unmute with a message naming the cap. If another audio command is holding the same physical output's policy lock, potentially louder or ambiguous commands refuse after a short wait. Direct mute and native volume-down commands can still go through. Other TVs and speakers have their own locks. The LG and Android remotes keep the last valid rules if an edit to config.toml is temporarily invalid. The remote reports the invalid edit once and stays connected. A scene, remote button or other Beam client obeys the same rules. Configure an app's startup level to set its volume before opening it. If the startup level cannot be set and confirmed exactly, the app does not launch. A Samsung held volume-up or mute key is refused on an output with quiet hours configured. See the [device-specific limits](configuration.md#volume-limits).

### Scenes

A scene is a file in `~/.config/beam/scenes/` with one `beam` command per line; run it with `beam <name>`. Give it a name that isn't one of beam's commands (`status`, `web`, `mcp`, `youtube`, ...): the command would run instead. `beam scenes` and `beam doctor` say when a scene's name is a command (newer ones include `app`, `close`, `input`, `key`, `notify`, `pipe` and `remote`), so you can rename it. A scene called `youtube`, from before that was a command, still runs as `beam youtube` with nothing after it. A `#` at the start of a line or after a space starts a comment, but not inside quotes (`notify "Movie #1"`), and quotes keep words with spaces together, as in a shell (`cast "/tmp/My Film.mkv"`). Beam reads the whole scene, and the scenes it runs, before the first line: a mistake (a quote that isn't closed, a command that isn't one, a `-t` or `-s` naming a TV or speaker that isn't set up, a scene that runs itself, scenes inside scenes more than 10 deep) stops it with nothing done, and the message names the file and the line. See [`examples/scenes/movie`](../examples/scenes/movie):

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

On an LG TV, or an Android TV with [network debugging](#android-tv-network-debugging-adb), `beam shot` saves a screenshot to `~/Pictures` (`beam shot - | wl-copy` copies it instead), and `beam peek` opens a window that follows the TV's screen at about one frame a second (it needs `mpv` with `--input-ipc-client` support). The camera and eye buttons at the top of the Remote window do the same. The TV hides protected video (Netflix, Prime Video, live TV, HDMI inputs) from both, so those come out black.

### Check the TV panel visually

Run `beam test-screen` with the TV already on. Beam generates full-screen white, greys, red, green, blue, black and a moving gradient using FFmpeg. Type `next` or `prev` and press Enter to step through the patterns manually. The solid colours stay paused on the TV and the moving gradient plays for 30 seconds. Type `stop`, close stdin or press Ctrl-C to finish.

The patterns help you look for burn-in, image retention, uneven areas and dead or stuck pixels. Beam cannot see what the physical panel displays and does not diagnose or repair it. This works with TVs that can receive DLNA or Google Cast video. Beam restores the previous app or input when the TV can report it (LG and supported Android TVs), but cannot restore the exact playback position or an unknown app. The other TVs stop the pattern and need you to select the previous input or app yourself. If another sender's video or a changed foreground app has replaced the pattern, Beam ends the check without interrupting it. If the TV no longer reports which video or app is active, Beam reports that uncertainty and only stops a pattern whose media URI it can still confirm.

Finish any cast and run `beam cast quit` first. The check uses the same casting port and holds the caster's service lock while it runs. It leaves the saved queue and your resume positions alone, and stops serving the patterns and removes its temporary files when you stop it.

On LG, `beam test-screen --panel-care` opens the TV's settings so you can find the OLED or panel-care page, if your model provides it. You decide whether to run that TV's own panel-care operation.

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

It needs `adb`, from Android's platform-tools ([install](install.md#what-you-need)). Beam saves `adb = true` in the TV's settings table; adb keeps its own key in `~/.android`, and nothing else is stored. `beam tv adb status` checks it, and `beam tv adb off` stops Beam using it (turn it off on the TV too if nothing else needs it: anyone on your network who gets the TV to accept their computer can control it this way).

What to expect:

- **Positions without a length.** Android tells which app plays what and where, but not how long it is, so the remote shows the title and the position, without a seek bar.
- **Seeking steps.** Android has no command to jump to a time, so `beam tv seek` presses fast-forward or rewind, checks where the app landed, and repeats, a few rounds at most. That's best effort: it gets within a few seconds of a nearby time, but an app that jumps 10 seconds a press can't cross an hour this way, so a long jump may end short; Beam then says where it got to (run it again, or seek in the app). An app that doesn't skip with those keys can't be sought this way, and Beam says so.
- **App names.** Android only gives app names to programs on the TV, so Beam names the apps it knows (Netflix, Plex, ...) and makes the rest from the package (`com.hbo.hbonow` is "Hbonow"); `beam tv apps` lists both.
- **Typing over adb** takes plain ASCII; other text goes through the remote's keyboard path.
- **Notifications** (`notify`) stay LG's: Android TV shows no pop-up for a notification posted from outside an app, and Beam installs nothing on the TV.

### The touchpad on an Android TV

Android TV has no pointer, so in the Remote window (on Linux and the Mac) the touchpad moves the focus instead: swipe for arrow keys, click for OK, right-click for Back, and scroll a row at a time. The speed (`[` and `]`) sets how far a swipe goes for each arrow. It needs nothing extra.

The Info key (ⓘ, and `beam tv key info`) is a long press of OK on an Android TV, as on Google's own remotes, which have no Info key: Google TV uses it for the details and actions of what's selected. `beam tv key KEYCODE_INFO` sends Android's own Info key, which few apps act on. Over HDMI-CEC the Remote window greys its Info key out, as no TV is documented to act on it.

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

It works on LG TVs: their YouTube app takes a search link when it's launched. If YouTube wasn't open, it starts it and asks again once it's up (about ten seconds), unless you've switched to another app by then; if the TV is off and its MAC address is saved, it wakes it first. This includes an LG that reports Quick Start+ standby. Other kinds of TV say it isn't supported (exit status 2). A link isn't searched for: pasted into the remote's box, it plays (a YouTube video in the TV's YouTube app), and `--on-tv` refuses one. Without `--on-tv`, `beam youtube search "query"` lists the results in the terminal, one JSON line per video, with any kind of TV or none (it needs only yt-dlp).

### Screen off (LG)

`beam tv screen off` darkens an LG TV's panel and keeps the sound playing. While the screen is off, the TV counts as on: `beam status --json` says `"on": true` with `"screen_off": true`. The Omarchy panel and its remote say *TV on · screen off*; the Mac menu-bar app and the phone remote say *On · screen off*. Their power switch stays on and turns the TV off, and the volume still works. `beam tv screen on` or `beam tv on` brings the picture back, and so do the screen row in the Omarchy panel and the Mac app and the screen button in the Omarchy remote.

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

Beam casts from a Jellyfin or Plex server as well as from your own files. Set the server up once, replacing `<server>` with your server's address and adjusting the scheme or port if needed. For Jellyfin, choose one of these sign-in methods:

```sh
beam library add jellyfin http://<server>:8096   # asks for your user and password
```

Or, if you use a Jellyfin API key (Dashboard > API Keys):

```sh
beam library add jellyfin http://<server>:8096 --api-key
```

For Plex, run:

```sh
beam library add plex http://<server>:32400   # asks for a Plex token
```

- **Jellyfin**: the password is typed without echo, sent to the server only, and never saved. Beam keeps the token the server hands back. Each password sign-in has its own device identity, so adding another library keeps your earlier sign-ins working. With `--api-key`, add `--user NAME` to see that user's resume points.
- **Plex**: Beam needs a Plex token. In Plex Web, open any movie, pick *Get Info* from its `...` menu, then *View XML*: the address that opens ends in `X-Plex-Token=...`, and that's the token ([Plex's own guide](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/)). Plex calls a token found this way temporary: if the library stops answering (*refused Beam's sign-in*), run `beam library add plex http://<server>:32400` again with a fresh one. To revoke it, sign the device out under *Authorized Devices* on plex.tv.
- `--name NAME` names the library (it defaults to `jellyfin` or `plex`), so you can add more than one. `beam library list` shows them, `beam library remove NAME` forgets one and its token. Beam tries to end a password sign-in when no other library uses that token. Replacing a library does the same once its new sign-in has been saved. Beam says so if it cannot sign the old session out. API keys stay yours to revoke.

Then:

```sh
beam library search arrival        # movies and episodes; a show brings its episodes
beam library recent                # what was added last
```

Copy the whole ID from the first column, including the library name, to replace `<id>`:

```sh
beam cast --library <id>
```

To play an episode and the rest of its season, replace `<id>` with that episode's whole ID:

```sh
beam cast --folder --library <id>
```

`--json` gives each item's `id`, `src` (what `beam cast` and `cast play` take: `library:<name>:<id>`), `title`, `year`, `show`, `season`, `episode`, `duration`, `position` (where you stopped), `subtitles`, `thumb` (a thumbnail Beam saved in `~/.cache/beam/thumbs`), `added` (when it was added to the server, in Unix seconds) and `stream` (the server's direct-play address, without the token). A query that starts with `-` goes after `--`: `beam library search -- -30-`. With `--stdin`, the query is the first line of stdin instead, kept out of the process list (the Linux caster and the Mac app search that way).

When the TV can play the file as it is, it fetches it from the server itself, so seeking is as quick as with a file of your own; anything else, and anything from an `https://` server (TVs' players rarely speak HTTPS) or one added as `localhost`, streams through Beam and is converted as for a link. External subtitles come along. Playing an item again resumes where you stopped in Beam, or else where the server says you stopped (Beam doesn't report your position back to the server). In the Cast window on Linux and the Mac, the switch above the search box picks *This computer* or a library (`l` on Linux), and the search goes to the server. If the caster was running when you updated Beam to a version with libraries, run `beam cast quit` once, so the new one takes over.

### From your phone

`beam web` turns any phone or tablet on your Wi-Fi into a remote, with nothing to install: power, the TV switcher, volume, scenes, the D-pad, play and pause, the app buttons, typing on the TV, YouTube search, links to play (a YouTube video in the TV's YouTube app, any other link cast), what's casting, and the sleep timer, if one runs (with a button to cancel it). It prints a private link (and a QR code, if `qrencode` is installed); open it on the phone and add the page to the home screen. Ctrl+C stops it.

<p align="center">
  <img src="../assets/web-remote.png" width="260" alt="Beam's remote on a phone, in pale green: the TV's name and power, what's casting, round arrow keys, the speaker's volume and scenes">
</p>

- Only the link opens it: it carries a key, kept in `~/.local/state/rimokon/web-token` (or in `beam` there, if you had Beam before it was Rimokon). `beam web --new-token` makes a new one and signs every phone out, even while `beam web` is already running in another terminal: the running server takes the new key on the next request, and the command prints the new link. Open it and add the page to the home screen again.
- It listens on this machine's address on your network, port 8770 (`--port` to change it, `--host` for another address; with `--host 0.0.0.0` it listens on every network and the link uses this machine's address on yours). If ufw is on, allow your network, e.g. `sudo ufw allow from <subnet> to any port 8770 proto tcp` with your actual network subnet. On a Mac, allow `beam`'s incoming connections when macOS asks.
- `beam -t bedroom web` keeps the page on one TV; otherwise it follows the current TV and can switch.
- Typing and YouTube search need an LG or Android TV; **Search on TV**, which shows the results on the TV itself, an LG TV. A TV over HDMI-CEC gets the D-pad, power, volume and play/pause, without the app buttons.

The [v0.12 design reference](design/remote-controls.md#try-the-design) includes a [phone preview](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=phone) with sample devices. It works without your private link.

### From the browser

The **Send to TV** extension, for Firefox and Chrome (and Edge, Brave and other Chromium browsers), sends the page you're on to the TV in a click: a YouTube video, any site yt-dlp plays, or a plain video file. Its button picks the TV and plays now or adds to the queue, and on a YouTube video it can start where you are. Right-click a link or a video for **Send to TV** or **Add to the TV's queue**.

It goes through `beam web`, so that must be running, on this computer or another one on the Wi-Fi:

1. Load the extension from the repo's [`extension`](../extension/README.md) folder (it isn't in the add-on stores yet): in Chrome, `chrome://extensions`, **Developer mode**, **Load unpacked**; in Firefox, `about:debugging`, **Load Temporary Add-on**, `extension/manifest.json`.
2. Run `beam web` and paste the link it prints into the extension's options page. It checks the link and lists your TVs.

When `beam web` isn't running, the extension says so (*start it with `beam web`*); after `beam web --new-token` it says the pairing was rejected, and you paste the new link. The key stays in the browser's extension storage and goes only to the `beam web` you paired, in a header; the page's link goes in the request's body, and `beam web` hands it to `cast` on stdin, never on a command line. The extension asks for no access to your sites: only to the tab you click it on, when you click.

**The bookmarklet**, for a browser without the extension: after pairing, the options page shows a **Send to TV** link to drag to the bookmarks bar. Clicking it opens a small window from `beam web` with the page and the same choices. It carries no key: open `beam web`'s link once in that browser, which signs it in as it does a phone.

Scripts can use the same endpoint, `POST /cast` with the key in the `X-Rimokon-Token` header (or `X-Beam-Token`, as before) and a JSON body `{"url": ..., "mode": "now"|"queue", "tv": NAME, "start": SECONDS}` (or `"all": true` instead of `tv`: every TV at once); [the extension's README](../extension/README.md#the-api-it-uses) has the details. A YouTube link's own `t=` (`t=90`, `t=1m30s`) also works with `beam cast`: the video starts there.

### From an AI agent

Beam comes with an [agent skill](../skills/beam/SKILL.md), so you can ask an AI agent instead of typing: *"put the movie scene on"*, *"bedroom TV to 15"*, *"find the new Veritasium video and play it on the living room TV"*. The skill teaches the agent Beam's commands, how to find your TVs, speakers and scenes, and which commands to ask you about first (forgetting a TV, the firewall, the wireless screen). It doesn't give the agent anything new: it runs the same `beam` commands you would, on your machine.

In Claude Code:

```text
/plugin marketplace add eyadsibai/beam-tv
/plugin install beam@beam-tv
```

For other agents that read `SKILL.md` files, `npx skills add eyadsibai/beam-tv`, or copy the `skills/beam` folder into the agent's skills folder: it's in the repo, at `/usr/share/beam-tv/skills/beam` from the AUR, and at `$(brew --prefix)/share/beam-tv/skills/beam` from Homebrew. Beam itself has to be installed and set up (`beam setup`) first.

#### Show a message on an LG TV

`beam notify "Dinner is ready"` sends a toast to an LG TV. To send a message on stdin, replace `living` in the example with the TV's exact configured name.

```sh
printf '%s\n' "Your attention is needed" | beam -t living notify --stdin
```

The stdin message must be one non-blank line of up to 160 Unicode characters. Beam acts when the line ends, even if stdin stays open, and refuses additional input already buffered with the line. Ordinary Unicode spaces, joiners and direction marks are allowed. Control characters, line and paragraph separators, and bidi embeddings, overrides and isolates are refused. The argument form keeps its existing message text, including longer and multi-line messages. For an argument message beginning with an option, put `--` before it. Use fixed text suitable for a shared screen. Never include secrets or file contents. Stdin keeps it out of the process arguments, and Beam keeps notification text out of its logs.

The TV must already be paired. Beam refuses if it reports that it is off, in standby or has its screen off. A TV that does not answer the power-state query can still display a message. Neither form wakes or pairs the TV automatically. The stdin form connects only to the exact saved address, without a connection retry or discovery. The ordinary argument form uses the usual LG host resolution, including `LGTV_HOST`, a confirmed address change and the normal connection retry. If webOS has forgotten a saved key, it may display a pairing prompt. Beam closes the connection without accepting it and leaves the pairing file untouched. A failed notification exits 1, and an unsupported TV kind or an inexact stdin target exits 2. The stdin form requires the exact configured TV name on the command line (`-t NAME` or `-t =NAME`).

#### Show an alert with an OK button (LG)

An alert uses LG's modal notification service. It remains until someone presses OK, or until the requested duration expires.

```sh
beam alert "Dinner is ready!"
beam alert --title "Kitchen" "العشاء جاهز"
beam alert --for 30s "The washing machine is done"
printf '%s\n' "Your attention is needed" | beam -t living alert --stdin --for 30s
```

Use the exact configured TV name for a named target. If a scene has the same name, use `-t NAME`. The ordinary form uses the configured default when no TV is named. The stdin form requires an explicit exact name. Both use the saved address and pairing key, refuse a known off screen, and never discover, wake or pair a TV. If the TV has forgotten its key, a pairing prompt may appear. Beam closes the connection without accepting it or rewriting keys. There is one action-free OK button, labelled in Arabic for Arabic text or an Arabic message locale. Title and message each must be a non-blank line of up to 160 Unicode characters. Give `--` before a message that begins with an option.

With `--for`, keep the command running. It closes its own alert ID on expiry and attempts to close it if interrupted. If the TV disconnects, the command reports that the alert may still be open. Close it on the TV. If someone dismisses it first, an acknowledgement or explicit confirmation that this exact alert was already dismissed counts as success. Other refusals still fail. The simulator covers that confirmation. The exact commercial LG response to an early dismissal remains to be checked on hardware. Use text suitable for everyone who can see the screen. The message can be sent on stdin to keep it out of argv. A CLI `--title` is visible in argv, so keep sensitive text out of it. Beam does not log the title or message. Other TV kinds refuse the alert and point toward the planned full-screen message command. Invalid or missing exact targets and unsupported TV kinds exit 2. Other refusals exit 1.

Use `beam -t living explain alert --stdin` to inspect the intended alert without reading its text or contacting the TV. The plan remains incomplete until pairing and the screen can be checked. The simulator covers the fixed, action-free payload and timed close. Real LG acceptance of the title, button, text lengths, Arabic layout and continued video playback is pending the [by-hand checks](testing-on-a-real-tv.md#lg-alerts).

#### Any MCP app: `beam mcp`

Apps that don't load skills, such as Claude Desktop, Cursor and VS Code, can use Beam through MCP instead. `beam mcp` is a small MCP server that the app starts itself; you don't run it. It gives the app these tools: `status`, `list_tvs`, `list_speakers`, `power_on`, `power_off`, `volume`, `open_app`, `press_key`, `type_text`, `alert`, `run_scene`, `cast`, `cast_control` (pause, resume, next, prev, stop, status), `youtube_search` and `youtube_play`. `list_tvs` and `list_speakers` take no arguments, and `cast_control` acts on the one cast queue wherever it plays; the alert tool requires an exact named LG TV. Other tools take an optional `tv`, the name of one of your TVs. Each one runs the matching `beam` command and checks its arguments first: only your own TVs and scenes, keys from the remote's list, volume 0 to 100, and a video file to cast that exists (or a web link).

The `alert` tool provides `tv`, `message` and optional `seconds` (1–30). It sends the message through stdin to the exact configured LG and waits for a timed close. The title option is available in the terminal command. Ask before showing an alert the user did not request.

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

`beam`, `beam --help` and `beam help` show the short guide grouped by Everyday, Your TVs and speakers, and More. For full options use `beam help <command>` or `beam <command> --help` (for example, `beam help cast`). `beam help all` lists every command, and `beam help config` explains the TOML settings. `--help` and `-h` show help without contacting a device, even after a subcommand such as `beam tv off --help`. To type, notify or search for a literal help flag, put `--` before the text (for example, `beam tv type -- --help`).

| Area | Commands |
|---|---|
| Setting up | `beam setup` finds, pairs and names your TVs and speakers; `beam tvs`, `beam use`, `beam link`, `beam forget`. `beam settings migrate [--print]` converts the former config in v0.11.0 ([conversion guide](configuration.md#upgrading-to-v0110)) |
| Checking | `beam version` identifies the installed build. `beam doctor` checks the whole setup (tools, config, pairing, each TV and speaker, casting and the firewall, the wireless screen) and says what to fix; it changes nothing |
| The remote | `beam on`, `off`, `vol`, `input`, `app`, `close`, `key`, `notify`, `alert`, `play`, `pause`, `stop`, `ff`, `rew`, `type` (and on LG `gridtype`, for Plex's, Prime Video's and Shahid's own letter grid), `open <url>` (the TV's browser), `pair`, `beam youtube`, and `beam remote`, a full remote in the terminal (with a mouse pointer on LG). `beam tv --help` lists what your TV can do. Over HDMI-CEC (Linux): power, volume, keys and `beam input`, which switches the TV to this computer |
| App buttons | `beam apps` lists your favourite apps (`apps` in config.toml) and which of them the current TV can open ([more](#app-buttons-your-favourites)); `beam apps --all` lists the apps on the TV (on Android TV, with network debugging) |
| Casting | `beam cast` plays files, folders and links with subtitles, in a queue that resumes, over DLNA or Google Cast; `beam cast pause`, `resume`, `next`, `prev`, `seek`, `status`, `stop` and `quit` control it (to cast a file with one of those names, write `./next`). `--to living,bedroom` or `--all` plays one video on several TVs at once ([more](#one-video-on-several-tvs)) |
| Media servers | `beam library add jellyfin URL` or `beam library add plex URL` once, then `beam library search arrival`, `beam library recent` and `beam cast --library ID` ([more](#from-jellyfin-or-plex)) |
| Sleep timer | `beam tv off --in 45m` turns the TV off later (`90s`, `45m`, `1h30m`, or a number of minutes), even after the terminal closes; `beam tv off --cancel` stops it ([more](#a-sleep-timer)) |
| Sound | `beam vol`, `beam mute`: the TV's speaker, or the speaker linked to it (Sonos, HEOS, MusicCast). On an LG TV, after the write is accepted, `beam mute` and `beam unmute` wait (up to 3 seconds) until the TV says it took the change, so a mute and an unmute straight after it end unmuted; when the TV doesn't say in time, they print `mute sent; the TV hasn't confirmed it yet`. Straight after a wake an LG can refuse the change for a few seconds, and Beam tries again; one replaced by a later admitted mute or unmute meanwhile prints `mute superseded by a later mute/unmute` and exits 1. An action refused by a volume limit cannot cancel a pending safe mute |
| Seeing the TV | `beam shot` saves a screenshot, `beam peek` follows the screen in a window (LG, and Android TV with [network debugging](#android-tv-network-debugging-adb)) |
| What's playing | `beam tv playing`, `beam tv seek` (Android TV with network debugging; on LG, YouTube's position shows in the remote) |
| The wireless screen | `beam screen extend` or `mirror`, `beam screen off` (Linux, and an LG or Android TV; `beam screen setup` checks and pairs; [setup](wireless-screen.md#the-tv-as-a-wireless-screen)) |
| Scenes | `beam movie` runs `~/.config/beam/scenes/movie`; `beam scenes` lists them |
| Media keys | `beam mpris` puts the TV in your desktop's media keys and player widget (Linux) |
| Phones | `beam web` serves a remote page to phones and tablets on your Wi-Fi ([more](#from-your-phone)) |
| Browsers | The Send to TV extension and bookmarklet send the page you're on to the TV through `beam web` ([more](#from-the-browser)) |
| AI agents | Ask Claude Code or another agent to do any of this; [the skill](#from-an-ai-agent) teaches it the commands, and `beam mcp` serves them to MCP apps such as Claude Desktop and Cursor |
| Windows | The [remote and caster windows on Linux](omarchy-and-mac.md#the-remote-and-the-caster-on-linux) (`beam remote --window`, with Quickshell) and the [Omarchy bar widget](omarchy-and-mac.md#on-the-omarchy-bar) that opens them, in English and Arabic, and the [Mac menu-bar app](omarchy-and-mac.md#on-a-mac-the-menu-bar-app) |

<details>
<summary>Command reference (see <code>beam help all</code> for every command)</summary>

```text
beam [-t TV] [-s SPEAKER] <command>
                            -t picks a TV and -s a speaker by name for this command
                            -t =NAME or -s =NAME requires the exact configured name
                            (or BEAM_TV= / BEAM_SPEAKER= in the environment; BEAM_SONOS= too)
beam <tv> <command>         the same, naming the TV first: beam bedroom vol 20 (the start
                            of its name does, when no other TV's starts the same: beam bed off)

beam version | --version   installed Beam version
beam setup [ip]             find the TVs and speakers on the network, pair, name and save them
beam settings migrate [--print]  convert a plain config from before v0.11.0
beam settings move          give the settings, state and cache folders their new name, rimokon
beam tvs | speakers         what's set up (* marks the TV commands go to)
beam tvs [--json]           machine-readable list; beam speakers also accepts --json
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
                            your favourite apps (apps in config.toml) and which of them this TV can open
beam apps --all [--json]    the apps on the TV (--json: [{"id", "title"}]; Android TV: with network debugging)
beam app [<name|id>] [--params JSON]
                            open an app on the TV (beam app netflix); on LG, with no name,
                            list the TV's apps
beam close [--home] <app>   close an app; when it was on screen, go back to what was on
                            before beam opened it (--home: stay on the Home screen)
beam input [<n|name>]       list the TV's inputs, or switch to one (beam input 2: HDMI 2)
beam key <key>...           press remote keys: up, down, left, right, enter, back, home, ...
beam key --hold <duration> <key>
                            hold one key on a supported TV
beam notify <message>       show a toast on the TV (LG)
                            -t <tv> notify --stdin reads one line (up to 160 characters)
beam alert [--title <title>] [--for <duration>] <message>
                            show one OK button on a paired LG TV
                            --stdin requires an explicit exact TV name
beam sonos <command>        Sonos control: volume [N], relative_volume N, mute [on|off],
                            playback; with soco-cli installed, any of its commands too
                            state, play, pause, stop and track also work without it, on the
                            whole group through its coordinator
beam vol [N|up|down]        volume: the TV's own, or the speaker linked to it
                            (Sonos, Denon/Marantz HEOS or Yamaha MusicCast)
beam mute | unmute          mute or unmute the TV or linked speaker
beam remote                 a remote in this terminal: arrows, OK, back, home, volume,
                            typing where the TV takes it, and on LG its pointer (q quits)
beam remote --window [--toggle]
                            the remote in a window of its own (Linux, with Quickshell);
                            --toggle closes it when it's open, and --window --check says
                            whether it can open here
beam pipe                   one connection driven from stdin, for the bar widget: keys,
                            pointer and text in, what changes on the TV out as JSON lines
beam cast <file|dir|url>... play videos on the TV, with subtitles, in a queue that resumes
                            (--stdin: one a line on stdin, kept out of beam's and cast's
                            command lines; ffprobe and ffmpeg still get a file's path)
beam cast --library <id>... play from a Jellyfin or Plex library (ids from beam library)
beam cast <file|url> --to A,B | --all
                            one video on several TVs at once, or on every TV, of any make;
                            pause, seek, stop then go to all of them, and resync lines them up
beam seek <secs|M:SS|H:MM:SS>
                            jump to a point in what's being cast
beam videos                 recent videos to cast, as JSON (for the bar widget)
beam cast --window          the caster window: library, queue, links (Linux, with
                            Quickshell)
beam gui                    the caster window too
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
beam mpris                  on Linux, show TV playback and casting as a media player (MPRIS), so
                            media keys and the desktop's player widget control the TV
beam menu [install|remove]  add a TV submenu to the Omarchy menu (Super+Space)
beam web [--port N] [--host ADDR] [--new-token]
                            a remote for phones and tablets on your network: prints a
                            private link (and a QR code with qrencode); Ctrl+C stops it
beam help <command>         details and options for one command
beam help all               every command, including advanced ones
beam help config            the config file
beam volume [N|up|down]     alias for beam vol
beam log COMPONENT LEVEL [--stdin|MESSAGE...]
                            write a log line for external components
beam --complete tvs|speakers|libraries|help
                            list candidates for shell completion
beam --widget-status        status for the desktop widget
beam --sleep-timer status [--json]
                            internal sleep-timer worker interface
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

DEBUG lines add detail: yt-dlp's errors, the LG connection's timings, the requests the page polls with. `beam logs --debug-on` keeps them on with `debug = true` under `[log]` in your config. A read-only config (one home-manager writes, say) can't be changed this way: it says so, and you set `debug = true` under `[log]` where the config comes from.

**Never in the log:** links, searches, text typed on the TV, file names and paths (of videos, subtitles, screenshots or anything else), library titles, quoted text, anything sent on stdin, pairing keys, tokens (the web link's included), passwords or MAC addresses. How:

- A line is built from Beam's own words (a command's words, `tv youtube`, never what followed; a state; a count; the web's method and path) and, where it says why something failed, free text: an error's message, a tool's last line on stderr, what the bar or the Mac app sends.
- Free text always goes through one redactor, the same in the Go core and the Mac app (held to one table of cases in `tests/redact_corpus.json`). It replaces links (percent-encoded ones too) with "the link" and a video's id (`?v=…`, `[youtube] …:`) with "an id"; quoted text (`'…'`, `"…"`, `“…”`, `‘…’`, `«…»`) with the quotes around "…"; paths and file names with "a file"; what follows "no such file", "can't read", "can't open", "no videos in", "has no file for" and the like, up to the next `: `, with "…"; MAC addresses (any form) with "the MAC"; long keys and tokens with "a key"; the value of any `token=` or `token%3D` (a Samsung TV's connection link has its pairing token there), and a token-like value after `token:` (6 or more letters, digits, `_` or `-`, with a digit), with "…"; and, in Go, the TV pairing keys and tokens kept in `~/.config/beam/keys/` (a link there to a file elsewhere, as sops-nix and agenix make, is followed) wherever they appear, even next to an escape such as `%22` or `\n`, so a Samsung TV's 8-digit token is "a key" too, while other numbers (sizes, PINs, times) stay. Media-library tokens (`keys/library/`) aren't part of that: `beam library` takes them out of its own messages, and the `token=` rule covers them in links. It keeps the text to one line (control characters and Unicode line breaks become spaces) and cuts it at 500 characters.
- Where Beam knows a message names a file or a video (a file it can't read, a link it can't play), the log gets fixed words instead ("can't read the file", "the link couldn't be played"); the full message is only in `beam cast status`.
- A crash's traceback names code files, lines and functions only (`trace: cast:2296 in main`), never a folder; the error's message is redacted like any other.
- The same line again within a minute is left out, and so is the same crash (its traceback and all), so a failure that repeats every few seconds doesn't fill the log.

IP addresses and TV names are in the log. `beam logs --bundle` redacts every line again, writes your home folder as `~`, and replaces your user name, IP addresses, host names and TV and speaker names with `user`, `ip1`, `host1`, `tv1` and so on; `--keep-ips` keeps the IPv4 addresses, which can help with a network problem (IPv6 addresses are always replaced: they can carry the MAC). The caster keeps its detailed log of each stream (ffmpeg, what the TV asked for) in `~/.local/state/cast/daemon.log` as before.
