#!/usr/bin/env python3
"""A simulated DLNA TV: a MediaRenderer with AVTransport and RenderingControl, standard library
only, for testing casting (`beam cast`, and a broadcast to several TVs).

  dlna_sim.py [--host 127.0.0.1] [--name NAME]

It answers SSDP on <host>:1900 (unicast, as Beam searches), serves its description and SOAP
control on a free HTTP port, and, told to play a video, fetches all of it from its own address,
as a TV does (simcommon.AVTransport). For tests: GET /_sim/state, and POST /_sim/set with
{"power": "off"|"on"} (off: no SSDP answers and 503 to everything), {"refuse": true} (it
refuses every video) or {"clear": true}. Several can run at once, each on its own loopback
address. Used in-process too: Renderer(host).
"""
import argparse
import http.server
import json
import re
import signal
import socket
import sys
import threading
import uuid
from pathlib import Path
from xml.sax.saxutils import escape

sys.path.insert(0, str(Path(__file__).resolve().parent))
from simcommon import AVT, SSDP_PORT, AVTransport, soap_envelope, upnp_fault  # noqa: E402

RC = "urn:schemas-upnp-org:service:RenderingControl:1"
MEDIA_RENDERER = "urn:schemas-upnp-org:device:MediaRenderer:1"


class Renderer:
    def __init__(self, host="127.0.0.1", name="DLNA TV", fetch_limit=None):
        self.host, self.name = host, name
        self.udn = f"uuid:{uuid.uuid5(uuid.NAMESPACE_URL, 'dlna-sim-' + host)}"
        self.avt = AVTransport(host, fetch_limit)
        self.power, self.volume, self.muted = "on", 20, False
        self.udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.udp.bind((host, SSDP_PORT))  # OSError when taken: the caller picks another address
        self.http = http.server.ThreadingHTTPServer((host, 0), self._handler())
        self.http.daemon_threads = True
        self.port = self.http.server_address[1]
        self.base = f"http://{host}:{self.port}"
        threading.Thread(target=self.http.serve_forever, daemon=True).start()
        threading.Thread(target=self._ssdp, daemon=True).start()

    def state(self):
        return {"name": self.name, "power": self.power, "volume": self.volume, "muted": self.muted,
                **self.avt.state()}

    def set(self, changes):
        if changes.get("power") in ("on", "off"):
            self.power = changes["power"]
        if "refuse" in changes:
            self.avt.refuse = bool(changes["refuse"])
        if changes.get("clear"):
            self.avt.clear()

    def close(self):
        self.http.shutdown()
        self.http.server_close()
        self.udp.close()

    def _ssdp(self):
        while True:
            try:
                data, addr = self.udp.recvfrom(4096)
            except OSError:
                return
            text = data.decode(errors="ignore")
            m = re.search(r"(?im)^st:\s*(\S+)", text)
            st = m.group(1) if m else ""
            if self.power != "on" or not text.startswith("M-SEARCH") or \
                    st not in (AVT, RC, MEDIA_RENDERER, "ssdp:all", "upnp:rootdevice"):
                continue
            want = AVT if st in ("ssdp:all", "upnp:rootdevice") else st
            reply = (f"HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\n"
                     f"LOCATION: {self.base}/dmr.xml\r\nSERVER: Linux UPnP/1.0 dlna_sim/1.0\r\n"
                     f"ST: {want}\r\nUSN: {self.udn}::{want}\r\n\r\n")
            try:
                self.udp.sendto(reply.encode(), addr)
            except OSError:
                pass

    def description(self):
        services = "".join(
            f"<service><serviceType>{st}</serviceType><serviceId>urn:upnp-org:serviceId:{n}</serviceId>"
            f"<SCPDURL>/dmr/{n}.xml</SCPDURL><controlURL>/dmr/control/{n}</controlURL>"
            f"<eventSubURL>/dmr/event/{n}</eventSubURL></service>"
            for st, n in ((AVT, "AVTransport"), (RC, "RenderingControl")))
        return ('<?xml version="1.0" encoding="utf-8"?><root xmlns="urn:schemas-upnp-org:device-1-0">'
                f'<device><deviceType>{MEDIA_RENDERER}</deviceType><friendlyName>{escape(self.name)}</friendlyName>'
                f'<UDN>{self.udn}</UDN><serviceList>{services}</serviceList></device></root>')

    def rendering_control(self, action, body):
        def arg(name):
            m = re.search(rf"<{name}>([^<]*)</{name}>", body)
            return m.group(1) if m else ""
        out = ""
        if action == "GetVolume":
            out = f"<CurrentVolume>{self.volume}</CurrentVolume>"
        elif action == "SetVolume" and arg("DesiredVolume").isdigit():
            self.volume = max(0, min(100, int(arg("DesiredVolume"))))
        elif action == "GetMute":
            out = f"<CurrentMute>{int(self.muted)}</CurrentMute>"
        elif action == "SetMute" and arg("DesiredMute") in ("0", "1", "true", "false"):
            self.muted = arg("DesiredMute") in ("1", "true")
        else:
            return 500, upnp_fault(401, "Invalid Action")
        return 200, soap_envelope(f'<u:{action}Response xmlns:u="{RC}">{out}</u:{action}Response>')

    def _handler(self):
        sim = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *a):
                pass

            def reply(self, status, body, ctype="text/xml"):
                data = body.encode()
                self.send_response(status)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self):
                if self.path == "/_sim/state":
                    return self.reply(200, json.dumps(sim.state()), "application/json")
                if sim.power != "on":
                    return self.reply(503, "")
                if self.path == "/dmr.xml":
                    return self.reply(200, sim.description())
                self.reply(404, "")

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode(errors="replace")
                if self.path == "/_sim/set":
                    try:
                        changes = json.loads(body)
                    except ValueError:
                        changes = None
                    if not isinstance(changes, dict):
                        return self.reply(400, json.dumps({"error": "send a JSON object"}), "application/json")
                    sim.set(changes)
                    return self.reply(200, json.dumps(sim.state()), "application/json")
                if sim.power != "on":
                    return self.reply(503, "")
                action = self.headers.get("SOAPAction", "").strip('"').rsplit("#", 1)[-1]
                if self.path == "/dmr/control/AVTransport":
                    return self.reply(*sim.avt.soap(action, body))
                if self.path == "/dmr/control/RenderingControl":
                    return self.reply(*sim.rendering_control(action, body))
                self.reply(404, "")
        return Handler


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--host", default="127.0.0.1", help="the address to serve on (default 127.0.0.1)")
    ap.add_argument("--name", default="DLNA TV")
    args = ap.parse_args()
    sim = Renderer(args.host, args.name)
    print(f"DLNA renderer simulator on {args.host}: HTTP {sim.port}, SSDP {SSDP_PORT}; "
          f"state on :{sim.port}/_sim/state", flush=True)
    stop = threading.Event()
    for sig in (signal.SIGTERM, signal.SIGINT):
        signal.signal(sig, lambda *_: stop.set())
    stop.wait()
    sim.close()


if __name__ == "__main__":
    main()
