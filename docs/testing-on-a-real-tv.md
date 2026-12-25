# Testing Rimokon on a real TV

Most of Rimokon can be checked on your own TV by a program, `rimokon-e2e-real`. It saves the TV's state first, puts it back after each check, and says what passed. This page says how to run it, then lists what only a person can check: what you see and hear, the TV's own prompts, and the apps.

Run these only on a TV and speakers you may change. Other people in the room will see and hear the tests.

## The automated checks

Build the runner from a source checkout. It is a test tool, not part of Rimokon:

```sh
go -C core build -tags rimokon_e2e_real -o "$HOME/rimokon-e2e-real" ./cmd/rimokon-e2e-real
```

It tests a Rimokon program you name with its full path, and it must be the program itself, not a script that starts it. Either one you built:

```sh
go -C core build -o "$HOME/rimokon-under-test" ./cmd/rimokon
RIMOKON="$HOME/rimokon-under-test"
```

or the installed one:

```sh
RIMOKON="$(readlink -f "$(command -v rimokon)")"
```

Installed with Nix, that is a wrapper script, which the runner refuses; the program is next to it:

```sh
RIMOKON="$(readlink -f "$(dirname "$RIMOKON")/../lib/rimokon/bin/rimokon")"
```

First, a dry run. It reads your config.toml, prints which TV it would test and which checks it would run, and contacts nothing:

```sh
RIMOKON_E2E_GENERIC=1 "$HOME/rimokon-e2e-real" --dry-run-real-config
```

Then the real run, with the TV on:

```sh
RIMOKON_E2E_REAL=1 RIMOKON_E2E_GENERIC=1 RIMOKON_E2E_BEAM="$RIMOKON" \
"$HOME/rimokon-e2e-real"
```

It prints `RUN`, then `PASS`, `FAIL` or `SKIP` (with the reason) for each check, and a summary at the end. After a failed check it puts the TV back and goes on with the next one. It stops early only when it can't put the TV back or the TV stops answering. It exits 1 if any check failed.

What you can add:

| Setting | What it does |
|---|---|
| `RIMOKON_E2E_HOST=<address>` | The TV to test, by its IP address as saved in your config. Without it, the first LG in your config. |
| `RIMOKON_E2E_WOL=1` | Lets it turn the TV off and wake it again (Wake-on-LAN), and set a real sleep timer. Needs the TV's MAC saved and an IPv4 address. |
| `RIMOKON_E2E_SCREENSHOT=1` | Lets it take screenshots of the TV, and run `rimokon peek`. They stay in its scratch folder, which it removes at the end. |
| `RIMOKON_E2E_NETFLIX_MOVIE` | Only with `RIMOKON_E2E_GENERIC=1` and `RIMOKON_E2E_RUN='^netflix_movie$'`. Give the public numeric ID from the chosen film's title page. It opens Netflix, may start playback and affect viewing history. Check the title **by eye** as described [below](#saved-shows-on-lg). |
| `RIMOKON_E2E_PUBLIC_YOUTUBE=1` | Lets it play a public YouTube video on the TV, and cast one. These reach YouTube over the internet, and play with sound. |
| `RIMOKON_E2E_4K=1` | Also casts a 4K60 YouTube video, which Rimokon converts. It is heavy on this computer. Needs `RIMOKON_E2E_PUBLIC_YOUTUBE=1`. |
| `RIMOKON_E2E_DEVMODE=1` | Reads LG Developer Mode's time left, without changing it. Needs the TV's Developer Mode token saved (`rimokon devmode fetch` or `rimokon devmode set`). |
| `RIMOKON_E2E_RUN=<pattern>` | Only the checks whose names match, as `go test -run` does: `RIMOKON_E2E_RUN='cast\|notify'`. The dry run lists the names. |
| `RIMOKON_E2E_SPEAKER=<name>` | Instead of the TV checks, the Sonos checks, with that saved Sonos. Use it instead of `RIMOKON_E2E_GENERIC`. Ask whoever owns the speaker first. |

The full run, everything allowed:

```sh
RIMOKON_E2E_REAL=1 RIMOKON_E2E_GENERIC=1 RIMOKON_E2E_WOL=1 \
RIMOKON_E2E_SCREENSHOT=1 RIMOKON_E2E_PUBLIC_YOUTUBE=1 RIMOKON_E2E_4K=1 RIMOKON_E2E_DEVMODE=1 \
RIMOKON_E2E_BEAM="$RIMOKON" \
"$HOME/rimokon-e2e-real"
```

Its checks: volume, mute, the sleep timer (set for 2 minutes and cancelled, only with `RIMOKON_E2E_WOL=1` and the TV's MAC saved: if the run stalled, it would turn the TV off), apps, inputs (by number and by id, such as `hdmi_2`), keys, the terminal remote, notices in English and Arabic, `-t` and `rimokon use`, `rimokon web`'s token, YouTube search on the TV, that a search given on stdin stays out of the log, casting a file (with seeking) and a link, a queue of two files (`cast next`, `jump 1` and `prev`, with `cast status` following the TV's clock), a broadcast to this one TV (`--to`, with a jump, `resync`, pause and resume), power off (with `rimokon status` and `rimokon tv vol` failing fast, and `rimokon pipe` saying off) and Wake-on-LAN, volume and mute right after a wake, a cast right after a wake, a public video (`rimokon youtube` and `rimokon tv youtube`, with pause and play), a public link cast to its end, the 4K60 conversion, screenshots, `rimokon peek` with Ctrl-C, and Developer Mode (with its token saved; without it, that check skips). [The runner's guide](../core/cmd/rimokon-e2e-real/README.md) has the details.

To check `cast status` against the TV's own clock, through starts, pauses and seeks, add `RIMOKON_E2E_RUN=timing`. It casts a silent test video for about 12 minutes, and runs only when you ask for it like this. Name one part to run just that: `timing_of_starts`, `timing_of_pauses`, `timing_of_quick_pauses`, `timing_of_seeks`, `timing_of_seeks_then_pauses` or `timing_of_jumps_while_paused` (which presses PAUSE on the TV twice). (`timing_of_seeks` alone runs that last one too.) To check casts sent just after the TV was turned on, use `RIMOKON_E2E_RUN=starts_after_on` with `RIMOKON_E2E_WOL=1`. It turns the TV off and on five times, in about 10 minutes.

To see how soon the TV answers before a key, add `RIMOKON_E2E_RUN=key_answers`. It presses right and left in turn for about half a minute, and also runs only when you ask for it.

The YouTube searches (`nature documentary`, and a made-up word such as `zqx123456789`) go into the TV's YouTube search history. The Arabic notice and the screenshot checks prove Rimokon sent them, not that they look right: see below.

## By hand

These need a person. For each: the command, what you should see or hear, and how to put things back. Note the volume first (`rimokon vol`) so you can set it back.

When testing a v0.12 panel, Remote or Cast implementation, also run the [design acceptance checks](design/remote-controls.md#acceptance-checks). Record the device that actually responded, including which speaker changed volume.

### LG alerts

Run these only with the viewer's permission and with an already paired LG. Replace `living` with the exact configured name of the TV.

What a real LG did (OLED C1, webOS 6, 2026-12-23):

| Tried | Result |
|---|---|
| `--for 8s` and `--for 25s`, Arabic text | Shown, and closed by itself; exit 0 |
| `--for 30s`, and OK pressed on the TV's remote after a few seconds | The window went at once. When the time was over, the TV answered `closeAlert` for the closed window with a plain `returnValue: true`; exit 0 |
| Arabic text with digits and `!` | Letters joined and in the right order; the button says موافق. The text starts at the window's left side |
| Where it is | A small window in the lower part of the screen. Its size can't be chosen |
| A title | Not shown at all, so `rimokon alert` has none |

Not tried yet. Record the model and webOS version with the result:

| Do | You should see or hear | Put back |
|---|---|---|
| While a video plays, `rimokon -t living alert "Dinner is ready"` | The window with exactly one OK button; picture and sound go on | Press OK on the TV |
| Send a message of 160 characters | Record whether the TV refuses, cuts or wraps it | Press OK |
| Show an alert without `--for`, then a second one with `--for 10s` | Only the second closes by itself, if the TV shows both | Press OK on what remains |
| Start one with `--for 1m`, then press Ctrl-C | It closes its own window, or says that it may still be open | Press OK if it's still open |
| With the panel already off, try an alert | A refusal; the TV doesn't wake or ask to pair | Nothing |
| Turn the TV off, wait a minute, then `rimokon -t living alert --wake "Dinner is ready"` | The TV turns on and shows the window once, not hidden by what it shows while it starts. Record the seconds | Press OK; `rimokon off` |
| The same with `rimokon -t living notify --wake "Dinner is ready"` | The toast is on screen long enough to read | `rimokon off` |
| `rimokon tv screen off`, then `rimokon -t living notify --wake "Dinner is ready"` | The picture comes back, and then the toast | Nothing |

### Full-screen messages

With the owner's permission, start on a known input and show a short
English and Arabic message. Check the size, colours, joining and direction
against the local `--save` preview. Check expiry, Ctrl-C and `message --clear`
from another terminal. Verify the previous input returns where supported.
Switch apps during a message and check that the new app stays in front.
During a single Rimokon film, check that the default command refuses and
`--over` pauses and resumes at the same place. Repeat with the film paused.
With the TV in standby, check that it stays asleep. Restore the initial state.

### Picture and sound

| Do | You should see or hear | Put back |
|---|---|---|
| `rimokon cast <a video of yours>` | It plays smoothly, the whole picture fits, and the sound matches the lips | `rimokon cast stop`: the app from before comes back |
| `rimokon cast <an album of MP3, M4A and FLAC files>` | Each track plays as sound only, with its title and cover where the TV shows them. Pause, resume, seek, next and prev work, also on the converted FLAC. Note what the TV refuses, gaps between tracks, and whether an LG with its screen off goes on to the next track | `rimokon cast stop`, and turn the screen back on if needed |
| `rimokon cast 'https://www.youtube.com/watch?v=LXb3EKWsInQ'` (4K60) | Smooth motion, no stutter, colours as on YouTube; `rimokon cast status` counts up | `rimokon cast stop` |
| `rimokon present <the TV's full name> <a folder with an upright phone photo, a wide one and a PNG>`, then `next` and `prev` | Each photo upright, whole and in its right colours. The page stays for ten minutes without the TV's screensaver or a message over it | `stop`, then the app or input from before |
| The same with a PDF of small text, turning pages with `rimokon present next` and on the phone's page | The text is sharp, and the next page comes within a few seconds | `rimokon present stop` |
| During it, cast something to the TV from a phone, then `rimokon present next` | The phone's video stays, and the presentation says that it was replaced | Stop the phone's cast |
| `rimokon cast --audio <a radio station's address>`, and on Linux `rimokon cast --audio desktop` with music playing on the computer | Sound only, without gaps for five minutes. Note what the TV shows meanwhile, and how many seconds it is behind the computer | `rimokon cast stop` |
| `rimokon vol up`, then `rimokon vol down` | The TV's volume bar, and the sound one step louder, then back | `rimokon vol <what it was>` |
| `rimokon notify 'تجربة بيم ١٢٣'` | The notice reads right to left, with the digits ١٢٣, and no boxes | Nothing: it goes by itself |
| `rimokon key right right`, on the Home screen | The focus moves two places right | `rimokon key left left` |
| With Netflix, then an HDMI input, on screen: `rimokon vol up`, `rimokon vol down`, `rimokon mute`, `rimokon unmute` | Each works there too: the volume bar, then the sound goes and comes back | `rimokon vol <what it was>` |
| `rimokon shot` | A picture in `~/Pictures` that matches the TV's screen | Delete the picture |
| Play something in Netflix, then `rimokon shot` | The picture is black: the TV hides protected video | Delete the picture; `rimokon tv close netflix` |
| `rimokon peek 2; echo went-on` | A window with the TV's screen, a new picture every 2 seconds. Ctrl-C closes it, and `went-on` isn't printed | Nothing |
| Open a search box on the TV (YouTube's, say), then `echo hello \| rimokon type --stdin` | `hello` in the box; `rimokon logs -n 5` doesn't show it | `rimokon key back` |

### Saved shows on LG

Owner approval first. This is **not tried on a real TV yet**. The launcher can confirm the app, never the title.

| Step | Check |
|---|---|
| A | Use a paired, already-on LG with a consenting profile. Pick two available Netflix films A and B. Note the model, webOS and app versions. With permission, take a private photo of B's detail page showing just its title. Save A with `rimokon shows add testfilm --kind movie` and paste its public title link. |
| B | From Home or another app run the generic command above with the two extra settings in the table, using A's numeric ID. It saves a temporary button in its scratch home and opens it once. Photograph the screen within 15 seconds, before restoration. A's detail page or A playing counts. Home, B, search or a profile chooser alone counts as app only. If a profile is required, record what appears after selecting the same one. A runner PASS means only that Netflix came to the front. |
| C | Leave B's page open, select the same room on the owner phone page, tap **testfilm** once and check the visible title again. Keep account details out of the pictures. If either trial misses A, report the mismatch so LG can fall back to the app. |
| D | Repeat from Home and from another clip with two distinct public YouTube videos. Save one with `rimokon shows add testclip`. Use `rimokon show testclip` and then the phone. Check the title after ads. Record the command's reply, without links or account details. Remove both buttons with `rimokon shows remove testfilm` and `rimokon shows remove testclip` and return to the original screen. |

### Power, apps and inputs

| Do | You should see | Put back |
|---|---|---|
| Turn Quick Start+ on in the TV's settings (under General; where depends on the model). Run the automated power checks: `RIMOKON_E2E_RUN='power_\|after_wake'` with `RIMOKON_E2E_WOL=1`. Then turn Quick Start+ off and run them again | They pass both ways. With Quick Start+ on, the TV wakes in a few seconds; with it off, it takes longer | Set Quick Start+ back as it was |
| `rimokon tv app netflix`, then `rimokon tv close netflix` | Netflix opens (it may play a trailer, with sound), then the app from before comes back | Nothing |
| Rename an input on the TV (in its list of inputs) to a name with another input's id in it, such as `my hdmi_2 box` for HDMI 3. Then `rimokon tv input hdmi_2`, then `rimokon tv input box` | `hdmi_2` goes to HDMI 2, not to the renamed input: an exact id wins over a name that contains it. `box` goes to the renamed one | Rename it back; `rimokon tv input <the one before>` |
| With `rimokon tv pipe` running in a terminal, press volume up, then mute, on the TV's own remote | The TV's volume bar. The pipe prints a line at once for each press, such as `{"volume": 13, "muted": false}` and then `{"volume": 13, "muted": true}`. With the bar's remote open, its volume follows at once, unless a speaker is linked: then the bar keeps showing the speaker's. `rimokon status` shows the new volume and muted | Unmute and set the volume back with the TV's remote; Ctrl-C ends the pipe |

### The remote and the pointer

On an LG TV. `rimokon remote` runs in a terminal (`q` quits); the bar's remote is `omarchy-shell eyad.rimokon remote`.

| Do | You should see or feel | Put back |
|---|---|---|
| `rimokon remote`: move the mouse over it, click, and scroll | The TV's pointer follows smoothly; a click selects what's under it; scrolling scrolls the list on screen | `q` |
| `rimokon remote`, then leave it alone for more than a minute; then the arrows and OK | They work at once, with no reconnecting: the remote keeps the connection alive | `q` |
| Open YouTube's search box on the TV, then `printf 'key RIGHT\ntext abc\nkey ENTER\nmove 40 0\nclick\n' \| rimokon tv pipe` | In this order: the focus moves right, `abc` is typed, Enter, then the pointer moves right and clicks | `rimokon tv close youtube` |
| In the bar's remote, with no text box open on the TV, type a few letters in its box, then press an arrow | The arrow may wait up to about 10 s; then the remote reconnects by itself within about 3 s, and keys work again | Nothing |
| In Plex's or Prime Video's search: `rimokon tv gridtype --replace "star"` | The box is cleared, then `star` is typed on the app's letter grid | `rimokon tv close <the app>` |
| The same, and press Home on the TV's remote while it types | The typing stops, and Rimokon says so | `rimokon tv close <the app>` |
| Play a YouTube video, open the bar's remote and drag its seek bar back and forth quickly, then let go | The TV ends where you let go | `rimokon tv close youtube` |
| With the bar's remote open: `rimokon tv screen off`, then `rimokon tv screen on` | The remote's pointer and keys work again within a few seconds | Nothing |

### The TV's own prompts

| Do | You should see | Put back |
|---|---|---|
| `rimokon pair` | The TV asks to allow the connection; accept it with the TV's remote, and Rimokon says it paired | Nothing: the new pairing replaces the old one |
| `rimokon screen pair` | Moonlight opens on the TV; pick this computer, and the TV shows a PIN; type it where Rimokon asks, and Rimokon says it paired | Press Home on the TV's remote |

### LG Developer Mode and Moonlight installation (#108)

Only run these manually with the maintainer's permission, an LG in Developer Mode and an already authorized Developer Mode SSH key. Use a disposable TV setup without Moonlight for the initial install.

| Do | You should see | Put back |
|---|---|---|
| Run `rimokon devmode install moonlight` | Manifest and package downloads, verified SHA-256, upload, installation confirmation. Moonlight appears in the TV's apps. | Remove the newly installed Moonlight only if it was absent originally. |
| Run the install again with Moonlight present | Rimokon says it is already installed, preserving its version and settings. | Nothing. |
| Try with Developer Mode disabled, or disconnect the TV during upload or installation | A clear refusal or uncertain-outcome message. After reconnecting, inspect installed apps and the temporary package directory. Rimokon must not retry the package-manager operation automatically. | Re-enable Developer Mode, clear only the temporary Rimokon package if necessary and restore the original app list. |
| With the valid saved session and the renewal timer installed but off, run `rimokon setup`, decline the renewal offer, then repeat with `rimokon setup --yes` | First the timer stays off, then it is enabled and running. | Restore the timer's previous state. |
| Run `rimokon screen setup` followed by `rimokon screen pair` | The guide recognizes the newly installed Moonlight and pairs it using the PIN from the TV. | Restore the previous Sunshine pairing if changed. |

### The Omarchy bar and the remote

| Do | You should see or feel | Put back |
|---|---|---|
| Click the Rimokon widget on the bar | The panel shows the TV's power, app and volume as the TV has them, within a second or two | Click again to close it |
| `omarchy-shell eyad.rimokon remote` | The remote opens. The touchpad moves the TV's pointer smoothly and right away; the arrows, OK, Back and Home work; volume changes the TV's | Close the remote |
| Type in the remote's box while a search box is open on the TV | The letters appear on the TV as you type | `rimokon key back` |
| The keyboard's play/pause key while casting | The cast pauses, then plays | `rimokon cast stop` |
| *Setup > Region > Language*: Arabic | The panel and the remote lay out right to left; the touchpad and arrows still move the way the TV does | Set the language back |

### The Mac app

| Do | You should see | Put back |
|---|---|---|
| Click Rimokon in the menu bar | The TV's power, volume and scenes, and the TV picker | Click again |
| Power, then power again | The TV turns off, then on | Leave it as it was |
| `open rimokon://remote` | The Remote window; the D-pad and touchpad move things on the TV | Close the window |
| `open rimokon://cast`, play one of your videos | It plays on the TV; now playing and the queue show it | Stop it in the window, or `rimokon cast stop` |

### The wireless screen

Linux only, with an LG or Android TV. [The wireless screen guide](wireless-screen.md) has the setup.

| Do | You should see or hear | Put back |
|---|---|---|
| `rimokon screen setup` | Each check says it's fine or what to do. It changes nothing without your yes | Nothing |
| `rimokon screen extend` | Moonlight opens straight into the stream. The TV is an extra screen: a window dragged there shows on the TV, and the mouse moves smoothly. `rimokon screen status` says `extra screen TV, streaming` | `rimokon screen off` |
| `rimokon screen mirror` | The TV shows this computer's screen. `rimokon screen status` says `mirroring ...` | `rimokon screen extend` |
| `rimokon screen audio tv`, then `rimokon screen audio local` | The sound moves to the TV, then back to this computer | `rimokon screen audio local` |
| `rimokon screen off` | The stream ends, the extra screen goes, the sound comes back here, and the TV shows what it did before | Nothing |
| `rimokon screen on`, then Ctrl-C while it starts | It says what it's putting back, and the desktop is as it was | `rimokon screen off` if anything is left |

### A soundbar or a Sonos with a TV

Ask whoever owns the speaker first: these change its volume, and turning the TV off and on can switch a soundbar too. The automated Sonos checks are `RIMOKON_E2E_SPEAKER=<name>` above.

| Do | You should hear | Put back |
|---|---|---|
| With the speaker linked (`rimokon link <speaker>`), `rimokon vol up`, then `rimokon vol down` | The speaker gets one step louder, then back; the TV's own volume doesn't change | `rimokon vol <what it was>` |
| `rimokon mute`, then `rimokon unmute` | The speaker goes quiet, then plays again | `rimokon unmute` |
| A soundbar on HDMI: `rimokon off`, wait, then `rimokon on` | The soundbar goes off with the TV and comes back with it | `rimokon on` |

### A Denon or Marantz IP Control receiver
These checks need a receiver with Network/IP Control set to Always On and permission to change its power, input and sound. Choose a safe listening level beforehand, record the original receiver state, and use an explicitly selected receiver. The simulator covers the protocol; these checks establish what a particular receiver actually supports.
| With coordinated receiver power disabled, turn the linked TV on and off | Rimokon makes no receiver IP Control power requests | Original TV state |
If anything here doesn't work, `rimokon logs` says what Rimokon did, and [Troubleshooting](troubleshooting.md) has fixes.

## Directed routes (#191, lead only)

With the owner’s permission, try a subnet router and then a receiver with its own
tailnet address. Check pairing and denial, the selected name after a disconnect,
volume and app control, a route change, and a failed pairing with no key reuse.
Check `via`, no discovery, no wake broadcasts, no media or display listener,
a refused relay login and an explicit wake via the owner’s saved SSH alias.
Verify that receiver-to-laptop access is independently restricted even when the
control session works. Repeat the normal home flow with the VPN disconnected.
