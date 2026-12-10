# The TV as a wireless screen

Use an LG or Android TV as a wireless 4K monitor, or mirror your screen on it (Linux).

`beam screen` streams your desktop to the TV over Wi-Fi with [Sunshine](https://github.com/LizardByte/Sunshine) on the laptop and Moonlight on the TV ([moonlight-tv](https://github.com/mariotaku/moonlight-tv) on LG, [Moonlight Game Streaming](https://play.google.com/store/apps/details?id=com.limelight) on Android TV). It needs Linux and an LG webOS or Android TV; it is not on macOS. There are two layouts:

| Layout | `beam screen extend` (default) | `beam screen mirror` |
|---|---|---|
| What the TV shows | A **separate, extra monitor** beside yours (4K, scale 2), with its own workspaces | **The same thing as your screen** |
| Good for | Movies or a browser on the TV while you keep working | Showing people what's on your laptop |
| Windows | Move a window or workspace to the `TV` monitor to put it on the TV | Everything on your screen appears on the TV |
| Needs | Hyprland | Hyprland |

`beam screen status` (and the bar) always says which one is on: `extra screen TV, streaming` or `mirroring eDP-1, streaming`. Switch at any time with `beam screen mirror` / `beam screen extend`, or the bar's screen row (`x` key); `beam screen off` stops streaming and puts the TV back on what it was showing.

### One-time setup (LG)

1. **Sunshine on the laptop.** On Omarchy: `sudo pacman -S sunshine`. Elsewhere, see [Sunshine's install guide](https://docs.lizardbyte.dev/projects/sunshine/). If you already run Sunshine as a user service, `beam screen` stops it while it streams and `beam screen off` starts it again.
2. **Developer Mode on the TV.** Install *Developer Mode* from the LG Content Store, sign in with a free [LG developer account](https://webostv.developer.lge.com/), turn it on, and let the TV restart.
3. **Moonlight on the TV.** Install it from the [Homebrew Channel](https://repo.webosbrew.org/apps/com.limelight.webos/), or with webOS Dev Manager (`beam devmode gui` opens it).
4. **Pair once.** Run `beam screen on`. Moonlight shows a PIN on the TV; open <https://localhost:47990> on the laptop, accept its self-signed certificate, and enter the PIN under *PIN*. From then on, `beam screen on` opens Moonlight straight into the stream, with nothing to click on the TV.
5. **Keep Developer Mode alive** with the timer below; otherwise Moonlight disappears after 1000 hours.

### Android TV

No developer mode is needed: Moonlight is in Google Play.

1. **Sunshine on the laptop**, as for LG above.
2. **Moonlight on the TV**: install *Moonlight Game Streaming* from Google Play on the TV.
3. **Pair once.** Run `beam screen on`. Beam opens Moonlight on the TV; pick this computer there, and Moonlight shows a PIN: open <https://localhost:47990> on the laptop, accept its self-signed certificate, and enter the PIN under *PIN*.

After that, `beam screen on` opens Moonlight and you pick this computer and *Desktop* on the TV. With the TV's [network debugging](using-beam.md#android-tv-network-debugging-adb) on, it goes straight into the stream, with nothing to pick: Beam opens Moonlight's shortcut to this computer's Desktop over ADB. `beam screen off` closes Moonlight (with network debugging) and puts back the app the TV showed before, or the home screen.

### Keeping LG Developer Mode alive

Sideloaded apps on LG TVs stop working when the 1000-hour Developer Mode session expires. First save the TV's Developer Mode token, either with `beam devmode fetch` (reads it over SSH; set up webOS Dev Manager first, `beam devmode gui`) or `beam devmode set <token>`. When `beam devmode status` shows the session, install the weekly renewal timer.

**From the AUR package**, which installs the timer, just enable it:

```sh
systemctl --user enable --now lgtv-devmode-renew.timer
```

(A copy in `~/.config/systemd/user/` from an earlier source install would override the package's and run a `beam` that's no longer there: remove it, `rm ~/.config/systemd/user/lgtv-devmode-renew.*`, then `systemctl --user daemon-reload`.)

**From a source checkout**, copy the units in first:

```sh
mkdir -p ~/.config/systemd/user
cp ~/dev/beam-tv/examples/systemd/lgtv-devmode-renew.* ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now lgtv-devmode-renew.timer
```

**On a Mac**, the same with launchd. Copy the agent in, from Homebrew:

```sh
mkdir -p ~/Library/LaunchAgents
cp "$(brew --prefix)/share/beam-tv/examples/launchd/tv.beam.devmode-renew.plist" ~/Library/LaunchAgents/
```

or from a source checkout:

```sh
mkdir -p ~/Library/LaunchAgents
cp ~/dev/beam-tv/examples/launchd/tv.beam.devmode-renew.plist ~/Library/LaunchAgents/
```

then load it:

```sh
launchctl load ~/Library/LaunchAgents/tv.beam.devmode-renew.plist
```
