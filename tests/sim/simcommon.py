"""What the TV simulators share: SSDP answers, a self-signed certificate, Wake-on-LAN,
and the /_sim/ endpoints the tests read and steer a simulator through.

The simulators stand in for a TV's side of its control protocol, so Beam's side can be
tested end to end. They are not the TV's firmware: they answer what the public client
libraries send, in the shapes those libraries expect, and keep just enough state
(power, volume, the app on screen, what was pressed) for a test to check what happened.
"""
import asyncio
import atexit
import os
import re
import shutil
import signal
import socket
import struct
import subprocess
import tempfile

SSDP_GROUP, SSDP_PORT = "239.255.255.250", 1900


def make_cert(common_name):
    """(certfile, keyfile) for a throwaway self-signed certificate, as TVs serve on the LAN."""
    d = tempfile.mkdtemp(prefix="beam-sim-cert-")
    atexit.register(shutil.rmtree, d, ignore_errors=True)
    cert, key = os.path.join(d, "cert.pem"), os.path.join(d, "key.pem")
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2",
                    "-subj", f"/CN={common_name}", "-keyout", key, "-out", cert],
                   check=True, capture_output=True, timeout=60)
    return cert, key


class SSDP(asyncio.DatagramProtocol):
    """Answers M-SEARCH like a UPnP device: unicast to the address, and multicast when
    `join` (the interface address multicast arrives on) is given. Replies come from the
    device's own address, which is what Beam checks them against.

    answers: [(st, location, usn)]; a search for one of them, ssdp:all or upnp:rootdevice
    gets those that match. A UPnP device's USN is "<usn>::<st>"; with usn_suffix=False it's
    <usn> as given (Roku answers "uuid:roku:ecp:<serial>")."""

    def __init__(self, host, answers, server, usn_suffix=True):
        self.host, self.answers, self.server, self.usn_suffix = host, answers, server, usn_suffix
        self.transport = None
        self.enabled = True

    def connection_made(self, transport):
        self.transport = transport

    def datagram_received(self, data, addr):
        if not self.enabled:
            return
        text = data.decode(errors="ignore")
        if not text.startswith("M-SEARCH"):
            return
        m = re.search(r"(?im)^st:\s*(\S+)", text)
        st = m.group(1) if m else ""
        for want, location, usn in self.answers:
            if st in (want, "ssdp:all") or (st == "upnp:rootdevice" and want == self.answers[0][0]):
                if self.usn_suffix:
                    usn = f"{usn}::{want}"
                reply = ("HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\n"
                         f"LOCATION: {location}\r\nSERVER: {self.server}\r\nST: {want}\r\n"
                         f"USN: {usn}\r\n\r\n")
                self.transport.sendto(reply.encode(), addr)


async def start_ssdp(host, join, answers, server, port=SSDP_PORT, usn_suffix=True):
    """The SSDP responder: on host:port (1900; 0 picks a free one, which proto.port then
    says), and on the multicast group via `join` if given."""
    loop = asyncio.get_running_loop()
    proto = SSDP(host, answers, server, usn_suffix)
    uni = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    uni.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    uni.bind((host, port))
    proto.port = uni.getsockname()[1]
    transport, _ = await loop.create_datagram_endpoint(lambda: proto, sock=uni)
    if join:
        multi = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        multi.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        multi.bind((SSDP_GROUP, proto.port))
        multi.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP,
                         struct.pack("4s4s", socket.inet_aton(SSDP_GROUP), socket.inet_aton(join)))

        class Relay(asyncio.DatagramProtocol):  # a multicast search, answered from the unicast socket
            def datagram_received(self, data, addr):
                proto.datagram_received(data, addr)
        await loop.create_datagram_endpoint(Relay, sock=multi)
    return proto


class WakeOnLan(asyncio.DatagramProtocol):
    """Calls wake() when a magic packet for `mac` arrives on UDP 9 or 7."""

    def __init__(self, mac, wake):
        self.packet = b"\xff" * 6 + bytes.fromhex(mac.replace(":", "")) * 16
        self.wake = wake

    def datagram_received(self, data, addr):
        if self.packet in data:
            self.wake()


async def start_wol(mac, wake):
    loop = asyncio.get_running_loop()
    for port in (9, 7):
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        try:
            s.bind(("", port))
        except OSError:  # ports under 1024 need root outside tv-emulator's network: no Wake-on-LAN then
            s.close()
            continue
        await loop.create_datagram_endpoint(lambda: WakeOnLan(mac, wake), sock=s)


def add_sim_routes(app, sim, web):
    """GET /_sim/state: the simulator's state as JSON. POST /_sim/set with a JSON object:
    change it (e.g. {"pairing": "deny"} or {"power": "off"}); sim.set(dict) applies it."""
    async def state(request):
        return web.json_response(sim.state())

    async def set_(request):
        try:
            changes = await request.json()
        except ValueError:
            return web.json_response({"error": "send a JSON object"}, status=400)
        if not isinstance(changes, dict):
            return web.json_response({"error": "send a JSON object"}, status=400)
        try:
            await sim.set(changes)
        except (ValueError, TypeError, OverflowError) as e:  # a value the simulator can't take
            return web.json_response({"error": str(e)}, status=400)
        return web.json_response(sim.state())

    app.router.add_get("/_sim/state", state)
    app.router.add_post("/_sim/set", set_)


async def until_stopped():
    """Wait for SIGTERM or SIGINT (tv-emulator stop sends SIGTERM)."""
    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGTERM, signal.SIGINT):
        loop.add_signal_handler(sig, stop.set)
    await stop.wait()
