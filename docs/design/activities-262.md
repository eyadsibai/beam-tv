# Reversible activities (#262)

**Proposed, not approved**

An activity runs a room's existing scene and records the changes it can safely put back. The first implementation targets one named TV and its linked speaker. Plain scenes keep their current behavior.

```text
rimokon -t =living activity movie
rimokon -t =living activity status
rimokon -t =living activity stop
```

## Starting and stopping

- Reuse scene parsing and validation. Resolve the exact configured TV, actual audio output and scene revision before doing anything. Produce a plan with the steps, what can be read/restored, and any unsupported property. Begin with reversible driver operations on power, app, input, volume and mute, plus waits. Require an explicit decision before an unrestorable action. A scene with arbitrary subprocesses, casting, text or nested activities is outside the first phase.
- Store a private per-activity journal with opaque ID, exact device identity/configuration generation, property, prior observed value, requested value, confirmed applied value and step outcome. Before mutation, write the intent atomically. After a successful operation, confirm the resulting value where the driver can read it. A failed or ambiguous write records uncertainty. No action is automatically retried after a lost reply.
- Use a lock per physical output, shared by every Rimokon writer, including direct commands and remote sessions. Hold it from the last read through the conditional restore and its acknowledgement. Unrelated outputs remain independent. On `stop`, read each owned property again and restore in reverse order only when its current value still equals the confirmed applied value, the configured device identity is unchanged and the normal safety policies allow restoration. A different value, missing reading or changed target leaves that property alone and appears in the result. A second stop is safe.
- A local lock cannot exclude a handheld remote. Automatic restoration requires a device-side conditional write against the observed revision or equivalent ownership proof at the moment of mutation. If the driver can only read and then write, skip that property and offer a separate, explicit manual action. A second read alone cannot guarantee preservation.
- Power is special. If an activity woke a previously off TV, only consider turning it off if the activity still owns the active state and no independent change indicates someone is using it. Skip power-off when ownership is uncertain. Restore the same linked speaker, never whichever audio output happens to be selected later. Volume limits apply to restoration too.
- A failure partway through startup offers to restore the earlier confirmed changes through the same routine. A process crash or signal leaves its durable journal. On the next invocation, report unfinished or uncertain work and let the user choose recovery. A value equal to the recorded result is evidence for conditional restoration, but cannot distinguish a person who changed a setting and changed it back. Do not claim stronger ownership than the device can report.

Store the journal separately in per-user private state. The existing wireless-screen undo logic demonstrates why recording prior state before an operation and restoring only owned resources matters. Reuse its tested recovery principles, and avoid a general rollback abstraction until the LG scenario passes. See [#216](https://github.com/eyadsibai/rimokon/issues/216) and [the screen implementation](../../core/internal/screen/).

## Acceptance before expanding drivers

Start with an LG simulator and a linked speaker simulator (no real hardware). Run a movie scene, change volume externally during it, and stop. The previous app/input is restored only if still owned, and the changed volume stays at the user's value. Add failed app launch, pre-existing on TV, unknown prior app, changed link, cancellation between journal and mutation, crash/restart in each journal state, competing activity, later cap, manually changed power/app, and repeated stop. Watch through the sealed simulator for exactly the intended target and no extra wake or playback actions. Only expose capabilities with verified read/set/restore behavior per driver.

Pause the fake between the final volume read and restore. A competing Rimokon write must wait, then win. A change from the simulated physical remote must invalidate the conditional write. On a driver without that condition, assert zero automatic restores.

A plain `rimokon undo` for the last successful individual volume/input/app change could reuse the same journal model once activity recovery is proven. It should remain explicit and bounded to a single operation.

## Decisions for the maintainer

1. **File format.** I recommend using the existing scene file with `rimokon activity NAME` as the reversible execution mode. Approve reusing the existing scene file?
2. **Unrestorable steps.** I recommend previewing and refusing them by default, with an explicit best-effort flag only for supported operations whose previous value can't be read. Approve skipping unknown properties rather than guessing a restore value?
3. **Failure and power.** I recommend offering recovery on partial startup, never replaying an uncertain write, and conservative conditional power-off. Should a noninteractive start failure restore earlier confirmed changes immediately, or leave the journal for explicit `stop`? I recommend restoring earlier unambiguous reversible changes and reporting anything left.
4. **Scope.** I recommend one activity per physical output, one LG + linked-speaker acceptance path first, then other validated drivers. Approve deferring multi-room activities and last-command undo until that is verified?
