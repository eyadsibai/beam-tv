# Sound Share and computer audio (#716)

**Proposed, not approved**

[#716](https://github.com/eyadsibai/rimokon/issues/716) covers the TV as a Bluetooth audio receiver. First name the activity, then provide an explicit way to leave it. Treat routing computer audio as a separate feature related to [#279](https://github.com/eyadsibai/rimokon/issues/279), whose music-file and folder work has its own lane. This proposal is based on the issue, public sources and current code.

## Evidence and limits

The owner observed the following on an LG C1 running webOS 6 on December 22, 2026 ([issue evidence](https://github.com/eyadsibai/rimokon/issues/716)).

- The foreground ID was `com.webos.app.btspeakerapp` while another person's device used Sound Share.
- Launching that ID opened the Sound Share screen, inviting a Bluetooth connection and displaying the TV's Bluetooth name.
- SSAP close returned `403 access denied`. Switching to an input left the screen. The source did not return during the next 20 seconds. The Bluetooth connection itself was not measured.
- Delete Connection History affects wireless devices collectively. Rimokon must never use it to end one session.

LG's [webOS user guide](https://kr.eguide.lgappstv.com/manual/w20/atsc/Contents/share/btspeaker_k_u_b/enga/w50__share__btspeaker_k_u_b__enga.html) describes receiving Bluetooth audio from a smart device, with Sound Share in Home Dashboard. The computer is the audio source and the TV the sink. TV Sound Mode Share (sharing sound processing with a soundbar) is a different feature.

There is no demonstrated public SSAP endpoint for Sound Share's peer or Bluetooth connection state on the C1. The LG `Status` currently asks for power, foreground app and volume ([driver.go](../../core/internal/drivers/lg/driver.go)). Its [pairing permissions](../../core/internal/drivers/lg/tv.go) do not establish a dedicated Bluetooth API. The [webOS OSE Bluetooth2 reference](https://www.webosose.org/docs/reference/ls2-api/com-webos-service-bluetooth2/) describes local LS2 services, and [webOS Homebrew](https://www.webosbrew.org/pages/luna-service-comwebosservicebluetooth) describes older private Luna permissions. These are research leads. Consumer-TV availability and ordinary SSAP access remain unproven. For example, OSE's `device/getStatus` cannot simply be given an `ssap://` prefix. Community [SSAP code](https://github.com/snabb/webostv/blob/master/mmisc.go) lists old Bluetooth methods as TODOs. `api/getServiceList` may help an authorized investigation, but service presence cannot establish permissions or response semantics.

The screen text is useful manual evidence. Screenshots may expose private device names or miss a connected peer. Avoid screenshot/OCR-based inference, private Luna access, root, Developer Mode and permission escalation. A normally paired read-only endpoint needs sanitized replies, model/firmware, permissions and failure behavior before it can be added.

Samsung documents incoming Bluetooth audio on some models under [Music Wall](https://news.samsung.com/in/diy-easy-steps-to-use-the-music-wall-feature-on-samsung-smart-tv). Android's [Bluetooth services documentation](https://source.android.com/docs/core/connect/bluetooth/services) describes A2DP source/sink roles. Confirm actual receiver mode and control capabilities per TV model before supporting either brand.

## 1. Show the activity

Reuse [shared/apps/favourites.go](../../core/internal/shared/apps/favourites.go) and LG's system titles in [drivers/lg/apps.go](../../core/internal/drivers/lg/apps.go). Register `Sound Share (Bluetooth speaker)` as a system screen for its exact LG app ID. `rimokon status --json` already exposes `tv.app`, `app_name` and `app_builtin` ([status.go](../../core/internal/cli/status.go)). Preserve the ID and supply the built-in name/translation key. Keep the existing machine-readable `app:` line in `rimokon tv status`, adding a human-readable label for this screen. Recognize explicit named and exact-ID LG requests, even when launch points omit the system app. Preserve the TV's launch refusal on unsupported models and keep it out of default favourites.

The bar and Remote already use shared status ([Service.qml](../../.config/omarchy/plugins/eyad.rimokon/Service.qml), [RemoteWindow.qml](../../apps/linux/RemoteWindow.qml)), as do the [Mac app](../../macos/Sources/) and [web remote](../../core/internal/web/web.html). Follow the [approved Remote design](remote-controls.md#what-goes-where), including the current Linux app layout when implementing. Give the status label English and Arabic translations where used. Put deliberate session controls in Remote's More/Inputs. Preserve the selected TV/speaker and everyday volume target.

| Fact | Evidence needed | Invalidation |
| --- | --- | --- |
| Sound Share visible | Fresh foreground reply with exact ID | Clear on another app/input or standby. Unknown on lost/refused reply. |
| Incoming Bluetooth source connected | Role-specific TV reply confirming a connection | Unknown on unavailable/stale evidence. Only an explicit negative reply means disconnected. |
| Computer's Bluetooth audio profile connected | Locally verified selected device and profile | Unknown on local service loss or changed identity. Verified profile loss means disconnected. |
| Computer's audio routed there | Verified desktop output and intended stream destinations | Clear on route change. Unknown on audio-service loss. |

The first two stages can establish the foreground fact alone. Both the waiting screen and a connected phone may have the same ID. Say `Bluetooth connection unknown` where relevant, and do not infer a peer, playback or disconnection from an app ID. Keep observations scoped to current TV/connection generation; clear stale values on target change, disconnect and re-subscribe. Read-only status must remain bounded and non-waking. It never scans nearby devices, enables Bluetooth, opens Sound Share, requests pairing or changes audio.

## 2. Leave Sound Share

`rimokon close <name|id>` resolves an app, reads foreground, calls `Quit` and recalls the previous app after successful close ([cli/apps.go](../../core/internal/cli/apps.go)). LG's [closeApp](../../core/internal/drivers/lg/apps.go) uses `system.launcher/close`, with a DIAL fallback for particular DIAL-launched apps. The [previous store](../../core/internal/shared/previous/previous.go) consumes a per-TV note, up to 12 hours old, of what was on screen before Rimokon opened an app. It cannot establish the last input before a phone independently opened Sound Share.

Proposed explicit `rimokon close Sound Share` or `rimokon tv close com.webos.app.btspeakerapp` behavior:

1. Read foreground with a bounded deadline. If another app is visible, return successfully saying Sound Share is not on screen. If foreground is unknown, refuse with a clear reason. Ordinary app close on other targets retains its existing semantics.
2. Try ordinary close and verify departure if it succeeds. The observed 403 permits consideration of a fallback. For a timeout or other refusal, report the error without switching inputs. Re-read foreground immediately before fallback; stop if it changed or is unknown.
3. An automatic fallback requires a conditional switch that the TV rejects if Sound Share is no longer foreground at execution. LG's current `SetInput` is unconditional, so this path requires explicit input selection. A foreground re-read or a check after switching cannot protect a newer selection. A future conditional driver could offer the last verified input tied to this TV and this Sound Share activity, still present and connected in `getExternalInputList`. For example, an HDMI input observed immediately before Rimokon opened Sound Share while an existing client continuously tracked the activity. Keep such a note private, short-lived, invalidated at exit or loss of continuity. A short-lived CLI cannot prove continuity across an unobserved gap using an app ID and timestamp. A stale navigation record or first available input is insufficient. Without reliable prior input, return nonzero and say `Sound Share cannot be closed directly. Choose an input with rimokon input.` The GUI can offer its normal input picker, or propose a verified previous input for the user to confirm. A standalone CLI with no continuity proof initially takes this explicit-selection path. Do not add a watcher just to remember inputs. Preserve explicit `--home` intent: a Home fallback needs hardware proof that Home leaves Sound Share, and never substitutes HDMI.
4. After explicit selection, use `SetInput` (`tv/switchInput`) on the selected TV. For a supported automatic fallback use only the conditional operation. Verify the requested input appears within a bounded wait. On success, report `Left Sound Share for HDMI 1. Bluetooth connection unknown.` using the actual input label. If another screen wins a race or the switch cannot be verified, report the incomplete action without further switching. Consume the navigation note only after verified exit. Exit 0 for a verified close, the verified fallback, or initial absence of the screen. Otherwise exit nonzero. Never print a false `closed` or `disconnected` message.

Leaving the screen may still leave a phone connected or able to reconnect. Any future per-peer disconnect needs a separately selected peer, a proven endpoint and explicit authorization. Do not clear connection history, unpair devices, power-cycle the TV, or toggle Bluetooth to force a disconnect. Keep peer identities out of shared status, logs and bundles by default.

## 3. Optional computer audio route

Use local OS facilities with explicit Start and Stop, no new network listener or required daemon. Keep the host route distinct from Rimokon's existing TV/speaker volume target. Opening Sound Share, pairing, connecting and moving audio are separately authorized steps. Agree the command syntax and routing scope before implementation. Document commands and any new status fields alongside the code in README, docs, the Rimokon skill and affected clients.

### Linux

BlueZ [Device1](https://bluez.readthedocs.io/en/latest/device-api/) exposes pairing, `ConnectProfile`, `DisconnectProfile`, `Connected` and service UUIDs. Pairing can need an agent and user confirmation; use the existing OS pairing UI first. Generic connect/disconnect acts across profiles. Prefer the verified remote A2DP Audio Sink profile. `Connected` and a successful disconnect request alone cannot prove the audio transport state. Observe [MediaTransport1](https://bluez.readthedocs.io/en/latest/media-api/#mediatransport1-hierarchy) for the matching device/profile and idle/streaming state, without acquiring the OS transport. A connected sink can be idle.

[WirePlumber's Bluetooth monitor](https://pipewire.pages.freedesktop.org/wireplumber/daemon/configuration/bluetooth.html) creates PipeWire nodes for BlueZ audio devices, subject to session and configuration. Match the output to a user-confirmed Bluetooth identity. Name, TV LAN address, Wi-Fi MAC and transient node IDs cannot uniquely establish that identity. Refuse ambiguous matches, absent profile/sink, or an inaccessible user session before routing. Preserve preexisting connections.

The [screen Sound interface](../../core/internal/screen/screen.go) and [Pactl adapter](../../core/internal/screen/programs.go) handle sink enumeration, default selection and stream moves. Reuse this narrow adapter after verifying identity/policy. Default selection may persist and need not move existing streams ([wpctl manual](https://pipewire.pages.freedesktop.org/wireplumber/man/wpctl.html)). Snapshot the original automatic/explicit default policy and routes of streams the user authorizes Rimokon to move. Numeric node IDs or the default-sink name alone may be insufficient to restore policy. Let the owner choose selected streams versus all desktop audio. Prefer existing optional OS tools or a small local API adapter, with no required new dependency, privileged changes or forced profiles.

### macOS

Apple documents [manual Bluetooth pairing and audio output selection](https://support.apple.com/en-euro/guide/mac-help/blth1004/27/mac/27). Support that flow first. For an already connected, user-selected output, the native Mac app could enumerate output-capable devices by stable Core Audio device UID, check that `kAudioHardwarePropertyDefaultOutputDevice` is settable, and use `AudioObjectSetPropertyData`. Wait for the HAL notification then re-read because the change can be asynchronous ([Apple API](https://developer.apple.com/documentation/coreaudio/audioobjectsetpropertydata%28_%3A_%3A_%3A_%3A_%3A_%3A%29)). Leave system sound effects and app-specific outputs independent. Apple's [IOBluetooth openConnection](https://developer.apple.com/documentation/iobluetooth/iobluetoothdevice/openconnection%28_%3Awithpagetimeout%3Aauthenticationrequired%3A%29) opens a baseband connection, which does not establish programmatic access to the A2DP profile. Validate supported macOS versions, permissions and actual output switching before automating. Use public APIs, with manual System Settings fallback when unavailable. Avoid private APIs, Accessibility automation and required third-party tools.

### Ownership and restoration

- Before changes, verify receiver identity, confirm intended scope, and save prior Bluetooth/profile state, desktop policy and authorized stream routes in atomic user-private state. Serialize Rimokon's competing audio sessions, including wireless-screen audio. Refuse overlapping ownership. Bluetooth identity is local host state independent of Rimokon's network pairing keys. A connect can itself trigger OS audio policy changes. Include that possibility in the consent and save recovery state before connecting, then check the route again.
- Start only routes to a verified ready sink and is idempotent for the same route. Partial failure attempts bounded rollback of Rimokon's changes and retains recovery state if restoration fails. Confirm actual output and stream routing before reporting success. Never implicitly send a test tone or capture the microphone.
- Stop restores only changes Rimokon owns whose current state still matches what it set. Respect newer manual/app selections and preexisting connections, including when a new selection happens to use the same sink. If ownership cannot be established, require user recovery instead of automatically restoring. If a sink vanished or service restart makes identity/policy ambiguous, report pending recovery and allow the user to choose, using stable identities rather than stale IDs. Cancel, service loss and process restart use the same recovery record. Disconnecting a profile Rimokon established requires an explicit request after restoring audio. Keep pairing intact.
- Keep private addresses, discovered names, passkeys and audio out of logs, argv, exported settings and support bundles. Store only necessary local identity/ownership data with user-only permissions. Use OS authentication prompts; Rimokon never approves pairing on behalf of the user.

## Evidence gates and tests

First implementation PR after approval covers stages 1 and 2. Extend the [LG Go simulator](../../core/internal/sim/lg/ssap.go), which already supports foreground subscriptions, close, inputs, switching and refusals. Model the observed app ID and 403, launch-point omission, and independent foreground changes/delays. Keep test-only Bluetooth truth separate from foreground; do not invent a production SSAP endpoint. Run test-first and plant old behavior in sealed simulator contracts with synthetic device identities, scratch HOME/XDG and `RIMOKON_NO_DISCOVERY=1`.

| Contract case | Required result |
| --- | --- |
| Waiting screen vs active source (sim truth only) vs other app | Same label for both Sound Share states, no fabricated connection or playback. Status sends no writes. |
| Refused/lost foreground, standby, target change, stale event | Clear or mark unknown. Never act on an old target. |
| App omitted from launch points, unsupported model | Explicit named/ID resolution, preserve refusal, no default favourite. |
| 403 close, verified prior input | On current LG ask for a selection. Send no switch until the user chooses. Preserve the raw app ID. |
| A different screen wins after the last foreground read | A conditional fixture rejects the switch. No retry. An unconditional fixture makes no automatic switch. |
| Normal close, timeout, other error, wrong app, unknown input, `--home` | Preserve ordinary semantics and Home intent. Zero speculative switches. |
| Removed input, changed foreground, delayed/refused switch, return to Sound Share | Bounded check and report uncertainty without repeated switching. No phone pairing or host audio change. |
| Mocked Omarchy/Linux Remote, Mac and web status/pipe | Label, translation, selected TV and stale-state invalidation. Existing output/playback targets preserved. |

The lead's separately authorized hardware check must observe waiting, consenting connected source and disconnected states. Record sanitized protocol fields, model/firmware and timings; verify close refusal, switch to known input, whether Home works, actual source profile loss and whether it reconnects beyond the original 20 seconds. Check ordinary SSAP read-only capabilities. Keep unknown when no peer signal is available. Restore the starting TV and source state. No real-device tests in the implementation workflow.

The separate audio-route milestone needs fake BlueZ/audio/HAL services for ambiguous identity, pairing refusal, missing/late sink, asynchronous property change, unsupported control, default policy/stream moves, manual override, partial failures, disconnect/restart and failed restoration. Assert no unexpected writes/disconnects or private data in logs/argv. The lead validates Linux and macOS routing and restoration with consent before claiming support. Compare Bluetooth against the future #279 live-audio cast path and wireless-screen audio using a synthetic marker. Measure median/p95 time to first audible sound and source-to-speaker latency, dropouts and recovery. Record model, codec, OS and route. No guaranteed latency until measured.

## Decisions requested

1. Approve the shared label and explicit unknown connection state, including read-only status and stale-state handling.
2. Require explicit input selection on current LG. Reserve automatic fallback for a future conditional switch with verified foreground and prior input. Preserve `--home` intent and describe screen exit without claiming Bluetooth disconnection.
3. Ship these two simulator-backed parts first after the lead's hardware check. Additional normally paired connection signals and per-peer disconnect need evidence and separate approval.
4. Keep host routing optional and separate from #279's file/folder work. Begin with manually paired receivers. Decide all desktop audio versus selected streams, and whether any new optional tools are acceptable. Explicitly authorize each connection/routing change and protect prior policy and user choices.
5. Linux first and native Mac support after public-API proof, with manual fallback. Investigate Samsung/Android by model later. Choose release milestones after evidence gates; keep #716 in Later for now.
