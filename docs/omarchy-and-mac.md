# On Linux, Omarchy and a Mac

The remote and caster windows on Linux, the bar widget on Omarchy, and the menu-bar app on a Mac.

## The remote and the caster on Linux

Rimokon comes with a remote app for Linux: a floating **remote** (touchpad, buttons, [your favourite apps](using-beam.md#app-buttons-your-favourites), live typing, YouTube search, scenes, a TV screenshot and live view) and a **caster** (your video library or a Jellyfin or Plex one, links, the queue, resume). Open them from a terminal, a key binding or the bar widget:

| Command | What it does |
|---|---|
| `rimokon palette` | Searches rooms, apps and scenes locally. [Choose a shortcut](#find-a-room-app-or-scene) |
| `rimokon remote --window` | Opens the remote |
| `rimokon cast --window` | Opens the caster (so does `rimokon gui`) |
| `rimokon remote --window --toggle` | Opens the remote, or closes it when it's open |
| `rimokon -t bedroom remote --window` | Opens it for another TV (so does `rimokon bedroom remote --window`). A remote that's already open asks first |
| `rimokon -s kitchen remote --window` | Opens it for a speaker: its volume, mute and, on a Sonos, Play and Pause. A remote that's already open asks first |
| `rimokon remote --window --check` | Says whether the app and Quickshell are here, and if not, what to do. It doesn't look for the Qt modules that Debian and Ubuntu need too |

The app needs [Quickshell](https://quickshell.org) (the `qs` command): Omarchy has it already, on Arch it's `pacman -S quickshell`, and [here's how to get it on Ubuntu, Debian and Fedora](install.md#ubuntu-debian-fedora). Every Linux package of Rimokon has the app in `share/rimokon/apps/linux`, without Quickshell itself; a source checkout runs it from `apps/linux`. Where there's no Quickshell, `rimokon web` (the remote in a browser) and `rimokon remote` in a terminal work too. An app that doesn't need Quickshell is planned ([#162](https://github.com/eyadsibai/rimokon/issues/162)).

The windows use icon glyphs from a Nerd Font. Omarchy includes one. On other desktops, install one too (for example, `ttf-jetbrains-mono-nerd` on Arch), or you'll see empty boxes in place of the icons.

Inside Omarchy the windows follow the current theme (its colours, type, corners and controls), so they look like the rest of the desktop; elsewhere they have Rimokon's own colours: light or dark as GNOME or KDE is set, and dark on a desktop that doesn't tell Qt which (Sway, for example). The D-pad and the keys are round, and keys that belong together sit in one pill, everywhere. One copy of the app runs at a time, and the app quits when its last window closes. On a Mac, `--window` points to the Mac app instead.

The app controls one TV: the one the command named, else the default (`rimokon use`), and its windows are headed with that TV's name. It stays on that TV when the default changes later. Asking for a window shows it in the running copy. With `--toggle`, an already open window closes even if you name another TV. Asking to open for another TV doesn't move the app at once: with the remote on the den TV, `rimokon -t bedroom remote --window` shows the remote asking *Switch Remote from den to bedroom?*, and it stays on den until you accept. A window that opens for the question connects to no TV and wakes none until it is answered. Accepting closes the den connection, lets go of anything still held there (pointer mode, a press on the touchpad, a volume not yet sent goes to den), and takes keys again once bedroom answers. `rimokon` says which happened: `the remote is controlling bedroom`, or `the remote asks whether to switch from den to bedroom; it stays on den until you accept`. A copy of the app from an older Rimokon can't be told which TV to use, so `rimokon` says so and exits with an error instead of showing it on the wrong TV; close its windows and run the command again.

A link pasted into any box of the remote or the caster plays: a YouTube video opens in the TV's YouTube app (a TV that only takes casting gets it cast), any other link is cast, and a YouTube link with no video in it (a playlist, a channel, YouTube's home page, or a link cut short) says why. A start time in the link (`t=1m30s`) is kept on LG and Android TV. A link is never searched for or typed on the TV. The Mac app and `rimokon web` do the same.

For a TV controlled over HDMI-CEC, the remote keeps what works through the cable (power, volume, the D-pad, Back, Home, play and pause) and a **Show this computer** button that switches the TV to it; the touchpad, typing, app buttons, screenshots and the Cast tab are hidden.

If an LG TV drops the connection used for buttons and the touchpad, the remote reconnects automatically, even when the TV still reports that it is on.

On an Android TV, which has no pointer, the remote's touchpad moves the focus instead: swipe for arrow keys, click for OK, scroll a row at a time ([more](using-beam.md#the-touchpad-on-an-android-tv)). With the TV's [network debugging](using-beam.md#android-tv-network-debugging-adb) on, the screenshot and live-view buttons work too, the panel names what's playing, and the remote shows its title and position.

Hold an arrow, with the mouse or on the keyboard, to move through a list: it goes once when you press it and repeats after 400 ms. The TV's volume buttons repeat too, in single steps, so each stays within your [volume limits](configuration.md#volume-limits). On Android TV, holding an arrow, OK, Home or Back is a real long press on the TV ([more](using-beam.md#holding-a-remote-key)). Let go of the key or drag off the button to stop. A hold also ends when the window loses focus or closes, when the connection drops, when the Remote changes to another TV, and when you go to the text box. A key held for 30 seconds is let go.

The bottom row of the Remote follows what's on the TV. While YouTube is open on an LG, an Android TV or a Roku, a key between the volume and the playback keys goes to the search box. While an LG or a Roku TV shows one of its HDMI inputs, that key lists the inputs at the top of the touchpad: pick one by the name the TV gives it. When the TV doesn't say what's on, the row has its usual keys. No other key ever moves.

A cast shows under the touchpad, with its place in the queue, subtitles, a bar to move through it, and pause, next and stop. If it's on another TV than the Remote's, it says so (*Casting on den*), and its buttons are for that TV.

## Find a room, app or scene

Run `rimokon palette` on Linux with Quickshell. Search by room and action together, for example `den YouTube`. The arrows move the selection. Check the name below the action, then press Enter. Escape closes the window. Opening, searching and cancelling use saved data only. Selecting a room opens its Remote without turning it on or changing your default. With speakers alone you can mute or unmute a named speaker.

Favourites come from `apps` in your settings. A saved list from the TV can narrow the choices. **Unverified** and **Old app list** mean installation is uncertain. To ask the TV, run `rimokon -t =den apps --refresh` separately. Only known apps with a launch action for that driver are offered.

The palette accepts the [same safe actions and exact device names as schedules](using-beam.md#recurring-schedules). A scene with no room specified is offered separately for each eligible TV. Lines using `-t` or `-s` name their own targets. For example, a scene containing `-t den mute` and `-s bar mute` shows both destinations. Press Enter a second time to run it, or Escape to cancel. If a device, favourite or scene changed, reopen the palette. If a later step fails, earlier steps can already have run.

Omarchy uses **Super+Shift+Space** for the top bar. If **Super+Alt+P** is free in your bindings, add this line to `~/.config/hypr/bindings.lua`:

```lua
o.bind("SUPER + ALT + P", "Rimokon palette", "rimokon palette")
```

There is no automatic binding. What you type stays in the window, and none of it is saved. Other launchers can read `rimokon palette --json` and pass the selected row's `id` as one argument to `rimokon palette --run ID`. Show every target. For rows with `confirm: true` ask first, then add `--confirm`. Discard the old list on a refusal. Never substitute search text for the ID.

## On the Omarchy bar

On [Omarchy](https://omarchy.org) (4.6 or newer), the `eyad.rimokon` plugin puts the TV on the bar: a widget with its panel (power, volume, the TV picker, the TV as a screen, the sleep timer), whose **Remote** opens the remote app above, plus a **TV** submenu in the Omarchy menu.

The panel is headed with the name of the TV it controls. Picking another TV in it changes only what the panel controls, and the TV its **Remote** and caster open on (a running remote asks before switching, as above); every action goes to the TV it was started for, a volume change still being sent included. If a room is removed, an action already accepted for it fails instead of matching a similarly named room. **Make default** under the picker makes the picked TV the one `rimokon` and new windows start on (`rimokon use`). A title set in the widget's settings shows under the TV's name, as a note.

With more than one TV or speaker set up, the panel and the Remote have a button for each. A speaker's button gives you that speaker on its own: its volume, mute and, on a Sonos, Play and Pause. The TV's controls are hidden meanwhile, and the default TV and its linked speaker stay as they are. In the panel, **Remote** then opens the Remote on that speaker. An open Remote asks before it changes to another TV or speaker, and the caster stays on its TV. With only speakers set up, both start on the first one. On a speaker the Remote's window is only as tall as its controls, and it has a TV's height again when you go back to one. A tiled window, or one you made taller, keeps its height, with the speaker's controls in the middle. If a speaker is taken out of your settings, its controls stay off until you pick another speaker or TV: nothing goes to another speaker in its place.

While the Remote is open on LG, the TV’s own volume and mute reach the panel immediately for that same TV; a linked speaker’s level still comes from the speaker.

If the remote loses its connection while typing, it keeps the draft in the text box and pauses live typing. Check and clear the search field on the TV, copy any text you want to keep, and click **Start fresh** after the remote reconnects. Typing resumes from an empty box. Text typed before the remote first connects is not lost: it waits in the box and is typed on the TV once the connection is ready.

<p align="center">
  <img src="../assets/omarchy-panel.png" width="300" alt="Rimokon's panel on the Omarchy bar: the TV is on with Netflix, a switcher for two TVs, the Sonos volume, the TV as a wireless screen, and the way into the remote">
  <img src="../assets/omarchy-panel-ar.png" width="300" alt="The same panel in Arabic, laid out right to left">
  <br>
  <sub>The panel, in English and in Arabic</sub>
</p>

### Install order

Rimokon (the `rimokon` command) and the widget install separately, in either order:

- **Rimokon first** (from the AUR, say: `yay -S rimokon-bin`): `rimokon setup` sets up your TV and then, on Omarchy, offers to put the widget on the bar. It asks first, and changes nothing on the bar without a yes; with no terminal to ask in, it doesn't ask or change anything.
- **The widget first:** add it from its own repo (below). Until `rimokon` is on the `PATH`, its panel shows **Install Rimokon**, which opens a terminal running the install: `yay -S --needed rimokon-bin` (or `paru -S --needed rimokon-bin`) on Arch and Omarchy, else `nix profile install github:eyadsibai/rimokon` or `brew install eyadsibai/tap/rimokon` when you have Nix or Homebrew, else a pointer to the [install steps](../README.md#install). While `rimokon` is missing, the widget looks for it on the `PATH` (every 20 seconds for 10 minutes after **Install Rimokon**, else every 2 minutes); once it's there, the panel offers **Set up your TV**.

The widget comes from its own repo, which is copied from each Rimokon release (not from every change), so it matches the `rimokon` that release ships; `omarchy plugin update eyad.rimokon` keeps it current. If the widget is ever newer than your `rimokon`, or Quickshell is missing, its panel says so under **Remote** ("Update Rimokon to open the remote and the caster", "The remote needs Quickshell") instead of opening nothing:

```sh
omarchy plugin add https://github.com/eyadsibai/omarchy-rimokon-plugin --enable
```

After `install.sh`, which copied the plugin in, put the widget on the bar once instead:

```sh
omarchy plugin enable eyad.rimokon
```

Upgrading the older widget? After updating Rimokon, run `rimokon --widget-migrate`. The migration preserves its place and settings, including when the new widget was already added in its default position. If both widgets have custom settings or positions, disable the one you do not want before running the migration. Its `omarchy-shell eyad.beam` shortcuts remain accepted by the new plugin.

The widget is a single icon, so it fits a vertical bar (at the left or right) as well as one at the top or bottom. Click it for the panel, right-click it to ask the TV again. Scroll over it to change the volume, 2 for each notch, and middle-click it to mute: on the speaker picked in the panel, else the linked speaker, else the TV, as the panel's slider does. Several notches at once are sent as one change, within your [volume limits](configuration.md#volume-limits). While the TV is off or the speaker doesn't answer, scrolling and middle-clicking do nothing.

With two TVs or more, **Move to…** in the panel, and the button with two arrows in the Remote, [go on with what's on the TV on another one](using-beam.md#move-playback-to-another-tv). The first TV goes on until the other one plays, and what the move did, or why it couldn't, is said below.

While a [sleep timer](using-beam.md#a-sleep-timer) runs (`rimokon tv off --in 45m`), the panel says when the TV turns off, *Off in 32 min*, with a button to cancel it, and the widget's tooltip says so too. The panel also says what a [schedule](using-beam.md#recurring-schedules) does next to the TV or speaker it controls.

Until a TV is set up, the widget's panel offers **Set up your TV**, which runs `rimokon setup` for you. Opening the standalone Remote with nothing set up shows the setup command. If you have only a speaker, the panel and the Remote control it, and you can add a TV with `rimokon setup`.

### <a name="keys-the-menu-and-the-media-keys"></a>Keys and the menu

Bind the remote to a key in `~/.config/hypr/bindings.lua` (it needs no widget on the bar):

```lua
o.bind("SUPER + SHIFT + R", "TV remote", "rimokon remote --window --toggle")
```

The shortcut above always toggles the Remote without switching a running app to another TV. The widget's `omarchy-shell eyad.rimokon remote` shortcut (including the old `eyad.beam` target) also closes an open Remote, even if the panel has selected another TV. Closing the Remote with either shortcut also dismisses a pending TV-switch question raised by that window. If the Remote is closed, the widget opens it for the selected TV, asking before switching a running app.

Anything the widget does can be bound the same way, with `omarchy-shell eyad.rimokon <command>`:

| Command | Does |
|---|---|
| `remote` / `caster` | Open (or close) the remote / open the caster window (both run `rimokon ... --window`) |
| `toggle` / `open` / `close` | The bar panel |
| `togglePower` | TV on or off |
| `volumeUp` / `volumeDown` / `toggleMute` | The volume of the speaker picked in the panel, else the linked speaker's: Sonos, HEOS or MusicCast (the TV's when no speaker is linked) |
| `toggleScreen` / `mirrorScreen` / `extendScreen` / `toggleHeadless` | The TV as a wireless screen |
| `scene <name>` | Run a scene |
| `setup` | Run `rimokon setup` in a terminal |
| `install` | Install Rimokon in a terminal (for the widget added first) |
| `status` / `refresh` | Print the summary / ask the TV again |

The **TV** submenu in the Omarchy menu (Super+Space) has the remote, casting, power, the wireless screen, setup and, when they apply, LG Developer Mode and the firewall. `rimokon menu install` / `rimokon menu remove` add or take it away (it lives in `~/.config/omarchy/extensions/omarchy-menu.jsonc`, between marker comments).

The widget also puts the TV in your [media keys](using-beam.md#media-keys).

### Languages

The bar widget, remote and caster follow the language picked under *Setup > Region > Language* on Omarchy, and the desktop's language (`LANGUAGE`, `LANG`) elsewhere. They are translated into **English** and **Arabic** (right-to-left, with the touchpad, arrows and seek bars kept the way the TV sees them). Adding a language is a file in each: copy the remote app's [`i18n/en.json`](../apps/linux/i18n/en.json) and the widget's [`i18n/en.json`](../.config/omarchy/plugins/eyad.rimokon/i18n/en.json) to `i18n/<code>.json` beside them (codes as in Omarchy, e.g. `de`, `pt-BR`), translate the values, keep every `%1`, and run the tests; anything missing falls back to English.

## On a Mac: the menu-bar app

Hold an arrow in the Remote with the mouse or keyboard to move through a list. On a TV without native holds, pressing an arrow sends one step immediately and starts repeating after 400 ms. On Android TV you can also hold OK, Home and Back for the TV's long-press action. Release the key or drag off the button to stop. Leaving the window, switching outputs or typing in the text box cancels a hold. The TV volume buttons repeat in individual steps so each change respects your volume limits.

**Rimokon for macOS** is a native menu-bar app over the same commands. The menu bar has the TV's power, volume, scenes, a TV picker and **Move to…** to [go on watching on another TV](using-beam.md#move-playback-to-another-tv), and while a [sleep timer](using-beam.md#a-sleep-timer) runs, *Off in 32 min — Cancel*. It also says what a [schedule](using-beam.md#recurring-schedules) does next to the TV or speaker it shows. From it open the same **Remote** (round D-pad, touchpad, typing, YouTube search, the same keys, the same [app buttons](using-beam.md#app-buttons-your-favourites)) and **Cast** (your videos with thumbnails, or a Jellyfin or Plex library's, now playing, the queue) windows. The Remote's bottom row follows what's on the TV, and a cast shows under the touchpad, as on Linux. If a cast fails, the Cast window says why, and in a broadcast on which TV.

While the Remote is connected to an LG TV, changes made with the TV's own remote update its volume and mute at once in the Remote and in the menu panel if it shows the same TV. Each panel keeps the linked or independently selected speaker's level when that speaker plays the sound. For the TV's own audio, a volume, mute or unmute command still in progress keeps the value you chose until it finishes. If a status check finds a different LG receiver, the Remote replaces the old connection and only sends live remote commands when the connection matches. When you were typing, the draft remains in the text field: check and clear the new TV's field, then choose **Start fresh**. The Mac app needs a current `rimokon` executable to verify an LG remote connection. If the Remote asks you to update Rimokon, its status, power and volume controls can still use the installed CLI.

The device picker lists all speakers, including those linked to a TV. Selecting a speaker controls that room independently without changing the CLI's default TV or its speaker link. Choose the current TV in the device picker to return to TV controls; the panel's existing TV selector changes the default. In a speaker-only home the first configured speaker is selected automatically. The panel and Remote show the speaker's name, volume, mute and Play/Pause when its native driver supports those actions. A new Remote opens on the panel's selected speaker. An open Remote keeps its own speaker choice and asks before changing output. If the speaker disappears, its controls become unavailable until you choose another output. Returning from a speaker to the confirmed TV keeps that TV as the Remote's target. TV-only controls are hidden on a speaker selection.

<p align="center">
  <img src="../assets/mac-panel.png" width="300" alt="Rimokon's menu-bar panel on a Mac: power, two TVs, volume, scenes, what's casting">
  <img src="../assets/mac-remote.png" width="300" alt="The Remote window in the Mac app: scenes, a YouTube search box, the touchpad, app buttons and a round D-pad">
  <br>
  <img src="../assets/mac-cast.png" width="640" alt="The Cast window in the Mac app: a video library with thumbnails, now playing and the queue">
</p>

`brew install --cask eyadsibai/tap/rimokon` installs it (with the commands). From a source checkout, `macos/build-app.sh --install` builds `~/Applications/Rimokon.app` instead (needs Xcode's command-line tools); it isn't notarized, so the first time, right-click it and choose Open. `open rimokon://remote` and `open rimokon://cast` open its windows from scripts and Shortcuts. The former `beam://` links still work. The bundle identifier stays `tv.beam.Beam`, preserving the app’s settings and permissions.

## Preview the v0.12 controls

The [approved design](design/remote-controls.md) shows the planned panel and windows on Omarchy, macOS and standalone Linux. Try [Previous, Play/Pause and Next](design/remote-controls.md#playback-in-the-panel) from the panel while a TV app is playing. In the [two-room example](https://rimokon.dev/remote-study.html?setup=switch), switch Remote to Bedroom while a film keeps playing in Living room. The [Windows tray preview](design/remote-controls.md#windows-tray-preview) explores the same actions for a future port. All previews use simulated devices. The instructions above describe the current apps.
