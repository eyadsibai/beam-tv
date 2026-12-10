# Configuration and security

The settings file, every setting, and what Beam does on your network.

## Configuration

Everything lives in one file, `~/.config/beam/config` (shell syntax; see [`examples/config`](../examples/config)):

```sh
BEAM_TV=living_room                                          # the current TV
BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
BEAM_TV_bedroom="androidtv 192.168.1.31 speaker=den"
BEAM_TV_desk="cec auto"                                      # plugged into this computer (HDMI-CEC)
BEAM_SONOS_arc=192.168.1.40                                  # a Sonos
BEAM_SPEAKER_den="heos 192.168.1.41"                         # a Denon or Marantz (HEOS)
BEAM_SPEAKER_study="musiccast 192.168.1.42"                  # a Yamaha (MusicCast)
```

- `beam setup` writes the TV and speaker lines, and the tools update a TV's address and MAC there when they change.
- Pairing keys are in `~/.config/beam/keys/`, one per TV and readable only by you, so keep them out of your dotfiles and commit just `config`.
- If `config` is a link to a file you can write (in your dotfiles, say), Beam writes through the link and it stays a link. If it's read-only (a home-manager link into the Nix store, say), what the tools learn goes to `~/.local/state/beam/learned` instead, and your file still wins; `beam use` and `beam forget` then refuse to change what your file sets, so edit it there.
- Any setting can also come from the environment. Run on its own, a tool (`cast`, `lgtv`, ...) lets the environment win over both files. `beam` reads the files after the environment, so through `beam` a setting written in `config` wins. The exceptions are the TV and the speaker: `BEAM_TV` and `BEAM_SPEAKER` (or `BEAM_SONOS`) from the environment beat `config`, like `beam -t NAME` and `beam -s NAME`, for that command and the steps of any scene it runs.
- The caster runs in the background, so after changing its settings stop it with `beam cast quit`; it restarts with them on the next cast.

| Setting | Default | Meaning |
|---|---|---|
| `BEAM_TV` | the first TV | The current TV, by name. In the environment (or `beam -t NAME`), it picks a TV for one command |
| `BEAM_TV_<name>` | set by `beam setup` | A TV: `<kind> <address> [mac=...] [speaker=<speaker>]`, kind `lg`, `samsung`, `androidtv`, `dlna` (casting only) or `cec`. A `cec` TV is the one this computer is plugged into, controlled over HDMI-CEC (Linux): its address is the CEC adapter (`auto` for the first one found, or a port from `cectv find`, like `/dev/cec0` or `/dev/ttyACM0`), and `addr=<n>` gives its CEC logical address when it isn't 0, the TV's usual one (`"cec /dev/cec0 addr=4"`). LG TVs are also found by mDNS if their address changes (when the MAC matches, so another LG TV isn't taken for this one); for others, reserve the TV's IP in your router or run `beam setup` again |
| `BEAM_SPEAKER_<name>` | set by `beam setup` | A speaker: `<kind> <address> [zone=...] [pid=...] [port=...]`, kind `sonos`, `heos` (Denon, Marantz) or `musiccast` (Yamaha). `zone` is a MusicCast zone (`main`, the default, or `zone2` to `zone4`); `pid` is a HEOS player id, needed only when the speaker at that address hosts several players and none is at that address. A TV's `speaker=<name>` plays its volume there |
| `BEAM_SONOS_<name>` | set by `beam setup` for a Sonos | A Sonos speaker's address: the same as `BEAM_SPEAKER_<name>="sonos <address>"`, and still how setup saves a Sonos. A TV's `sonos=<name>` is the older spelling of `speaker=` and still works. If both lines name one speaker, `BEAM_SPEAKER_` wins |
| `BEAM_SPEAKER` (or `BEAM_SONOS`) | the TV's `speaker=` | Environment only (or `beam -s NAME`): a speaker by name, address, or `kind:address` (`heos:192.168.1.41`; a bare address that isn't set up is taken for a Sonos) for one command |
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
- `beam web` answers only requests that carry its key (from the link it prints, then a cookie on the phone), runs only a fixed list of Beam commands, and can't open or list files on this machine. It's plain HTTP, so anyone who can watch your Wi-Fi traffic could see the key; use it on a network you trust, and `beam web --new-token` if the link leaks: it signs every phone out at once, even from a `beam web` that's already running. A connection that sends nothing, or a partial request, is dropped after 10 seconds.
- Volume on a Denon or Marantz speaker goes over the HEOS CLI (TCP port 1255), and on a Yamaha over its Extended Control HTTP API (port 80), both on your network only, with short timeouts, size limits on the replies, and no redirects followed.
- `beam devmode` talks to LG's developer servers to renew the session. Besides installing, and the few Python libraries Beam downloads the first time it needs them, nothing else leaves your LAN except the YouTube and web-video requests you ask for. While the remote window is open and an LG TV is showing YouTube, Beam links to YouTube the way a phone's cast button does, to show what's playing and where.
