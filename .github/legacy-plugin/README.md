# This widget is now Rimokon

This archived widget still works with Beam and the `beam` compatibility command in Rimokon. After upgrading to Rimokon, run `rimokon --widget-migrate` to switch to the new widget and keep your bar placement and settings. The new repository is [omarchy-rimokon-plugin](https://github.com/eyadsibai/omarchy-rimokon-plugin).

أصبحت هذه الأداة ريموكون. بعد التحديث، شغّل `rimokon --widget-migrate` للانتقال إلى الأداة الجديدة مع الحفاظ على موضعها وإعداداتها في الشريط. تستمر هذه الأداة القديمة بالعمل مع أمر `beam`.

# Beam TV: Omarchy bar remote for your TV

![The Beam panel](preview.png)

The Omarchy bar widget from [Rimokon](https://github.com/eyadsibai/rimokon):
TV power and volume, a full remote with a touchpad and typing, casting videos, the TV as a
wireless screen, and media keys, for LG webOS, Samsung Tizen, Android/Google and DLNA TVs.

## Dependencies

The widget drives the `beam` command. Install the two in either order:

- **Beam first:** install it, then run `beam setup`. It sets up your TV and, on Omarchy,
  offers to put this widget on the bar (it asks first).
- **The widget first:** add it (below). Until `beam` is there, its panel shows
  **Install Beam**, which opens a terminal running `yay -S --needed beam-tv-bin` (or paru;
  Nix or Homebrew off Arch);
  then **Set up your TV** runs `beam setup`.

```sh
yay -S beam-tv-bin        # Arch / Omarchy (AUR); Homebrew and Nix work too
beam setup
```

Other ways to install are in Rimokon's [install steps](https://github.com/eyadsibai/rimokon#install).
Optional extras, such as Moonlight for the TV as a screen or soco-cli for a Sonos, are listed
in the same place.

## Install

```sh
omarchy plugin add https://github.com/eyadsibai/omarchy-beam-plugin --enable
```

See the [v0.12 design preview](https://github.com/eyadsibai/rimokon/blob/main/docs/design/remote-controls.md)
for the planned panel, Remote and Cast. The usage below describes the current plugin.

## Usage

- Click the TV icon for the panel: power, volume, TVs, the TV as a screen, and the remote.
- Scroll on the icon for volume, middle-click to mute, right-click to refresh.
- Press Enter in the panel for the remote: touchpad, keys, typing, app buttons and casting.
- The widget's settings (title, refresh interval, hide when away, media keys) are in
  Omarchy's bar settings.

## Remove

```sh
omarchy plugin remove eyad.beam
```

That disables the widget and deletes its folder. The widget keeps one small file of its own,
the remote's touchpad speed; delete it too if you like:

```sh
rm -f "${XDG_STATE_HOME:-$HOME/.local/state}/eyad-beam-remote.json" "${XDG_STATE_HOME:-$HOME/.local/state}/beam/remote.json" "${XDG_STATE_HOME:-$HOME/.local/state}/rimokon/remote.json"
```

Beam itself stays until you uninstall the package (`yay -Rs beam-tv-bin`, or see Rimokon's
README for the other installs). Uninstalling keeps your settings in `~/.config/beam` or `~/.config/rimokon`. Delete the folder you actually use only if you also want to remove saved devices and pairing keys.

The widget changes your settings only when you ask it to: picking a TV in the panel makes it
your default TV (the same as `beam use`), and `beam setup` runs only when you click Set up.

Links, paths and searches you paste into the remote or the cast window reach `beam` and
`cast` on stdin, not in their command-line arguments. Child programs such as `ffprobe`
and `ffmpeg` may still show local file paths in the process list.

## License and issues

MIT, see [LICENSE](LICENSE). This repo is a copy made automatically from Rimokon; send issues
and pull requests [there](https://github.com/eyadsibai/rimokon/issues).
