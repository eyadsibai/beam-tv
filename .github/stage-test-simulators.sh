#!/bin/sh
# Build the native simulators for development checks in a private directory.
set -eu

if [ "$#" -ne 1 ]; then
    echo "usage: stage-test-simulators.sh /absolute/output-directory" >&2
    exit 2
fi
case "$1" in
    /*) ;;
    *) echo "simulator output directory must be absolute" >&2; exit 2 ;;
esac
mkdir -p "$1"
cd core
CGO_ENABLED=0 GOPROXY=off GOTOOLCHAIN=local go build -trimpath -o "$1/" ./cmd/*-sim
