# Testing Beam on a real TV

Most of Beam can be checked on your own TV by a program, `beam-e2e-real`. It saves the TV's state first, puts it back after each check, and says what passed. This page says how to run it, then lists what only a person can check: what you see and hear, the TV's own prompts, and the apps.

Run these only on a TV and speakers you may change. Other people in the room will see and hear the tests.

## The automated checks

Build the runner from a source checkout. It is a test tool, not part of Beam:

```sh
go -C core build -tags beam_e2e_real -o "$HOME/beam-e2e-real" ./cmd/beam-e2e-real
```

It tests a Beam program you name with its full path, and it must be the program itself, not a script that starts it. Either one you built:

```sh
go -C core build -o "$HOME/beam-under-test" ./cmd/beam
BEAM="$HOME/beam-under-test"
```

or the installed one:

```sh
BEAM="$(readlink -f "$(command -v beam)")"
```

Installed with Nix, that is a wrapper script, which the runner refuses; the program is next to it:

```sh
BEAM="$(readlink -f "$(dirname "$BEAM")/../lib/beam-tv/bin/beam")"
```

First, a dry run. It reads your config.toml, prints which TV it would test and which checks it would run, and contacts nothing:

```sh
BEAM_E2E_GENERIC=1 "$HOME/beam-e2e-real" --dry-run-real-config
```

Then the real run, with the TV on:

```sh
BEAM_E2E_REAL=1 BEAM_E2E_GENERIC=1 BEAM_E2E_BEAM="$BEAM" \
"$HOME/beam-e2e-real"
```

It prints `RUN`, then `PASS`, `FAIL` or `SKIP` (with the reason) for each check, and a summary at the end. After a failed check it puts the TV back and goes on with the next one. It stops early only when it can't put the TV back or the TV stops answering. It exits 1 if any check failed.

What you can add:

| Setting | What it does |
|---|---|
| `BEAM_E2E_HOST=<address>` | The TV to test, by its IP address as saved in your config. Without it, the first LG in your config. |
| `BEAM_E2E_WOL=1` | Lets it turn the TV off and wake it again (Wake-on-LAN), and set a real sleep timer. Needs the TV's MAC saved and an IPv4 address. |
| `BEAM_E2E_SCREENSHOT=1` | Lets it take screenshots of the TV, and run `beam peek`. They stay in its scratch folder, which it removes at the end. |
| `BEAM_E2E_PUBLIC_YOUTUBE=1` | Lets it play a public YouTube video on the TV, and cast one. These reach YouTube over the internet, and play with sound. |
| `BEAM_E2E_4K=1` | Also casts a 4K60 YouTube video, which Beam converts. It is heavy on this computer. Needs `BEAM_E2E_PUBLIC_YOUTUBE=1`. |
| `BEAM_E2E_DEVMODE=1` | Reads LG Developer Mode's time left, without changing it. Needs the TV's Developer Mode token saved (`beam devmode fetch` or `beam devmode set`). |
| `BEAM_E2E_RUN=<pattern>` | Only the checks whose names match, as `go test -run` does: `BEAM_E2E_RUN='cast\|notify'`. The dry run lists the names. |
| `BEAM_E2E_SPEAKER=<name>` | Instead of the TV checks, the Sonos checks, with that saved Sonos. Use it instead of `BEAM_E2E_GENERIC`. Ask whoever owns the speaker first. |

The full run, everything allowed:

```sh
BEAM_E2E_REAL=1 BEAM_E2E_GENERIC=1 BEAM_E2E_WOL=1 \
BEAM_E2E_SCREENSHOT=1 BEAM_E2E_PUBLIC_YOUTUBE=1 BEAM_E2E_4K=1 BEAM_E2E_DEVMODE=1 \
BEAM_E2E_BEAM="$BEAM" \
"$HOME/beam-e2e-real"
```

Its checks: volume, mute, the sleep timer (set for 2 minutes and cancelled, only with `BEAM_E2E_WOL=1` and the TV's MAC saved: if the run stalled, it would turn the TV off), apps, inputs (by number and by id, such as `hdmi_2`), keys, the terminal remote, notices in English and Arabic, `-t` and `beam use`, `beam web`'s token, YouTube search on the TV, that a search given on stdin stays out of the log, casting a file (with seeking) and a link, a queue of two files (`cast next`, `jump 1` and `prev`, with `cast status` following the TV's clock), power off (with `beam status` and `beam tv vol` failing fast, and `beam pipe` saying off) and Wake-on-LAN, volume and mute right after a wake, a cast right after a wake, a public video (`beam youtube` and `beam tv youtube`, with pause and play), a public link cast to its end, the 4K60 conversion, screenshots, `beam peek` with Ctrl-C, and Developer Mode (with its token saved; without it, that check skips). [The runner's guide](../core/cmd/beam-e2e-real/README.md) has the details.

To check `cast status` against the TV's own clock, through starts, pauses and seeks, add `BEAM_E2E_RUN=timing`. It casts a silent test video for about 8 minutes, and runs only when you ask for it like this. Name one part to run just that: `timing_of_starts`, `timing_of_pauses`, `timing_of_quick_pauses`, `timing_of_seeks` or `timing_of_seeks_then_pauses`. (`timing_of_seeks` alone runs that last one too.)

The YouTube searches (`nature documentary`, and a made-up word such as `zqx123456789`) go into the TV's YouTube search history. The Arabic notice and the screenshot checks prove Beam sent them, not that they look right: see below.

## By hand

These need a person. For each: the command, what you should see or hear, and how to put things back. Note the volume first (`beam vol`) so you can set it back.

When testing a v0.12 panel, Remote or Cast implementation, also run the [design acceptance checks](design/remote-controls.md#acceptance-checks). Record the device that actually responded, including which speaker changed volume.

### LG alerts

Hardware acceptance for #771 is pending. Run these only with the viewer's permission and with an already paired LG. The simulator uses the published SSAP notification endpoints and the label-only button form illustrated in [LGWebOSRemote](https://github.com/klattimer/LGWebOSRemote/blob/master/LGTV/remote.py). Verify that this webOS version accepts that form with no action fields. Record the model and webOS version, results and any refused payload fields, with private text omitted.

| Do | You should see or hear | Put back |
|---|---|---|
| While a video plays, `beam -t living alert --title "Kitchen" "Dinner is ready"` | A centred alert, title and message visible, exactly one OK button, playback and sound continuing | Press OK on the TV |
| `beam -t living alert --title "Kitchen" --for 10s "العشاء جاهز ١٢٣"` | Right-to-left text, digits and Arabic OK label. Only this alert closes after 10 seconds. No extra button or app action. | Dismiss with OK if it stays open |
| Send a 160-character example and a long title (within 160 characters) | Record whether the TV rejects, truncates or wraps the text. Verify the actual usable title/message limit. | Press OK |
| Show an untimed alert, then a second timed alert if the TV allows several | Expiry removes only the second alert, never dismisses the first or changes the app | Press OK on remaining alerts |
| Start a timed alert, interrupt it with Ctrl-C | It closes its own alert or reports that it may still be open | Press OK if still open |
| With the panel already off, try an alert | A refusal, no wake or new pairing | Restore the original panel state |
| Dismiss a timed alert before expiry, with another open if supported | Record the actual later close reply for that ID and the CLI exit code. Only the timed alert must be dismissed. Verify that a genuine already-dismissed response succeeds and unrelated close refusals still fail. | Dismiss any remaining alert |

The simulator's explicit early-dismissal response has `returnValue: false`, `errorCode: -1`, `errorText: "Alert already dismissed"` and the same `alertId`. This response belongs to the simulator. The commercial LG SSAP response remains unverified. The [webOS OSE close-alert reference](https://www.webosose.org/docs/reference/ls2-api/com-webos-notification/#closealert) does not establish the commercial TV's early-dismissal error. Record evidence before adapting the recognition rule. A generic unknown-ID or permission error is insufficient.

Replace `living` with the exact configured LG name. Check the log for private message or title contents after these synthetic tests.

### Picture and sound

| Do | You should see or hear | Put back |
|---|---|---|
| `beam cast <a video of yours>` | It plays smoothly, the whole picture fits, and the sound matches the lips | `beam cast stop`: the app from before comes back |
| `beam cast 'https://www.youtube.com/watch?v=LXb3EKWsInQ'` (4K60) | Smooth motion, no stutter, colours as on YouTube; `beam cast status` counts up | `beam cast stop` |
| `beam vol up`, then `beam vol down` | The TV's volume bar, and the sound one step louder, then back | `beam vol <what it was>` |
| `beam notify 'تجربة بيم ١٢٣'` | The notice reads right to left, with the digits ١٢٣, and no boxes | Nothing: it goes by itself |
| `beam key right right`, on the Home screen | The focus moves two places right | `beam key left left` |
| With Netflix, then an HDMI input, on screen: `beam vol up`, `beam vol down`, `beam mute`, `beam unmute` | Each works there too: the volume bar, then the sound goes and comes back | `beam vol <what it was>` |
| `beam shot` | A picture in `~/Pictures` that matches the TV's screen | Delete the picture |
| Play something in Netflix, then `beam shot` | The picture is black: the TV hides protected video | Delete the picture; `beam tv close netflix` |
| `beam peek 2; echo went-on` | A window with the TV's screen, a new picture every 2 seconds. Ctrl-C closes it, and `went-on` isn't printed | Nothing |
| Open a search box on the TV (YouTube's, say), then `echo hello \| beam type --stdin` | `hello` in the box; `beam logs -n 5` doesn't show it | `beam key back` |

### Power, apps and inputs

| Do | You should see | Put back |
|---|---|---|
| Turn Quick Start+ on in the TV's settings (under General; where depends on the model). Run the automated power checks: `BEAM_E2E_RUN='power_\|after_wake'` with `BEAM_E2E_WOL=1`. Then turn Quick Start+ off and run them again | They pass both ways. With Quick Start+ on, the TV wakes in a few seconds; with it off, it takes longer | Set Quick Start+ back as it was |
| `beam tv app netflix`, then `beam tv close netflix` | Netflix opens (it may play a trailer, with sound), then the app from before comes back | Nothing |
| Rename an input on the TV (in its list of inputs) to a name with another input's id in it, such as `my hdmi_2 box` for HDMI 3. Then `beam tv input hdmi_2`, then `beam tv input box` | `hdmi_2` goes to HDMI 2, not to the renamed input: an exact id wins over a name that contains it. `box` goes to the renamed one | Rename it back; `beam tv input <the one before>` |
| With `beam tv pipe` running in a terminal, press volume up, then mute, on the TV's own remote | The TV's volume bar. The pipe prints a line at once for each press, such as `{"volume": 13, "muted": false}` and then `{"volume": 13, "muted": true}`. With the bar's remote open, its volume follows at once, unless a speaker is linked: then the bar keeps showing the speaker's. `beam status` shows the new volume and muted | Unmute and set the volume back with the TV's remote; Ctrl-C ends the pipe |

### The remote and the pointer

On an LG TV. `beam remote` runs in a terminal (`q` quits); the bar's remote is `omarchy-shell eyad.beam remote`.

| Do | You should see or feel | Put back |
|---|---|---|
| `beam remote`: move the mouse over it, click, and scroll | The TV's pointer follows smoothly; a click selects what's under it; scrolling scrolls the list on screen | `q` |
| `beam remote`, then leave it alone for more than a minute; then the arrows and OK | They work at once, with no reconnecting: the remote keeps the connection alive | `q` |
| Open YouTube's search box on the TV, then `printf 'key RIGHT\ntext abc\nkey ENTER\nmove 40 0\nclick\n' \| beam tv pipe` | In this order: the focus moves right, `abc` is typed, Enter, then the pointer moves right and clicks | `beam tv close youtube` |
| In the bar's remote, with no text box open on the TV, type a few letters in its box, then press an arrow | The arrow may wait up to about 10 s; then the remote reconnects by itself within about 3 s, and keys work again | Nothing |
| In Plex's or Prime Video's search: `beam tv gridtype --replace "star"` | The box is cleared, then `star` is typed on the app's letter grid | `beam tv close <the app>` |
| The same, and press Home on the TV's remote while it types | The typing stops, and Beam says so | `beam tv close <the app>` |
| Play a YouTube video, open the bar's remote and drag its seek bar back and forth quickly, then let go | The TV ends where you let go | `beam tv close youtube` |
| With the bar's remote open: `beam tv screen off`, then `beam tv screen on` | The remote's pointer and keys work again within a few seconds | Nothing |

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
| `beam screen extend` | Moonlight opens straight into the stream. The TV is an extra screen: a window dragged there shows on the TV, and the mouse moves smoothly. `beam screen status` says `extra screen TV, streaming` | `beam screen off` |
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
