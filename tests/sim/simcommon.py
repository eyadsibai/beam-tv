"""What the TV simulators share: SSDP answers, a self-signed certificate, Wake-on-LAN,
a DLNA AVTransport (the player a TV is cast to), and the /_sim/ endpoints the tests read and
steer a simulator through.

The simulators stand in for a TV's side of its control protocol, so Beam's side can be
tested end to end. They are not the TV's firmware: they answer what the public client
libraries send, in the shapes those libraries expect, and keep just enough state
(power, volume, the app on screen, what was pressed) for a test to check what happened.
"""
import asyncio
import atexit
import html
import http.client
import os
import re
import shutil
import signal
import socket
import struct
import subprocess
import tempfile
import threading
import time
import urllib.parse
from xml.sax.saxutils import escape

SSDP_GROUP, SSDP_PORT = "239.255.255.250", 1900
AVT = "urn:schemas-upnp-org:service:AVTransport:1"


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


def soap_envelope(body):
    return ('<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
            f's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>{body}</s:Body></s:Envelope>')


def upnp_fault(code, text):
    return soap_envelope('<s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail>'
                         f'<UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>{code}</errorCode>'
                         f'<errorDescription>{text}</errorDescription></UPnPError></detail></s:Fault>')


def hms_secs(t):
    """"1:02:03" (or "0:00:05.000") -> seconds; None for anything else (NOT_IMPLEMENTED, "")."""
    m = re.fullmatch(r"(\d+):(\d\d):(\d\d)(?:\.\d+)?", (t or "").strip())
    return int(m[1]) * 3600 + int(m[2]) * 60 + int(m[3]) if m else None


class AVTransport:
    """A MediaRenderer's AVTransport, as a TV's DLNA player answers it: SetAVTransportURI, Play,
    Pause, Stop, Seek and the Get*Info actions. Playback follows a clock from Play (standing still
    while paused). Play fetches the video as a TV does, from the TV's own address (`host`),
    reading all of it (or `fetch_limit` bytes) in a thread; each fetch is recorded: its HTTP status,
    the bytes read and when it began. {"refuse": true} in set() makes SetAVTransportURI fail."""

    ACTIONS = {"SetAVTransportURI", "Play", "Pause", "Stop", "Seek", "GetTransportInfo", "GetPositionInfo",
               "GetMediaInfo"}

    def __init__(self, host, fetch_limit=None):
        self.host, self.fetch_limit = host, fetch_limit
        self.lock = threading.Lock()
        self.refuse, self.gen = False, 0
        self.clear()

    def clear(self):
        """Back to a renderer with nothing loaded; a fetch still running is left out of the new log."""
        with self.lock:
            self.transport, self.uri, self.duration = "NO_MEDIA_PRESENT", "", ""
            self.played_at, self.pos_base = 0.0, 0
            self.actions, self.fetches = [], []   # (action, monotonic time); one dict per fetch
            self.gen += 1

    def state(self):
        with self.lock:
            return {"state": self.transport, "uri": self.uri, "position": self.position(),
                    "actions": [a for a, _ in self.actions], "action_times": [[a, t] for a, t in self.actions],
                    "fetches": [dict(f) for f in self.fetches], "refuse": self.refuse}

    def position(self):
        if self.transport not in ("PLAYING", "PAUSED_PLAYBACK"):
            return 0
        secs = self.pos_base + (int(time.monotonic() - self.played_at) if self.transport == "PLAYING" else 0)
        total = hms_secs(self.duration)
        return min(secs, total) if total is not None else secs

    def fetch(self, uri, gen):
        rec = {"status": 0, "bytes": 0, "at": time.monotonic(), "done": False}
        with self.lock:
            if gen != self.gen:
                return
            self.fetches.append(rec)
        try:
            u = urllib.parse.urlsplit(uri)
            conn = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=30, source_address=(self.host, 0))
            conn.request("GET", u.path + ("?" + u.query if u.query else ""), headers={"Range": "bytes=0-"})
            r = conn.getresponse()
            rec["status"] = r.status
            left = self.fetch_limit
            while left is None or left > 0:
                chunk = r.read(65536 if left is None else min(65536, left))
                if not chunk:
                    break
                rec["bytes"] += len(chunk)
                left = None if left is None else left - len(chunk)
            conn.close()
        except (OSError, http.client.HTTPException, ValueError):
            pass
        rec["done"] = True

    def soap(self, action, body):
        """(HTTP status, SOAP reply) for one action, `body` being the request's XML."""
        def arg(name):
            m = re.search(rf"<{name}>([^<]*)</{name}>", body, re.S)
            return html.unescape(m.group(1)) if m else ""

        with self.lock:
            self.actions.append((action, time.monotonic()))
            if action not in self.ACTIONS:
                return 500, upnp_fault(401, "Invalid Action")
            out = ""
            if action == "SetAVTransportURI":
                if self.refuse:
                    return 500, upnp_fault(714, "Illegal MIME-type")
                self.uri, self.transport, self.pos_base = arg("CurrentURI"), "STOPPED", 0
                m = re.search(r'duration="([^"]+)"', arg("CurrentURIMetaData"))
                self.duration = m.group(1) if m else ""
            elif action == "Play":
                if not self.uri:
                    return 500, upnp_fault(701, "Transition not available")
                if self.transport != "PAUSED_PLAYBACK":  # from the start; a resume goes on from where it paused
                    self.pos_base = 0
                    threading.Thread(target=self.fetch, args=(self.uri, self.gen), daemon=True).start()
                if self.transport != "PLAYING":
                    self.played_at = time.monotonic()
                self.transport = "PLAYING"
            elif action == "Pause":
                if self.transport == "PLAYING":
                    self.pos_base, self.transport = self.position(), "PAUSED_PLAYBACK"
            elif action == "Stop":
                self.transport, self.pos_base = ("STOPPED" if self.uri else "NO_MEDIA_PRESENT"), 0
            elif action == "Seek":
                target = hms_secs(arg("Target"))
                if arg("Unit") != "REL_TIME":
                    return 500, upnp_fault(710, "Seek mode not supported")
                if target is None or self.transport not in ("PLAYING", "PAUSED_PLAYBACK"):
                    return 500, upnp_fault(711, "Illegal seek target")
                total = hms_secs(self.duration)
                self.pos_base, self.played_at = min(target, total) if total is not None else target, time.monotonic()
            elif action == "GetTransportInfo":
                out = (f"<CurrentTransportState>{self.transport}</CurrentTransportState>"
                       "<CurrentTransportStatus>OK</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed>")
            elif action == "GetPositionInfo":
                p = self.position()
                out = (f"<Track>1</Track><TrackDuration>{self.duration or 'NOT_IMPLEMENTED'}</TrackDuration>"
                       f"<TrackURI>{escape(self.uri)}</TrackURI>"
                       f"<RelTime>{p // 3600}:{p // 60 % 60:02}:{p % 60:02}</RelTime>")
            elif action == "GetMediaInfo":
                out = f"<NrTracks>{int(bool(self.uri))}</NrTracks><CurrentURI>{escape(self.uri)}</CurrentURI>"
        return 200, soap_envelope(f'<u:{action}Response xmlns:u="{AVT}">{out}</u:{action}Response>')
