#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["aiohttp>=3.9"]
# ///
"""A simulated LG webOS TV: the server side of the SSAP second-screen API, for testing lgtv.

  lgtv_sim.py [--host 127.0.0.1] [--join ADDR] [--mac MAC] [--pairing accept|deny]

It serves what LG's phone apps and lgtv talk to:
- SSAP over WebSocket on 3000 (ws) and 3001 (wss, self-signed): the register handshake
  with a pairing PROMPT that issues a client-key, then requests and subscriptions to
  ssap:// URIs (volume, power, apps, inputs, toasts, the keyboard, media keys), and the
  read-only ones a real TV answers (audio/getStatus, getSoundOutput, system/getSystemInfo,
  api/getServiceList; getCurrentSWInformation is refused with a 401, as current firmware does);
- the pointer input socket getPointerInputSocket hands out (button, move, click, scroll);
- SSDP answers for urn:lge-com:service:webos-second-screen:1 and a device description;
- screenshots: ssap://tv/executeOneShot answers an imageUri on port 3000, a 960x540 JPEG;
- Wake-on-LAN: off (ssap://system/turnOff) closes 3000/3001 until a magic packet for --mac.
- the YouTube app's search link: launched again while it's started, with
  contentTarget https://www.youtube.com/tv?launch=search&q=<search>, it shows that
  search's results (state: youtube_search), as the real app does; the launch that
  starts it only starts it.
- DIAL on port 36866, the way a phone's cast button (and lgtv youtube) starts the YouTube app:
  GET /apps/YouTube says its state and, once DIAL has launched it, its lounge screenId;
  POST /apps/YouTube launches it (201); DELETE /apps/YouTube/run stops it. As on a real TV
  (#147, #148): a YouTube started over SSAP (the launcher, lgtv app) reports "running" with
  an empty <additionalData> until a DIAL POST, which re-attaches it and names its screen; and
  once DIAL has launched it, SSAP's system.launcher/close is refused with "403 access denied",
  while DIAL's DELETE stops it. The state's "dial" shows whether DIAL started it, its
  screen id and the DIAL requests that change things (POST, DELETE).
And for tests, on port 1817: GET /_sim/state and POST /_sim/set (see simcommon.py). Besides
the state it shows, /_sim/set takes:
  {"screenshot": [r, g, b]}       the screen, a 960x540 JPEG of that colour
  {"screenshot": "<base64>"}      the screen, an image file of your own (JPEG or PNG)
  {"stall_handshakes": N}         the next N WebSocket handshakes (SSAP or the pointer
                                  socket) are accepted but never answered, as a real TV
                                  now and then drops one
  {"sound_output": "external_arc"}  where the sound goes (getSoundOutput, volumeStatus)
  {"quick_start": true}           Quick Start+: off (ssap://system/turnOff) leaves it answering, in
                                  "Active Standby", and Wake-on-LAN brings it back to "Active"
  {"devmode_token": "<token>"}    the Developer Mode session token LG's server accepts (below)
  {"devmode_echo": true}          a refusal says the token back, as sent and as the link spelled it
  {"power": "Active Standby"}     a state the TV reports while it still answers (with Quick
                                  Start+, an "off" TV answers as "Active Standby"); "Active"
                                  and "Screen Off" too. "off" and "on" turn it off and wake it
  {"errors": {"<uri>": "<text>"}} requests to that URI answer an error with that text, as
                                  current firmware refuses some with "401 insufficient
                                  permissions"; {} clears them
  {"unanswered": ["<uri>"]}       requests to those URIs get no answer at all, as from a TV
                                  too busy to reply; [] clears them
  {"dial_reattach": false}        a DIAL POST to a YouTube started over SSAP doesn't give it a
                                  screen id (only a fresh start does); true by default
  {"dial_errors": N}              the next N DIAL requests answer 503, a DIAL server that
                                  stumbles while SSAP answers; 0 clears it
  {"dial_garbled": N}             the next N DIAL requests get a reply that isn't HTTP
  {"dial_screens": false}         the YouTube app never names a screen over DIAL (an app stuck
                                  starting); true by default
  {"standby_dial": false}         in Quick Start+ standby DIAL doesn't answer at all (the
                                  connection is dropped) while SSAP does; true by default
  {"dial_stop_refused": true}     DIAL's DELETE answers 403: the TV won't stop the app over DIAL
  {"launch_delay": secs}          an app that isn't running comes on screen that long after
                                  its launch is answered, as a slow-starting app does
  {"mute_delay": S}               setMute answers at once but takes effect S seconds later,
  {"mute_delay": {"on": S, "off": S}}  as a busy TV may: a mute held longer than the unmute
                                  sent after it lands last, out of order (#132); 0 clears it.
                                  Setting "muted" drops the changes still on their way
With --dlna it is also the DLNA MediaRenderer every webOS TV has, which `beam cast` sends
videos to: SSDP answers for AVTransport and RenderingControl, a description and SOAP control
on port 1817. Play fetches the video's first bytes, as a TV does; the state's "dlna" shows
the transport state, the URI, the actions sent and each fetch's HTTP status.
Port 1817 also stands in for developer.lge.com's Developer Mode session calls
(/secure/CheckDevModeSession.dev and ResetDevModeSession.dev, for lgtv with
LGTV_DEVMODE_URL=http://<host>:1817); the state's "devmode" counts the checks and resets.

The message shapes follow the client libraries that implement this protocol against real
TVs, and their captured responses: aiowebostv (github.com/home-assistant-libs/aiowebostv),
pywebostv (github.com/supersaiyanmode/PyWebOSTV) and LGWebOSRemote
(github.com/klattimer/LGWebOSRemote), and were checked against a real webOS TV's replies
(#91; the values here are generic). This tests Beam's side of the protocol; it isn't
LG's firmware.
"""
import argparse
import asyncio
import html
import base64
import binascii
import json
import re
import secrets
import time
import ssl
import struct
import sys
import urllib.parse
import uuid
from pathlib import Path
from xml.sax.saxutils import escape

from aiohttp import ClientError, ClientSession, ClientTimeout, WSMsgType, web

sys.path.insert(0, str(Path(__file__).resolve().parent))
from simcommon import add_sim_routes, make_cert, start_ssdp, start_wol, until_stopped  # noqa: E402

ST = "urn:lge-com:service:webos-second-screen:1"
AVT = "urn:schemas-upnp-org:service:AVTransport:1"
RC = "urn:schemas-upnp-org:service:RenderingControl:1"
DESCRIPTION_PORT = 1817
DIAL_PORT = 36866

LAUNCH_POINTS = [  # id, title (a few real webOS app ids): what the user sees in the launcher
    ("youtube.leanback.v4", "YouTube"), ("netflix", "Netflix"), ("amazon", "Prime Video"),
    ("cdp-30", "Plex"), ("com.webos.app.browser", "Web Browser"),
]
# Apps a real TV launches and lists in listApps but leaves out of its launch points: Home,
# Live TV, the inputs and the built-in media player
SYSTEM_APPS = [
    ("com.webos.app.home", "Home"), ("com.webos.app.livetv", "Live TV"),
    *[(f"com.webos.app.hdmi{n}", f"HDMI {n}") for n in range(1, 5)],
    ("com.webos.app.mediadiscovery", "Media Player"),
]
HOME = "com.webos.app.home"
YOUTUBE = "youtube.leanback.v4"
SCREEN = (24, 32, 48)  # the default screenshot's colour: a dark launcher, not black (black is protected video)
# What ssap://api/getServiceList names on a real TV, each at version 1
SERVICES = ["api", "audio", "config", "externalpq", "media.controls", "media.viewer", "pairing", "settings",
            "system", "system.launcher", "system.notifications", "timer", "tv", "user", "webapp"]
# id, label, connected, hdmiPlugIn, CEC devices on it. As on real firmware, `connected`
# isn't "a cable is in": HDMI_1 has a device plugged in and its label renamed, yet reports
# connected: false (it follows the signal, not the cable)
INPUTS = [
    ("HDMI_1", "Game Console", False, True, 1), ("HDMI_2", "PC", True, True, 0),
    ("HDMI_3", "HDMI 3", False, False, 0), ("HDMI_4", "HDMI 4", False, False, 0),
]


def solid_jpeg(rgb, width=960, height=540):
    """A baseline JPEG of one colour, made without an image library: every 8x8 block of each
    YCbCr component is flat, so it's a DC value and an end-of-block, and after the first
    block each DC difference is 0."""
    r, g, b = (max(0, min(255, int(c))) for c in rgb)
    ycc = (0.299 * r + 0.587 * g + 0.114 * b,
           -0.168736 * r - 0.331264 * g + 0.5 * b + 128,
           0.5 * r - 0.418688 * g - 0.081312 * b + 128)
    dcs = [round(8 * (v - 128)) for v in ycc]   # a flat block's DC coefficient, quantised by 1
    # Huffman tables: DC categories 0-11 (the standard luminance table), AC only end-of-block
    dc_bits = [0, 1, 5, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0]
    dc_vals = list(range(12))
    codes, code, k = {}, 0, 0
    for length, n in enumerate(dc_bits, 1):
        for _ in range(n):
            codes[dc_vals[k]] = (code, length)
            code, k = code + 1, k + 1
        code <<= 1
    out, acc, nbits = bytearray(), 0, 0

    def put(value, length):
        nonlocal acc, nbits
        acc, nbits = (acc << length) | (value & ((1 << length) - 1)), nbits + length
        while nbits >= 8:
            nbits -= 8
            byte = (acc >> nbits) & 0xFF
            out.append(byte)
            if byte == 0xFF:
                out.append(0)   # byte stuffing
        acc &= (1 << nbits) - 1

    prev = [0, 0, 0]
    for _ in range(((width + 7) // 8) * ((height + 7) // 8)):
        for c in range(3):
            diff, prev[c] = dcs[c] - prev[c], dcs[c]
            cat = abs(diff).bit_length()
            put(*codes[cat])
            if cat:
                put(diff if diff > 0 else diff + (1 << cat) - 1, cat)
            put(0, 1)   # end of block: the AC table's only code, "0"
    if nbits:
        put(0x7F, 8 - nbits)   # pad with 1s

    def seg(marker, body):
        return struct.pack(">BBH", 0xFF, marker, len(body) + 2) + body

    comps = b"".join(bytes((i, 0x11, 0)) for i in (1, 2, 3))
    return (b"\xff\xd8"
            + seg(0xE0, b"JFIF\0\x01\x01\0\0\x01\0\x01\0\0")
            + seg(0xDB, b"\0" + b"\x01" * 64)
            + seg(0xC0, struct.pack(">BHHB", 8, height, width, 3) + comps)
            + seg(0xC4, b"\x00" + bytes(dc_bits) + bytes(dc_vals))
            + seg(0xC4, b"\x10" + bytes([1] + [0] * 15) + b"\x00")
            + seg(0xDA, b"\x03" + b"".join(bytes((i, 0x00)) for i in (1, 2, 3)) + b"\x00\x3f\x00")
            + bytes(out) + b"\xff\xd9")


def image_type(data):
    """The content type of a JPEG or PNG, or None."""
    if data.startswith(b"\xff\xd8\xff"):
        return "image/jpeg"
    if data.startswith(b"\x89PNG\r\n\x1a\n"):
        return "image/png"
    return None


def response(mid, payload):
    return {"type": "response", "id": mid, "payload": {"returnValue": True, **payload}}


def error(mid, text):
    return {"type": "error", "id": mid, "error": text, "payload": {}}


class LGTV:
    def __init__(self, args):
        self.host, self.mac, self.pairing = args.host, args.mac, args.pairing
        self.name, self.model = args.name, args.model
        self.power = "Active"           # Active | Screen Off | off (ports closed)
        self.volume, self.muted = 12, False
        self.sound_output = "tv_speaker"  # or external_arc, external_optical, bt_soundbar, ...
        self.app = "com.webos.app.livetv"
        self.running = {self.app}       # apps started (closing one stops it)
        self.youtube_search = None      # the search the YouTube app shows its results for
        self.launch_delay = 0.0         # seconds a launched app takes to come on screen
        self.dial_started = False       # YouTube was launched over DIAL (SSAP close then gets a 403)
        self.dial_screen = None         # the screen id DIAL reports for YouTube, once DIAL launched it
        self.dial_fresh = False         # YouTube's current run began with a DIAL launch (not over SSAP)
        self.dial_log = []              # the DIAL requests that change things: "POST", "DELETE"
        self.dial_reattach = True       # a DIAL POST to an SSAP-started YouTube gives it a screen id
        self.dial_errors = 0            # how many DIAL requests to answer 503
        self.dial_garbled = 0           # how many DIAL requests to answer with garbage
        self.dial_screens = True        # DIAL names YouTube's screen at all
        self.standby_dial = True        # DIAL answers in Quick Start+ standby
        self.dial_stop_refused = False  # DIAL's DELETE answers 403
        self.dial_runner = None
        self.inputs = {i: {"connected": c, "hdmiPlugIn": plugged} for i, _, c, plugged, _ in INPUTS}
        self.power_lock = asyncio.Lock()  # turning off and waking never overlap
        self.keyboard = False           # the webOS system keyboard has focus
        self.text = ""                  # what insertText typed there
        self.keys, self.pointer, self.toasts, self.launches, self.media = [], [], [], [], []
        self.client_keys = set()        # issued by accepted pairings
        self.registrations = 0
        self.prompts = 0
        self.pointer_path = f"/resources/{secrets.token_hex(20)}/netinput.pointer.sock"
        self.screen = solid_jpeg(SCREEN)  # what executeOneShot captures
        self.captures = {}              # imageUri path -> the image captured then, the last 10
        self.shots, self.fetches = 0, 0  # executeOneShot calls; images fetched from imageUri
        self.stall_handshakes = 0       # how many WebSocket handshakes to leave unanswered
        self.stalled = 0                # how many were
        self.errors = {}                # uri -> the error text its requests answer
        self.mute_delay = {"on": 0.0, "off": 0.0}  # how long setMute takes to take effect
        self.pending_mutes = set()      # setMute changes on their way
        self.unanswered = set()         # URIs whose requests get no answer
        self.sockets = set()            # open WebSockets, closed when the TV turns off
        self.subscriptions = []         # (ws, id, uri)
        self.sites = []
        self.runner = None
        self.ssdp = None
        self.cert = make_cert(self.host)
        self.dlna = args.dlna           # also a DLNA MediaRenderer (--dlna)
        self.transport, self.uri, self.played_at, self.duration = "NO_MEDIA_PRESENT", "", 0.0, ""
        self.pos_base = 0               # where playback was when its clock last started (a pause, a seek)
        self.dlna_gen = 0               # bumped by clear, so a late fetch can't land in the next test's log
        self.dlna_actions, self.dlna_fetches = [], []   # SOAP actions sent; HTTP status of each fetch
        self.tasks = set()              # background tasks, kept until they finish
        self.quick_start = False        # Quick Start+: "off" is Active Standby, still answering
        self.devmode_token, self.devmode_checks, self.devmode_resets = "", 0, 0
        self.devmode_echo = False

    def state(self):
        return {"power": self.power, "volume": self.volume, "muted": self.muted, "app": self.app,
                "keyboard": self.keyboard, "text": self.text, "keys": self.keys, "pointer": self.pointer,
                "toasts": self.toasts, "launches": self.launches, "media": self.media,
                "paired": len(self.client_keys), "prompts": self.prompts, "registrations": self.registrations,
                "pairing": self.pairing, "mac": self.mac, "inputs": self.inputs, "sound_output": self.sound_output,
                "shots": self.shots, "fetches": self.fetches,
                "running": sorted(self.running), "youtube_search": self.youtube_search,
                "launch_delay": self.launch_delay, "stall_handshakes": self.stall_handshakes,
                "dial": {"started": self.dial_started, "screen": self.dial_screen, "log": self.dial_log,
                         "reattach": self.dial_reattach, "errors": self.dial_errors,
                         "garbled": self.dial_garbled, "screens": self.dial_screens,
                         "standby": self.standby_dial, "stop_refused": self.dial_stop_refused},
                "stalled": self.stalled, "errors": self.errors, "unanswered": sorted(self.unanswered),
                "mute_delay": self.mute_delay,
                "quick_start": self.quick_start,
                "devmode": {"checks": self.devmode_checks, "resets": self.devmode_resets},
                "dlna": {"state": self.transport, "uri": self.uri, "actions": self.dlna_actions,
                         "fetches": self.dlna_fetches} if self.dlna else None}

    async def set(self, changes):
        # the ones a bad value refuses (ValueError: /_sim/set answers 400), before anything changes
        inputs = changes.get("inputs") or {}  # {"HDMI_1": {"connected": true}}
        if not isinstance(inputs, dict) or not all(isinstance(f, dict) for f in inputs.values()):
            raise TypeError('inputs is {"HDMI_1": {"connected": true, "hdmiPlugIn": true}, ...}')
        stall = max(0, int(changes["stall_handshakes"])) if "stall_handshakes" in changes else None
        screen = self.screen_from(changes["screenshot"]) if "screenshot" in changes else None
        if "power" in changes and changes["power"] not in ("off", "on", "Active", "Screen Off", "Active Standby"):
            raise ValueError('power: "off", "on", "Active", "Screen Off" or "Active Standby"')
        errors = changes.get("errors", {})
        if not isinstance(errors, dict) or not all(isinstance(t, str) for t in errors.values()):
            raise TypeError('errors is {"ssap://...": "401 insufficient permissions", ...}')
        delay = changes.get("mute_delay", 0)
        delay = delay if isinstance(delay, dict) else {"on": delay, "off": delay}
        if set(delay) - {"on", "off"} or not all(isinstance(s, (int, float)) and s >= 0 for s in delay.values()):
            raise ValueError('mute_delay: seconds, or {"on": seconds, "off": seconds}')
        unanswered = changes.get("unanswered", [])
        if not isinstance(unanswered, list) or not all(isinstance(u, str) for u in unanswered):
            raise TypeError('unanswered is ["ssap://...", ...]')
        if "errors" in changes:
            self.errors = dict(errors)
        if "unanswered" in changes:
            self.unanswered = set(unanswered)
        if stall is not None:
            self.stall_handshakes = stall
        if "mute_delay" in changes:
            self.mute_delay = {k: float(delay.get(k, 0)) for k in ("on", "off")}
        if screen is not None:
            self.screen = screen
        if "launch_delay" in changes:
            self.launch_delay = max(0.0, float(changes["launch_delay"]))
        if "dial_reattach" in changes:
            self.dial_reattach = bool(changes["dial_reattach"])
        if "dial_errors" in changes:
            self.dial_errors = max(0, int(changes["dial_errors"]))
        if "dial_garbled" in changes:
            self.dial_garbled = max(0, int(changes["dial_garbled"]))
        if "dial_screens" in changes:
            self.dial_screens = bool(changes["dial_screens"])
        if "standby_dial" in changes:
            self.standby_dial = bool(changes["standby_dial"])
        if "dial_stop_refused" in changes:
            self.dial_stop_refused = bool(changes["dial_stop_refused"])
        if "muted" in changes:
            for task in self.pending_mutes:
                task.cancel()
        if "quick_start" in changes:
            self.quick_start = bool(changes["quick_start"])
        if "devmode_token" in changes:
            self.devmode_token = str(changes["devmode_token"])
        if "devmode_echo" in changes:
            self.devmode_echo = bool(changes["devmode_echo"])
        for k in ("pairing", "volume", "muted", "text"):
            if k in changes:
                setattr(self, k, changes[k])
        for k in ("name", "model"):  # text in the description XML
            if k in changes:
                setattr(self, k, str(changes[k]))
        for i, flags in inputs.items():
            if i in self.inputs:
                self.inputs[i].update({k: bool(v) for k, v in flags.items() if k in ("connected", "hdmiPlugIn")})
        if "sound_output" in changes:
            self.sound_output = str(changes["sound_output"])
            await self.notify_volume()
        if "keyboard" in changes:
            self.keyboard = bool(changes["keyboard"])
            await self.notify("ssap://com.webos.service.ime/registerRemoteKeyboard")
        if "app" in changes:
            await self.foreground(changes["app"])
        if changes.get("power") == "off":
            await self.turn_off()
        elif changes.get("power") == "on":
            await self.wake()
        elif changes.get("power") in ("Active", "Screen Off", "Active Standby"):
            await self.wake()
            # A wake that couldn't listen (a port in use) leaves it off, so a later wake tries again
            if self.power != "off" and self.power != changes["power"]:
                self.power = changes["power"]
                await self.notify("ssap://com.webos.service.tvpower/power/getPowerState")
        if changes.get("forget"):
            self.client_keys.clear()
        if changes.get("clear"):
            self.keys, self.pointer, self.toasts, self.launches, self.media = [], [], [], [], []
            self.shots = self.fetches = self.stalled = 0
            self.running, self.youtube_search, self.launch_delay = {self.app}, None, 0.0
            self.dial_started, self.dial_screen, self.dial_log, self.dial_fresh = False, None, [], False
            self.devmode_checks = self.devmode_resets = 0
            self.devmode_echo = False
            self.dlna_actions, self.dlna_fetches = [], []
            self.dlna_gen += 1
            self.transport, self.uri, self.played_at, self.duration = "NO_MEDIA_PRESENT", "", 0.0, ""
            self.pos_base = 0

    @staticmethod
    def screen_from(value):
        """The screenshot /_sim/set asked for: [r, g, b], or a base64 JPEG or PNG."""
        if isinstance(value, list) and len(value) == 3:
            return solid_jpeg(value)
        if isinstance(value, str):
            try:
                data = base64.b64decode(value, validate=True)
            except (binascii.Error, ValueError):
                data = b""
            if image_type(data):
                return data
        raise ValueError('screenshot: [r, g, b] or a base64 JPEG or PNG')

    # ----- what subscribers hear -----

    def payload_for(self, uri):
        if uri.endswith("getForegroundAppInfo"):
            return {"appId": self.app, "processId": "", "windowId": ""}
        if uri.endswith("getPowerState"):
            return {"state": self.power}
        if uri.endswith("registerRemoteKeyboard"):
            return {"currentWidget": {"focus": self.keyboard, "contentType": "text", "cursorPosition": len(self.text),
                                      "hasSurroundingText": bool(self.text), "isHiddenText": False,
                                      "surroundingTextLength": len(self.text)}}
        if uri == "ssap://audio/getVolume":
            return self.volume_status()
        if uri == "ssap://audio/getStatus":
            # the older call: the same volumeStatus, and also volume and mute (not muted) on top
            return {**self.volume_status(), "callerId": "com.webos.service.apiadapter",
                    "volume": self.volume, "mute": self.muted}
        if uri == "ssap://com.webos.service.apiadapter/audio/getSoundOutput":
            return {"soundOutput": self.sound_output}
        return None

    async def apply_mute(self, mute, delay=0.0):
        if delay:
            await asyncio.sleep(delay)
        self.muted = mute
        await self.notify_volume()

    def volume_status(self):
        # webOS 5 and later; older TVs answered {"volume", "muted"} at the top level
        return {"callerId": "secondscreen.client", "volumeStatus": {
            "activeStatus": True, "adjustVolume": True, "maxVolume": 100, "muteStatus": self.muted,
            "volume": self.volume, "mode": "normal", "soundOutput": self.sound_output}}

    async def notify_volume(self):
        for uri in ("ssap://audio/getVolume", "ssap://audio/getStatus",
                    "ssap://com.webos.service.apiadapter/audio/getSoundOutput"):
            await self.notify(uri)

    async def notify(self, uri, payload=None):
        payload = payload or self.payload_for(uri)
        for ws, mid, sub_uri in list(self.subscriptions):
            if sub_uri == uri and not ws.closed:
                try:
                    await ws.send_json(response(mid, {"subscribed": True, **payload}))
                except (ConnectionError, RuntimeError):  # a subscriber that just hung up
                    pass

    def youtube_relaunch(self, params):
        """The YouTube app, already started, launched again: a leanback search link as its
        contentTarget opens that search's results, as the real app does. A launch that
        starts the app is taken as only starting it: the real one's isn't known to do more."""
        target = (params or {}).get("contentTarget") if isinstance(params, dict) else None
        if not isinstance(target, str):
            return
        u = urllib.parse.urlsplit(target)
        q = urllib.parse.parse_qs(u.query)
        if (u.scheme, u.netloc, u.path) == ("https", "www.youtube.com", "/tv") and q.get("launch") == ["search"]:
            self.youtube_search = q.get("q", [""])[0]

    async def stop_app(self, app):
        """An app closed (SSAP close, DIAL DELETE): the TV shows its launcher if it was on screen."""
        if app == self.app:  # webOS shows its launcher, not what was on before
            await self.foreground(HOME)
        self.running.discard(app)
        if app == YOUTUBE:
            self.youtube_search = None
            self.dial_started, self.dial_screen, self.dial_fresh = False, None, False

    async def foreground(self, app):
        self.running.add(app)
        if app != self.app:
            self.app = app
            await self.notify("ssap://com.webos.applicationManager/getForegroundAppInfo")

    async def set_volume(self, v):
        self.volume = max(0, min(100, int(v)))
        await self.notify_volume()

    # ----- power -----

    async def turn_off(self):
        async with self.power_lock:
            if self.power == "off":
                return
            # What a real TV's power subscribers hear on the way down
            power = "ssap://com.webos.service.tvpower/power/getPowerState"
            await self.notify(power, {"state": "Active", "processing": "Request Power Off"})
            await self.notify(power, {"state": "Active Standby"})
            if self.quick_start:   # the network stays up: it answers, as Active Standby
                self.power = "Active Standby"
                return
            self.power = "off"
            if self.ssdp:
                self.ssdp.enabled = False
            for ws in list(self.sockets):
                await ws.close()
            await self.unserve()

    def spawn(self, coro):
        """A background task, referenced until it's done (the loop only keeps a weak one)."""
        task = asyncio.get_running_loop().create_task(coro)
        self.tasks.add(task)
        task.add_done_callback(self.tasks.discard)
        return task

    def wake_soon(self):
        self.spawn(self.wake())

    async def wake(self):
        async with self.power_lock:
            if self.power == "Active Standby":   # Quick Start+ put it there (or /_sim/set did): it answers
                self.power = "Active"
                await self.notify("ssap://com.webos.service.tvpower/power/getPowerState")
                return
            if self.power != "off":
                return
            try:
                await self.serve()
            except OSError as e:  # still off; the next magic packet tries again
                print(f"couldn't wake: {e}", file=sys.stderr, flush=True)
                return
            self.power = "Active"
            if self.ssdp:
                self.ssdp.enabled = True

    async def serve(self):
        """Listen on 3000, 3001 and DIAL's 36866, or on none of them."""
        ctx = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH)
        ctx.load_cert_chain(*self.cert)
        self.sites = []
        try:
            for site in (web.TCPSite(self.runner, self.host, 3000),
                         web.TCPSite(self.runner, self.host, 3001, ssl_context=ctx),
                         *([web.TCPSite(self.dial_runner, self.host, DIAL_PORT)] if self.dial_runner else [])):
                # listed before start: start registers the site with the runner before it
                # binds, so one that fails to bind still needs its stop; one never started mustn't
                self.sites.append(site)
                await site.start()
        except BaseException:
            await self.unserve()
            raise

    async def unserve(self):
        sites, self.sites = self.sites, []
        for site in sites:
            await site.stop()

    # ----- SSAP -----

    async def stall(self, request):
        """If a stall is asked for, take this handshake and never answer it: wait until the
        client gives up and hangs up (or a minute passes), then drop the connection."""
        if self.stall_handshakes <= 0:
            return False
        self.stall_handshakes -= 1
        self.stalled += 1
        loop = asyncio.get_running_loop()
        end = loop.time() + 60
        while loop.time() < end and self.power != "off":
            transport = request.transport
            if transport is None or transport.is_closing():
                break
            await asyncio.sleep(0.1)
        if request.transport is not None:
            request.transport.abort()
        return True

    async def ssap(self, request):
        if self.power == "off":
            raise web.HTTPServiceUnavailable()
        if await self.stall(request):
            return web.Response(status=408)
        ws = web.WebSocketResponse(max_msg_size=0)
        await ws.prepare(request)
        self.sockets.add(ws)
        registered = False
        try:
            async for msg in ws:
                if msg.type != WSMsgType.TEXT:
                    continue
                try:
                    req = json.loads(msg.data)
                except ValueError:
                    await ws.send_json(error("", "500 invalid json"))
                    continue
                mid, kind = req.get("id", ""), req.get("type")
                if kind == "register":
                    registered = await self.register(ws, mid, req.get("payload") or {})
                elif not registered:
                    await ws.send_json(error(mid, "401 insufficient permissions (not registered)"))
                elif kind == "subscribe":
                    payload = self.payload_for(req.get("uri", ""))
                    if payload is None:
                        await ws.send_json(error(mid, "404 no such service or method"))
                        continue
                    self.subscriptions.append((ws, mid, req["uri"]))
                    await ws.send_json(response(mid, {"subscribed": True, **payload}))
                elif kind == "unsubscribe":
                    self.subscriptions = [s for s in self.subscriptions if not (s[0] is ws and s[1] == mid)]
                elif kind == "request":
                    await self.request(ws, mid, req.get("uri", ""), req.get("payload") or {})
                else:
                    await ws.send_json(error(mid, f"500 unknown message type {kind}"))
        finally:
            self.sockets.discard(ws)
            self.subscriptions = [s for s in self.subscriptions if s[0] is not ws]
        return ws

    async def register(self, ws, mid, payload):
        self.registrations += 1
        key = payload.get("client-key")
        if key and key in self.client_keys and not payload.get("forcePairing"):
            await ws.send_json({"type": "registered", "id": mid, "payload": {"client-key": key}})
            return True
        # A new client: the TV asks on screen, and says so first
        self.prompts += 1
        await ws.send_json(response(mid, {"pairingType": "PROMPT"}))
        await asyncio.sleep(0.3)  # someone reaching for the remote
        if self.pairing != "accept":
            await ws.send_json(error(mid, "403 User denied access"))
            return False
        key = secrets.token_hex(16)
        self.client_keys.add(key)
        await ws.send_json({"type": "registered", "id": mid, "payload": {"client-key": key}})
        return True

    async def request(self, ws, mid, uri, p):
        async def ok(**payload):
            await ws.send_json(response(mid, payload))

        async def refuse(code, text):
            await ws.send_json({"type": "response", "id": mid,
                                "payload": {"returnValue": False, "errorCode": code, "errorText": text}})

        if uri in self.unanswered:
            return None
        if uri in self.errors:
            await ws.send_json(error(mid, self.errors[uri]))
            return None
        app_ids = {a for a, _ in LAUNCH_POINTS + SYSTEM_APPS}
        if uri in ("ssap://audio/getVolume", "ssap://audio/getStatus",
                   "ssap://com.webos.service.apiadapter/audio/getSoundOutput"):
            return await ok(**self.payload_for(uri))
        if uri == "ssap://audio/setVolume":
            await self.set_volume(p.get("volume", self.volume))
            return await ok()
        if uri in ("ssap://audio/volumeUp", "ssap://audio/volumeDown"):
            await self.set_volume(self.volume + (1 if uri.endswith("Up") else -1))
            return await ok()
        if uri == "ssap://audio/setMute":
            mute = bool(p.get("mute"))
            delay = self.mute_delay["on" if mute else "off"]
            if not delay:
                await self.apply_mute(mute)
                return await ok()
            await ok()  # acknowledged now, applied later (and maybe after a later request)
            task = asyncio.get_running_loop().create_task(self.apply_mute(mute, delay))
            self.pending_mutes.add(task)
            task.add_done_callback(self.pending_mutes.discard)
            return None
        if uri == "ssap://com.webos.service.tvpower/power/getPowerState":
            return await ok(state=self.power)
        if uri in ("ssap://com.webos.service.tvpower/power/turnOffScreen",
                   "ssap://com.webos.service.tvpower/power/turnOnScreen"):
            self.power = "Screen Off" if uri.endswith("OffScreen") else "Active"
            await self.notify("ssap://com.webos.service.tvpower/power/getPowerState")
            return await ok()
        if uri == "ssap://system/turnOff":
            await ok()
            self.spawn(self.turn_off())
            return None
        if uri == "ssap://com.webos.applicationManager/getForegroundAppInfo":
            return await ok(appId=self.app, processId="", windowId="")
        if uri == "ssap://com.webos.applicationManager/listLaunchPoints":
            return await ok(subscribed=False, caseDetail={"change": []},
                            launchPoints=[self.launch_point(n, a, t) for n, (a, t) in enumerate(LAUNCH_POINTS)])
        if uri == "ssap://com.webos.applicationManager/listApps":
            system = {a for a, _ in SYSTEM_APPS} | {"com.webos.app.browser"}
            return await ok(subscribed=False, apps=[
                {"id": a, "title": t, "version": "1.0.0", "vendor": "LGE" if a in system else "Example",
                 "type": "web", "systemApp": a in system, "visible": a not in system or a == "com.webos.app.browser",
                 "removable": a not in system}
                for a, t in LAUNCH_POINTS + SYSTEM_APPS])
        if uri == "ssap://system.launcher/launch":
            app = p.get("id", "")
            if app not in app_ids:
                return await refuse(-101, f'"{app}" was not found OR Unsupported Application Type')
            self.launches.append({"id": app, "params": p.get("params")})
            if app == YOUTUBE and app in self.running:
                self.youtube_relaunch(p.get("params"))
            if self.launch_delay and app not in self.running:   # a slow start: on screen later
                asyncio.get_running_loop().call_later(
                    self.launch_delay, lambda: asyncio.ensure_future(self.foreground(app)))
            else:
                await self.foreground(app)
            return await ok(id=app, sessionId=secrets.token_urlsafe(12))
        if uri == "ssap://system.launcher/close":
            if p.get("id") == YOUTUBE and YOUTUBE in self.running and self.dial_started:
                # A real TV refuses to close over SSAP what DIAL launched (#147)
                await ws.send_json(error(mid, "403 access denied"))
                return None
            await self.stop_app(p.get("id"))
            return await ok()
        if uri == "ssap://system.launcher/open":
            self.launches.append({"id": "com.webos.app.browser", "params": {"target": p.get("target")}})
            await self.foreground("com.webos.app.browser")
            return await ok(id="com.webos.app.browser", sessionId=secrets.token_urlsafe(12))
        if uri == "ssap://tv/executeOneShot":
            self.shots += 1
            path = f"/resources/{secrets.token_hex(20)}/capture.jpg"
            self.captures[path] = self.screen  # a later screenshot setting doesn't change this one
            for old in list(self.captures)[:-10]:
                del self.captures[old]
            return await ok(imageUri=f"http://{self.host}:3000{path}")
        if uri == "ssap://system/getSystemInfo":
            return await ok(features={"dvr": False}, receiverType="dvb", modelName=self.model,
                            serialNumber="SIM000000000", programMode=False)
        if uri == "ssap://api/getServiceList":
            return await ok(services=[{"name": n, "version": 1} for n in SERVICES])
        if uri == "ssap://com.webos.service.update/getCurrentSWInformation":
            # Firmware now refuses this to third-party clients, READ_UPDATE_INFO or not
            await ws.send_json(error(mid, "401 insufficient permissions"))
            return None
        if uri == "ssap://tv/getExternalInputList":
            return await ok(devices=[self.input_device(n, i, label, cec) for n, (i, label, _, _, cec) in enumerate(INPUTS)])
        if uri == "ssap://tv/switchInput":
            ids = {i for i, *_ in INPUTS}
            if p.get("inputId") not in ids:
                return await refuse(-1, "Invalid inputId")
            await self.foreground(f"com.webos.app.{p['inputId'].lower().replace('_', '')}")
            return await ok()
        if uri == "ssap://system.notifications/createToast":
            self.toasts.append(p.get("message", ""))
            return await ok(toastId=f"com.webos.service.apiadapter-{len(self.toasts)}")
        if uri.startswith("ssap://media.controls/"):
            self.media.append(uri.rsplit("/", 1)[1])
            return await ok()
        if uri == "ssap://com.webos.service.ime/insertText":
            self.text = (p.get("text", "") if p.get("replace") else self.text + p.get("text", ""))
            return await ok()
        if uri == "ssap://com.webos.service.ime/deleteCharacters":
            self.text = self.text[:max(0, len(self.text) - int(p.get("count", 1)))]
            return await ok()
        if uri == "ssap://com.webos.service.ime/sendEnterKey":
            self.keys.append("ENTER")
            return await ok()
        if uri == "ssap://com.webos.service.networkinput/getPointerInputSocket":
            return await ok(socketPath=f"ws://{self.host}:3000{self.pointer_path}")
        await ws.send_json(error(mid, "404 no such service or method"))
        return None

    def launch_point(self, n, a, title):
        """One listLaunchPoints entry, with the fields real firmware sends (generic values)."""
        res = f"http://{self.host}:3000/resources/apps/{a}"
        system = a.startswith("com.webos.")
        return {"id": a, "title": title, "launchPointId": f"{a}_default", "removable": not system,
                "systemApp": system, "relaunch": False, "unmovable": False, "lptype": "default", "params": {},
                "icon": f"{res}/icon.png", "largeIcon": f"{res}/largeIcon.png",
                "mediumLargeIcon": f"{res}/mediumLargeIcon.png", "extraLargeIcon": f"{res}/extraLargeIcon.png",
                "bgImage": f"{res}/bg.png", "bgImages": [], "bgColor": "#202020", "iconColor": "#202020",
                "miniicon": f"{res}/miniicon.png", "favicon": "", "imageForRecents": "", "userData": "",
                "appDescription": "", "tileSize": "normal", "installTime": 1700000000 + n * 86400}

    async def capture(self, request):
        """The image an executeOneShot imageUri points at."""
        image = self.captures.get(request.path)
        if self.power == "off" or image is None:
            raise web.HTTPNotFound()
        self.fetches += 1
        return web.Response(body=image, content_type=image_type(image))

    def input_device(self, n, i, label, cec):
        """One getExternalInputList device, with the fields real firmware sends."""
        state = self.inputs[i]
        subs = [{"id": f"CEC_{i}_{k}", "serviceType": "cec", "connectedInput": i, "brandName": "",
                 "labelName": "Playback device", "detectedMethod": "cec", "isMainSTB": False,
                 "priorityOverCEC": False, "hasPowerKey": True}
                for k in range(cec if state["hdmiPlugIn"] else 0)]
        return {"id": i, "label": label, "port": n + 1, "connected": state["connected"],
                "appId": f"com.webos.app.{i.lower().replace('_', '')}",
                "icon": f"http://{self.host}:3000/resources/{i.lower()}.png", "modified": label != f"HDMI {n + 1}",
                "favorite": False, "forceIcon": False, "lastUniqueId": -1, "hdmiPlugIn": state["hdmiPlugIn"],
                "subCount": len(subs), "subList": subs}

    # ----- the pointer input socket -----

    async def pointer_socket(self, request):
        if self.power == "off":
            raise web.HTTPServiceUnavailable()
        if await self.stall(request):
            return web.Response(status=408)
        ws = web.WebSocketResponse()
        await ws.prepare(request)
        self.sockets.add(ws)
        try:
            async for msg in ws:
                if msg.type != WSMsgType.TEXT:
                    continue
                # "type:button\nname:UP\n\n", "type:move\ndx:3\ndy:0\ndown:0\n\n", "type:click\n\n", ...
                fields = dict(line.split(":", 1) for line in msg.data.split("\n") if ":" in line)
                if fields.get("type") == "button":
                    name = fields.get("name", "")
                    self.keys.append(name)
                    if name in ("VOLUMEUP", "VOLUMEDOWN"):
                        await self.set_volume(self.volume + (1 if name == "VOLUMEUP" else -1))
                    elif name == "MUTE":
                        self.muted = not self.muted
                        await self.notify_volume()
                    elif name == "HOME":
                        await self.foreground("com.webos.app.home")
                else:
                    self.pointer.append(fields)
        finally:
            self.sockets.discard(ws)
        return ws

    # ----- DLNA: the MediaRenderer (--dlna) -----

    async def dmr(self, request):
        if not self.dlna or self.power == "off":
            raise web.HTTPNotFound()
        udn = f"uuid:{uuid.uuid5(uuid.NAMESPACE_URL, 'lg-dmr-' + self.host)}"
        services = "".join(
            f"<service><serviceType>{st}</serviceType><serviceId>urn:upnp-org:serviceId:{name}</serviceId>"
            f"<SCPDURL>/dmr/{name}.xml</SCPDURL><controlURL>/dmr/control/{name}</controlURL>"
            f"<eventSubURL>/dmr/event/{name}</eventSubURL></service>"
            for st, name in ((AVT, "AVTransport"), (RC, "RenderingControl")))
        xml = f"""<?xml version="1.0" encoding="utf-8"?>
<root xmlns="urn:schemas-upnp-org:device-1-0"><specVersion><major>1</major><minor>0</minor></specVersion>
<device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
<friendlyName>{escape(self.name)}</friendlyName><manufacturer>LG Electronics</manufacturer>
<modelName>{escape(self.model)}</modelName><UDN>{udn}</UDN><serviceList>{services}</serviceList></device></root>"""
        return web.Response(text=xml, content_type="text/xml")

    def position(self):
        """RelTime: where playback is (it stands still while paused), up to the duration when
        the metadata gave one."""
        if self.transport not in ("PLAYING", "PAUSED_PLAYBACK"):
            return 0
        secs = self.pos_base + (int(time.monotonic() - self.played_at) if self.transport == "PLAYING" else 0)
        total = hms_secs(self.duration)
        return min(secs, total) if total is not None else secs

    async def fetch(self, uri, gen):
        """What a TV does with a video it's told to play: fetch it (its first bytes here). The
        status goes in the log of the run that asked (not one /_sim/set cleared since)."""
        try:
            async with ClientSession(timeout=ClientTimeout(total=20)) as s, \
                    s.get(uri, headers={"Range": "bytes=0-65535"}) as r:
                await r.content.read(65536)
                status = r.status
        except (TimeoutError, ClientError, ValueError):
            status = 0
        if gen == self.dlna_gen:
            self.dlna_fetches.append(status)

    # The actions each service defines (of those the simulator answers)
    DMR_ACTIONS = {AVT: {"SetAVTransportURI", "Play", "Pause", "Stop", "Seek", "GetTransportInfo",
                         "GetPositionInfo", "GetMediaInfo"},
                   RC: {"GetVolume", "SetVolume", "SetRelativeVolume", "GetMute", "SetMute"}}

    @staticmethod
    def upnp_error(code, text):
        fault = ('<s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail>'
                 f'<UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>{code}</errorCode>'
                 f'<errorDescription>{text}</errorDescription></UPnPError></detail></s:Fault>')
        return web.Response(status=500, text=soap_envelope(fault), content_type="text/xml")

    async def dmr_control(self, request):
        if not self.dlna or self.power == "off":
            raise web.HTTPNotFound()
        service = {"AVTransport": AVT, "RenderingControl": RC}.get(request.match_info["service"])
        if service is None:
            raise web.HTTPNotFound()
        action = request.headers.get("SOAPAction", "").strip('"').rsplit("#", 1)[-1]
        body = await request.text()

        def arg(name):
            m = re.search(rf"<{name}>([^<]*)</{name}>", body, re.S)
            return html.unescape(m.group(1)) if m else ""

        self.dlna_actions.append(action)
        if action not in self.DMR_ACTIONS[service]:   # unknown, or another service's
            return self.upnp_error(401, "Invalid Action")
        out = ""
        if action == "SetAVTransportURI":
            self.uri, self.transport, self.pos_base = arg("CurrentURI"), "STOPPED", 0
            m = re.search(r'duration="([^"]+)"', arg("CurrentURIMetaData"))
            self.duration = m.group(1) if m else ""
        elif action == "Play":
            if not self.uri:
                return self.upnp_error(701, "Transition not available")
            if self.transport != "PAUSED_PLAYBACK":   # from the start; a resume goes on from where it paused
                self.pos_base = 0
                self.spawn(self.fetch(self.uri, self.dlna_gen))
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
                return self.upnp_error(710, "Seek mode not supported")
            if target is None or self.transport not in ("PLAYING", "PAUSED_PLAYBACK"):
                return self.upnp_error(711, "Illegal seek target")
            total = hms_secs(self.duration)
            self.pos_base, self.played_at = min(target, total) if total is not None else target, time.monotonic()
        elif action == "GetTransportInfo":
            out = (f"<CurrentTransportState>{self.transport}</CurrentTransportState>"
                   "<CurrentTransportStatus>OK</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed>")
        elif action == "GetPositionInfo":
            p = self.position()
            out = (f"<Track>1</Track><TrackDuration>{self.duration or 'NOT_IMPLEMENTED'}</TrackDuration>"
                   f"<TrackURI>{escape(self.uri)}</TrackURI><RelTime>{p // 3600}:{p // 60 % 60:02}:{p % 60:02}</RelTime>")
        elif action == "GetMediaInfo":
            out = f"<NrTracks>{int(bool(self.uri))}</NrTracks><CurrentURI>{escape(self.uri)}</CurrentURI>"
        elif action == "GetVolume":
            out = f"<CurrentVolume>{self.volume}</CurrentVolume>"
        elif action == "SetVolume":
            if not arg("DesiredVolume").isdigit():
                return self.upnp_error(402, "Invalid Args")
            await self.set_volume(int(arg("DesiredVolume")))
        elif action == "GetMute":
            out = f"<CurrentMute>{int(self.muted)}</CurrentMute>"
        elif action == "SetRelativeVolume":
            if not re.fullmatch(r"[+-]?\d+", arg("Adjustment")):
                return self.upnp_error(402, "Invalid Args")
            await self.set_volume(self.volume + int(arg("Adjustment")))
            out = f"<NewVolume>{self.volume}</NewVolume>"
        elif action == "SetMute":
            if arg("DesiredMute") not in ("0", "1", "true", "false"):
                return self.upnp_error(402, "Invalid Args")
            self.muted = arg("DesiredMute") in ("1", "true")
            await self.notify_volume()
        return web.Response(text=soap_envelope(f'<u:{action}Response xmlns:u="{service}">{out}</u:{action}Response>'),
                            content_type="text/xml", headers={"EXT": ""})

    # ----- DIAL (port 36866): how a phone's cast button starts the YouTube app -----

    async def dial_refused(self, request):
        """What a DIAL request gets instead of an answer, if anything: no answer at all in
        Quick Start+ standby (standby_dial off), garbage while dial_garbled lasts, a 503
        while dial_errors lasts."""
        if self.power == "Active Standby" and not self.standby_dial:
            request.transport.abort()   # silent: the connection just drops
            raise web.HTTPServiceUnavailable()
        if self.dial_garbled > 0:
            self.dial_garbled -= 1
            request.transport.write(b"NOT HTTP AT ALL\r\n\r\n")
            request.transport.close()
            raise web.HTTPServiceUnavailable()
        if self.dial_errors <= 0:
            return None
        self.dial_errors -= 1
        return web.Response(status=503, text="Service Unavailable")

    async def dial_app(self, request):
        """GET /apps/YouTube: the app's state, and its screen id once DIAL launched it. One
        started over SSAP says "running" with an empty additionalData, as a real TV does."""
        if request.match_info["name"] != "YouTube":
            raise web.HTTPNotFound()
        if (refused := await self.dial_refused(request)) is not None:
            return refused
        running = YOUTUBE in self.running
        extra = ""
        if running:
            screen = f"<screenId>{self.dial_screen}</screenId>" if self.dial_screen else ""
            extra = f'<link rel="run" href="run"/><additionalData>{screen}</additionalData>'
        xml = ('<?xml version="1.0" encoding="UTF-8"?>\n'
               '<service xmlns="urn:dial-multiscreen-org:schemas:dial" dialVer="1.7">'
               '<name>YouTube</name><options allowStop="true"/>'
               f'<state>{"running" if running else "stopped"}</state>{extra}</service>')
        return web.Response(text=xml, content_type="text/xml")

    async def dial_launch(self, request):
        """POST /apps/YouTube: start the app (or bring the started one up) the way a phone does.
        DIAL has launched it now: it names its screen, and SSAP may no longer close it."""
        if request.match_info["name"] != "YouTube":
            raise web.HTTPNotFound()
        if (refused := await self.dial_refused(request)) is not None:
            return refused
        await request.read()
        self.dial_log.append("POST")
        was_running = YOUTUBE in self.running
        await self.foreground(YOUTUBE)
        if not was_running:
            self.dial_fresh = True
        # One DIAL started names its screen; one started over SSAP only when it re-attaches
        # (dial_reattach), however many POSTs it gets
        if self.dial_screens and not self.dial_screen and (self.dial_fresh or self.dial_reattach):
            self.dial_screen = secrets.token_hex(13)
        self.dial_started = True
        return web.Response(status=201, headers={"Location": f"http://{self.host}:{DIAL_PORT}/apps/YouTube/run"})

    async def dial_stop(self, request):
        """DELETE /apps/YouTube/run: stop the app, however it was started."""
        if request.match_info["name"] != "YouTube":
            raise web.HTTPNotFound()
        if (refused := await self.dial_refused(request)) is not None:
            return refused
        self.dial_log.append("DELETE")
        if self.dial_stop_refused:
            return web.Response(status=403, text="Forbidden")
        if YOUTUBE not in self.running:
            raise web.HTTPNotFound()
        await self.stop_app(YOUTUBE)
        return web.Response(status=200)

    # ----- developer.lge.com's Developer Mode session (for LGTV_DEVMODE_URL) -----

    async def devmode(self, request):
        """{"result": "success", "errorMsg": "<hours left>"} for the token set, as LG's server answers."""
        reset = request.path.endswith("ResetDevModeSession.dev")
        tok = request.query.get("sessionToken", "")
        if not self.devmode_token or tok != self.devmode_token:
            why = f"Invalid session token {tok} ({request.rel_url.raw_query_string})" if self.devmode_echo else "Invalid session token"
            return web.json_response({"result": "fail", "errorMsg": why})
        if reset:
            self.devmode_resets += 1
        else:
            self.devmode_checks += 1
        return web.json_response({"result": "success", "errorMsg": "999:59:59" if reset else "512:00:00"})

    # ----- discovery -----

    async def description(self, request):
        udn = f"uuid:{uuid.uuid5(uuid.NAMESPACE_URL, 'lg-' + self.host)}"
        xml = f"""<?xml version="1.0" encoding="utf-8"?>
<root xmlns="urn:schemas-upnp-org:device-1-0"><specVersion><major>1</major><minor>0</minor></specVersion>
<device><deviceType>urn:schemas-upnp-org:device:Basic:1</deviceType>
<friendlyName>{escape(self.name)}</friendlyName><manufacturer>LG Electronics</manufacturer>
<modelName>{escape(self.model)}</modelName><UDN>{udn}</UDN>
<serviceList><service><serviceType>{ST}</serviceType><serviceId>urn:lge-com:serviceId:webos-second-screen-3000-3001</serviceId>
<SCPDURL>/webos-second-screen.xml</SCPDURL><controlURL>/</controlURL><eventSubURL></eventSubURL></service></serviceList>
</device></root>"""
        return web.Response(text=xml, content_type="text/xml")


def hms_secs(t):
    """"1:02:03" (or "0:00:05.000") -> seconds; None for anything else (NOT_IMPLEMENTED, "")."""
    m = re.fullmatch(r"(\d+):(\d\d):(\d\d)(?:\.\d+)?", (t or "").strip())
    return int(m[1]) * 3600 + int(m[2]) * 60 + int(m[3]) if m else None


def soap_envelope(body):
    return ('<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
            f's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>{body}</s:Body></s:Envelope>')


async def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--host", default="127.0.0.1", help="the address to serve on (default 127.0.0.1)")
    ap.add_argument("--join", help="the interface address to hear SSDP multicast on")
    ap.add_argument("--mac", default="02:00:00:00:00:20", help="the MAC Wake-on-LAN wakes")
    ap.add_argument("--wol", action="store_true",
                    help="listen for Wake-on-LAN on UDP 9 and 7 on every address (tv-emulator's network only)")
    ap.add_argument("--pairing", choices=("accept", "deny"), default="accept",
                    help="what the person at the TV does with the pairing prompt")
    ap.add_argument("--name", default="[LG] webOS TV OLED55C1PVA")
    ap.add_argument("--model", default="OLED55C1PVA")
    ap.add_argument("--dlna", action="store_true",
                    help="also be the TV's DLNA MediaRenderer, which beam cast sends videos to")
    args = ap.parse_args()
    tv = LGTV(args)

    app = web.Application()
    app.router.add_get("/", tv.ssap)
    app.router.add_get(tv.pointer_path, tv.pointer_socket)
    app.router.add_get("/resources/{token}/capture.jpg", tv.capture)
    tv.runner = web.AppRunner(app)
    await tv.runner.setup()
    dial = web.Application()
    dial.router.add_get("/apps/{name}", tv.dial_app)
    dial.router.add_post("/apps/{name}", tv.dial_launch)
    dial.router.add_delete("/apps/{name}/run", tv.dial_stop)
    tv.dial_runner = web.AppRunner(dial)
    await tv.dial_runner.setup()
    await tv.serve()

    control = web.Application()
    control.router.add_get("/description.xml", tv.description)
    control.router.add_get("/dmr.xml", tv.dmr)
    control.router.add_post("/dmr/control/{service}", tv.dmr_control)
    control.router.add_get("/secure/CheckDevModeSession.dev", tv.devmode)
    control.router.add_get("/secure/ResetDevModeSession.dev", tv.devmode)
    add_sim_routes(control, tv, web)
    control_runner = web.AppRunner(control)
    await control_runner.setup()
    await web.TCPSite(control_runner, args.host, DESCRIPTION_PORT).start()

    usn = f"uuid:{uuid.uuid5(uuid.NAMESPACE_URL, 'lg-' + args.host)}"
    answers = [(ST, f"http://{args.host}:{DESCRIPTION_PORT}/description.xml", usn)]
    if args.dlna:
        dmr_usn = f"uuid:{uuid.uuid5(uuid.NAMESPACE_URL, 'lg-dmr-' + args.host)}"
        answers += [(st, f"http://{args.host}:{DESCRIPTION_PORT}/dmr.xml", dmr_usn) for st in (AVT, RC)]
    tv.ssdp = await start_ssdp(args.host, args.join, answers,
                               "WebOS/4.1.0 UPnP/1.0 webOSTV/1.0")
    if args.wol:
        await start_wol(args.mac, tv.wake_soon)
    print(f"LG webOS simulator on {args.host}: SSAP 3000/3001, pointer socket, DIAL 36866, SSDP; state on :{DESCRIPTION_PORT}/_sim/state",
          flush=True)
    await until_stopped()


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        pass
