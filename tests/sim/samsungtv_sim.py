#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["aiohttp>=3.9"]
# ///
"""A simulated Samsung Tizen TV (2016+): the server side of its remote control API, for
testing samsungtv.

  samsungtv_sim.py [--host 127.0.0.1] [--join ADDR] [--mac MAC] [--pairing accept|deny]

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
And for tests, on 9197: GET /_sim/state and POST /_sim/set (see simcommon.py).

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
        self.list_apps = True           # newer firmware often won't list its apps
        self.sockets = set()
        self.ssdp = None
        self.cert = make_cert(self.host)
        self.avt = AVTransport(self.host)  # the DLNA player videos are cast to

    def state(self):
        return {"power": self.power, "volume": self.volume, "muted": self.muted, "app": self.app,
                "source": self.source, "keys": self.keys, "launches": self.launches, "texts": self.texts,
                "clients": self.clients, "paired": len(self.tokens), "prompts": self.prompts,
                "pairing": self.pairing, "list_apps": self.list_apps, "mac": self.mac, "dlna": self.avt.state()}

    async def set(self, changes):
        for k in ("pairing", "volume", "muted", "app", "list_apps"):
            if k in changes:
                setattr(self, k, changes[k])
        if changes.get("power") == "standby":
            await self.standby()
        elif changes.get("power") == "on":
            self.wake()
        if changes.get("forget"):
            self.tokens.clear()
        if "refuse" in changes:  # the DLNA player refuses every video
            self.avt.refuse = bool(changes["refuse"])
        if changes.get("clear"):
            self.keys, self.launches, self.texts, self.clients = [], [], [], []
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
        return web.json_response(self.device_info())

    async def rest_app(self, request):
        if self.power != "on":
            raise web.HTTPServiceUnavailable()
        app_id = request.match_info["app_id"]
        app = next((a for a in APPS if a[0] == app_id), None)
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
        ws = web.WebSocketResponse()
        await ws.prepare(request)
        try:
            name = base64.b64decode(request.query.get("name", "")).decode(errors="replace")
        except ValueError:
            name = ""
        token = request.query.get("token", "")
        self.sockets.add(ws)
        try:
            client = {"attributes": {"name": request.query.get("name", "")}, "connectTime": 0,
                      "deviceName": request.query.get("name", ""), "id": secrets.token_hex(8), "isHost": False}
            if token and token in self.tokens:
                await ws.send_json({"data": {"clients": [client], "id": client["id"]},
                                    "event": "ms.channel.connect", "from": "host"})
            else:
                self.prompts += 1  # the TV shows "Allow <name> to connect?"
                await asyncio.sleep(0.3)
                if self.pairing != "accept":
                    await ws.send_json({"event": "ms.channel.unauthorized", "from": "host"})
                    await ws.close()
                    return ws
                token = str(secrets.randbelow(90_000_000) + 10_000_000)
                self.tokens.add(token)
                await ws.send_json({"data": {"clients": [client], "id": client["id"], "token": token},
                                    "event": "ms.channel.connect", "from": "host"})
            self.clients.append(name)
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
                if not self.list_apps:
                    return None  # many 2020+ TVs don't answer this
                return await ws.send_json({"data": {"data": [
                    {"appId": a, "app_type": t, "icon": f"/opt/share/webappservice/apps_icon/FirstScreen/{a}/250x250.png",
                     "is_lock": 0, "name": n} for a, n, t in APPS]}, "event": "ed.installedApp.get", "from": "host"})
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
    ap.add_argument("--pairing", choices=("accept", "deny"), default="accept",
                    help="what the person at the TV does with the 'Allow?' prompt")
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
