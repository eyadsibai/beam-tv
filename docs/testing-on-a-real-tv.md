# Testing Beam on a real TV

Most of Beam can be checked on your own TV by a program, `beam-e2e-real`. It saves the TV's state first, puts it back after each check, and says what passed. This page says how to run it, then lists what only a person can check: what you see and hear, the TV's own prompts, and the apps.

Run these only on a TV and speakers you may change. Other people in the room will see and hear the tests.

## The automated checks

Build the runner from a source checkout. It is a test tool, not part of Beam:

```sh
go -C core build -tags beam_e2e_real -o "$HOME/beam-e2e-real" ./cmd/beam-e2e-real
```

It tests a Beam program you name with its full path: the installed one, or one you built with `go -C core build -o "$HOME/beam-under-test" ./cmd/beam`.

First, a dry run. It reads your config, prints which TV it would test and which checks it would run, and contacts nothing:

```sh
BEAM_E2E_GENERIC=1 "$HOME/beam-e2e-real" --dry-run-real-config
```

Then the real run, with the TV on:

```sh
BEAM_E2E_REAL=1 BEAM_E2E_GENERIC=1 \
BEAM_E2E_BEAM="$(readlink -f "$(command -v beam)")" \
"$HOME/beam-e2e-real"
```

It prints `RUN`, then `PASS`, `FAIL` or `SKIP` (with the reason) for each check, and a summary at the end. After a failed check it puts the TV back and goes on with the next one. It stops early only when it can't put the TV back or the TV stops answering. It exits 1 if any check failed.

What you can add:

| Setting | What it does |
|---|---|
| `BEAM_E2E_HOST=<address>` | The TV to test, by its IP address as saved in your config. Without it, the first LG in your config. |
| `BEAM_E2E_WOL=1` | Lets it turn the TV off and wake it again (Wake-on-LAN). Needs the TV's MAC saved and an IPv4 address. |
| `BEAM_E2E_SCREENSHOT=1` | Lets it take screenshots of the TV, and run `beam peek`. They stay in its scratch folder, which it removes at the end. |
| `BEAM_E2E_PUBLIC_YOUTUBE=1` | Lets it play a public YouTube video on the TV, and cast one. These reach YouTube over the internet, and play with sound. |
| `BEAM_E2E_4K=1` | Also casts a 4K60 YouTube video, which Beam converts. It is heavy on this computer. Needs `BEAM_E2E_PUBLIC_YOUTUBE=1`. |
| `BEAM_E2E_DEVMODE=1` | Reads LG Developer Mode's time left, without changing it. |
| `BEAM_E2E_RUN=<pattern>` | Only the checks whose names match, as `go test -run` does: `BEAM_E2E_RUN='cast|notify'`. The dry run lists the names. |
| `BEAM_E2E_SPEAKER=<name>` | Instead of the TV checks, the Sonos checks, with that saved Sonos. Use it instead of `BEAM_E2E_GENERIC`. Ask whoever owns the speaker first. |

The full run, everything allowed:

```sh
BEAM_E2E_REAL=1 BEAM_E2E_GENERIC=1 BEAM_E2E_WOL=1 \
BEAM_E2E_SCREENSHOT=1 BEAM_E2E_PUBLIC_YOUTUBE=1 BEAM_E2E_4K=1 \
BEAM_E2E_BEAM="$(readlink -f "$(command -v beam)")" \
"$HOME/beam-e2e-real"
```

Its checks: volume, mute, the sleep timer (set for 2 minutes and cancelled), apps, inputs, keys, the terminal remote, notices in English and Arabic, `-t` and `beam use`, `beam web`'s token, YouTube search on the TV, that a search given on stdin stays out of the log, casting a file (with seeking) and a link, power off and Wake-on-LAN, a cast right after a wake, a public video (with pause and play), a public link cast to its end, the 4K60 conversion, screenshots, `beam peek` with Ctrl-C, and Developer Mode. [The runner's guide](../core/cmd/beam-e2e-real/README.md) has the details.

The YouTube searches (`nature documentary`, and a made-up word such as `zqx123456789`) go into the TV's YouTube search history. The Arabic notice and the screenshot checks prove Beam sent them, not that they look right: see below.

## By hand

These need a person. For each: the command, what you should see or hear, and how to put things back. Note the volume first (`beam vol`) so you can set it back.

### Picture and sound

| Do | You should see or hear | Put back |
|---|---|---|
| `beam cast <a video of yours>` | It plays smoothly, the whole picture fits, and the sound matches the lips | `beam cast stop`: the app from before comes back |
| `beam cast 'https://www.youtube.com/watch?v=LXb3EKWsInQ'` (4K60) | Smooth motion, no stutter, colours as on YouTube; `beam cast status` counts up | `beam cast stop` |
| `beam vol up`, then `beam vol down` | The TV's volume bar, and the sound one step louder, then back | `beam vol <what it was>` |
| `beam notify 'تجربة بيم ١٢٣'` | The notice reads right to left, with the digits ١٢٣, and no boxes | Nothing: it goes by itself |
| `beam key right right`, on the Home screen | The focus moves two places right | `beam key left left` |
| `beam peek 1` | A window with the TV's screen, a new picture every second | Ctrl-C: the window closes and the prompt comes back |
| Open a search box on the TV (YouTube's, say), then `echo hello | beam type --stdin` | `hello` in the box; `beam logs -n 5` doesn't show it | `beam key back` |

### The TV's own prompts

| Do | You should see | Put back |
|---|---|---|
| `beam pair` | The TV asks to allow the connection; accept it with the TV's remote, and Beam says it paired | Nothing: the new pairing replaces the old one |
| `beam screen pair` | Moonlight opens on the TV; pick this computer, and the TV shows a PIN; type it where Beam asks, and Beam says it paired | Press Home on the TV's remote |

### The Omarchy bar and the remote

| Do | You should see or feel | Put back |
|---|---|---|
| Click the Beam widget on the bar | The panel shows the TV's power, app and volume as the TV has them, within a second or two | Click again to close it |
| `omarchy-shell eyad.beam remote` | The remote opens. The touchpad moves the TV's pointer smoothly and right away; the arrows, OK, Back and Home work; volume changes the TV's | Close the remote |
| Type in the remote's box while a search box is open on the TV | The letters appear on the TV as you type | `beam key back` |
| The keyboard's play/pause key while casting | The cast pauses, then plays | `beam cast stop` |
| *Setup > Region > Language*: Arabic | The panel and the remote lay out right to left; the touchpad and arrows still move the way the TV does | Set the language back |

### The Mac app

| Do | You should see | Put back |
|---|---|---|
| Click Beam in the menu bar | The TV's power, volume and scenes, and the TV picker | Click again |
| Power, then power again | The TV turns off, then on | Leave it as it was |
| `open beam://remote` | The Remote window; the D-pad and touchpad move things on the TV | Close the window |
| `open beam://cast`, play one of your videos | It plays on the TV; now playing and the queue show it | Stop it in the window, or `beam cast stop` |

### The wireless screen

Linux only, with an LG or Android TV. [The wireless screen guide](wireless-screen.md) has the setup.

| Do | You should see or hear | Put back |
|---|---|---|
| `beam screen setup` | Each check says it's fine or what to do. It changes nothing without your yes | Nothing |
| `beam screen on` | Moonlight opens straight into the stream. The TV is an extra screen: a window dragged there shows on the TV, and the mouse moves smoothly. `beam screen status` says `extra screen TV, streaming` | `beam screen off` |
| `beam screen mirror` | The TV shows this computer's screen. `beam screen status` says `mirroring ...` | `beam screen extend` |
| `beam screen audio tv`, then `beam screen audio local` | The sound moves to the TV, then back to this computer | `beam screen audio local` |
| `beam screen off` | The stream ends, the extra screen goes, the sound comes back here, and the TV shows what it did before | Nothing |
| `beam screen on`, then Ctrl-C while it starts | It says what it's putting back, and the desktop is as it was | `beam screen off` if anything is left |

### A soundbar or a Sonos with a TV

Ask whoever owns the speaker first: these change its volume, and turning the TV off and on can switch a soundbar too. The automated Sonos checks are `BEAM_E2E_SPEAKER=<name>` above.

| Do | You should hear | Put back |
|---|---|---|
| With the speaker linked (`beam link <speaker>`), `beam vol up`, then `beam vol down` | The speaker gets one step louder, then back; the TV's own volume doesn't change | `beam vol <what it was>` |
| `beam mute`, then `beam unmute` | The speaker goes quiet, then plays again | `beam unmute` |
| A soundbar on HDMI: `beam off`, wait, then `beam on` | The soundbar goes off with the TV and comes back with it | `beam on` |

If anything here doesn't work, `beam logs` says what Beam did, and [Troubleshooting](troubleshooting.md) has fixes.
