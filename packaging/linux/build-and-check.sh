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
export ARCH="$arch" VERSION="${tag#v}" BEAM_BINARY="$dist/beam-linux-$arch"
export BEAM_NO_DISCOVERY=1
[[ -f $BEAM_BINARY && -x $BEAM_BINARY && ! -L $BEAM_BINARY ]]
SOURCE_DATE_EPOCH=$(git show -s --format=%ct HEAD)
export SOURCE_DATE_EPOCH

scratch=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/beam-packages.XXXXXX")
trap 'rm -rf -- "$scratch"' EXIT
# The executable dispatches on its invocation name, not the release filename.
ln -s "$BEAM_BINARY" "$scratch/beam"
[[ $("$scratch/beam" version) == "Beam $tag" ]]
# The packager is a build-time tool only, pinned and verified by Go's module
# checksum database. The standalone Beam executable is never rebuilt here.
GOBIN="$scratch" go install github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.48.0
mkdir "$scratch/verify"
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go -C core build -trimpath -o "$scratch/verify/lg-sim" ./cmd/lg-sim
cp packaging/linux/check-installed.sh "$scratch/verify/"
# mktemp creates a private directory. The container's root must be able to
# access the mounted children, even if Docker uses a user namespace.
chmod 755 "$scratch/verify"

for format in deb rpm; do
    "$scratch/nfpm" package --config packaging/linux/nfpm.yaml --packager "$format" \
        --target "$dist/beam-linux-$arch.$format"
    test -s "$dist/beam-linux-$arch.$format"
done
(cd "$dist" && sha256sum "beam-linux-$arch.deb" "beam-linux-$arch.rpm") > "$scratch/verify/SHA256SUMS"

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
        "$image" /bin/bash /verify/check-installed.sh "$tag" "$arch" "$format"
done
