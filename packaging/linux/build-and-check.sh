#!/usr/bin/env bash
set -euo pipefail

if (( $# != 3 )); then
    echo "usage: build-and-check.sh <tag> <amd64|arm64> <dist-dir>" >&2
    exit 2
fi
tag=$1
arch=$2
dist=$(cd "$3" && pwd -P)
case "$arch:$(uname -m)" in
    amd64:x86_64|arm64:aarch64) ;;
    *) echo "need a native Linux runner for $arch" >&2; exit 1 ;;
esac
if [[ ! $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-][A-Za-z0-9.-]+)?([+][A-Za-z0-9.-]+)?$ ]]; then
    echo "invalid package release tag" >&2
    exit 1
fi
root=$(cd "$(dirname "$0")/../.." && pwd -P)
cd "$root"
# R3 also preserves the old raw executable filename for older installers.
release_binary="rimokon-linux-$arch"
if [[ ! -e $dist/$release_binary ]]; then
    release_binary="beam-linux-$arch"
elif [[ -e $dist/beam-linux-$arch ]]; then
    cmp "$dist/$release_binary" "$dist/beam-linux-$arch"
fi
export ARCH="$arch" VERSION="${tag#v}" BEAM_BINARY="$dist/$release_binary"
export BEAM_NO_DISCOVERY=1
[[ -f $BEAM_BINARY && -x $BEAM_BINARY && ! -L $BEAM_BINARY ]]
SOURCE_DATE_EPOCH=$(git show -s --format=%ct HEAD)
export SOURCE_DATE_EPOCH

scratch=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/beam-packages.XXXXXX")
trap 'rm -rf -- "$scratch"' EXIT
# The executable dispatches on its invocation name, not the release filename.
ln -s "$BEAM_BINARY" "$scratch/rimokon"
case $("$scratch/rimokon" version) in
    "Beam $tag"|"Rimokon $tag") ;;
    *) echo "unexpected release version" >&2; exit 1 ;;
esac
# The packager is a build-time tool only, pinned and verified by Go's module
# checksum database. The standalone Beam executable is never rebuilt here.
GOBIN="$scratch" go install github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.48.0
mkdir "$scratch/verify"
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go -C core build -trimpath -o "$scratch/verify/lg-sim" ./cmd/lg-sim
cp packaging/linux/check-installed.sh "$scratch/verify/"
# Ship the user units without enabling them. Rewrite only their executable;
# the old media service name remains a compatibility alias.
export SYSTEMD_UNITS="$scratch/systemd"
mkdir "$SYSTEMD_UNITS"
sed 's|%h/.local/bin/beam|/usr/bin/rimokon|g; s|%h/.local/bin/rimokon|/usr/bin/rimokon|g' \
    examples/systemd/beam-mpris.service > "$SYSTEMD_UNITS/rimokon-mpris.service"
if ! grep -Fxq 'Alias=beam-mpris.service' "$SYSTEMD_UNITS/rimokon-mpris.service"; then
    printf '\nAlias=beam-mpris.service\n' >> "$SYSTEMD_UNITS/rimokon-mpris.service"
fi
sed 's|%h/.local/bin/beam|/usr/bin/rimokon|g; s|%h/.local/bin/rimokon|/usr/bin/rimokon|g' \
    examples/systemd/lgtv-devmode-renew.service > "$SYSTEMD_UNITS/lgtv-devmode-renew.service"
# mktemp creates a private directory. The container's root must be able to
# access the mounted children, even if Docker uses a user namespace.
chmod 755 "$scratch/verify"

# This predecessor is used only inside the verification containers. The
# beam-tv Debian/RPM package was never published.
printf '#!/bin/sh\nexit 9\n' > "$scratch/verify/old-beam"
export UPGRADE_FIXTURE="$scratch/verify/old-beam"
for format in deb rpm; do
    "$scratch/nfpm" package --config packaging/linux/nfpm.yaml --packager "$format" \
        --target "$dist/rimokon-linux-$arch.$format"
    test -s "$dist/rimokon-linux-$arch.$format"
    "$scratch/nfpm" package --config packaging/linux/upgrade-fixture.yaml --packager "$format" \
        --target "$scratch/verify/legacy.$format"
    test -s "$scratch/verify/legacy.$format"
done
(cd "$dist" && sha256sum "rimokon-linux-$arch.deb" "rimokon-linux-$arch.rpm") > "$scratch/verify/SHA256SUMS"

# Run the package manager and the installed application in the same clean
# container. No network, user config, daemon sockets or release token enter it.
for image in ubuntu:24.04 debian:stable fedora:latest; do
    case "$image" in
        ubuntu:*|debian:*) format=deb ;;
        fedora:*) format=rpm ;;
    esac
    docker run --rm --init --network none \
        --mount "type=bind,src=$dist,dst=/packages,readonly" \
        --mount "type=bind,src=$scratch/verify,dst=/verify,readonly" \
        "$image" /bin/bash /verify/check-installed.sh "$tag" "$arch" "$format" "$release_binary"
done
