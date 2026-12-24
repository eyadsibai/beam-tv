---
name: rimokon
description: Control the user's TVs (LG webOS, Samsung Tizen, Android TV / Google TV, Chromecast, DLNA, or one plugged into the computer over HDMI-CEC) and speakers (Sonos, Denon/Marantz HEOS, Yamaha MusicCast) with Rimokon's `rimokon` command (formerly `beam`), on Linux or macOS. Use when the user asks to turn a TV on or off, change its volume, input or app, play YouTube or a video file or link on the TV, run a scene, check what the TV is doing, or use the TV as a wireless screen.
---

# Rimokon: drive the user's TVs

Rimokon is a single Go command-line program on the user's machine, with drivers for its supported TVs and speakers. Run everything through the `rimokon` executable, so it works whichever TV is picked. Settings are plain values; if Rimokon reports a line that needs shell evaluation, tell the user which line to change and the suggested value.

If `rimokon` isn't on `PATH`, try `beam`: that was its name before version 0.13. Use it in place of `rimokon`, and suggest an update. If neither is there, Rimokon isn't installed: say so and point to https://github.com/eyadsibai/rimokon#install. Don't install it yourself.

On Ubuntu, Debian and Fedora there are `.deb` and `.rpm` packages on the release page. Someone who changes from a source install to a package follows the steps in [the install guide](../../docs/install.md#ubuntu-debian-fedora), so that settings and pairings stay.

Apps that can't load this skill (Claude Desktop, Cursor, VS Code) can use `rimokon mcp`, an MCP server with the same commands as tools: https://github.com/eyadsibai/rimokon/blob/main/docs/using-beam.md#any-mcp-app-rimokon-mcp. It's for the user to add to their app; don't run it yourself, since it waits on stdin for a client.

## First, look

| Command | What it gives |
|---|---|
| `rimokon tvs --json` | The TVs set up: `[{"name", "kind", "host", "mac", "speaker" or "sonos", "current"}]` |
| `rimokon speakers --json` | The speakers: `[{"name", "kind", "host"}]`; kind is sonos, heos or musiccast |
| `rimokon scenes` | The user's scenes, one name per line |
| `rimokon status` | Power, the app on screen, volume (and the linked speaker's) |
| Every room at a glance | `rimokon status --all` (or `--all --json`). Omit TV and speaker selectors. Three seconds per device. `-` means unreported, `no answer` means unreachable or busy. LG power and app need a key accepted within the last 7 days |
| `rimokon explain --json bedroom vol 20` | The route and capabilities a command would use, offline and without acting |
| `rimokon cast --plan --json movie.mp4 --to living,bedroom` | How each TV would play a file, without contacting any device |

Put `--plan` immediately after `cast`, including when using a TV selector. A misplaced flag is refused before dispatch. Queue controls reject it. If a TV and a scene have the same name, put `-t TV` before `explain` or `cast --plan`.

After waking an LG TV, allow time for casting and audio readiness. Rimokon retries explicit audio error 19 for up to 15 seconds within the first minute after a wake request.

For a missing tool, use the install hint that Rimokon or `rimokon doctor` gives for this computer. If Rimokon lists several commands, first identify the system and then use its command.

Use `rimokon version` to identify the installed build when reporting a bug. When a command fails, run `rimokon doctor --json` before trying anything else. It's read-only (it never wakes or shows anything on a TV) and returns `{"ok", "checks": [{"group", "status", "title", "detail", "fix"}]}`, where `status` is `ok`, `warn`, `fail` or `skip`. For each TV, explain the connection evidence and whether its address or pairing still needs verification. A missing reply alone does not tell you if it is asleep, its address changed, or the network is blocking it. A saved local key does not prove that the TV still accepts it. Check the intended TV's address before recommending pairing. Tell the user what failed and its `fix`; ask before running a fix that changes something (`rimokon firewall`, `rimokon setup`). A `warn` that says it couldn't check something (LG's server didn't answer, or ufw's rules don't settle it) isn't a failure: say so, and run `rimokon doctor` again later rather than acting on it.

- Commands go to the TV marked `"current": true`. In `rimokon status --json`, each of `tvs` also has `"default"`: the saved default (`rimokon use`), which `-t` and `RIMOKON_TV` don't change. To aim one command at another TV, put its name first (`rimokon NAME off`) or `-t NAME` before the command (`rimokon -t bedroom off`); a unique prefix of the name works. A command word always wins over a TV named like it; reach such a TV with `-t`. `-s NAME` picks a speaker the same way. A TV's linked speaker is its `speaker` (or, written the older way, `sonos`) field.
- If the user names a TV or speaker that isn't in the list, ask; don't guess.
- With an LG Remote connected on macOS, changes from the TV's own remote update the Remote and the menu panel showing that same TV. Linked or independently selected speakers keep their own audio controls.
- A speaker-only setup is complete: use `rimokon -s NAME vol N`, `rimokon -s NAME mute` and `rimokon -s NAME unmute` without a TV. `rimokon status --json` reports the selected speaker, all configured speakers and `speaker.can_play_pause` for native transport support. When neither a TV nor LGTV_HOST is set, unqualified volume and mute control the first configured speaker. The Omarchy panel disables TV controls when `tvs` is empty and `tv.reachable` is false. Use `-s =NAME` and `-t =NAME` when retaining an exact configured selection between commands, and `rimokon use =NAME` to make that exact TV the default.
- Address overrides beat `-t`: if `CAST_HOST`, `LGTV_HOST`, `SAMSUNGTV_HOST`, `ANDROIDTV_HOST` or `CECTV_ADAPTER` is set (in the environment or under `[environment]` in `~/.config/rimokon/config.toml`), commands for that kind of TV, and casting for `CAST_HOST`, go to that address, whichever TV is current and whatever `-t` says. Check for them once before you act, and if one points away from the TV the user means, tell them rather than reach the wrong TV.
- If Rimokon reports that it no longer reads the former config (exit 78), tell the user to run `rimokon settings migrate` or `rimokon settings migrate --print` for managed settings. Do not edit their configuration without their direction. The converter will be removed in a later release.
- If the user wants to control a TV and none is set up, the user has to run `rimokon setup` themselves: pairing needs someone at the TV to accept a prompt or read a code.
- A saved LG can move to a new address automatically when its MAC matches. If Rimokon says another device answers at the TV's address, ask the user to check the LG's network settings and run `rimokon setup`. Don't bypass a mismatch with an address override.
- If a Samsung TV has forgotten this computer, ask the user to turn it on, verify its address and run `rimokon -t NAME pair`. They can accept the new prompt. Use `rimokon setup` if its address changed.

## Common requests

| The user says | Run |
|---|---|
| Turn the TV on / off | `rimokon on` / `rimokon off` (or `rimokon tv on` / `rimokon tv off`) |
| Turn it off later (a sleep timer) | `rimokon tv off --in 45m` (`90s`, `45m`, `1h30m`, or a number of minutes); a new one replaces the old. Stop it with `rimokon tv off --cancel`; a plain `rimokon tv off` also cancels it. `rimokon status --json` shows it as `sleep_at` and `sleep_in` (seconds) on the TV |
| Recurring actions (Linux) | `rimokon schedule add weekdays 23:00 --zone Europe/London -t '=living' off`; exact saved TV or speaker (`-s '=NAME'`), or reviewed scene. `rimokon schedule list --json`, `rimokon schedule disable ID`, `rimokon schedule remove ID`. Missed occurrences past 60 seconds are skipped. A queued miss or a temporarily missing file is reported as `missed` or `unavailable`. Restoring the file permits the next occurrence. A TV may move to a new address if its known MAC agrees; if the receiver or scene changed, review the schedule before adding it again. Failed occurrences and schedules needing review are recorded by ID in `rimokon logs`. Keep enabled schedules in their original settings and state folders. Adding a schedule refreshes the worker executable and PATH. Disable or remove all schedules before rebinding a store. Scheduled off only revokes a matching timer captured before delivery. If cleanup fails after off, check the partial result in the schedule list and logs, then the timer. The off action is not replayed. |
| Wait until it's ready, then do more | `rimokon wait-tv` (up to 40 s), then the next command |
| Volume to 20 / up / down | `rimokon vol 20` / `rimokon vol up` / `rimokon vol down` (the TV's speaker, or its linked speaker: Sonos, HEOS or MusicCast) |
| Sonos group playback and track | `rimokon -s NAME sonos state`, `rimokon -s NAME sonos play`, `pause`, `stop` or `track` (through the group's coordinator). Volume, relative volume, mute and local playback are also native; other Sonos commands need optional soco-cli. |
| Mute / unmute | `rimokon mute` / `rimokon unmute` |
| Switch to HDMI 2 | `rimokon input 2`. On LG `rimokon input` alone lists the inputs; on Samsung and Android TV it opens the TV's input menu, and over HDMI-CEC `rimokon input` switches the TV to this computer, so don't use it to look |
| Open Netflix (any app) | `rimokon app netflix` (see the names with `rimokon apps --all`). On Samsung it first wakes a TV that's off, when its MAC address is saved: it prints "the TV is off: turning it on" and waits up to a minute for it, or gives up after about 20 seconds if nothing answers at that address at all |
| Close it | `rimokon close netflix`. On LG, if it was on screen and Rimokon opened it over another app or input in the last 12 hours, the TV goes back to that one, best effort (if the TV didn't say what was on, or won't reopen it, it stays at Home); otherwise it shows its Home screen (`--home` skips going back). One closed in the background leaves the screen as it is |
| Which of my apps can this TV open? | `rimokon apps` (`--json`: `{"tv", "kind", "checked", "apps": [{"name", "label", "id", "available", "reason"}]}`); open one with `rimokon app <id>` |
| The apps on the TV | `rimokon apps --all` (`--json`: `[{"id", "title"}]`). LG: the apps in the launcher, which can leave out Home and the HDMI inputs: open those by their exact ID, `rimokon app com.webos.app.home`. Samsung: the TV's own list, or "can't list its apps" when it won't give one; with `sdb = true` in the TV's settings table, Developer Mode's inventory through Tizen Studio's `sdb` (connected to the TV beforehand). Android TV: with network debugging, the apps with a TV launcher entry (before Android 9, the non-system ones); without it, only the apps Rimokon knows by name (the list isn't complete), and `--json` fails |
| Change the app buttons on the remotes | The user's favourites are `apps = ["Netflix", "YouTube", "Shahid", "Plex"]` at the root of `~/.config/rimokon/config.toml` before the first table; show them the key to change rather than editing the file |
| Pause / play / stop | `rimokon pause` / `rimokon play` / `rimokon stop` |
| Press remote buttons | `rimokon key HOME`, `rimokon key DOWN DOWN ENTER` (`BACK`, `UP`, `LEFT`, `RIGHT`, ...). On Samsung, `rimokon key --hold 1s RIGHT` holds one down so the TV repeats it (`ms` or `s`, up to `30s`); Ctrl-C releases it early |
| Type into a search box on the TV | `rimokon type --enter "the query"` (LG and Android TV; `--stdin` takes the text on stdin, off the command line) |
| Type in Plex's, Prime Video's or Shahid's search on LG (their own letter grid, which `rimokon type` can't reach) | `rimokon gridtype "the query"` with the app's search open (`--replace` clears the box first) |
| Open a web page on the TV | `rimokon open <url>` (the TV's browser; `--stdin` takes the link on stdin) |
| Play a YouTube video | `rimokon youtube <url-or-id>`. If the LG asks “Who's watching?”, ask the user to choose an account on the TV. Never send keys to guess a profile. A video may already be playing behind the picker. |
| Find a YouTube video | `rimokon youtube search "query"`: one JSON line per result (optional `yt-dlp`); pick one, then `rimokon youtube <id>`. On LG, use `rimokon youtube search --on-tv "query"` to search directly in the TV app |
| Something failed earlier (in the bar, a remote, `rimokon web`) | `rimokon logs` (`-n 200`, `--level ERROR`, `--component cast`); `RIMOKON_DEBUG=1 rimokon <command>` for detail. Links and searches are never in it. For a bug report: `rimokon logs --bundle` (home, user name, addresses and names taken out; `--keep-ips` keeps IPv4 addresses) |
| Show YouTube's results on the TV itself, for the user to pick with the remote | `rimokon youtube search --on-tv "query"` (LG only; other kinds exit 2 saying so). The search can wake the TV from Quick Start+ standby when its MAC address is saved. The TV's YouTube app opens its results page. Use `rimokon tv key DOWN`, `RIGHT`, and `ENTER` to move and pick |
| Play a file, folder or link | `rimokon cast FILE-DIR-OR-URL...` (web links use optional yt-dlp with scoped media cookies and a non-DASH alternative where available) |
| A link with a token in it (`?token=`, `?sig=`, a signed address) | Pipe it instead, so it stays out of the process list: `printf '%s\n' "$URL" \| rimokon cast --stdin`; `rimokon youtube --stdin` and `rimokon youtube search [--on-tv] --stdin` read one line the same way |
| A YouTube link to play | `rimokon youtube` (a watch, youtu.be, shorts, live or embed link, or a bare id; its `t=` start time is kept on LG and Android TV). A playlist or channel link, YouTube's home page or a link cut short has no video: it says which; ask for one video's link. `rimokon youtube search` refuses a link (it's for words) |
| Play a movie or show from Jellyfin or Plex | `rimokon library search "title" --json`, pick an item, then `rimokon cast --library ID` (`--folder` too: the rest of that season). `rimokon library recent --json` lists what's new; `rimokon library list --json` the servers set up |
| Play one video on several TVs at once (any make) | `rimokon cast FILE-OR-URL --to living,bedroom`, or `--all` for every configured TV that can cast (`--stdin` works too). Then `rimokon cast pause`, `resume`, `seek`, `stop` act on all of them, and `rimokon cast resync` seeks them to the leader (the first TV named that's playing). `rimokon cast status --json` has `group` (each TV's `name`, `state`, `message`) and `leader`. One video, no queue; not a library item |
| Adjust captions on the next load of this item | `rimokon cast sub-offset +0.5` delays half a second, `rimokon cast sub-offset -0.5` advances, `rimokon cast sub-offset reset` resets. Do not restart playback automatically. |
| List recent plays | `rimokon cast recent --json`. Recording is off by default. Enable it only on request with `rimokon cast recent enable`. `rimokon cast recent disable` stops recording. Add `--purge` only when asked to erase the list. |
| Pause / seek / next in what's cast | `rimokon cast pause`, `rimokon cast resume`, `rimokon seek 1:02:30` or `rimokon seek 0:30`, `rimokon cast seek +30`, `rimokon cast next`. With `"waiting": true` in `rimokon cast status --json` the queue is paused before a video that hasn't started: a jump is refused until `rimokon cast resume` |
| What's playing | `rimokon status`, and `rimokon cast status --json` for a cast; on an Android TV with network debugging, `rimokon tv playing --json` (title, state, position) |
| Jump to 42:00 in what the TV app plays | `rimokon tv seek 42:00` (Android TV with network debugging; best effort, by fast-forward steps: if it says it fell short, tell the user where it got to) |
| Screenshot of the TV | `rimokon shot FILE.png` (LG, or Android TV with network debugging) |
| Movie night (a scene) | `rimokon <scene>` (names from `rimokon scenes`; read it first, see below) |
| Use the TV as a second screen | `rimokon screen on` (Linux with Hyprland, an LG or Android TV; see below) |

Use `rimokon --help` for the short, grouped guide, `rimokon help all` for every command, `rimokon help <command>` or `rimokon <command> --help` for its full options, and `rimokon help config` for TOML settings. For the selected TV’s own commands use `rimokon tv --help`; for the screen compatibility command use `tv-screen --help`. Read the relevant help before using an unfamiliar option. With `--help` after it, a command only shows its help. For text that looks like it, put `--` before the text, or use `--stdin`.

If live typing in the Omarchy remote is paused after a disconnect, have the user check and clear the TV field, copy the draft if needed, then click **Start fresh** after reconnecting. Delivery of the previous edits is uncertain.

## What each kind of TV can do

- **LG** (`kind: lg`): everything above, plus `rimokon notify "text"` (a toast on the TV), `screen off|on` (blank the panel, keep the sound; `rimokon status --json` then says `"on": true, "screen_off": true`, and `rimokon tv on` turns the screen back on), `shot FILE` (screenshot to a PNG), `open URL` (the TV browser), `youtube search --on-tv` (YouTube's results on the TV's screen).
  For notifications from an agent, use `printf '%s\n' "Your attention is needed" | rimokon -t living notify --stdin`, replacing living with the exact configured LG TV name. Use one non-blank line of up to 160 Unicode characters, without control characters or bidi embeddings, overrides or isolates, containing no secrets or file contents. Rimokon uses the exact saved address of a paired TV, without waking, pairing, discovering or retrying. Exit 3 means the TV is off, has its picture off or can't be reached, so nobody saw the message: say so, and don't turn the TV on for it unless the user asks. A TV whose power state is unknown may still receive the message. Treat exit 1 as any other failure and exit 2 as an unsupported TV or invalid target. Do not retry on another TV.
  On LG, `rimokon alert` opens a small window with a single OK button, low on the screen. Only display text the user requested, or ask first. For agent use, send one non-blank line of up to 160 characters via stdin: `printf '%s\n' "Dinner is ready" | rimokon -t living alert --stdin --for 30s`. Replace living with the exact configured name. No pairing, waking, discovery or retry. Exit 3 is the same as for `notify`. The default is to keep the alert open until dismissed; a duration waits and closes only its own ID. Do not use remote keys to dismiss it. If the command says the alert may still be open, ask the viewer to dismiss it. Use no secrets. The MCP alert tool takes exact `tv`, `message`, optional `seconds` (1–30).
- **Samsung** (`samsung`): no `alert`, `notify`, `close`, `type`, `gridtype`, `shot`, `peek` or `pipe` (they say `rimokon: the <tv> (samsung) can't ...`, exit 2), no `rimokon tv screen` (the same line), and no `youtube search --on-tv` (which says so in its own words).
- **Android TV / Google TV** (`androidtv`): no `alert`, `notify` or `screen`; also `next` and `prev`; `app` also takes a package name or a link. With the TV's network debugging set up (`"adb": "1"` in `rimokon tvs --json`, corresponding to `adb = true` in its TOML table) it also has `shot FILE`, `apps` listing the apps on the TV's home screen (`app` then opens any of them by name), `playing --json`, `seek`, `close APP` and `type --adb`. Without it, plain `rimokon tv apps` still works and lists the apps Rimokon knows by name (Netflix, YouTube, ...), but `apps --json`, `shot`, `playing`, `seek`, `close` and `type --adb` say they need network debugging: tell the user it's optional and set up with `rimokon tv adb setup` (they run that: it needs someone at the TV).
- **Chromecast / Nest display** (`chromecast`): casting, volume, mute, `youtube`, and `play`, `pause`, `stop` for whatever plays on it; no power, apps, keys or typing. `rimokon tv on` only checks that it answers (casting turns its TV on).
- **DLNA** (`dlna`): casting and volume only.
- `rimokon cast` goes over Google Cast to a `chromecast` TV and to an Android TV whose `rimokon tvs --json` entry has `cast` (an id); otherwise over DLNA. It's the same queue, status and seeking either way. A Cast device that can't play 4K gets it converted to 1080p, or 720p for a Nest Hub and 30 frames a second for a Hub Max (a model Rimokon doesn't know is tried in 4K first, then retried in 1080p). If the device's YouTube app moves on to another video by itself, `rimokon cast status` doesn't notice.
- **HDMI-CEC** (`cec`, Linux only): the TV this computer is plugged into, through the HDMI cable, with no network. `on`, `off`, `status`, `vol up` / `vol down`, `mute` / `unmute`, `key`, `play` / `pause` / `stop` / `ff` / `rew` / `next` / `prev`, and `input`, which takes no number and switches the TV to this computer. When the TV has a linked Sonos, `rimokon vol 20` sets the Sonos as usual. Without one, `rimokon vol 20` needs an audio system (a soundbar or receiver on the HDMI chain) that reports its level; otherwise use `vol up` and `vol down`. No `app`, `youtube` or `type` (rimokon says the TV can't, exit 2: don't retry those), and no `cast` or `screen`. TVs take the keys they choose: if one doesn't react, say so rather than retry. `rimokon tv find` lists the CEC adapters. `rimokon adapters` lists the adapters on this computer.

If a command fails with "isn't available on ..." or "unknown command", tell the user that their TV can't do it. Don't try another tool.

For a local message picture, use `rimokon message --save picture.png --stdin` and pass the text on stdin. FFmpeg with libass renders the PNG without reading the TV settings or connecting to a device. Choose `--size small|medium|large`, `--font rounded` or a custom font, and contrasting hex colours if requested.

Only show a full-screen message when the user requests it. Send the approved text on stdin to `rimokon -t living message --stdin`, substituting the exact TV name. The TV must already be on and support DLNA or Google Cast. Playback needs libx264. The default is 15 seconds, with `--for` from `5s` to `10m`. Use `rimokon -t living message --clear` to end it early. Ask before interrupting a film with `--over`. It pauses and resumes a single Rimokon film on that TV and refuses a broadcast. Other apps may need Play again. Exit 3 means the TV was off or unreachable before sending. Leave it off. Exit 1 may mean the message appeared, so don't retry automatically. Do not schedule messages.

For a visual screen check, tell the user to run `rimokon test-screen` in a terminal, after finishing any cast and running `rimokon cast quit`. They step through generated patterns by typing next or prev and stop when done. It cannot diagnose or repair panel defects. On LG, `rimokon test-screen --panel-care` opens settings for the user to choose the TV's own panel care.

## Ask before you run these

These change more than the TV in front of the user, need a person, or can't be undone:

- `rimokon forget NAME`: removes a TV, its pairing key and its sleep timer.
- `rimokon discover`: searches the network for TVs and speakers, once, for at most twelve seconds. If another search is running it ends with exit code 1 and no list: try again when that one is done. Don't run it when `RIMOKON_NO_DISCOVERY` is set or `disabled = true` is under `[discovery]`.
- `rimokon firewall` and `rimokon firewall remove`: change the firewall, with sudo. The wireless screen's ports are only offered in a terminal, so the user runs it for those.
- `rimokon setup`, `rimokon pair`, `rimokon tv adb setup|pair|connect|off`, `rimokon screen setup|pair`: pairing and the TV's developer settings, so the user runs them. `rimokon screen setup` is the wireless screen's one-time setup: it checks Sunshine, Moonlight on the TV, LG's Developer Mode and the pairing, says what to do next, and pairs (`rimokon screen pair`: the user types the PIN the TV shows, and Sunshine's login). If `rimokon screen on` says Moonlight isn't installed or paired, tell the user to run `rimokon screen setup`.
- `rimokon library add` asks for a password or token, so the user runs it; `rimokon library remove NAME` forgets a server and its token.
- `rimokon use NAME`, `rimokon link NAME`: change the saved default TV or speaker. For a one-off, use `-t` / `-s` instead.
- `rimokon screen on|off|extend|mirror`: adds or removes a monitor and moves audio on the user's desktop.
- `rimokon close APP` (or `rimokon tv close APP`): stops an app on an Android TV, losing its place.
- `rimokon menu install|remove`, `rimokon devmode set`, `rimokon devmode install moonlight`: change the desktop or the TV's developer settings and apps. The Moonlight installer needs the TV’s existing authorized Developer Mode SSH key and verifies the downloaded IPK. `rimokon setup --yes` accepts the renewal timer offer.
- `rimokon tv off` when the user didn't ask for it, e.g. while tidying up after a scene.
- A scene you haven't read. A scene is a file of `rimokon` commands (`~/.config/rimokon/scenes/NAME`): read it before running it, and any scene it runs in turn (a line that's just a scene's name), and if any of them holds a command on this list, ask first.

## Volume limits

The user can set quiet hours (the loudest volume for a TV or speaker between two times) and the volume an app starts with: [volume limits](../../docs/configuration.md#volume-limits). When a command is refused because of one, tell the user the highest level allowed. Don't look for a way around it, with `soco-cli` or `curl` say, and don't change the limits unless the user asks. If it says that another command is busy with the device, try once more after a few seconds. On a Samsung with quiet hours, don't hold volume up or mute.

## Don't run these

They open a window or a terminal UI, or never return, so they're for the user, not you: `rimokon remote` (or `rimokon tv remote`), `rimokon remote --window`, `rimokon cast --window`, `rimokon pipe` (or `rimokon tv pipe`), `rimokon gui`, `rimokon mpris`, `rimokon peek`, `cast watch`, `rimokon devmode gui`, and `rimokon web`, which serves a remote to the whole network until stopped. If the user wants a remote on their phone, tell them to run `rimokon web` and open the link it prints. If the link leaked, tell them to run `rimokon web --new-token`: it signs every phone out, even from a `rimokon web` that's already running, and prints the new link. To send pages from their browser to the TV, point them to the Send to TV extension (`extension/` in the repo; it pairs with the link `rimokon web` prints).

`rimokon peek` needs an mpv with `--input-ipc-client` support.

## Good to know

- For questions about the planned panel, Remote or Cast, see the [v0.12 design reference](https://github.com/eyadsibai/rimokon/blob/main/docs/design/remote-controls.md). The examples use simulated devices. Check the installed version before describing available controls.
- `rimokon tv on` needs Wake-on-LAN for LG and Samsung (CEC switched on in the TV's settings, for an HDMI-CEC TV). If the TV doesn't wake, it may be fully off or on another network; `rimokon wait-tv` tells you when it answers.
- DLNA casting remembers a verified player description in private state and checks its identity again on each connection. A known player can answer directly if the firewall drops search replies. First discovery still needs a reply. A different device ID must be confirmed through a fresh search at the configured address.
- Casting serves the file from this machine on `cast.dlna_port` (8765 by default). For a configured network TV, if ufw is running and this is 0, `rimokon doctor` asks for a fixed port. Once the port is fixed, use `rimokon firewall` if the TV cannot reach it (ask first).
- After Rimokon is upgraded or moved, `cast` restarts its background service by itself (at the next cast, if one is playing; until then it warns "the background service is out of date"). Don't kill it by hand; `rimokon cast quit` stops it if the user wants.
- On LG, `rimokon input` without a number lists the inputs; "(nothing connected)" marks one with nothing plugged in.
- The settings file is `~/.config/rimokon/config.toml`: typed TOML values; Rimokon never runs shell code from settings. For an old plain config, use `rimokon settings migrate` or `rimokon settings migrate --print` (since v0.11.0; a later release will remove it). Pairing keys and media-server tokens are in `~/.config/rimokon/keys/`: never print or copy them, and never ask the user for their Jellyfin password or Plex token yourself.
- A scene is a text file in `~/.config/rimokon/scenes/`, one `rimokon` command per line (`tv on`, `wait-tv`, `vol 28`, `tv app plex`). If the user asks for a new scene, show them the file before you write it.
