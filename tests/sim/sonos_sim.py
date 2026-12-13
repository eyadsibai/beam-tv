#!/usr/bin/env python3
"""A simulated Sonos speaker: the UPnP/SOAP side of one Sonos player on port 1400, for
testing Beam's own Sonos client (.local/share/beam/sonos.py) and soco-cli's `sonos`.

  sonos_sim.py [--host 127.0.0.1] [--port 1400] [--name Den] [--volume 25]

Sonos speakers serve UPnP over plain HTTP on port 1400, with no pairing, so this needs
only Python's standard library. soco-cli (through SoCo) always uses port 1400, so the e2e
tests give each simulator a loopback address of its own (127.x.y.z on Linux), as they do
the LG simulator. It serves what Beam reaches, and what SoCo asks before it acts:

- GET /xml/device_description.xml: a ZonePlayer, its room name, serial and UDN
  (RINCON_...), and the MediaRenderer's services (SoCo's speaker_info reads it);
- POST /MediaRenderer/RenderingControl/Control: GetVolume, SetVolume, SetRelativeVolume
  (answers NewVolume), GetMute, SetMute (Channel Master; the volume is held to 0-100);
- POST /MediaRenderer/AVTransport/Control: Play, Pause, Stop, GetTransportInfo,
  GetPositionInfo, GetMediaInfo (one track, always loaded). Pause when nothing plays is
  refused with UPnP error 701, as a Sonos does;
- POST /ZoneGroupTopology/Control: GetZoneGroupState (this speaker alone, its own group's
  coordinator) and GetZoneGroupAttributes;
- POST /DeviceProperties/Control: GetHouseholdID, GetZoneAttributes, GetZoneInfo;
- GET /xml/<Service>1.xml: each service's SCPD, the actions above and their arguments
  (SoCo reads it before its first call to a service).

As a real one, it refuses (UPnP error 402, Invalid Args) an InstanceID that's missing or
not 0, a Channel other than Master, and a DesiredVolume out of 0-100, rather than clamp
it; SetRelativeVolume takes any whole Adjustment and holds the result to 0-100, as SoCo
expects of one. Any other action answers UPnP error 401 (Invalid Action) and is noted in the state's
"unknown", so a test sees what a client asked that the simulator doesn't have. There is
no SSDP: Beam finds a speaker by the address in its config, and hands soco-cli that
address, so neither discovers. Beam's own client takes another port from BEAM_SONOS_PORT,
so its tests run this with --port 0 (a free one, which the first line says) on 127.0.0.1.

For tests, on the same port: GET /_sim/state (the state as JSON: name, volume, muted,
playback, and "actions", every SOAP action with its arguments and the client's
User-Agent) and POST /_sim/set with a JSON object: volume, muted, playback (PLAYING,
PAUSED_PLAYBACK or STOPPED), name, errors ({"<action>": <UPnP error code>}: that action
is refused; {} clears them), silent (["<action>", ...], or ["*"] for every one: the request
is read and never answered, so a client's timeout is what ends it), garbled
({"<action>": "junk"}: a 200 whose body isn't SOAP and holds a terminal escape;
{"<action>": "huge"}: one whose answer comes after more padding than any client reads;
{"<action>": "http503"}: HTTP 503 with no UPnP fault in it; {"<action>": "badstatus"}: a
status line that isn't HTTP, holding a terminal's escapes; "badversion": an HTTP status
line whose status isn't a number; "hangup": no answer, the connection closed),
and clear (forget the actions).

The replies follow SoCo's (github.com/SoCo/SoCo) and soco-cli's expectations and Sonos's
published UPnP service descriptions; this tests a client's side, it isn't Sonos firmware.
"""
import argparse
import json
import re
import signal
import sys
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from xml.sax.saxutils import escape, quoteattr

RC = "urn:schemas-upnp-org:service:RenderingControl:1"
AVT = "urn:schemas-upnp-org:service:AVTransport:1"
ZGT = "urn:schemas-upnp-org:service:ZoneGroupTopology:1"
DP = "urn:schemas-upnp-org:service:DeviceProperties:1"
SERVICES = {  # control path: (service, urn)
    "/MediaRenderer/RenderingControl/Control": ("RenderingControl", RC),
    "/MediaRenderer/AVTransport/Control": ("AVTransport", AVT),
    "/ZoneGroupTopology/Control": ("ZoneGroupTopology", ZGT),
    "/DeviceProperties/Control": ("DeviceProperties", DP),
}
# Each service's actions, (in arguments, out arguments), as its SCPD (/xml/<Service>1.xml)
# lists them: SoCo reads that before it calls an action, and checks its arguments by it
CH = ["InstanceID", "Channel"]
ACTIONS = {
    "RenderingControl": {
        "GetVolume": (CH, ["CurrentVolume"]), "SetVolume": (CH + ["DesiredVolume"], []),
        "SetRelativeVolume": (CH + ["Adjustment"], ["NewVolume"]), "GetMute": (CH, ["CurrentMute"]),
        "SetMute": (CH + ["DesiredMute"], [])},
    "AVTransport": {
        "Play": (["InstanceID", "Speed"], []), "Pause": (["InstanceID"], []), "Stop": (["InstanceID"], []),
        "GetTransportInfo": (["InstanceID"], ["CurrentTransportState", "CurrentTransportStatus", "CurrentSpeed"]),
        "GetPositionInfo": (["InstanceID"], ["Track", "TrackDuration", "TrackMetaData", "TrackURI", "RelTime",
                                             "AbsTime", "RelCount", "AbsCount"]),
        "GetMediaInfo": (["InstanceID"], ["NrTracks", "MediaDuration", "CurrentURI", "CurrentURIMetaData", "NextURI",
                                          "NextURIMetaData", "PlayMedium", "RecordMedium", "WriteStatus"])},
    "ZoneGroupTopology": {
        "GetZoneGroupState": ([], ["ZoneGroupState"]),
        "GetZoneGroupAttributes": ([], ["CurrentZoneGroupName", "CurrentZoneGroupID",
                                        "CurrentZonePlayerUUIDsInGroup", "CurrentMuseHouseholdId"])},
    "DeviceProperties": {
        "GetHouseholdID": ([], ["CurrentHouseholdID"]),
        "GetZoneAttributes": ([], ["CurrentZoneName", "CurrentIcon", "CurrentConfiguration", "CurrentTargetRoomName"]),
        "GetZoneInfo": ([], ["SerialNumber", "SoftwareVersion", "DisplaySoftwareVersion", "HardwareVersion",
                             "IPAddress", "MACAddress", "CopyrightInfo", "ExtraInfo", "HTAudioIn", "Flags"])},
}
STATES = ("PLAYING", "PAUSED_PLAYBACK", "STOPPED", "TRANSITIONING")
SERVER = "Linux UPnP/1.0 Sonos/80.1-55014 (ZPS27)"
HOUSEHOLD = "Sonos_simulatedhousehold0000"
GARBLED = {   # what a garbled answer's body is
    "junk": b"<html>\x1b[2J\x1b]0;owned\x07not a Sonos</html>",
    # The answer past 128 KiB of padding: a client that reads at most 64 KiB never sees it
    "huge": b"<Padding>" + b" " * (128 * 1024) + b"</Padding><CurrentVolume>25</CurrentVolume>",
    "http503": b"Service Unavailable",
    "badstatus": b"\x1b[2J\x1b]0;owned\x07 device nonsense\r\n\r\n",
    "badversion": b"HTTP/1.1 abc OK\r\n\r\n",   # HTTP, but a status that isn't a number
    "hangup": b"",   # the request is read, and the connection closed with no answer
}
TRACK = {"title": "Beam test tone", "artist": "Beam", "album": "e2e", "duration": "0:03:20",
         "uri": "x-file-cifs://beam/e2e/test-tone.flac"}


class UPnPError(Exception):
    def __init__(self, code, text=""):
        super().__init__(text)
        self.code = code


class Sonos:
    def __init__(self, host, port, name, volume):
        self.host, self.port = host, port
        self.lock = threading.Lock()
        mac = "02:00:00:" + ":".join(f"{b:02X}" for b in uuid.uuid5(uuid.NAMESPACE_URL, host).bytes[:3])
        self.serial = f"{mac.replace(':', '-')}:9"
        self.uid = f"RINCON_{mac.replace(':', '')}0{port}"
        self.name, self.volume, self.muted, self.playback = name, volume, False, "PLAYING"
        self.errors, self.actions, self.unknown = {}, [], []
        self.silent, self.garbled = [], {}

    def state(self):
        with self.lock:
            return {"name": self.name, "host": self.host, "uid": self.uid, "volume": self.volume,
                    "muted": self.muted, "playback": self.playback, "errors": dict(self.errors),
                    "silent": list(self.silent), "garbled": dict(self.garbled),
                    "actions": list(self.actions), "unknown": list(self.unknown)}

    def set(self, changes):
        with self.lock:
            # Check everything before changing anything: a bad value changes nothing
            if "volume" in changes and not (isinstance(changes["volume"], int) and 0 <= changes["volume"] <= 100):
                raise ValueError("volume: 0-100")
            if "muted" in changes and not isinstance(changes["muted"], bool):
                raise ValueError("muted: true or false")
            if "playback" in changes and changes["playback"] not in STATES:
                raise ValueError(f"playback: one of {', '.join(STATES)}")
            if "errors" in changes and not (isinstance(changes["errors"], dict) and
                                            all(isinstance(v, int) for v in changes["errors"].values())):
                raise ValueError('errors: {"<action>": <UPnP error code>}')
            if "name" in changes and not isinstance(changes["name"], str):
                raise ValueError("name: a string")
            if "silent" in changes and not (isinstance(changes["silent"], list) and
                                            all(isinstance(a, str) for a in changes["silent"])):
                raise ValueError('silent: ["<action>", ...] or ["*"]')
            if "garbled" in changes and not (isinstance(changes["garbled"], dict) and
                                             all(v in GARBLED for v in changes["garbled"].values())):
                raise ValueError('garbled: {"<action>": "junk", "huge", "http503", "badstatus", "badversion" or "hangup"}')
            for k in ("volume", "muted", "playback", "name", "errors", "silent", "garbled"):
                if k in changes:
                    setattr(self, k, changes[k])
            if changes.get("clear"):
                self.actions, self.unknown = [], []

    # ---------- UPnP ----------

    def misbehaves(self, action):
        """How this action is answered when it isn't answered properly: "silent", one of
        GARBLED's kinds, or None."""
        with self.lock:
            if action in self.silent or "*" in self.silent:
                return "silent"
            return self.garbled.get(action)

    def act(self, service, action, args, agent):
        with self.lock:
            self.actions.append({"service": service, "action": action, "args": args, "agent": agent})
            if action in self.errors:
                raise UPnPError(self.errors[action])
            handler = getattr(self, f"{service}_{action}", None)
            if handler is None:
                self.unknown.append(f"{service}#{action}")
                raise UPnPError(401, "Invalid Action")
            # As a real one does: an action that takes an InstanceID refuses one missing or not 0
            if "InstanceID" in ACTIONS.get(service, {}).get(action, ([], []))[0] and args.get("InstanceID") != "0":
                raise UPnPError(402, "Invalid Args")
            return handler(args) or {}

    @staticmethod
    def master(args):
        if args.get("Channel") != "Master" or args.get("InstanceID") != "0":
            raise UPnPError(402, "Invalid Args")

    @staticmethod
    def int_arg(args, name, lo=None, hi=None):
        """An integer argument (in lo..hi, if given); one missing, not a number or out of range
        is refused (402), as a real speaker refuses it, not clamped."""
        try:
            n = int(args[name])
        except (KeyError, ValueError):
            raise UPnPError(402, "Invalid Args") from None
        if lo is not None and not lo <= n <= hi:
            raise UPnPError(402, "Invalid Args")
        return n

    def RenderingControl_GetVolume(self, args):
        self.master(args)
        return {"CurrentVolume": self.volume}

    def RenderingControl_SetVolume(self, args):
        self.master(args)
        self.volume = self.int_arg(args, "DesiredVolume", 0, 100)

    def RenderingControl_SetRelativeVolume(self, args):
        self.master(args)
        self.volume = max(0, min(100, self.volume + self.int_arg(args, "Adjustment")))
        return {"NewVolume": self.volume}

    def RenderingControl_GetMute(self, args):
        self.master(args)
        return {"CurrentMute": int(self.muted)}

    def RenderingControl_SetMute(self, args):
        self.master(args)
        if args.get("DesiredMute") not in ("0", "1"):
            raise UPnPError(402, "Invalid Args")
        self.muted = args["DesiredMute"] == "1"

    def AVTransport_Play(self, args):
        self.playback = "PLAYING"

    def AVTransport_Pause(self, args):
        if self.playback != "PLAYING":
            raise UPnPError(701, "Transition not available")
        self.playback = "PAUSED_PLAYBACK"

    def AVTransport_Stop(self, args):
        self.playback = "STOPPED"

    def AVTransport_GetTransportInfo(self, args):
        return {"CurrentTransportState": self.playback, "CurrentTransportStatus": "OK", "CurrentSpeed": "1"}

    def AVTransport_GetPositionInfo(self, args):
        t = TRACK
        meta = ('<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" '
                'xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" '
                'xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" '
                'xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">'
                f'<item id="-1" parentID="-1" restricted="true"><res protocolInfo="x-file-cifs:*:audio/flac:*" '
                f'duration="{t["duration"]}">{escape(t["uri"])}</res><upnp:class>object.item.audioItem.musicTrack'
                f'</upnp:class><dc:title>{escape(t["title"])}</dc:title><dc:creator>{escape(t["artist"])}</dc:creator>'
                f'<upnp:album>{escape(t["album"])}</upnp:album></item></DIDL-Lite>')
        return {"Track": 1, "TrackDuration": t["duration"], "TrackMetaData": meta, "TrackURI": t["uri"],
                "RelTime": "0:00:42", "AbsTime": "NOT_IMPLEMENTED", "RelCount": 2147483647, "AbsCount": 2147483647}

    def AVTransport_GetMediaInfo(self, args):
        return {"NrTracks": 1, "MediaDuration": "NOT_IMPLEMENTED", "CurrentURI": "x-rincon-queue:" + self.uid + "#0",
                "CurrentURIMetaData": "", "NextURI": "", "NextURIMetaData": "", "PlayMedium": "NETWORK",
                "RecordMedium": "NOT_IMPLEMENTED", "WriteStatus": "NOT_IMPLEMENTED"}

    def zone_group_state(self):
        member = (f'<ZoneGroupMember UUID="{self.uid}" Location="http://{self.host}:{self.port}/xml/device_description.xml" '
                  f'ZoneName={quoteattr(self.name)} Icon="" Configuration="1" SoftwareVersion="80.1-55014" '
                  f'SWGen="2" MinCompatibleVersion="79.0-00000" LegacyCompatibleVersion="58.0-00000" '
                  f'BootSeq="42" TVConfigurationError="0" HdmiCecAvailable="0" WirelessMode="0" '
                  f'WirelessLeafOnly="0" ChannelFreq="2412" BehindWifiExtender="0" WifiEnabled="1" '
                  f'EthLink="1" Orientation="0" RoomCalibrationState="4" SecureRegState="3" '
                  f'VoiceConfigState="0" MicEnabled="0" AirPlayEnabled="0" IdleState="0" '
                  f'MoreInfo="" SSLPort="1443" HHSSLPort="1843"/>')
        return (f'<ZoneGroupState><ZoneGroups><ZoneGroup Coordinator="{self.uid}" ID="{self.uid}:1">'
                f'{member}</ZoneGroup></ZoneGroups><VanishedDevices></VanishedDevices></ZoneGroupState>')

    def ZoneGroupTopology_GetZoneGroupState(self, args):
        return {"ZoneGroupState": self.zone_group_state()}

    def ZoneGroupTopology_GetZoneGroupAttributes(self, args):
        return {"CurrentZoneGroupName": self.name, "CurrentZoneGroupID": f"{self.uid}:1",
                "CurrentZonePlayerUUIDsInGroup": self.uid, "CurrentMuseHouseholdId": HOUSEHOLD + ".0"}

    def DeviceProperties_GetHouseholdID(self, args):
        return {"CurrentHouseholdID": HOUSEHOLD}

    def DeviceProperties_GetZoneAttributes(self, args):
        return {"CurrentZoneName": self.name, "CurrentIcon": "x-rincon-roomicon:living",
                "CurrentConfiguration": "1", "CurrentTargetRoomName": self.name}

    def DeviceProperties_GetZoneInfo(self, args):
        return {"SerialNumber": self.serial, "SoftwareVersion": "80.1-55014", "DisplaySoftwareVersion": "16.4",
                "HardwareVersion": "1.20.1.6-2.0", "IPAddress": self.host,
                "MACAddress": self.serial.split(":")[0].replace("-", ":"), "CopyrightInfo": "",
                "ExtraInfo": "", "HTAudioIn": "0", "Flags": "0"}

    def description(self):
        services = "".join(
            f"<service><serviceType>{urn}</serviceType><serviceId>urn:upnp-org:serviceId:{name}</serviceId>"
            f"<controlURL>{path}</controlURL><eventSubURL>{path.replace('Control', 'Event')}</eventSubURL>"
            f"<SCPDURL>/xml/{name}1.xml</SCPDURL></service>"
            for path, (name, urn) in SERVICES.items())
        return ('<?xml version="1.0" encoding="utf-8" ?>'
                '<root xmlns="urn:schemas-upnp-org:device-1-0"><specVersion><major>1</major><minor>0</minor></specVersion>'
                '<device><deviceType>urn:schemas-upnp-org:device:ZonePlayer:1</deviceType>'
                f'<friendlyName>{escape(self.host)} - Sonos One - {self.uid}</friendlyName>'
                '<manufacturer>Sonos, Inc.</manufacturer><manufacturerURL>http://www.sonos.com</manufacturerURL>'
                '<modelNumber>S18</modelNumber><modelDescription>Sonos One</modelDescription>'
                '<modelName>Sonos One</modelName><modelURL>http://www.sonos.com/products/zoneplayers/S18</modelURL>'
                '<softwareVersion>80.1-55014</softwareVersion><swGen>2</swGen><hardwareVersion>1.20.1.6-2.0</hardwareVersion>'
                f'<serialNum>{self.serial}</serialNum><MACAddress>{self.serial.split(":")[0].replace("-", ":")}</MACAddress>'
                f'<UDN>uuid:{self.uid}</UDN><iconList><icon><id>0</id><mimetype>image/png</mimetype><width>48</width>'
                '<height>48</height><depth>24</depth><url>/img/icon-S18.png</url></icon></iconList>'
                '<minCompatibleVersion>79.0-00000</minCompatibleVersion><displayVersion>16.4</displayVersion>'
                f'<roomName>{escape(self.name)}</roomName><displayName>One</displayName>'
                f'<serviceList>{services}</serviceList></device></root>')


def scpd(service):
    """The service's description: its actions and their arguments, every one a string."""
    def args(names, direction):
        return "".join(f"<argument><name>{n}</name><direction>{direction}</direction>"
                       f"<relatedStateVariable>A_ARG_TYPE_{n}</relatedStateVariable></argument>" for n in names)
    actions = ACTIONS[service]
    names = sorted({n for i, o in actions.values() for n in i + o})
    return ('<?xml version="1.0" encoding="utf-8" ?><scpd xmlns="urn:schemas-upnp-org:service-1-0">'
            '<specVersion><major>1</major><minor>0</minor></specVersion><actionList>'
            + "".join(f"<action><name>{a}</name><argumentList>{args(i, 'in')}{args(o, 'out')}</argumentList></action>"
                      for a, (i, o) in actions.items())
            + '</actionList><serviceStateTable>'
            + "".join(f'<stateVariable sendEvents="no"><name>A_ARG_TYPE_{n}</name><dataType>string</dataType>'
                      '</stateVariable>' for n in names)
            + '</serviceStateTable></scpd>')


def envelope(inner):
    return ('<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
            f's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>{inner}</s:Body></s:Envelope>').encode()


class Handler(BaseHTTPRequestHandler):
    sonos = None   # set on the subclass main() makes
    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def reply(self, code, body, ctype='text/xml; charset="utf-8"'):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Server", SERVER)
        self.end_headers()
        self.wfile.write(body)

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(n) if n else b""

    def do_GET(self):
        if self.path == "/_sim/state":
            return self.reply(200, json.dumps(self.sonos.state()).encode(), "application/json")
        if self.path == "/xml/device_description.xml":
            return self.reply(200, self.sonos.description().encode())
        m = re.fullmatch(r"/xml/(\w+)1\.xml", self.path)
        if m and m[1] in ACTIONS:
            return self.reply(200, scpd(m[1]).encode())
        self.reply(404, b"")

    def do_POST(self):
        data = self.body()
        if self.path == "/_sim/set":
            try:
                changes = json.loads(data or b"null")
                if not isinstance(changes, dict):
                    raise ValueError("send a JSON object")
                self.sonos.set(changes)
            except ValueError as e:
                return self.reply(400, json.dumps({"error": str(e)}).encode(), "application/json")
            return self.reply(200, json.dumps(self.sonos.state()).encode(), "application/json")
        svc = SERVICES.get(self.path)
        m = re.fullmatch(r'"?([^#"]+)#(\w+)"?', (self.headers.get("SOAPACTION") or "").strip())
        if not svc or not m or m[1] != svc[1]:
            return self.reply(404 if not svc else 500, b"")
        text = data.decode(errors="replace")
        body = re.search(rf"<(?:\w+:)?{m[2]}\b[^>]*>(.*)</(?:\w+:)?{m[2]}>", text, re.S)
        args = dict(re.findall(r"<(\w+)>([^<]*)</\1>", body[1] if body else ""))
        odd = self.sonos.misbehaves(m[2])
        if odd:
            with self.sonos.lock:
                self.sonos.actions.append({"service": svc[0], "action": m[2], "args": args,
                                           "agent": self.headers.get("User-Agent", "")})
            if odd == "silent":
                time.sleep(30)   # longer than any client waits: it gives up first
                return
            if odd in ("badstatus", "badversion", "hangup"):
                self.close_connection = True
                self.wfile.write(GARBLED[odd])
                return
            if odd == "http503":
                return self.reply(503, GARBLED[odd], "text/plain")
            return self.reply(200, GARBLED[odd])
        try:
            out = self.sonos.act(svc[0], m[2], args, self.headers.get("User-Agent", ""))
        except UPnPError as e:
            fault = ('<s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail>'
                     '<UPnPError xmlns="urn:schemas-upnp-org:control-1-0">'
                     f'<errorCode>{e.code}</errorCode></UPnPError></detail></s:Fault>')
            return self.reply(500, envelope(fault))
        inner = "".join(f"<{k}>{escape(str(v))}</{k}>" for k, v in out.items())
        self.reply(200, envelope(f'<u:{m[2]}Response xmlns:u="{svc[1]}">{inner}</u:{m[2]}Response>'))


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--host", default="127.0.0.1", help="the address to serve on (default 127.0.0.1)")
    ap.add_argument("--port", type=int, default=1400, help="the UPnP port (default 1400, Sonos's; 0 picks one)")
    ap.add_argument("--name", default="Den", help="the room name")
    ap.add_argument("--volume", type=int, default=25, help="the volume it starts at")
    args = ap.parse_args()
    httpd = ThreadingHTTPServer((args.host, args.port), Handler)
    httpd.daemon_threads = True
    port = httpd.server_address[1]
    Handler.sonos = Sonos(args.host, port, args.name, args.volume)
    signal.signal(signal.SIGTERM, lambda *a: threading.Thread(target=httpd.shutdown, daemon=True).start())
    print(f"Sonos simulator on {args.host}:{port} ({args.name}); state on :{port}/_sim/state", flush=True)
    try:
        httpd.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        httpd.server_close()


if __name__ == "__main__":
    sys.exit(main())
