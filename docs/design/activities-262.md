# Reversible activities (#262)

**Approved.** If a noninteractive start fails, recover confirmed changes immediately wherever the driver can do so safely. Report every outstanding step.

An activity runs a room's existing scene and records the changes it can safely put back. The first implementation targets one named TV and its linked speaker. Plain scenes keep their current behavior.

```text
rimokon -t =living activity movie
rimokon -t =living activity status
rimokon -t =living activity stop
```

## Starting and stopping

- Reuse scene parsing and validation. Resolve the exact configured TV, actual audio output and scene revision before doing anything. Produce a plan with the steps, what can be read/restored, and any unsupported property. Begin with reversible driver operations on power, app, input, volume and mute, plus waits. Require an explicit decision before an unrestorable action. A scene with arbitrary subprocesses, casting, text or nested activities is outside the first phase.
- Store a private per-activity journal with opaque ID, exact device identity/configuration generation, property, prior observed value, requested value, confirmed applied value and step outcome. Before mutation, write the intent atomically. After a successful operation, confirm the resulting value where the driver can read it. A failed or ambiguous write records uncertainty. No action is automatically retried after a lost reply.
- Reserve each TV and linked speaker for the duration of an activity so two scenes cannot undo each other. For volume and mute only, hold the ordinary writer lock from the final read through the write and reply for one step. Release it before each wait. Direct keys, app changes and input switches always work. A final read checks whether the app or input still matches.
- The owner asks to restore settings by typing `activity stop`. A handheld remote can still change a value between the final check and the command. Use `activity stop --keep` to keep all changes. Automatic recovery on a failed start still requires a device-side check that the setting was untouched at the instant of the write.
- Power is special. If an activity woke a previously off TV, only consider turning it off if the activity still owns the active state and no independent change indicates someone is using it. Skip power-off when ownership is uncertain. Restore the same linked speaker, never whichever audio output happens to be selected later. Volume limits apply to restoration too.
- A failure partway through startup offers to restore the earlier confirmed changes through the same routine. A process crash or signal leaves its durable journal. On the next invocation, report unfinished or uncertain work and let the user choose recovery. A value equal to the recorded result is evidence for conditional restoration, but cannot distinguish a person who changed a setting and changed it back. Do not claim stronger ownership than the device can report.

Store the journal separately in per-user private state. The existing wireless-screen undo logic demonstrates why recording prior state before an operation and restoring only owned resources matters. Reuse its tested recovery principles, and avoid a general rollback abstraction until the LG scenario passes. See [#216](https://github.com/eyadsibai/rimokon/issues/216) and [the screen implementation](../../core/internal/screen/).

## Acceptance before expanding drivers

Start with an LG simulator and a linked speaker simulator (no real hardware). Run a movie scene, change volume externally during it, and stop. The previous app/input is restored only if still owned, and the changed volume stays at the user's value. Add failed app launch, pre-existing on TV, unknown prior app, changed link, cancellation between journal and mutation, crash/restart in each journal state, competing activity, later cap, manually changed power/app, and repeated stop. Watch through the sealed simulator for exactly the intended target and no extra wake or playback actions. Only expose capabilities with verified read/set/restore behavior per driver.

Pause the fake during a volume restore. A competing volume write waits and then wins. During a scene wait, keys, apps, inputs and volume changes go through. Stopping leaves those later choices in place. A change from a handheld invalidates a device-side restore during failure recovery. Without that check, assert zero automatic restores.

A plain `rimokon undo` for the last successful individual volume/input/app change could reuse the same journal model once activity recovery is proven. It should remain explicit and bounded to a single operation.

## First implementation

Existing scenes remain available. The initial activity drivers are the paired,
reachable LG TV and its named Sonos output. Foreground, absolute levels and mute
can be confirmed. An explicit stop restores the settings that still match.
A failed start tries to put earlier steps back at once where the device can
refuse to overwrite a later choice. LG and Sonos leave that decision to
the owner. Power is never replayed. A cold wake, grouped speakers, last-command undo and restoring
playback inside an app need distinct ownership evidence.

See [commands and limits](../using-beam.md#activities).
