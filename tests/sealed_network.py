"""Whether this process is in a network that can't reach a real device: what tests/e2e/run's
and scripts/tv-emulator's namespaces must be before a test there turns Beam's discovery back
on (BEAM_NO_DISCOVERY unset; CONTRIBUTING.md, "Tests").

A network namespace alone isn't enough: mDNS can still get out through the host's daemons,
whose Unix sockets a namespace doesn't hide (avahi-daemon for nss-mdns, the system D-Bus for
avahi-resolve, systemd-resolved, nscd, mDNSResponder, winbind). Both scripts also put an empty tmpfs over those
folders in a mount namespace of their own. So sealed() checks all of it:

- every interface is loopback or a dummy (no ethernet, Wi-Fi, bridge, tunnel or veth);
- every IPv4 address is loopback or in TEST-NET-1 (192.0.2.0/24, which no real network uses);
- every IPv6 address is loopback or link-local (which can't leave a dummy);
- none of the host's name-service sockets answers.
"""
import ipaddress
import json
import shutil
import socket
import subprocess

TEST_NET = ipaddress.ip_network("192.0.2.0/24")
# The daemons that would resolve a .local name (multicast on the host's own network) for us
HOST_SOCKETS = ("/run/avahi-daemon/socket", "/var/run/avahi-daemon/socket",
                "/run/dbus/system_bus_socket", "/var/run/dbus/system_bus_socket",
                "/run/systemd/resolve/io.systemd.Resolve", "/run/nscd/socket",
                "/run/mdnsd", "/var/run/mdnsd",   # mDNSResponder's, where it's the system's mDNS
                "/run/samba/winbindd/pipe", "/var/run/samba/winbindd/pipe")   # winbind's: NetBIOS names


def links():
    """`ip -j -d addr`: every interface with its kind and addresses, or None if it can't be read."""
    if not shutil.which("ip"):
        return None
    try:
        out = subprocess.run(["ip", "-j", "-d", "addr"], capture_output=True, text=True, timeout=10, check=False)
        return json.loads(out.stdout)
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return None


def why_not_sealed():
    """What lets this network reach past the test network, or None when nothing does."""
    found = links()
    if found is None:
        return "can't list the interfaces (ip -j -d addr)"
    for link in found:
        name = link.get("ifname", "?")
        kind = (link.get("linkinfo") or {}).get("info_kind")
        if link.get("link_type") != "loopback" and kind != "dummy":
            return f"interface {name} isn't loopback or a dummy"
        for a in link.get("addr_info", []):
            try:
                ip = ipaddress.ip_address(a.get("local", ""))
            except ValueError:
                return f"interface {name} has an address that can't be read: {a.get('local')!r}"
            if ip.is_loopback or (ip.version == 4 and ip in TEST_NET) or (ip.version == 6 and ip.is_link_local):
                continue
            return f"interface {name} has {ip}, outside loopback and {TEST_NET}"
    for path in HOST_SOCKETS:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
            s.settimeout(1)
            try:
                s.connect(path)
            except OSError:
                continue
            return f"{path} answers: the host's name service could look up .local names on its network"
    return None


def sealed():
    return why_not_sealed() is None
