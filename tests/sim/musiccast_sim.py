#!/usr/bin/env python3
"""A simulated Yamaha MusicCast speaker or receiver: the Yamaha Extended Control (YXC) API
over HTTP, for testing Beam's side of it (.local/share/beam/speaker.py and the Go
musiccast driver).

  musiccast_sim.py [--host 127.0.0.1] [--port 0]

A real one serves YXC on port 80; this one on --port (0, the default, picks a free one),
and Beam reaches it through the speaker line's port= field. Its first line on stdout says
where:

  MusicCast simulator on 127.0.0.1:40125

YXC (Yamaha, "Yamaha Extended Control API Specification (Basic)" rev. 1.10): GET
/YamahaExtendedControl/v1/system/getFeatures (each zone's volume range, range_step) and,
for each zone (main and zone2 here), <zone>/getStatus, <zone>/setVolume?volume=N and
<zone>/setMute?enable=true|false. Every answer is a JSON object whose response_code is 0
when it went well; a zone it hasn't answers response_code 3, a volume out of the zone's
range 4. The main zone's range is 0-161, as many receivers', zone2's 0-60 in steps of 2.

For tests, on the same port: GET /_sim/state (each zone's range, volume and mute, and
"requests": every YXC request's path and User-Agent) and POST /_sim/set with a JSON object:

  zones     {"<zone>": {"min", "max", "step", "volume", "mute"}} (merged into what's there)
  mode      how it answers: "ok"; "drip" (a reply a byte at a time, slower than a command's
            deadline); "silent" (reads the request, never answers); "redirect" (302 to
            /_sim/redirected, which notes it was reached); "http500"; "not-json"; "huge"
            (a reply past any sane size); "bad-status" (a status line that isn't HTTP, holding
            a terminal's escapes: a client that quotes it must clean it); "hangup" (reads the
            request and hangs up); "short" (a whole answer, then hangs up before the length it
            said); "cut-chunk" (a whole answer in a chunk that's cut short); "bad-header" (a
            header line that isn't one, holding "secret"); "many-headers" (more than the 100 header
            lines Python's http.client takes); "nan" (a NaN in each answer: not
            JSON, though Python's json.loads takes it)
  code      the response_code every YXC answer has (0: as normal)
  no_range  true: getFeatures leaves out range_step (a client falls back to max_volume)
  reset     true: as it started (applied first, so the rest of the object changes that)
  clear     true: forget the requests

Standard library only. It tests a client's side; it isn't Yamaha firmware.
"""
import argparse
import json
import signal
import sys
import threading
import time
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

BASE = "/YamahaExtendedControl/v1/"
MODES = ("ok", "drip", "silent", "redirect", "http500", "not-json", "huge", "bad-status", "hangup", "short",
         "cut-chunk", "bad-header", "many-headers", "nan")
BAD_STATUS = b"\x1b[2J\x1b]0;owned\x07 device nonsense\r\n\r\n"   # not HTTP, and a terminal escape
ANSWERS = ("ok", "drip", "short", "cut-chunk", "bad-header", "many-headers", "nan")   # the modes with the real answer in them
HUGE = 300 * 1024   # past the driver's 256 KiB cap


def default_zones():
    return {"main": {"min": 0, "max": 161, "step": 1, "volume": 80, "mute": False},
            "zone2": {"min": 0, "max": 60, "step": 2, "volume": 30, "mute": False}}


class MusicCast:
    def __init__(self, host):
        self.host = host
        self.lock = threading.Lock()
        self.reset()

    def reset(self):
        self.zones, self.mode, self.code, self.no_range = default_zones(), "ok", 0, False
        self.requests, self.redirected = [], 0

    def state(self):
        with self.lock:
            return {"host": self.host, "zones": json.loads(json.dumps(self.zones)), "mode": self.mode,
                    "code": self.code, "no_range": self.no_range, "requests": list(self.requests),
                    "redirected": self.redirected}

    def set(self, changes):
        with self.lock:
            if changes.get("reset"):   # first: the other changes apply to a speaker as it starts
                self.reset()
            zones = changes.get("zones", {})
            if not (isinstance(zones, dict) and all(isinstance(z, dict) for z in zones.values())):
                raise ValueError('zones: {"<zone>": {"min", "max", "step", "volume", "mute"}}')
            for z in zones.values():
                if any(not isinstance(z.get(k, 0), int) or isinstance(z.get(k, 0), bool)
                       for k in ("min", "max", "step", "volume")) or not isinstance(z.get("mute", False), bool):
                    raise ValueError("zones: min, max, step and volume are whole numbers, mute true or false")
            if changes.get("mode", self.mode) not in MODES:
                raise ValueError(f"mode: one of {', '.join(MODES)}")
            if not isinstance(changes.get("code", 0), int):
                raise ValueError("code: a whole number")
            for name, z in zones.items():
                self.zones[name] = {**self.zones.get(name, default_zones()["main"]), **z}
            self.mode = changes.get("mode", self.mode)
            self.code = changes.get("code", self.code)
            self.no_range = bool(changes.get("no_range", self.no_range))
            if changes.get("clear"):
                self.requests, self.redirected = [], 0

    def answer(self, path):
        """(HTTP status, the JSON object) for one YXC request."""
        u = urllib.parse.urlsplit(path)
        q = dict(urllib.parse.parse_qsl(u.query))
        what = u.path[len(BASE):]

        def ok(obj=None):
            return 200, {"response_code": self.code, **(obj or {})}

        if what == "system/getFeatures":
            zones = []
            for name, z in self.zones.items():
                zone = {"id": name, "func_list": ["power", "volume", "mute"]}
                if not self.no_range:
                    zone["range_step"] = [{"id": "volume", "min": z["min"], "max": z["max"], "step": z["step"]}]
                zones.append(zone)
            return ok({"system": {"func_list": []}, "zone": zones})
        zone, _, call = what.partition("/")
        if zone not in self.zones:
            return 200, {"response_code": 3}
        z = self.zones[zone]
        if self.code:
            return ok()
        if call == "getStatus":
            return ok({"power": "on", "sleep": 0, "volume": z["volume"], "mute": z["mute"], "max_volume": z["max"],
                       "input": "hdmi1"})
        if call == "setVolume":
            try:
                v = int(q["volume"])
            except (KeyError, ValueError):
                return 200, {"response_code": 4}
            if not z["min"] <= v <= z["max"]:
                return 200, {"response_code": 4}
            z["volume"] = v
            return ok()
        if call == "setMute":
            if q.get("enable") not in ("true", "false"):
                return 200, {"response_code": 4}
            z["mute"] = q["enable"] == "true"
            return ok()
        return 200, {"response_code": 3}


class Handler(BaseHTTPRequestHandler):
    mc = None   # set by main
    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def send(self, code, body, ctype="application/json", headers=()):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        for k, v in headers:
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        mc = self.mc
        if self.path == "/_sim/state":
            return self.send(200, json.dumps(mc.state()).encode())
        if self.path == "/_sim/redirected":
            with mc.lock:
                mc.redirected += 1
            return self.send(200, json.dumps({"response_code": 0, "volume": 1, "mute": False}).encode())
        if not self.path.startswith(BASE):
            return self.send(404, b"{}")
        with mc.lock:
            mc.requests.append({"path": self.path, "agent": self.headers.get("User-Agent", "")})
            mode = mc.mode
            code, obj = mc.answer(self.path) if mode in ANSWERS else (200, None)
        if mode == "silent":
            time.sleep(30)   # longer than any client's deadline; the client gives up first
            return
        if mode == "redirect":
            return self.send(302, b"", headers=[("Location", f"http://{mc.host}:{self.server.server_address[1]}"
                                                             "/_sim/redirected")])
        if mode == "bad-status":
            self.close_connection = True
            self.wfile.write(BAD_STATUS)
            return
        if mode == "hangup":
            self.close_connection = True
            return
        if mode == "http500":
            return self.send(500, b"<html>Internal Server Error</html>", "text/html")
        if mode == "not-json":
            return self.send(200, b"<html>\x1b[2Jnot musiccast</html>", "text/html")
        if mode == "huge":
            return self.send(200, b'{"response_code": 0, "x": "' + b"a" * HUGE + b'"}')
        body = json.dumps(obj).encode()
        if mode in ("short", "cut-chunk", "bad-header", "many-headers"):
            self.close_connection = True
            head, length = {"short": (b"", len(body) + 99), "bad-header": (b"secret \x1b[2J\r\n", len(body)),
                            "many-headers": (b"X-More: 1\r\n" * 120, len(body)),
                            "cut-chunk": (b"Transfer-Encoding: chunked\r\n", None)}[mode]
            if length is None:
                body = b"%x\r\n" % (len(body) + 99) + body
            else:
                head = b"Content-Length: %d\r\n" % length + head
            self.wfile.write(b"HTTP/1.1 200 OK\r\n" + head + b"\r\n" + body)
            return
        if mode == "nan":
            return self.send(code, body.replace(b"{", b'{"x": NaN, ', 1))
        if mode == "drip":   # a byte at a time: each in time, the whole reply not
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            try:
                for i in range(len(body)):
                    self.wfile.write(body[i:i + 1])
                    self.wfile.flush()
                    time.sleep(0.2)
            except OSError:
                pass
            return
        self.send(code, body)

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        data = self.rfile.read(n) if n else b""
        if self.path != "/_sim/set":
            return self.send(404, b"{}")
        try:
            changes = json.loads(data or b"null")
            if not isinstance(changes, dict):
                raise ValueError("send a JSON object")
            self.mc.set(changes)
        except ValueError as e:
            return self.send(400, json.dumps({"error": str(e)}).encode())
        self.send(200, json.dumps(self.mc.state()).encode())


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--host", default="127.0.0.1", help="the address to serve on (default 127.0.0.1)")
    ap.add_argument("--port", type=int, default=0, help="the port (a real one's is 80; 0 picks one)")
    args = ap.parse_args()
    httpd = ThreadingHTTPServer((args.host, args.port), Handler)
    httpd.daemon_threads = True
    Handler.mc = MusicCast(args.host)
    signal.signal(signal.SIGTERM, lambda *a: threading.Thread(target=httpd.shutdown, daemon=True).start())
    print(f"MusicCast simulator on {args.host}:{httpd.server_address[1]}", flush=True)
    try:
        httpd.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        httpd.server_close()


if __name__ == "__main__":
    sys.exit(main())
