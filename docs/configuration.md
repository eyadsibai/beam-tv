# Configuration and security

The settings file, every setting, and what Beam does on your network.

## Configuration

Everything lives in one file, `~/.config/beam/config` (shell syntax; see [`examples/config`](../examples/config)):

```sh
BEAM_TV=living_room                                          # the current TV
BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
BEAM_TV_bedroom="androidtv 192.168.1.31 cast=01234567-89ab-cdef-0123-456789abcdef"
BEAM_TV_kitchen="chromecast 192.168.1.32"
BEAM_TV_desk="cec auto"                                      # plugged into this computer (HDMI-CEC)
BEAM_SONOS_arc=192.168.1.40
```

- `beam setup` writes the TV and speaker lines, and the tools update a TV's address and MAC there when they change.
- Pairing keys are in `~/.config/beam/keys/`, one per TV and readable only by you, so keep them out of your dotfiles and commit just `config`.
- If `config` is a link to a file you can write (in your dotfiles, say), Beam writes through the link and it stays a link. If it's read-only (a home-manager link into the Nix store, say), what the tools learn goes to `~/.local/state/beam/learned` instead, and your file still wins; `beam use` and `beam forget` then refuse to change what your file sets, so edit it there.
- Any setting can also come from the environment. Run on its own, a tool (`cast`, `lgtv`, ...) lets the environment win over both files. `beam` reads the files after the environment, so through `beam` a setting written in `config` wins. The exceptions are the TV and the speaker: `BEAM_TV` and `BEAM_SONOS` from the environment beat `config`, like `beam -t NAME` and `beam -s NAME`, for that command and the steps of any scene it runs.
- The caster runs in the background, so after changing its settings stop it with `beam cast quit`; it restarts with them on the next cast.

| Setting | Default | Meaning |
|---|---|---|
| `BEAM_TV` | the first TV | The current TV, by name. In the environment (or `beam -t NAME`), it picks a TV for one command |
| `BEAM_TV_<name>` | set by `beam setup` | A TV: `<kind> <address> [mac=...] [sonos=<speaker>] [cast=<id>]`, kind `lg`, `samsung`, `androidtv`, `chromecast` (a Chromecast or Nest display: casting, volume, YouTube), `dlna` (casting only) or `cec`. `cast=` sends `beam cast` to the TV over Google Cast instead of DLNA; `beam setup` adds it to an Android/Google TV with Chromecast built-in, and `cast=no` goes back to DLNA. Only an `androidtv` line takes it: on any other kind it's ignored, with a warning (a `chromecast` TV always goes over Google Cast). A `cec` TV is the one this computer is plugged into, controlled over HDMI-CEC (Linux): its address is the CEC adapter (`auto` for the first one found, or a port from `cectv find`, like `/dev/cec0` or `/dev/ttyACM0`), and `addr=<n>` gives its CEC logical address when it isn't 0, the TV's usual one (`"cec /dev/cec0 addr=4"`). LG TVs are also found by mDNS if their address changes (when the MAC matches, so another LG TV isn't taken for this one); for others, reserve the TV's IP in your router or run `beam setup` again |
| `BEAM_SONOS_<name>` | set by `beam setup` | A Sonos speaker's address |
| `BEAM_SONOS` | the TV's `sonos=` | Environment only (or `beam -s NAME`): a speaker by name or address for one command |
| `BEAM_VIDEO_DIRS` | `~/Videos:~/Downloads:~/Movies` | Where the caster looks for videos |
| `CAST_HWENC` | `auto` | `auto`, `vaapi`, `nvenc`, `videotoolbox` (on a Mac), or `off` (CPU `libx264`) |
| `DLNA_PORT` | `8765` | Port the caster serves video on |
| `TV_SCREEN_LAYOUT` | `extend` | What `beam screen on` does: `extend` or `mirror` |
| `TV_SCREEN_MODE` / `_SCALE` / `_POS` / `_AUDIO` | `3840x2160@60` / `2` / `auto-right` / `tv` | The extra screen's mode, scale and position, and where its audio plays |
| `LGTV_HOST`, `SAMSUNGTV_HOST`, `ANDROIDTV_HOST`, `CECTV_ADAPTER`, `CAST_HOST` | — | Meant for the environment: an address (for `CECTV_ADAPTER`, a CEC adapter) for one command, bypassing the config. Don't put them in `config`: `beam` would then send every command to that address, whichever TV is picked |
| `CAST_DEBUG` | unset | `1` logs what the TV requests to `~/.local/state/cast/daemon.log`. Stop the caster with `beam cast quit` first. Set in `config`, it applies to casts started with `beam cast`; for `cast` on its own, export it in the environment |

## Security notes

- Pairing keys, tokens and the Android TV certificate are stored in `~/.config/beam/keys/`, readable only by you (`0600`, folder `0700`). Anyone with them can control your TV.
- TVs use self-signed certificates on the LAN, so TLS certificate checks are off for TV connections.
- A TV over HDMI-CEC needs no network and no pairing: anything on the HDMI cable can send it commands, so Beam keeps nothing for it in `keys/`.
- While casting, Beam shares only the video that's playing, on port 8765 at an unguessable URL, and answers only the TV it's casting to (and this machine).
- To a Google Cast device, Beam connects on the device's own port (8009), with [pychromecast](https://github.com/home-assistant-libs/pychromecast), which uv fetches the first time. `beam setup` finds Cast devices with an mDNS question (`_googlecast._tcp`) to each address on your network, and trusts only the address an answer comes from. Subtitles for a Cast device are served as WebVTT that any web page may read (its player needs that), at the same unguessable URL, to the TV only.
- `beam web` answers only requests that carry its key (from the link it prints, then a cookie on the phone), runs only a fixed list of Beam commands, and can't open or list files on this machine. It's plain HTTP, so anyone who can watch your Wi-Fi traffic could see the key; use it on a network you trust, and `beam web --new-token` if the link leaks: it signs every phone out at once, even from a `beam web` that's already running. A connection that sends nothing, or a partial request, is dropped after 10 seconds.
- `beam devmode` talks to LG's developer servers to renew the session. Besides installing, and the few Python libraries Beam downloads the first time it needs them, nothing else leaves your LAN except the YouTube and web-video requests you ask for. While the remote window is open and an LG TV is showing YouTube, Beam links to YouTube the way a phone's cast button does, to show what's playing and where.
