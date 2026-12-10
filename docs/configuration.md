# Configuration and security

The settings file, every setting, and what Beam does on your network.

## Configuration

Everything lives in one file, `~/.config/beam/config` (shell syntax; see [`examples/config`](../examples/config)):

```sh
BEAM_TV=living_room                                          # the current TV
BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
BEAM_TV_bedroom="androidtv 192.168.1.31"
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
| `BEAM_TV_<name>` | set by `beam setup` | A TV: `<kind> <address> [mac=...] [sonos=<speaker>]`, kind `lg`, `samsung`, `androidtv`, `dlna` (casting only) or `cec`. A `cec` TV is the one this computer is plugged into, controlled over HDMI-CEC (Linux): its address is the CEC adapter (`auto` for the first one found, or a port from `cectv find`, like `/dev/cec0` or `/dev/ttyACM0`), and `addr=<n>` gives its CEC logical address when it isn't 0, the TV's usual one (`"cec /dev/cec0 addr=4"`). An Android TV with [network debugging](using-beam.md#android-tv-network-debugging-adb) also has `adb=1` (and `adbport=<port>` for Wireless debugging's port), written by `beam tv adb setup`. LG TVs are also found by mDNS if their address changes (when the MAC matches, so another LG TV isn't taken for this one); for others, reserve the TV's IP in your router or run `beam setup` again. An Android TV also takes `api_port=` and `pair_port=` when its remote isn't on 6466 and 6467 (the [test emulator](../CONTRIBUTING.md#the-android-tv-emulator) behind other local ports, say) |
| `BEAM_SONOS_<name>` | set by `beam setup` | A Sonos speaker's address |
| `BEAM_SONOS` | the TV's `sonos=` | Environment only (or `beam -s NAME`): a speaker by name or address for one command |
| `BEAM_LIBRARY_<name>` | set by `beam library add` | A Jellyfin or Plex server to cast from: `<jellyfin\|plex> <url> [user=<id>] [server=<id>]`. Its token is in `keys/library/<name>.token`, with the address it's for. `server=<id>` is the server's own id: an item queued from one server isn't played from another one later given the same name |
| `BEAM_VIDEO_DIRS` | `~/Videos:~/Downloads:~/Movies` | Where the caster looks for videos |
| `BEAM_APPS` | `Netflix, YouTube, Prime Video, Plex` | Your favourite apps, comma-separated, any case: the app buttons on the Omarchy remote, the Mac app and `beam web`. Each remote shows only the ones the current TV can open; `beam apps` says which and why ([more](using-beam.md#app-buttons-your-favourites)) |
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
- A link can carry an access token, and any program on your computer can read another's command line (`ps`, `/proc`). So the Omarchy remote and caster, the Mac app, `beam web` and `beam mcp` never put a pasted link, a file path or a YouTube search in one: they hand it over on stdin (`beam cast --stdin`, `cast play|add --stdin`, `beam tv youtube|ytsearch|open --stdin`), at most 16 KB a line and 1 MB for a list (a file whose name has a line break in it can only be cast from a terminal). Beam passes a link on to yt-dlp the same way (`--batch-file -`), and ffmpeg reads the video through the cast service at a loopback address with a random key, which fetches it with the link's headers (checking the server's certificate, and following redirects only to web addresses); an HLS playlist comes back rewritten so its segments go that way too. Errors say "the link" instead of quoting it, and the cast queue and remembered positions, which hold the links, are readable only by you. What still shows in a command line: that random loopback address (another program on the computer, yours or another user's, could watch the video through it while it plays, but never learn the link), and a local file's path, which ffprobe and ffmpeg are given as it is. Typing in the terminal (`beam cast URL`) still works, and puts the link in that command's line, as any command does.
- Jellyfin and Plex (`beam library`): Beam keeps only the server's token, in `~/.config/beam/keys/library/<name>.token` (`0600`), never your Jellyfin password, which goes to the server once. Requests to the server carry the token in a header. To play a video directly, the TV gets the server's address with the token in it (`ApiKey=` for Jellyfin, `X-Plex-Token=` for Plex): that address goes only to the TV, in the cast request, and is never printed, logged or saved in the queue; `--json` output gives the address without it. When a video is converted, `ffmpeg` reads it from the caster on `127.0.0.1` at an unguessable address, and the caster fetches it from the server with the token in a header, so no command line or environment on this machine holds the token. That relay address is in `ffmpeg`'s arguments, so another program on this machine could watch the video through it while it plays, but never learn the token; the address stops working a few videos later. When Beam itself asks the server (to browse, or for the relay), a redirect takes the token only to the same server: one to another host, or from `https` down to `http`, goes without it. When the TV plays a video directly, the token is in the address the TV fetches, and the TV follows any redirect from there on its own, beyond Beam's reach. Anyone with the token (or that address) can play from your server: on a TV you don't trust, revoke it (Jellyfin: *Dashboard > Devices* or *API Keys*; Plex: *Authorized Devices*).
- `beam devmode` talks to LG's developer servers to renew the session. Besides installing, and the few Python libraries Beam downloads the first time it needs them, nothing else leaves your LAN except the YouTube and web-video requests you ask for, and requests to a Jellyfin or Plex server you set up. While the remote window is open and an LG TV is showing YouTube, Beam links to YouTube the way a phone's cast button does, to show what's playing and where.
