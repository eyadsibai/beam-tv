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

## Native simulator suite

From the repository root, `tests/e2e/run -v` runs the native simulator
and directed fake-device suites against the built Beam. Set
`BEAM_E2E_BEAM` to the absolute path to test a specific staged executable.
An unfiltered run requires the actual native LG and Sonos simulator,
in-flight signal restoration drill, directed LG, Sonos and generic PASS markers.

Use Linux with working unprivileged user namespaces, including a Linux
VM or container. The old simulator fallback without a private network
has been retired. The native suites prove their own loopback-only
network before running the device journeys. The launcher also requires
a private PID namespace supervisor with parent-death cleanup so its Go
build and test descendants stop if the launcher ends. Bash reaps
adopted children inside the PID namespace during each suite.

Use `tests/e2e/run -k volume` for a case-insensitive match on native test
names, or `-run <Go regexp>` to select Go tests directly. Each `-k`
pattern must remain nonempty after underscores are removed. The native
simulators run in-process, so no external simulator binary resolver is
required. The full strict simulator run requires installed FFmpeg and
yt-dlp for the local file, link and web cast journeys. yt-dlp is optional
for Beam itself and for filtered tests that do not exercise those journeys.
The link fixture uses the installed tool and, if needed, its explicitly
resolved interpreter. A PATH-resolved env python3 shebang receives an
explicit `-B` to prevent bytecode writes, including under Python's
isolated or environment-ignoring flags. An absolute Python interpreter in a shebang (including via `env -S`)
that ignores its environment without an explicit `-B` is refused with a
tool-specific error. The fixture accepts literal `env -S` arguments and
refuses quoting, escapes, expansion, comments and env options or assignments
before the interpreter. Opaque non-Python wrappers retain their own behavior.
To exercise the actual pinned optional SoCo CLI 0.4.82 in a
local verified simulator network, supply an absolute executable path in
`BEAM_E2E_SOCO_CLI` and run
`tests/e2e/run -run TestOptionalActualSocoCLI`.
