# Measuring the case for a Beam service (#185)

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

## Results

The repeated measurement run is in progress.
