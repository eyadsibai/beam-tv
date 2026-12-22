# Subtitle offset transport and integration (#268)

The [approved subtitle design](https://github.com/eyadsibai/beam-tv/issues/268#issuecomment-7951161247)
calls for a cumulative delay on the current queue item. A positive adjustment
delays the captions and a negative adjustment advances them. The video's
playback must continue when an offset is requested.

This checkpoint implements the timing and immutable caption primitives. The
public command, queue integration, status and Cast controls await coordination
with the current player and broadcast changes.

## Timing primitive

The per-item value is an integral count of milliseconds. The zero value
keeps the original timing. A signed decimal adjustment such as `+0.5`
changes that value by half a second. `reset` returns it to zero. Invalid
adjustments leave the prior value intact. The parser uses the representable
duration range and rejects an overflowing cumulative adjustment.

A renderer's caption data is derived from the original SRT or VTT. For a
stream beginning partway into the source, each timestamp receives the
item's delay minus the actual start of the stream in the source timeline.
Cues ending before the stream starts are removed and crossing cues begin
at zero. Cue settings and WebVTT metadata are preserved. Malformed timing
that cannot be represented is left intact. The existing conversion-only
shift and its parity fixtures are maintained.

The tests prove that seeking and preparing another conversion can derive
different caption data from the same original without compounding the
offset or modifying the file. A test-only explicit load publishes the
derived data through the existing private media server. Two loads have
distinct tokens and independent caption bytes. Revoking the prior token
leaves the new asset available.

## Receiver capability experiment

The tests use only the sealed native DLNA and Cast simulators.

| Probe | Observed result |
| --- | --- |
| DLNA Load with the same video URI and a different subtitle URI at a playback position of 20 s | Stop and SetAVTransportURI are sent, the receiver is stopped and its position resets to zero |
| Cast EDIT_TRACKS_INFO carrying a replacement subtitle URL | INVALID_REQUEST / INVALID_COMMAND |
| Cast after the refused caption command | Same media session and video URI remain PLAYING, and the reported clock advances |
| Cast explicit LOAD with a new track URL and the previous playhead | A new media session advertises the new caption URL |
| DLNA explicit load with the new caption URI | The updated metadata is advertised and playback can start |

The initial capability probes failed in both protocols. DLNA's existing
Load operation interrupted playback, and Cast's caption-only replacement
was refused. The passing characterization tests pin those observations.
The simulators expose transport state and metadata. Actual subtitle
rendering and live caption replacement on hardware remain unverified.

The first supported behavior should therefore record the pending offset
and apply it on the next explicit load. The offset command should issue
no media reload, pause, stop, seek or other device request. A future
receiver-specific live implementation needs positive evidence that its
caption replacement holds the same video session and playhead.

## Remaining integration

- `core/internal/caster/ready.go` defines the queue item. Add its
  `subtitleOffset` value here. Each newly created item starts at zero.
  Use the same item's value across seeks and conversions.
- `queuePlayer.loadQueue` and `saveQueue` in `player.go` must keep the
  current item's offset with its private queue, with zero for records
  written before this feature. Other queue entries have independent
  values. In `queuePlayer.Do`, update the current item's requested value
  using the validated primitive and refuse an absent item or absent
  subtitles. Mark it pending for the next explicit load. The player and
  broadcast files are held by the merge lead's current caster work.
- `queuePlayer.Status` and `broadcast.status` must report the requested
  offset in signed seconds and whether it is pending. Track the offset
  applied to the currently loaded captions separately. The message for
  a receiver with no proven live replacement should say the adjustment
  will apply on the next explicit load. Do not change the playback clock.
- The video handoff in `queuePlayer.send` and the format/member handoff in
  `broadcast.go` must pass an immutable applied-offset snapshot for an
  explicit load. Direct file seeks that keep the current media session
  retain the existing captions. A seek that explicitly creates a new
  conversion can apply the queued offset on that load. Ordinary
  automatic recovery must preserve the applied caption version until
  an explicit load takes place. Broadcast members retain their own
  active caption versions while sharing any applicable conversion.
- The media server's `Sent`, `SubsPath`, `captions` and `serveSubs`
  in `core/internal/caster/server.go` need the applied-offset snapshot
  and an immutable versioned caption address. Recompute each caption
  stream from the original source with the actual conversion start.
  That computation replaces the existing conversion-start-only shift
  for an adjusted item. A new explicit load must publish a distinct
  caption token/version so the receiver cannot reuse cached old data.
  Retire old assets when the owning load ends. This file is held by
  another open PR.
- Register `sub-offset` in `command.parse`, the service command-word
  list, the cast help and completions once the queue operation exists.
  The CLI parser and usage changes must follow the working service path.
- The Cast controls in `macos/Sources/Beam/CastView.swift` and the
  Linux Cast window need earlier/later/reset actions, the signed
  requested offset and the pending/applied indication. Coordinate
  frontend changes with the Linux application migration. Update the
  README, usage, skills and site when the command is available.

## Verification

Run these from inside Beam's sealed test environment, with discovery
disabled and the hermetic home:

```sh
cd core
BEAM_CONTRACT_STRICT=1 BEAM_NO_DISCOVERY=1 go test -race ./internal/caster -run '^(TestSubtitleOffset|TestItDecidesAsThePythonCastDid|TestAFileAndItsSubtitles)'
BEAM_CONTRACT_STRICT=1 BEAM_NO_DISCOVERY=1 go test -race ./internal/contract/caster -run '^TestSubtitleOffsetTransport'
```

The eventual integration acceptance should verify offset adjustments and
reset while a video is playing, persistence of the current item's value
through an actual conversion seek, a new item's zero offset, pending and
applied status, and no Stop or Load caused by an adjustment request. Test
the chosen applied caption bytes through the real caster server and both
receiver simulators. The lead can later check actual subtitle timing and
uninterrupted playback on hardware with permission.

Missing-subtitle lookup stays a separate consent and provider design.
Whisper is a separate experiment.
