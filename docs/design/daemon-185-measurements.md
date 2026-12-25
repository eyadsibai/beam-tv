# Measuring the case for a Beam service (#185)

> Rimokon was called Beam when this was written, and the old name is kept here.

This experiment compares the current Go CLI, a shared short-lived snapshot, and
an experimental process holding one LG session. It uses Beam's native LG
simulator and existing cast service. The prototype is part of a Linux test binary.

## Reproduce the experiment

Run this from the repository in a sealed environment as described in
[CONTRIBUTING](../../CONTRIBUTING.md). Use an isolated network namespace with only
loopback, a scratch HOME and XDG directories. The contract harness creates an
additional private home for every run, and the experiment refuses a non-loopback
network. Never substitute a real TV or config. On a Linux machine, select up to four
available CPUs and keep the affinity constant across runs. For example, inside
the sealed environment:

```sh
export BEAM_NO_DISCOVERY=1 BEAM_CONTRACT_STRICT=1 BEAM_TEST_OWN_NETWORK=1
export BEAM_DAEMON_MEASURE=1
export BEAM_MEASURE_IDLE_SECONDS=20 BEAM_MEASURE_KEYS=40 BEAM_MEASURE_REPEATS=3
nice -n19 taskset -c 8-11 go -C core test -v -count=1 ./internal/contract/daemonmeasure
```

The default test invocation runs the cache and statistics tests without the
long-running experiment. The opt-in run emits a `DAEMON_MEASURE` JSON record for
each individual trial. Preserve those records for comparison.

## Workload

- **Bar alone:** one status request immediately and then every five seconds. A
  key action uses `beam tv key UP` in the current and coalesced cases.
- **Both windows open:** two status readers, as in the approved v0.12 design,
  staggered one second apart, plus the actual `beam tv pipe` and `cast watch`
  commands. The cast watcher starts the existing caster and the TV is idle.
- **Coalesced:** both readers use the same two-second snapshot protected by a
  file lock. A stale or incomplete snapshot is fetched using the actual CLI.
  Keys go through the same path as today.
- **Service:** the test-only prototype uses the native LG driver to connect
  once, and a two-second cached driver status and persistent key session. It
  replaces the TV pipe and per-poll CLI calls. The cast watcher and caster stay
  as they are. The interface is a private Unix socket accepting fixed status
  and UP requests. No text, links or secrets are sent on process arguments or
  written to the measurement records. Direct CLI operation is unchanged.

Each trial gets a fresh simulator, saved pairing and private runtime. An idle
window precedes key samples and a clean controller restart. Cases are interleaved
and rotated between trials to reduce order bias.

## Measurements and scope

The experiment models the online-TV workload in the approved design. The bar
and the windows themselves are not launched. The two status timers are produced
by the harness at the known cadence. All three alternatives dispatch the same
non-text key so the simulated device effect can be compared directly.

- **Key latency:** start the clock before dispatching `UP`, and stop when the
  simulator records the key. Observe the simulator's in-process state every
  millisecond, rather than making an additional network request. The first key
  follows the idle window; each subsequent trial starts a new action after a
  50 ms quiet interval. The direct bar case launches a new CLI process each
  time. The pipe and the prototype use an already-established control session
  (the pointer connection can still be opened lazily). Compute nearest-rank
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
  Include the actual `beam status` children when running, the remote pipe or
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

The service is a deliberately small prototype. It calls the real LG driver's
status (power, foreground app, volume) and key methods, rather than producing
all of Beam's `status --json` inventory, speaker, application and cast metadata.
The file alternative does read the complete existing status output. Treat the
prototype's cost as an estimate for a persistent control path, not as the cost
of a complete service. All workloads use one paired, online LG simulator with
an idle caster in the two-window case. Performance on real Wi-Fi, on TVs with
slow sessions, with active playback or with multiple devices needs separate
measurement.

## Results

Measured on 2026-12-21 against Beam at `e1ca63f3`, on Linux 7.3.10 x86-64,
AMD Ryzen 9 8945HS (16 logical CPUs), Go `go1.27.4-X:nodwarf5`. The sealed run
used nice 19 and CPUs 8–11. Other development work was running concurrently.
Three rotated trials of each workload completed in 445.35 s, covering 360 s of
idle measurement, 720 timed keys and 18 clean recovery keys. Each row below
pools 120 key samples and 60.000–60.003 seconds of idle observations.

| Workload | Approach | Key median / p95 (ms) | Status requests / CLI fetches | SSAP registrations/min | Voluntary switches/min | Idle RSS mean / peak (MiB) |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Bar | Current | 12.39 / 17.80 | 12 / 12 | 12 | 3,213 | 0.04 / 17.12 |
| Bar | Coalesced | 12.90 / 23.17 | 12 / 12 | 12 | 3,239 | 0.04 / 17.22 |
| Bar | Service | 1.27 / 1.69 | 12 / 0 | 0 | 358 | 13.97 / 14.03 |
| Both | Current | 1.27 / 1.35 | 24 / 24 | 24 | 9,542 | 47.84 / 65.62 |
| Both | Coalesced | 1.28 / 1.57 | 24 / 12 | 12 | 6,057 | 48.26 / 65.46 |
| Both | Service | 1.27 / 1.67 | 24 / 0 | 0 | 864 | 45.08 / 45.23 |

The status request and fetch columns count events across all three trials; the
connection and switch columns are per-minute rates. Actual registration counts
were 12, 12, 0, 24, 12 and 0 respectively. Each total is derived from the
simulator's counter, rather than inferred from the number of child processes.
The memory means use 5,994–6,000 samples per workload. The current bar's mean
is low because its status processes exit between polls.

| Workload | Approach | Switches/min, range across trials | First key after 20 s idle, median / p95 (ms) | Clean restart, median (range) ms |
| --- | --- | ---: | ---: | ---: |
| Bar | Current | 3,156–3,312 | 12.21 / 12.44 | 24.90 (21.63–29.25) |
| Bar | Coalesced | 3,114–3,453 | 17.91 / 30.59 | 25.09 (23.77–29.50) |
| Bar | Service | 243–423 | 3.33 / 3.34 | 26.28 (25.13–29.80) |
| Both | Current | 8,973–9,855 | 1.22 / 1.24 | 37.55 (37.38–37.56) |
| Both | Coalesced | 5,892–6,201 | 1.54 / 1.62 | 41.09 (35.11–66.77) |
| Both | Service | 714–1,026 | 2.93 / 3.18 | 26.07 (25.05–31.07) |

The second table's first-after-idle and recovery columns each have just three
observations per workload. In particular, nearest-rank p95 there is the maximum
of three samples. These numbers describe the observed initial actions and clean
restart times, with limited precision for rare delays.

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

Start with the coalesced status file and keep the existing remote pipe and
caster independently usable. In the two-window workload the file halves the
registered connection churn (24 to 12 per minute) and cuts the voluntary
context-switch proxy by about 37%, with roughly the same mean memory and key
latency. With only one reader the file has no opportunity to share a fetch, so
there is little benefit in that case. A production snapshot needs atomic,
owner-only writes, action-triggered invalidation, a freshness limit and
identity/generation checks as specified in the approved design.

The persistent service has a measurable advantage for idle connection churn
and scheduler activity. With the bar alone it removes roughly 11 ms of median
key dispatch time on loopback, at the cost of about 14 MiB of resident memory.
With both windows open the existing pipe already dispatches a key in roughly
1.3 ms. The service removes status process launches and repeated registrations,
with a smaller measured difference in clean recovery. Its narrower status API
and limited lifecycle make the measured savings an optimistic estimate for a
complete implementation.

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
