#!/usr/bin/env bash
# Builds and runs the Shell tests (Tests/ShellTests) against real commands, and pinned's and ActionError's,
# and how the app reads the caster's lines (Tests/CastStateTests).
# macOS only: Child.swift uses Darwin's process table.
set -euo pipefail
cd "$(dirname "$0")"
repetitions=${RIMOKON_SHELLTEST_REPETITIONS:-1}
if [[ ! $repetitions =~ ^([1-9]|10)$ ]]; then
    echo "RIMOKON_SHELLTEST_REPETITIONS must be an integer from 1 to 10" >&2
    exit 2
fi
out=$(mktemp -d)
trap 'rm -rf -- "$out"' EXIT
swiftc -o "$out/shelltests" Sources/Beam/{Shell,Child,LineProcess,BeamLog,Pin}.swift Sources/Beam/ActionError.swift Sources/Beam/SpeakerOutput.swift Sources/Beam/ComingUp.swift Tests/ShellTests/main.swift
# A deliberately stalled case must fail with its own name before the full
# suite runs. Native Swift CI exercises the watchdog itself on every run.
witness_status=0
"$out/shelltests" --watchdog-witness > "$out/watchdog.log" 2>&1 || witness_status=$?
cat "$out/watchdog.log"
if [[ $witness_status != 124 ]] ||
    ! grep -Fxq 'START diagnostic stall witness' "$out/watchdog.log" ||
    ! grep -Fxq 'FAIL ShellTests watchdog timed out while running: diagnostic stall witness' "$out/watchdog.log"; then
    echo "ShellTests watchdog witness failed (exit $witness_status)" >&2
    exit 1
fi
for ((attempt = 1; attempt <= repetitions; attempt++)); do
    printf 'ShellTests run %d/%d\n' "$attempt" "$repetitions"
    "$out/shelltests"
done

# The caster's own lines, which a Go test keeps as the caster writes them.
swiftc -o "$out/caststatetests" Sources/Beam/CastState.swift Tests/CastStateTests/main.swift
"$out/caststatetests" ../core/internal/caster/testdata/watch-lines.jsonl

# The native Swift remote receives volume/mute updates from a sealed LG simulator.
RIMOKON_MAC_SWIFT_VOLUME=1 RIMOKON_CONTRACT_STRICT=1 go -C ../core test -count=1 -run '^TestMacPipeVolumeSimulator$' -v ./internal/contract/frontend
RIMOKON_MAC_SWIFT_HOLD=1 RIMOKON_CONTRACT_STRICT=1 go -C ../core test -count=1 -run '^TestMacAndroidHoldSimulator$' -v ./internal/contract/androidtv
# What the app does: its Store, panel and remote window, with a rimokon that writes down its commands.
RIMOKON_MAC_SWIFT_APP=1 RIMOKON_CONTRACT_STRICT=1 go -C ../core test -count=1 -run '^TestMacApp$' -v ./internal/contract/frontend
# Only on this branch, which is never merged: planted faults, for #864.
RIMOKON_MAC_FAULTS=1 RIMOKON_CONTRACT_STRICT=1 go -C ../core test -count=1 -timeout 40m -run '^TestMacFaultsAreCaught$' -v ./internal/contract/frontend
