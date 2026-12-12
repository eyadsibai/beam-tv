"""A stand-in DLNA renderer on loopback for the dlna contract tests. It never touches the LAN.

It answers unicast SSDP on port 1900 of its own address (dlna sends its M-SEARCH straight to
the TV's address, never to the multicast group), serves a device description, and takes SOAP
actions on AVTransport and RenderingControl, recording everything it's sent. When told
a video's URL it fetches it, as a TV does, so dlna sees the TV start.

dlna only ever asks a TV's port 1900, so each stub gets an address of its own: on Linux a
free one in 127.0.0.0/8 (all of it is loopback there), so two test runs at once don't
answer each other's searches; elsewhere 127.0.0.1, when its port 1900 is free.

Playback follows `script`, a list of (state, RelTime, TrackDuration): after Play, the
transport state is the first entry's; each GetPositionInfo answers with an entry and moves
to the next; past the end the state is STOPPED (`stop_at_end`), or the last entry repeats.
"""
import html
import http.server
import random
import re
import socket
import sys
import threading
import time
import urllib.request

AVT = "urn:schemas-upnp-org:service:AVTransport:1"
RC = "urn:schemas-upnp-org:service:RenderingControl:1"


class NoSSDPPort(Exception):
    pass


def description(services, base=""):
    svc = "".join(f"<service><serviceType>{st}</serviceType><serviceId>urn:upnp-org:serviceId:{st.split(':')[-2]}"
                  f"</serviceId><controlURL>{base}{ctrl}</controlURL></service>" for st, ctrl in services)
    return ('<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device>'
            '<deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>'
            f'<friendlyName>Stub</friendlyName><serviceList>{svc}</serviceList></device></root>')


class Renderer:
    def __init__(self):
        self.lock = threading.Lock()
        self.searches = []        # (bytes, (ip, port)) per M-SEARCH
        self.actions = []         # {"path", "action", "soapaction", "content_type", "body"}
        self.desc_gets = 0
        self.fetches = []         # status of each fetch of a video URL
        self.reset()
        self.host, self.udp = _ssdp_socket()
        self.http = http.server.ThreadingHTTPServer((self.host, 0), self._handler())
        self.port = self.http.server_address[1]
        self.base = f"http://{self.host}:{self.port}"
        threading.Thread(target=self.http.serve_forever, daemon=True).start()
        threading.Thread(target=self._ssdp, daemon=True).start()

    def reset(self):
        """Back to a plain, stopped renderer that answers everything."""
        self.ssdp_reply = "default"   # "default", None (stay silent), or the reply's text
        self.desc_status = 200
        self.desc_headers = {}
        self.desc = None              # None: both services at /ctl/avt and /ctl/rc
        self.fail = {}                # action -> (status, body) or (status, body, headers)
        self.other_gets = []          # paths GET asked for other than the description
        self.state = "STOPPED"
        self.volume = 21
        self.mute = 0
        self.script = []
        self.stop_at_end = True
        self.playing = False
        self.fetch = True
        self.searches, self.actions, self.fetches, self.desc_gets = [], [], [], 0

    def close(self):
        self.http.shutdown()
        self.http.server_close()
        self.udp.close()

    def calls(self, action):
        with self.lock:
            return [a for a in self.actions if a["action"] == action]

    def names(self):
        with self.lock:
            return [a["action"] for a in self.actions]

    # ----- SSDP -----

    def _ssdp(self):
        while True:
            try:
                data, src = self.udp.recvfrom(65536)
            except OSError:
                return
            with self.lock:
                self.searches.append((data, src))
            reply = self.ssdp_reply
            if reply == "default":
                reply = (f"HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\n"
                         f"LOCATION: {self.base}/desc.xml\r\nSERVER: Stub/1.0 UPnP/1.0\r\n"
                         f"ST: {_st(data)}\r\nUSN: uuid:stub::{_st(data)}\r\n\r\n")
            if reply is not None:
                self.udp.sendto(reply.encode(), src)

    # ----- HTTP: the description and the SOAP actions -----

    def _soap(self, path, headers, body):
        soapaction = headers.get("SOAPAction", "")
        action = soapaction.strip('"').rpartition("#")[2]
        with self.lock:
            self.actions.append({"path": path, "action": action, "soapaction": soapaction,
                                 "content_type": headers.get("Content-Type", ""), "body": body})
        if action in self.fail:
            return self.fail[action]
        out = ""
        if action == "Stop":
            self.playing = False
            self.state = "STOPPED"
        elif action == "SetAVTransportURI":
            uri = html.unescape(_tag(body, "CurrentURI"))
            if self.fetch:
                threading.Thread(target=self._fetch, args=(uri,), daemon=True).start()
        elif action == "Play":
            self.playing = True
        elif action == "GetTransportInfo":
            with self.lock:
                state = self._state()
            out = f"<CurrentTransportState>{state}</CurrentTransportState>" \
                  "<CurrentTransportStatus>OK</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed>"
        elif action == "GetPositionInfo":
            with self.lock:   # each answer takes one entry: never two at once taking the same
                entry = self._entry()
                if self.script:
                    self.script.pop(0)
            rel, dur = (entry[1], entry[2]) if entry else ("0:00:00", "0:00:00")
            out = f"<Track>1</Track><TrackDuration>{dur}</TrackDuration><RelTime>{rel}</RelTime>"
        elif action == "GetVolume":
            out = f"<CurrentVolume>{self.volume}</CurrentVolume>"
        elif action == "SetVolume":
            self.volume = _tag(body, "DesiredVolume")
        elif action == "SetMute":
            self.mute = _tag(body, "DesiredMute")
        return 200, (f'<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
                     f's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>'
                     f'<u:{action}Response xmlns:u="{AVT if "/avt" in path else RC}">{out}'
                     f'</u:{action}Response></s:Body></s:Envelope>')

    def _entry(self):
        if self.script:
            return self.script[0]
        return None

    def _state(self):
        if not self.playing:
            return self.state
        entry = self._entry()
        if entry:
            return entry[0]
        return "STOPPED" if self.stop_at_end else "PLAYING"

    def _fetch(self, uri):
        try:
            req = urllib.request.Request(uri, headers={"Range": "bytes=0-"})
            direct = urllib.request.build_opener(urllib.request.ProxyHandler({}))  # never through a proxy
            with direct.open(req, timeout=10) as r:
                r.read()
                status = r.status
        except OSError as e:
            status = getattr(e, "code", str(e))
        with self.lock:
            self.fetches.append(status)

    def _handler(self):
        rend = self

        class H(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def _send(self, status, body, ctype="text/xml; charset=\"utf-8\"", extra=None):
                data = body.encode()
                self.send_response(status)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(data)))
                for k, v in (extra or {}).items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self):
                if self.path == "/desc.xml":
                    rend.desc_gets += 1
                    desc = rend.desc if rend.desc is not None else description(
                        [(AVT, "/ctl/avt"), (RC, "/ctl/rc")])
                    return self._send(rend.desc_status, desc, extra=rend.desc_headers)
                with rend.lock:
                    rend.other_gets.append(self.path)
                self._send(404, "not here", "text/plain")

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode()
                status, out, *extra = rend._soap(self.path, self.headers, body)
                self._send(status, out, extra=extra[0] if extra else None)

        return H

    def wait_for(self, cond, timeout=30, what="it"):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if cond():
                return
            time.sleep(0.05)
        raise AssertionError(f"timed out waiting for {what}")


def _ssdp_socket():
    """(address, a UDP socket bound to its port 1900): a random 127.x.y.z on Linux, else 127.0.0.1.

    SO_REUSEADDR means different things for UDP. On Linux it lets two sockets bind the very
    same address and port, each then getting some of the datagrams: two runs on 127.0.0.1
    would take each other's searches. So on Linux the stub has a 127.x.y.z of its own, where
    SO_REUSEADDR only lets it sit beside a media server on this computer listening on
    0.0.0.0:1900 (minidlna, say). On macOS and the BSDs SO_REUSEADDR (not SO_REUSEPORT) lets a
    specific address bind beside a wildcard *:1900 listener (Spotify Connect, say) but still
    refuses a second, identical bind, so a second run fails there instead of sharing."""
    errors = []
    linux = sys.platform.startswith("linux")
    if linux:
        rnd = random.Random()
        for _ in range(20):
            # About 12 million addresses: two runs at once pick the same one about once in 12
            # million, and SO_REUSEADDR would then let both have it; not worth guarding against
            host = f"127.{rnd.randint(64, 250)}.{rnd.randint(0, 255)}.{rnd.randint(1, 254)}"
            udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
            udp.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            try:
                udp.bind((host, 1900))
                return host, udp
            except OSError as e:
                udp.close()
                errors.append(e)
    udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    if not linux:
        udp.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    try:
        udp.bind(("127.0.0.1", 1900))
        return "127.0.0.1", udp
    except OSError as e:
        udp.close()
        raise NoSSDPPort(f"can't bind 127.0.0.1:1900 ({e}){f'; nor a 127.x.y.z ({errors[-1]})' if errors else ''}") \
            from None


def _st(data):
    m = re.search(rb"(?im)^ST:\s*(\S+)", data)
    return m.group(1).decode() if m else ""


def _tag(body, tag):
    m = re.search(f"<{tag}>(.*?)</{tag}>", body, re.S)
    return m.group(1) if m else ""
