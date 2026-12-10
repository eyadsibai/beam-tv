# Troubleshooting

Start with `beam doctor`: it checks everything once, without touching the TV, and prints the fix for anything wrong.

| Problem | Try |
|---|---|
| `beam setup` finds no TV | The TV must be on (not in standby) and on the same network as this machine: not a guest network, and some mesh/"client isolation" settings hide devices from each other. Try `beam setup <tv ip>` (the IP is in the TV's network settings) |
| `beam setup` finds the TV but pairing fails | Accept the prompt on the TV within 2 minutes; on LG, "LG Connect Apps" / "Mobile TV On" must be allowed in the TV's network settings. An Android TV shows a code instead: type it in the terminal |
| `androidtv: the TV couldn't open …` | An Android TV opens an app by its package name through the Play Store, so the Play Store has to be on the TV and know the app (a system app such as Settings isn't one). With network debugging set up (`androidtv adb setup`), an app the Play Store doesn't know opens at its TV launcher entry over adb instead. A link (`https://…`) goes to whichever app handles it. An app that isn't installed opens its Play Store page |
| `TV at … not reachable` | The TV is off or in deep standby: `beam tv on` (needs Wake-on-LAN enabled in the TV's network settings, and one successful connection so the MAC is known) |
| `can't find the TV (LGwebOSTV.local)` | Install/start `avahi-daemon`, or run `beam setup <tv-ip>` |
| An LG command now and then takes a second or two longer | The TV sometimes ignores a connection; `lgtv` tries a second one after 1.5 s. `LGTV_DEBUG=1 beam tv status` shows where the time goes |
| Pairing prompt times out | Accept it on the TV within 2 minutes; `beam tv pair` asks again |
| The TV can't load a cast video | Your firewall blocks the TV: `beam firewall` (ufw), or allow TCP/UDP 8765 from the TV's IP. ufw uses the first rule that matches, so if `beam doctor` says an earlier rule blocks the TV, delete that rule (`sudo ufw status numbered`) or put the allow first: `sudo ufw insert 1 allow from <tv ip> to any port 8765` |
| A cast fails with `No such file or directory`, or `cast: the background service is out of date` | The caster's background service came from an install that was moved, removed or upgraded. `cast` replaces it by itself: at once when it's idle, and at the next `beam cast <file>` (or `cast add`) while it's playing; until then other commands only warn. An idle one whose files are gone also quits on its own. `beam cast quit` stops it now |
| Video stutters or won't play | `beam cast --transcode <file>`; check `CAST_HWENC` and that `ffmpeg -encoders` lists `hevc_vaapi`/`hevc_nvenc` |
| `gridtype` presses the wrong keys | The app's letter-grid layout changed; open an issue with a screenshot from `beam tv shot` (the layouts live in `.local/share/beam/lggrid.py`) |
| Moonlight disappeared from the TV | Developer Mode expired, and the TV removed the apps installed through it: re-enable it in the LG Developer app, [install Moonlight again](wireless-screen.md#by-hand-lg) (step 3), then set up [the renewal timer](wireless-screen.md#keeping-lg-developer-mode-alive) |
| Moonlight shows "Offline" | Sunshine isn't running or is blocked: run `beam screen on` again (it restarts the stream), check `journalctl --user -u tv-sunshine`, and allow Sunshine's ports (TCP 47984, 47989, 48010; UDP 47998–48000) if you run a firewall |
| Moonlight opens on its app list instead of the desktop | It isn't paired yet: run `beam screen pair` (or `beam screen setup`, which checks everything), or your Moonlight version is too old to accept launch parameters; update it |
| `beam tv shot` (or `apps`, `playing`) says the TV hasn't allowed this computer | Accept **Allow USB debugging?** on the TV, ticking *Always allow from this computer*. No prompt? Turn network or wireless debugging off and on in Developer options, then `beam tv adb setup` |
| `couldn't connect to adb` on an Android TV | Network debugging is off (some TVs turn it off when they restart), or Wireless debugging picked a new port: `beam tv adb setup` again. `beam tv adb status` says what's wrong |
| `beam tv seek` says the app doesn't jump | That app ignores fast-forward and rewind; seek in the app itself |
| Moonlight on an Android TV opens on its computer list | Network debugging isn't set up, so Beam can only open Moonlight: pick this computer and *Desktop*, or set it up (`beam tv adb setup`) so `beam screen on` goes straight in |
| The TV is empty in `extend` | That's an extra screen: move a window or workspace onto the `TV` monitor, or use `beam screen mirror` |
| The TV screen looks blurry or runs at 1080p | `hyprctl monitors` shows the `TV` monitor's mode; a saved monitor profile (hyprmoncfg) for `TV` wins over `TV_SCREEN_MODE`. In Moonlight's settings on the TV, set the resolution to 4K and raise the bitrate |
| `no HDMI-CEC adapter found`, or `couldn't open the adapter` | `cectv find` lists the adapters cec-client sees. If it lists one, you may lack permission: `ls -l /dev/cec* /dev/ttyACM*` shows its group; `sudo usermod -aG <group> $USER`, then log in again. One program at a time can use it, so quit Kodi or anything else holding it ([setup](install.md#a-tv-over-hdmi-cec)) |
| `the TV didn't answer over HDMI-CEC` | Turn CEC on in the TV's settings (Anynet+, SimpLink, Bravia Sync, EasyLink, ...), and check the cable goes through the adapter. Some TVs ignore the arrows and OK over CEC and take only power, volume and input |
| A file was "skipped" by `install.sh` | It already exists (maybe managed by another dotfiles tool); remove it or use `--force` |
| The widget says the beam command isn't installed | The plugin is there but the commands aren't on the bar's `PATH`: run `install.sh` (or install the AUR package), check `~/.local/bin` is on your `PATH` at login, then right-click the widget |
| Play/pause on the keyboard went to the TV, not the laptop | The TV had something playing first. Pause it from the TV's player in Omarchy's media widget, or turn off *Media keys control the TV* in the widget's settings |

Still stuck? [Open an issue](https://github.com/eyadsibai/beam-tv/issues/new/choose), or ask in the [discussions](https://github.com/eyadsibai/beam-tv/discussions).
