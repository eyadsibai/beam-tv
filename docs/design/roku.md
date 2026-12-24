# Roku: the plan for `rokutv`

> Rimokon was called Beam when this was written, and the old name is kept here.

> This proposal predates the completed Go redesign and v0.11.0 TOML configuration. For a future implementation, use the current [driver guide](../../core/DRIVERS.md) and [TOML schema](../configuration.md); the protocol and simulator contract below remain historical design material.

Roku support is [#13](https://github.com/eyadsibai/beam-tv/issues/13). Under the Go plan ([#81](https://github.com/eyadsibai/beam-tv/issues/81), [dependency-audit.md](../dependency-audit.md#44-migration-order)), new TV kinds go straight into `beam-core`, so there is never a Python `rokutv`. The order is:

1. **Groundwork (done):** a simulator, [core/internal/sim/roku](../../core/internal/sim/roku/sim.go), and the contract below, [The contract](#the-contract). It was `tests/contract/test_roku.py`, which skipped while there was no `rokutv` and so was removed; its cases are kept here.
2. **The Go port:** `core/internal/roku`, with `rokutv` as one more name of `beam-core`. It's done when a Go contract suite, `core/internal/contract/roku`, holds every case of [The contract](#the-contract) against the simulator.
3. **Beam around it:** the `roku` kind in `tvcommon.py` and `beam`, discovery and `beam setup`, the app IDs in `core/internal/shared/apps`, completions, the bar remote and the Mac app, and the docs, skill and website.

## The protocol

Roku's [External Control Protocol](https://developer.roku.com/docs/developer-program/dev-tools/external-control-api.md) (ECP) is plain HTTP on port 8060. It has no pairing and no keys, and it needs nothing beyond Go's standard library.

| What | ECP |
|---|---|
| Find it | SSDP `M-SEARCH` with `ST: roku:ecp`. The answer's `LOCATION` is `http://<ip>:8060/` and its `USN` is `uuid:roku:ecp:<serial>` |
| Who and what it is | `GET /query/device-info`: `user-device-name`, `model-name`, `is-tv`, `is-stick`, `power-mode`, `wifi-mac` and `ethernet-mac` |
| What's on screen | `GET /query/active-app`: `<app>Roku</app>` with no `id` on the home screen; `tvinput.hdmi1`, `tvinput.dtv` and so on for a TV's inputs |
| What's playing | `GET /query/media-player`: `state` is `play`, `pause`, `close` and so on, with a position and duration in ms. It gives no title |
| Apps | `GET /query/apps` (a TV's inputs are listed as `type="tvin"`), `GET /query/icon/<id>`, `POST /launch/<id>[?contentId=&mediaType=]` |
| Keys | `POST /keypress/<key>`, `/keydown/<key>`, `/keyup/<key>`. Text is `Lit_<char>`, URL-encoded |

## The command

`rokutv` takes the same verbs as an Android TV does under `beam tv`, so `beam tv …`, the remotes and `beam status` work unchanged. `beam` picks it with one more line, `roku) TV=rokutv ;;`.

| Command | What it does over ECP | Used by |
|---|---|---|
| `rokutv find [--json]` | SSDP `roku:ecp`, then `device-info` for each answer | `beam setup` (through `beam-core discover`) |
| `rokutv status` | `device-info` and `active-app`. It prints `tv:` (name and model), `power:` (`on`, or `standby` for `DisplayOff` and the rest), `app:` (the app ID) and `input:` on a TV showing an input. There's no `volume:` line, because Roku can't report its volume | `beam status [--json]`, the bar, the Mac app |
| `rokutv on` / `off` | `keypress/PowerOn` / `PowerOff`, never the `Power` toggle. On a stick, `off` is an error and `on` does nothing. A TV in deep sleep doesn't answer, so `on` falls back to Wake-on-LAN to the saved `mac=` | `beam tv on/off`, the sleep timer, `cast` |
| `rokutv vol up` / `down` | `VolumeUp` / `VolumeDown`, one step each. `vol N` is refused with a hint to use up and down, because Roku has no volume level | `beam vol up/down` |
| `rokutv mute` / `unmute` | `mute` sends `VolumeMute`, which is a toggle. `unmute` sends `VolumeUp` then `VolumeDown`, which unmutes whatever the state was | `beam mute/unmute` |
| `rokutv play` / `pause` / `ff` / `rew` | `Play` only when `media-player` shows that it's needed (Play is a toggle); `Fwd`, `Rev` | the remotes, MPRIS |
| `rokutv input <1-4\|tuner\|av>` | `InputHDMI<n>`, `InputTuner`, `InputAV1`. Only on a TV | `beam tv input` |
| `rokutv apps [--json]` | `query/apps` without the `tvin` entries | `beam apps`, the app buttons |
| `rokutv app <name\|id>` | Matches an exact name, then a prefix, then an ID, against the TV's own list (so any installed channel works), then `launch/<id>` | `beam tv app` |
| `rokutv youtube <url\|id>` | `launch/837?contentId=<video id>&mediaType=live` (`youtube.ParseID`) | `beam tv youtube`, the MCP server |
| `rokutv key <KEY>...` | Beam's shared key names (`UP`, `OK`, `BACK`, `HOME`, `VOLUMEUP`, …) mapped to Roku's (`Up`, `Select`, …), or Roku's own names. Every key is checked before any is sent | `beam tv key`, the remotes |
| `rokutv type [--enter] <text>` | One `Lit_<char>` per character, then `Enter` | `beam tv type`, the remotes |
| `rokutv remote`, `rokutv pipe` | The terminal remote, and the bar's stdin protocol (`key`, `text`, `enter`, `del`, `wake`). `keydown`/`keyup` give held arrows | the Omarchy remote |
| `rokutv host` | The address | `cast`, `tv-screen` |
| `rokutv cast <file>` | Not offered, because Roku isn't a DLNA renderer. `beam cast` says so | |

Errors go to stderr as `rokutv: …` and exit with 1, and usage errors exit with 2, as in `dlna`. A 403 names the setting to change: *Settings > System > Advanced system settings > Control by mobile apps*.

## Config, discovery and setup

- **Config:** `BEAM_TV_<name>="roku <ip> [mac=…] [port=8060]"`. `port=` exists for the simulator and the contract tests. No key file is needed. `tvcommon.TV_KINDS` gets `"roku": "roku"`, and `ROKUTV_HOST` overrides the address, like `SAMSUNGTV_HOST`.
- **Discovery:** `shared/discover` adds `roku:ecp` to `searchTargets`. Any answer with that ST, or with a `Server: Roku/…` header, is classified `roku` and named from `device-info`. A Roku isn't offered for casting (`can_cast` is false) but is offered for control (`can_control` is true).
- **Setup:** there's no pairing. `beam setup` saves the line, then runs `rokutv status`, which saves the MAC for Wake-on-LAN. If the Roku answers 403, setup still saves it, but says which setting to change and how to check again (`beam -t <name> tv status`).

## Testing

- `core/internal/sim/roku` checks the simulator itself on 127.0.0.1 in the ordinary Go test suite. Its parity tests preserve the recorded responses from the former Python simulator.
- The contract below becomes `core/internal/contract/roku` with the port, on the Go simulator, every case kept. It pins behaviour first; the messages get pinned byte for byte once the Go wording settles.
- `tests/emulator/test_roku_sim.py` (in the tvs job) covers multicast discovery in `scripts/tv-emulator`'s network, with the simulator at 192.0.2.40. `rokutv find` and `beam setup` against it are added there with the port.

## The contract

What `rokutv` must do, each case run against the simulator on 127.0.0.1 in a scratch home whose only TV is `BEAM_TV_living="roku 127.0.0.1 port=<the simulator's port>"`. Each checks the exit code, the lines `beam` reads (status's `power:` and `app:`), and above all what the simulator received. Before each, the simulator is reset to a TV, powered on (`PowerOn`), control `enabled`, on the home screen, no text typed, not muted, volume 20, no screensaver, its own app list and name, and `limited_allow` of `/` and `/query/device-info`. A refusal is: a non-zero exit, nothing on stdout, and a reason on stderr that begins `rokutv: `. The names below: YouTube is app `837`, the video is `dQw4w9WgXcQ`, and a YouTube launch's `mediaType` is one of `season`, `episode`, `movie`, `shortFormVideo`, `tvSpecial`, `special`, `live`, `series`.

**The basics**
- `rokutv host` prints `127.0.0.1\n`.
- `rokutv --help` lists, in its usage lines (`  rokutv <words>  <description>`), each of `find`, `status`, `on`, `off`, `vol`, `mute`, `unmute`, `play`, `pause`, `input`, `apps`, `app`, `youtube`, `key`, `type` and `host`, and sends the simulator nothing.
- An unknown command (`rokutv frobnicate`) exits 2 and sends nothing.

**Status**
- On a TV showing app `12`: `tv:` contains `Living Room Roku TV`, `power:` is `on`, `app:` is `12` (the ID: Beam's app table names it). Showing `tvinput.hdmi3`: `input:` is `HDMI 3`.
- In standby (`DisplayOff`), `power:` is `standby` (Beam reads it as off), whatever the exit code.
- On a stick: `tv:` contains `Roku Streaming Stick 4K`, `power:` is `on`, and there's no `input:` line and no `volume:` line (Roku can't say its volume, so no made-up number).
- On the home screen, `app:` is empty or `home`.

**Power**
- `off` leaves the simulator in `DisplayOff` and sends `PowerOff`, never the `Power` toggle (it would turn an off TV on); `on` then leaves it in `PowerOn`, its last key `PowerOn`.
- A stick: `off` is refused and sends no key; `on` succeeds and sends no key (it's always on).

**Keys**
- `key up DOWN left right ok back home` sends `Up Down Left Right Select Back Home`; `key enter select info InstantReplay search backspace` sends `Select Select Info InstantReplay Search Backspace` (Beam's names, either case, and Roku's own).
- `key up nosuchkey` is refused and sends nothing: every key is checked before any is sent.
- `ff` then `rew` send `Fwd`, `Rev`.
- Play is a toggle, so it's sent only when needed: with YouTube playing a video, `pause` pauses it, a second `pause` leaves it paused, `play` plays it, and the keys sent are just `Play Play`.

**Volume**
- `vol up`, `vol down`, `vol down` send `VolumeUp VolumeDown VolumeDown`, leaving 19. `mute` mutes; `unmute` unmutes; a second `unmute` leaves it unmuted (`VolumeMute` alone is a toggle).
- `vol 30` is refused, its message mentions `up` (what does work), and no key is sent.

**Inputs**
- On a TV, `input 2` shows `tvinput.hdmi2` and `input tuner` shows `tvinput.dtv`, sending `InputHDMI2 InputTuner`; `input 9` is refused.
- A stick has none: `input 1` is refused and sends no key.

**Apps**
- `apps` lists Netflix, YouTube, Prime Video and Disney Plus; `apps --json` has `{"id": "837", "name": "YouTube"}` among its apps (by id and name) and no `tvinput.hdmi1` (inputs are `input`'s).
- `app` matches an exact name, then a prefix, then an ID: `netflix` launches `12`, `Prime Video` `13`, `disney` `291097`, `13535` `13535`, each then the app on screen.
- `app nosuchapp` is refused and launches nothing.
- An app only the Roku's list has (`{"id": "555", "name": "Test Channel"}`): `app "test channel"` launches `555`.
- `youtube` with `https://youtu.be/<video>`, `https://www.youtube.com/watch?v=<video>&t=42` or the bare ID launches `837` with `contentId` the video and a `mediaType` from the list above; `youtube https://example.com/not-a-video` is refused and launches nothing.

**Typing**
- `type "hé llo&1"` leaves the simulator's text `hé llo&1`, every key sent a `Lit_` one; `type --enter x` ends with `Lit_x`, `Enter`.

**Refusals**
- With control `limited`, `key home`, `app netflix`, `youtube <video>` and `type x` are each refused naming *Control by mobile apps*, and no key or launch reaches the simulator.
- With control `disabled`, `status`, `off` and `key home` are each refused naming *Control by mobile apps*.
- With nothing at the port (one bound and not listening), `status` is refused and its message names `127.0.0.1`.

## Open questions (for a real Roku)

- **Control by mobile apps:** what exactly each setting (Enabled, Permissive, Default, Limited, Disabled, depending on the Roku OS version) lets through. The simulator lets device-info through in `limited` and refuses everything in `disabled`, and the `limited_allow` knob changes that. A real Roku decides how much `status` can show when it's limited.
- **YouTube's `mediaType`:** `live`, `movie` and `shortFormVideo` are all seen in the wild. The contract accepts any documented value.
- **Power:** whether `PowerOn` is accepted on every Roku TV, whether a key or a launch wakes a TV in `DisplayOff`, and how Wake-on-LAN behaves with Fast TV start off.
- **Volume on a stick:** a stick sends volume to the TV over HDMI-CEC or its remote's IR, so `VolumeUp` over ECP may do nothing on some setups.
