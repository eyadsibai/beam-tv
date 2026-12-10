#!/usr/bin/env python3
"""A simulated Roku: the server side of Roku's External Control Protocol (ECP), for
testing the coming rokutv (issue #13) and beam's Roku support.

  roku_sim.py [--host 127.0.0.1] [--port 8060] [--ssdp-port 1900] [--join ADDR]
              [--kind tv|stick] [--control enabled|limited|disabled]

ECP is plain HTTP on port 8060 with no pairing, so this needs only Python's standard
library (unlike the LG and Samsung simulators, it isn't a uv script): the unit tests run
it on 127.0.0.1 anywhere, and scripts/tv-emulator runs it at 192.0.2.40. It serves:
- SSDP: an M-SEARCH for roku:ecp (or ssdp:all) gets LOCATION http://<host>:<port>/ and
  USN uuid:roku:ecp:<serial>, as a Roku answers;
- GET / (the UPnP device description), /query/device-info, /query/apps,
  /query/active-app, /query/icon/<id> (a PNG), /query/media-player;
- POST /keypress/<key>, /keydown/<key>, /keyup/<key>: Home, Back, Select, the arrows,
  Play, Rev, Fwd, InstantReplay, Info, Backspace, Search, Enter, VolumeUp/Down/Mute,
  PowerOff/PowerOn/Power, ChannelUp/Down, InputTuner, InputHDMI1-4, InputAV1, and
  Lit_<char> (URL-encoded, so Lit_%C3%A9 types é) for typing;
- POST /launch/<id>?contentId=...&mediaType=... (YouTube is 837: contentId is the video
  id), and POST /input?k=v (input passed to the app on screen).

Its state: the kind ("tv": a Roku TV, with power and inputs; "stick": a streaming
player, always on, with neither), power (PowerOn, or DisplayOff: a Roku TV with Fast TV
start is in standby but still answers ECP), the app on screen ("" is the home screen;
tvinput.hdmi1 and so on are a TV's inputs), the volume (Roku has no absolute volume or
volume query: only VolumeUp/Down/Mute, so the level is kept here for tests and never
shown over ECP), the text typed, and every request.

"Control by mobile apps" (Settings > System > Advanced system settings) is the `control`
knob. "limited" answers 403 with "ECP command not allowed in limited mode." to every
command and query except the device description and device-info (the `limited_allow`
knob changes which paths pass); "disabled" answers 403 to everything on 8060, though SSDP
still answers. Roku doesn't publish exactly what each setting allows, and it has changed
between Roku OS versions: these are a plausible model, to be checked on a real Roku.

For tests, on the same port: GET /_sim/state (the state as JSON) and POST /_sim/set with
a JSON object: kind, power, control, limited_allow, app, screensaver, volume, muted,
text, name, ssdp (False: don't answer discovery), apps (a list of {"id", "name"}, or
null for the default list), and clear (forget the logs).

This tests a client's side of ECP, as Roku documents it and as client libraries see it
(python-rokuecp's captured responses); it isn't Roku's firmware.
"""
import argparse
import asyncio
import json
import re
import socketserver
import struct
import sys
import threading
import urllib.parse
import zlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from xml.sax.saxutils import escape, quoteattr

sys.path.insert(0, str(Path(__file__).resolve().parent))
from simcommon import start_ssdp, until_stopped  # noqa: E402

ROKU_OS = "14.1.4"
SERVER = f"Roku/{ROKU_OS} UPnP/1.0 Roku/{ROKU_OS}"
SERIAL = "X00000SIM001"  # fake: Roku serials are 12 characters
UDN = "29600000-0000-1000-8000-020000000040"
YOUTUBE = "837"
DEFAULT_APPS = [  # id, name, version: Roku's channel ids for well-known apps
    ("12", "Netflix", "5.2.0"), ("13", "Prime Video", "14.4.1"), (YOUTUBE, "YouTube", "2.24.4"),
    ("2285", "Hulu", "9.4.2"), ("291097", "Disney Plus", "1.48.0"), ("151908", "The Roku Channel", "3.4.10"),
    ("13535", "Plex - Free Movies & TV", "8.4.2"), ("22297", "Spotify Music", "2024.12.1"),
]
TV_INPUTS = [("tvinput.dtv", "Live TV"), ("tvinput.hdmi1", "HDMI 1"), ("tvinput.hdmi2", "HDMI 2"),
             ("tvinput.hdmi3", "HDMI 3"), ("tvinput.hdmi4", "HDMI 4"), ("tvinput.cvbs", "AV")]
INPUT_KEYS = {"InputTuner": "tvinput.dtv", "InputAV1": "tvinput.cvbs",
              **{f"InputHDMI{n}": f"tvinput.hdmi{n}" for n in range(1, 5)}}
KEYS = {"Home", "Rev", "Fwd", "Play", "Select", "Left", "Right", "Down", "Up", "Back", "InstantReplay",
        "Info", "Backspace", "Search", "Enter", "FindRemote", "VolumeDown", "VolumeMute", "VolumeUp",
        "PowerOff", "PowerOn", "Power", "ChannelUp", "ChannelDown", *INPUT_KEYS}
MEDIA_TYPES = {"season", "episode", "movie", "shortFormVideo", "tvSpecial", "special", "live", "series"}
MODELS = {  # kind: what device-info and the description say
    "tv": {"vendor": "Roku", "model_name": "Roku TV", "model_number": "7000X", "friendly": "Roku TV",
           "name": "Living Room Roku TV", "is_tv": True, "is_stick": False,
           "description": "Roku Streaming Player Network Media"},
    "stick": {"vendor": "Roku", "model_name": "Roku Streaming Stick 4K", "model_number": "3820X",
              "friendly": "Roku Streaming Stick 4K", "name": "Bedroom Roku", "is_tv": False, "is_stick": True,
              "description": "Roku Streaming Player Network Media"},
}
LIMITED = "ECP command not allowed in limited mode."


def png(rgb=(0x66, 0x2d, 0x91)):
    """A 1x1 PNG in one colour, for /query/icon (Roku purple by default)."""
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(b"\x00" + bytes(rgb))) + chunk(b"IEND", b""))


class Roku:
    def __init__(self, args):
        self.host, self.port = args.host, args.port
        self.lock = threading.Lock()
        self.kind, self.control = args.kind, args.control
        self.limited_allow = ["/", "/query/device-info"]
        self.name = None                 # the user's name for it; None: the model's
        self.power = "PowerOn"           # PowerOn | DisplayOff (a TV in standby)
        self.app = ""                    # the app on screen; "" is the home screen
        self.screensaver = False
        self.volume, self.muted = 20, False
        self.text = ""
        self.custom_apps = None
        self.playing = None              # {"app", "contentId", "mediaType", "state"} after a deep link
        self.ssdp = None
        self.clear()

    def clear(self):
        self.keys, self.launches, self.inputs, self.requests = [], [], [], []
        self.forbidden = 0

    # ----- the model -----

    @property
    def model(self):
        return MODELS[self.kind]

    def apps(self):
        """[(id, name, type, version)]: the installed apps, and a TV's inputs first."""
        apps = [(a, n, "appl", v) for a, n, v in DEFAULT_APPS] if self.custom_apps is None else \
            [(str(a["id"]), a["name"], "appl", a.get("version", "1.0.0")) for a in self.custom_apps]
        if self.kind == "tv":
            apps = [(a, n, "tvin", "1.0.0") for a, n in TV_INPUTS] + apps
        return apps

    def state(self):
        return {"kind": self.kind, "power": self.power, "control": self.control,
                "limited_allow": self.limited_allow, "app": self.app,
                "input": self.app.removeprefix("tvinput.") if self.app.startswith("tvinput.") else "",
                "screensaver": self.screensaver, "volume": self.volume, "muted": self.muted, "text": self.text,
                "name": self.name or self.model["name"], "ssdp": self.ssdp.enabled if self.ssdp else None,
                "apps": [{"id": a, "name": n} for a, n, _, _ in self.apps()], "playing": self.playing,
                "keys": self.keys, "launches": self.launches, "inputs": self.inputs,
                "requests": self.requests, "forbidden": self.forbidden}

    def set(self, changes):
        if not isinstance(changes, dict):
            raise ValueError("send a JSON object")
        # Checked before anything changes, so a bad knob leaves the state as it was
        choices = {"kind": tuple(MODELS), "control": ("enabled", "limited", "disabled"),
                   "power": ("PowerOn", "DisplayOff")}
        for k, allowed in choices.items():
            if k in changes and changes[k] not in allowed:
                raise ValueError(f"{k} is one of {', '.join(allowed)}")
        for k in ("app", "text"):
            if k in changes and not isinstance(changes[k], str):
                raise ValueError(f"{k} is a string")
        if changes.get("name") is not None and not isinstance(changes["name"], str):
            raise ValueError("name is a string, or null for the model's")
        if "volume" in changes and (type(changes["volume"]) is not int or not 0 <= changes["volume"] <= 100):
            raise ValueError("volume is a whole number from 0 to 100")
        for k in ("screensaver", "muted"):
            if k in changes and not isinstance(changes[k], bool):
                raise ValueError(f"{k} is true or false")
        if "limited_allow" in changes and not (isinstance(changes["limited_allow"], list)
                                               and all(isinstance(x, str) for x in changes["limited_allow"])):
            raise ValueError("limited_allow is a list of paths")
        apps = changes.get("apps")
        if apps is not None and not (isinstance(apps, list) and all(
                isinstance(a, dict) and isinstance(a.get("id"), (str, int)) and isinstance(a.get("name"), str)
                for a in apps)):
            raise ValueError('apps is a list of {"id", "name"}, or null for the default list')
        for k in ("kind", "control", "limited_allow", "app", "screensaver", "volume", "muted", "text", "name",
                  "power"):
            if k in changes:
                setattr(self, k, changes[k])
        if "apps" in changes:
            self.custom_apps = changes["apps"]
        if self.kind == "stick":
            self.power = "PowerOn"   # a player has no power of its own to turn off
            if self.app.startswith("tvinput."):
                self.app = ""        # nor inputs
        if "ssdp" in changes and self.ssdp:
            self.ssdp.enabled = bool(changes["ssdp"])
        if "app" in changes:
            self.playing = None
        if changes.get("clear"):
            self.clear()

    def allowed(self, path):
        if path.startswith("/_sim/") or self.control == "enabled":
            return True
        return self.control == "limited" and path in self.limited_allow

    # ----- queries -----

    def device_info(self):
        m, tv = self.model, self.kind == "tv"
        name = self.name or m["name"]
        fields = [
            ("udn", UDN), ("serial-number", SERIAL),
            ("device-id", "S00000SIM001"), ("vendor-name", m["vendor"]), ("model-name", m["model_name"]),
            ("model-number", m["model_number"]), ("model-region", "US"), ("is-tv", tv), ("is-stick", m["is_stick"]),
            *([("screen-size", 55), ("panel-id", 1), ("tuner-type", "ATSC")] if tv else []),
            ("supports-ethernet", tv), ("wifi-mac", "02:00:00:00:00:40"),
            *([("ethernet-mac", "02:00:00:00:00:41")] if tv else []),
            ("network-type", "wifi"), ("network-name", "TestNet"),
            ("friendly-device-name", name), ("friendly-model-name", m["friendly"]),
            ("default-device-name", f"{m['friendly']} - {SERIAL}"), ("user-device-name", name),
            ("user-device-location", "Living room" if tv else "Bedroom"),
            ("build-number", "EHB.10E04232A"), ("software-version", ROKU_OS), ("software-build", "4232"),
            ("secure-device", True), ("language", "en"), ("country", "US"), ("locale", "en_US"),
            ("time-zone-auto", True), ("time-zone", "US/Eastern"), ("time-zone-name", "United States/Eastern"),
            ("time-zone-tz", "America/New_York"), ("time-zone-offset", -300), ("clock-format", "12-hour"),
            ("uptime", 86400), ("power-mode", self.power), ("supports-suspend", tv),
            ("supports-find-remote", True), ("find-remote-is-possible", False), ("supports-audio-guide", True),
            ("supports-rva", True), ("developer-enabled", False), ("keyed-developer-id", ""),
            ("search-enabled", True), ("search-channels-enabled", True), ("voice-search-enabled", True),
            ("notifications-enabled", True), ("notifications-first-use", False),
            ("supports-private-listening", True), ("headphones-connected", False),
            *([("supports-warm-standby", True)] if tv else []),
            ("supports-ecs-textedit", True), ("supports-ecs-microphone", True), ("supports-wake-on-wlan", tv),
            ("supports-airplay", True), ("has-play-on-roku", True), ("has-mobile-screensaver", True),
            ("support-url", "roku.com/support"), ("grandcentral-version", "11.3.25"),
            ("trc-version", "3.0"), ("trc-channel-version", "9.3.10"), ("davinci-version", "2.8.20"),
            ("av-sync-calibration-enabled", "3.0"),
        ]
        lines = []
        for k, v in fields:
            v = str(v).lower() if isinstance(v, bool) else str(v)
            lines.append(f"\t<{k}>{escape(v)}</{k}>" if v != "" else f"\t<{k}/>")
        return xml("device-info", "\n".join(lines))

    def description(self):
        m = self.model
        return f"""<?xml version="1.0" encoding="UTF-8" ?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
<specVersion><major>1</major><minor>0</minor></specVersion>
<device>
<deviceType>urn:roku-com:device:player:1-0</deviceType>
<friendlyName>{escape(self.name or m["name"])}</friendlyName>
<manufacturer>Roku</manufacturer>
<manufacturerURL>http://www.roku.com/</manufacturerURL>
<modelDescription>{escape(m["description"])}</modelDescription>
<modelName>{escape(m["model_name"])}</modelName>
<modelNumber>{m["model_number"]}</modelNumber>
<modelURL>http://www.roku.com/</modelURL>
<serialNumber>{SERIAL}</serialNumber>
<UDN>uuid:{UDN}</UDN>
<serviceList>
<service>
<serviceType>urn:roku-com:service:ecp:1</serviceType>
<serviceId>urn:roku-com:serviceId:ecp1-0</serviceId>
<controlURL/>
<eventSubURL/>
<SCPDURL>ecp_SCPD.xml</SCPDURL>
</service>
</serviceList>
</device>
</root>
"""

    def app_xml(self, tag, app_id):
        app = next((a for a in self.apps() if a[0] == app_id), None)
        if not app:
            return f"\t<{tag}>Roku</{tag}>"
        return f"\t<{tag} id={quoteattr(app[0])} type={quoteattr(app[2])} version={quoteattr(app[3])}>" \
               f"{escape(app[1])}</{tag}>"

    def active_app(self):
        lines = [self.app_xml("app", self.app)]
        if self.screensaver:
            lines.append('\t<screensaver id="55545" type="ssvr" version="2.0.1">Default screensaver</screensaver>')
        return xml("active-app", "\n".join(lines))

    def media_player(self):
        p = self.playing
        if not p or p["app"] != self.app:
            return '<?xml version="1.0" encoding="UTF-8" ?>\n<player error="false" state="close"/>\n'
        name = next((a[1] for a in self.apps() if a[0] == p["app"]), "")
        return (f'<?xml version="1.0" encoding="UTF-8" ?>\n<player error="false" state="{p["state"]}">\n'
                f'\t<plugin bandwidth="20000000 bps" id={quoteattr(p["app"])} name={quoteattr(name)}/>\n'
                '\t<format audio="aac_adts" captions="none" container="hls" drm="none" video="mpeg4_10b"/>\n'
                '\t<position>12000 ms</position>\n\t<duration>212000 ms</duration>\n'
                f'\t<is_live>{"true" if p["mediaType"] == "live" else "false"}</is_live>\n</player>\n')

    # ----- commands -----

    def key(self, action, raw):
        """A keypress, keydown or keyup. Returns the HTTP status."""
        key = urllib.parse.unquote(raw)
        if key.startswith("Lit_") and len(key) > 4:
            char = key[4:]
        elif key in KEYS:
            char = None
        else:
            return 400
        self.keys.append(key if action == "keypress" else f"{action.removeprefix('key')}:{key}")
        if action == "keyup":
            return 200
        tv = self.kind == "tv"
        if key in ("PowerOff", "Power", "PowerOn"):
            if tv:
                if key == "PowerOn" or (key == "Power" and self.power != "PowerOn"):
                    self.power = "PowerOn"
                else:
                    self.power = "DisplayOff"
            return 200
        if self.power != "PowerOn":
            return 200  # a TV in standby: the screen is off, so nothing else happens
        if char is not None:
            self.text += char
        elif key == "Backspace":
            self.text = self.text[:-1]
        elif key == "Home":
            self.app, self.playing, self.screensaver = "", None, False
        elif key == "VolumeUp":
            self.volume = min(100, self.volume + 1)
            self.muted = False
        elif key == "VolumeDown":
            self.volume = max(0, self.volume - 1)
            self.muted = False
        elif key == "VolumeMute":
            self.muted = not self.muted
        elif key in INPUT_KEYS and tv:
            self.app, self.playing = INPUT_KEYS[key], None
        elif key == "Play" and self.playing:
            self.playing["state"] = "pause" if self.playing["state"] == "play" else "play"
        return 200

    def launch(self, app_id, params):
        if not any(a[0] == app_id for a in self.apps()):
            return 404
        self.launches.append({"id": app_id, "params": params})
        self.power, self.screensaver = "PowerOn", False  # launching wakes a Roku TV
        self.app = app_id
        if params.get("contentId"):
            self.playing = {"app": app_id, "contentId": params["contentId"],
                            "mediaType": params.get("mediaType", ""), "state": "play"}
        else:
            self.playing = None
        return 200


def xml(root, body):
    return f'<?xml version="1.0" encoding="UTF-8" ?>\n<{root}>\n{body}\n</{root}>\n'


class Handler(BaseHTTPRequestHandler):
    server_version = SERVER
    sys_version = ""
    protocol_version = "HTTP/1.1"
    roku: Roku = None

    def log_message(self, fmt, *args):  # quiet: the requests are in /_sim/state
        pass

    def send(self, status, body=b"", ctype="text/xml; charset=utf-8"):
        if isinstance(body, str):
            body = body.encode()
        self.send_response(status)
        if body:
            self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(n) if n > 0 else b""

    def handle_any(self):
        url = urllib.parse.urlsplit(self.path)
        path, method = url.path, self.command
        data = self.body()
        roku = self.roku
        with roku.lock:
            if path == "/_sim/state" and method == "GET":
                return self.send(200, json.dumps(roku.state()), "application/json")
            if path == "/_sim/set" and method == "POST":
                try:
                    roku.set(json.loads(data or b"null"))
                except (ValueError, TypeError, OverflowError) as e:  # a value the simulator can't take
                    return self.send(400, json.dumps({"error": str(e)}), "application/json")
                return self.send(200, json.dumps(roku.state()), "application/json")
            roku.requests.append(f"{method} {self.path}")
            if not roku.allowed(path):
                roku.forbidden += 1
                return self.send(403, LIMITED if roku.control == "limited" else b"", "text/plain; charset=utf-8")
            status, out, ctype = self.route(roku, method, path, urllib.parse.parse_qs(url.query))
            return self.send(status, out, ctype or "text/xml; charset=utf-8")

    def route(self, roku, method, path, query):
        """(status, body, content type) for an ECP request."""
        get = method in ("GET", "HEAD")
        if path == "/" and get:
            return 200, roku.description(), None
        if path == "/query/device-info" and get:
            return 200, roku.device_info(), None
        if path == "/query/apps" and get:
            rows = "\n".join(f"\t<app id={quoteattr(a)} type={quoteattr(t)} version={quoteattr(v)}>{escape(n)}</app>"
                             for a, n, t, v in roku.apps())
            return 200, xml("apps", rows), None
        if path == "/query/active-app" and get:
            return 200, roku.active_app(), None
        if path == "/query/media-player" and get:
            return 200, roku.media_player(), None
        if m := re.fullmatch(r"/query/icon/([^/]+)", path):
            if not get:
                return 405, b"", None
            app_id = urllib.parse.unquote(m.group(1))
            if not any(a[0] == app_id for a in roku.apps()):
                return 404, b"", None
            return 200, png(), "image/png"
        if m := re.fullmatch(r"/(keypress|keydown|keyup)/(.+)", path):
            if method != "POST":
                return 405, b"", None
            return roku.key(m.group(1), m.group(2)), b"", None
        if m := re.fullmatch(r"/launch/([^/]+)", path):
            if method != "POST":
                return 405, b"", None
            params = {k: v[-1] for k, v in query.items()}
            return roku.launch(urllib.parse.unquote(m.group(1)), params), b"", None
        if path == "/input":
            if method != "POST":
                return 405, b"", None
            roku.inputs.append({k: v[-1] for k, v in query.items()})
            return 200, b"", None
        return 404, b"", None

    do_GET = do_POST = do_HEAD = do_PUT = do_DELETE = handle_any


class Server(ThreadingHTTPServer):
    daemon_threads = True

    def server_bind(self):
        # HTTPServer's own looks the address up with socket.getfqdn, which can stall for
        # many seconds where DNS is slow (macOS CI runners): nothing here needs the name
        socketserver.TCPServer.server_bind(self)
        self.server_name, self.server_port = self.server_address[:2]


async def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--host", default="127.0.0.1", help="the address to serve on (default 127.0.0.1)")
    ap.add_argument("--port", type=int, default=8060, help="the ECP port (default 8060; 0 picks a free one)")
    ap.add_argument("--ssdp-port", type=int, default=1900, help="the SSDP port (default 1900; 0 picks a free one)")
    ap.add_argument("--join", help="the interface address to hear SSDP multicast on")
    ap.add_argument("--kind", choices=sorted(MODELS), default="tv", help="a Roku TV (default) or a streaming stick")
    ap.add_argument("--control", choices=("enabled", "limited", "disabled"), default="enabled",
                    help='the "Control by mobile apps" setting')
    args = ap.parse_args()
    roku = Roku(args)
    handler = type("RokuHandler", (Handler,), {"roku": roku})
    httpd = Server((args.host, args.port), handler)
    roku.port = httpd.server_address[1]
    location = f"http://{args.host}:{roku.port}/"
    roku.ssdp = await start_ssdp(args.host, args.join, [("roku:ecp", location, f"uuid:roku:ecp:{SERIAL}")],
                                 SERVER, port=args.ssdp_port, usn_suffix=False)
    threading.Thread(target=httpd.serve_forever, daemon=True).start()
    print(f"Roku simulator ({args.kind}) on {args.host}: ECP {roku.port}, SSDP {roku.ssdp.port}; "
          f"state on :{roku.port}/_sim/state", flush=True)
    try:
        await until_stopped()
    finally:
        httpd.shutdown()


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        pass
