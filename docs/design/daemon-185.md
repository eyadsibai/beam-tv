# Shared status and an optional Rimokon service (#185)

**Proposed, not approved**

The [approved remote controls design](remote-controls.md)
fixes the meaning of target, audio output, capabilities and cast ownership before
changing transport. This document proposes an implementation order for that
contract using the [simulator measurements](daemon-185-measurements.md). The
corrected measurement report in #687 should land before this design is approved.

## Decision from the measurements

The pre-rename #687 study, following #656, ran the actual bar mute and
unmute commands and the remote's UP action in their respective workloads. The
following values describe the complete sealed three-trial dataset on CPUs 0–2
(120 action samples and about 60 seconds idle per row).

| Workload | Approach | Action median / p95 (ms) | Registered sessions/min | Voluntary switches/min | Mean idle RSS (MiB) |
| --- | --- | ---: | ---: | ---: | ---: |
| `bar` | `today` | 10.43 / 12.59 | 12 | 3,084 | 0.03 |
| `bar` | `coalesced` | 11.69 / 14.16 | 12 | 3,130 | 0.03 |
| `bar` | `service` | 1.53 / 1.68 | 0 | 378 | 14.09 |
| `both-windows` | `today` | 1.27 / 1.33 | 24 | 8,966 | 48.56 |
| `both-windows` | `coalesced` | 1.27 / 1.35 | 12 | 5,877 | 48.58 |
| `both-windows` | `service` | 1.25 / 1.31 | 0 | 809 | 45.10 |

The fixed one-second stagger is the best case for two readers because one fetch
serves both polls inside a two-second cache. With uniformly distributed relative
phases of independent five-second timers, the shorter cyclic gap is under two
seconds for four fifths of phases. The expected saving under that model is
about 40% of fetches. The measured best case halves idle registrations and
reduces the voluntary switch proxy by about 34%. A single bar reader has no
idle sharing opportunity. The service prototype trims about 9 ms from median
bar action latency at about 14 MiB extra idle RSS. The existing remote pipe
already has a roughly 1.3 ms median UP latency. The service's clean restart with
both windows open takes about 25 ms versus about 38 ms for the existing pipe.
The prototype's status client runs inside the uncounted harness, so launching
a lightweight CLI client on each poll would give back much of its savings.

Use a coalesced status snapshot first. Keep the CLI, remote pipe and caster
independent. Compare the resulting production path against a service with the
same status fields, devices, action semantics and client costs. The service is
worth building only if that comparison shows a substantial additional benefit.
The prototype establishes the direction of the connection and process savings.
It has a narrower status API, clean restart recovery and one online LG on
loopback. It excludes the desktop client's cost. The savings on real Wi-Fi
may be larger, especially for establishing sessions. None of the results
measures a full service or proves the benefit across drivers.

## Phase 1 — Share the status contract

Use `rimokon status --json` as the compatibility projection of a typed Go snapshot.
Extract the construction of the current TV, speaker, configuration, screen and
sleep fields from `core/internal/cli/status.go` into a shared read-only collector.
Extend the caster watcher to expose a stable playing destination and session.
Its internal status has the destination. Publish the identity and session in
its watched snapshot, preserving existing fields used by clients.
Do not manufacture playback or capability from an incomplete answer.

Use one typed device reference in the collector, action router and consumers.
Distinguish the saved default, the panel's local selection, the bound remote
session, the effective audio destination and the active cast. Selection and
pairing remain independent. Each snapshot carries the following fields.

- The effective target kind and stable saved identity, plus an indication of an
  address override. Resolve the explicit target with current settings before
  serving or applying anything. Direct-address overrides can bypass caching.
- Capability support from the existing driver and session interfaces in
  `core/internal/device`, and readiness separately. Include an unavailable
  reason such as off, unreachable, searching, not paired, invalid pairing or other.
  Opening a view only reads. It does not issue a wake, probe by changing state,
  prompt for pairing, or switch the selected device.
- An independently identified TV and speaker, their observed fields and field
  freshness. A TV volume event cannot overwrite a linked speaker's level. A
  failed speaker does not silently route audio to the TV.
- The cast destination, playback session, preparing/playing state and clock
  freshness from the caster. Control only the advertised active session. Do not
  recover playback ownership by inspecting whichever TV the user selected.
- Version, snapshot generation and collection start/end times. A generation is
  scoped to the effective device and configuration identity. An old generation
  cannot replace a newer confirmation, restore a cancelled action or hide an
  action's error. A missing field is unknown.

Define fixtures for the full snapshot, old status JSON projection and events.
Run them against QML, Swift and web consumers. Separate these changes from the
transport work so the semantics can be tested with the current CLI and pipe.
Keep the Linux app from #168 and the bar on the same contract.

## Phase 2 — Coalesce status reads

Propose an explicit UI path, `rimokon status --json --cached`, calling the same
collector as the fresh command. Keep ordinary `rimokon status --json` fresh for
scripts and direct troubleshooting. Update the two Linux status readers and
any other duplicate readers to opt in; Mac Store can keep its existing shared
reader and opt in when useful. Keep their current polling/backoff cadences.
The remote pipe and `cast watch` remain responsible for events. Keep `rimokon web`
and `rimokon mcp` on their existing direct routes until the same contract is wired.

- Use an owner-only runtime directory via `core/internal/shared/runtime`, and
  per-effective-target locks and versioned snapshot files. Key a file by an
  opaque identity covering the resolved TV and speaker, configuration and
  relevant overrides. Use current settings and learned identities at each read.
  Bypass reuse for settings or environment combinations whose equality cannot
  be established safely. A name alone never establishes equivalence. File names
  and metadata must not expose private arguments, keys or credentials.
- Proposed freshness is two seconds, as measured. On a cache miss one process
  refreshes while competing readers for that identity share the result. Bound
  the lock wait by the command's context. Use a checked, private regular file,
  atomic replacement and schema/identity/timestamp validation, so readers never
  accept a partial, foreign, obsolete or future-dated snapshot. Measure age
  from the observation time. Cache only a vetted status projection. For
  example, the caster's queue source fields may contain media paths or links,
  so they belong in its existing direct watch stream, outside this cache. Skip
  caching if necessary to preserve output and privacy. Keep credentials, media
  paths, typed text, links and command arguments out of snapshots and logs.
  If runtime storage is missing or unusable, collect fresh status in the caller.
  Keep settings errors visible, even with a cached snapshot.
- Invalidate by identity before and after mutations to TV, speaker, cast,
  settings and sleep state, including pipe actions. Invalidate on a relevant
  event and when the effective config changes. Separate the refresh lock from
  short generation updates so invalidation can run while a slow collect is in
  progress. Fence publication with the generation observed at collection start
  and suppress reuse while a mutation is in flight. Track overlapping mutations
  without letting the first completion clear the second. After an interrupted
  or ambiguous write, discard the old snapshot and recover with a fresh read.
  An abandoned in-flight marker must neither permit stale publication nor
  permanently prevent a fresh observation. Independent clients may
  observe a state change between polls. The cache age limit bounds staleness even
  when an invalidation notification is lost. Prefer a successful fresh collect over
  serving expired data. An unreachable device stays distinguishable from off.
- An interrupted writer releases its process lock and leaves either the
  previous complete snapshot or no usable snapshot. No persistent worker, no
  auto-wake, no service startup dependency. Expired files are disposable. Keep
  the existing device connections and caster ownership.

Test the actual cross-process path with two simultaneous readers, fresh reads
outside the window, in-flight read versus action and lost writer, different
rooms/speakers/overrides, settings changes and failures, stale/partial/symlinked
runtime files, interrupted writers, speaker-only setups and a linked speaker.
Compare byte-compatible legacy JSON fields and capability fixtures. Bound waits
and assert that a read never triggers wake or pairing. Include desktop-initiated
and direct CLI mutations, even when an action fails after reaching a device.

Run a new interleaved comparison after this phase. It must count every CLI or
client process, include both blocked/unavailable and responsive devices, and
check effect counts. The prototype comparison should produce equivalent status
and actions for LG and at least another TV backend and a separate speaker, cover
active casting and a simulated network delay, and measure process CPU, idle
activity, connection churn, RSS and p95 first-action latency. Include direct
CLI, the cache path, lightweight client per poll and a persistent client. Keep
the bar-only and both-window workloads. Test reconnect under abrupt process death
and stale socket, as well as clean restart. Use the same affinity, equal status
cadence and equivalent payloads. Use simulators only for this development work.

Approval of phase 3 requires results on full-equivalent payloads,
including all clients, plus successful fault and security tests. Compare against
phase 2 and justify the additional resident memory and lifecycle complexity with
observed p95 or idle-activity/connection improvements, including users who only
have a bar. Agree the acceptable latency and memory trade-off with the maintainer
before starting product service code. Retain phase 2 if gains are marginal.

## Phase 3 — Optional service design after approval

### Ownership and local protocol

A Linux-first per-user Go service would reuse the shared collector, explicit
action resolver and existing driver methods. It owns active control sessions
while views have demand. The cast service still owns its queue, media server
and playback lifetime. The new service subscribes to the caster rather than
running a competing player. Speakers with independent request APIs may keep a
reused transport instead of a permanent session. Use each driver's actual
capabilities. Retain direct operation for drivers or commands not yet serviced.

Use a versioned JSON protocol over a private Unix-domain socket. A possible
HTTP-shaped local protocol is `GET /v1/state`, `GET /v1/events` (SSE), and
`POST /v1/action`. JSON bodies carry a typed action and arguments. These are
local socket paths only. Use a separate owner-only runtime directory and 0600
socket, checking directory and socket ownership and rejecting symlinks or
unsafe entries. Both ends verify peer UID before accepting any message using
`SO_PEERCRED` on Linux and the corresponding peer credentials on macOS. This
authorizes the account that already runs `rimokon`. Processes running as that
account remain trusted to send commands. Bound message and queue sizes,
deadlines, concurrent readers and event backlog. Fail unsupported versions and
actions early. Pass validated typed inputs to an allowlist
of existing methods. Do not accept free-form CLI or shell commands. Keep text,
links, pairing input and secrets out of argv, status files and logs. Secrets
stay in the existing settings and key storage, read within the driver path.
Keep private request bodies off logs. Redact response errors as today.

A request names the target, expected configuration and session generation,
request ID and action. Audio commands name their actual output. Playback
commands include the session ID. Resolve and validate before dispatch, and
reject a mismatch rather than retarget. Acknowledgements identify accepted,
completed, refused or uncertain work with the effective destination. Use one
bounded writer per device for ordered changes and cancellation, and independent
deadlines for other devices. A held key has an owner and is released on focus
loss, close or disconnect. Accepted actions survive a window closing. Release
held keys and cancel explicitly cancelled work. Text sent before a lost reply
remains uncertain. The client preserves its draft and offers a fresh start as
in #491. Never replay
non-idempotent keys, volume steps, text or links after an ambiguous write. The
request ID can deduplicate while a service instance is alive, but it cannot
promise exactly-once device effects across a process loss. Drop old session
responses. Restart establishes a new generation and fresh observations.

Each subscriber receives an initial snapshot followed by events tagged with
reference, generation and ordering. Each driver can use `device.Events` when
supported, and an explicit read policy otherwise. The service uses one status
refresh per demanded target and broadcasts to its subscribers. Update audio,
capabilities and readiness independently. Slow clients get a bounded backlog
and resync instead of unbounded buffering. Publish a private status file from
the shared contract only where that helps the coalesced reader. Clients treat
an unavailable or stale snapshot as such. The desktop clients should keep a
connection across polls. QML already has long-running `Process` streams for the
remote pipe and cast watcher. Use a single proposed `rimokon service-client` bridge reading typed
requests on stdin and returning snapshot/event lines on stdout. Swift can use
the same bridge from its stream wrapper or a native Unix-socket client. Count
the bridge and UI processing in the comparison. Go web and MCP processes can
use the local client library. All frontend transports share one message
schema. The browser extension continues to use its existing explicitly started
web interface. Desktop clients use only the local socket.

### Lifetime, recovery and fallback

Propose on-demand startup by desktop clients, with a private startup lock so
simultaneous views cannot create two owners. A ready handshake carries service
instance and protocol version. Prefer an existing compatible instance, reclaim
an abandoned socket only after proving no live owner, and allow a direct fresh
read on startup failure. A user running `rimokon` can always use the native direct
path. An optional service-aware CLI should attempt it only for supported
requests and fall back only when no dispatch occurred (socket unavailable,
version refused or explicit pre-dispatch refusal). After an ambiguous delivery,
report the uncertainty and read fresh state without retrying the action. Expose a
direct-mode switch for debugging, scripts and unsupported service paths. A
service upgrade can drain accepted work, release held keys, close sessions and
start with a new instance without changing settings or pairing keys. Stale
clients reconnect, renegotiate and resync with the new generation.

Release sessions when their subscribers go away. A bar unload releases its
subscription while another open view may still need the session. Use an idle exit,
proposed ten minutes, and a supervised lifetime of one hour, as suggested in
the issue. The lifetime cap waits for safe drain, with a deadline and uncertainty
report for work that cannot establish completion. A standalone CLI, active cast
or independent timer must continue across service shutdown. Never terminate
another user's service. Pairing is explicit, serialized for the requested
target, with a bounded helper and process-group cancellation. Ordinary status uses
`PairNever`. Keep discovery explicit and network activity bounded by actual
view demand. Unreachable devices back off instead of looping connections; no
refresh-triggered wake. Limit helper output, descriptors, execution duration and
memory on supported platforms. Test those controls before enabling any helper.

Rimokon already has Go MPRIS and a small shared D-Bus implementation. If the service
is adopted, move ownership of MPRIS state there in a later phase, with the same
bus name, media controls and disconnect behavior. Leave `rimokon mpris` as an entry
point capable of using the working standalone path. Do not ship two simultaneous
owners of the same player name. The caster remains independent throughout.

### Verification and rollout

The approval gate is a fresh design review after the phase 2 results. If it
passes, start with a Linux prototype of the private transport and typed read
API, then opt-in control of one driver and only then more clients and drivers.
Native macOS socket, peer checks and lifecycle tests are prerequisites to Mac
adoption. Keep the existing compatibility mode and direct command contracts
through rollout. There is no new daemon dependency for installation or startup.

Run the following tests with sealed simulators, fake processes and private
test HOME/XDG.

- Two rooms and independent speakers, conflicting default/selection/override,
  swapped targets, stale generation, capability versus readiness and casts with
  different ownership. No read wakes a device or opens a pairing prompt.
- Two clients, simultaneous direct and routed controls, ordered writes,
  cancellation, held-key release, no replay after disconnect or service crash,
  lost replies and uncertain typing, slow subscribers and bounded queues.
- Foreign UID, wrong file type/permissions, stale socket, malformed or oversized
  messages, unsupported protocol/action, private data in args/logs, process
  limits, bounded startup/retry, version upgrade and idle/forced retirement.
- Exact production CLI outputs/exit codes, no-service and pre-dispatch fallback,
  no fallback after possible dispatch, MPRIS ownership, timer/caster survival.
- Rerun the full-equivalent measurement matrix with all client costs and the
  new failure/recovery workload. Preserve raw results and compare with phase 2.

## Recommendations for approval

1. Approve the shared contract and the two-second, opt-in coalesced snapshot
   first, maintaining ordinary fresh CLI output and direct control paths.
2. Measure the equivalent post-cache workflow and defer a product service until
   the decision gate demonstrates a worthwhile further benefit.
3. If that gate passes, use the proposed private local protocol, explicit
   targets and generation fencing, no retry after uncertainty, and independent
   caster and CLI. Adopt Linux first and verify Mac before enabling it there.
4. Leave MPRIS ownership integration for after a proven service and compatible
   driver/event support. Keep the existing standalone entry point.

### Open decisions for the maintainer

- Approve the opt-in `--cached` surface and two-second freshness, or prefer
  another explicit UI-only interface?
- What p95 latency/idle-activity improvement and memory budget would justify the
  service after the full-equivalent measurements, especially for bar-only use?
- If phase 3 is approved, choose the local protocol framing, startup mechanism
  and idle/lifetime limits. The proposals above are candidates for that review.
