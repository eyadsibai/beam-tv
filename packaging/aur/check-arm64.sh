#!/usr/bin/env bash
# Build the prebuilt package for arm64 without executing its binary on x86_64.
# The native arm64 release job has already run its contract and smoke tests.
set -euo pipefail
[[ -e /.dockerenv || -e /run/.containerenv ]]
cd "$1"
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
sed -e 's/^CARCH=.*/CARCH="aarch64"/' \
    -e 's/^CHOST=.*/CHOST="aarch64-unknown-linux-gnu"/' \
    /etc/makepkg.conf > "$scratch/makepkg.conf"
PKGDEST="$scratch" makepkg --config "$scratch/makepkg.conf" --nodeps --noconfirm
archives=("$scratch"/rimokon-bin-*-aarch64.pkg.tar.zst)
[[ ${#archives[@]} == 1 && -f ${archives[0]} ]]
mkdir "$scratch/stage"
bsdtar -xf "${archives[0]}" -C "$scratch/stage"
grep -Fxq 'arch = aarch64' "$scratch/stage/.PKGINFO"
input=(src/rimokon-*-aarch64)
[[ ${#input[@]} == 1 && -f ${input[0]} ]]
cmp "$scratch/stage/usr/lib/beam-tv/bin/rimokon" "${input[0]}"
echo 'arm64 finished package matches the verified source executable'
