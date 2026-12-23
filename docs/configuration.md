# Configuration and security

## Configuration

Beam reads `~/.config/beam/config.toml` (or `$XDG_CONFIG_HOME/beam/config.toml`). `beam setup` writes TV and speaker tables, and you can edit the file by hand. Run `beam help config` for a quick reference to the file and the migration command. See [the example](../examples/config.toml).

```toml
default = "living_room"
apps = ["Netflix", "YouTube", "Shahid", "Plex"]

[tv.living_room]
kind = "lg"
host = "<ip>"
mac = "aa:bb:cc:dd:ee:ff"
speaker = "arc"

[tv.bedroom]
kind = "androidtv"
host = "<ip>"
speaker = "den"
# cast = "<cast-id>"

[tv.kitchen]
kind = "chromecast"
host = "<ip>"

[tv.desk]
kind = "cec"
host = "auto"

[speaker.arc]
kind = "sonos"
host = "<ip>"

[speaker.den]
kind = "heos"
host = "<ip>"

[speaker.study]
kind = "musiccast"
host = "<ip>"
zone = "main"
```

Use literal TOML strings, numbers, booleans and arrays. `#` starts a comment outside strings. Beam never runs shell code from settings or expands shell expressions such as `$HOME` and `$(...)`. Use full paths in settings when needed. Put root keys such as `default`, `apps` and `video_dirs` before the first table. Beam validates the document before settings-dependent commands proceed. Invalid TOML names the file and line and exits 2. `beam doctor` also identifies the problem.

Settings changes preserve unrelated comments and use atomic replacement. If an edit cannot preserve the document safely, Beam asks you to edit it yourself. After an interrupted write, the next settings change removes Beam's abandoned temporary copies while holding the settings lock.

### The new name, Rimokon

Beam is now called Rimokon, and the command is `rimokon`. Every old name goes on working for now, and no TV needs pairing again:

- **The command:** `beam` runs the same program. On a terminal it says "beam is now rimokon" first; scripts see no change. If you go back to v0.12.0, a sleep timer set as `rimokon` that isn't due yet won't turn the TV off: set it again.
- **The folders:** settings (with the pairing keys), state and cache are each in a `rimokon` folder, such as `~/.config/rimokon`. Where there's only a `beam` one, that's used as it is. If both are there, the `rimokon` one is used, unless it's empty.
- **Environment variables:** `RIMOKON_TV` and the rest work like `BEAM_TV` and the rest. If both are set, the new one wins, even when it's empty. An older Beam knows only the `BEAM_` names: if you go back to one, use those again, in `config.toml`'s `[environment]` too.

To rename the folders, run this once:

```sh
rimokon settings move
```

It keeps their files and permissions, never overwrites anything, and leaves the old name as a link, so programs that are already running keep working. If it was interrupted, run it again. If something is casting, end it first with `rimokon cast quit`; an idle cast service is ended for you, and an open remote carries on by itself. A folder that your dotfiles manage (home-manager, stow) isn't moved: the command says what to change there instead. `rimokon doctor` lists the old names you still use.

### Upgrading to v0.11.0

Convert the previous plain user settings file explicitly. The original `config` remains untouched as your backup.

```sh
beam settings migrate
```

If your configuration is managed by home-manager or is read-only, generate the converted TOML in a separate private file.

```sh
umask 077
beam settings migrate --print > "$HOME/config.toml.review"
```

Review the output, then save it as a new `config.toml` at `~/.config/beam/config.toml` (or link a new file from your managed source there). Keep the old `config` as your backup, with its original contents. With home-manager, if ordinary migration has already created a regular TOML file, copy that file into your dotfiles first, then remove the regular `~/.config/beam/config.toml` before running `home-manager switch` to install the managed link.

The converter reads only the former user file. It ignores the process environment and the learned file. It keeps old comments in the untouched backup because they may contain secrets, so review and restore any comments you want in the new file. It refuses shell expressions, reserved process-only keys and saved secrets and reports the offending line without revealing the value. Put secrets in their existing private key storage or the process environment. The converter cannot overwrite existing TOML or write through a managed directory link. Ordinary commands use TOML exclusively. If only the former file exists, ordinary settings-dependent commands exit 78 with conversion instructions. `beam doctor` exits 78 with the same instructions before running its checks. Help, version, menu installation/removal/printing and the converter still work. Background workers can use this exit status to stop without a restart loop. If a service has stopped with exit 78, start it again after conversion. **The converter and old-file message will be removed in a later release.**

### Settings and precedence

The following table maps the former setting names to TOML keys. Existing environment overrides keep their names.

| Old key | TOML key | Type | Default / behavior |
|---|---|---|---|
| `BEAM_TV` | `default` | string | First known TV if absent; preserve the saved selector |
| `BEAM_TV_<name>` | `[tv.<name>]` | table | See TV fields below |
| `BEAM_SPEAKER_<name>` | `[speaker.<name>]` | table | See speaker fields below |
| `BEAM_SONOS_<name>` | `[speaker.<name>]` | table | `kind = "sonos"`, `host` from the old value |
| `BEAM_LIBRARY_<name>` | `[library.<name>]` | table | See library fields below |
| `BEAM_APPS` | `apps` | array of strings | Netflix, YouTube, Prime Video, Plex when absent; app names are case-insensitive and shown in your order |
| `BEAM_VIDEO_DIRS` | `video_dirs` | array of strings | Videos, Downloads and Movies under your home folder when absent |
| `CAST_HWENC` | `cast.hwenc` | string | `auto` (default), `vaapi`, `nvenc`, `videotoolbox` (Mac), or `off` (CPU libx264) |
| `DLNA_PORT` | `cast.dlna_port` | integer | 8765; a value of 0 requests a kernel-selected port when casting starts. With a configured network TV and ufw running, `beam doctor` advises setting a fixed port. `beam firewall` refuses a changing port |
| `CAST_PROXY_DNS` | `cast.proxy_dns` | boolean | false; see the proxy and debugging notes below |
| `CAST_DEBUG` | `cast.debug` | boolean | false; logs the TV’s requests, its playback states while a video starts, and a DLNA TV’s answer to Play |
| `TV_SCREEN_LAYOUT` | `screen.layout` | string | `extend` (default) or `mirror` |
| `TV_SCREEN_MODE` | `screen.mode` | string | `3840x2160@60`; mode syntax remains the screen tool's |
| `TV_SCREEN_SCALE` | `screen.scale` | number (integer or finite float) | 2; positive scale |
| `TV_SCREEN_POS` | `screen.pos` | string | `auto-right`; retain other position forms |
| `TV_SCREEN_AUDIO` | `screen.audio` | string | `tv` (default) or `local` |
| `BEAM_NO_DISCOVERY` | `discovery.disabled` | boolean | false; see the discovery notes below |
| `BEAM_LOG_DEBUG` | `log.debug` | boolean | false; `beam logs --debug-on` or `beam logs --debug-off` changes it |
| `BEAM_LOG_MAX` | `log.max_bytes` | integer | 1048576; positive maximum log size, from `shared/beamlog` |
| `BEAM_WEB_PORT` | `web.port` | integer | 8770; 1–65535; `beam web --port` still wins |
| `http_proxy`, `https_proxy`, `ftp_proxy`, `all_proxy`, `no_proxy` and their exact uppercase forms | `environment.<exact key>` | string | Preserve distinct casing and values, including when both cases are supplied |

### Named TV fields

| Old TV word | TOML key under `tv.<name>` | Type | Meaning |
|---|---|---|---|
| first bare word | `kind` | string | Canonical `lg`, `samsung`, `androidtv`, `chromecast`, `dlna`, `cec`; accept existing aliases and preserve unknown kinds for existing unsupported-kind diagnostics |
| second bare word | `host` | string | Hostname, IPv4/IPv6 text, or CEC adapter (`auto`, device path). Keep provider-specific address syntax |
| `mac=` | `mac` | string | MAC address as text |
| `speaker=`, `sonos=` | `speaker` | string | A named speaker; the newer spelling wins when both are nonempty |
| `cast=` | `cast` | string | Android TV's Cast ID or `"no"` to select DLNA; preserve existing disabling aliases and warning on non-Android kinds |
| `addr=` | `addr` | integer | CEC logical address 0–14 (default 0) |
| `adb=` | `adb` | boolean | Android TV network debugging flag, saved by `beam tv adb setup` |
| `adbport=` | `adbport` | integer | Android wireless-debugging port, absent for default behavior |
| `api_port=` | `api_port` | integer | Remote API port, default 6466 |
| `pair_port=` | `pair_port` | integer | Pairing port, default 6467 |
| `sdb=` | `sdb` | boolean | Samsung app inventory via Tizen Studio |
| any other `word=value` | `extra.<word>` | string | Losslessly preserve other old fields, using quoted keys as needed. Do not give these fields new behavior |

The table name supplies the device name (lowercase letters, digits and underscores). `kind` and `host` can be absent when the learned file supplies them. An explicit `false` overrides a learned `true`. Use `speaker = ""` or `beam link none` to clear a learned speaker link. An explicitly specified `adbport`, `api_port`, `pair_port` or speaker port must be 1–65535.

An Android TV can use Google Cast instead of DLNA when `cast` contains its Cast ID. Set `cast = "no"` to use DLNA. A Chromecast device always uses Google Cast. With HDMI-CEC on Linux, `host = "auto"` selects the first adapter; use an adapter listed by `beam adapters` (for example `/dev/cec0`) to select another. The optional logical address `addr` is 0 for a normal TV. LG TVs can be found again by mDNS if their address changes and the MAC matches. Reserve the address in your router for other kinds, or run `beam setup` again. When another TV of the same kind gets the saved TV's old address, setup checks its MAC and sets up the new TV under its own name.

### Speakers and library servers

A speaker table can be configured on its own. No TV table or default TV is required to use the speaker with a command such as `beam -s arc vol 20` (use its configured name), or with the Mac app.

| Old word | TOML key | Type | Meaning |
|---|---|---|---|
| speaker first word (or legacy bare Sonos address) | `speaker.<name>.kind` | string | `sonos`, `heos`, `musiccast`, existing aliases normalized |
| speaker address | `speaker.<name>.host` | string | Host or literal address |
| speaker `zone=` | `speaker.<name>.zone` | string | MusicCast `main` or `zone2`–`zone4`; default main |
| speaker `pid=` | `speaker.<name>.pid` | string | HEOS player identifier as text, needed when the receiver hosts several players and none is at its address |
| speaker `port=` | `speaker.<name>.port` | integer | Per-speaker port when the driver supports it |
| other speaker words | `speaker.<name>.extra.<word>` | string | Preserve unknown words |
| library first word | `library.<name>.kind` | string | `jellyfin` or `plex` |
| library second word | `library.<name>.url` | string | Server URL |
| library `user=` | `library.<name>.user` | string | User identifier |
| library `server=` | `library.<name>.server` | string | Server identity guard for queued items |
| other library words | `library.<name>.extra.<word>` | string | Preserve the original text, even where the present library reader ignores it |

- Missing `apps` or `video_dirs` uses the defaults. An explicit empty array selects no app buttons or video directories.
- `learned` at `~/.local/state/beam/learned` keeps its machine-written plain format. Your TOML values win field by field for TVs and replace the whole named speaker or library record. If a learned Sonos and a named speaker have the same name, the user’s TOML entry wins. An explicit speaker link replaces either learned spelling. If the TOML is read-only, learned values are saved in `learned`; commands changing a value owned by that TOML ask you to edit it there. Writable TOML links retain their link-preserving edits.
- Ordinary `beam` exports the saved values over its original environment. Standalone compatibility tools use nonempty environment values first. Explicit `-t` and `-s` selections and environment `BEAM_TV`, `BEAM_SPEAKER` or `BEAM_SONOS` still choose the TV or speaker for an invocation. A process with discovery disabled remains disabled even if the saved setting differs. Named devices and libraries appear in lists only when saved in the settings files. `BEAM_SPEAKER` (or `BEAM_SONOS`) also accepts a speaker address or `kind:<ip>` for a command. A bare address that is not set up is treated as a Sonos.
- Address overrides such as `LGTV_HOST`, `SAMSUNGTV_HOST`, `ANDROIDTV_HOST`, `CECTV_ADAPTER` and `CAST_HOST` are intended for individual commands. Existing permitted extension keys can be kept as strings in `[environment]`, including unknown plain settings and proxy variables with their exact (uppercase or lowercase) names. Saved address overrides apply regardless of the selected TV; the converter warns about them and lists preserved extension keys by name. Test and authorization variables and operating-system variables such as `HOME`, `PATH` and `XDG_*` belong in the process environment.
- Pairing keys and library tokens remain in the private `keys/` directory next to the user config. Keep them out of dotfiles. Restart a running caster with `beam cast quit` to apply changed caster settings. After upgrading or moving the checkout, the caster notices its old service and restarts when safe.

### Volume limits

Volume limits are optional. Add these tables to `config.toml` for the named TVs or speakers you already set up. Use an IANA time zone such as `Europe/London`, or `UTC`.

```toml
[volume_limits]
timezone = "Europe/London"

[volume_limits.tv.living]
quiet_hours = [
  { from = "23:00", to = "07:00", max = 25 },
  { from = "01:00", to = "06:00", max = 15 },
]
app_startup = { netflix = 20 }

[volume_limits.speaker.soundbar]
quiet_hours = [{ from = "23:00", to = "07:00", max = 20 }]
```

Use 24-hour `HH:MM` times and integer levels from 0 to 100. A window includes its start and excludes its end, can cross midnight, and must have distinct endpoints. When windows overlap, the lowest maximum applies. Times follow the named zone through daylight-saving changes.

Limits apply to the output that receives the command. If `living` links to `soundbar`, then `beam vol` uses the soundbar's limits and `beam tv vol` uses the TV's. Aliases for the same output share the lowest applicable cap. MusicCast zones and HEOS players can have separate rules. A HEOS player keeps its limit across controller addresses with the same player ID. Set `pid` explicitly for each HEOS speaker with quiet hours to distinguish it from other players. Until the configured player ID is known, its limit may also apply to another HEOS player. An unresolved hostname with a configured limit is handled conservatively.

An above-limit request receives an error naming the allowed level. Volume down and explicit mute remain available where the device can perform them safely. Some devices only support volume keys or toggled mute. Beam refuses increases it cannot safely bound and unmute when it cannot establish a safe current level. Android TV checks fresh reports before a policy-controlled mute toggle. Raw HDMI-CEC mute-toggle and restore-volume keys are refused during quiet hours because CEC cannot establish the TV’s own level from its audio system’s report. Samsung volume-up and mute key holds are refused whenever that output has quiet hours configured, because the TV controls the repeat and a hold could cross into a quiet window.

`app_startup` maps the app IDs from `beam apps --all` to startup levels. When an explicit `beam app` launch matches one, Beam first sets that level on the TV's linked speaker or the TV itself. If the level cannot be applied safely, including when a linked speaker rounds it to a different level, the launch stops with an error. Listing apps and ordinary playback do not change the level.

The rules also apply to Beam commands made by scenes, desktop remotes, web, MCP and MPRIS. While a Sonos quiet-hour rule is configured, unknown commands delegated to soco-cli are refused because they may change a group's volume outside Beam's checks. Native Sonos commands and proven read-only delegated commands such as `list_queue` and `group_volume` without arguments remain available.

When volume tables are configured, Beam serializes audio operations for each physical output across its processes. Aliases for the same output share its lock, including a linked speaker and the same speaker named directly. HEOS locks follow the player ID across controller addresses, MusicCast locks follow each zone, and HDMI-CEC covers the adapter's shared audio system. An app's startup volume and launch hold the selected output's lock. A slow TV cannot hold up an unrelated speaker. A command that might make the sound louder waits at most two seconds for the lock, then refuses with a message to try again. A direct mute or native volume-down key waits only briefly and can proceed if the lock is unavailable. Android's mute key and an HDMI-CEC audio system's mute key toggle the state, so they need the lock. Chromecast and MusicCast volume steps, and long HEOS steps, read a level and then set an absolute level; those also need the lock. A direct HDMI-CEC TV mute remains available. These rules apply whenever volume tables are configured, even outside a quiet window. LG mute requests addressed through aliases of the same connected TV use the same ordering state. An LG mute-ordering file that cannot be written does not prevent a permitted unmute while the policy lock can still be taken. If another process holds the ordering lock itself, Beam can send a direct mute without recording its order. An unmute or toggle refuses after a brief wait because the order is uncertain. Beam remembers a completed mute even if it cannot update the locked ordering file, so an older waiting unmute leaves it muted. Unusable nonregular lock files are left alone rather than opened as a stream. Output locks are unused when volume tables are absent. The LG and Android remotes retain the last valid settings during an incomplete config edit. The remote pipe prints one warning on stderr per invalid edit episode and uses newly valid settings on the next volume command. If a volume rule names an unknown TV or speaker, `beam doctor` names the misspelt table and warns that its limit does not apply. Beam does not change volume automatically when a quiet window begins or ends. The rules govern commands sent by Beam. A physical remote, the TV's own apps, or other software can change the level independently, including during a Beam command. Remove the volume tables to disable the feature.

### Discovery, debugging and proxies

The multi-device scan runs only when you ask with `beam discover` or `beam setup`. The direct sweep covers a connected private IPv4 network up to a /22, or its local /24 if it is larger. It directs UDP queries to up to 1,024 addresses in two batches across all networks. When all eligible addresses fit within that limit, the local /24 is queried first. If more addresses are available, the starting place changes between searches. TCP probes ask LG 3001, Samsung 8001, Android TV 6466, Google Cast 8009, Sonos 1400, HEOS 1255 and MusicCast HTTP 80 in the same four-second batches as the UDP sweep. Each connection has up to 1.3 seconds, with at most 3,584 simultaneous connections (fewer when the file-descriptor limit requires it). When a second batch follows, the first stops starting probes after one second. A low file-descriptor limit can leave some ports untried. The TCP stage has a 7.4-second budget. Discovery and metadata requests together have a twelve-second budget. After SSDP two-address confirmation, up to 32 discovered addresses are enriched at once. The read-only Cast setup API lookup has up to four seconds across HTTPS port 8443 and HTTP port 8008. A display found only by this API is reported with cast capability, without assigning its unauthenticated UUID to a saved TV.

Sonos and HEOS mDNS advertisements are hints for their own read-only descriptions. An open speaker port alone never qualifies a device. The Sonos UPnP description, HEOS local player list or MusicCast YXC device and network descriptions must identify it. Speaker checks have up to two seconds per address, with known TV replies enriched before hosts that merely have HTTP open. Groups of independently identified Sonos or HEOS speakers are listed once when both the member and coordinator agree on membership. Saved group members remain usable by their own addresses. The saved-device checks and interactive setup that follow the scan have their own waits. Multicast replies can still identify a device elsewhere on that connected network for directed verification. Known container, VM and VPN interfaces (including tailnets) are excluded. A second scan in the same Beam profile reports that one is already running and exits with status 1, without a device list. If the state directory or lock cannot be written, the search continues without a lock. A device outside this scope can still be addressed explicitly with `beam setup <its address>` when the configured route and discovery setting permit it. These scans are independent of the usual directed commands for a configured device.

- Set `disabled = true` under `[discovery]` or run a command with `BEAM_NO_DISCOVERY=1` to disable discovery. This stops mDNS, searches by `beam discover` and undirected `beam setup`, and Wake-on-LAN broadcast beyond this computer. TVs and speakers explicitly addressed in settings or the process environment still work, as does directed setup against a loopback simulator. This setting is not a network sandbox and does not restrict explicitly addressed devices or external tools such as soco-cli. Tests set it by default and use [sealed networks](../CONTRIBUTING.md#tests) for discovery tests.
- `LGTV_DEBUG=1 beam tv status` prints LG connection, pairing and command timings to stderr for one invocation. Use `BEAM_DEBUG=1 beam <command>` for one invocation's detailed log. For persistent DEBUG logging, run `beam logs --debug-on` or set `debug = true` under `[log]`. Use `beam logs --debug-off` to turn it off.
- Proxy variables are `http_proxy`, `https_proxy`, `ftp_proxy`, `all_proxy`, `no_proxy` or their uppercase forms. Keep credentials in the private process environment. When only the proxy can resolve a name (for instance split DNS), use `proxy_dns = true` under `[cast]` or the environment override `CAST_PROXY_DNS=1`. Beam gives those names to the proxy and cannot check where they resolve. Other names still use the addresses Beam checked. See [troubleshooting](troubleshooting.md) for the restrictions.
- To log the TV's requests, its recognized playback states during cast startup, and a DLNA TV's answer to Play (with how long it took) to `~/.local/state/cast/daemon.log`, set `debug = true` under `[cast]` (or `CAST_DEBUG=1` in the environment). Stop the caster with `beam cast quit` first so the next command starts it with the changed settings.

## Security notes

- Pairing keys, tokens and the Android TV certificate are stored in `~/.config/beam/keys/`, readable only by you (`0600`, folder `0700`). Anyone with them can control your TV.
- TVs use self-signed certificates on the LAN, so TLS certificate checks are off for TV connections.
- A TV over HDMI-CEC needs no network and no pairing: anything on the HDMI cable can send it commands, so Beam keeps nothing for it in `keys/`.
- While casting, Beam shares only the video that's playing, on the casting port (8765 by default) at an unguessable URL, and answers only the TV it's casting to (and this machine).
- To a Google Cast device, Beam connects on the device's own port (8009), with a Cast client of its own in `beam`. `beam setup` finds Cast devices with an mDNS question (`_googlecast._tcp`) to each address on your network, and trusts only the address an answer comes from. Subtitles for a Cast device are served as WebVTT that any web page may read (its player needs that), at the same unguessable URL, to the TV only.
- `beam web` answers only requests that carry its key (from the link it prints, then a cookie on the phone), runs only a fixed list of Beam commands, and can't open or list files on this machine. It's plain HTTP, so anyone who can watch your Wi-Fi traffic could see the key; use it on a network you trust, and `beam web --new-token` if the link leaks: it signs every phone out at once, even from a `beam web` that's already running. A connection that sends nothing, or a partial request, is dropped after 10 seconds.
- The [Send to TV browser extension](../extension/README.md) talks to `beam web`'s `/cast` and `/tvs` with the key in an `X-Rimokon-Token` header (or `X-Beam-Token`, as before), never in an address, and the link to send in a JSON body (a link in the query string is refused). `beam web` lets only browser extensions read those answers from another origin (CORS for `chrome-extension://` and `moz-extension://`, never with cookies), and refuses `/cast` and `/tvs` from any other website even with the key. The bookmarklet's `/send` page carries no key: it uses the cookie of a browser that opened the link, and sends nothing until you click. The extension has no host permissions: it reads only the tab you click it on, when you click.
- Volume on a Denon or Marantz speaker goes over the HEOS CLI (TCP port 1255), and on a Yamaha over its Extended Control HTTP API (port 80), both on your network only, with short timeouts, size limits on the replies, and no redirects followed.
- A link can carry an access token, and any program on your computer can read another's command line (`ps`, `/proc`). So the Linux remote and caster, the Mac app, `beam web` and `beam mcp` never put a pasted link, a file path or a YouTube search in one (nor `beam web` and `beam mcp` the text to type): they hand it over on stdin (`beam cast --stdin`, `cast play|add --stdin`, `beam tv youtube|ytsearch|open --stdin`, `beam youtube search --on-tv --stdin`), at most 16 KB a line and 1 MB for a list (a file whose name has a line break in it can only be cast from a terminal). Beam passes a link on to yt-dlp the same way (`--batch-file -`), and ffmpeg reads the video through the cast service at a loopback address with a random key, which fetches it with the link's headers (checking the server's certificate, and following redirects only to web addresses); an HLS playlist comes back rewritten so its segments go that way too. Errors say "the link" instead of quoting it, and the cast queue and remembered positions, which hold the links, are readable only by you. What still shows in a command line: that random loopback address (another program on the computer, yours or another user's, could watch the video through it while it plays, but never learn the link), and a local file's path, which ffprobe and ffmpeg are given as it is. Typing in the terminal (`beam cast URL`) still works, and puts the link in that command's line, as any command does.
- Jellyfin and Plex (`beam library`): Beam keeps the server's token in `~/.config/beam/keys/library/<name>.token` (`0600`). New Jellyfin password sessions also store their anonymous device identity in that file. Your password goes to the server once and is never saved. Requests to the server carry the token in a header. To play a video directly, the TV gets the server's address with the token in it (`ApiKey=` for Jellyfin, `X-Plex-Token=` for Plex): that address goes only to the TV, in the cast request, and is never printed, logged or saved in the queue; `--json` output gives the address without it. When a video is converted, `ffmpeg` reads it from the caster on `127.0.0.1` at an unguessable address, and the caster fetches it from the server with the token in a header, so no command line or environment on this machine holds the token. That relay address is in `ffmpeg`'s arguments, so another program on this machine could watch the video through it while it plays, but never learn the token; the address stops working a few videos later. When Beam itself asks the server (to browse, or for the relay), the token goes only to the same server (same host and port, and `https` never down to `http`): a redirect to another host goes without it, and so does any address an HLS playlist names on another server (a segment, a key, another playlist), which also loses a token in its query. A link's cookies and `Authorization` header are kept to the link's server the same way. When the TV plays a video directly, the token is in the address the TV fetches, and the TV follows any redirect from there on its own, beyond Beam's reach. Anyone with the token (or that address) can play from your server: on a TV you don't trust, revoke it (Jellyfin: *Dashboard > Devices* or *API Keys*; Plex: *Authorized Devices*).
- `beam devmode` talks to LG's developer servers to renew the session. Besides installing, nothing else leaves your LAN except the YouTube and web-video requests you ask for, and requests to a Jellyfin or Plex server you set up. While the remote window is open and an LG TV is showing YouTube, Beam links to YouTube the way a phone's cast button does, to show what's playing and where.
