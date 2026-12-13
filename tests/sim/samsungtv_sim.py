#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["aiohttp>=3.9"]
# ///
"""A simulated Samsung Tizen TV (2016+): the server side of its remote control API, for
testing samsungtv.

  samsungtv_sim.py [--host 127.0.0.1] [--join ADDR] [--mac MAC] [--pairing accept|deny|timeout]
                   [--no-token]

It serves what Samsung's SmartThings remote and samsungtvws talk to:
- the remote control WebSocket, /api/v2/channels/samsung.remote.control, on 8001 (ws)
  and 8002 (wss, self-signed): ms.channel.connect with a token for a new client once
  the prompt on the TV is accepted (ms.channel.unauthorized when it's refused); remote
  keys (ms.remote.control, SendRemoteKey), text (SendInputString), and ms.channel.emit's
  ed.installedApp.get and ed.apps.launch;
- the REST API on the same ports: GET /api/v2/ (the device info, with PowerState and
  wifiMac) and GET/POST/DELETE /api/v2/applications/<id> (status, launch, close);
- a DLNA MediaRenderer on 9197 with RenderingControl (volume and mute go through it, as
  on real Samsung TVs) and AVTransport (what `beam cast` plays videos through; told to play
  one, it fetches all of it, as a TV does: simcommon.AVTransport, its log in the state's
  "dlna"), and SSDP answers for it and RemoteControlReceiver;
- standby and Wake-on-LAN: KEY_POWER puts it in standby (REST still answers, with
  PowerState "standby"; the WebSocket and DLNA don't) until a magic packet for --mac.
And for tests, on 9197: GET /_sim/state and POST /_sim/set (see simcommon.py). Besides
power, volume, muted, app, list_apps, pairing, forget, refuse and clear, /_sim/set takes the
ways a TV goes wrong:
- "pairing": "timeout": nobody answers the prompt, and the TV says ms.channel.timeOut;
- "issue_token": false (--no-token): an older TV that lets a client in once the prompt is
  accepted but issues no token; it remembers the client by name, so it asks only once;
- "refusal": {"event": ..., ...}: what the TV says instead of letting a client in, as sent
  ("": as usual), "reason": "...": the remote channel's handshake is refused with 403 and
  this reason, "fault": "...": DLNA volume requests fail, saying this: for a TV that repeats
  the token it was sent in any of them;
- "next_token": "12345678": the token the next pairing gets, so a test can look for it;
- "garbled": "text" or "no_device": the REST device info is not JSON, or JSON without a
  "device" (null: answers normally again);
- "silent": ["ws", "rest"]: the remote control WebSocket takes the connection and never
  says anything; the REST device info never answers;
- "list_apps": false or "error": a TV that won't list its apps says nothing, or ms.error;
- "apps": [[appId, name, app_type], ...]: the apps it has (null: the usual five);
- "noise": true: before its app list, a frame that isn't JSON and an unrelated event;
- "eden_update": false: no ed.edenTV.update straight after ms.channel.connect. A real TV
  sends one; samsungtvws takes it for the answer to the next request it makes (its app list,
  which then comes back empty), so a test of a listed app list turns it off.
The state records what a client did: keys (with key_times, seconds since the simulator
started, for the gap between presses), launches, app_probes (each REST status request for
an app), app_list_asks (each ed.installedApp.get), clients (the name each connection gave),
and prompts.

The message shapes follow samsungtvws (github.com/xchwarze/samsung-tv-ws-api), the client
library samsungtv uses, and the captured responses in its tests. This tests Beam's side
of the protocol; it isn't Samsung's firmware.
"""
import argparse
import asyncio
import base64
import json
import re
import secrets
import ssl
import sys
import time
import uuid
from pathlib import Path
from xml.sax.saxutils import escape

from aiohttp import WSMsgType, web

sys.path.insert(0, str(Path(__file__).resolve().parent))
from simcommon import AVT, AVTransport, add_sim_routes, make_cert, start_ssdp, start_wol, until_stopped  # noqa: E402

DMR_PORT = 9197
RC = "urn:schemas-upnp-org:service:RenderingControl:1"
CM = "urn:schemas-upnp-org:service:ConnectionManager:1"
APPS = [  # appId, name, app_type (2: a web app that takes DEEP_LINK, 4: native)
    ("111299001912", "YouTube", 2), ("3201907018807", "Netflix", 2), ("3201910019365", "Prime Video", 2),
    ("3201512006963", "Plex", 2), ("org.tizen.browser", "Internet", 4),
]


class SamsungTV:
    def __init__(self, args):
        self.host, self.mac, self.pairing = args.host, args.mac, args.pairing
        self.name, self.model = args.name, args.model
        self.udn = f"uuid:{uuid.uuid5(uuid.NAMESPACE_URL, 'samsung-' + self.host)}"
        self.power = "on"               # on | standby
        self.volume, self.muted = 15, False
        self.app = ""                   # the app on screen, "" for TV
        self.source = "TV"
        self.tokens = set()
        self.keys, self.launches, self.texts, self.clients = [], [], [], []
        self.prompts = 0
        self.issue_token = not args.no_token   # older TVs let a client in without a token
        self.allowed = set()            # the names a TV that issues no token has let in
        self.next_token = ""            # the token the next pairing gets ("": a random one)
        self.garbled = None             # "text" | "no_device": the REST device info isn't one
        self.refusal = self.reason = self.fault = ""   # what it says instead of doing as asked
        self.silent = []                # "ws", "rest": takes the request and never answers
        self.eden_update = True         # ed.edenTV.update right after the connect, as TVs send
        self.key_times, self.app_probes = [], []
        self.app_list_asks = 0
        self.noise = False
        self.apps = APPS                # what it has: (appId, name, app_type)
        self.started = time.monotonic()
        self.list_apps = True           # newer firmware often won't list its apps
        self.sockets = set()
        self.ssdp = None
        self.cert = make_cert(self.host)
        self.avt = AVTransport(self.host)  # the DLNA player videos are cast to

    def state(self):
        return {"power": self.power, "volume": self.volume, "muted": self.muted, "app": self.app,
                "source": self.source, "keys": self.keys, "launches": self.launches, "texts": self.texts,
                "clients": self.clients, "paired": len(self.tokens), "prompts": self.prompts,
                "pairing": self.pairing, "list_apps": self.list_apps, "mac": self.mac, "dlna": self.avt.state(),
                "issue_token": self.issue_token, "garbled": self.garbled, "silent": self.silent,
                "eden_update": self.eden_update,
                "key_times": self.key_times, "app_probes": self.app_probes, "app_list_asks": self.app_list_asks,
                "noise": self.noise}

    async def set(self, changes):
        if changes.get("pairing", "accept") not in ("accept", "deny", "timeout"):
            raise ValueError("pairing is accept, deny or timeout")
        if changes.get("list_apps", True) not in (True, False, "error"):
            raise ValueError("list_apps is true, false or error")
        if changes.get("garbled") not in (None, "text", "no_device"):
            raise ValueError("garbled is null, text or no_device")
        silent = changes.get("silent", [])
        if not isinstance(silent, list) or not set(silent) <= {"ws", "rest"}:
            raise ValueError("silent is a list of ws and rest")
        if "apps" in changes:
            self.apps = APPS if changes["apps"] is None else [tuple(a) for a in changes["apps"]]
        for k in ("pairing", "volume", "muted", "app", "list_apps", "issue_token", "next_token", "garbled", "silent",
                  "eden_update", "noise", "refusal", "reason", "fault"):
            if k in changes:
                setattr(self, k, changes[k])
        if changes.get("power") == "standby":
            await self.standby()
        elif changes.get("power") == "on":
            self.wake()
        if changes.get("forget"):
            self.tokens.clear()
            self.allowed.clear()
        if "refuse" in changes:  # the DLNA player refuses every video
            self.avt.refuse = bool(changes["refuse"])
        if changes.get("clear"):
            self.keys, self.launches, self.texts, self.clients = [], [], [], []
            self.key_times, self.app_probes = [], []
            self.prompts = self.app_list_asks = 0
            self.avt.clear()

    async def standby(self):
        self.power = "standby"
        self.ssdp.enabled = False
        for ws in list(self.sockets):
            await ws.close()

    def wake(self):
        self.power = "on"
        self.ssdp.enabled = True

    # ----- REST -----

    def device_info(self):
        d = {"FrameTVSupport": "false", "GamePadSupport": "true", "ImeSyncedSupport": "true", "Language": "en_US",
             "OS": "Tizen", "PowerState": self.power, "TokenAuthSupport": "true", "VoiceSupport": "true",
             "WallScreenRatio": "0", "WallService": "false", "countryCode": "US", "description": "Samsung DTV RCR",
             "developerIP": "0.0.0.0", "developerMode": "0", "duid": self.udn, "firmwareVersion": "Unknown",
             "id": self.udn, "ip": self.host, "model": "21_PONTUSM_UHD", "modelName": self.model, "name": self.name,
             "networkType": "wired", "resolution": "3840x2160", "smartHubAgreement": "true",
             "type": "Samsung SmartTV", "udn": self.udn, "wifiMac": self.mac}
        return {"device": d, "id": self.udn, "isSupport": json.dumps({"DMP_DRM_PLAYREADY": "false", "remote_available": "true",
                                                                     "remote_fourDirections": "true", "remote_touchPad": "true"}),
                "name": self.name, "remote": "1.0", "type": "Samsung SmartTV",
                "uri": f"http://{self.host}:8001/api/v2/", "version": "2.0.25"}

    async def rest_info(self, request):
        if "rest" in self.silent:
            await asyncio.sleep(3600)   # the client gives up first
        if self.garbled == "text":
            return web.Response(text="<html><body>Service Unavailable</body></html>", content_type="text/html")
        if self.garbled == "no_device":
            return web.json_response({k: v for k, v in self.device_info().items() if k != "device"})
        return web.json_response(self.device_info())

    async def rest_app(self, request):
        if self.power != "on":
            raise web.HTTPServiceUnavailable()
        app_id = request.match_info["app_id"]
        if request.method == "GET":
            self.app_probes.append(app_id)
        app = next((a for a in self.apps if a[0] == app_id), None)
        if not app:
            return web.json_response({"code": 404, "message": "Not found error.", "status": 404}, status=404)
        if request.method == "POST":
            self.launches.append({"appId": app_id, "via": "rest"})
            self.app = app_id
            return web.json_response(True)
        if request.method == "DELETE":
            if self.app == app_id:
                self.app = ""
            return web.json_response(True)
        return web.json_response({"id": app_id, "name": app[1], "running": self.app == app_id,
                                  "version": "1.0.0", "visible": self.app == app_id})

    # ----- the remote control WebSocket -----

    async def channel(self, request):
        if request.match_info["name"] != "samsung.remote.control":
            raise web.HTTPNotFound()
        if self.power != "on":
            raise web.HTTPServiceUnavailable()  # in standby only REST answers
        if self.reason:
            return web.Response(status=403, reason=self.reason)
        ws = web.WebSocketResponse()
        await ws.prepare(request)
        try:
            name = base64.b64decode(request.query.get("name", "")).decode(errors="replace")
        except ValueError:
            name = ""
        token = request.query.get("token", "")
        self.sockets.add(ws)
        try:
            if self.refusal:
                await ws.send_json(self.refusal)
                await ws.close()
                return ws
            if "ws" in self.silent:   # takes the connection, then says nothing until the client gives up
                async for _ in ws:
                    pass
                return ws
            client = {"attributes": {"name": request.query.get("name", "")}, "connectTime": 0,
                      "deviceName": request.query.get("name", ""), "id": secrets.token_hex(8), "isHost": False}
            if token and token in self.tokens or not self.issue_token and name in self.allowed:
                await ws.send_json({"data": {"clients": [client], "id": client["id"]},
                                    "event": "ms.channel.connect", "from": "host"})
            else:
                self.prompts += 1  # the TV shows "Allow <name> to connect?"
                await asyncio.sleep(0.3)
                if self.pairing != "accept":
                    event = "ms.channel.timeOut" if self.pairing == "timeout" else "ms.channel.unauthorized"
                    await ws.send_json({"event": event, "from": "host"})
                    await ws.close()
                    return ws
                data = {"clients": [client], "id": client["id"]}
                if self.issue_token:
                    token = self.next_token or str(secrets.randbelow(90_000_000) + 10_000_000)
                    self.next_token = ""
                    self.tokens.add(token)
                    data["token"] = token
                else:
                    self.allowed.add(name)
                await ws.send_json({"data": data, "event": "ms.channel.connect", "from": "host"})
            self.clients.append(name)
            if self.eden_update:
                await ws.send_json({"data": {"update_type": "ed.edenApp.update"}, "event": "ed.edenTV.update"})
            async for msg in ws:
                if msg.type == WSMsgType.TEXT:
                    await self.command(ws, msg.data)
        finally:
            self.sockets.discard(ws)
        return ws

    async def command(self, ws, raw):
        try:
            req = json.loads(raw)
            method, params = req["method"], req.get("params") or {}
        except (ValueError, KeyError, TypeError):
            return await ws.send_json({"event": "ms.error", "data": {"message": "unrecognized method value"}})
        if method == "ms.remote.control":
            kind = params.get("TypeOfRemote")
            if kind == "SendRemoteKey":
                if params.get("Cmd") in ("Click", "Press"):
                    await self.key(params.get("DataOfCmd", ""))
            elif kind == "SendInputString":
                self.texts.append(base64.b64decode(params.get("Cmd", "")).decode(errors="replace"))
            return None
        if method == "ms.channel.emit":
            event = params.get("event")
            if event == "ed.installedApp.get":
                self.app_list_asks += 1
                if self.list_apps == "error":
                    return await ws.send_json({"event": "ms.error", "data": {"message": "unrecognized method value"}})
                if not self.list_apps:
                    return None  # many 2020+ TVs don't answer this
                if self.noise:
                    await ws.send_str("not json")
                    await ws.send_json({"data": {"update_type": "ed.edenApp.update"}, "event": "ed.edenTV.update"})
                return await ws.send_json({"data": {"data": [
                    {"appId": a, "app_type": t, "icon": f"/opt/share/webappservice/apps_icon/FirstScreen/{a}/250x250.png",
                     "is_lock": 0, "name": n} for a, n, t in self.apps]}, "event": "ed.installedApp.get", "from": "host"})
            if event == "ed.apps.launch":
                data = params.get("data") or {}
                self.launches.append({"appId": data.get("appId"), "action_type": data.get("action_type"),
                                      "metaTag": data.get("metaTag")})
                self.app = data.get("appId", "")
                return await ws.send_json({"data": 200, "event": "ed.apps.launch", "from": "host"})
            return None
        return await ws.send_json({"event": "ms.error", "data": {"message": f"unrecognized method value : {method}"}})

    async def key(self, key):
        self.keys.append(key)
        self.key_times.append(round(time.monotonic() - self.started, 4))
        if key == "KEY_VOLUP":
            self.volume = min(100, self.volume + 1)
        elif key == "KEY_VOLDOWN":
            self.volume = max(0, self.volume - 1)
        elif key == "KEY_MUTE":
            self.muted = not self.muted
        elif key == "KEY_HOME":
            self.app = ""
        elif m := re.fullmatch(r"KEY_HDMI(\d)?", key):
            self.source = f"HDMI{m.group(1) or ''}"
        elif key == "KEY_POWER":
            asyncio.get_running_loop().create_task(self.standby())

    # ----- DLNA: RenderingControl -----

    async def dmr(self, request):
        if self.power != "on":
            raise web.HTTPServiceUnavailable()
        xml = f"""<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0" xmlns:dlna="urn:schemas-dlna-org:device-1-0" xmlns:sec="http://www.sec.co.kr/dlna">
<specVersion><major>1</major><minor>0</minor></specVersion>
<device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
<friendlyName>{escape(self.name)}</friendlyName><manufacturer>Samsung Electronics</manufacturer>
<modelName>{escape(self.model)}</modelName><modelDescription>Samsung TV DMR</modelDescription><UDN>{self.udn}</UDN>
<serviceList>
<service><serviceType>{RC}</serviceType><serviceId>urn:upnp-org:serviceId:RenderingControl</serviceId>
<SCPDURL>RenderingControl_1.xml</SCPDURL><controlURL>/upnp/control/RenderingControl1</controlURL><eventSubURL>/upnp/event/RenderingControl1</eventSubURL></service>
<service><serviceType>{AVT}</serviceType><serviceId>urn:upnp-org:serviceId:AVTransport</serviceId>
<SCPDURL>AVTransport_1.xml</SCPDURL><controlURL>/upnp/control/AVTransport1</controlURL><eventSubURL>/upnp/event/AVTransport1</eventSubURL></service>
<service><serviceType>{CM}</serviceType><serviceId>urn:upnp-org:serviceId:ConnectionManager</serviceId>
<SCPDURL>ConnectionManager_1.xml</SCPDURL><controlURL>/upnp/control/ConnectionManager1</controlURL><eventSubURL>/upnp/event/ConnectionManager1</eventSubURL></service>
</serviceList></device></root>"""
        return web.Response(text=xml, content_type="text/xml")

    async def rendering_control(self, request):
        if self.power != "on":
            raise web.HTTPServiceUnavailable()
        action = request.headers.get("SOAPAction", "").strip('"').rsplit("#", 1)[-1]
        body = await request.text()

        def arg(name):
            m = re.search(rf"<{name}>([^<]*)</{name}>", body)
            return m.group(1) if m else ""

        out = ""
        if self.fault:
            return web.Response(status=500, text=envelope(f"<s:Fault>{escape(self.fault)}</s:Fault>"), content_type="text/xml")
        if action == "GetVolume":
            out = f"<CurrentVolume>{self.volume}</CurrentVolume>"
        elif action == "SetVolume" and arg("DesiredVolume").isdigit():
            self.volume = max(0, min(100, int(arg("DesiredVolume"))))
        elif action == "GetMute":
            out = f"<CurrentMute>{int(self.muted)}</CurrentMute>"
        elif action == "SetMute" and arg("DesiredMute") in ("0", "1", "true", "false"):
            self.muted = arg("DesiredMute") in ("1", "true")
        else:
            fault = ('<s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail>'
                     '<UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>401</errorCode>'
                     '<errorDescription>Invalid Action</errorDescription></UPnPError></detail></s:Fault>')
            return web.Response(status=500, text=envelope(fault), content_type="text/xml")
        return web.Response(text=envelope(f'<u:{action}Response xmlns:u="{RC}">{out}</u:{action}Response>'),
                            content_type="text/xml", headers={"EXT": ""})


    async def av_transport(self, request):
        if self.power != "on":
            raise web.HTTPServiceUnavailable()
        action = request.headers.get("SOAPAction", "").strip('"').rsplit("#", 1)[-1]
        status, text = self.avt.soap(action, await request.text())
        return web.Response(status=status, text=text, content_type="text/xml", headers={"EXT": ""})


def envelope(body):
    return ('<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
            f's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>{body}</s:Body></s:Envelope>')


async def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--host", default="127.0.0.1", help="the address to serve on (default 127.0.0.1)")
    ap.add_argument("--join", help="the interface address to hear SSDP multicast on")
    ap.add_argument("--mac", default="02:00:00:00:00:30", help="the MAC Wake-on-LAN wakes (the device info's wifiMac)")
    ap.add_argument("--wol", action="store_true",
                    help="listen for Wake-on-LAN on UDP 9 and 7 on every address (tv-emulator's network only)")
    ap.add_argument("--pairing", choices=("accept", "deny", "timeout"), default="accept",
                    help="what the person at the TV does with the 'Allow?' prompt (timeout: nothing)")
    ap.add_argument("--no-token", action="store_true",
                    help="an older TV: it lets a client in once the prompt is accepted, but issues no token")
    ap.add_argument("--name", default="[TV] Samsung Q60 Series (55)")
    ap.add_argument("--model", default="QE55Q60AAUXXU")
    args = ap.parse_args()
    tv = SamsungTV(args)

    app = web.Application()
    app.router.add_get("/api/v2/", tv.rest_info)
    app.router.add_route("*", "/api/v2/applications/{app_id}", tv.rest_app)
    app.router.add_get("/api/v2/channels/{name}", tv.channel)
    runner = web.AppRunner(app)
    await runner.setup()
    ctx = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH)
    ctx.load_cert_chain(*tv.cert)
    await web.TCPSite(runner, args.host, 8001).start()
    await web.TCPSite(runner, args.host, 8002, ssl_context=ctx).start()

    dmr = web.Application()
    dmr.router.add_get("/dmr", tv.dmr)
    dmr.router.add_post("/upnp/control/RenderingControl1", tv.rendering_control)
    dmr.router.add_post("/upnp/control/AVTransport1", tv.av_transport)
    add_sim_routes(dmr, tv, web)
    dmr_runner = web.AppRunner(dmr)
    await dmr_runner.setup()
    await web.TCPSite(dmr_runner, args.host, DMR_PORT).start()

    location = f"http://{args.host}:{DMR_PORT}/dmr"
    tv.ssdp = await start_ssdp(args.host, args.join, [
        ("urn:schemas-upnp-org:device:MediaRenderer:1", location, tv.udn),
        (RC, location, tv.udn), (AVT, location, tv.udn), (CM, location, tv.udn),
        ("urn:samsung.com:device:RemoteControlReceiver:1", location, tv.udn),
    ], "SHP, UPnP/1.0, Samsung UPnP SDK/1.0")
    if args.wol:
        await start_wol(args.mac, tv.wake)
    print(f"Samsung Tizen simulator on {args.host}: remote API 8001/8002, DLNA {DMR_PORT}, SSDP; "
          f"state on :{DMR_PORT}/_sim/state", flush=True)
    await until_stopped()


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        pass
