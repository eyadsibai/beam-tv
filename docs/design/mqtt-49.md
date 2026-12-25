# Home Assistant through MQTT (#49)

**Approved.** The initial bridge uses Home Assistant MQTT entities, explicit exports, a foreground command and an optional Linux user unit. Broker connections require verified TLS except for explicitly enabled plaintext over loopback. State omits media links and titles. One-shot commands are best effort. The client is Eclipse Paho Go v1.5.1 (EDL-1.0), pinned and vendored. URL casting and wireless screen control stay out of this phase. See [the setup guide](../using-beam.md#home-assistant).

Users can opt in to sharing Rimokon's configured TVs, speakers, scenes and casting state with Home Assistant. The existing CLI and remotes continue to work independently.

## What Home Assistant would see

Home Assistant's documented MQTT discovery platforms include switches, numbers, selects, sensors, buttons and scenes. The supported-platform table has no MQTT `media_player` component. Start with a device in Home Assistant containing these entities, with one device per configured TV or speaker and a separate group for Rimokon's scenes. A native MQTT-discovered media-player entity would require a separate integration. [Home Assistant MQTT discovery](https://www.home-assistant.io/integrations/mqtt/#mqtt-discovery)

| Entity | State | Allowed actions in the first delivery |
| --- | --- | --- |
| TV | Observed power, selected app when known, volume/mute if available | Explicit power on/off, absolute supported volume, mute and configured app selection |
| Speaker | Observed volume/mute and playback where supported | Absolute supported volume and mute, optional play/pause |
| Casting | Queue state, position/duration and target, where known | Play/pause/stop for the exact active session |
| Scene | Named configured scenes | Activate a reviewed scene by its opaque ID |

A linked audio output is represented once. Commands from a TV entity follow Rimokon's existing linked-speaker routing. A speaker-only home is a complete setup. Hide controls whose driver cannot safely perform them. A dB output keeps its own unit and range when available. Unknown telemetry is unavailable, and a refused command leaves the last observed state unchanged.

## Transport and lifecycle

- `rimokon mqtt` is a foreground command. An explicit `rimokon mqtt install` could enable a Linux per-user systemd service, following the MPRIS lifecycle. macOS service packaging can follow a working Linux roundtrip. No service is enabled by ordinary setup or installation.
- The user configures one broker endpoint and its credentials. Verify TLS certificates and hostname by default. Use an explicit local-only exception if the user chooses one. Keep credentials in a private credential file or OS credential facility, separate from public discovery topics, command arguments and logs. No desktop listener or Rimokon cloud relay is needed.
- Assign an opaque persistent installation ID and stable private IDs to the exported device records. Discover only an explicit allowlist of configured devices/scenes, using Home Assistant's discovery prefix. Retain discovery configuration and availability, republish on Home Assistant birth, and remove stale retained configurations when a device is forgotten or export is disabled. A broker’s last-will message marks the service offline on a dropped connection. [MQTT availability and retained discovery](https://www.home-assistant.io/integrations/mqtt/#using-availability-topics)
- Read a bounded, coalesced snapshot of configured devices, initially on a modest interval. Share the status contract/cache if #185 supplies it. Never scan the LAN, wake or pair as part of polling. Distinguish an off device from an unreachable device and an unavailable field.
- Use separate command and state topics under the installation ID. The broker ACL permits the Home Assistant account to write only selected command topics and read the selected state topics. Rimokon's account publishes its own discovery/state and subscribes only to its configured command set. No shell strings, wildcard room selection, arbitrary app parameters or ability to change Rimokon settings.
- Bind each command to the exact configured device identity and configuration generation. A forgotten, changed or ambiguous target is unavailable until the owner reviews it. Reuse normal driver capability checks, routing, volume policy and scene validation. Report observed results, including refusal, rather than optimistic state. Keep command delivery bounded, with no automatic replay after an uncertain outcome. Use non-retained commands with a clean MQTT session and no queued offline actions. For one-shot actions such as scenes, use best-effort delivery initially, and do not pretend that an absent acknowledgement means they did not run. [MQTT command expiry](https://www.home-assistant.io/integrations/mqtt/#using-the-message-expiry-interval-option)

## Explicit URL casting

The issue proposes casting a URL through an automation. Keep this separately enabled, with only HTTP(S) input and the existing caster validation and target/media-origin restrictions. The broker receives the URL by design. Disclose that and keep it off retained messages, state, argv and logs. Pass it through a typed command or private stdin path. Reject local paths, arbitrary subprocess arguments and unknown targets. Leave wireless display control out of the first delivery.

## Acceptance plan

Use a local MQTT broker and sealed Go contracts with TV/speaker simulators. In a hosted Home Assistant fixture, show native discovery entities, an explicit TV power-on and a named scene reaching exactly the selected simulator. Test linked and speaker-only homes, unknown state, invalid commands and wrong targets, device/scene changes, stale retained messages, restart/reconnect, broker authentication and certificate failure, duplicate delivery, offline command discard, and secret redaction. Measure polling overhead alongside the existing bar/remote cases. Real-device checks belong to the lead's separate acceptance.

## Original recommendations

1. **Entity shape.** Approve native MQTT devices made of supported entities now? I recommend this and leaving a custom media-player integration for a later decision.
2. **Export and service.** I recommend explicit per-device/scene export, a dedicated broker ACL and opt-in Linux user service, with verified TLS by default. Approve a local-only plaintext exception?
3. **State and commands.** I recommend minimal observed state with no media titles or sources, no retained/offline commands, and no automatic replay. Approve best-effort one-shot scene activation initially?
4. **Casting.** I recommend URL casting as a separately enabled automation capability after the read/control/scene acceptance passes. Approve this phased delivery and defer wireless screen actions?
5. **Dependency.** Evaluate a maintained, small MQTT client, pin/vendor it and measure its footprint before approval. I recommend avoiding a new custom MQTT protocol implementation.
