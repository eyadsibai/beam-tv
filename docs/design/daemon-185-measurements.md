# Measuring the case for a Rimokon service (#185)

The original study used Beam before the rename and sent an arrow key even for
the bar. This rerun uses the bar's mute action and supersedes those results.

This experiment compares the published v0.13.0 CLI, a shared snapshot and
an experimental process holding one LG session. It uses Rimokon's native LG
simulator and existing cast service. The prototype is part of a Linux test binary.

## Reproduce the experiment

Run this from the repository in a sealed environment as described in
[CONTRIBUTING](../../CONTRIBUTING.md). Use an isolated network namespace with only
loopback, a scratch HOME and XDG directories. The contract harness creates an
additional private home for every run, and the experiment refuses a non-loopback
network. Never substitute a real TV or config. On a Linux machine, select up to four
available CPUs and keep the affinity constant across runs. Set `scratch` to the
absolute path of the [verified v0.13.0 artifact directory](../performance.md#repeat-on-linux).
The following commands use this checkout’s test variable names inside the seal.

```sh
export RIMOKON_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1
export RIMOKON_BIN="$scratch/rimokon"
export RIMOKON_DAEMON_MEASURE=1
export RIMOKON_MEASURE_IDLE_SECONDS=20 RIMOKON_MEASURE_KEYS=40 RIMOKON_MEASURE_REPEATS=3
nice -n19 taskset -c 0-2 go -C core test -timeout 15m -v -count=1 ./internal/contract/daemonmeasure
```

The default test invocation runs the cache and statistics tests and checks the
bar action in a sealed network, without the long-running experiment. The opt-in
run emits a `DAEMON_MEASURE` JSON record for each individual trial. Preserve
those records for comparison.

## Workload

- **`bar`:** one status request immediately and then every five seconds. The
  timed actions are alternating `rimokon mute` and `rimokon unmute`, as the Omarchy
  bar's middle click sends through `Panel.qml` and `Service.qml`. The harness
  checks the simulator's mute state after each action and rejects any arrow key.
- **`both-windows`:** two status readers, as in the approved v0.12 design,
  staggered one second apart, plus the actual `rimokon tv pipe` and `cast watch`
  commands. The cast watcher starts the existing caster and the TV is idle.
  The timed action is `UP` through the remote pipe or prototype.
- **`today`:** each status reader launches `rimokon status --json` on its own.
- **`coalesced`:** both readers use the same two-second snapshot protected by a
  file lock. A stale or incomplete snapshot is fetched using the actual CLI.
  Actions go through the same path as `today`.
- **`service`:** the test-only prototype uses the native LG driver to connect
  once, and a two-second cached driver status and persistent control session. It
  replaces the TV pipe and per-poll CLI calls. The cast watcher and caster stay
  as they are. The interface is a private Unix socket accepting fixed status,
  mute/unmute and UP requests. No text, links or secrets are sent on process
  arguments or written to the measurement records.

Each trial gets a fresh simulator, saved pairing and private runtime. An idle
window precedes key samples and a clean controller restart. Cases are interleaved
and rotated between trials to reduce order bias.

## Measurements and scope

The experiment models the online-TV workload in the proposed status design (#185). The bar
and the windows themselves are not launched. The status timers are produced
by the harness at the known cadence. For each workload, all three alternatives
produce the same non-text device effect. Compare timings within each workload
because mute/unmute and UP use different driver operations.

The one-second stagger is the best case for coalescing: two polls fit within the
two-second cache lifetime, so one fetch serves each pair. With fixed independent
five-second timers and a uniformly distributed relative phase, the shorter gap
is less than two seconds for four seconds of the five-second phase range. Thus
about 80% of pairs would share a fetch, or about 40% fewer fetches overall under
that model. Polling delays, fetch duration, timer jitter and action-triggered
invalidation can change the actual sharing rate. The measurements below retain
the fixed one-second stagger to reproduce the best case.

- **Action latency:** start the clock before dispatching the action, and stop when
  the simulator records the mute change or UP key. Observe the simulator's
  in-process state every millisecond, rather than making an additional network
  request. The first action follows the idle window. Each subsequent sample
  starts a new action after a 50 ms quiet interval. The direct bar case launches
  a new CLI process each time. The pipe and the prototype use an established
  control session (the pointer connection can still be opened lazily). Compute nearest-rank
  median and p95 from all samples for a workload. This includes dispatch and
  simulator observation latency, but excludes desktop widget event handling.
- **Idle connections:** count actual SSAP registrations at the LG simulator
  during the idle interval, and divide by its elapsed time. With a saved key and
  no registration failures, each is one registered control connection. The
  persistent sessions are set up outside the idle interval. This measures
  connection churn, not the number of established sockets held open, failed TCP
  attempts, pointer connections during key tests, or HTTP traffic during an
  active cast.
- **Idle wake-ups proxy:** sum voluntary context-switch deltas from Linux
  `/proc/<pid>/task/*/status` for the persistent workers and
  `getrusage(RUSAGE_CHILDREN)` for completed short-lived children. Divide by the
  elapsed idle window. This is a scheduler activity proxy, not a literal count
  of scheduler wake-up events or CPU time. Threads that exit between snapshots
  can be missed in the persistent-process delta. The status request count
  provides a separate measurement of the polling timers' activity.
- **Memory:** sample the sum of worker `VmRSS` values every 10 ms during idle.
  Include the actual `rimokon status` children when running, the remote pipe or
  prototype, `cast watch`, and its caster service. Report the sample-weighted
  mean and maximum across trials. Exclude the simulated TV, harness, polling
  clients, desktop UI and kernel caches. Short-lived processes may run between
  samples. Summed RSS can count shared pages more than once.
- **Recovery:** shut down the TV pipe or prototype cleanly, clear the file
  snapshot where applicable, restart the controller, read status and time
  until the next key reaches the TV. A bar-only direct CLI has no resident
  controller; this case represents a restarted reader. The cast watcher keeps
  running. Exclude shutdown time; this measures clean reinitialization, not
  automatic restart supervision, crashes, stale sockets, device outages or an
  entire desktop restart.

The service status clients run inside the harness, and their consumption of
memory and scheduler activity is excluded from the worker measurements. The
`today` CLI status processes are included. A bar that launched a small `rimokon`
client on each poll would give back much of the process-launch saving. A
persistent desktop client that reads the local socket directly could realize
more of it, but its own processing and transport costs still need measuring.

The service is a deliberately small prototype. It calls the real LG driver's
status (power, foreground app, volume), mute and key methods. Its status
response covers fewer fields than the full `rimokon status --json` output.
The file alternative does read the complete existing status output. Treat the
prototype's cost as an initial estimate for a persistent control path. All
workloads use one paired, online LG simulator with an idle caster in the
two-window case. Loopback hides the Wi-Fi connection
setup cost, so the latency gains from reusing a device connection are likely
larger on Wi-Fi. Their size remains unmeasured. Performance on TVs with slow
sessions, with active playback or with multiple devices needs separate
measurement.

## Results

Measured on 23 December 2026 on Linux x86-64, AMD Ryzen 9 8945HS.
The CLI and caster used the published v0.13.0 Linux amd64 binary built with
Go 1.27.5. The test-only prototype and simulator used source from the same
tag (`f8c76777`) with the #687 harness changes. This was before the Go module
rename. The harness used `go1.27.4-X:nodwarf5`. The machine was shared,
with the sealed run at nice 19 on CPUs 0–2. Three rotated trials per workload
took 408.47 seconds in total, including 360 seconds of idle measurement, 720
timed actions and 18 clean recovery actions. Each row pools 120 timed actions
and about 60 seconds of idle observations. The earlier UP-based bar
measurements are superseded.

| Workload | Approach | Action median / p95 (ms) | Status requests / CLI fetches | SSAP registrations/min | Voluntary switches/min | Idle RSS mean / peak (MiB) |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| `bar` | `today` | 14.37 / 27.06 | 12 / 12 | 12 | 3,138 | 0.04 / 18.26 |
| `bar` | `coalesced` | 13.27 / 16.27 | 12 / 12 | 12 | 2,974 | 0.03 / 18.11 |
| `bar` | `service` | 1.46 / 3.20 | 12 / 0 | 0 | 320 | 15.08 / 15.23 |
| `both-windows` | `today` | 1.35 / 2.21 | 24 / 24 | 24 | 8,936 | 49.65 / 68.02 |
| `both-windows` | `coalesced` | 1.30 / 1.45 | 24 / 12 | 12 | 5,802 | 49.22 / 67.52 |
| `both-windows` | `service` | 1.29 / 1.48 | 24 / 0 | 0 | 861 | 46.60 / 46.77 |

The status request and fetch columns count events across all three trials. The
connection and switch columns are per-minute rates. Actual registration counts
were 12, 12, 0, 24, 12 and 0 respectively. Each total comes from the
simulator's counter. The memory means use 5,999–6,000 samples per workload. The
`today` bar's mean is low because its status processes exit between polls.

| Workload | Approach | Switches/min, range across trials | First action after 20 s idle, median / p95 (ms) | Clean restart, median (range) ms |
| --- | --- | ---: | ---: | ---: |
| `bar` | `today` | 2,997–3,267 | 13.14 / 20.09 | 32.64 (26.69–74.67) |
| `bar` | `coalesced` | 2,874–3,042 | 13.29 / 14.19 | 28.43 (26.61–30.01) |
| `bar` | `service` | 216–372 | 1.46 / 1.95 | 24.37 (23.37–24.41) |
| `both-windows` | `today` | 8,823–9,018 | 1.29 / 1.31 | 40.10 (39.10–53.50) |
| `both-windows` | `coalesced` | 5,697–5,901 | 1.26 / 1.33 | 40.24 (39.45–42.34) |
| `both-windows` | `service` | 807–906 | 3.24 / 6.14 | 25.27 (25.16–26.87) |

The second table's first-after-idle and recovery columns each have just three
observations per workload. Nearest-rank p95 there is the maximum of three
samples. These numbers describe the observed initial actions and clean restart
times, with limited precision for rare delays.

To reproduce the pooled figures, save the verbose test output as
`measurement.log` in scratch storage. The JSON preserves the individual key
samples and the numerators used in the rate and memory calculations.

```sh
sed -n 's/^DAEMON_MEASURE //p' measurement.log | jq -s '
  group_by([.scenario, .mode])[] |
    (map(.key_samples_ms[]) | sort) as $keys |
    (map(.idle_seconds) | add) as $seconds |
    (map(.rss_samples) | add) as $rssn |
    {
      scenario: .[0].scenario, mode: .[0].mode, runs: length,
      median_ms: $keys[(($keys | length) * 0.5 | ceil)-1],
      p95_ms: $keys[(($keys | length) * 0.95 | ceil)-1],
      first_keys_ms: map(.key_samples_ms[0]),
      status_requests: (map(.status_requests) | add),
      short_reads: (map(.short_reads) | add),
      registrations: (map(.registrations) | add),
      registrations_per_min: ((map(.registrations) | add) * 60 / $seconds),
      switches_per_min: ((map(.child_switches + .persistent_switches) | add) * 60 / $seconds),
      switches_range: (map(.voluntary_switches_per_minute) | [min, max]),
      rss_mean_mib: ((map(.mean_rss_mib * .rss_samples) | add) / $rssn),
      rss_peak_mib: (map(.peak_rss_mib) | max),
      recovery_ms: (map(.recovery_ms) | sort)
    }'
```

## Recommendation

Try sharing the short-lived snapshot first. With two readers one second
apart it halves idle registrations from 24 to 12 per minute and reduces
voluntary switches by 35%. The median UP time changes from
1.35 to 1.30 ms. Independent reader phases would save about
40% of fetches under the model above. A single bar cannot share a fetch.

For the bar alone, the prototype saves 12.9 ms on the median
mute action while adding 15.0 MiB of mean idle RSS. With both windows
open a clean restart takes 25.3 ms for the prototype and 40.1 ms
for the existing pipe. The narrower status response, excluded client costs
and simplified lifecycle make these optimistic estimates for a full service.

Before choosing a production daemon, repeat the comparison with equivalent
full status and capabilities for multiple TV and speaker drivers, active casts,
realistic response delays and event subscriptions. Measure CPU time and
scheduler wake-up events directly where the host permits unprivileged
measurement. Exercise failed connections, crashes, stale sockets and upgrades.
Any service design must preserve direct CLI operation, use a private Unix socket
in an owner-only runtime directory with peer-credential checks, avoid a desktop
network listener, and keep text, links and secrets off argv and out of logs.
The experiment's fixture directory and socket are owner-only. A production
peer-credential and restart policy still needs the dedicated design and tests.

The measurement harness provides a baseline for that decision. A daemon
implementation requires a separate design approval.
