#!/usr/bin/env bash
# This script must only run in a throwaway verification container.
set -euo pipefail
[[ -e /.dockerenv || -e /run/.containerenv ]]
tag=$1 arch=$2 format=$3 release_binary=$4
case "$release_binary" in
    rimokon-linux-"$arch"|beam-linux-"$arch") ;;
    *) exit 2 ;;
esac
package="/packages/rimokon-linux-$arch.$format"
legacy="/verify/legacy.$format"
marker=/usr/share/doc/beam-tv/upgrade-fixture
(cd /packages && sha256sum -c /verify/SHA256SUMS)
case "$format" in
    deb)
        # First prove a fresh install, then the conflicting old identity's
        # replacement with the same new package.
        dpkg -i "$package"
        [[ $(dpkg-query -W -f='${Package}' rimokon) == rimokon ]]
        [[ -x /usr/bin/rimokon && -L /usr/bin/beam ]]
        dpkg -r rimokon
        dpkg -i "$legacy"
        [[ -x /usr/bin/beam && ! -L /usr/bin/beam && -f $marker ]]
        dpkg -i "$package"
        [[ $(dpkg-query -W -f='${Architecture}' rimokon) == "$arch" ]]
        for field in Provides Conflicts Replaces; do
            [[ $(dpkg-query -W -f="\${$field}" rimokon) == beam-tv ]]
        done
        [[ $(dpkg-query -W -f='${db:Status-Status}' beam-tv 2>/dev/null || true) != installed ]]
        recommends=$(dpkg-query -W -f='${Recommends}' rimokon)
        [[ $recommends == "ffmpeg, yt-dlp" || $recommends == "yt-dlp, ffmpeg" ]]
        [[ -z $(dpkg-query -W -f='${Depends}' rimokon) ]]
        ;;
    rpm)
        # The release package is unsigned. RPM 6 requires a signature by
        # default; check the artifact SHA-256 above and keep RPM digest and
        # dependency checks enabled for this one package.
        rpm -U --nosignature "$package"
        [[ $(rpm -q --qf '%{NAME}' rimokon) == rimokon ]]
        [[ -x /usr/bin/rimokon && -L /usr/bin/beam ]]
        rpm -e rimokon
        rpm -U --nosignature "$legacy"
        [[ -x /usr/bin/beam && ! -L /usr/bin/beam && -f $marker ]]
        rpm -U --nosignature "$package"
        case "$arch" in amd64) rpm_arch=x86_64 ;; arm64) rpm_arch=aarch64 ;; *) exit 1 ;; esac
        [[ $(rpm -q --qf '%{ARCH}' rimokon) == "$rpm_arch" ]]
        for field in provides conflicts obsoletes; do
            relations=$(rpm -q --"$field" rimokon)
            grep -Fxq beam-tv <<<"$relations"
        done
        if rpm -q beam-tv >/dev/null; then
            echo "the legacy RPM was not removed" >&2; exit 1
        fi
        recommends=$(rpm -q --recommends rimokon)
        grep -Fxq ffmpeg <<<"$recommends"
        grep -Fxq yt-dlp <<<"$recommends"
        requires=$(rpm -q --requires rimokon)
        if grep -Eq '^(ffmpeg|yt-dlp|python[^ ]*)( |$)' <<<"$requires"; then
            echo "Beam unexpectedly requires an optional runtime tool" >&2
            exit 1
        fi
        ;;
    *) exit 1 ;;
esac

[[ -x /usr/bin/rimokon && ! -L /usr/bin/rimokon && ! -e $marker ]]
# Fedora's base image need not include diffutils; SHA-256 is also the
# release's integrity check. Each read must succeed before comparing.
release_sum=$(sha256sum < "/packages/$release_binary")
installed_sum=$(sha256sum < /usr/bin/rimokon)
[[ $release_sum == "$installed_sum" ]]
for tool in beam cast dlna tv-screen; do
    [[ $(readlink "/usr/bin/$tool") == /usr/bin/rimokon ]]
done
[[ ! -e /usr/bin/beam-core && ! -L /usr/bin/beam-core ]]
for tool in rimokon beam cast dlna tv-screen; do
    test -e "/usr/share/bash-completion/completions/$tool"
    test -s "/usr/share/fish/vendor_completions.d/$tool.fish"
done
test -s /usr/share/zsh/site-functions/_beam
test -s /usr/share/zsh/site-functions/_rimokon
test -s /usr/share/rimokon/skills/rimokon/SKILL.md
[[ $(readlink /usr/share/rimokon/skills/beam) == /usr/share/rimokon/skills/rimokon ]]
[[ $(readlink /usr/share/beam-tv/skills/beam/SKILL.md) == /usr/share/rimokon/skills/rimokon/SKILL.md ]]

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
rimokon --help > "$HOME/help"
grep -Eq '(beam|rimokon) help <command>' "$HOME/help"
beam --help > "$HOME/beam-help" 2>"$HOME/beam-help.err"
[[ ! -s $HOME/beam-help.err ]]
[[ $(sha256sum < "$HOME/help") == "$(sha256sum < "$HOME/beam-help")" ]]
canonical_version=$(rimokon version)
case "$canonical_version" in
    "Beam $tag"|"Rimokon $tag") ;;
    *) exit 1 ;;
esac
# The bridge must be silent for scripts, and run the same program.
[[ $(beam version 2>"$HOME/beam-version.err") == "$canonical_version" ]]
[[ ! -s $HOME/beam-version.err ]]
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
rimokon tv vol 21
beam tv status > "$HOME/status"
grep -q "volume:  21" "$HOME/status"
echo "Installed $format on $(uname -m): help, release version, aliases and loopback LG volume verified."
