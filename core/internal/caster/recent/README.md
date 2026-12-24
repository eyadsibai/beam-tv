# Recent plays for the command palette

This is the local store and integration interface for the approved small recent-items part of [#274](https://github.com/eyadsibai/rimokon/issues/274) and [#265](https://github.com/eyadsibai/rimokon/issues/265). Use `rimokon cast recent --json` for the display-only list. The palette and interactive replay are separate work.

## Storage and privacy

Recording starts disabled. A store opened before opt-in creates no state. A confirmation from before the latest opt-in is ignored, even if its storage operation comes later. Once enabled, it keeps the latest 128 confirmed plays, each with a random opaque ID, confirmation time, exact saved device identity and a private source reference. Entries older than 30 days are removed during the next store access, even while disabled. The existing caster state directory contains a separate owner-only `recent/` directory, `records.json` and a lock. The shared file lock serializes read/modify/write and expiry across processes. Writes use private, atomic replacement, and a later access removes temporary files left by an interrupted write. No source is passed to a log or telemetry API.

The list response includes only ID, display title, device name and confirmation time. Local-file labels use the filename. Link and library metadata is made printable and checked for source references, URL components and credential fields. When a label cannot safely be shown, it uses a generic media-type label. Source references and identities stay in the private store or in an explicit playback callback. Callers must supply display metadata, rather than arbitrary device responses or raw credential data.

Disabling can explicitly retain or purge the entries. Clearing or purging an existing history advances a deletion watermark, even when the list is empty, so a confirmation queued before the deletion cannot bring it back. Removing one or clearing all does not change `positions.json`; replay uses the ordinary caster path and its existing resume policy. Replaying an ID needs a current exact matching device name and identity. A missing, renamed, replaced or ambiguous device requires a new user choice. The callback must dispatch to the verified target without a new prefix match, implicit default or fallback. It must hold the same resolved target through delivery and apply the existing library-server identity check. Callback failures are reported in generic words so secrets in driver errors do not escape.

## Playback confirmation

The queue creates a session for each play, including a new queue item or
a repeat. Preparation, fallback, conversion and seeks keep that session.
A broadcast shares one session and confirms members independently.
Only the existing playback checks in `player_follow.go` and
`member_follow.go` can record a session. A launch acknowledgement on its
own is insufficient. Unnamed targets and unavailable storage are skipped.

See [the user guide](../../../../docs/using-beam.md#subtitle-timing-and-recent-plays)
for the recording controls. The command exposes no replay action. Any future
replay must verify the exact device and library identity before dispatch.
