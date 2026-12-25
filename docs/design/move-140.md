# Move playback to another TV (#140)

**Built.** Files and library videos came first, then songs, links, YouTube, other apps, `--off` and **Move to…**. What follows is the plan as it was written; [the guide](../using-beam.md#move-playback-to-another-tv) says what moves today.

The first delivery moves one file that Rimokon is actively casting. The source keeps playing until the chosen destination has confirmed playback of that file. A failed destination start leaves the source playing.

```text
rimokon -t =living move =bedroom
```

## A safe handoff

1. Resolve both exact configured devices and show them to the user. Read the source's owned cast session, queue item identity and fresh position. Check the destination's reachability, power, playback capability and occupancy. Initially require the destination to be on and free. A missing or stale source session, ambiguous room, active broadcast, unknown item or destination already playing gets a clear refusal before any mutation. A wake or replacement would be a separate explicit choice.
2. Give the destination its own cast session and target-restricted private media URL. Reuse the existing per-kind media preparation and compatible shared-stream logic when safe. If conversion is needed, prepare it while the source plays. Keep private source paths and credential-bearing links out of the destination's command and user-facing logs. Reuse the caster's existing safe input path. Before staging, require a conditional load that succeeds only while the destination is still idle at the observed revision. A new occupant during conversion cancels the move without a stop or replacement. The existing DLNA `Load` unconditionally stops earlier media, so it does not qualify. Stage the current file with a position sampled as late as the destination can accept it. Keep the source session and queue unchanged during staging.
3. Wait for the destination's backend to report the **correct owned item playing**, with the expected session identity and a usable position near the requested point. An accepted load alone is insufficient. If the renderer cannot verify this, the move is unsupported in the first delivery. Re-sample/seek the destination before committing when supported and the position drift is material. Allow a small disclosed overlap while confirming playback. No seamless or gap-free claim until measured.
4. Revalidate the source session, exact current item and configuration generation immediately before the stop. If the source progressed to a new item, changed hands, or became uncertain, leave it alone. Clean up only media the handoff still owns at the destination. Require a conditional stop bound to the original session and item at the receiver. If another controller takes over between the last read and stop, the stop must have no effect. The same rule applies to destination cleanup. A local lock or the current unconditional DLNA `Stop` cannot guarantee this. Check both capabilities at preflight and refuse an automatic move before either TV changes if either guarantee is absent. Transfer the queue/resume ownership to the destination once the stop outcome is known. Preserve a durable handoff record so recovery cannot stop an unrelated session.

An unsuccessful destination load, timeout, unsupported seek, wrong media URI or cancellation before confirmation cleans up only the destination's owned staging session. The source remains playing. If the destination starts but stopping the source fails or its reply is lost, report that both TVs may be playing and offer explicit controls. Do not blindly replay an uncertain stop. A later `--off` can power off the source only after its stop is confirmed, with the user explicitly asking and the same source identity/state still verified.

## Scope and UI

Begin with Rimokon-owned files and one source and destination, using simulator-backed DLNA/Cast combinations where media identity, position and playback confirmation are available. A separate follow-up can extend to Rimokon-owned web links with the same origin and credential restrictions. The bar, Remote, Mac app and web can use a shared **Move to…** action with the destination and current step visible. Never choose the destination from a later default change.

YouTube exact moves require a verified video identity and position at both ends. App-only information from Netflix/Shahid/Plex cannot prove the same content resumed. An app switch or input switch would need its own honest acceptance and wording. Exact Plex resume belongs to #141. Keep those paths separate until their capability evidence is available.

## Acceptance plan

Use sealed simulators and a real small local video fixture. Verify a source remains active across destination conversion/load, delayed `PLAYING`, failure and disconnect. Assert stop occurs only after correct destination media and position confirmation. Test wrong URI/session, destination already occupied, stale source status, source next/prev/user stop during move, changed default or configured identity, cancellation/restart at each handoff step, lost stop reply, duplicate command and explicit `--off`. Assert no unrelated media stopped, no resume position overwritten by an old watcher, and private media tokens remain target restricted. Inject external playback after preflight but before load, then separately after final source validation but before stop. In both cases the newcomer must keep playing. Exercise refusal on unguarded transports before any mutation. Measure overlap and position error. The lead later verifies actual devices with permission.

## Decisions for the maintainer

1. **Scope.** I recommend starting with single-target Rimokon-owned files, then compatible links, and deferring YouTube/app/input moves until their own proof. Approve this boundary?
2. **Destination.** I recommend requiring an on, free and explicitly selected destination first. Approve deferring wake and replacement choices?
3. **Timing.** I recommend the source plays until confirmed destination playback, allowing brief overlap and reporting position error. Is a configurable tolerance needed, or should we set an initial measured threshold after simulator trials? I recommend measuring first.
4. **Queue and failure.** I recommend transferring the current item and remaining Rimokon queue only after the source stop is confirmed, with durable recovery and explicit handling if both keep playing. Approve deferring `--off` until normal handoff acceptance passes?
