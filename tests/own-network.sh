#!/bin/sh
# own-network.sh <command...>: runs the command in a network of its own (loopback only) where no
# connection out is given one of Sunshine's ports, or an LG TV's 36866, as the test jobs on CI
# have it.
#
# beam screen won't start Sunshine while a port it needs (47984, 47989, 47990, 48010) is taken,
# and those lie in the range the system gives to connections out: a test's own connection on
# 127.0.0.1 that happens to be given one fails the screen's tests. One that's given 36866 keeps the
# LG simulator from starting on that address for a minute. CI's runners reserve them with
# sysctl (.github/workflows/ci.yml); the Nix build can't, as its network is the sandbox's, so it
# runs its tests through this, which makes a network of its own (user and network namespaces,
# no root needed) and reserves them there. A reservation is a network's own: the Go contract
# tests, which make another network inside this one, reserve them again in it
# (core/internal/contract/namespace_linux.go).
#
# The command runs with the same user and group ids. Where namespaces aren't allowed, an
# ordinary manual run proceeds with a warning. RIMOKON_TEST_OWN_NETWORK=1 requires the network:
# this is used by the Nix checks so a successful derivation proves its tests were isolated.
# UNSHARE and IP name the programs to use (default: unshare and ip on PATH)
set -eu
unshare=${UNSHARE:-unshare}
ip=${IP:-ip}
# (the workflows and namespace_linux.go have the same list)
ports=36866,47984,47989,47990,48010
if ! "$unshare" --user --map-root-user --net true 2>/dev/null; then
  echo "own-network.sh: no network of its own here (unshare --user --net isn't allowed); the reserved ports aren't kept free" >&2
  if [ "${RIMOKON_TEST_OWN_NETWORK:-0}" != 0 ]; then
    exit 1
  fi
  exec "$@"
fi
# As root of the new namespaces: loopback up, the ports reserved; then back to these ids
# shellcheck disable=SC2016 # (the inner shell expands them)
exec "$unshare" --user --map-root-user --net -- sh -euc '
  ip=$1 ports=$2 unshare=$3 uid=$4 gid=$5
  shift 5
  "$ip" link set lo up
  echo "$ports" > /proc/sys/net/ipv4/ip_local_reserved_ports
  exec "$unshare" --user --map-user="$uid" --map-group="$gid" -- "$@"
' sh "$ip" "$ports" "$unshare" "$(id -u)" "$(id -g)" "$@"
