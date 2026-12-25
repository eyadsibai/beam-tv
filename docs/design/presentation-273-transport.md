# Photo presentation transport experiment (#273)

This report records the first transport experiment approved in [the design
discussion](https://github.com/eyadsibai/rimokon/issues/273#issuecomment-7949971128).
The tests generate their own 160×120 PNG and JPEG pages and use the native
loopback DLNA and Cast simulators. The initial experiment was test-only. The implementation in the same PR uses the resulting bounded still-video transport.

## Transport findings

| Experiment | DLNA | Cast |
| --- | --- | --- |
| Normal caster file server with a PNG photo | Responds with `video/mp4` | Responds with `video/mp4` |
| Controlled HTTP origin with explicit PNG/JPEG types | Receives exact image type in protocolInfo and fetches all bytes, but metadata class is videoItem | Records LOAD with the image MIME type and generic metadata type 0 |
| Generated two-second H.264 MP4 with yuv420p | Plays it and fetches all bytes | Accepts LOAD and reports PLAYING |
| Pause and hold beyond the clip's duration | Same URI, position and PAUSED_PLAYBACK for 2.5 seconds | Same content ID, position and PAUSED for 2.5 seconds |
| Next, previous, then stop | Loads pages 1, 2, 1 and stops | Loads pages 1, 2, 1 and stops |

The controlled image origin explicitly serves the original picture bytes. The
Cast simulator acknowledges LOAD and records metadata. A separate HTTP request
from the Cast simulator's address verifies the bytes and content type that the
receiver could fetch. DLNA's simulator makes the actual full fetch itself.

The still-video experiment makes one finite clip per page with FFmpeg and
serves it through the existing caster's private file server. FFprobe confirms
the format, codec, dimensions, duration and ten video frames. Both receiver
protocols accept the clips. Pausing the video removes the need for a repeating encoder or a timer
that automatically advances pages. The Cast fixture uses a two-second receiver
duration. The DLNA fixture reports its simulated playback clock, with no
automatic end based on the file's duration. Both simulators expose playback
state and media identity. Actual decoding, retention of the paused frame and
image display on hardware remain open questions.

The experiment admits one selected receiver, denies an unselected loopback
source where distinct addresses are supported, and revokes the previous page's
token when the next page takes its place. A revoked page returns 404. Stopping
an owned page also revokes its token. The probe checks that an occupied media
receiver is preserved, and that next or stop after a foreign media load leaves
the new load in its paused state. A separate sender and private file server
provide the foreign media. Revoking our page and closing our server leaves
that sender's media untouched. The ownership checks use simulator
observations. Product code needs an actual DLNA TrackURI observation and Cast
app/session identity, including refusal before launching the Cast receiver on
an occupied device. A receiver-side media change between a check and command
also remains a protocol limitation.

## Reproducing the experiment

Run inside the sealed test environment with FFmpeg, ffprobe and the native
simulators available. The contract test runner enforces its own network safety
and strict mode requires the media tools.

```sh
cd core
RIMOKON_CONTRACT_STRICT=1 RIMOKON_NO_DISCOVERY=1 go test ./internal/contract/caster -run '^TestPresentation' -count=1 -v
```

The initial strict probes failed on the normal file server's image MIME and
the raw photo's missing video duration. Adding the bounded test renderer
made the MP4 checks green. Before the pause and ownership guard, the tests
also failed on an unheld page and a stopped foreign load.

The local sealed experiment rejected these deliberately broken variants:

- A single-frame MP4 (0.2 seconds) instead of a two-second repeated still.
- Leaving the previous private media token live after the page changed.
- Admitting the unrelated loopback address.
- Loading a page without pausing it.
- Allowing replacement or stop without checking the current owner.

## Recommendation and hardware acceptance

Build the one-TV local photo phase with an explicit page index, independent of
the video queue. Use a bounded pre-rendered clip and pause it after playback
begins as the initial transport candidate. Use the real device media identity
on both navigation and stop, and refuse an occupied receiver before sending any
replacement command. Keep the files in a private, bounded scratch directory,
serve only the selected page and revoke its token on page changes and stop.

The conservative transport candidate needs a directed hardware acceptance
check by the merge lead with the maintainer's permission:

- Check that both a PNG and JPEG become recognisable images on a supported TV,
  with expected orientation, colours and aspect ratio.
- Confirm the pause actually holds the visible page beyond two seconds,
  including while the viewer waits several minutes.
- Move next and previous, then stop. Confirm the prior page returns and
  the current page is released on stop.
- Start with other media playing and decline replacement. Check that the
  original playback continues. Start a presentation on an idle receiver,
  take over with another sender, then request next and stop through Rimokon.
  Check that the new sender's playback continues.

Direct picture transport, bounded PDF rendering, slide formats and
synchronised multi-TV presentation need their own evidence and decisions.


## Local photo implementation

The foreground command is `rimokon present EXACT-TV-NAME FOLDER`. It requires the saved name and configured host, pins one IPv4 address, and keeps the caster's service lock. The chosen media renderer must report idle; Cast also needs an awake, active input and either no app, the backdrop, or an idle Default Media Receiver. There is no force-replacement option.

PNG/JPEG files are copied into a bounded owner-private directory after regular-file, format, dimensions and byte checks. FFmpeg generates a finite silent H.264 page, and FFprobe validates its duration and format before loading. Only the current page has a receiver-bound media capability after navigation succeeds. The implementation checks fresh DLNA transport URI/state or Cast application and media session identity before changing or stopping playback. Cast control messages carry the exact observed media session. A refused replacement LOAD is cleaned up only if either the previous or new page is still confirmed as ours.

The receiver protocols do not provide a compare-and-set operation for every media change. DLNA also cannot identify all native-app or input playback from AVTransport; the user starts on an idle TV. The presentation never opens a preceding native app automatically. The hardware checklist above remains necessary. The video queue, saved positions and caster timing code are independent of the presentation.
