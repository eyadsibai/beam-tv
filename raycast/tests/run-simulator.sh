#!/usr/bin/env bash
set -euo pipefail
# Never run the simulators without the isolated test network.
if [[ ${RIMOKON_NO_DISCOVERY:-${BEAM_NO_DISCOVERY:-}} != 1 || ${RIMOKON_TEST_OWN_NETWORK:-} != 1 ]]; then
  echo 'Run through the sealed simulator test harness with discovery disabled and its own network.' >&2
  exit 2
fi
export RIMOKON_NO_DISCOVERY=1 RIMOKON_TEST_OWN_NETWORK=1
cd "$(dirname "$0")/../.."
repo=$PWD
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
cd core
go build -o "$build/rimokon" ./cmd/rimokon
"$build/rimokon" --version >/dev/null
ln -s rimokon "$build/cast"
go build -o "$build/lg-sim" ./cmd/lg-sim
cd "$repo/raycast"
RIMOKON_RAYCAST_TEST_BIN="$build/rimokon" RIMOKON_RAYCAST_TEST_LG_SIM="$build/lg-sim" node --test tests/simulator.integration.mjs
