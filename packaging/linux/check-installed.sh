#!/usr/bin/env bash
# This script must only run in a throwaway verification container.
set -euo pipefail
[[ -e /.dockerenv || -e /run/.containerenv ]]
tag=$1 arch=$2 format=$3
package="/packages/beam-linux-$arch.$format"
(cd /packages && sha256sum -c /verify/SHA256SUMS)
case "$format" in
    deb)
        dpkg -i "$package"
        [[ $(dpkg-query -W -f='${Architecture}' beam-tv) == "$arch" ]]
        recommends=$(dpkg-query -W -f='${Recommends}' beam-tv)
        [[ $recommends == "ffmpeg, yt-dlp" || $recommends == "yt-dlp, ffmpeg" ]]
        [[ -z $(dpkg-query -W -f='${Depends}' beam-tv) ]]
        ;;
    rpm)
        # The release package is unsigned. RPM 6 requires a signature by
        # default; check the artifact SHA-256 above and keep RPM digest and
        # dependency checks enabled for this one package.
        rpm -U --nosignature "$package"
        case "$arch" in amd64) rpm_arch=x86_64 ;; arm64) rpm_arch=aarch64 ;; *) exit 1 ;; esac
        [[ $(rpm -q --qf '%{ARCH}' beam-tv) == "$rpm_arch" ]]
        recommends=$(rpm -q --recommends beam-tv)
        grep -Fxq ffmpeg <<<"$recommends"
        grep -Fxq yt-dlp <<<"$recommends"
        requires=$(rpm -q --requires beam-tv)
        if grep -Eq '^(ffmpeg|yt-dlp|python[^ ]*)( |$)' <<<"$requires"; then
            echo "Beam unexpectedly requires an optional runtime tool" >&2
            exit 1
        fi
        ;;
    *) exit 1 ;;
esac

[[ -x /usr/bin/beam && ! -L /usr/bin/beam ]]
# Fedora's base image need not include diffutils; SHA-256 is also the
# release's integrity check. Each read must succeed before comparing.
release_sum=$(sha256sum < "/packages/beam-linux-$arch")
installed_sum=$(sha256sum < /usr/bin/beam)
[[ $release_sum == "$installed_sum" ]]
for tool in cast dlna tv-screen; do
    [[ $(readlink "/usr/bin/$tool") == /usr/bin/beam ]]
done
[[ ! -e /usr/bin/beam-core && ! -L /usr/bin/beam-core ]]
for tool in beam cast dlna tv-screen; do
    test -e "/usr/share/bash-completion/completions/$tool"
    test -s "/usr/share/fish/vendor_completions.d/$tool.fish"
done
test -s /usr/share/zsh/site-functions/_beam

export BEAM_NO_DISCOVERY=1
HOME=$(mktemp -d)
export HOME XDG_CONFIG_HOME="$HOME/config" XDG_DATA_HOME="$HOME/data" XDG_CACHE_HOME="$HOME/cache"
export XDG_STATE_HOME="$HOME/state" XDG_RUNTIME_DIR="$HOME/run"
mkdir -m700 "$XDG_RUNTIME_DIR"
sim_pid=
cleanup() {
    if [[ -n $sim_pid ]]; then
        kill "$sim_pid" 2>/dev/null || true
        wait "$sim_pid" 2>/dev/null || true
    fi
    rm -rf -- "$HOME"
}
trap cleanup EXIT
export PATH=/usr/bin:/bin
beam --help > "$HOME/help"
grep -Fq 'beam help <command>' "$HOME/help"
[[ $(beam version) == "Beam $tag" ]]
for tool in cast dlna tv-screen; do
    "$tool" --help > "$HOME/$tool-help"
    test -s "$HOME/$tool-help"
done
# No setup/discovery, and no TV outside the container's private loopback.
mkdir -p "$XDG_CONFIG_HOME/beam"
printf '%s\n' 'default = "sim"' '[tv.sim]' 'kind = "lg"' 'host = "127.0.0.1"' > "$XDG_CONFIG_HOME/beam/config.toml"
/verify/lg-sim --host 127.0.0.1 > "$HOME/lg-sim.log" 2>&1 &
sim_pid=$!
for _ in $(seq 120); do
    (exec 3<>/dev/tcp/127.0.0.1/3001) 2>/dev/null && break
    kill -0 "$sim_pid"
    sleep 1
done
(exec 3<>/dev/tcp/127.0.0.1/3001) 2>/dev/null
beam tv vol 21
beam tv status > "$HOME/status"
grep -q "volume:  21" "$HOME/status"
echo "Installed $format on $(uname -m): help, release version, aliases and loopback LG volume verified."
