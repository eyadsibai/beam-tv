# Native directed acceptance tests

The test-only `beam-e2e-real` executable is built explicitly with
`-tags beam_e2e_real`. From the `core` directory, build it with
`go build -tags beam_e2e_real -o /path/to/beam-e2e-real ./cmd/beam-e2e-real`.
It is separate from the shipped Beam program.

Run hardware journeys only after authorizing the specific device and
operations. Set `BEAM_E2E_REAL=1`, `BEAM_E2E_HOST` to the selected LG's
literal unicast address and `BEAM_E2E_BEAM` to the absolute path of the staged
native Beam artifact. The runner refuses hardware journeys in CI or a
simulator namespace. It copies only the selected profile and pairing key
into a private scratch, saves and reads back the device state, and attempts
restoration after each journey and after signals.

| Mode | Additional environment flags |
| --- | --- |
| Directed LG, 16 journeys | `BEAM_E2E_WOL=1` (IPv4 and saved unicast MAC required) |
| Directed Sonos, 8 journeys | `BEAM_E2E_SPEAKER=<saved Sonos name>` with an already-on LG |
| Generic LG, 23 journeys | `BEAM_E2E_GENERIC=1`; LG must already be on if WOL is not authorized |

The generic mode retains the simulator-only skips and additionally supports
three separately authorized journeys. Each requires its own flag:

- `BEAM_E2E_SCREENSHOT=1` saves PNG screenshots exclusively inside the scratch.
- `BEAM_E2E_PUBLIC_YOUTUBE=1` authorizes the original public video playback via DIAL and YouTube's servers.
- `BEAM_E2E_DEVMODE=1` authorizes a read-only Developer Mode session check.
  It copies the saved token into scratch if present. The old opt-out
  `BEAM_E2E_SKIP_DEVMODE=1` suppresses this case.

Without `BEAM_E2E_WOL=1`, the generic runner refuses power cycles and removes
the saved MAC from its scratch profile. The optional `BEAM_E2E_LATE_BOOT` sets a positive late-boot restoration wait in seconds (default 60).
The Sonos journeys also refuse
power cycles, limit speaker volume movements to two points and restore
volume and mute; playback-changing cases skip. The runner verifies
cleanup of detached scratch processes on Linux. On Darwin it can stop
registered process groups, but cannot verify independently detached
descendants through the Linux HOME process scan.

For a configuration-only preview, use `beam-e2e-real --dry-run-real-config`.
`BEAM_E2E_HOST` may be omitted to select the first saved LG as Beam lists it.
`BEAM_E2E_SPEAKER` optionally selects one saved Sonos. With no staged artifact
and no explicitly selected real run, the test executable uses its own
native profile-list commands in a private config copy. The preview prints
the scratch profile and files copied and makes no device calls.
