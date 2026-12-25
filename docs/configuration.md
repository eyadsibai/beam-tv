# Configuration and security

## Roku

For a Roku TV or player, use `rimokon setup` or save a TV with `kind = "roku"` and `host = "<host>"`. The optional integer `api_port` defaults to 8060. `ROKUTV_HOST` overrides the address for one command. The speaker link works as for other TVs. Setup learns an identity from the device information when available. If that identity changes, run setup again before sending a key. [Controls and limits](using-beam.md#roku-tvs-and-players).

## Configuration

Rimokon reads `~/.config/rimokon/config.toml` (or `$XDG_CONFIG_HOME/rimokon/config.toml`). `rimokon setup` writes TV and speaker tables, and you can edit the file by hand. Run `rimokon help config` for a quick reference to the file and the migration command. See [the example](../examples/config.toml).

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

Use literal TOML strings, numbers, booleans and arrays. `#` starts a comment outside strings. Rimokon never runs shell code from settings or expands shell expressions such as `$HOME` and `$(...)`. Use full paths in settings when needed. Put root keys such as `default`, `apps` and `video_dirs` before the first table. Rimokon validates the document before settings-dependent commands proceed. Invalid TOML names the file and line and exits 2. `rimokon doctor` also identifies the problem.

Settings changes preserve unrelated comments and use atomic replacement. If an edit cannot preserve the document safely, Rimokon asks you to edit it yourself. After an interrupted write, the next settings change removes Rimokon's abandoned temporary copies while holding the settings lock.

### The new name, Rimokon

Beam is now called Rimokon, and the command is `rimokon`. The old command, folders and variables go on working for now, and no TV needs pairing again:

- **The command:** `beam` runs the same program. On a terminal it says "beam is now rimokon" first. Scripts go on working, but can notice this: `beam version` starts with `Rimokon`, and the advice in messages says `rimokon`. If you go back to v0.12.0, a sleep timer set as `rimokon` that isn't due yet won't turn the TV off: set it again.
- **The folders:** settings (with the pairing keys), state and cache are each in a `rimokon` folder, such as `~/.config/rimokon`. Where there's only a `beam` one, that's used as it is. If both are there, the `rimokon` one is used, unless it's empty.
- **Environment variables:** `RIMOKON_TV` and the rest work like `BEAM_TV` and the rest. If both are set, the new one wins, even when it's empty. An older Beam knows only the `BEAM_` names: if you go back to one, use those again, in `config.toml`'s `[environment]` too.
- **Media players (Linux):** they see it as `rimokon` instead of `beam_tv`, so a script that uses `playerctl` now needs `playerctl -p rimokon`.

To rename the folders, run this once:

```sh
rimokon settings move
```

It keeps their files and permissions, never overwrites anything, and leaves the old name as a link, so programs that are already running keep working. If it was interrupted, run it again. If something is casting, end it first with `rimokon cast quit`; an idle cast service is ended for you, and an open remote carries on by itself. A folder that your dotfiles manage (home-manager, stow) isn't moved: the command says what to change there instead. `rimokon doctor` lists the old names you still use.

### Upgrading to v0.11.0

Convert the previous plain user settings file explicitly. The original `config` remains untouched as your backup.

```sh
rimokon settings migrate
```

If your configuration is managed by home-manager or is read-only, generate the converted TOML in a separate private file.

```sh
umask 077
rimokon settings migrate --print > "$HOME/config.toml.review"
```

Review the output, then save it as a new `config.toml` at `~/.config/rimokon/config.toml` (or link a new file from your managed source there). Keep the old `config` as your backup, with its original contents. With home-manager, if ordinary migration has already created a regular TOML file, copy that file into your dotfiles first, then remove the regular `~/.config/rimokon/config.toml` before running `home-manager switch` to install the managed link.

The converter reads only the former user file. It ignores the process environment and the learned file. It keeps old comments in the untouched backup because they may contain secrets, so review and restore any comments you want in the new file. It refuses shell expressions, reserved process-only keys and saved secrets and reports the offending line without revealing the value. Put secrets in their existing private key storage or the process environment. The converter cannot overwrite existing TOML or write through a managed directory link. Ordinary commands use TOML exclusively. If only the former file exists, ordinary settings-dependent commands exit 78 with conversion instructions. `rimokon doctor` exits 78 with the same instructions before running its checks. Help, version, menu installation/removal/printing and the converter still work. Background workers can use this exit status to stop without a restart loop. If a service has stopped with exit 78, start it again after conversion. **The converter and old-file message will be removed in a later release.**

### Settings and precedence

The following table maps the former setting names to TOML keys. In the environment, `RIMOKON_` takes the place of `BEAM_`, as in `RIMOKON_WEB_PORT`; the old names still work there too.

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
| `DLNA_PORT` | `cast.dlna_port` | integer | 8765; a value of 0 requests a kernel-selected port when casting starts. With a configured network TV and ufw running, `rimokon doctor` advises setting a fixed port. `rimokon firewall` refuses a changing port |
| `CAST_PROXY_DNS` | `cast.proxy_dns` | boolean | false; see the proxy and debugging notes below |
| `CAST_DEBUG` | `cast.debug` | boolean | false; logs the TV’s requests, its playback states while a video starts, and its answer to Play (a Cast device’s to the load too) |
| `TV_SCREEN_LAYOUT` | `screen.layout` | string | `extend` (default) or `mirror` |
| `TV_SCREEN_MODE` | `screen.mode` | string | `3840x2160@60`; mode syntax remains the screen tool's |
| `TV_SCREEN_SCALE` | `screen.scale` | number (integer or finite float) | 2; positive scale |
| `TV_SCREEN_POS` | `screen.pos` | string | `auto-right`; retain other position forms |
| `TV_SCREEN_AUDIO` | `screen.audio` | string | `tv` (default) or `local` |
| `BEAM_NO_DISCOVERY` | `discovery.disabled` | boolean | false; see the discovery notes below |
| `BEAM_LOG_DEBUG` | `log.debug` | boolean | false; `rimokon logs --debug-on` or `rimokon logs --debug-off` changes it |
| `BEAM_LOG_MAX` | `log.max_bytes` | integer | 1048576; the most the log can grow to, in bytes |
| `BEAM_WEB_PORT` | `web.port` | integer | 8770; 1–65535; `rimokon web --port` still wins |
| `http_proxy`, `https_proxy`, `ftp_proxy`, `all_proxy`, `no_proxy` and their exact uppercase forms | `environment.<exact key>` | string | Preserve distinct casing and values, including when both cases are supplied |

### Named TV fields

| Old TV word | TOML key under `tv.<name>` | Type | Meaning |
|---|---|---|---|
| first bare word | `kind` | string | Canonical `lg`, `samsung`, `androidtv`, `roku`, `chromecast`, `dlna`, `cec`; accept existing aliases and preserve unknown kinds for existing unsupported-kind diagnostics |
| second bare word | `host` | string | Hostname, IPv4/IPv6 text, or CEC adapter (`auto`, device path). Keep provider-specific address syntax |
| `mac=` | `mac` | string | MAC address as text |
| | `remote` | boolean | `false` treats a TV as local even over a tunnel. Omit for automatic routing.  `true` selects directed control, skips LAN discovery for this TV and disables local media serving |
| | `wake_relay` | string | Optional SSH alias of the owner’s home machine for `on` on a TV with `remote = true`. See [Away from home](using-beam.md#away-from-home). |
| `speaker=`, `sonos=` | `speaker` | string | A named speaker; the newer spelling wins when both are nonempty |
| — | `speaker_power` | boolean | Opt in to wake and input selection on a linked Denon/Marantz IP Control receiver after TV on (default false). TV off leaves receiver power unchanged |
| — | `speaker_input` | string | Receiver input to select on TV on, e.g. `TV`, required when enabling `speaker_power` |
| `cast=` | `cast` | string | Android TV's Cast ID or `"no"` to select DLNA; preserve existing disabling aliases and warning on non-Android kinds |
| `addr=` | `addr` | integer | CEC logical address 0–14 (default 0) |
| `adb=` | `adb` | boolean | Android TV network debugging flag, saved by `rimokon tv adb setup` |
| `adbport=` | `adbport` | integer | Android wireless-debugging port, absent for default behavior |
| `api_port=` | `api_port` | integer | Remote API port, default 6466 for Android TV or 8060 for Roku |
| `pair_port=` | `pair_port` | integer | Pairing port, default 6467 |
| `sdb=` | `sdb` | boolean | Samsung app inventory via Tizen Studio |
| any other `word=value` | `extra.<word>` | string | Losslessly preserve other old fields, using quoted keys as needed. Do not give these fields new behavior |

The table name supplies the device name (lowercase letters, digits and underscores). `kind` and `host` can be absent when the learned file supplies them. A TV with a `host` and no `kind` is taken for an LG TV at that address, and `rimokon doctor` says how to write its kind. An explicit `false` overrides a learned `true`. Use `speaker = ""` or `rimokon link none` to clear a learned speaker link. An explicitly specified `adbport`, `api_port`, `pair_port` or speaker port must be 1–65535.

An Android TV can use Google Cast instead of DLNA when `cast` contains its Cast ID. Set `cast = "no"` to use DLNA. A Chromecast device always uses Google Cast. With HDMI-CEC on Linux, `host = "auto"` selects the first adapter; use an adapter listed by `rimokon adapters` (for example `/dev/cec0`) to select another. The optional logical address `addr` is 0 for a normal TV. LG TVs can be found again by mDNS if their address changes and the MAC matches. Reserve the address in your router for other kinds, or run `rimokon setup` again. When another TV of the same kind gets the saved TV's old address, setup checks its MAC and sets up the new TV under its own name.

### Speakers and library servers

A speaker table can be configured on its own. No TV table or default TV is required to use the speaker with a command such as `rimokon -s arc vol 20` (use its configured name), or with the Mac app.

| Old word | TOML key | Type | Meaning |
|---|---|---|---|
| speaker first word (or legacy bare Sonos address) | `speaker.<name>.kind` | string | `sonos`, `heos`, `musiccast`, `denon-avr`, existing aliases normalized |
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
- `learned` at `~/.local/state/rimokon/learned` keeps its machine-written plain format. Your TOML values win field by field for TVs and replace the whole named speaker or library record. If a learned Sonos and a named speaker have the same name, the user’s TOML entry wins. An explicit speaker link replaces either learned spelling. If the TOML is read-only, learned values are saved in `learned`; commands changing a value owned by that TOML ask you to edit it there. Writable TOML links retain their link-preserving edits.
- Ordinary `rimokon` exports the saved values over its original environment. Standalone compatibility tools use nonempty environment values first. Explicit `-t` and `-s` selections and environment `RIMOKON_TV`, `RIMOKON_SPEAKER` or `RIMOKON_SONOS` still choose the TV or speaker for an invocation. A process with discovery disabled remains disabled even if the saved setting differs. Named devices and libraries appear in lists only when saved in the settings files. `RIMOKON_SPEAKER` (or `RIMOKON_SONOS`) also accepts a speaker address or `kind:<ip>` for a command. A bare address that is not set up is treated as a Sonos.
- Address overrides such as `LGTV_HOST`, `SAMSUNGTV_HOST`, `ANDROIDTV_HOST`, `CECTV_ADAPTER` and `CAST_HOST` are intended for individual commands. Existing permitted extension keys can be kept as strings in `[environment]`, including unknown plain settings and proxy variables with their exact (uppercase or lowercase) names. Saved address overrides apply regardless of the selected TV; the converter warns about them and lists preserved extension keys by name. Test and authorization variables and operating-system variables such as `HOME`, `PATH` and `XDG_*` belong in the process environment.
- Pairing keys and library tokens remain in the private `keys/` directory next to the user config. Keep them out of dotfiles. Restart a running caster with `rimokon cast quit` to apply changed caster settings. After upgrading or moving the checkout, the caster notices its old service and restarts when safe.

### Saved shows

`rimokon shows add family` saves a table for the button. Keep the table after any top-level settings. A button works on any configured TV that can open its app. Its name is also the name used in a scene.

```toml
[show.family]
service = "Netflix"
id = "movie:81411100"
```

Only the service and the public title ID are stored. The optional prefix distinguishes a Netflix movie, series or episode, or a Disney+ movie. The name and ID can reveal what you watch. The pasted link, tracking parameters and login details stay out of the file. [Which links to use and what each TV can open](using-beam.md#a-button-for-a-film-a-series-or-a-clip).

### Activities

Activities read existing files under `scenes/`. Save a TV address, pair the TV,
and for linked audio choose a named speaker. Keep the private activity records
under `$XDG_STATE_HOME/rimokon/activities` (default `~/.local/state/rimokon/activities`)
on this machine. They include target fingerprints, observed levels and app or
input identifiers. Do not share them or change a speaker link to restore an old
activity to a new device. [Starting and stopping](using-beam.md#activities).

### Volume limits

You can set the loudest volume for a TV or speaker at certain times, and the volume an app starts with. Without these tables, nothing is limited. The names are those of the TVs and speakers you already set up:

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

**On Android TV and over HDMI-CEC, turning up stops short of the limit during quiet hours** ([#789](https://github.com/eyadsibai/rimokon/issues/789)). Rimokon can only press the volume keys there, and no TV says how far one press goes. So it goes up one press at a time and reads the volume after each:

- **The first press needs 10 to spare.** With a limit of 50, `rimokon vol up` works up to 40. That 10 is an assumption, not something the TV said. If the press goes further than that, it may pass the limit: Rimokon then doesn't press again, and says how far it went.
- **After that, it keeps two presses clear of the limit,** by the largest step seen so far. `rimokon vol 50` may stop a little lower, and prints the volume it reached.
- **If the TV doesn't say its new volume in time,** Rimokon stops and says so. If it doesn't say its volume at all, turning up is refused. Over HDMI-CEC only an audio system says it.

This has only been tested with simulated TVs so far.

- **Time zone:** a name such as `Europe/London`, or `UTC`. Summer and winter time are followed.
- **Quiet hours:** times are 24-hour `HH:MM`, and levels are whole numbers from 0 to 100. The limit starts at `from` and ends just before `to`, which may be the next morning. The two can't be the same. Where two overlap, the lower limit counts.
- **App startup:** the volume that `rimokon app` sets before it opens the app, on the TV or on the speaker linked to it. The app IDs are in `rimokon apps --all`. If exactly that volume can't be set, also because it's above the limit right now, the app doesn't open, and you see why. If the app then doesn't open, Rimokon puts the old volume back, unless you've changed it meanwhile. It never goes above the limit for that: then the volume stays, and you're told what it was. When the TV doesn't answer, the app may have opened, so its volume stays too. Listing apps and ordinary playback don't change the volume.
- **The TV's own scale:** a level is the number that `rimokon status` shows. On an Android TV whose volume goes to 15, say, a limit of 10 is two thirds of its loudest, and one of 50 limits nothing.

What a limit does:

- **It counts for whatever plays the sound.** When `living` is linked to `soundbar`, `rimokon vol` follows the soundbar's limits and `rimokon tv vol` the TV's. If the same device has two names, the lower limit counts.
- **It refuses, it doesn't adjust.** Asking for more than the limit gives an error that names the highest level allowed. When quiet hours begin or end, Rimokon doesn't change the volume by itself.
- **Quieter works** where the device allows it: a step down, a number within the limit, and mute. Unmuting is refused when Rimokon can't be sure that the level is within the limit.
- **It holds for every way to use Rimokon:** scenes, the remote windows, the phone, the media keys and AI agents. It can't hold for the TV's own remote, the TV's apps or other programs.
- **Commands take turns:** while limits are set, changes to the same device's volume wait for each other, up to two seconds. After that you're asked to try again. Turning down a step and muting don't wait for long where the device has its own command for it. Other TVs and speakers don't wait, except that two HDMI-CEC adapters on one computer take turns.

Some devices need more care:

| Device | What's different |
| --- | --- |
| Samsung | Holding volume up or mute is refused whenever the TV has quiet hours, at any time of day: the TV repeats the key itself. |
| Roku | A Roku never says its volume. During quiet hours, turning up, muting and unmuting are refused (the mute key also turns the sound back on); turning down works. Holding volume up or mute is refused whenever the TV has quiet hours. Tested with a simulator only. |
| HDMI-CEC | `rimokon mute` works. The raw key that switches mute on and off, and "restore volume", are refused during quiet hours, because the audio system's report doesn't say how loud the TV is. Without an audio system, unmuting is refused too. |
| Android TV | During quiet hours, an app with a startup volume opens only if the TV is at that volume or louder: Rimokon doesn't turn it up for that. The mute key only switches between on and off, so Rimokon asks the TV for its state first. |
| HEOS | Set `pid` for each speaker with quiet hours. Until Rimokon knows it, the limit may count for another HEOS player too. |
| MusicCast | Each zone can have its own limit. |
| Sonos | With quiet hours for any Sonos, commands that go to `soco-cli` are refused unless they only read, such as `list_queue`. Rimokon's own Sonos commands work, within the limits. |

If a table names a TV or speaker you don't have, `rimokon doctor` says so: that limit does nothing. It also names an app in `app_startup` by an ID that isn't this TV's (`netflix` on an Android TV, say), or one that looks misspelt. An open remote keeps the last good rules while there's a mistake in `config.toml`, or while it's missing or empty, as it may be for a moment when an editor saves it. A single command keeps the rules it began with.

### Discovery, debugging and proxies

Rimokon searches the network only when you run `rimokon discover` or `rimokon setup`. A search takes at most twelve seconds, and works like this:

- **Asking everyone:** it sends the usual searches (SSDP and mDNS), as other apps do.
- **Asking one by one:** it also asks the addresses near this computer directly, so a firewall that drops the answers to a search doesn't hide a TV or speaker. This covers a private IPv4 network up to a /22, or the /24 around this computer when the network is larger, and up to 1,024 addresses in all. If there are more, each search starts at another place. It tries seven ports on each: 3001 (LG), 8001 (Samsung), 6466 (Android TV), 8009 (Google Cast), 1400 (Sonos), 1255 (HEOS) and 80 (MusicCast).
- **Not asked:** networks of containers, virtual machines and VPNs, tailnets included. For a TV that a search can't reach, give its address: `rimokon setup <its address>`.
- **A Cast display found only by its address** is listed with casting. Its own ID isn't trusted, so setup asks you before it takes the place of a TV you saved.
- **A speaker** is listed only when it says itself what it is: an open port isn't enough. Sonos or HEOS speakers that play as a group are listed once, with the other rooms named; `rimokon setup` names those you haven't saved too, and `rimokon setup <its address>` adds one. A speaker you saved by a host name is recognised: the name is looked up, for two seconds at most, and not with discovery off.
- **One search at a time:** a second one says that another is running and ends with exit code 1, without a list.

- Set `disabled = true` under `[discovery]` or run a command with `RIMOKON_NO_DISCOVERY=1` to disable discovery. This stops mDNS, searches by `rimokon discover` and undirected `rimokon setup`, and Wake-on-LAN broadcast beyond this computer. TVs and speakers explicitly addressed in settings or the process environment still work, as does directed setup against a loopback simulator. This setting is not a network sandbox and does not restrict explicitly addressed devices or external tools such as soco-cli. Tests set it by default and use [sealed networks](../CONTRIBUTING.md#tests) for discovery tests.
- `LGTV_DEBUG=1 rimokon tv status` prints LG connection, pairing and command timings to stderr for one invocation. Use `RIMOKON_DEBUG=1 rimokon <command>` for one invocation's detailed log. For persistent DEBUG logging, run `rimokon logs --debug-on` or set `debug = true` under `[log]`. Use `rimokon logs --debug-off` to turn it off.
- Proxy variables are `http_proxy`, `https_proxy`, `ftp_proxy`, `all_proxy`, `no_proxy` or their uppercase forms. Keep credentials in the private process environment. When only the proxy can resolve a name (for instance split DNS), use `proxy_dns = true` under `[cast]` or the environment override `CAST_PROXY_DNS=1`. Rimokon gives those names to the proxy and cannot check where they resolve. Other names still use the addresses Rimokon checked. See [troubleshooting](troubleshooting.md) for the restrictions.
- To log the TV's requests, the playback states it reports while a video starts, and its answer to Play (a Cast device's to the load too) with how long it took, to `~/.local/state/cast/daemon.log`, set `debug = true` under `[cast]` (or `CAST_DEBUG=1` in the environment). Stop the caster with `rimokon cast quit` first so the next command starts it with the changed settings.

## Security notes

- Pairing keys, tokens and the Android TV certificate are stored in `~/.config/rimokon/keys/`, readable only by you (`0600`, folder `0700`). Anyone with them can control your TV.
- TVs use self-signed certificates on the LAN, so TLS certificate checks are off for TV connections.
- A TV over HDMI-CEC needs no network and no pairing: anything on the HDMI cable can send it commands, so Rimokon keeps nothing for it in `keys/`.
- While casting, Rimokon shares only the video that's playing, on the casting port (8765 by default) at an unguessable URL, and answers only the TV it's casting to (and this machine).
- To a Google Cast device, Rimokon connects on the device's own port (8009), with a Cast client of its own in `rimokon`. `rimokon setup` finds Cast devices with an mDNS question (`_googlecast._tcp`) to each address on your network, and trusts only the address an answer comes from. Subtitles for a Cast device are served as WebVTT that any web page may read (its player needs that), at the same unguessable URL, to the TV only.
- `rimokon web` answers only requests that carry its key (from the link it prints, then a cookie on the phone), runs only a fixed list of Rimokon commands, and can't open or list files on this machine. It's plain HTTP, so anyone who can watch your Wi-Fi traffic could see the key; use it on a network you trust, and `rimokon web --new-token` if the link leaks: it signs every phone out at once, even from a `rimokon web` that's already running. A connection that sends nothing, or a partial request, is dropped after 10 seconds.
- [A guest's link](using-beam.md#a-link-for-a-guest) has a random key of its own, which opens nothing but the guest's page. Its TV, its end and its volume limit are kept in `rimokon web`'s memory, with only a digest of the key, and are checked for every press. Links are made, listed and ended only from the computer that runs `rimokon web`, by a command that proves it knows your key without sending it.
- The [Send to TV browser extension](../extension/README.md) talks to `rimokon web`'s `/cast` and `/tvs` with the key in an `X-Rimokon-Token` header (or `X-Beam-Token`, as before), never in an address, and the link to send in a JSON body (a link in the query string is refused). `rimokon web` lets only browser extensions read those answers from another origin (CORS for `chrome-extension://` and `moz-extension://`, never with cookies), and refuses `/cast` and `/tvs` from any other website even with the key. The bookmarklet's `/send` page carries no key: it uses the cookie of a browser that opened the link, and sends nothing until you click. The extension has no host permissions: it reads only the tab you click it on, when you click.
- For a Denon or Marantz receiver with IP Control, `kind = "denon-avr"` uses TCP port 23 and native dB levels. See [volume, power and input](using-beam.md#denon-and-marantz-av-receivers). Percentage caps block raises, absolute levels and unmute. Lowering the volume and muting still work.
- Volume on a Denon or Marantz speaker with `kind = "heos"` goes over the HEOS CLI (TCP port 1255), and on a Yamaha over its Extended Control HTTP API (port 80), both on your network only, with short timeouts, size limits on the replies, and no redirects followed.
- A link can carry an access token, and any program on your computer can read another's command line (`ps`, `/proc`). So the Linux remote and caster, the Mac app, `rimokon web`, `rimokon mcp` and `rimokon mpris` never put a pasted link, a file path or a YouTube search in one (nor `rimokon web` and `rimokon mcp` the text to type): they hand it over on stdin (`rimokon cast --stdin`, `cast play|add --stdin`, `rimokon tv youtube|ytsearch|open --stdin`, `rimokon youtube search --on-tv --stdin`), at most 16 KB a line and 1 MB for a list (a file whose name has a line break in it can only be cast from a terminal). Rimokon passes a link on to yt-dlp the same way (`--batch-file -`), and ffmpeg reads the video through the cast service at a loopback address with a random key, which fetches it with the link's headers (checking the server's certificate, and following redirects only to web addresses); an HLS playlist comes back rewritten so its segments go that way too. Errors say "the link" instead of quoting it, and the cast queue and remembered positions, which hold the links, are readable only by you. What still shows in a command line: that random loopback address (another program on the computer, yours or another user's, could watch the video through it while it plays, but never learn the link), and a local file's path, which ffprobe and ffmpeg are given as it is. A scene's lines are in no command line either: the Rimokon that runs one gets it in its environment, which only your own programs can read, and `cast` gets its links on stdin. Text typed over adb goes on adb's stdin. Typing in the terminal (`rimokon cast URL`) still works, and puts the link in that command's line, as any command does.
- `rimokon library discover dlna` sends an explicit SSDP request for local media servers. Rimokon stores the selected server's description URL and verified UDN in `[library.<name>]` with `kind = "dlna"`, `url` and `server`. No sign-in token is used. A TV may fetch a plain MP4 from that server. See [DLNA media libraries](using-beam.md#from-a-dlna-media-server).
- Jellyfin and Plex (`rimokon library`): Rimokon keeps the server's token in `~/.config/rimokon/keys/library/<name>.token` (`0600`). New Jellyfin password sessions also store their anonymous device identity in that file. Your password goes to the server once and is never saved. Requests to the server carry the token in a header. To play a video directly, the TV gets the server's address with the token in it (`ApiKey=` for Jellyfin, `X-Plex-Token=` for Plex): that address goes only to the TV, in the cast request, and is never printed, logged or saved in the queue; `--json` output gives the address without it. When a video is converted, `ffmpeg` reads it from the caster on `127.0.0.1` at an unguessable address, and the caster fetches it from the server with the token in a header, so no command line or environment on this machine holds the token. That relay address is in `ffmpeg`'s arguments, so another program on this machine could watch the video through it while it plays, but never learn the token; the address stops working a few videos later. When Rimokon itself asks the server (to browse, or for the relay), the token goes only to the same server (same host and port, and `https` never down to `http`): a redirect to another host goes without it, and so does any address an HLS playlist names on another server (a segment, a key, another playlist), which also loses a token in its query. A link's cookies and `Authorization` header are kept to the link's server the same way. When the TV plays a video directly, the token is in the address the TV fetches, and the TV follows any redirect from there on its own, beyond Rimokon's reach. Anyone with the token (or that address) can play from your server: on a TV you don't trust, revoke it (Jellyfin: *Dashboard > Devices* or *API Keys*; Plex: *Authorized Devices*).
- `rimokon devmode` talks to LG's developer servers to check and renew the session. Once its token is saved, `rimokon doctor` and `rimokon screen setup` check it there too. Besides installing, nothing else leaves your LAN except the YouTube and web-video requests you ask for, and requests to a Jellyfin or Plex server you set up. While a remote is open (the window, the Mac app's, or the phone's once you press its keys) and an LG TV is showing YouTube, Rimokon links to YouTube the way a phone's cast button does, to show what's playing and where.
