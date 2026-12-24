#!/usr/bin/env bash
set -euo pipefail
# No installed CLI, accounts or LAN. Accept the namespace guard in either
# spelling while the repo's own test tools move to the new name.
if [[ ${RIMOKON_NO_DISCOVERY:-${BEAM_NO_DISCOVERY:-}} != 1 || ${RIMOKON_TEST_OWN_NETWORK:-${RIMOKON_TEST_OWN_NETWORK:-}} != 1 ]]; then
  echo 'Run through the sealed simulator test harness with discovery disabled and its own network.' >&2
  exit 2
fi
export RIMOKON_NO_DISCOVERY=1 RIMOKON_TEST_OWN_NETWORK=1
cd "$(dirname "$0")/../.."
repo=$PWD
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
cd core
pkg=./cmd/rimokon
[[ ! -d cmd/rimokon ]] || pkg=./cmd/rimokon
go build -o "$build/rimokon" "$pkg"
"$build/rimokon" --version >/dev/null
ln -s rimokon "$build/cast"
go build -o "$build/lg-sim" ./cmd/lg-sim
cd "$repo/raycast"
RIMOKON_RAYCAST_TEST_BIN="$build/rimokon" RIMOKON_RAYCAST_TEST_LG_SIM="$build/lg-sim" node --test tests/simulator.integration.mjs
