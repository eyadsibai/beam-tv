#!/usr/bin/env bash
# Builds and runs the Shell tests (Tests/ShellTests) against real commands, and pinned's and ActionError's.
# macOS only: Shell.swift uses Darwin's process table.
set -euo pipefail
cd "$(dirname "$0")"
out=$(mktemp -d)
swiftc -o "$out/shelltests" Sources/Beam/Shell.swift Sources/Beam/Pin.swift Sources/Beam/ActionError.swift Sources/Beam/SpeakerOutput.swift Tests/ShellTests/main.swift
"$out/shelltests"
