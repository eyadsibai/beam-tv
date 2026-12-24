# Subtitle offset transport and integration (#268)

The [approved subtitle design](https://github.com/eyadsibai/rimokon/issues/268#issuecomment-7951161247)
calls for a cumulative delay on the current queue item. A positive adjustment
delays the captions and a negative adjustment advances them. The video's
playback must continue when an offset is requested.

The command, Linux Cast controls and status expose the next-load behavior
described in [Using Rimokon](../using-beam.md#subtitle-timing-and-recent-plays).
Changing the value makes no request to the TV.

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

Rimokon records the pending offset and applies it on the next explicit
load. The offset command issues
no media reload, pause, stop, seek or other device request. A future
receiver-specific live implementation needs positive evidence that its
caption replacement holds the same video session and playhead.

## Queue and receiver contract

An item in `queue.json` has an optional `subtitle_offset_ms`. Older items
default to zero. Each private media token gets an immutable copy of the
requested offset when it is published. The HTTP handler combines that
value with the conversion start exactly once. It reads the original file,
then converts to WebVTT for Cast when requested. Re-fetching the active
token after an adjustment returns the same captions.

The queue status reports the requested milliseconds and whether they
differ from the current load. A direct seek keeps the same token.
Seeking in a converted stream replaces the token and uses the pending
value. A restart explicitly reloads the current item. A broadcast or an
item without a subtitle track refuses the adjustment.

## Verification

The player tests exercise reset, queue persistence, a new item, and the
absence of a reload or TV command. The DLNA integration test checks the
original captions before a conversion seek and the actual shifted bytes
served afterwards. The receiver probes above cover Cast and DLNA behavior
in the simulators. Only a hardware test can verify what is rendered.

Missing-subtitle lookup stays a separate consent and provider design.
Whisper is a separate experiment.
