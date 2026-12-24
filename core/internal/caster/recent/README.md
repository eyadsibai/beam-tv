# Recent plays for the command palette

This is the local store and integration interface for the approved small recent-items part of [#274](https://github.com/eyadsibai/beam-tv/issues/274) and [#265](https://github.com/eyadsibai/beam-tv/issues/265). The palette and the playback-confirmation hooks are still to be connected. There is no new public command or setting yet.

## Storage and privacy

Recording starts disabled. A store opened before opt-in creates no state. A confirmation from before the latest opt-in is ignored, even if its storage operation comes later. Once enabled, it keeps the latest 128 confirmed plays, each with a random opaque ID, confirmation time, exact saved device identity and a private source reference. Entries older than 30 days are removed during the next store access, even while disabled. The existing caster state directory contains a separate owner-only `recent/` directory, `records.json` and a lock. The shared file lock serializes read/modify/write and expiry across processes. Writes use private, atomic replacement, and a later access removes temporary files left by an interrupted write. No source is passed to a log or telemetry API.

The list response includes only ID, display title, device name and confirmation time. Local-file labels use the filename. Link and library metadata is made printable and checked for source references, URL components and credential fields. When a label cannot safely be shown, it uses a generic media-type label. Source references and identities stay in the private store or in an explicit playback callback. Callers must supply display metadata, rather than arbitrary device responses or raw credential data.

Disabling can explicitly retain or purge the entries. Clearing or purging an existing history advances a deletion watermark, even when the list is empty, so a confirmation queued before the deletion cannot bring it back. Removing one or clearing all does not change `positions.json`; replay uses the ordinary caster path and its existing resume policy. Replaying an ID needs a current exact matching device name and identity. A missing, renamed, replaced or ambiguous device requires a new user choice. The callback must dispatch to the verified target without a new prefix match, implicit default or fallback. It must hold the same resolved target through delivery and apply the existing library-server identity check. Callback failures are reported in generic words so secrets in driver errors do not escape.

## Connect the confirmed-play lifecycle

When the caster integration is available:

1. Create a `Session` for each logical play request, with the original source and playback options. Do not create another session for preparation, conversion, fallback, retry or polling. A new explicit play or real queue advance gets a new session.
2. Pass the same session to broadcast members. Call `Confirm` once the member is actually playing, with its canonical saved name and identity. The queue's proven-playback transition and the individual broadcast member transitions are the appropriate hooks. Launch acknowledgments and optimistic state transitions by themselves are insufficient. If the TV's app exposes no playback proof, leave it unrecorded until that proof is available.
3. Keep session identity through pauses, resumes and seeks. A session ignores later confirmations for a target already confirmed, including when its first confirmation occurred while disabled, the store was unavailable, or its record has subsequently been deleted.
4. Expose the list, replay, removal, clear and enable/disable interfaces to the palette. Keep private source values out of list/search results, command arguments and diagnostic text. Keep history off until the user chooses to enable it, and offer a purge choice when disabling.

The hooks in `player.go` and `broadcast.go` are being coordinated with the caster clock, readiness and resume work. This isolated package cannot infer true playback from preparation or service status. Before closing #274, add sealed simulator coverage at the actual queue and broadcast transitions, including failed or retried starts, the TV-app path, configuration changes and exact-target replay. No public UI is delivered by the store alone.

The package's sealed Go tests cover opt-in, confirmed-only recording, repeated and concurrent member confirmations, independent repeat plays, title/source privacy, exact-target replay, retention, deletion, explicit disable/purge, cross-process writes, and refusal of corrupt or unsafe state.
