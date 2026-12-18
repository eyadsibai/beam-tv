#!/usr/bin/env python3
"""cast_sim.py: a Google Cast device (a Chromecast) for Beam's tests, stdlib only.

  python3 tests/sim/cast_sim.py --host 127.x.y.z

It serves on the ports a real device uses, so it needs an address of its own:
  8009  CASTV2 over TLS: the connection, heartbeat, receiver, media and YouTube MDX namespaces
  8443  HTTPS: /setup/eureka_info (the device's name and model)
  8008  HTTP: /setup/eureka_info too, and the test endpoints /_sim/state and /_sim/set

It answers what a sender (pychromecast, or Beam's Go castv2 client) sends, in the shapes a
real device answers with: RECEIVER_STATUS, LAUNCH_ERROR, MEDIA_STATUS, LOAD_FAILED,
INVALID_REQUEST, mdxSessionStatus, PONG. It keeps the device's volume and mute, the app on
it, and a media session whose clock runs (the `speed` knob makes it run faster, so a video
FINISHES in a test's time). It isn't the firmware: device authentication, queues, and every
app but the Default Media Receiver (CC1AD845), YouTube (233637DE), the Backdrop and a
stand-in for someone else's app aren't there.

CastMessage, the one protobuf message of the protocol, is framed and parsed by hand here
(encode() and decode()), as Beam's Go client does it: tests/sim/cast_frames.json holds
frames pychromecast's own encoder made, which both must read and write byte for byte.

POST /_sim/set takes a JSON object of changes:
  clear: true              forget what was recorded (messages, loads, screen ids)
  reset: true              a device as just plugged in: idle, volume 30, unmuted, every mode off
  name, model              what eureka_info says (name "" and model "": as a device that
                           leaves them out)
  volume (0-100), muted, app (an app id, or "" for none)
  duration, speed          the next LOAD's length in seconds, and how fast the clock runs
  modes:
    refuse: true           8009 closed (connection refused)
    silent: true           TLS accepted on 8009, nothing answered
    drop_after: N          a connection is closed after N messages from the sender (0: never)
    no_eureka: true        eureka_info answers 404 on both ports
    no_https_eureka: true  eureka_info answers 404 on 8443 only (8008 still answers)
    eureka_403: true       eureka_info answers 403 unless an explicit empty Host is sent, as a
                           device does to a Host it doesn't take (pychromecast then retries
                           with an empty one)
    refuse_load: true      LOAD answers LOAD_FAILED
    refuse_volume: true    SET_VOLUME (a level or a mute) answers INVALID_REQUEST
    no_mdx: true           the YouTube app never answers getMdxSessionStatus
    no_pong: true          PINGs aren't answered (nor are any sent)
  playing: {"url", "state"} now: a sender (not the test's) has the Default Media Receiver
                           play url (state PLAYING, or PAUSED), launching it if need be
  foreign: "load"|"app"    now: another sender loads something else in the session, or
                           another app takes over the device
  finish: true             now: the video playing ends (IDLE, FINISHED)
  drop: true               now: it hangs up on every sender, and goes on listening

GET /_sim/state returns the state and what was recorded: every message received
({"ns", "type", "dest"}, the namespace without its urn:x-cast:com.google.cast. prefix),
each LOAD's media, the screen ids handed out, and the connections open now.
"""
import argparse
import http.server
import json
import os
import shutil
import socket
import socketserver
import ssl
import struct
import sys
import threading
import time
import urllib.parse

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import simcommon  # noqa: E402

CAST_PORT, HTTPS_PORT, HTTP_PORT = 8009, 8443, 8008
MAX_FRAME = 64 * 1024
NS = "urn:x-cast:com.google.cast."
NS_CONNECTION, NS_HEARTBEAT = NS + "tp.connection", NS + "tp.heartbeat"
NS_RECEIVER, NS_MEDIA = NS + "receiver", NS + "media"
NS_MDX = "urn:x-cast:com.google.youtube.mdx"
PLATFORM = "receiver-0"
NAME, MODEL = "Kitchen TV", "Chromecast Ultra"
UDN = "5bb2a2d0-7c3b-11ee-b962-0242ac120002"
SCREEN_ID = "sim-screen-"
# The apps it knows: id -> (displayName, namespaces)
APPS = {
    "CC1AD845": ("Default Media Receiver", [NS_MEDIA]),
    "233637DE": ("YouTube", [NS_MEDIA, NS_MDX]),
    "E8C28D3C": ("Backdrop", []),
    "CA5E8412": ("Netflix", [NS_MEDIA]),    # someone else's app, for `foreign: "app"`
}
FOREIGN_APP = "CA5E8412"
FOREIGN_URL = "http://192.0.2.99/someone-else.mp4"


# ---------- CastMessage: protobuf by hand ----------
# message CastMessage {
#   required ProtocolVersion protocol_version = 1;  // CASTV2_1_0 = 0
#   required string source_id = 2;
#   required string destination_id = 3;
#   required string namespace = 4;
#   required PayloadType payload_type = 5;          // STRING = 0, BINARY = 1
#   optional string payload_utf8 = 6;
#   optional bytes payload_binary = 7;
# }

def _varint(n):
    out = bytearray()
    while True:
        b = n & 0x7F
        n >>= 7
        if n:
            out.append(b | 0x80)
        else:
            out.append(b)
            return bytes(out)


def _read_varint(data, i):
    shift = n = 0
    while True:
        if i >= len(data):
            raise ValueError("truncated varint")
        b = data[i]
        i += 1
        n |= (b & 0x7F) << shift
        if not b & 0x80:
            return n, i
        shift += 7
        if shift > 63:
            raise ValueError("varint too long")


def encode(msg):
    """A CastMessage dict -> its protobuf bytes, fields in number order as protobuf writes them.
    Keys: source, dest, namespace, payload (str) or binary (bytes); version and payload_type 0
    unless given."""
    out = bytearray()
    out += b"\x08" + _varint(msg.get("version", 0))
    for tag, key in ((0x12, "source"), (0x1A, "dest"), (0x22, "namespace")):
        raw = msg[key].encode()
        out += bytes([tag]) + _varint(len(raw)) + raw
    binary = msg.get("binary")
    out += b"\x28" + _varint(msg.get("payload_type", 1 if binary is not None else 0))
    if msg.get("payload") is not None:
        raw = msg["payload"].encode()
        out += b"\x32" + _varint(len(raw)) + raw
    if binary is not None:
        out += b"\x3A" + _varint(len(binary)) + binary
    return bytes(out)


def decode(data):
    """Protobuf bytes -> a CastMessage dict (as encode() takes); ValueError when they aren't one."""
    msg, i = {}, 0
    names = {1: "version", 2: "source", 3: "dest", 4: "namespace", 5: "payload_type", 6: "payload", 7: "binary"}
    while i < len(data):
        key, i = _read_varint(data, i)
        field, wire = key >> 3, key & 7
        if wire == 0:
            value, i = _read_varint(data, i)
        elif wire == 2:
            size, i = _read_varint(data, i)
            if i + size > len(data):
                raise ValueError("truncated field")
            value, i = data[i:i + size], i + size
        elif wire in (1, 5):   # fixed64, fixed32
            size = 8 if wire == 1 else 4
            if i + size > len(data):
                raise ValueError("truncated field")
            value, i = data[i:i + size], i + size
        else:
            raise ValueError(f"wire type {wire}")
        name = names.get(field)
        if name is None:
            continue   # unknown fields are skipped, as protobuf does
        if name in ("source", "dest", "namespace", "payload"):
            if wire != 2:
                raise ValueError(f"field {field} isn't length-delimited")
            value = bytes(value).decode()
        elif name == "binary":
            value = bytes(value)
        elif wire != 0:
            raise ValueError(f"field {field} isn't a varint")
        msg[name] = value
    for need in ("version", "source", "dest", "namespace", "payload_type"):
        if need not in msg:
            raise ValueError(f"no {need}")
    return msg


def frame(msg):
    body = encode(msg)
    return struct.pack(">I", len(body)) + body


# ---------- the device ----------

class Device:
    def __init__(self, host):
        self.host = host
        self.lock = threading.RLock()
        self.conns = set()
        self.next_session = 1
        self.reset()

    def reset(self):
        with self.lock:
            self.name, self.model = NAME, MODEL
            self.level, self.muted = 0.3, False
            self.app = None            # {"appId", "displayName", "namespaces", "sessionId", "transportId"}
            self.media = None          # the media session, or None
            self.last_idle = None      # an IDLE status left after the session ended
            self.duration, self.speed = 600.0, 1.0
            self.refuse = self.silent = self.no_eureka = self.refuse_load = False
            self.no_https_eureka = self.eureka_403 = False
            self.no_mdx = self.no_pong = self.refuse_volume = False
            self.drop_after = 0
            self.clear()

    def clear(self):
        with self.lock:
            self.messages, self.loads, self.screen_ids = [], [], []
            self.eureka = []   # each eureka_info request: {"port", "host"} (its Host header)

    # --- state ---

    def launch(self, app_id):
        name, namespaces = APPS[app_id]
        n = self.next_session
        self.next_session += 1
        self.app = {"appId": app_id, "displayName": name, "namespaces": [{"name": ns} for ns in namespaces],
                    "sessionId": f"sim-session-{n}", "transportId": f"web-{n}", "statusText": name,
                    "isIdleScreen": app_id == "E8C28D3C", "launchedFromCloud": False}
        self.media, self.last_idle = None, None

    def receiver_status(self, request_id=0):
        st = {"volume": {"controlType": "attenuation", "level": self.level, "muted": self.muted, "stepInterval": 0.05},
              "isActiveInput": True, "isStandBy": False}
        if self.app:
            st["applications"] = [dict(self.app)]
        return {"type": "RECEIVER_STATUS", "requestId": request_id, "status": st}

    def position(self):
        m = self.media
        if m["state"] == "PLAYING":
            return min(m["duration"], m["at"] + (time.monotonic() - m["since"]) * self.speed)
        return m["at"]

    def media_status(self, request_id=0, full=True):
        if self.media is None:
            status = [self.last_idle] if (self.last_idle and request_id == 0) else []
            return {"type": "MEDIA_STATUS", "requestId": request_id, "status": status}
        m = self.media
        st = {"mediaSessionId": m["id"], "playbackRate": 1, "playerState": m["state"],
              "currentTime": round(self.position(), 3), "supportedMediaCommands": 274447,
              "volume": {"level": 1, "muted": False}, "activeTrackIds": m["active"], "currentItemId": 1,
              "repeatMode": "REPEAT_OFF"}
        if full:
            st["media"] = m["info"]
        return {"type": "MEDIA_STATUS", "requestId": request_id, "status": [st]}

    def end_session(self, reason):
        """The session ends: an IDLE status with why, then no session."""
        m = self.media
        self.last_idle = {"mediaSessionId": m["id"], "playbackRate": 1, "playerState": "IDLE",
                          "currentTime": round(self.position(), 3), "supportedMediaCommands": 274447,
                          "volume": {"level": 1, "muted": False}, "idleReason": reason}
        self.media = None

    def tick(self):
        """The clock: a video that has played to its end FINISHES."""
        with self.lock:
            m = self.media
            if m and m["state"] == "PLAYING" and self.position() >= m["duration"]:
                m["at"] = m["duration"]
                self.end_session("FINISHED")
                self.broadcast_media()

    # --- sending to connections ---

    def broadcast_receiver(self, skip=None):
        for c in list(self.conns):
            if c is not skip:
                c.send(PLATFORM, NS_RECEIVER, self.receiver_status())

    def broadcast_media(self, skip=None):
        if not self.app:
            return
        tid = self.app["transportId"]
        msg = self.media_status()
        for c in list(self.conns):
            if c is not skip and tid in c.channels:
                c.send(tid, NS_MEDIA, msg)

    def foreign(self, what):
        with self.lock:
            if what == "app":
                self.launch(FOREIGN_APP)
                self.broadcast_receiver()
            elif what == "load":
                if self.media is None:
                    raise ValueError("foreign load needs a media session")
                info = {"contentId": FOREIGN_URL, "contentType": "video/mp4", "streamType": "BUFFERED",
                        "duration": self.duration, "metadata": {"metadataType": 0, "title": "Someone else's"}}
                n = self.next_session
                self.next_session += 1
                self.media.update(info=info, at=0.0, since=time.monotonic(), state="PLAYING", id=n, active=[])
                self.broadcast_media()
            else:
                raise ValueError(f"foreign is load or app, not {what!r}")

    def play(self, url, state="PLAYING"):
        with self.lock:
            if not self.app or self.app["appId"] != "CC1AD845":
                self.launch("CC1AD845")
                self.broadcast_receiver()
            n = self.next_session
            self.next_session += 1
            info = {"contentId": url, "contentType": "video/mp4", "streamType": "BUFFERED", "duration": self.duration,
                    "metadata": {"metadataType": 0, "title": "A video"}}
            self.media = {"id": n, "info": info, "duration": self.duration, "state": state, "at": 0.0,
                          "since": time.monotonic(), "active": []}
            self.last_idle = None
            self.broadcast_media()

    def finish(self):
        with self.lock:
            if self.media is None:
                raise ValueError("nothing is playing")
            self.media["at"] = self.media["duration"]
            self.end_session("FINISHED")
            self.broadcast_media()

    def state(self):
        with self.lock:
            return {"name": self.name, "model": self.model, "volume": round(self.level * 100),
                    "level": self.level, "muted": self.muted,
                    "app": self.app["appId"] if self.app else "",
                    "app_name": self.app["displayName"] if self.app else "",
                    "media": None if self.media is None else {
                        "state": self.media["state"], "content": self.media["info"]["contentId"],
                        "position": round(self.position(), 3), "duration": self.media["duration"],
                        "session": self.media["id"]},
                    "messages": list(self.messages), "loads": list(self.loads), "screen_ids": list(self.screen_ids),
                    "eureka": list(self.eureka), "no_https_eureka": self.no_https_eureka,
                    "eureka_403": self.eureka_403,
                    "connections": len(self.conns), "refuse": self.refuse, "silent": self.silent,
                    "drop_after": self.drop_after, "no_eureka": self.no_eureka, "refuse_load": self.refuse_load,
                    "refuse_volume": self.refuse_volume,
                    "no_mdx": self.no_mdx, "no_pong": self.no_pong, "speed": self.speed, "duration": self.duration}


class Conn:
    """One sender's TLS connection on 8009."""

    def __init__(self, dev, sock):
        self.dev, self.sock = dev, sock
        self.wlock = threading.Lock()
        self.channels = set()   # destinations the sender CONNECTed to
        self.peer = "sender-0"
        self.closed = threading.Event()
        self.received = 0

    def send(self, source, namespace, payload, dest=None):
        if self.closed.is_set():
            return
        data = frame({"source": source, "dest": dest or self.peer, "namespace": namespace,
                      "payload": json.dumps(payload, separators=(",", ":"))})
        try:
            with self.wlock:
                self.sock.sendall(data)
        except OSError:
            self.close()

    def close(self):
        if self.closed.is_set():
            return
        self.closed.set()
        with self.dev.lock:
            self.dev.conns.discard(self)
        try:
            self.sock.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        self.sock.close()

    def read_exact(self, n):
        buf = b""
        while len(buf) < n:
            chunk = self.sock.recv(n - len(buf))
            if not chunk:
                raise EOFError
            buf += chunk
        return buf

    def pinger(self):
        while not self.closed.wait(5):
            if not self.dev.no_pong and not self.dev.silent:
                self.send(PLATFORM, NS_HEARTBEAT, {"type": "PING"})

    def run(self):
        threading.Thread(target=self.pinger, daemon=True).start()
        try:
            while True:
                size = struct.unpack(">I", self.read_exact(4))[0]
                if size > MAX_FRAME:
                    break
                msg = decode(self.read_exact(size))
                if self.dev.silent:
                    continue
                self.handle(msg)
                if self.dev.drop_after and self.received >= self.dev.drop_after:
                    break
        except (EOFError, OSError, ValueError, ssl.SSLError):
            pass
        finally:
            self.close()

    def handle(self, msg):
        dev = self.dev
        try:
            data = json.loads(msg.get("payload") or "{}")
        except ValueError:
            return
        if not isinstance(data, dict):
            return
        ns, dest, kind = msg["namespace"], msg["dest"], data.get("type")
        self.peer = msg["source"] or self.peer
        rid = data.get("requestId", 0)
        with dev.lock:
            dev.messages.append({"ns": ns[len(NS):] if ns.startswith(NS) else ns, "type": kind, "dest": dest})
        self.received += 1
        if ns == NS_HEARTBEAT:
            if kind == "PING" and not dev.no_pong:
                self.send(dest, NS_HEARTBEAT, {"type": "PONG"})
            return
        if ns == NS_CONNECTION:
            if kind == "CONNECT":
                self.channels.add(dest)
            elif kind == "CLOSE":
                self.channels.discard(dest)
            return
        with dev.lock:
            if ns == NS_RECEIVER and dest == PLATFORM:
                self.receiver(kind, data, rid)
            elif dev.app and dest == dev.app["transportId"]:
                if ns == NS_MEDIA and any(n["name"] == NS_MEDIA for n in dev.app["namespaces"]):
                    self.media(kind, data, rid)
                elif ns == NS_MDX and dev.app["appId"] == "233637DE":
                    self.mdx(kind)

    def receiver(self, kind, data, rid):
        dev = self.dev
        if kind == "GET_STATUS":
            self.send(PLATFORM, NS_RECEIVER, dev.receiver_status(rid))
        elif kind == "LAUNCH":
            app_id = data.get("appId")
            if app_id not in APPS:
                self.send(PLATFORM, NS_RECEIVER, {"type": "LAUNCH_ERROR", "requestId": rid, "reason": "NOT_FOUND"})
                return
            dev.launch(app_id)
            self.send(PLATFORM, NS_RECEIVER, dev.receiver_status(rid))
            dev.broadcast_receiver(skip=self)
        elif kind == "STOP":
            dev.app, dev.media, dev.last_idle = None, None, None
            self.send(PLATFORM, NS_RECEIVER, dev.receiver_status(rid))
            dev.broadcast_receiver(skip=self)
        elif kind == "SET_VOLUME" and dev.refuse_volume:
            self.send(PLATFORM, NS_RECEIVER, {"type": "INVALID_REQUEST", "requestId": rid, "reason": "INVALID_PARAMS"})
        elif kind == "SET_VOLUME":
            vol = data.get("volume") or {}
            if "level" in vol:
                dev.level = round(max(0.0, min(1.0, float(vol["level"]))), 4)
            if "muted" in vol:
                dev.muted = bool(vol["muted"])
            self.send(PLATFORM, NS_RECEIVER, dev.receiver_status(rid))
            dev.broadcast_receiver(skip=self)
        else:
            self.send(PLATFORM, NS_RECEIVER, {"type": "INVALID_REQUEST", "requestId": rid, "reason": "INVALID_COMMAND"})

    def media(self, kind, data, rid):
        dev = self.dev
        tid = dev.app["transportId"]
        if kind == "GET_STATUS":
            self.send(tid, NS_MEDIA, dev.media_status(rid))
            return
        if kind == "LOAD":
            info = dict(data.get("media") or {})
            dev.loads.append({k: data.get(k) for k in ("media", "currentTime", "autoplay", "activeTrackIds")})
            if dev.refuse_load:
                self.send(tid, NS_MEDIA, {"type": "LOAD_FAILED", "requestId": rid, "itemId": 1,
                                          "detailedErrorCode": 104})
                return
            if dev.media:   # the old session ends, interrupted
                dev.end_session("INTERRUPTED")
            info.setdefault("duration", dev.duration)
            n = dev.next_session
            dev.next_session += 1
            start = float(data.get("currentTime") or 0)
            dev.media = {"id": n, "info": info, "duration": float(info["duration"]),
                         "state": "PLAYING" if data.get("autoplay", True) else "PAUSED",
                         "at": start, "since": time.monotonic(), "active": data.get("activeTrackIds") or []}
            dev.last_idle = None
            self.send(tid, NS_MEDIA, dev.media_status(rid))
            dev.broadcast_media(skip=self)
            return
        if kind not in ("PLAY", "PAUSE", "STOP", "SEEK"):
            self.send(tid, NS_MEDIA, {"type": "INVALID_REQUEST", "requestId": rid, "reason": "INVALID_COMMAND"})
            return
        m = dev.media
        if m is None or data.get("mediaSessionId") != m["id"]:
            self.send(tid, NS_MEDIA, {"type": "INVALID_REQUEST", "requestId": rid,
                                      "reason": "INVALID_MEDIA_SESSION_ID"})
            return
        if kind == "STOP":
            dev.end_session("CANCELLED")
            reply = dev.media_status(0)
            reply["requestId"] = rid
            self.send(tid, NS_MEDIA, reply)
            dev.broadcast_media(skip=self)
            return
        m["at"] = dev.position()
        m["since"] = time.monotonic()
        if kind == "PLAY":
            m["state"] = "PLAYING"
        elif kind == "PAUSE":
            m["state"] = "PAUSED"
        else:
            m["at"] = max(0.0, min(m["duration"], float(data.get("currentTime") or 0)))
            resume = data.get("resumeState")
            if resume == "PLAYBACK_START":
                m["state"] = "PLAYING"
            elif resume == "PLAYBACK_PAUSE":
                m["state"] = "PAUSED"
        self.send(tid, NS_MEDIA, dev.media_status(rid))
        dev.broadcast_media(skip=self)

    def mdx(self, kind):
        dev = self.dev
        if kind != "getMdxSessionStatus" or dev.no_mdx:
            return
        screen = SCREEN_ID + str(len(dev.screen_ids) + 1)
        dev.screen_ids.append(screen)
        self.send(dev.app["transportId"], NS_MDX, {"type": "mdxSessionStatus",
                                                   "data": {"screenId": screen, "deviceId": UDN}})


class CastServer:
    """The TLS listener on 8009, closed while `refuse` is on."""

    def __init__(self, dev, host, context):
        self.dev, self.host, self.context = dev, host, context
        self.sock = None
        self.lock = threading.Lock()
        self.listen()

    def listen(self):
        with self.lock:
            if self.sock is not None:
                return
            s = socket.socket()
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            s.bind((self.host, CAST_PORT))
            s.listen(16)
            self.sock = s
            threading.Thread(target=self.accept, args=(s,), daemon=True).start()

    def close(self):
        with self.lock:
            s, self.sock = self.sock, None
        if s is not None:
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            s.close()

    def accept(self, s):
        while True:
            try:
                raw, _ = s.accept()
            except OSError:
                return
            threading.Thread(target=self.serve, args=(raw,), daemon=True).start()

    def serve(self, raw):
        raw.settimeout(10)
        try:
            tls = self.context.wrap_socket(raw, server_side=True)
        except (OSError, ssl.SSLError):
            raw.close()
            return
        tls.settimeout(None)
        conn = Conn(self.dev, tls)
        with self.dev.lock:
            self.dev.conns.add(conn)
        conn.run()


def http_handler(dev, cast, sim_endpoints):
    class Handler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *args):
            pass

        def reply(self, code, obj):
            body = json.dumps(obj).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self):
            path = urllib.parse.urlsplit(self.path).path
            if path == "/setup/eureka_info":
                host = self.headers.get("Host")
                with dev.lock:
                    dev.eureka.append({"port": HTTP_PORT if sim_endpoints else HTTPS_PORT, "host": host})
                if dev.no_eureka or (dev.no_https_eureka and not sim_endpoints):
                    self.reply(404, {})
                    return
                if dev.eureka_403 and host != "":
                    self.reply(403, {})
                    return
                with dev.lock:
                    info = {"model_name": dev.model, "manufacturer": "Google Inc.", "ssdp_udn": UDN,
                            "capabilities": {"display_supported": True}}
                    if not dev.model:
                        del info["model_name"]
                    body = {"device_info": info}
                    if dev.name:
                        body["name"] = dev.name
                self.reply(200, body)
            elif sim_endpoints and path == "/_sim/state":
                self.reply(200, dev.state())
            else:
                self.reply(404, {})

        def do_POST(self):
            if not sim_endpoints or urllib.parse.urlsplit(self.path).path != "/_sim/set":
                self.reply(404, {})
                return
            try:
                changes = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
                self.apply(changes)
            except (ValueError, TypeError, KeyError) as e:
                self.reply(400, {"error": str(e)})
                return
            self.reply(200, dev.state())

        def apply(self, changes):
            if not isinstance(changes, dict):
                raise ValueError("a JSON object")
            if changes.get("reset"):
                dev.reset()
                with dev.lock:
                    for c in list(dev.conns):
                        c.close()
            if changes.get("clear"):
                dev.clear()
            with dev.lock:
                for key in ("name", "model"):
                    if key in changes:
                        setattr(dev, key, str(changes[key]))
                if "volume" in changes:
                    dev.level = max(0, min(100, int(changes["volume"]))) / 100
                if "muted" in changes:
                    dev.muted = bool(changes["muted"])
                if "app" in changes:
                    if changes["app"]:
                        dev.launch(changes["app"])
                    else:
                        dev.app = dev.media = dev.last_idle = None
                    dev.broadcast_receiver()
                for key in ("duration", "speed"):
                    if key in changes:
                        setattr(dev, key, float(changes[key]))
                for key in ("silent", "no_eureka", "no_https_eureka", "eureka_403", "refuse_load",
                            "refuse_volume", "no_mdx", "no_pong"):
                    if key in changes:
                        setattr(dev, key, bool(changes[key]))
                if "drop_after" in changes:
                    dev.drop_after = int(changes["drop_after"])
            if "refuse" in changes:
                dev.refuse = bool(changes["refuse"])
                if dev.refuse:
                    cast.close()
                    with dev.lock:
                        for c in list(dev.conns):
                            c.close()
            if not dev.refuse:
                cast.listen()
            if changes.get("playing"):
                dev.play(changes["playing"]["url"], changes["playing"].get("state", "PLAYING"))
            if changes.get("foreign"):
                dev.foreign(changes["foreign"])
            if changes.get("finish"):
                dev.finish()
            if changes.get("drop"):
                with dev.lock:
                    for c in list(dev.conns):
                        c.close()

    return Handler


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__.split("\n", 1)[0])
    p.add_argument("--host", default="127.0.0.1")
    a = p.parse_args(argv)
    dev = Device(a.host)
    cert, key = simcommon.make_cert(NAME)
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.minimum_version = ssl.TLSVersion.TLSv1_2
    context.load_cert_chain(cert, key)
    shutil.rmtree(os.path.dirname(cert), ignore_errors=True)   # (a signal ends this with no cleanup)
    cast = CastServer(dev, a.host, context)

    class Server(http.server.ThreadingHTTPServer):
        daemon_threads = True
        allow_reuse_address = True

        def server_bind(self):
            # HTTPServer looks up the address with socket.getfqdn, which can stall
            # for many seconds on macOS CI runners. Neither Eureka endpoint needs it.
            socketserver.TCPServer.server_bind(self)
            self.server_name, self.server_port = self.server_address[:2]

    class TLSServer(Server):
        """HTTPS: each connection's handshake in its own thread, with a deadline, so a client
        that never finishes one can't hold up the others."""

        def finish_request(self, request, client_address):
            request.settimeout(10)
            try:
                tls = context.wrap_socket(request, server_side=True)
            except (OSError, ssl.SSLError):
                return
            try:
                super().finish_request(tls, client_address)
            finally:
                tls.close()

    plain = Server((a.host, HTTP_PORT), http_handler(dev, cast, True))
    secure = TLSServer((a.host, HTTPS_PORT), http_handler(dev, cast, False))
    for srv in (plain, secure):
        threading.Thread(target=srv.serve_forever, daemon=True).start()

    def clock():
        while True:
            time.sleep(0.1)
            dev.tick()
    threading.Thread(target=clock, daemon=True).start()
    print(f"Cast simulator on {a.host} (Cast {CAST_PORT}, eureka {HTTPS_PORT} and {HTTP_PORT}, "
          f"/_sim/ on {HTTP_PORT})", flush=True)
    try:
        threading.Event().wait()
    except KeyboardInterrupt:
        pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
