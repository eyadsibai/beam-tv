# Using Rimokon

Setting up, several TVs and speakers, scenes, media keys, your phone as a remote, AI agents, and every command.

## Try it without a TV

Run `rimokon demo`. It starts a simulated LG TV and Sonos speaker on this computer and prints a private browser link. Open it here to see what the TV and speaker do as you type. You can also press the buttons in the browser.

Enter these at the `demo>` prompt. Raising the volume changes the linked speaker. Adding `tv` changes the TV itself.

```text
rimokon status
rimokon vol up
rimokon tv vol up
rimokon key home
rimokon sonos volume
rimokon cast sample.mp4
rimokon cast status
rimokon cast pause
rimokon cast resume
rimokon cast stop
```

`sample.mp4` always means the bundled 20-second test clip, even if your folder contains a file with that name. If it has ended before you pause it, cast it again. The demo plays the clip offline and rejects other files, folders and links. To cast your own files, exit the demo and run `rimokon setup`.

Type `exit` or press Ctrl+C to stop. Closing the browser leaves the prompt running. Each session has its own temporary settings and pairing keys. The demo never reads your settings, discovers devices or contacts a real TV or speaker. **Commands in another terminal still use your normal setup.**

## First run

If you are upgrading from a previous plain settings file, [convert it first](configuration.md#upgrading-to-v0110) using `rimokon settings migrate`.

Turn the TV on, then:

```sh
rimokon setup
```

It searches your network (usually a few seconds), lists the TVs and speakers (Sonos, Denon/Marantz HEOS, Yamaha MusicCast) it finds, and sets up the one you pick:

```text
searching the network for TVs and speakers...

  1) LG webOS TV OLED83C1PVA — 192.0.2.20  (LG webOS: full control)
  2) BRAVIA 4K VH2 — 192.0.2.31  (Android/Google TV: full control)

Which TV? [1-2] 1
connecting (if the TV asks whether to allow this machine, accept it)...
use the Sonos Arc Ultra at 192.0.2.40 for volume? [Y/n]
your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo) [Y/n]
done. Try: rimokon status
```

- **Accept the prompt on the TV** the first time. An Android TV shows a code to type instead.
- Setup gives each TV a short name (you can pick your own, like `living_room`; names are `a-z`, `0-9` and `_`, and accented letters become plain ones), saves every speaker under its room name (folding accents there too), and asks which speaker plays each TV's sound.
- It writes it all to `~/.config/rimokon/config.toml` ([Configuration](configuration.md#configuration)).
- It works with a host firewall on, and it is safe to run again, to add another TV, say.
- Nothing found? See [Troubleshooting](troubleshooting.md#troubleshooting); you can also give the TV's address: `rimokon setup 192.0.2.20`. `rimokon discover` just lists what's on the network.
- Android TVs, Google Cast displays and Sonos, HEOS and MusicCast speakers are found even when your firewall drops the answers to a search. A Cast speaker isn't listed as a TV. Only one search runs at a time: a second one says so and ends with exit code 1. [How the search works](configuration.md#discovery-debugging-and-proxies).
- On Linux with `libcec` installed, it also offers the TV this computer is plugged into, over HDMI-CEC, with no network ([what that needs](install.md#a-tv-over-hdmi-cec)).

Then try:

```sh
rimokon status
rimokon tv vol 20
rimokon cast ~/Videos/some-movie.mkv
```

### Check where a command would go

Run `rimokon explain bedroom vol 20` before changing the volume. Rimokon uses the same TV names, unique prefixes, default TV, linked speaker and `-t` / `-s` options as the actual command. For example, `rimokon explain bedroom tv vol 20` shows the TV's own volume route. `rimokon explain --json -t bedroom vol 20` prints the same plan in JSON.

Use `rimokon cast --plan movie.mp4` for a media plan, with `--to den,box` or `--all` for a broadcast. `--json` gives a versioned plan. It uses a bounded read-only ffprobe of a regular local video or music file and reports direct playback, repackaging, conversion, known HDR and DASH, and the TVs requiring a shared stream conversion. Receiver models and playback limits, hardware encoder availability, folders, stdin, links, library items and manifests may leave the plan incomplete. Rimokon does not fetch them, contact devices, wake a TV, start the caster, or write settings or state. Arguments, addresses and raw settings and probe errors are omitted. Put `--plan` immediately after `cast`. A missing local file is a refusal, and a misplaced `--plan` flag is rejected before casting or queue control.

Command explanation reads the settings and uses the current environment. It never discovers, contacts, pairs, wakes or changes a device, runs a child command, or writes settings, learned state or a log. Media planning has the same restrictions, with one bounded local ffprobe invocation for a supported regular video or music file. It reports an address override by its variable name and omits actual addresses, command arguments, links and secrets. An ambiguous or missing configured selection is a refusal. If a TV name is also a scene, put `-t TV` before `explain` or `cast --plan` to select the TV explicitly. Availability and arguments are checked during execution. When capability depends on runtime state, the plan is incomplete. It is also incomplete when no pairing key for the TV is saved on this computer; the notes then say which TV it is and give the command to pair it. The TV itself isn't asked, so an older Samsung TV that needs no key gets that note too. Android TV remote pairing also requires verification at execution.

The JSON has schema version `1`, a `command` and `verb`, `complete`, and a list of `targets`. Each target gives its role, configured name (if known), kind, selection reason, address source and capability. An address override that points elsewhere also reports the originally selected name. Incomplete and refused plans have a false `complete`. The `notes` explain unknowns, and `error` describes a refusal. A media target also gives `mode`, `reason` and, when known, the TV names in `forced_by`. Known HDR or DASH sources have `hdr` or `dash` set to true. Keep the plan and execution separate when using it in automation.

## Away from home

Use a private route you already control. For example, approve a Tailscale subnet route
at home and allow only your own clients to reach the TV’s control ports, or use a
receiver’s own tailnet address. Rimokon never installs a VPN, opens a firewall port
for remote control or advertises routes. Keep the web remote on loopback behind an
authenticated, encrypted tunnel. A subnet router can leave the final hop in plaintext.

```sh
rimokon setup --remote den.example --kind lg --name den
rimokon -t =den status --json
rimokon -t =den vol 20
```

Setup asks only that address. Give the driver kind explicitly and leave host overrides
unset. Someone at the TV may need to accept a prompt or enter a code. If the connection
fails, check the route, access policy and TV power. The saved host stays put.
You can also put `remote = true` under an existing `[tv.den]` in `config.toml`.
Use this for DNS names, subnet routers and ambiguous interfaces, including macOS utun.
If a home router carries your tunnel and the TV can fetch a file directly from
this computer, set `remote = false` in **that TV's table**. This also allows
normal local wake and directed discovery for that TV. It cannot make a router
forward multicast or wake packets. Omit the setting to let Rimokon decide again.
Set up any linked speaker by its exact address in the speaker table.

Status reports `tv.via` as `tailscale` on a detected Tailscale route or `routed` for
another known tunnel or the explicit setting. An ordinary home route or an unknown one
keeps the existing behavior. No DNS lookup, ping or service call is needed to classify
a literal address. Rimokon checks again on subsequent operations. Never rely on an
address range alone to identify a VPN.

Volume, keys, power off, apps and playback control use the saved address. Use the
TV’s own apps for video. Rimokon refuses local files, converted or relayed links,
pictures served from this machine and wireless screen sharing on a remote route
before starting a server. A working control channel does not prove the TV can reach
your laptop. Run Rimokon on a home machine to serve media there.
A broadcast skips a TV reached over a remote route and continues on the others.
A YouTube link opened by the receiver’s own Cast app needs no file server.
If that handoff fails, Rimokon refuses the local streaming fallback.

For Wake-on-LAN, set `wake_relay = "home-box"` on this remote TV only if you
already have a trusted SSH alias with a verified host key and noninteractive access.
The home machine needs Rimokon on its path and a **local** TV with exactly the same
saved name and its own wake settings. `rimokon -t =den on` asks that machine to run
the same command. Configure a restricted SSH key for that operation. There is no
automatic relay, password prompt, local broadcast fallback or new daemon.

## Roku TVs and players

Run `rimokon setup` and choose the Roku, or use `rimokon setup <host>` if discovery misses it. There's no pairing code. If control is blocked, check **Settings → System → Advanced system settings → Control by mobile apps**. Use it only on a trusted network. ECP uses unencrypted requests. Rimokon checks the receiver's reported identity before each action, but those reports aren't authenticated.

- `rimokon remote` opens the terminal remote. Try `rimokon key home`, `rimokon key --hold 1s right` or `rimokon type 'The big race'` with a search box focused.
- `rimokon apps --all` lists installed channels. Use `rimokon app netflix` or `rimokon youtube VIDEO_ID`. The YouTube app must be installed.
- On a Roku TV, `rimokon tv input` lists inputs, `rimokon input 2` selects HDMI 2 and `rimokon off` puts the TV in standby. A streaming player stays on. To wake a TV, enable Fast TV Start where available.
- `rimokon vol up` and `rimokon vol down` send steps. Mute toggles, and unmute uses an up/down step. Roku doesn't report an absolute level. During [quiet hours](configuration.md#volume-limits) only turning down works. The terminal, bar and Mac remotes use the same TV selection. Select a different TV to cast files.

Tested with Rimokon's simulator only. A real TV and player still need checks for blocked control, wake from standby, app IDs, held keys and focused text.

## Using Rimokon

### Denon and Marantz AV receivers

This driver has been tested only with a simulator. An IP Control receiver listens on TCP port 23. On the same network, discovery checks a Denon or Marantz description and confirms the protocol. For a receiver without a description, give its address to `rimokon setup`. A HEOS device keeps its HEOS controls.

For a Denon/Marantz receiver with IP Control, including models without HEOS, enable Network/IP Control (Always On) in its settings. Run `rimokon setup <ip>` or set `kind = "denon-avr"` and `host` in the speaker table in [config.toml](configuration.md#speakers-and-library-servers). Rimokon uses TCP port 23 and requires no pairing or extra program. HEOS receivers can keep their existing `heos` kind.

```sh
rimokon -s avr vol
rimokon -s avr vol -35.5dB
rimokon -s avr vol up
rimokon -s avr mute
rimokon -s avr speaker power on
rimokon -s avr speaker input TV
rimokon -s avr speaker mode DIRECT
```

Volume reads show the receiver's real dB level. Absolute writes require the `dB` suffix and half-decibel steps from -79.5dB to +18dB, or `min`. Above 0 dB, type the plus sign explicitly. For example, `vol 5dB` is refused because a missing minus sign could cause a sudden jump in volume. Check whether you mean `vol -5dB` or `vol +5dB`. Both `0dB` and `-0dB` set the reference level.

Choose a suitable level for your speakers. The receiver's own upper limit may be lower. Up and down move half a dB. A reported minimum is printed as `minimum`. Percentage commands and desktop percentage sliders cannot set the receiver's level. JSON status includes `volume: null`, native `volume_db` (numeric dB or null), `volume_minimum`, `power`, `input` and `sound_mode`.

To opt in to linked wake and input selection, use a literal IP address for the receiver. For the TV, use a literal IP address or an explicit CEC adapter and logical address. Ordinary receiver commands also support a hostname, which Rimokon resolves once before selecting its connection. Use the TV's speaker fields and the receiver's own table.

```toml
[tv.living]
kind = "lg"
host = "<tv-ip>"
speaker = "avr"
speaker_power = true
speaker_input = "TV"

[speaker.avr]
kind = "denon-avr"
host = "<receiver-ip>"
```

After a successful TV on, Rimokon turns the receiver on if it was in standby and selects the configured input. TV off leaves the receiver's power unchanged. Use `rimokon -s avr speaker power off` to put it in standby explicitly. IP Control uses independent connections and asynchronous events, so Rimokon cannot establish that the same receiver and wake session remain in effect. Changing the TV's identity fields or linked speaker, including its receiver input, or replacing the receiver saved under that speaker name disables the previous wake opt-in. Rimokon clears older learned permissions too. Enable a new link explicitly in config.toml after the change. If a managed configuration would keep its old opt-in, Rimokon refuses the replacement until you update the managed settings. If input selection fails after a wake, Rimokon reports the error and leaves the receiver on.

Some receivers accept only one IP Control client at a time. Close other control apps if Rimokon cannot connect. Rimokon closes its connection after every operation.

### Several TVs and speakers

Set up as many TVs and speakers as you have; `rimokon setup` offers to do all the TVs it finds at once. A speaker is set up the same way, even with the TV off (`rimokon setup <speaker ip>` works too): it's saved, and the current TV is offered the link. Commands go to one TV, the current one, and its linked speaker:

| Command | What it does |
|---|---|
| `rimokon tvs` | Lists what's set up; `*` marks the current TV |
| `rimokon bedroom on` | Sends one command to another TV (a unique start of its name is enough) |
| `rimokon -t bedroom vol 20` | The same with `-t` (or `RIMOKON_TV=bedroom rimokon vol 20`) |
| `rimokon -t bedroom cast a.mkv` | Casts to that TV; what was playing on the other TV stops |
| `rimokon use bedroom` | Makes it the current TV |
| `rimokon link kitchen` | Sends the current TV's volume and mute to the kitchen speaker (`rimokon link none` undoes it) |
| `rimokon -s kitchen vol 20` | Sends one command to another speaker |
| `rimokon forget bedroom` | Removes a TV, its pairing key and its sleep timer |

A speaker on its own is a complete setup. Use `rimokon -s kitchen vol 20`, `rimokon -s kitchen mute` and `rimokon -s kitchen unmute` without a TV. In a speaker-only home, `rimokon status --json` reports `setup.configured: true`, all configured speakers in `speakers`, and the first configured speaker in `speaker` unless `-s` picks another. Ordinary `rimokon vol`, `rimokon mute` and `rimokon unmute` follow that same first speaker. An explicit `LGTV_HOST` still selects the TV. The `speaker.can_play_pause` flag reports whether native transport commands are available. The Mac app, the Omarchy panel and the Linux remote can each select any configured speaker independently of the TV. With no saved TV and no reachable explicit TV host, they start on the first speaker and hide the TV's controls.

`rimokon status --all` shows every configured TV and speaker in one table. Linked speakers appear once, alongside stand-alone speakers. Omit the TV name, `-t` and `--speaker` when using `--all`. Rimokon uses the configured addresses regardless of the current selection or command-specific host overrides.

Each device has three seconds to answer. Rimokon asks them in parallel without searching for new devices, waking a TV or opening an app. HDMI-CEC reads share the adapter lock and use the same deadline for cleanup. A busy adapter can leave a device unanswered.

A dash (`-`) means the device didn't report that field. `no answer` means Rimokon couldn't read the device. Only a device that reports being off is shown as off. Last seen is `now`, a local time today, `yesterday` with the time, or the date for an older response.

On LG, Rimokon reads volume, mute and playback from the DLNA renderer. In parallel, it asks webOS for power and the foreground app only if the TV accepted its saved key within the last 7 days. If the TV has since forgotten the key, a prompt may flash. Rimokon disconnects at the first refusal without pairing. A DLNA renderer or Google Cast receiver answering can't by itself tell you whether the panel is on.

Add `--json` for an object with `tvs` and `speakers` arrays. Rows have `id`, `kind`, `reachable`, `power`, `on`, `app`, `playback`, `volume`, `muted` and `last_seen`. A TV with a linked speaker also has `speaker`. JSON preserves raw power, app and playback values. Unknown values are JSON `null`. `reachable` means a usable read response, not that a screen is on. `last_seen` is an RFC 3339 timestamp in UTC of the most recent observed response for that configured record, or null if none has been seen. The cache stores only timestamps indexed by the configuration fingerprint in private state. A device that stops answering leaves its current values unknown even if Rimokon has a previous timestamp. An empty inventory or unanswered device is a successful inventory response. Invalid configuration or command arguments still fail. Ordinary `rimokon status --json` keeps its selected-device schema.

For scripts that have saved a full device name, use `-t =living_room` or `-s =kitchen` to require that exact name. To save the default TV, `rimokon use =living_room` also requires the full name. If it is removed, Rimokon refuses the command instead of matching a different name by prefix.

`rimokon use`, `rimokon forget` and `-t` take a TV's name or a unique start of it. A name that isn't set up, or the start of several, is refused: Rimokon lists the TVs there are (or the ones that match), exits 2 and changes nothing. `rimokon use` and `rimokon forget` work even when the current TV in your config is gone, so they can put that right.

Linking doesn't move the TV's sound: the speaker must already play it (an HDMI ARC soundbar or receiver, or a TV that streams to it); `rimokon link` only sends `rimokon vol` / `mute` / `unmute` there. When no speaker is linked or picked, `rimokon vol` / `mute` / `unmute` control the TV's own speakers. A Sonos, a Denon or Marantz (HEOS) or a Yamaha (MusicCast) needs nothing extra: Rimokon speaks to each itself. `rimokon speakers` lists them with their kind, and `rimokon sonos ...` provides native volume, relative volume, mute, playback, state, play, pause, stop and track commands. The last five act through the coordinator when the selected Sonos room is grouped. Other Sonos commands pass through to the optional `soco-cli` executable.

On the Omarchy bar, the panel shows a switcher once there's more than one TV: it picks the TV the panel controls, and its **Make default** does what `rimokon use` does ([more](omarchy-and-mac.md#on-the-omarchy-bar)). Scenes can name TVs too: a line in a scene is any `rimokon` command, so `-t bedroom tv off` works there.

### Move playback to another TV

Go on watching in another room. Turn the other TV on first, and leave it
idle. Use the two exact names from `rimokon tvs`, including the equals signs.

```sh
rimokon -t =living move =bedroom
```

The first TV goes on until the second one plays, so you may hear both for a
moment. If the second one fails, the first is left alone. Your default TV
stays the same. Add `--off` to turn the first TV off once the second plays:

```sh
rimokon -t =living move =bedroom --off
```

The Omarchy bar's panel, the Remote on Linux, the Mac app and the phone page
have it as **Move to…**, once two TVs are set up. (There the first TV
stays on.)

What moves depends on what's on the first TV:

- **What Rimokon casts from this computer:** a video or a song, from a file, a library or a web link, with the rest of its queue. Rimokon checks the video and the time on both TVs, tries one seek if needed, and reports the difference in seconds. The first TV has to confirm that it stopped before the queue and the controls move. A broadcast, a presentation, a paused cast, a live stream or this computer's own sound can't move.
- **A video in the TV's YouTube app:** it opens in the other TV's YouTube app at the same time, and the first one is paused. This works from an LG TV and from a Google Cast device. During an ad, wait until it's over. A Samsung or Roku TV can't say what its YouTube app plays, nor can an Android TV without [network debugging](#android-tv-network-debugging-adb): the video opens there, but the first TV isn't paused, and Rimokon tells you. From an Android or Roku TV only YouTube itself opens on the other one, and you find the video in its history.
- **Another app, such as Netflix:** Rimokon opens the same app on the other TV and pauses the first one. Only the app knows where you were, so pick the show from its own list of what to continue watching. This works from an LG, Android or Roku TV, if the other TV has the app. A Samsung TV opens the app but can't confirm it, so the first TV isn't paused.
- **An HDMI input or live TV** can't move: only what's connected to a TV can show there. Rimokon says so and changes nothing.

If another phone changes what's on the first TV meanwhile, Rimokon leaves
it alone. If a cast's first TV doesn't answer the stop, check both TVs: `rimokon
cast stop` ends both casts while the same service is running. After an
interruption, use the remotes to check playback before resuming. Rimokon
never turns a TV on for a move.

`rimokon cast move 1 3` still changes the order of the queue.

After a Rimokon upgrade, `rimokon cast add another.mkv` waits for the previous queued video to resume on its TV before adding the next one. If resuming fails, the add is refused. Use `rimokon cast status` to see what is playing. If an add goes unanswered, check the queue with `rimokon cast status` before retrying. An older service with a broadcast still playing keeps playing when you try to add. Use `rimokon cast stop` or explicitly start another video with `rimokon cast play movie.mkv` to replace it.

On an LG TV that has just woken, casting retries renderer discovery within a minute even when the TV already answers normal controls. If the TV says it's on, casting doesn't wake it again: it shows "Waiting for the TV's player…" and sends the video as soon as the player answers. If the new player doesn't take the video, Rimokon sends it once more after 3 seconds. For a minute after a Rimokon wake request, an audio write rejected with error 19 is retried for up to 15 seconds. Other refusals are reported immediately. A converted stream keeps showing its estimated playback position while the TV reports a frozen clock and continues fetching the stream. When its own clock moves again, Rimokon follows that clock. Use `rimokon seek 0:30` to jump to thirty seconds; seeking, pausing or advancing an empty queue reports that nothing is playing.

- **A jump the TV refuses:** the command says `the TV didn't take the jump` and ends with exit code 1. With several TVs it names them. The video goes on where it was. A jump made while the video is starting waits until it plays, and the command has ended by then. If the TV refuses it, the video plays from its start, and `rimokon cast status` and the Linux app's Cast window say `The TV didn't take the jump to 3:20` until your next command. It's the same for the place a video was to resume from, which stays saved until the video has come past it.
- **A jump on an LG TV** can land some seconds before the time you asked for, because the TV can only start at certain pictures of the video (keyframes). `rimokon cast status` then shows where the TV really is. If a jump forward, such as `rimokon cast seek +10`, lands before where you were, Rimokon tries once more. With several TVs it doesn't, so that they stay together.
- **A pause that comes too late:** if the video is already over when you pause it, in its last second say, the queue stops at the next video, paused, until you resume it. It waits for as long as that takes, also after `rimokon cast quit` or a restart of the computer: `rimokon cast resume` starts it on the TV it was on, `rimokon cast add` only adds to the queue, and `rimokon cast stop` ends the wait. If that TV isn't in the settings any more, `resume` says so and uses the default one. While it waits there's nothing to jump in, so the cast windows offer no jump then, and `rimokon cast status --json` says `"waiting": true`. That goes for a pause made with Rimokon. After one from the TV's own remote the queue goes on, because Rimokon can't tell that from a TV that says it's paused at the end of each video.
- **Somebody else's video:** if another phone or computer starts a video on the TV while the queue's next one is being prepared, theirs plays on. The queue stops there, and `rimokon cast status` says `Something else was started on the TV`. A video you ask for (`rimokon cast FILE`, `next`) still replaces what's on. Over DLNA, Rimokon can only see what was sent to the TV's player, not what plays in one of the TV's own apps.

### When a TV changes address

**LG:** if a saved address stops answering or another device has taken it, Rimokon looks up `LGwebOSTV.local` once. When the MAC address matches, it connects to the LG and checks again before sending the pairing key. A successful command can save the new address. With discovery disabled, Rimokon skips the lookup.

If a different device answers and Rimokon can't find a match, check the address on your TV and run `rimokon setup <ip>`. Enter its saved name and approve replacing it only if you recognise the LG. If pairing fails, Rimokon restores the previous settings and key. Tailscale and other routed networks can hide the neighbour's MAC address. In that case you can still use the configured address. Rimokon won't replace a known address based on an unknown MAC. An explicit `LGTV_HOST` still selects the address you give it.

**Samsung:** the MAC address is checked before anything is sent to the TV. If nothing answers at the saved address or another TV does, Rimokon sends one search for Samsung TVs to the local network, for at most 2 seconds. It uses the TV only when this computer's own neighbour table has the saved MAC address for it, whatever the TV says of itself, and saves its new address under that TV's name. Another TV that says which it is never gets the pairing token or a command: Rimokon says that another device answers there. If what's there doesn't say, and the neighbour table has another MAC address for it, it doesn't get the token either. One limit: a device at the saved address that claims your TV's MAC address, or answers without giving one, is taken for your TV and gets the token, which lets it control the TV. This computer can't tell it from your TV on a cable or behind a Wi-Fi extender. If the other TV has replaced yours, run `rimokon setup <ip>`, enter the saved name and approve replacing it.

- `rimokon status` only says that another TV is there. It never searches.
- A firewall on this computer can block the answer from the new address. Then run `rimokon setup`, which asks each address.
- A TV on a cable that was saved with its Wi-Fi's MAC address isn't followed: this computer sees the cable's. Commands work as before while its address stays the same. Run `rimokon setup` when it changes.
- When a MAC address isn't known (none saved, or the TV is behind a router), the saved address is used as it is.

**Android TV:** the TV is known by the key of its certificate. Rimokon saves that key's fingerprint when it pairs with the TV, or at the first command that reaches the TV at its saved address. If nothing takes the connection there, or a TV with another MAC address does, Rimokon sends one search for Android TVs to the local network, for at most 2 seconds. It uses and saves a new address only when the TV there proves that it has the same key. Another TV gets neither this computer's certificate nor a command. One limit: at the saved address, a TV with another key is still used when the MAC address in its certificate is the saved one, or when there's none to compare, as an update may have given your TV a new key.

- `rimokon status` never searches, and an address in `ANDROIDTV_HOST` is never left for another.
- A TV paired before this can only be followed once a command has reached it at its old address. If its address has changed already, run `rimokon setup`.
- A firewall on this computer can block the answer from the new address. Then run `rimokon setup`.
- A factory reset may give the TV a new key. At its saved address it says that it doesn't know this computer any more: pair it again. If its address changes too, run `rimokon setup`.
- A TV at the saved address with another key and the same MAC address, or none, is used as before.
- With discovery disabled, or an address given by `SAMSUNGTV_HOST`, Rimokon doesn't search.
- A read-only config (home-manager, say) that has the TV's address keeps it, so Rimokon looks for the TV at each command. Change the address there.

**Chromecast, Sonos, HEOS and MusicCast:** these have no pairing, so nothing proves which one answers. Rimokon goes by two things together: the ID the device gives (its Cast ID, Sonos player ID, HEOS player ID or MusicCast device ID) and its MAC address, which this computer's own neighbour table has. Setup saves both, and so does the first command that finds the device at its saved address. If nothing answers there, or another device does, Rimokon sends one search to the local network. It uses and saves a new address only when both match. Another device is only asked for its ID: it gets no command. Volume limits, schedules and casting go with the device.

- `rimokon status` never searches. It leaves out a device that has taken its place.
- `rimokon setup` also finds a device whose MAC address isn't the one saved, as after a change from Wi-Fi to a cable. It asks whether that's your device, and without a terminal it changes nothing. It says every change, with the new address and the old one.
- Nothing moves while the device at the saved address still gives the ID, or when two devices give it: any device can claim an ID. Setup says so. It sets such a device up as a new one only if you say yes, and never without a terminal.
- If another speaker has taken the address of a saved one, setup asks whether it's that speaker from now on.
- An address you give yourself, with `-s 192.168.1.41` or `CAST_HOST`, is never left for another.
- A device whose address changed before Rimokon had saved its ID can't be followed. Run `rimokon setup`.
- When a MAC address isn't known (the device is behind a router, say), the saved address is used as it is. `rimokon setup` then goes by the ID alone, and says the change.
- Rimokon keeps the ID and the MAC address in `~/.local/state/rimokon/known/`, one file for each device, which only you can read. They aren't logged.

**Roku:** the Roku says its MAC address, which Rimokon saves in the config. If nothing answers at the saved address, or another Roku does, Rimokon sends one search for Rokus to the local network. It uses and saves a new address only when the Roku there gives the saved MAC address and this computer's own neighbour table has the same one. Another Roku at the saved address gets no command. `rimokon status` never searches, and an address in `ROKUTV_HOST` is never left for another. A Roku on a cable that was saved with its Wi-Fi's MAC address isn't followed: run `rimokon setup`, which asks whether it's yours. It isn't followed either when it has no MAC address in the config, or is behind a router.

**Denon and Marantz receivers with IP Control:** these give no ID at all, so Rimokon goes by the MAC address in this computer's own neighbour table alone. Setup saves it, and so does the first command that finds the receiver at its saved address. If nothing answers there, or a device with another MAC address does, Rimokon sends one search and uses only the receiver that has the saved MAC address. No other receiver gets a command, and none elsewhere is even connected to. This also holds when a TV turns its linked receiver on.

- `rimokon status` never searches, and makes no extra connection to the receiver.
- A receiver that went from Wi-Fi to a cable, or back, has another MAC address. At its saved address Rimokon then says that another device answers: run `rimokon setup`, which asks whether it's that speaker from now on. At a new address it's set up as a new speaker, as nothing tells that it's the old one.
- A receiver that doesn't answer searches can't be found at a new address. Run `rimokon setup <ip>`, or change `host` in the config.
- When the MAC address isn't known (the receiver is behind a router, say), the saved address is used as it is.

### Finding a DLNA player

The first time you cast to a TV, Rimokon asks that address for its media player. When the TV supplies a usable description and a stable device ID, Rimokon saves the description location and a fingerprint of the ID in a private file under `$XDG_STATE_HOME/rimokon/renderers/` (normally `~/.local/state/rimokon/renderers/`).

On the next cast, Rimokon gives that location one second to reply while starting the usual directed search. It reads the description again and checks the identity and playback service. If the TV restarted on a different port, the search can win immediately. If search replies are blocked, the direct check alone can find the player. The first successful lookup still needs a search reply.

If the device ID changes after a reset or a replacement, Rimokon ignores the saved location. A fresh search at the configured address can identify the player and update the saved entry.

Finding the player and fetching the video are separate steps. Your firewall still has to let the TV reach the casting port on this computer. Run `rimokon doctor` to check the route and firewall. With `CAST_HOST` set, `rimokon firewall` lets that address in for casting, whichever TV is picked; the wireless screen's ports stay the picked TV's.

### HDR when casting

A TV that can play an HDR video as it is gets it as it is, also when Rimokon repackages it or converts only its sound. `rimokon cast --plan movie.mkv` says, without asking the TV, whether the picture has to be encoded again.

When it has to be:

- **It stays HDR** when a TV gets it over DLNA and your graphics card encodes HEVC (up to 4K).
- **It's mapped to SDR**, at 1080p at most, on a Cast device, on a computer without such a graphics card, and with `--transcode`. Its brightness and colours are fitted to an ordinary picture, so it doesn't look grey.

If a video plays but looks dim or grey, your TV may not show HDR: try `rimokon cast --transcode movie.mkv`. The file stays as it is.

Mapping needs an [FFmpeg](install.md) with the `zscale` and `tonemap` filters. Without them the video still plays, with dull colours, and `rimokon logs` says why. The processor does this work, even with a hardware encoder, so a slow computer may not keep up.

Rimokon goes by what the video says of itself: PQ (HDR10, HDR10+) or HLG. A Dolby Vision link that names neither is left alone.

### Subtitle timing and recent plays

For a video with subtitles on one TV, `rimokon cast sub-offset +0.5`
delays the captions by half a second. Use `-0.5` to advance them, or
`reset` to undo all adjustments for this queue item. The Cast window on
Linux has the same controls. `rimokon cast status` shows the requested
offset and whether it is pending. The JSON fields are `subtitle_offset_ms`
and `subtitle_offset_pending`.

Changing the offset leaves the video playing and the original file intact.
To apply the new timing now, run `rimokon cast stop` followed by
`rimokon cast resume`. In the Linux Cast window, press **Stop**, then
**Play**. Rimokon resumes from the saved position if you have played at
least 30 seconds and more than a minute remains. Near the beginning or
end it starts over ([the rule](#where-each-video-was-stopped)).

If you prefer to keep watching, the offset takes effect on the next load.
A seek in a converted stream reloads the captions. A direct seek does not.
Use `rimokon cast restart` to play from the beginning. Each new queue item
starts with its own timing, initially zero.

`rimokon cast recent` lists confirmed plays by time, TV and title. Add
`--json` for the same list with opaque IDs. Recording is **off by default**.
On this computer, `rimokon cast recent enable` keeps up to 128 plays for
30 days. Each TV in a broadcast gets an entry when playback is confirmed.
The private file in `$XDG_STATE_HOME/cast/recent/` (normally
`~/.local/state/cast/recent/`) can contain original paths and links,
including private parameters. The list omits those references. Entries
expire on access.

- `rimokon cast recent remove ID` removes one entry.
- `rimokon cast recent clear` clears the list without changing recording.
- `rimokon cast recent disable` stops recording and keeps the list.
  Add `--purge` to erase it too.

These commands leave saved resume positions alone. Those are in [`rimokon cast history`](#where-each-video-was-stopped), which is always kept and has one line a video: where you stopped it.

### Where each video was stopped

Rimokon remembers where you stopped each video that you cast from this computer, also after it left the queue, and goes on from there the next time. It starts over if you stopped in its first 30 seconds, or in its last 5% (a minute at most), when it counts as watched.

- `rimokon cast --from-start movie.mkv` plays it from the start this once, whatever is remembered, also a place that Jellyfin or Plex keeps or the time in a YouTube link. It works with `cast add`, `--folder` and `--to` too. In the Cast window, choose **Play from start** (`0` on Linux) next to a video that would go on.
- `rimokon cast history` lists the last 1,000 videos, the latest first: when, how far, and what. Music is in it too, as `played` where a video is `watched`. It shows a file by its name without its folder, and never a link's address.
- It isn't [`rimokon cast recent`](#subtitle-timing-and-recent-plays), which is off until you turn it on, and lists every play with its time and TV for 30 days.
- `rimokon cast history --clear` forgets them all. A video that's playing is saved again, so stop it first if the list is to stay empty. Your Jellyfin or Plex server keeps its own places.

If another file has taken a video's path, the new one plays from its start, and `rimokon cast status` says so.

The places are in `$XDG_STATE_HOME/cast/positions.json` (normally `~/.local/state/cast/positions.json`), which only you can read. The file has the full paths and links, since that's how a video is found again. None of it goes in the log or anywhere else.

### Cast local music

```sh
rimokon cast song.mp3
rimokon cast ~/Music/album
rimokon cast --folder ~/Music/album/track2.m4a
rimokon cast pause
rimokon cast seek 0:30
rimokon cast next
```

Local music has the same queue, controls and [remembered place](#where-each-video-was-stopped) as video, also on [several TVs](#one-video-on-several-tvs). A folder gives its video and music files, track 2 before track 10, without hidden files or subfolders. MP3, and AAC in M4A, go to the TV as they are, with the cover that's in them. Raw AAC, FLAC, WAV, Ogg, Opus, AIFF and WMA are converted to stereo MP3 with ffmpeg on the way, and `--transcode` does that to any file.

The TV is told that it's sound, with the file's name as its title. Whether it shows the title or the cover, and whether it goes on to the next track with its screen off, is up to the TV. Subtitles are for video only.

### Cast only the sound

```sh
rimokon cast --audio https://www.youtube.com/watch?v=dQw4w9WgXcQ
rimokon cast --audio https://radio.example/stream.mp3
rimokon cast --audio concert.mkv
rimokon cast --audio desktop
```

`--audio` plays the sound of a video link, a radio station, a video file or a library's video, without its picture. It works with `rimokon cast add`, `--to`, `--all` and `--stdin` too. [Web links](#casting-web-links) need yt-dlp, as always. On a Cast device, a YouTube link then plays through this computer, as its YouTube app would show the picture. All of it goes out as a stereo MP3 stream, except music files that the TV plays as they are.

`desktop` is what your computer is playing, live. (For a file of that name, write `./desktop`.) It needs Linux with PipeWire or PulseAudio, and an ffmpeg with PulseAudio input, which Linux distributions' own packages usually have. The ffmpeg in Rimokon's Nix package hasn't: install `ffmpeg` in your profile too, and Rimokon finds it. On a Mac, Rimokon refuses it. The computer's own output goes on playing the sound as well, so turn your speakers down if you hear it twice. Everything the computer plays is sent, notifications too, until you run `rimokon cast stop`.

The TV plays it **some seconds behind** your computer, as it fills its buffer first. That's fine for music, but not for a video you watch on the computer: for that, use [a wireless screen](wireless-screen.md).

Radio stations and `desktop` are live. `rimokon cast status` says `live`, there's no jumping in them, they're over when their source is, and they leave no place in [the history](#where-each-video-was-stopped). A link that says neither how long nor how big it is counts as live too. Nothing is recorded to disk.

### Present photos, a PDF or slides

Show a folder of photos, a PDF or slides on a TV, a page at a time. Only the pages go to the TV, so the rest of your desktop stays private.

```sh
rimokon present living_room ~/Photos/album
rimokon present living_room ~/Documents/talk.pdf
rimokon present living_room,bedroom ~/Documents/talk.pptx
```

The last one shows the same page on both TVs.

Name each TV in full, as `rimokon tvs` lists it. It has to be on, with nothing playing: finish a cast first, and run `rimokon cast quit`. Rimokon won't take over a TV that's playing something else.

**Turning the pages.** At the prompt, type `next`, `prev` or a page's number, then Enter. `stop` or Ctrl-C ends it. These do the same from another terminal, or from a key binding:

```sh
rimokon present next
rimokon present prev
rimokon present 12
rimokon present stop
rimokon present status
```

`status` prints `Page 3/20`, or JSON with `--json`.

The [phone remote](#from-your-phone) shows the page and has buttons for next, previous and stop while the presentation runs. Rimokon prepares the next page while you talk, so it comes quickly. A jump further takes some seconds.

**What it can show**

| | Needs | Limits |
|---|---|---|
| A folder of PNG and JPEG photos, in natural order | FFmpeg | 100 photos, 40 MiB each, 400 MiB together, 64 megapixels and 8192 pixels on a side. Hidden files, links and subfolders are skipped |
| A PDF | [Poppler](install.md#what-each-program-is-for) too | 200 MiB. One with a password can't be shown |
| Slides: `.pptx`, `.ppt`, `.ppsx`, `.pps`, `.odp` | Poppler and LibreOffice too | 200 MiB. Each slide is one still page: no animations, films or sound. Macros aren't run, and pictures that are on a web site aren't fetched |

If LibreOffice shows your slides with other fonts than you're used to, save them as a PDF in the program you made them with.

**Several TVs.** At the start, every one of them has to show the first page. If somebody puts something else on one of them later, that TV is left to them and the others go on.

Each page is made into a short silent video that the TV holds paused, and only the chosen TV can fetch it. The copies are removed at the end, your video queue and saved positions stay as they are, and you choose the TV's app or input again yourself.

This has been tried with simulated DLNA and Google Cast devices only. How a real TV shows the pages, and how long it holds one, still has to be checked.

### One video on several TVs

A broadcast plays one video, a file or a link, on several TVs at once, whatever their make:

| Command | What it does |
|---|---|
| `rimokon cast movie.mkv --to living,bedroom` | Plays it on these TVs (a unique start of a name is enough) |
| `rimokon cast movie.mkv --all` | Plays it on every configured TV that can cast |
| `rimokon cast pause` | Pauses all of them. Resume, seek and stop go to all of them too |
| `rimokon cast resync` | Brings every TV to where the leader is |
| `rimokon cast status` | Shows each TV and what it's doing |

Each TV is reached its own way: LG, Samsung, Android TV and other DLNA TVs over DLNA, and a Chromecast or a Google TV with Chromecast built-in over Google Cast. A TV over HDMI-CEC can't take a video, so it's skipped, and said so. A TV that's off is woken where its kind can be (LG, Samsung, Android TV); one that still doesn't answer, or refuses the video, is listed as failed, and the others play on.

A file the TVs can play directly goes to each of them as it is. When conversion is needed, the DLNA TVs share one converted stream and the Google Cast TVs share another, however many there are. A YouTube link opens in the YouTube app of each LG, Samsung, Android and Google Cast TV (pause and resume reach those; seeking reaches a Google Cast one), and the other TVs get it through yt-dlp.

A TV that starts late (one that had to be woken, or was slow to answer) joins where the leader is, not at the start: a file seeks there once it plays, and a converted video gets a conversion of its own from that point, as the shared one has moved on. A TV still getting ready when the broadcast is stopped never starts, and one getting ready while it's paused waits, then joins on resume. If the conversion fails partway, the TVs playing it say so (failed, not finished), and the place is kept for next time.

The TVs aren't kept in step frame by frame: each buffers on its own, so expect a second or two between them. `rimokon cast resync` seeks every TV to where the *leader* is: the first TV in `--to`'s order (or the config's, for `--all`) that's playing, not counting one in its own YouTube app. A converted stream starts again from that point on every TV. `rimokon cast status --json` has a `group` list (each TV's `name`, `kind`, `state`, `message` and `position`) and the `leader`.

A broadcast has no queue: playing something on one TV ends it, and `rimokon cast next` and the like say so. Libraries (Jellyfin, Plex) and folders play on one TV. In the Cast window on Omarchy and the Mac, the TV buttons (or the *Play on* menu) above the search box pick several TVs, or *All TVs*; `rimokon web` has *On all TVs* for a pasted link, and its Send to TV page has *All TVs at once*.

### App buttons: your favourites

The remotes (on the Omarchy bar, in the Mac app and `rimokon web`) have a button for each of your favourite apps, the same list everywhere. Pick them in the root of `~/.config/rimokon/config.toml` before the first table, as an array of strings in any case:

```toml
apps = ["Netflix", "YouTube", "Shahid", "Plex"]
```

Without the key you get Netflix, YouTube, Prime Video and Plex. Use `apps = []` for no app buttons. A remote shows only the buttons the current TV can open, and changes them when you switch TVs:

| TV | Which favourites it can open |
|---|---|
| LG | Any app installed on it. Rimokon asks the TV, and remembers the answer for 10 minutes |
| Samsung | What the TV lists. Many 2020 and newer models won't list their apps; then the apps Rimokon knows the IDs of |
| Android TV | The apps Rimokon knows by name, and any package name you put in the list (`com.example.app`), since the protocol can't list what's installed |
| DLNA (casting only) | None |

Rimokon knows Netflix, YouTube, Prime Video, Plex, Shahid, OSN+, Disney+, Max, Apple TV, Crunchyroll, Paramount+, Hulu, DAZN, Pluto TV, MUBI, Twitch, Spotify, Anghami, YouTube Music, Jellyfin, Kodi, VLC and Moonlight, among others; not every one on every kind of TV. `rimokon apps` shows what the current TV can open, and why not when it can't (`rimokon -t bedroom apps` for another TV; `--refresh` asks the TV again; `--json` is what the remotes read):

```text
$ rimokon apps
favourites (apps) on living_room (lg)
  ok  Netflix          netflix
  ok  YouTube          youtube.leanback.v4
  ok  Shahid           net.mbc.shahid-lgapp
  --  Plex             not installed on the TV
```

`rimokon app NAME` opens any app the same way, favourite or not. `rimokon apps --all` lists the apps on the TV (`--json`: `[{"id", "title"}]`), and on LG `rimokon app` alone does too. On LG those are the apps in the TV's launcher; it can leave out Home and the HDMI inputs. On Samsung it's the TV's own list, and when the TV won't give one, `rimokon apps --all` says it can't list its apps rather than guess. On Android TV it needs network debugging (`rimokon tv adb setup`) and lists the apps with a TV launcher entry (before Android 9, the apps installed beside the system's); without it, `rimokon apps --all` lists only the apps Rimokon knows by name, and `--json` fails.

You can also give a part of the name, or the app's ID. On LG, `rimokon app com.webos.app.home` opens Home even when it isn't in the list. A name or ID that matches exactly comes first, then a part of a name. A word with a dot in it that no name has is taken as an ID, exactly as you typed it.

On Samsung, `rimokon app NAME` wakes a TV with a saved MAC address before looking up the app, and waits up to a minute for it to come on. If nothing answers at the TV's address even after the wake packet, it gives up after about 20 seconds: check the address, and that the TV is on the network. Turn on **Power On with Mobile** in the TV's network settings. Use `rimokon tv key --hold 1s RIGHT` to let the TV repeat a key for a second. The duration accepts units such as `ms` and `s`, up to 30 seconds.

If a Samsung pairing prompt doesn't appear, open **Settings > General > External Device Manager > Device Connect Manager > Device List**, remove **Beam**, then run `rimokon pair` again. (That's the name Samsung TVs know this computer by, from before Beam became Rimokon. It stays, so that no TV has to be paired again.) Rimokon gives you up to 45 seconds to answer after the remote connection opens.

On Samsung models that provide an app inventory in Developer Mode, add `sdb = true` to the TV's table in the config to have `rimokon apps --all` read it. Put Tizen Studio's `sdb` on `PATH` and connect from that computer with `sdb connect TV_IP:26101` using the address in Rimokon's config. This uses your existing SDB connection. Some sideloaded apps have only a Tizen ID in the inventory.

### A button for a film, a series or a clip

Copy a public **title** link. Run `rimokon shows add family`, then paste the link at the hidden prompt. Use up to 64 lowercase English or Arabic letters, digits and underscores. For example, `rimokon shows add سهرة_العائلة` makes a button labelled “سهرة العائلة”. The phone page and Omarchy bar turn `movie_night` into “movie night”. Each room uses its own TV. On the Linux and Mac remotes, buttons sit beside your favourites. Each row holds up to four buttons. Hover to see a long name. A tap tells you if only the app opened.

- `rimokon shows` lists names and services. `rimokon show family` opens the button. Choose a room with `rimokon -t den show family`. A scene can include a line like `show family`.
- `rimokon shows remove family` removes it. To change a button, remove it and save it again. Saving a name that another button uses is refused. A scene can have the same name, since `rimokon show family` always asks for the saved show.
- From a script, feed one line on stdin. Give `--kind movie`, `--kind series` or `--kind episode` for Netflix, or `--kind movie` for a Disney+ film. Leave the kind out if unsure. Never put the link on the command line.

| What you paste | What the TV gets |
|---|---|
| A YouTube watch, Shorts or youtu.be link | A video request on LG, Samsung, Android TV and Roku. An ad or a sign-in prompt can come first. |
| A Netflix title or watch link | Android TV gets a title request. Roku needs the kind and the right ID (use a watch link for an episode). Samsung opens the app. LG movies are experimental, **not tried on a real TV yet**. Other LG titles open the app. |
| A Disney+ video link ending in a UUID | Roku can request a movie when you choose movie. Otherwise it opens the app. Browse links are different and are refused. |
| A public Shahid title, Prime Video detail page or Plex page on watch.plex.tv | Opens the app only, where available. Choose the title yourself there. Private Plex server links are refused. |

“Asked Netflix to open it” means the TV accepted a request. The app can still show its home page, a profile choice or a different title. An **app only** button always opens just the service and tells you why. See [saved shows in the settings](configuration.md#saved-shows). The buttons use the accounts already on the TV.

### Volume limits and app startup levels

Rimokon can keep the volume down at night. Set the loudest volume for a TV or speaker between two times, and every command, scene and remote of Rimokon's keeps to it: a request for more is refused, with the highest level allowed. You can also give an app the volume it starts with. [How to set them](configuration.md#volume-limits).


### Scenes

A scene is a file in `~/.config/rimokon/scenes/` with one `rimokon` command per line; run it with `rimokon <name>`. Give it a name that isn't one of rimokon's commands (`status`, `web`, `mcp`, `youtube`, ...): the command would run instead. `rimokon scenes` and `rimokon doctor` say when a scene's name is a command (newer ones include `app`, `close`, `input`, `key`, `notify`, `pipe`, `remote`, `show` and `shows`), so you can rename it. A scene called `youtube`, from before that was a command, still runs as `rimokon youtube` with nothing after it. A `#` at the start of a line or after a space starts a comment, but not inside quotes (`notify "Movie #1"`), and quotes keep words with spaces together, as in a shell (`cast "/tmp/My Film.mkv"`). Rimokon reads the whole scene, and the scenes it runs, before the first line: a mistake (a quote that isn't closed, a command that isn't one, a `-t` or `-s` naming a TV or speaker that isn't set up, a scene that runs itself, scenes inside scenes more than 10 deep) stops it with nothing done, and the message names the file and the line. See [`examples/scenes/movie`](../examples/scenes/movie):

There's an example to start from. In a source checkout:

```sh
mkdir -p ~/.config/rimokon/scenes
cp ~/dev/rimokon/examples/scenes/movie ~/.config/rimokon/scenes/
rimokon movie
```

The packages carry the examples too: `/usr/share/rimokon/examples` from the AUR, `$(brew --prefix)/share/rimokon/examples` from Homebrew.

### A sleep timer

`rimokon tv off --in 45m` turns the TV off in 45 minutes. The time is `90s`, `45m`, `1h30m`, or a plain number of minutes (up to a day). `rimokon tv off --cancel` stops it, and setting a new one replaces it. Turning the TV off through Rimokon in any other way (`rimokon tv off`, a scene, the Off switch on the bar, the Mac app or the phone remote) cancels its timer too, so a TV you turn back on later isn't switched off in the middle of a show.

For another TV, name it: `rimokon -t bedroom tv off --in 1h`.

The timer keeps running after you close the terminal. On Linux it's a systemd user timer (`systemctl --user list-timers 'beam-sleep-*'` shows it), set for a clock time so it still fires when the laptop wakes from sleep. On a Mac, or without systemd, a small background process waits instead. Each TV has its own timer, and it turns off the TV it was set for, even if you switch the default TV with `rimokon use` meanwhile. `rimokon forget` stops the timer of the TV it removes. A timer turns off only the TV it was set for: when no TV has exactly that name any more, or the name is another TV's by then, it turns nothing off, and [the log](#the-log) says so. A TV with a new address is still the same one when Rimokon has its MAC address. A timer ends when you log out or restart.

`rimokon status` shows it (`sleep:   off in 32 min`), and so does `rimokon status --json`, as `sleep_at` (when, with the time zone) and `sleep_in` (seconds left) on the TV. While it runs, the Omarchy panel, the Mac menu-bar app and the phone remote say *Off in 32 min* and can cancel it.

### Activities

An activity runs a saved scene and keeps track of what it changed on one
paired LG TV and its linked speaker. For example, save these lines in
`scenes/movie` inside the settings folder.

```text
tv on
wait-tv
vol 20
tv app netflix
```

```sh
rimokon -t =den activity movie --plan
rimokon -t =den activity movie
rimokon -t =den activity status
rimokon -t =den activity stop
```

Preview checks the words and named outputs. Startup also checks installed apps,
available inputs, readable state, limits and startup rules before changing anything.
Use `app NAME`, `input ID`, absolute `vol N`, `mute`, `unmute`, `wait SECONDS`
(up to one minute total) and `off` last. With `tv on` first, the TV is woken
as the scene itself would wake it, and `wait-tv` right after says how long to wait.
Audio goes to the named linked speaker by default. Use `tv vol N` or `tv mute`
for the TV itself. Choose one app or input. Set each property once.
Nested scenes, text, links, keys and launching arbitrary programs are refused.

**Stopping.** Run `rimokon -t =den activity stop`. Rimokon checks each
setting again in reverse order. If the activity opened a film app and
you switched to another input, that input stays. If the volume still
matches the one it set, Rimokon puts back your old level within the
current limits. It leaves the power alone. Use `activity stop --keep`
to end the activity and keep everything as it is.

During a wait you can still use the remote, open another app, switch inputs
and adjust the sound. The volume and mute controls take turns for each
change. A handheld remote can change a setting between the final check and
the command. An app cannot tell Rimokon how far you got inside it.

If starting fails, check the list of changes. Rimokon puts back earlier
changes on its own only when a device can refuse the write if the value
has just changed. On LG and Sonos you choose `activity stop` yourself.
If a command lost its reply Rimokon leaves that step alone, even after a
restart. `activity status` tells you what to check. For a replaced TV or
speaker, use `activity forget ID` with the ID shown there to remove the
[private record](configuration.md#activities). The new device gets no command.
Plain scenes still work as before.

### Recurring schedules

A Mac, or a Linux computer with a systemd user manager, can run an action at the same local time each day, on weekdays or on weekends. For example, turn the living-room TV off at 23:00 every weekday:

```sh
rimokon schedule add weekdays 23:00 --zone Europe/London -t '=living' off
rimokon schedule add daily 08:00 --zone Europe/London -s '=kitchen' vol 20
rimokon schedule add weekends 20:00 --zone Europe/London -t '=living' scene movie
rimokon schedule add daily 20:50 --zone Europe/London -t '=living' message "Bedtime in 10 minutes"
rimokon schedule list
rimokon schedule list --json
rimokon schedule disable ID
rimokon schedule remove ID
```

`daily`, `weekdays` and `weekends` use a 24-hour clock. `--zone` pins a named time zone, or Rimokon uses the computer's named zone when it can identify it. If it cannot, supply `--zone`, such as `UTC` or `Europe/London`. Changing the computer's time zone later does not move existing schedules. A skipped local time at the spring daylight-saving change is skipped. A repeated local time in autumn runs once at its first occurrence.

Use exact saved device names. `-t '=living' vol 20` sets the TV's own volume. Use `-s '=kitchen'` for the named speaker, including one linked to a TV. The default TV, prefixes and temporary address overrides are never used. Devices need a saved address, and HDMI-CEC needs an explicit adapter. A scheduled scene uses the explicit target on each line or the target given when adding the schedule. A scene without a root target needs explicit targets in all its actions. Rimokon pins each receiver's name, kind and identity, and the contents of all scenes it runs, including nested scenes. A TV or speaker with the same known MAC can move to a new address. If either MAC is unknown, the address must agree. The schedule remembers a MAC learned later at the original address. HDMI-CEC must keep its adapter and logical target. The worker checks these identities and scene contents each minute and again before an occurrence. If the receiver or scene changes, the schedule needs review. If the settings file or a scene is missing, the result is `unavailable`. The schedule stays on. Restore the file for the next occurrence. The missed action will not run late. An unsupported saved record is also marked needs review; other schedules keep running. Remove it by ID and add it again after checking the receiver or scene.

The permitted unattended actions are `on`, `off`, `mute`, `unmute`, absolute `vol N` (0–100), TV media `play`, `pause`, `stop`, `wait-tv [seconds]` (up to 60 seconds), `app NAME` for apps in Rimokon's catalog on LG, Samsung or Android TV, and [`message TEXT`](#scheduled-messages). Actions must be supported by the selected device. For speakers use volume or mute. Scenes may contain these commands and nested named scenes. Their explicit `wait-tv` steps must total no more than two minutes. Typed text, links, casting, app parameters and shell commands cannot be scheduled. Pair the TV before scheduling it.

The schedules are kept privately in `$XDG_STATE_HOME/rimokon/schedule` (normally `~/.local/state/rimokon/schedule`). If your folders still have the old name, `rimokon settings move` keeps the schedules enabled and leaves the old name as a link. If a scheduled command is running, wait two minutes and try the move again. While a schedule is on, Rimokon is started once a minute: on Linux by the `rimokon-schedule.timer` systemd user timer, on a Mac by the launch agent `io.github.eyadsibai.rimokon.schedule` in `~/Library/LaunchAgents`. Each store is bound to its settings and state folders while any schedule is enabled. Adding a schedule refreshes the worker's executable and PATH in that same profile. To switch profiles, review and disable or remove all the store's schedules first. If the worker unit or launch agent is missing while schedules are enabled, review and disable those schedules before creating a new worker.

The worker evaluates the current occurrence and allows up to 60 seconds of start jitter. If the computer is asleep, off, logged out without a running user manager, or busy past that grace, the occurrence is skipped. A Mac needs you to be logged in at its screen (it may be locked); a login over SSH alone isn't enough. A second command delayed beyond that minute by a long first one is marked `missed`. Future occurrences still run. Rimokon records each claim before sending actions, prevents simultaneous schedule workers, and does not retry a failed or uncertain action. An interrupted claim appears as `claimed` in the last result and is not replayed. A claim dated more than one civil day in the future is ignored, so correcting a badly set clock does not block future occurrences. Failed occurrences and schedules requiring review write a warning with their ID and result to `rimokon logs`. A scene stops before its next action after two minutes of wall time, including time the computer spent asleep. Disabling or removing stops future occurrences. An already claimed action may finish.

`rimokon status` says what a schedule does next to the TV (`next:    off, tomorrow 23:00`), and so do the Omarchy panel, the Mac menu-bar app and the phone remote (*Next: turn off · tomorrow 23:00*). `rimokon status --json` has it as `schedule` on the TV and on the speaker, when there's one: `id`, `at`, and either `scene` or `command` with its `level` or `app`.

A successful scheduled off cancels a matching sleep timer that was present before the off action. It leaves other TVs, other settings profiles and any newly replaced timer alone. Older sleep timers without a profile are matched by their saved TV identity. If off was delivered but the matching timer could not be revoked, the schedule reports `off delivered; sleep timer cleanup failed` and logs the schedule ID. Check the listed target and cancel its sleep timer manually if needed. The off action is not replayed.

This suits a computer that stays on. For always-on automation, triggers or more complex conditions consider [Home Assistant](https://github.com/eyadsibai/rimokon/issues/49).

#### Scheduled messages

`message TEXT` shows the text full-screen for 15 seconds, as [`rimokon message`](#show-a-full-screen-message) does with its default look. It takes no options, so there's no `--over`: while Rimokon plays something, the message is refused and the occurrence is marked `failed`. Put `--` before text that starts with a dash. The computer needs FFmpeg.

A TV that's off stays off. The last result is then `TV off`, also for a TV that can't be reached, and the next occurrence runs as usual. A message never comes late: an occurrence that was missed is skipped. In a scene, the lines after a message that wasn't shown don't run.

The text is kept only in the private schedule file, and in the scene if it comes from one. `rimokon schedule list` and the log say that it's a message, not what it says.

### See the TV's screen from the laptop

On an LG TV, or an Android TV with [network debugging](#android-tv-network-debugging-adb), `rimokon shot` saves a screenshot to `~/Pictures` (`rimokon shot - | wl-copy` copies it instead), and `rimokon peek` opens a window that follows the TV's screen at about one frame a second (it needs `mpv` with `--input-ipc-client` support). The camera and eye buttons at the top of the Remote window do the same. The TV hides protected video (Netflix, Prime Video, live TV, HDMI inputs) from both, so those come out black.

### Check the TV panel visually

Run `rimokon test-screen` with the TV already on. Rimokon generates full-screen white, greys, red, green, blue, black and a moving gradient using FFmpeg. Type `next` or `prev` and press Enter to step through the patterns manually. The solid colours stay paused on the TV and the moving gradient plays for 30 seconds. Type `stop`, close stdin or press Ctrl-C to finish.

The patterns help you look for burn-in, image retention, uneven areas and dead or stuck pixels. Rimokon cannot see what the physical panel displays and does not diagnose or repair it. This works with TVs that can receive DLNA or Google Cast video. Rimokon restores the previous app or input when the TV can report it (LG and supported Android TVs), but cannot restore the exact playback position or an unknown app. If you stop the check while a pattern is still loading and the TV shows an app that Rimokon can't place, it stops the pattern and leaves that app on. The other TVs stop the pattern and need you to select the previous input or app yourself. If another sender's video or a changed foreground app has replaced the pattern, Rimokon ends the check without interrupting it. If the TV no longer reports which video or app is active, Rimokon reports that uncertainty and only stops a pattern whose media URI it can still confirm.

Finish any cast and run `rimokon cast quit` first. The check uses the same casting port and holds the caster's service lock while it runs. It leaves the saved queue and your resume positions alone, and stops serving the patterns and removes its temporary files when you stop it.

On LG, `rimokon test-screen --panel-care` opens the TV's settings so you can find the OLED or panel-care page, if your model provides it. You decide whether to run that TV's own panel-care operation.

### Show a full-screen message

Choose a TV that's on and can play videos over DLNA or Google Cast.
Rimokon shows the picture for 15 seconds by default. Set `--for` to a
duration from `5s` to `10m`. Press Ctrl-C or run `message --clear` for the
same TV to finish early. Clearing when no message is active does nothing.

If the TV reports standby or its picture is off, or Rimokon can't reach
the receiver before sending, the command exits with code 3 and tells you
how to turn the TV or picture on. For a plain DLNA TV or Chromecast,
use the TV's own remote. A separate receiver may have no way to tell
whether its display is on. Exit 1 can mean the TV received the message
but didn't confirm it. Check before sending it again.

If another device answers at a saved LG address, Rimokon stops before
sending the pairing key or the picture. Check the TV's address and run
`rimokon setup` to confirm it.

```sh
rimokon -t living message "Dinner is ready!"
rimokon -t living message --for 20s --size large "العشاء جاهز"
printf '%s\n' 'العشاء جاهز — Dinner is ready' | rimokon -t living message --stdin
rimokon -t living message --clear
```

The TV fetches a short silent video from this computer. FFmpeg needs libass
and libx264. Homebrew's normal FFmpeg has no libass, so on a Mac also run
`brew install ffmpeg-full`. Rimokon finds it by itself when Homebrew's `bin`
folder is on the PATH. The casting port must be reachable from the TV. Rimokon
stops serving the temporary video when the message ends.

If Rimokon is already casting a film to this TV, it asks you to choose
whether to interrupt it. Run `rimokon -t living message --over "Dinner is ready!"`
to pause a single film, show the picture and continue from the saved place.
A film you already paused stays paused. If playback cannot restart, check
the TV and use `rimokon cast resume`. End a broadcast before showing a
message, since pausing it would interrupt the other TVs too. Wait for a
film playing on another TV to end first.

Rimokon tries to bring back the previous app or input on LG and supported
Android TVs. You may need to press Play again or select the input yourself.
The app to restore is the one open when the picture finishes rendering.
If someone opens another app while the TV is loading the message, Rimokon
leaves it alone and exits with code 1. Switching away after the message
appears is fine. The command never asks the TV to turn on.

#### Preview a full-screen message

Save a 1920×1080 PNG on this computer with FFmpeg and libass. No TV connection
or settings are required. English, Arabic and mixed sentences use the bundled
rounded fonts. Long text wraps, then gets smaller to fit. The preview drops
a standalone dash where a line breaks, keeping dashes within a line.
Rimokon refuses text that still overflows.

```sh
rimokon message --save dinner.png "Dinner is ready!"
rimokon message --save dinner-ar.png --size large --font rounded "العشاء جاهز"
rimokon message --save bedtime.png --size medium --color '#BCDCCB' --background '#3A1238' "Bedtime in 10 minutes"
printf '%s\n' 'العشاء جاهز — Dinner is ready' | rimokon message --save mixed.png --stdin
```

Use `--size small|medium|large` (large by default), `--font rounded` (default),
the name of an installed font (requires the fontconfig `fc-match` command),
or a `.ttf`, `.otf` or `.ttc` file (up to 32 MiB, the first face of a
collection). Choose text and background colours in `#RRGGBB` format, with a
contrast ratio of at least 4.5:1. The default text is plum on mint. The bundled
rounded typefaces match the remote. Baloo Bhaijaan 2 renders Arabic punctuation
and digits at the same weight as the letters. Other glyphs may use a system
font. The preview accepts at most 1,200 characters and 24 explicit lines.
Tabs wrap as four ordinary spaces. Excessively wide unbroken gaps are refused
if they cannot be measured safely at a readable size.
Use `--stdin` to keep the original text out of the process list. Subtitle
text and private renderer diagnostics are temporary. An existing PNG
or link is never overwritten.

### Android TV: network debugging (ADB)

An Android TV works without anything extra: power, keys, apps, typing and YouTube go over the protocol Google's own phone remote uses. Turning on the TV's **network debugging** adds more, the way LG's Developer Mode does for LG. It's optional; `rimokon setup` asks about it after pairing, and `rimokon tv adb setup` walks you through it any time:

| With network debugging | Command |
|---|---|
| Screenshots, and a window that follows the screen | `rimokon shot`, `rimokon peek` |
| The apps on the TV's home screen (its launcher; an app without a TV launcher entry isn't listed), and any of them by name | `rimokon tv apps`, `rimokon app jellyfin` |
| What's playing in any app that says (YouTube, Netflix, Plex, Spotify, ...): title, state and position | `rimokon tv playing`, `rimokon status`, the remote's playbar |
| Jumping in what's playing | `rimokon tv seek +60`, `rimokon tv seek 42:00` |
| Typing into a field the remote's keyboard misses | `rimokon type --adb "text"` (it falls back by itself) |
| Moonlight straight into the stream | `rimokon screen` ([wireless screen](wireless-screen.md#by-hand-android-tv)) |
| Stopping an app | `rimokon close netflix` |

To turn it on:

1. On the TV, open **Settings > System > About** (on some TVs, *Device Preferences > About*) and press OK on **Android TV OS build** (or *Build*) seven times, until it says you're a developer.
2. In **Settings > System > Developer options**, turn on **USB debugging**, then **Wireless debugging** if it's there (Android 11 and newer: Google TV Streamer, recent Sony and TCL sets) or **Network debugging** (Android 9 and 10, Nvidia Shield). A Chromecast with Google TV needs only USB debugging.
3. Run `rimokon tv adb setup`. With Wireless debugging, choose *Pair device with pairing code* on the TV and type the port and the 6-digit code it shows. Then Rimokon needs the *connection* port, which is another one: the one after the address under *IP address & Port* on the Wireless debugging screen. It finds it by itself on most networks, and asks when it can't. `rimokon tv adb pair <pairing port> <code>` does the pairing without questions; if it then says to connect, run `rimokon tv adb connect <connection port>`. Otherwise Rimokon connects on port 5555 and the TV asks **Allow USB debugging?**: tick *Always allow from this computer* and choose OK.

It needs `adb`, from Android's platform-tools ([install](install.md#what-you-need)). Rimokon saves `adb = true` in the TV's settings table; adb keeps its own key in `~/.android`, and nothing else is stored. `rimokon tv adb status` checks it, and `rimokon tv adb off` stops Rimokon using it (turn it off on the TV too if nothing else needs it: anyone on your network who gets the TV to accept their computer can control it this way).

What to expect:

- **Positions without a length.** Android tells which app plays what and where, but not how long it is, so the remote shows the title and the position, without a seek bar.
- **Seeking steps.** Android has no command to jump to a time, so `rimokon tv seek` presses fast-forward or rewind, checks where the app landed, and repeats, a few rounds at most. That's best effort: it gets within a few seconds of a nearby time, but an app that jumps 10 seconds a press can't cross an hour this way, so a long jump may end short; Rimokon then says where it got to (run it again, or seek in the app). An app that doesn't skip with those keys can't be sought this way, and Rimokon says so.
- **App names.** Android only gives app names to programs on the TV, so Rimokon names the apps it knows (Netflix, Plex, ...) and makes the rest from the package (`com.hbo.hbonow` is "Hbonow"); `rimokon tv apps` lists both.
- **Typing over adb** takes plain ASCII; other text goes through the remote's keyboard path.
- **Notifications** (`notify`) stay LG's: Android TV shows no pop-up for a notification posted from outside an app, and Rimokon installs nothing on the TV.

### The touchpad on an Android TV

Android TV has no pointer, so in the Remote window (on Linux and the Mac) the touchpad moves the focus instead: swipe for arrow keys, click for OK, right-click for Back, and scroll a row at a time. The speed (`[` and `]`) sets how far a swipe goes for each arrow. It needs nothing extra.

The Info key (ⓘ, and `rimokon tv key info`) is a long press of OK on an Android TV, as on Google's own remotes, which have no Info key: Google TV uses it for the details and actions of what's selected. `rimokon tv key KEYCODE_INFO` sends Android's own Info key, which few apps act on. Over HDMI-CEC the Remote window greys its Info key out, as no TV is documented to act on it.

### Holding a remote key

On Android TV, hold an arrow to move through a list, or hold OK, Home or Back for the app's long-press action. For example, `rimokon key --hold 1s ENTER` holds OK for one second. Choose a duration up to 30 seconds. Ctrl-C releases the key early. Samsung also supports `rimokon key --hold`.

The Remote window, on Linux and on the Mac, handles holds with the mouse and keyboard. On a TV without long presses, an arrow or the TV's volume buttons repeat while held. In Kitty or another terminal that supports the Kitty keyboard protocol's key-up events, run `RIMOKON_REMOTE_KEY_EVENTS=1 rimokon remote` for Android TV. A quick press sends one tap. The first keyboard repeat starts a hold, and letting go or leaving the window ends it. Other terminals keep the usual taps. Volume changes remain separate steps, each subject to the TV's volume limits.

An Android TV pipe lists the keys it can hold in the ready line's `hold_keys` array. Send `hold ENTER` and then `release ENTER` through the **same** pipe. Close the pipe to cancel. After a disconnect, start with a new press. Rimokon never retries a hold on a different connection.

### Closing an app (LG)

`rimokon close netflix` closes an app. If it was on screen and Rimokon opened it (`rimokon app`, `rimokon youtube`, or a link with `rimokon open`) over another app or an HDMI input, the TV goes back to that one, as long as that was in the last 12 hours. That is best effort: if the TV didn't say what was on when the app opened, or won't reopen it, it stays at Home. Otherwise the TV shows its Home screen, as it does when you close an app with the remote. `rimokon close --home netflix` doesn't go back, so the TV stays on Home. Closing an app that runs in the background leaves what's on screen as it is, with or without `--home`. Rimokon keeps what was on before in `~/.local/state/rimokon/lg-previous.json`, readable only by you.

### YouTube playback on LG

Use `rimokon youtube <url-or-id>` to play a video. If Rimokon can't reconnect to a running YouTube app, it can stop and reopen the app. If YouTube quits on its own just before that stop, Rimokon goes ahead and opens it again within the original time limit.

If the TV shows “Who's watching?”, choose an account on the TV. Sound can start behind the picker. Rimokon leaves the choice to you because remote keys could affect a video that's already playing.

### YouTube search on the TV (LG)

The remote window searches YouTube on the computer and lists the results in the remote. To see them on the TV instead, full screen, the way the TV's own search shows them, press **Shift+Enter** in the remote's type box (or its **Search on TV** button): the TV's YouTube app opens its results page for what you typed, and the remote goes back to its keys, so the arrows and Enter pick a video there. The Mac app has the same button (Shift-Return), and `rimokon web` a **Search on TV** button.

From the terminal:

```sh
rimokon youtube search --on-tv "nature documentary"
rimokon tv key DOWN ENTER
```

The second line picks a video. To keep your words out of the computer's process list, send them on stdin:

```sh
printf '%s\n' "$QUERY" | rimokon youtube search --on-tv --stdin
```

It works on LG TVs: their YouTube app takes a search link when it's launched. If YouTube wasn't open, it starts it and asks again once it's up (about ten seconds), unless you've switched to another app by then; if the TV is off and its MAC address is saved, it wakes it first. This includes an LG that reports Quick Start+ standby. Other kinds of TV say it isn't supported (exit status 2). A link isn't searched for: pasted into the remote's box, it plays (a YouTube video in the TV's YouTube app), and `--on-tv` refuses one. Without `--on-tv`, `rimokon youtube search "query"` lists the results in the terminal, one JSON line per video, with any kind of TV or none (it needs only yt-dlp).

### Screen off (LG)

`rimokon tv screen off` darkens an LG TV's panel and keeps the sound playing. While the screen is off, the TV counts as on: `rimokon status --json` says `"on": true` with `"screen_off": true`. The Omarchy panel and its remote say *TV on · screen off*; the Mac menu-bar app and the phone remote say *On · screen off*. Their power switch stays on and turns the TV off, and the volume still works. `rimokon tv screen on` or `rimokon tv on` brings the picture back, and so do the screen row in the Omarchy panel and the Mac app and the screen button in the Omarchy remote.

### Media keys

On Linux, while something plays on the TV (an app like YouTube or Netflix is open) or is being cast, it shows up as a media player named after your TV: play/pause, next and previous on the keyboard, and your desktop's player widget (Omarchy's media widget, for one), control it. When nothing plays on the TV it disappears, so the keys go back to the laptop.

This is `rimokon mpris`. On Omarchy, the bar widget runs it for you; turn it off with the widget's *Media keys control the TV* setting. Without Omarchy, run it as a user service.

**From the AUR, `.deb` or `.rpm` package**, which installs the service, just enable it:

```sh
systemctl --user enable --now rimokon-mpris.service
```

(Did you install from source before? A copy left in `~/.config/systemd/user/` would run in place of the package's. Turn it off under the name it has, `systemctl --user disable --now beam-mpris.service` or `rimokon-mpris.service`, and save any changes you made to it. Then remove it and turn on the package's: `rm -f ~/.config/systemd/user/{beam-mpris,rimokon-mpris}.service && systemctl --user daemon-reload && systemctl --user enable --now rimokon-mpris.service`.)

**From a source checkout**, copy it in first:

```sh
mkdir -p ~/.config/systemd/user
cp ~/dev/rimokon/examples/systemd/rimokon-mpris.service ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now rimokon-mpris.service
```

LG, Samsung and Android TVs don't say whether an app is playing or paused, so for apps the player's state follows the keys you press; casting reports the real position, and seeking works.

### Home Assistant

`rimokon mqtt` connects to your broker. It publishes discovery records for
Home Assistant and observes only the devices you choose. It runs until you
press Ctrl-C. Other commands work with the bridge stopped.

1. Set up each TV or speaker first. Save it by name with a fixed address and
   finish pairing. A speaker on its own works too.
2. In Home Assistant, enable MQTT discovery with the standard `homeassistant`
   prefix. Use a trusted broker. Give Rimokon its own account. Someone who
   can publish commands can control the exported devices.
3. Beside `config.toml`, create `mqtt.json` with mode 600. Replace these
   examples with your broker login and exact saved names. Keep the login
   out of command arguments. For just one speaker, keep only its entry.

```json
{
  "broker": "mqtts://broker.example:8883",
  "username": "bridge-user",
  "password": "replace-in-the-private-file",
  "export": [
    {"kind": "tv", "name": "den", "apps": ["Netflix"]},
    {"kind": "speaker", "name": "bar"},
    {"kind": "scene", "name": "movie", "tv": "den"}
  ]
}
```

4. Run `rimokon mqtt review`. This checks the names and saves approval
   locally, without connecting. Check the printed list. Run `rimokon mqtt`
   and look for the devices under the MQTT integration. To test, change
   a speaker level and check its observed state. To stop, press Ctrl-C.

**Broker security.** Use `mqtts://` with a certificate valid for your
broker’s name. If it has its own certificate authority, add
`"ca_file": "broker-ca.pem"`. Rimokon looks for a relative path beside
`mqtt.json` and uses the certificates in that file to verify the broker.

For a broker such as the Mosquitto add-on on a private home network, use
`"broker": "mqtt://homeassistant.local:1883"` and `"plaintext": true`
only if you accept sending your login and commands unencrypted. Rimokon
checks the address at each connection. It accepts a private, link-local or
loopback address, or a `.local` name that resolves to one. The older
`"local_plaintext": true` option remains limited to loopback. Choose only
one option. Rimokon opens no MQTT listener.

The bridge prints the names it shares when it connects. If it cannot
connect it reports each change in the reason while it retries. A refused
command names the device and control. Logs omit the login and command
value.

**What gets shared.** Discovery includes names and the allowed options.
Rimokon sends observed state on changes, checking about every 30 seconds
and after a command. Each device is read in parallel, so an unanswered
poll on one TV leaves other controls usable. Missing readings become
unavailable. Depending on the driver, controls include power, volume,
mute, approved apps and speaker transport. A linked speaker has its own audio controls when you export it.
A receiver reports its native dB level without a percentage slider.
Rimokon casts expose playback and timing, with pause, resume and stop tied
to the observed movie. Titles, file names, links and device addresses stay
out of the published state.

Apps are an exact list. Omit `apps` for read-only app status. When a
different app is open, the selector shows an unknown current app and still
lets you choose an approved one.

A scene runs on the TV you name. Export every TV or speaker its actions
use. Review the scene file first. Its actions can include power, audio, transport and app
changes. A scene can stop partway. Commands are single actions, never a
shell or a way to send a link. Use QoS 0 with retain off and the current
command topic from discovery. Command topics change after reconnect. A
lost reply does not mean it is safe to repeat a scene.

**Access.** Grant the bridge write access to its own discovery records
(`homeassistant/COMPONENT/INSTALLATION_…/config`), availability and state
under `rimokon/INSTALLATION/`. Give it read access to `homeassistant/status`
and its own command topics. Give Home Assistant the reverse rights. Find
the installation ID in the private `mqtt/discovery.json` in Rimokon's
state directory after review. Limit command writers to the trusted
controller. A broker forwards a live publication to current subscribers
even when its sender also requests retention. Never retain a command.

**Change or remove.** Stop the bridge before editing. After an export,
pairing or scene changes, run `rimokon mqtt review` again and restart.
An upgrade keeps sharing the fields you approved that still match.
A new control or a change to a range or list of options stays out until
you run `rimokon mqtt review` again and restart. The bridge lists those
fields when it connects. The next connection clears obsolete records.
To delete your retained records, stop the bridge and run
`rimokon mqtt withdraw` with the old
broker and credentials before moving to another broker or deleting the
state folder. It clears only this installation's retained records. If it
fails, keep the credentials and retry. Stopping alone marks it offline.

**Optional Linux user service.** After review, `rimokon mqtt install` writes
`$XDG_CONFIG_HOME/systemd/user/rimokon-mqtt.service` (normally under
`~/.config/systemd/user`). To start it on login, run
`systemctl --user daemon-reload` and
`systemctl --user enable --now rimokon-mqtt.service`. To remove it, run
`systemctl --user disable --now rimokon-mqtt.service`, withdraw if wanted,
then run `rimokon mqtt remove` and `systemctl --user daemon-reload`. Rimokon
leaves an edited unit in place.

### Casting web links

For web links, Rimokon uses the cookies yt-dlp supplies for each selected stream. Each cookie stays within the original media host and port, subject to its domain, path, expiry and HTTPS restrictions. The usual HTTP-to-HTTPS upgrade on standard ports is allowed. A site's page host or another CDN host cannot receive these cookies just because it belongs to the link. This also applies to redirects and HLS entries. If segments on a different host require the same cookie, playback will still fail. Rimokon keeps the cookies in the private relay, off ffmpeg's command line, the cast status and logs.

When yt-dlp's usual choice is segmented DASH, Rimokon asks once for the best available file or HLS format using the same codec preferences and resolution limits. It uses the alternative only when yt-dlp confirms the same video ID and extractor. Rimokon reports a known reduction in resolution or frame rate, or a change from HDR to SDR, during preparation and in the log. If yt-dlp still finds only segmented DASH or its second answer identifies different media, Rimokon reports that it cannot play the link.

### From a DLNA media server

A NAS or router can share videos through UPnP ContentDirectory without Jellyfin or Plex. The server stores the files. The TV plays them. Run the search on the same network as the server. Skip discovery if you know the device description URL.

```sh
rimokon library discover dlna
rimokon library add dlna http://<server>:8200/description.xml --name nas
rimokon library browse --library nas --json
rimokon library search --library nas "Arrival" --json
```

Use the description address from the first command. Registration saves the server's device identity. In the Cast window choose **nas**. Open a folder to list its children. The folder action plays its immediate videos. The arrows go up or turn the page. Type a title to search across the server.

On the command line, use the exact `id` of a container to browse it and the `src` of a video to play it. The example IDs stand for the ones from your listing. They contain no file address. For another page use `--offset` with the returned `next_offset` until it is null. A page holds 50 entries by default and at most 200.

```sh
rimokon library browse --library nas --container '<folder-id>' --limit 25 --json
rimokon cast play 'library:nas:<video-id>'
rimokon cast add 'library:nas:<video-id>'
rimokon cast play --folder 'library:nas:<video-id>'
```

The last command plays that video and its playable siblings after it in server order. To start at the beginning of a folder, give `--folder` the container ID prefixed with `library:`. Subtitles come from text resources attached to the video. The queue and resume position use the opaque video ID. At playback Rimokon checks the server identity and asks for the video again. If another server takes over, find the item again. Library playback targets one TV at a time.

DLNA has no reliable date for `library recent`. For a title search Rimokon tries the server's search when available. Otherwise it walks folders within 20 seconds, 80 pages and 2,000 objects. If that budget runs out, browse a specific folder. A managed URL without `server` can be browsed. Save the verified UDN from `rimokon library discover dlna --json` in the library's `server` field to enable playback.

Use an unauthenticated server on a trusted private network. The description, control service, video and subtitles must have the same scheme, host and port. Redirects, cross-port resources and playlists are refused. If no videos appear, check whether the server uses a second port for media. Rimokon can give the TV a plain, query-free MP4 on a private numeric HTTP address. This trusts the server to send the file to the TV. For other resources or when you request `--transcode`, keep the computer on and install FFmpeg. Its local relay checks every upstream request. Playback has been tested only against simulators.

### From Jellyfin or Plex

Rimokon casts from a Jellyfin or Plex server as well as from your own files. Set the server up once, replacing `<server>` with your server's address and adjusting the scheme or port if needed. There are two ways to sign in to Jellyfin. With your user and password, which Rimokon asks for:

```sh
rimokon library add jellyfin http://<server>:8096
```

Or with a Jellyfin API key (Dashboard > API Keys):

```sh
rimokon library add jellyfin http://<server>:8096 --api-key
```

For Plex, run this. It asks for a Plex token:

```sh
rimokon library add plex http://<server>:32400
```

- **Jellyfin**: the password is typed without echo, sent to the server only, and never saved. Rimokon keeps the token the server hands back. Each password sign-in has its own device identity, so adding another library keeps your earlier sign-ins working. With `--api-key`, add `--user NAME` to see that user's resume points.
- **Plex**: Rimokon needs a Plex token. In Plex Web, open any movie, pick *Get Info* from its `...` menu, then *View XML*: the address that opens ends in `X-Plex-Token=...`, and that's the token ([Plex's own guide](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/)). Plex calls a token found this way temporary: if the library stops answering (*refused Rimokon's sign-in*), run `rimokon library add plex http://<server>:32400` again with a fresh one. To revoke it, sign the device out under *Authorized Devices* on plex.tv.
- `--name NAME` names the library (it defaults to `jellyfin` or `plex`), so you can add more than one. `rimokon library list` shows them, `rimokon library remove NAME` forgets one and its token. Rimokon tries to end a password sign-in when no other library uses that token. Replacing a library does the same once its new sign-in has been saved. Rimokon says so if it cannot sign the old session out. API keys stay yours to revoke.

`rimokon library search arrival` finds movies and episodes (a show brings its episodes), and `rimokon library recent` lists what was added last.

Copy the whole ID from the first column, including the library name, to replace `<id>`:

```sh
rimokon cast --library <id>
```

To play an episode and the rest of its season, replace `<id>` with that episode's whole ID:

```sh
rimokon cast --folder --library <id>
```

`--json` gives each item's `id`, `src` (what `rimokon cast` and `cast play` take: `library:<name>:<id>`), `title`, `year`, `show`, `season`, `episode`, `duration`, `position` (where you stopped), `subtitles`, `thumb` (a thumbnail Rimokon saved in `~/.cache/rimokon/thumbs`), `added` (when it was added to the server, in Unix seconds) and `stream` (the server's direct-play address, without the token). A query that starts with `-` goes after `--`: `rimokon library search -- -30-`. With `--stdin`, the query is the first line of stdin instead, kept out of the process list (the Linux caster and the Mac app search that way).

When the TV can play the file as it is, it fetches it from the server itself, so seeking is as quick as with a file of your own; anything else, and anything from an `https://` server (TVs' players rarely speak HTTPS) or one added as `localhost`, streams through Rimokon and is converted as for a link. External subtitles come along. Playing an item again resumes where you stopped in Rimokon, or else where the server says you stopped (Rimokon doesn't report your position back to the server). In the Cast window on Linux and the Mac, the switch above the search box picks *This computer* or a library (`l` on Linux), and the search goes to the server. If the caster was running when you updated Rimokon to a version with libraries, run `rimokon cast quit` once, so the new one takes over.

### From your phone

`rimokon web` turns any phone or tablet on your Wi-Fi into a remote, with nothing to install: power, the TV switcher, volume, scenes, the D-pad, play and pause, the app buttons, typing on the TV, YouTube search, links to play (a YouTube video in the TV's YouTube app, any other link cast), what's casting, **Move to…** to [go on watching on another TV](#move-playback-to-another-tv), and the sleep timer, if one runs (with a button to cancel it). It prints a private link (and a QR code, if `qrencode` is installed); open it on the phone and add the page to the home screen. Ctrl+C stops it.

<p align="center">
  <img src="../assets/web-remote.png" width="260" alt="Rimokon's remote on a phone, in pale green: the TV's name and power, what's casting, round arrow keys, the speaker's volume and scenes">
</p>

With YouTube open, tap **Search YouTube** in the playback row to focus the search box. On an LG showing HDMI, tap **Inputs** and pick an input by the name the TV gives it. Rimokon asks for the list when you open it. A change of TV or app closes the picker. If the TV can't identify the app or input, the usual playback keys stay in place.

When you have only a speaker, the phone shows the level and mute controls the speaker reports. With a Sonos, you can also play or pause. A speaker linked to a TV keeps the volume controls while playback stays on the TV. A cast has its own card above the arrows. If it couldn't play, the card says why, with a button to try again, and stays until the next cast starts. In a broadcast it names the TV.

- Only the link opens it: it carries a key, kept in `~/.local/state/rimokon/web-token` (in `~/.local/state/beam` if you had Beam and haven't [renamed the folders](configuration.md#the-new-name-rimokon)). `rimokon web --new-token` makes a new one and signs every phone out, even while `rimokon web` is already running in another terminal: the running server takes the new key on the next request, and the command prints the new link. Open it and add the page to the home screen again.
- It listens on this machine's address on your network, port 8770 (`--port` to change it, `--host` for another address; with `--host 0.0.0.0` it listens on every network and the link uses this machine's address on yours). If ufw is on, allow your network, e.g. `sudo ufw allow from <subnet> to any port 8770 proto tcp` with your actual network subnet. On a Mac, allow `rimokon`'s incoming connections when macOS asks.
- `rimokon -t bedroom web` keeps the page on one TV; otherwise it follows the current TV and can switch.
- Typing and YouTube search need an LG or Android TV; **Search on TV**, which shows the results on the TV itself, an LG TV. A TV over HDMI-CEC gets the D-pad, power, volume and play/pause, without the app buttons.

#### A link for a guest

A guest can have a remote of their own that ends by itself. Leave `rimokon web` running, and in a second terminal on the same computer:

```sh
rimokon web --guest --tv living --expires 3h --max-vol 40
```

It prints the guest's link, once. `rimokon web --guest-list` shows the links there are, by ID, and `rimokon web --guest-revoke ID` ends one now.

The guest gets the arrows, OK and Back, play, pause, stop, rewind and fast-forward, and the volume and mute of that one TV, up to the limit you set. Nothing else: no power, other TVs or speakers, apps, inputs, scenes, typing, search, casting or settings.

- **It ends** at its time, when you end it, when `rimokon web` stops or gets a `--new-token`, and when the TV's settings or pairing change. A page that's still open stops working too.
- **The limit is for the guest's own presses.** A guest can't unmute a TV that's above it either. You can still turn the TV up yourself, and [quiet hours](configuration.md#volume-limits) count as well. A TV that doesn't say how loud it is can't be turned up by a guest; one that never does can only be turned down, and not muted. An Android TV stops short of the limit, [as it does in quiet hours](configuration.md#volume-limits): the first press up needs 10 to spare.
- **It's the TV's own sound**, even when a speaker is linked to the TV.
- **The TV needs an IP address in its settings,** and its pairing. A Google Cast or DLNA TV needs its MAC address there instead, and an Android TV both. `rimokon setup` saves them. A TV over HDMI-CEC can't have a guest.
- **With the arrows, a guest can go wherever the TV's own menus lead.** Use the TV's own locks for what they shouldn't open.
- Anyone who has the link can use it until it ends, and like the rest of `rimokon web` it's plain HTTP, for a network you trust. If you started `rimokon web` with `--host` or `--port`, give these commands the same.

The [v0.12 design reference](design/remote-controls.md#try-the-design) includes a [phone preview](https://rimokon.dev/remote-study.html?platform=phone) with sample devices. It works without your private link.

### From the browser

The **Send to TV** extension, for Firefox and Chrome (and Edge, Brave and other Chromium browsers), sends the page you're on to the TV in a click: a YouTube video, any site yt-dlp plays, or a plain video file. Its button picks the TV and plays now or adds to the queue, and on a YouTube video it can start where you are. Right-click a link or a video for **Send to TV** or **Add to the TV's queue**.

It goes through `rimokon web`, so that must be running, on this computer or another one on the Wi-Fi:

1. Load the extension from the repo's [`extension`](../extension/README.md) folder (it isn't in the add-on stores yet): in Chrome, `chrome://extensions`, **Developer mode**, **Load unpacked**; in Firefox, `about:debugging`, **Load Temporary Add-on**, `extension/manifest.json`.
2. Run `rimokon web` and paste the link it prints into the extension's options page. It checks the link and lists your TVs.

When `rimokon web` isn't running, the extension says so (*start it with `rimokon web`*); after `rimokon web --new-token` it says the pairing was rejected, and you paste the new link. The key stays in the browser's extension storage and goes only to the `rimokon web` you paired, in a header; the page's link goes in the request's body, and `rimokon web` hands it to `cast` on stdin, never on a command line. The extension asks for no access to your sites: only to the tab you click it on, when you click.

**The bookmarklet**, for a browser without the extension: after pairing, the options page shows a **Send to TV** link to drag to the bookmarks bar. Clicking it opens a small window from `rimokon web` with the page and the same choices. It carries no key: open `rimokon web`'s link once in that browser, which signs it in as it does a phone.

Scripts can use the same endpoint, `POST /cast` with the key in the `X-Rimokon-Token` header (or `X-Beam-Token`, as before) and a JSON body `{"url": ..., "mode": "now"|"queue", "tv": NAME, "start": SECONDS}` (or `"all": true` instead of `tv`: every TV at once); [the extension's README](../extension/README.md#the-api-it-uses) has the details. A YouTube link's own `t=` (`t=90`, `t=1m30s`) also works with `rimokon cast`: the video starts there.

### From an AI agent

Rimokon comes with an [agent skill](../skills/rimokon/SKILL.md), so you can ask an AI agent instead of typing: *"put the movie scene on"*, *"bedroom TV to 15"*, *"find the new Veritasium video and play it on the living room TV"*. The skill teaches the agent Rimokon's commands, how to find your TVs, speakers and scenes, and which commands to ask you about first (forgetting a TV, the firewall, the wireless screen). It doesn't give the agent anything new: it runs the same `rimokon` commands you would, on your machine.

Run `rimokon agents install`. It finds the agents you use by their config folders and installs the skill from your copy of Rimokon. It needs no download, TV or setup. You can also name just the agents you want:

```sh
rimokon agents install claude codex
rimokon agents status
rimokon agents remove claude
```

| Name | Where the skill goes |
| --- | --- |
| `claude` (Claude Code) | `~/.claude/skills/rimokon/SKILL.md` |
| `codex`, `gemini`, `opencode` (or `shared`) | One copy in `~/.agents/skills/rimokon/SKILL.md` |

**Removing the shared copy for one removes it for all three.** If you have an older copy in a tool's own folder, Rimokon points it out and leaves it alone. You may see the skill twice.

Without names, Rimokon looks for `~/.claude` and, for the shared copy, `~/.agents/skills`, `~/.codex`, `~/.gemini` or `$XDG_CONFIG_HOME/opencode` (normally `~/.config/opencode`). Naming an agent lets it create that skills folder. If your skills folder is a link to your dotfiles, the output shows the real location. A linked `rimokon` folder or `SKILL.md` stays yours.

`rimokon agents` is the same as `rimokon agents status`. After an upgrade, run `rimokon agents install` again. `rimokon doctor` flags outdated copies. Rimokon checks the file against its installation marker before updating or removing it. It leaves edited and manually installed skills in place. Move your copy aside first if you want the bundled one instead. If Rimokon recognises a skill from before v0.13, it mentions it and leaves it in place.

For Claude Desktop, Cursor and VS Code, `rimokon agents install` prints the [MCP configuration](#any-mcp-app-rimokon-mcp) with the full program path. To see a single example, run `rimokon agents install cursor` (or `claude-desktop` or `vscode`). Copy the server entry into your app's configuration yourself. Rimokon never edits the app's settings.

If you prefer the Claude Code plugin:

```text
/plugin marketplace add eyadsibai/rimokon
/plugin install beam@beam-tv
```

For other agents that read `SKILL.md` files, `npx skills add eyadsibai/rimokon`, or copy the `skills/rimokon` folder into the agent's skills folder: it's in the repo, at `/usr/share/rimokon/skills/rimokon` from the AUR, and at `$(brew --prefix)/share/rimokon/skills/rimokon` from Homebrew. Rimokon itself has to be installed and set up (`rimokon setup`) first.

#### Show a message on an LG TV

`rimokon notify "Dinner is ready"` sends a toast to an LG TV. To send a message on stdin, replace `living` in the example with the TV's exact configured name.

```sh
printf '%s\n' "Your attention is needed" | rimokon -t living notify --stdin
```

The stdin message must be one non-blank line of up to 160 Unicode characters. Rimokon acts when the line ends, even if stdin stays open, and refuses additional input already buffered with the line. Ordinary Unicode spaces, joiners and direction marks are allowed. Control characters, line and paragraph separators, and bidi embeddings, overrides and isolates are refused. The argument form keeps its existing message text, including longer and multi-line messages. For an argument message beginning with an option, put `--` before it. Use fixed text suitable for a shared screen. Never include secrets or file contents. Stdin keeps it out of the process arguments, and Rimokon keeps notification text out of its logs.

The TV must already be paired. If it's off, in standby, has its picture off or can't be reached, the message isn't shown: the command says so, names the command that turns the TV on, and ends with exit code 3. A TV that's fully off can't be told from one that's off the network. With `--wake` the message turns the TV on (below). A TV that does not answer the power-state query can still display a message. Neither form pairs the TV, or turns it on without `--wake`. The stdin form connects only to the exact saved address, without a connection retry or discovery. The ordinary argument form uses the usual LG host resolution, including `LGTV_HOST`, a confirmed address change and the normal connection retry. If webOS has forgotten a saved key, it may display a pairing prompt. Rimokon closes the connection without accepting it and leaves the pairing file untouched. Any other failure exits 1, and an unsupported TV kind or an inexact stdin target exits 2. The stdin form requires the exact configured TV name on the command line (`-t NAME` or `-t =NAME`).

#### Turn the TV on for a message (LG)

`rimokon notify --wake "Dinner is ready"` and `rimokon alert --wake "Dinner is ready"` turn the TV on if it's off, wait until it's ready (up to a minute), and show the message once. If only the picture is off, they turn the picture on. The TV stays on afterwards.

- It works at any hour, as `rimokon on` does. The quiet hours limit the volume, which a message doesn't change.
- The TV must be paired, and turning on needs what `rimokon on` needs: Turn on via Wi-Fi in the TV's settings, and a connection made before while the TV was on.
- If the TV doesn't turn on, the message isn't shown, and the command ends with exit code 3. If you stop the command while it waits, the message isn't shown, but the TV may still turn on.
- Put `--wake` before the message of an alert. To show the text `--wake` itself, put `--` before it.

#### Show an alert with an OK button (LG)

An alert is a small window with an OK button, low on the screen. It stays until someone presses OK, or until the time you give is over. LG decides its size and place.

```sh
rimokon alert "Dinner is ready!"
rimokon alert "العشاء جاهز"
rimokon alert --for 30s "The washing machine is done"
printf '%s\n' "Your attention is needed" | rimokon -t living alert --stdin --for 30s
```

Use the exact configured TV name for a named target. If a scene has the same name, use `-t NAME`. The ordinary form uses the configured default when no TV is named. The stdin form requires an explicit exact name. Both use the saved address and pairing key, refuse a known off screen unless you give `--wake`, and never discover or pair a TV. If the TV has forgotten its key, a pairing prompt may appear. Rimokon closes the connection without accepting it or rewriting keys. The one button only closes the window; it says OK in Arabic for Arabic text or an Arabic message locale. The message must be a non-blank line of up to 160 Unicode characters. Give `--` before a message that begins with a dash.

With `--for`, keep the command running. It closes only its own window when the time is over, and tries to if interrupted. If someone has pressed OK before that, the command still ends well. If the TV disconnects or doesn't confirm the close, the command reports that the alert may still be open. Close it on the TV. Use text suitable for everyone who can see the screen. Send the message on stdin to keep it out of the computer's process list; Rimokon doesn't log it. It works on an LG only; for any other TV the command says so. If the TV is off, has its picture off or can't be reached, the command says so and ends with exit code 3, as `rimokon notify` does. Invalid or missing exact targets and unsupported TV kinds exit 2. Other failures exit 1.

Use `rimokon -t living explain alert --stdin` to inspect the intended alert without reading its text or contacting the TV. The plan remains incomplete until pairing and the screen can be checked. What a real LG does with alerts, and what hasn't been tried yet, is in the [by-hand checks](testing-on-a-real-tv.md#lg-alerts).

#### Any MCP app: `rimokon mcp`

Apps that don't load skills, such as Claude Desktop, Cursor and VS Code, can use Rimokon through MCP instead. `rimokon mcp` is a small MCP server that the app starts itself; you don't run it. It gives the app these tools: `status`, `list_tvs`, `list_speakers`, `power_on`, `power_off`, `volume`, `open_app`, `press_key`, `type_text`, `alert`, `run_scene`, `cast`, `cast_control` (pause, resume, next, prev, stop, status), `youtube_search` and `youtube_play`. `list_tvs` and `list_speakers` take no arguments, and `cast_control` acts on the one cast queue wherever it plays; the alert tool requires an exact named LG TV. Other tools take an optional `tv`, the name of one of your TVs. Each one runs the matching `rimokon` command and checks its arguments first: only your own TVs and scenes, keys from the remote's list, volume 0 to 100, and a video file to cast that exists (or a web link).

Turning a TV off (`power_off`) and running a scene carry MCP's hint that they change things, which apps use to decide when to ask you first; whether yours asks depends on the app and its settings. Turning the TV on, the volume and casting don't carry it. There are no tools for the wireless screen, Developer Mode, setup or the firewall.

Use the full path to `rimokon` (`command -v rimokon` prints it) when the app doesn't start from a terminal, as Claude Desktop and Cursor don't: their `PATH` may not have it.

Claude Desktop, in `claude_desktop_config.json` (Settings > Developer > Edit Config):

```json
{
  "mcpServers": {
    "rimokon": { "command": "/full/path/to/rimokon", "args": ["mcp"] }
  }
}
```

Cursor, in `~/.cursor/mcp.json` (or `.cursor/mcp.json` in a project): the same `mcpServers` block.

VS Code, in `.vscode/mcp.json`:

```json
{
  "servers": {
    "rimokon": { "type": "stdio", "command": "/full/path/to/rimokon", "args": ["mcp"] }
  }
}
```

Claude Code (the skill above does more there, but MCP works too):

```sh
claude mcp add rimokon -- rimokon mcp
```

`rimokon -t bedroom mcp` makes the bedroom TV the default for every tool. The server speaks MCP 2026-07-28, and the earlier versions that start with `initialize` (2024-11-05 to 2025-11-25).

## Everything Rimokon does

`rimokon`, `rimokon --help` and `rimokon help` show the short guide grouped by Everyday, Your TVs and speakers, and More. For full options use `rimokon help <command>` or `rimokon <command> --help` (for example, `rimokon help cast`). `rimokon help all` lists every command, and `rimokon help config` explains the TOML settings. With `--help` or `-h` after it, a command only shows its help and does nothing, `rimokon tv off --help` too. To type the text itself, put `--` before it: `rimokon tv type -- --help`.

| Area | Commands |
|---|---|
| Setting up | `rimokon setup` finds, pairs and names your TVs and speakers; `rimokon tvs`, `rimokon use`, `rimokon link`, `rimokon forget`. `rimokon settings migrate [--print]` converts the settings of v0.10 and older ([conversion guide](configuration.md#upgrading-to-v0110)) |
| Checking | `rimokon version` identifies the installed build. `rimokon doctor` checks the whole setup (tools, config, pairing, each TV and speaker, casting and the firewall, the wireless screen) and says what to fix; it changes nothing |
| The remote | `rimokon on`, `off`, `vol`, `input`, `app`, `close`, `key`, `notify`, `alert`, `play`, `pause`, `stop`, `ff`, `rew`, `type` (and on LG `gridtype`, for Plex's, Prime Video's and Shahid's own letter grid), `open <url>` (the TV's browser), `pair`, `rimokon youtube`, and `rimokon remote`, a full remote in the terminal (with a mouse pointer on LG). `rimokon tv --help` lists what your TV can do. Over HDMI-CEC (Linux): power, volume, keys and `rimokon input`, which switches the TV to this computer |
| App buttons | `rimokon apps` lists your favourite apps (`apps` in config.toml) and which of them the current TV can open ([more](#app-buttons-your-favourites)); `rimokon apps --all` lists the apps on the TV (on Android TV, with network debugging) |
| Casting | `rimokon cast` plays files, folders and links with subtitles, in a queue that resumes, over DLNA or Google Cast; `rimokon cast pause`, `resume`, `next`, `prev`, `seek`, `status`, `stop` and `quit` control it (to cast a file with one of those names, write `./next`). `--to living,bedroom` or `--all` plays one video on several TVs at once ([more](#one-video-on-several-tvs)) |
| Media servers | `rimokon library add jellyfin URL` or `rimokon library add plex URL` once, then `rimokon library search arrival`, `rimokon library recent` and `rimokon cast --library ID` ([more](#from-jellyfin-or-plex)) |
| Sleep timer | `rimokon tv off --in 45m` turns the TV off later (`90s`, `45m`, `1h30m`, or a number of minutes), even after the terminal closes; `rimokon tv off --cancel` stops it ([more](#a-sleep-timer)) |
| Sound | `rimokon vol`, `rimokon mute`: the TV's speaker, or the speaker linked to it (Sonos, HEOS, MusicCast). On an LG TV, after the write is accepted, `rimokon mute` and `rimokon unmute` wait (up to 3 seconds) until the TV says it took the change, so a mute and an unmute straight after it end unmuted; when the TV doesn't say in time, they print `mute sent; the TV hasn't confirmed it yet`. Straight after a wake an LG can refuse the change for a few seconds, and Rimokon tries again; one replaced by a later mute or unmute meanwhile prints `mute superseded by a later mute/unmute` and exits 1. A command that a [volume limit](configuration.md#volume-limits) refuses doesn't stop an earlier mute |
| Seeing the TV | `rimokon shot` saves a screenshot, `rimokon peek` follows the screen in a window (LG, and Android TV with [network debugging](#android-tv-network-debugging-adb)) |
| What's playing | `rimokon tv playing`, `rimokon tv seek` (Android TV with network debugging; on LG, YouTube's position shows in the remote) |
| The wireless screen | `rimokon screen extend` or `mirror`, `rimokon screen off` (Linux, and an LG or Android TV; `rimokon screen setup` checks and pairs; [setup](wireless-screen.md#the-tv-as-a-wireless-screen)) |
| Scenes | `rimokon movie` runs `~/.config/rimokon/scenes/movie`; `rimokon scenes` lists them |
| Media keys | `rimokon mpris` puts the TV in your desktop's media keys and player widget (Linux) |
| Phones | `rimokon web` serves a remote page to phones and tablets on your Wi-Fi ([more](#from-your-phone)) |
| Browsers | The Send to TV extension and bookmarklet send the page you're on to the TV through `rimokon web` ([more](#from-the-browser)) |
| AI agents | Ask Claude Code or another agent to do any of this; [the skill](#from-an-ai-agent) teaches it the commands, and `rimokon mcp` serves them to MCP apps such as Claude Desktop and Cursor |
| Windows | The [remote and caster windows on Linux](omarchy-and-mac.md#the-remote-and-the-caster-on-linux) (`rimokon remote --window`, with Quickshell) and the [Omarchy bar widget](omarchy-and-mac.md#on-the-omarchy-bar) that opens them, in English and Arabic, and the [Mac menu-bar app](omarchy-and-mac.md#on-a-mac-the-menu-bar-app) |

<details>
<summary>Command reference (see <code>rimokon help all</code> for every command)</summary>

```text
rimokon [-t TV] [-s SPEAKER] <command>
                               -t picks a TV and -s a speaker by name for this command
                               -t =NAME or -s =NAME requires the exact configured name
                               (or RIMOKON_TV= / RIMOKON_SPEAKER= in the environment; RIMOKON_SONOS= too)
rimokon <tv> <command>         the same, naming the TV first: rimokon bedroom vol 20 (the start
                               of its name does, when no other TV's starts the same: rimokon bed off)

rimokon version | --version   installed Rimokon version
rimokon setup [ip]             find the TVs and speakers on the network, pair, name and save them
rimokon setup --remote HOST --kind KIND [--name NAME]  pair a TV over a trusted private route
rimokon setup --yes [ip]       accept the LG Developer Mode renewal timer offer
rimokon settings migrate [--print]  convert a plain config from before v0.11.0
rimokon settings move          give the settings, state and cache folders their new name, rimokon
rimokon tvs | speakers         what's set up (* marks the TV commands go to)
rimokon tvs [--json]           machine-readable list; rimokon speakers also accepts --json
rimokon use <tv>               make this the TV commands go to
rimokon link <speaker|none>    send the current TV's volume and mute to this speaker
rimokon forget <tv>            remove a TV, its pairing key and its sleep timer
rimokon discover [--json]      just list the TVs and speakers found on the network
rimokon adapters [--json]      list this computer's HDMI-CEC adapters (Linux)
rimokon status [--json]        TV power/app/volume + speaker volume (--json: for the bar widget)
rimokon status --all [--json]  every configured TV and speaker, without waking or pairing
rimokon doctor [--json]        check the whole setup and say what to fix (changes nothing)
rimokon on | off               turn the TV on (Wake-on-LAN where it needs it) or off
rimokon tv <args>              the remote: on, off, key, app, input, youtube, ... (rimokon tv --help)
rimokon tv off --in <time>     a sleep timer: turn the TV off in 90s, 45m, 1h30m or N minutes,
                               even after the terminal closes (a new one replaces it)
rimokon tv off --cancel        stop the TV's sleep timer
rimokon youtube <url|id>       play a YouTube video on the TV (--stdin: the link on stdin)
rimokon youtube search [--on-tv] <query>
                               search YouTube: one JSON line per video, or with --on-tv, in the
                               TV's own YouTube app, its results filling the screen to pick with
                               the arrows (LG); --stdin takes the search from stdin
rimokon apps [--json] [--refresh]
                               your favourite apps (apps in config.toml) and which of them this TV can open
rimokon apps --all [--json]    the apps on the TV (--json: [{"id", "title"}]; Android TV: with network debugging)
rimokon app [<name|id>] [--params JSON]
                               open an app on the TV (rimokon app netflix); on LG, with no name,
                               list the TV's apps
rimokon close [--home] <app>   close an app; when it was on screen, go back to what was on
                               before rimokon opened it (--home: stay on the Home screen)
rimokon input --json           list the input IDs, labels and what is connected (LG)
rimokon input --exact <id>     switch by the exact input ID (LG)
rimokon input [<n|name>]       list the TV's inputs, or switch to one (rimokon input 2: HDMI 2)
rimokon key <key>...           press remote keys: up, down, left, right, enter, back, home, ...
rimokon key --hold <duration> <key>
                               hold one key on a supported TV
rimokon notify [--wake] <message>
                               show a toast on the TV (LG)
                               -t <tv> notify --stdin reads one line (up to 160 characters)
                               exits 3 if the TV is off or can't be reached (alert too)
                               --wake turns the TV on first, if it's off (alert too)
rimokon alert [--for <duration>] [--wake] <message>
                               a small window with an OK button, low on the screen (LG)
                               --stdin requires an explicit exact TV name
rimokon sonos <command>        Sonos control: volume [N], relative_volume N, mute [on|off],
                               playback; with soco-cli installed, any of its commands too
                               state, play, pause, stop and track also work without it, on the
                               whole group through its coordinator
rimokon vol [N|up|down]        volume: the TV's own, or the speaker linked to it
                               (Sonos, Denon/Marantz HEOS or Yamaha MusicCast)
rimokon mute | unmute          mute or unmute the TV or linked speaker
rimokon remote                 a remote in this terminal: arrows, OK, back, home, volume,
                               typing where the TV takes it, and on LG its pointer (q quits)
rimokon remote --window [--toggle]
                               the remote in a window of its own (Linux, with Quickshell);
                               --toggle closes it when it's open, and --window --check says
                               whether it can open here; with -s NAME it's for a speaker
rimokon pipe                   one connection driven from stdin, for the bar widget: keys,
                               pointer and text in, what changes on the TV out as JSON lines
rimokon cast <file|dir|url>... play videos on the TV, with subtitles, in a queue that resumes
                               (--stdin: one a line on stdin, kept out of rimokon's and cast's
                               command lines; ffprobe and ffmpeg still get a file's path)
rimokon cast --library <id>... play from a Jellyfin or Plex library (ids from rimokon library)
rimokon cast <file|url> --to A,B | --all
                               one video on several TVs at once, or on every TV, of any make;
                               pause, seek, stop then go to all of them, and resync lines them up
rimokon seek <secs|M:SS|H:MM:SS>
                               jump to a point in what's being cast
rimokon videos                 recent videos to cast, as JSON (for the bar widget)
rimokon cast --window          the caster window: library, queue, links (Linux, with
                               Quickshell)
rimokon gui                    the caster window too
rimokon library add <jellyfin|plex> <url>
                               set up a Jellyfin or Plex server to cast from (signs in once)
rimokon library search <query> [--json]
                               find movies and episodes there, to play with rimokon cast --library
rimokon library recent [--json]  what was added last; rimokon library list, remove <name>
rimokon screen [on|off|toggle|extend|mirror|audio|headless|status|pair]
                               an LG or Android TV as a wireless 4K extra screen, or mirroring
                               this one (Sunshine + Moonlight)
rimokon headless [on|off|toggle]
                               toggle just the virtual Hyprland `TV` monitor
rimokon devmode [renew|status|fetch|set <tok>|gui]
                               LG Developer Mode session renewal & webOS Dev Manager
rimokon devmode install moonlight
                               install verified Moonlight over LG Developer Mode SSH
rimokon wait-tv [secs]         wait until the TV answers (default 40s)
rimokon firewall [remove]      let the TV reach this machine for casting (asks for sudo)
                               and for the wireless screen, once it has been used
rimokon <scene>                run ~/.config/rimokon/scenes/<scene> (one rimokon command per line)
rimokon scenes                 list scenes
rimokon mpris                  on Linux, show TV playback and casting as a media player (MPRIS), so
                               media keys and the desktop's player widget control the TV
rimokon palette               search rooms, apps and scenes on Linux (Quickshell)
rimokon palette --json        list local choices without connecting to a device
rimokon palette --run ID [--confirm]
                              recheck a choice and run it; confirm multiple targets
rimokon menu [install|remove]  add a TV submenu to the Omarchy menu (Super+Space)
rimokon web [--port N] [--host ADDR] [--new-token]
                               a remote for phones and tablets on your network: prints a
                               private link (and a QR code with qrencode); Ctrl+C stops it
rimokon web --guest --tv NAME --expires 3h --max-vol 40
                               a link for a guest: one TV, until then, no louder than that
rimokon web --guest-list | --guest-revoke ID
                               the guest links there are; end one now
rimokon help <command>         details and options for one command
rimokon help all               every command, including advanced ones
rimokon help config            the config file
rimokon volume [N|up|down]     alias for rimokon vol
rimokon log COMPONENT LEVEL [--stdin|MESSAGE...]
                               write a log line for external components
rimokon --complete tvs|speakers|libraries|help
                               list candidates for shell completion
rimokon --widget-status        status for the desktop widget
rimokon --sleep-timer status [--json]
                               internal sleep-timer worker interface
rimokon mcp                    an MCP server on stdin/stdout, so AI apps (Claude Desktop,
                               Cursor, VS Code, ...) can control the TV; the app starts it
```

</details>

## The log

Every part of Rimokon writes one log, `~/.local/state/rimokon/beam.log` (under `$XDG_STATE_HOME` when it's set; the same path on a Mac), readable only by you. Past 1 MB it moves to `beam.log.1`, and one older file is kept. Each line is one event:

```text
2026-12-11T15:48:11.120+0300 beam INFO [4242] tv youtube: exit 0 in 3.02s
2026-12-11T15:49:02.513+0300 beam ERROR [4310] tv volume: exit 1 in 4.10s: the TV doesn't answer; is it on?
2026-12-11T15:49:02.400+0300 plugin WARN [2210] rimokon tv volume: exit 1: lgtv: the TV doesn't answer; is it on?
2026-12-11T15:50:10.004+0300 cast INFO [5120] playing (url, 1 of 3)
2026-12-11T15:51:00.871+0300 web INFO [6001] POST /api/key 200 in 0.31s from 192.0.2.50
```

The time, the part of Rimokon (`beam`, `beam-core`, `lgtv`, `samsungtv`, `androidtv` and `cectv` (what an LG, Samsung, Android or HDMI-CEC TV's commands log as), `cast`, `dlna`, `web`, `web-page`, `mcp`, `mpris`, `sonos`, `speaker`, `sleep`, `library`, `plugin`, `mac`, ...), the level, the process and what happened. Each `rimokon` command gets a line as it ends, whoever ran it (you, the bar, a remote, `rimokon web`, an AI app through `rimokon mcp`): its command words, exit code and time, and its last error when it failed. Commands the bar asks every few seconds (`rimokon status`, `rimokon tv status`) get one only when they fail. The tools add their errors, crashes with their tracebacks, and events such as a cast starting or stopping; `rimokon web` adds a line per request (its path without the query) and errors in the page.

| Command | What it does |
|---|---|
| `rimokon logs` | Shows the last 50 lines |
| `rimokon logs -f` | Shows them, and new ones as they come |
| `rimokon logs -n 200 --level WARN` | Shows the last 200 warnings and errors |
| `rimokon logs --component cast` | Shows only the caster's lines |
| `rimokon logs --bundle` | Writes `~/beam-log-<time>.txt` for a bug report, with addresses and names taken out |
| `rimokon logs --bundle --keep-ips` | The same, keeping the IPv4 addresses |
| `rimokon logs --debug-on` | Adds DEBUG lines, until `rimokon logs --debug-off` |
| `RIMOKON_DEBUG=1 rimokon tv ytsearch cats` | Adds DEBUG lines for this one command |

DEBUG lines add detail: yt-dlp's errors, the LG connection's timings, the requests the page polls with. `rimokon logs --debug-on` keeps them on with `debug = true` under `[log]` in your config. A read-only config (one home-manager writes, say) can't be changed this way: it says so, and you set `debug = true` under `[log]` where the config comes from.

**Never in the log:** links, searches, text typed on the TV, file names and paths (of videos, subtitles, screenshots or anything else), library titles, quoted text, anything sent on stdin, pairing keys, tokens (the web link's included), passwords or MAC addresses. How:

- A line is built from Rimokon's own words (a command's words, `tv youtube`, never what followed; a state; a count; the web's method and path) and, where it says why something failed, free text: an error's message, a tool's last line on stderr, what the bar or the Mac app sends.
- Free text always goes through one redactor, the same in the Go core and the Mac app (held to one table of cases in `tests/redact_corpus.json`). It replaces links (percent-encoded ones too) with "the link" and a video's id (`?v=…`, `[youtube] …:`) with "an id"; quoted text (`'…'`, `"…"`, `“…”`, `‘…’`, `«…»`) with the quotes around "…"; paths and file names with "a file"; what follows "no such file", "can't read", "can't open", "no videos in", "has no file for" and the like, up to the next `: `, with "…"; MAC addresses (any form) with "the MAC"; long keys and tokens with "a key"; the value of any `token=` or `token%3D` (a Samsung TV's connection link has its pairing token there), and a token-like value after `token:` (6 or more letters, digits, `_` or `-`, with a digit), with "…"; and, in Go, the TV pairing keys and tokens kept in `~/.config/rimokon/keys/` (a link there to a file elsewhere, as sops-nix and agenix make, is followed) wherever they appear, even next to an escape such as `%22` or `\n`, so a Samsung TV's 8-digit token is "a key" too, while other numbers (sizes, PINs, times) stay. Media-library tokens (`keys/library/`) aren't part of that: `rimokon library` takes them out of its own messages, and the `token=` rule covers them in links. It keeps the text to one line (control characters and Unicode line breaks become spaces) and cuts it at 500 characters.
- Where Rimokon knows a message names a file or a video (a file it can't read, a link it can't play), the log gets fixed words instead ("can't read the file", "the link couldn't be played"); the full message is only in `rimokon cast status`.
- A crash's traceback names code files, lines and functions only (`trace: cast:2296 in main`), never a folder; the error's message is redacted like any other.
- The same line again within a minute is left out, and so is the same crash (its traceback and all), so a failure that repeats every few seconds doesn't fill the log.

IP addresses and TV names are in the log. `rimokon logs --bundle` redacts every line again, writes your home folder as `~`, and replaces your user name, IP addresses, host names and TV and speaker names with `user`, `ip1`, `host1`, `tv1` and so on; `--keep-ips` keeps the IPv4 addresses, which can help with a network problem (IPv6 addresses are always replaced: they can carry the MAC). The caster keeps its detailed log of each stream (ffmpeg, what the TV asked for) in `~/.local/state/cast/daemon.log` as before.
