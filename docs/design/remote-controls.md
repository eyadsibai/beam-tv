# Beam remote controls for v0.12.0

**Approved design reference · 21 December 2026 · [Decision #453](https://github.com/eyadsibai/beam-tv/issues/453) · [v0.12.0 milestone](https://github.com/eyadsibai/beam-tv/milestone/3)**

Use this reference for the Omarchy panel, the macOS menu bar, Linux windows and phone remote. The layout and interaction decisions are approved. The [Windows tray preview](#windows-tray-preview) explores the same controls for a later port. Implementation belongs in [follow-up PRs](#implementation-order). [PR #168](https://github.com/eyadsibai/beam-tv/pull/168) covers the Linux app split. For what ships today, see [the desktop guide](../omarchy-and-mac.md) and [the phone guide](../using-beam.md#from-your-phone).

**[Try the interactive design](https://eyadsibai.github.io/beam-tv/remote-study.html)** · [Open the HTML source](../../site/remote-study.html) · [Action map](#what-goes-where) · [Acceptance checks](#acceptance-checks)

![The Omarchy panel, Remote and Cast side by side. A film plays in the living room and the volume controls name Sonos Arc.](remote/omarchy.png)

## Try the design

Choose [Two rooms](https://eyadsibai.github.io/beam-tv/remote-study.html?setup=switch). The panel points to Bedroom while Remote and Cast point to Living room. Press **Remote** in the panel and confirm the switch. The next key goes to Bedroom. The film keeps playing in Living room.

| Example | What to check | Screenshot |
| --- | --- | --- |
| [Omarchy](https://eyadsibai.github.io/beam-tv/remote-study.html) | Pause the cast, play it again and choose Next. Check the title in Remote and Cast. | [Panel, Remote and Cast](remote/omarchy.png) |
| [macOS](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=mac) | Open either window from the menu bar. Keep power and volume within reach. | [Menu and windows](remote/macos.png) |
| [TV app and a separate cast](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=mac&setup=tv) | Use Previous, Play/Pause and Next on the Bedroom TV. Living room keeps playing its own film. | [Plex and Cast](remote/tv-playback.png) |
| [Standalone Linux](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=linux&setup=switch) | Control Bedroom while Cast stays in Living room, without a bar widget. | [Two windows](remote/linux.png) |
| [Beam Cast queue](https://eyadsibai.github.io/beam-tv/remote-study.html#cast) and [Mac library](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=mac&view=library#cast) | Add a title from Library. Check that the destination, playback position and previous queue entries stay intact. | [Queue](remote/cast-queue.png) · [Library](remote/cast-library.png) |
| [Phone Remote](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=phone) and [phone Cast](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=phone&view=cast) | Switch tabs, pause the film, then check the playback strip on Remote. | [Remote](remote/phone-remote.png) · [Cast](remote/phone-cast.png) |
| [Send to TV](https://eyadsibai.github.io/beam-tv/send-study.html) | Toggle the YouTube start time. In the two-room example, cancel a change of destination without disturbing the cast. | [Toolbar popup](remote/send.png) · [Two rooms](remote/send-switch.png) |
| [Windows in light mode](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=windows&theme=light) and [dark mode](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=windows&theme=dark&setup=tv) | Minimize Remote and close Cast. Restore both without interrupting playback. | [Windows tray](remote/windows.png) · [Two rooms in dark mode](remote/windows-dark.png) |
| [Arabic on Omarchy](https://eyadsibai.github.io/beam-tv/remote-study.html?lang=ar) and [on a phone](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=phone&lang=ar) | Reading order changes. Left still moves left. | [Desktop](remote/omarchy-ar.png) · [Phone](remote/phone-ar.png) |

Also try [a speaker with no TV](https://eyadsibai.github.io/beam-tv/remote-study.html?setup=kitchen), [HDMI-CEC](https://eyadsibai.github.io/beam-tv/remote-study.html?setup=desk), [standby](https://eyadsibai.github.io/beam-tv/remote-study.html?setup=bed), [no reply](https://eyadsibai.github.io/beam-tv/remote-study.html?setup=den) and [a lost typing connection](https://eyadsibai.github.io/beam-tv/remote-study.html?setup=edit).

For offline review, download [the single HTML file](../../site/remote-study.html) and open it in a browser. It uses simulated devices, sample artwork and a fixed clock. Some actions only show feedback. The review controls stay in English. The live examples update when the site deploys from main.

## Send to TV in the browser

The [popup study](../../site/send-study.html) revisits [#112](https://github.com/eyadsibai/beam-tv/issues/112) for Chromium and Firefox. Open the HTML file directly or [try the preview online](https://eyadsibai.github.io/beam-tv/send-study.html). It uses invented tabs, local artwork and sample devices. It accepts no credentials. The [installed extension](../../extension/README.md) still has its current interface.

<p align="center">
  <img src="remote/send.png" width="46%" alt="YouTube video ready to play on Living room at 1:23">
  <img src="remote/send-switch.png" width="46%" alt="A warning identifies the Living room queue when Bedroom is selected">
</p>

- **Source.** Show the title and hostname. Keep query parameters, pairing keys and private links out of the UI. Use a local placeholder when artwork is unavailable. Offer the timestamp only when the active YouTube video has a positive position. Preserve the current page, direct link and video context-menu paths.
- **Destination.** Show the selected room even when only one TV is available. A pinned connection names its TV without a picker. Changing the popup selection alone must leave playback and the system default alone.
- **Actions.** Play now starts the selected video. Add to queue keeps the current film playing. In [the two-room example](https://eyadsibai.github.io/beam-tv/send-study.html?example=other), the queue belongs to Living room. Select Living room to append, or explicitly confirm replacing that cast in Bedroom. Cancel returns to the chosen video, timestamp and room.
- **Implementation dependency.** The current [TV list](../../extension/README.md#the-api-it-uses) identifies configured and pinned TVs. It cannot establish which session owns the queue. Require authoritative session information and a server-side check at send time before offering cross-room actions. If ownership changes, ask again. Keep this rule for one-click, context-menu and bookmarklet entry points too.
- **Recovery.** Show a pairing action when the key is missing or expired. If Beam is offline, explain where to start `beam web`. Block unsupported tabs before sending. Never replay an earlier request automatically after reconnecting. The preview simulates recovery without making a request.

Keep the popup limited to sending media. Queue editing, library search and playback controls stay in [Beam Cast](#what-goes-where). Preserve the existing extension permissions and authenticated request body. Do not add background tab access, remote artwork requests or tab mirroring.

## Which device gets the command?

**The name above a control is a promise.** If the Remote says Bedroom, every key goes to Bedroom. If the slider says Sonos Arc, muting never falls through to the TV. If a film is casting in the living room, choosing the kitchen speaker leaves that film alone. This rule matters more than matching the shape of two buttons.

| Surface | Make it excellent at | Keep out of the default view |
| --- | --- | --- |
| **Panel** | Pick a device, check its state, power, mute, change volume, play, pause or skip an item, open Remote or Cast | D-pad, permanent app and scene rows, queue, technical settings |
| **Remote** | Navigate without looking down, use the keyboard or pointer, open apps, control the current session | A second library, persistent search field, permanent second volume control |
| **Cast** | Choose media and destinations, resume, watch progress and manage the queue | TV navigation, scene management, changing the default TV |

Power and routed volume belong in both Panel and Remote. They are the two things people reach for in the middle of something else. The [playback controls](#playback-in-the-panel) let someone skip a track or pause a film without opening another window. Keep the panel free of permanent app and scene rows. Put favourites one press inside Apps. Put scenes under More and keep direct launcher and keyboard routes. If people routinely open the Remote only for one scene, trial a single user-pinned action before adding a row.

### Playback in the panel

Keep one icon in the Omarchy bar, macOS menu bar or Windows system tray. Open it to see the current title and a single row of **Previous · Play/Pause · Next** above volume. Play/Pause is the primary button. Keep the order physical in Arabic. The title opens Remote for a TV app or Cast for a Beam queue.

- **Follow the selected TV.** Bind the controls to its current session. A TV app in Bedroom and a Beam cast in Living room can be active at once. Changing the linked speaker only changes the volume route. If playback is unknown, stale or ambiguous, omit the row. Opening the panel never wakes a TV.
- **Respect the source.** Show only actions the session supports. For a single video, Play/Pause is enough. For a playlist, keep both skip buttons in place and disable an unavailable direction at the ends. Use the app’s media commands for TV playback. Never substitute rewind, fast-forward or channel changes. An app name alone cannot establish playback support.
- **Preserve Beam’s [Previous behaviour](https://github.com/eyadsibai/beam-tv/blob/33c586b87cc8ff906975e2ecf20358243934a149/core/internal/caster/player.go#L343-L358).** More than ten seconds into a cast, Previous restarts the current video. Label that action “Restart video” for tooltips and screen readers. At ten seconds or less, Previous goes to the preceding item when one exists. Keep seeking, Stop and queue editing in the full windows.

## Evidence from PR #168

Reviewed [PR head e7a5bab6](https://github.com/eyadsibai/beam-tv/tree/e7a5bab6cc6b39315bbae9af415a41dde1c018b5) separately from [main 33c586b8](https://github.com/eyadsibai/beam-tv/tree/33c586b87cc8ff906975e2ecf20358243934a149). The PR moves the two windows to a standalone Linux app. Its purpose is to preserve their behaviour. Review interaction changes separately from the split.

### A room can have three different names

The test ran the PR’s Go executable and Quickshell app offscreen, with private settings and synthetic commands adapted from the [Linux smoke tests](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/contract/linuxapp/smoke_test.go#L26-L65). Fake status followed the app process’s `BEAM_TV`. No TV answered this test.

| Observation | Result |
| --- | --- |
| Running Remote, IPC `state` | `tv: den`, `connected: true` |
| `beam -t bedroom remote --window` | Exit 0, empty stderr |
| Running Remote, IPC `state` after the request | Still `tv: den` |
| Header in a separate offscreen capture of the same fixture | **Living room** |

[See the offscreen capture of the Den fixture](remote/pr168-den.png). The mismatch has two causes. The [launcher](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/cli/window.go#L84-L110) resolves the requested TV, but the [IPC call](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/cli/window_ipc.go#L64-L88) only sends the window name. The [running app](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/apps/linux/shell.qml#L90-L110) has no new target to apply. The [selection test](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/contract/linuxapp/launcher_test.go#L58-L76) checks the helper’s environment. It cannot show where an already running process will send its next key.

Separately, the [Remote](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/apps/linux/RemoteWindow.qml#L635-L657) and [Cast](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/apps/linux/CastWindow.qml#L342-L350) headings use [translated room literals](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/apps/linux/i18n/en.json#L42), and the [panel title](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/.config/omarchy/plugins/eyad.beam/Panel.qml#L20-L27) comes from a widget setting. Use the resolved device name everywhere. Keep a custom widget title only as secondary text. Show the kind or unique alias when display names collide.

### Three more changes that earn their space

1. **Expose Cast directly.** On Omarchy, [`c` opens Cast](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/.config/omarchy/plugins/eyad.beam/Panel.qml#L263-L286), but the [last visible action](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/.config/omarchy/plugins/eyad.beam/Panel.qml#L541-L556) is Remote. The Mac [already shows both](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/macos/Sources/Beam/PanelView.swift#L129-L148). Linux also nests a small library inside Remote alongside the full Cast window. Replace that tab with a direct door to the same queue. Preserve paste, browse and keyboard speed.
2. **Make audio unambiguous.** The [Linux slider](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/apps/linux/RemoteWindow.qml#L720-L741) follows the linked output, but [three lower buttons](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/apps/linux/RemoteWindow.qml#L1385-L1401) send TV keys. [Mac has the same split](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/macos/Sources/Beam/RemoteView.swift#L261-L281). Give one labelled output all everyday controls. Move deliberate TV-only keys into More. If a linked speaker drops out, show “Sonos Arc unavailable” and a deliberate choice of TV audio where supported. Never switch silently.
3. **Promote standalone speakers.** [Status already lists speakers](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/cli/status.go#L110-L121) but `setup.configured` describes TV setup. The [Mac panel](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/macos/Sources/Beam/PanelView.swift#L9-L33) enters setup before showing controls when that flag is false. A kitchen with one HEOS speaker is a complete setup. Show volume and mute immediately. Playback status alone does not prove the driver accepts playback commands. See [#304](https://github.com/eyadsibai/beam-tv/issues/304) and the [speaker interface](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/device/speaker.go#L30-L69).

## What goes where

Use the same action names, output names and pending or failed feedback across clients. A button can appear in two views if it saves a round trip during playback.

| Action | Panel or menu bar | Remote | Cast and other entry points |
| --- | --- | --- | --- |
| Choose a TV or speaker | Header opens a searchable list with current selection, type and last known state | Same picker for this window | Separate “Send to” before playback and “Casting to” during playback |
| Set default, link, forget or pair | Set up devices | Link to setup only on a relevant error | Existing explicit CLI and setup flow. Keep pairing, credentials and destructive actions separate |
| Power and wake | Named power action if supported | Same place and effect | Show a wake cost before starting something that requires it |
| Blank picture or restore | Restore if dark | More → Blank picture, visible Restore while dark | LG only. Keep audio available. “Use as display” is a different action |
| Timer | Show remaining minutes and Cancel while running | More → Sleep timer for presets, custom or cancel | Retain CLI and web cancellation. Confirm when replacing a timer |
| Volume and mute | Output name, mute, steps and slider if readable | Identical route, ± and M. TV-only controls under More when linked | Media keys keep existing scope. A speaker with no TV gets its own controls |
| Playback | [Title and Previous, Play/Pause, Next](#playback-in-the-panel) for the selected session where supported | Stable strip for the current source, seek if supported, explicit Play and Pause if state is unknown | Precise timeline, ±10 s, previous, next, stop and details |
| D-pad, OK, Back, Home, TV menu, Info | Open Remote | Fixed ring and Back/Home, TV settings in More. ⓘ and ? show shortcuts. `i` sends TV Info only when supported | Keep terminal shortcuts. No TV call when reading help |
| Pointer, swipe, click, scroll and speed | — | Pad or `c`. Drag or pointer mode on LG, focus steps on Android. Preserve speed and bracket keys | On wide layouts allow Pad beside the ring. Never commandeer the pointer outside its surface |
| Text, grid entry, search, links | — | Type or `/`. Name the destination before typing. Offer YouTube search locally or on a supported TV | Pasted video links resolve to a Play action. Queue only if the route supports it. Never send a URL as keystrokes |
| Favourites, all apps, inputs | Launcher shortcut | Apps opens favourites first. More → Inputs uses direct selection or the TV menu. CEC gets Show this computer | Respect available app IDs and partial inventories. No guaranteed app list on every model |
| Scenes | Launcher and existing shortcuts | More → Scenes, with affected devices before a multi-room action | Keep CLI, web and plugin IPC. Reserve a separate Stop for reversible activities |
| Screenshots and live view | — | More → Screenshot or Live view where supported | Explain protected black frames and missing dependencies locally |
| Wireless display | Use as display → Extend, Mirror, Virtual monitor. While active show mode, switch and Stop | More links to the same controls on supported hosts | Keep Omarchy menu, IPC and `beam screen` setup, pairing, layout and sound routing |
| File, link, folder, library or season | Cast opens directly | Cast opens the same window. A pasted link keeps its fast path | Browse local media, Plex and Jellyfin. Resume or restart, play folder or season, add, jump, reorder, remove and clear |
| Broadcast and subtitles | Named session link. Show count for a group | Name the affected group before a group command | Explicit targets, confirm all, per-device results and re-sync. One video or link, no group queue or library. Show subtitle availability |
| Failure and maintenance | Install Beam, Set up devices, Check again or Update according to evidence | Specific recovery beside the failed action | Keep firewall and Developer Mode in setup or diagnostics. Retain Mac Quit, URL handlers, Linux window actions, media keys and support logs |

## How the Remote should feel

Keep the round D-pad, round keys and pill groups from [#161](https://github.com/eyadsibai/beam-tv/issues/161). At rest, put a 180–196 px ring where the hand naturally lands, with Back and Home flanking it. Show a 44 px minimum touch target on the phone. On a wide desktop, a user can leave the pad or apps open beside it. On a short screen, slide those tools over the controls and return focus with Escape. Keep the device and audio label visible. The illustrated compact Cast view can expand into the existing two-pane library and queue.

**Reject the automatic media ring in [#189](https://github.com/eyadsibai/beam-tv/issues/189).** If a film starts between pointer-down and pointer-up, OK must still mean OK. A true long press and repeated taps can trigger different TV actions. Only repeat a key when the driver supports that behaviour. Release holds on pointer cancel, focus loss, disconnect and close. Adapt the strip above the ring as [#264](https://github.com/eyadsibai/beam-tv/issues/264) suggests. On HDMI show source actions. For YouTube show search and known transport. For a matching cast show position, ±10 seconds, play/pause and Queue. If duration is unknown, show elapsed time when available and omit the slider. A late report must never restore the previous app’s buttons.

**Make wake explicit.** Today [Linux](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/apps/linux/RemoteWindow.qml#L114-L145) and [macOS](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/macos/Sources/Beam/RemoteSession.swift#L74-L90) may wake a TV on opening. Opening a control should leave the power state alone. A confirmed standby state gets **Wake Bedroom**. An unknown state gets **No reply · Retry** and diagnostics. If the device supports it, offer a separate wake attempt. Preserve an explicit wake-and-open shortcut for people who want the old speed. On an LG with picture off, restore the panel without toggling TV power.

**Make typing deliberate.** When a TV field has focus, offer “Type in Plex · Bedroom”. Keep focus in an already active local search. Outside live typing, compose locally and explicitly send. Retain grid progress and cancel on focus loss. If a live write becomes uncertain, freeze incremental edits, preserve a private draft and offer Start fresh after the user checks the TV. Never replay text or delete an inferred character count. Both [QML](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/apps/linux/RemoteWindow.qml#L445-L520) and [Swift](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/macos/Sources/Beam/RemoteSession.swift#L176-L189) advance a sent-text baseline. Cover emoji, Arabic composition, paste, grid changes and disconnects in [#491](https://github.com/eyadsibai/beam-tv/issues/491).

**Keep spatial controls physical.** Mirror reading order, header, back glyph and lists in Arabic. Keep the D-pad, touchpad axes, seek direction and playback order physical. Use native Arabic plurals, isolate mixed names and times, and show actual bound shortcuts on hover. Give every icon an accessible label including its target, support visible keyboard focus and reduced motion. Move focus back to the invoking control on dismissal.

## Keep the clients native

| Client | Specific choices |
| --- | --- |
| Omarchy | Keep the single vertical-safe glyph, theme and keyboard panel. Left click opens, wheel changes the named output, middle click mutes, right click refreshes. These [already exist](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/.config/omarchy/plugins/eyad.beam/Panel.qml#L235-L252). Keep refresh rather than silently changing it to playback. Preserve Enter, C, P, M and display bindings, with capability checks on every input path. Keep both install orders and recover after an update |
| Omarchy launcher | [The menu checks for the plugin manifest](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/cli/menu.go#L48-L78). After the split, let a working `beam remote --window` or `beam cast --window` open directly without a widget. Keep the older IPC names for existing bindings. Use the same named actions in the future palette |
| macOS | Keep [MenuBarExtra and separate SwiftUI windows](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/macos/Sources/Beam/BeamApp.swift#L19-L49), SF Symbols, light and dark appearances, native menus, VoiceOver and `beam://remote` / `beam://cast`. Add localized strings and labelled power controls. Preserve fast scenes through a native menu or shortcut. Keep the wireless-display controls Linux-only |
| Linux outside Omarchy | Ship the independent Quickshell windows first. Share QML controls, spacing and themes, with a glyph fallback. For [#162](https://github.com/eyadsibai/beam-tv/issues/162), isolate Quickshell process, file and IPC dependencies behind a host adapter. Test plain Qt 6 on Wayland and X11 before funding another UI. Use MPRIS for desktop media controls. [Waybar](https://github.com/eyadsibai/beam-tv/issues/17) and [separate GNOME/KDE widgets](https://github.com/eyadsibai/beam-tv/issues/21) were closed as unplanned |
| Windows | Use a [tray flyout and two independent windows](#windows-tray-preview). Show the playing device and session when handling media keys. The native port stays in [#24](https://github.com/eyadsibai/beam-tv/issues/24) |
| Phone and browser | Put the ring before scrolling content. Use Remote and Cast views, thumb-sized actions and explicit Send. Preserve pinned web remotes. Keep the extension focused on Play now and Queue with the destination visible. Server-enforce any future guest restrictions. Native mobile apps can follow the same interaction model |
| Other clients | Keep `beam remote` as the terminal remote and `beam gui` as the caster launch. Let a future Raycast client reuse the same actions. Apple TV, Fire TV, Roku and AirPlay add receivers or routes, independent of where Beam’s controller runs |

### Windows tray preview

[Try Windows](https://eyadsibai.github.io/beam-tv/remote-study.html?platform=windows) in a browser or open the downloaded HTML and select **Windows**. The preview follows the system colour preference on first open. Switch between light and dark with the button beside the setup picker. The native Windows port remains in [Later, #24](https://github.com/eyadsibai/beam-tv/issues/24).

- **Tray.** Click the Beam icon beside the clock to hide or reopen the panel. Escape dismisses the panel. Select a TV, control its current playback, or adjust its named audio output. The taskbar speaker represents Windows audio and stays separate.
- **Windows.** Minimize Remote and restore it from the taskbar. Close Cast and open it again from the tray. Closing either window leaves the player and queue running. Restoring an existing window keeps its target. Opening Remote from the panel can request a switch to another room.
- **Media keys.** Choose **TV app · Plex playlist**. With the preview focused, use **Shift + ←**, **Shift + P** and **Shift + →** to simulate Previous, Play/Pause and Next. In this setup, the Bedroom TV responds while the Living room cast continues. The page can also handle media key events delivered by the browser. The shortcuts only apply to the preview.
- **Native follow-up.** Use Windows media controls when Beam has the active session. Publish the title, device, playback state and supported actions. Release the session if its destination becomes uncertain. Check handoff to other players, Narrator, high contrast, display scaling, right-to-left layout and keyboard access on Windows hardware.

## A small shared contract before a daemon

Start with the existing Go status, pipe, app inventory and caster. Centralize what they **mean** before changing how they travel. Share fixtures between QML, Swift and web. Keep the views native.

1. **Separate four choices.** Saved default, local control target, linked audio destination and active cast may differ. Start a panel from the default. Picking a device in a panel should no longer run `beam use` implicitly. Offer a separate Make default. Pass an explicit target into every action, including delayed volume and mute, and make the resolved destination visible if an address override changes it. A remote stays bound until the user switches it. Existing scenes keep their explicit targets.
2. **Fix the running-window handoff.** Pass a typed device reference and request ID to open or toggle. A request for the same target raises the window. A different target asks “Switch Remote from Den to Bedroom?” before changing a live session. Decline keeps Den. Close the old pipe, release held keys, clear selection-dependent previews and bind the new pipe before enabling input. An older app unable to acknowledge the target should return a clear error. Distinguish “prompt shown” from “controlling Bedroom”. The CLI must never claim success for a different device.
3. **Represent support separately from readiness.** Derive action availability from [driver interfaces](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/device/device.go), session reports, setup and installed tools. Hide unsupported controls. Disable a supported but temporarily unavailable control with a reason. Retain a keyboard route only for an enabled action. LG gets pointer and picture controls. Android gets swipe and optional ADB features. Samsung can use discrete supported keys without a pipe. CEC gets steps when no level is reported. Chromecast and DLNA need only the supported media controls. Avoid probing to learn capabilities with a command that changes the TV.
4. **Track replies by device and session.** Label snapshots with a generation and freshness. Drop late work from an earlier selection. Keep the last requested slider value until the right confirmation or timeout, roll back failed actions and clear cancelled drags. Preserve accepted work across window close. Never let an unrelated poll erase an error. For [#617](https://github.com/eyadsibai/beam-tv/issues/617), TV volume events must not overwrite a linked speaker.
5. **Name the playing destination at the source.** The [single-player status](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/caster/player.go#L179-L198) holds the TV outside `State`. [Watch publishes only State](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/core/internal/caster/service.go#L421-L434). Include stable destination IDs and a playback session ID in the watched snapshot before showing cross-window controls. Avoid inferring ownership from the selected TV. Record preparing, playing and clock freshness separately. [#636](https://github.com/eyadsibai/beam-tv/issues/636) shows why a frozen clock alone should not imply pause. Replacing a cast is distinct from moving playback.
6. **Measure [#185](https://github.com/eyadsibai/beam-tv/issues/185).** The two Linux services independently poll every five seconds while open, with a separate remote pipe and cast watcher. Mac’s Store schedules five seconds while watched and sixty otherwise. Compare this baseline, coalesced short-lived reads and an optional per-user service. Measure median and p95 first-key time, idle wake-ups, connections per minute, memory and recovery after restart with bar alone and both windows open. Keep direct CLI operation. Avoid a new network listener for desktop views. Keep text, links and secrets off argv and out of logs.

## Implementation order

Use separate PRs in this order. Link each PR to [#453](https://github.com/eyadsibai/beam-tv/issues/453) and show the relevant [acceptance checks](#acceptance-checks). The [milestones](https://github.com/eyadsibai/beam-tv/milestones) track scheduling.

**Dependencies.** Keep [#610](https://github.com/eyadsibai/beam-tv/issues/610) and the separately planned [Go refactor](https://github.com/eyadsibai/beam-tv/issues/613) independent. Reconcile [the typing fix’s](https://github.com/eyadsibai/beam-tv/issues/491) v0.11 milestone with its stated dependency on the v0.12 file move. Write the failing reconnect fixture against the shared behaviour now. Carry it through the move.

1. **Device targeting.** After the [Linux split](https://github.com/eyadsibai/beam-tv/pull/168), fix the [running-window mismatch and static titles](#a-room-can-have-three-different-names). Exercise the running process with two devices of the same kind. Carry forward main’s TOML handling and [migration state](https://github.com/eyadsibai/beam-tv/blob/33c586b87cc8ff906975e2ecf20358243934a149/docs/release-notes/v0.11.0.md) in both services as appropriate for the release. Coordinate removal with [#621](https://github.com/eyadsibai/beam-tv/issues/621). Gate [plugin mirroring](https://github.com/eyadsibai/beam-tv/blob/e7a5bab6cc6b39315bbae9af415a41dde1c018b5/.github/workflows/plugin-mirror.yml) on a successful matching release and available packages. Preserve old-widget and old-CLI recovery.
2. **Panel and menu bar.** Ship the picker, [playback controls](#playback-in-the-panel), one labelled audio route, [speakers without a TV](https://github.com/eyadsibai/beam-tv/issues/304) and direct Remote and Cast actions on Omarchy and Mac. Check [external volume changes](https://github.com/eyadsibai/beam-tv/issues/617) against the named output.
3. **Remote.** Keep the ring stable, add the [contextual strip](https://github.com/eyadsibai/beam-tv/issues/264), test [long-press release](https://github.com/eyadsibai/beam-tv/issues/189) and typing recovery, and send library navigation to Cast.
4. **Cast.** Give the queue one home. Show its destination and session in the other views. Verify that switching Remote leaves the film and queue alone. Check group results and stale playback reports.

**Separate decisions.** Evaluate the [optional service](https://github.com/eyadsibai/beam-tv/issues/185) and the [second Linux host](https://github.com/eyadsibai/beam-tv/issues/162) independently. Measure interaction cost before adding permanent shortcuts.

**v0.13 and later.** Make display pairing and distribution easier, then demonstrate measured workflows on real hardware. Reserve picker space for all-room status [#261](https://github.com/eyadsibai/beam-tv/issues/261), launchers for [#265](https://github.com/eyadsibai/beam-tv/issues/265), and Cast for subtitles, audio, presentations and [Move](https://github.com/eyadsibai/beam-tv/issues/140). Start a move on the destination before ending the source when possible. Do not promise exact Plex resume on a shared server. Keep history, notifications, microphone use, automation and guest access opt-in.

## Acceptance checks

Ask someone to lower Sonos without changing the TV, pause a cast from the bar, switch the Remote without moving that cast, and control a speaker with no TV. Record wrong-device actions, errors, extra clicks and hesitation. Compare against the current clients, including experienced keyboard users. Use these checks when reviewing each implementation.

- **Zero wrong-device commands.** Repeat the two-room case with stale polls, a pending slider, a held key, a changed CLI default and a reconnect. Assert which simulated receiver got the next key. Opening a panel, picker or Remote sends no wake.
- **Two clicks from the bar** to mute, play, pause, skip a title or open either window. Test a TV playlist alongside a separate cast, both queue ends, Previous at 10 and 11 seconds, single videos and missing metadata. Check that keyboard focus stays in the panel. One gesture where a bar binding exists. Power and routed volume stay accessible throughout a remote session.
- **Stable controls.** Play a video between press and release. OK remains OK. Test LG picture-off, waiting for audio after wake, a slow or missing TV, CEC without levels, Android with and without ADB, a cast-only device, linked speaker loss and a speaker-only setup.
- **No lost work or accidental text.** Cover paste, malformed YouTube URLs, dead pipe, lost edit acknowledgement, keyboard composition, close/reopen, failed child startup, stale seek replies and cancelled drags. Test keyboard focus, reduced motion, long names, Arabic and vertical bars.
- **Native checks still required.** Use [the hardware checklist](../testing-on-a-real-tv.md#by-hand) for physical touchpad feel, window placement, media keys, real pairing and macOS. Offscreen tests cannot establish those results.

## Review snapshot

The review covered 252 issue records, with 64 open and 188 closed, the milestone lists, relevant discussions and the PR’s desktop, web and Go paths. The [issue index from 21 December 2026](remote/issues-2026-12-21.csv) records the design implications for each open item at review time. Use [GitHub](https://github.com/eyadsibai/beam-tv/issues) for current status. Older issue descriptions can predate the Go port. For example, the bar gestures and single-video TV broadcast already exist.

The running-target experiment used the unmodified PR app. A separate copy added a capture timer for the screenshot. Five PR tests passed in an isolated loopback environment — `TestWindowAfterTVPick`, `TestReviewPanelWaitsForCapabilityBeforeOpening`, `TestSmokeRemoteThenCaster`, `TestSmokeArabicAndOmarchyLanguage` and `TestReviewReopenDuringAcceptedAction`. The browser study was checked separately for interactions and horizontal overflow at 320, 390, 768, 1091 and 1280 px across five platform previews, two languages and twelve setups. These 600 browser layouts only exercise the prototype. Native behaviour still needs separate tests.
