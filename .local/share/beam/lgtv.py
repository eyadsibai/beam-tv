#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["websockets>=13,<18", "pillow>=10,<14"]
# ///
"""lgtv — control the LG webOS TV from this machine.

  lgtv status                 power state, foreground app, volume
  lgtv on | off               power on (Wake-on-LAN) / off
  lgtv screen off|on          blank the panel, keep sound (and back)
  lgtv vol [N|up|down]        show or set volume
  lgtv mute | unmute
  lgtv play|pause|stop|ff|rew media controls
  lgtv input [N|name]         list inputs, or switch (lgtv input 2 = HDMI 2)
  lgtv apps [--json]          list installed apps
  lgtv app <name|id> [--params JSON]
                              launch an app (e.g. lgtv app shahid); --params passes
                              launch parameters (an app that's already open may ignore them)
  lgtv close [--home] <name|id>
                              close an app. When it was on screen and lgtv app, open or
                              youtube opened it over another app or input in the last 12
                              hours, the TV goes back to that one (best effort: when the
                              TV didn't say what was on, or won't reopen it, it stays at
                              Home); otherwise (or with --home) the TV does what it does
                              itself: Home for the app on screen, nothing visible for one
                              in the background
  lgtv foreground             print the id of the app on screen
  lgtv open <url>             open a URL in the TV browser
  lgtv youtube <url|id>       play a video in the YouTube app (as the phone's cast button does)
  lgtv ytsearch <query>       search YouTube; one JSON line per video (id, title, channel, ...)
                              open, youtube and ytsearch take --stdin instead: the link or search
                              on stdin's first line, kept out of the process list
  lgtv notify <message>       show a toast on the TV
  lgtv shot [file|-]          save a screenshot of the TV (PNG, or JPEG for a .jpg file; default
                              ~/Pictures/tv-<time>.png, - writes a PNG to stdout, e.g. lgtv shot - | wl-copy)
  lgtv peek [secs]            watch the TV's screen in a window (mpv), a new frame
                              every secs (default 1). Protected video (Netflix, live TV) is black
  lgtv key <KEY>...           press remote keys (UP DOWN LEFT RIGHT ENTER BACK HOME ...)
  lgtv type [--enter] <text>  type into the TV's on-screen keyboard (e.g. a search box)
  lgtv gridtype [--replace] <text>
                              type on Plex's, Prime Video's or Shahid's own letter grid;
                              --replace clears their search box first
  lgtv remote                 interactive remote in this terminal; typing goes to the
                              TV when its keyboard is open, c toggles a mouse pointer
  lgtv pipe                   one connection driven from stdin, for the bar widget:
                              key NAME · move DX DY · click · scroll DY · text STR ·
                              enter · del [N] · seek SECS · wake (screen back on); prints
                              {"keyboard": bool}, {"app", "grid"}, {"power"} and
                              {"playing"} as they change. Text goes to Plex's, Prime's
                              or Shahid's letter grid when one of them is on screen.
                              playing (and seek) is YouTube only: the video, its
                              length and where it is, each second it plays
  lgtv cast <file|url>...     play videos on the TV (the cast service, DLNA)
  lgtv devmode [renew|status|fetch|set <tok>|gui]
                              keep LG Developer Mode's 1000h timer alive (for Moonlight),
                              or open webOS Dev Manager (`gui`)
  lgtv pair                   (re)pair; accept the prompt on the TV
  lgtv host                   print the TV's address

Works on the current TV in ~/.config/beam/config (BEAM_TV=<name> picks another); its
pairing key is in ~/.config/beam/keys/. LGTV_HOST overrides the TV address.
LGTV_DEBUG=1 prints how long connecting, pairing and the command took, to stderr.
"""
import asyncio
import contextlib
import fcntl
import json
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request

sys.dont_write_bytecode = True
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))  # tvcommon, lggrid, ytlounge
import tvcommon  # noqa: E402
from lggrid import GRID_APPS, can_decode, grid_type, grid_units, press, tv_screenshot  # noqa: E402
from tvcommon import http, no_verify_ssl  # noqa: E402
from ytlounge import (  # noqa: E402
    YOUTUBE_APP, YT_STATES, YouTubeError, YouTubeLink, dial_youtube, play_video, youtube_title,
)

KEYFILE = tvcommon.tv_secret("lg", "client-key")         # each TV pairs on its own
DEVMODE_FILE = tvcommon.tv_secret("lg", "devmode-token")
MDNS_NAME = "LGwebOSTV.local"
HOME_APP = "com.webos.app.home"
PREVIOUS_FOR = 12 * 3600   # how long a "what was on before" record stays good
DEVMODE_CHECK = "https://developer.lge.com/secure/CheckDevModeSession.dev"
DEVMODE_RESET = "https://developer.lge.com/secure/ResetDevModeSession.dev"

PERMISSIONS = [
    "LAUNCH", "LAUNCH_WEBAPP", "APP_TO_APP", "CLOSE", "TEST_OPEN", "TEST_PROTECTED",
    "CONTROL_AUDIO", "CONTROL_DISPLAY", "CONTROL_INPUT_JOYSTICK", "CONTROL_INPUT_MEDIA_RECORDING",
    "CONTROL_INPUT_MEDIA_PLAYBACK", "CONTROL_INPUT_TV", "CONTROL_POWER", "CONTROL_TV_SCREEN",
    "CONTROL_TV_STANBY", "CONTROL_MOUSE_AND_KEYBOARD", "CONTROL_INPUT_TEXT",
    "READ_APP_STATUS", "READ_CURRENT_CHANNEL", "READ_INPUT_DEVICE_LIST", "READ_NETWORK_STATE",
    "READ_RUNNING_APPS", "READ_TV_CHANNEL_LIST", "READ_POWER_STATE", "READ_COUNTRY_INFO",
    "READ_SETTINGS", "READ_INSTALLED_APPS", "READ_LGE_SDX", "READ_NOTIFICATIONS",
    "READ_LGE_TV_INPUT_EVENTS", "READ_TV_CURRENT_TIME", "READ_UPDATE_INFO",
    "WRITE_NOTIFICATION_TOAST", "WRITE_NOTIFICATION_ALERT", "WRITE_SETTINGS",
    "SEARCH", "UPDATE_FROM_REMOTE_APP",
]


def die(msg):
    sys.exit(f"lgtv: {msg}")


def debug(msg):
    """A timing line on stderr, with LGTV_DEBUG=1 (to see which step stalls on a real TV)."""
    if os.environ.get("LGTV_DEBUG", "") not in ("", "0"):
        print(f"lgtv debug: {msg}", file=sys.stderr, flush=True)


async def open_ws(url, deadline=14.0, what="connect", **kw):
    """websockets.connect(url), with a second attempt racing the first if that one hasn't
    answered after 1.5 s (tvcommon.staggered_connect): the TV now and then drops a handshake,
    right after an app switch or a quick reconnect, and then answers the next one at once."""
    import websockets
    tls = no_verify_ssl() if url.startswith("wss") else None

    async def one(timeout):
        return await websockets.connect(url, ssl=tls, open_timeout=timeout, **kw)

    async def close(ws):
        await ws.close()

    info = {}
    ws = await tvcommon.staggered_connect(one, close, deadline=deadline, info=info)
    debug(f"{what} {info['secs']:.2f}s (attempt {info['won']} of {info['attempts']} won)")
    return ws


def load_conf():
    return tvcommon.tv_conf("lg")


def mdns_host():
    """LGwebOSTV.local's IPv4 address, or None: avahi-resolve where it's installed (Linux),
    else the system resolver, which answers .local names through Bonjour on macOS."""
    if shutil.which("avahi-resolve"):
        try:
            out = subprocess.run(["avahi-resolve", "-4", "-n", MDNS_NAME],
                                 capture_output=True, text=True, timeout=5, check=False).stdout.split()
        except (OSError, subprocess.TimeoutExpired):
            return None
        return out[1] if len(out) > 1 else None
    try:
        return socket.getaddrinfo(MDNS_NAME, 3001, socket.AF_INET)[0][4][0]
    except (OSError, IndexError):
        return None


def same_tv(host, mac):
    """Whether the TV at host has this MAC. Knocking on it first puts it in the ARP table."""
    try:
        socket.create_connection((host, 3001), timeout=0.7).close()
    except OSError:
        pass
    def digits(m):  # aa:bb:.., AA-BB-.. and aabb.. are the same MAC
        return re.sub(r"[^0-9a-f]", "", (m or "").lower())
    found = digits(tvcommon.mac_for(host))
    return bool(found) and found == digits(mac)


def host_overridden():
    """True when LGTV_HOST points this run at a TV other than the configured one."""
    return bool(os.environ.get("LGTV_HOST"))


def key_file():
    """The client key to pair with. An LGTV_HOST at another address than the configured
    TV's is another TV: it gets a key file of its own, named from the address, so pairing
    with it never overwrites the configured TV's key."""
    def own(addr):
        addr = re.sub(r"[^A-Za-z0-9.-]", "_", addr).strip(".") or "_"
        return KEYFILE.parent / f"override-{addr}.lg-client-key"
    override, saved = os.environ.get("LGTV_HOST", ""), load_conf().get("host")
    if override and override != saved:
        return own(override)
    # A TV paired through LGTV_HOST and set up since keeps that pairing. Moved, not copied,
    # so a key removed later (beam forget) isn't brought back from the old file.
    if saved and not KEYFILE.exists() and own(saved).exists():
        tvcommon.copy_private(own(saved), KEYFILE)   # keeps when the TV last took it
        own(saved).unlink(missing_ok=True)
    return KEYFILE


def tv_host():
    if host_overridden():
        return os.environ["LGTV_HOST"]
    # The TV set up last (beam setup / lgtv pair) comes first while it answers.
    conf = load_conf()
    saved, mac = conf.get("host"), conf.get("mac")
    if saved:
        try:
            socket.create_connection((saved, 3001), timeout=0.7).close()
            return saved
        except OSError:
            pass
    # mDNS covers it moving to a new address. With two LG TVs, LGwebOSTV.local may be
    # the other one: take it only if it's this TV, by its MAC. Otherwise keep the saved
    # address, which may just be in standby (lgtv on wakes it there).
    found = mdns_host()
    if found and (not saved or (mac and same_tv(found, mac))):
        return found
    if not saved:
        die(f"can't find the TV ({MDNS_NAME}); set LGTV_HOST")
    return saved


def remember(host):
    """Store the TV's address and MAC (for Wake-on-LAN) after a successful connection,
    unless LGTV_HOST is in use: that one run mustn't replace or add to the configured TV."""
    if host_overridden():
        return
    tvcommon.save_tv_conf("lg", host=host, mac=tvcommon.mac_for(host))



class TV:
    def __init__(self, host=None, force_pair=False):
        self.host = host or tv_host()
        self.force_pair = force_pair
        self.ws = None
        self.n = 0

    async def connect(self, deadline=14.0):
        self.ws = await open_ws(f"wss://{self.host}:3001", deadline=deadline, max_size=None)

    async def __aenter__(self):
        t0 = time.monotonic()
        try:
            await self.connect()
        except Exception as e:  # refused, timed out, or a handshake gone wrong twice
            debug(f"connect failed after {time.monotonic() - t0:.2f}s: {e!r}")
            die(f"TV at {self.host} not reachable ({e or type(e).__name__}). Is it on? Try: lgtv on")
        t1 = time.monotonic()
        await self._register()
        remember(self.host)
        self.times = (t0, t1, time.monotonic())
        return self

    async def __aexit__(self, *exc):
        await self.ws.close()
        t0, t1, t2 = self.times
        end = time.monotonic()
        debug(f"connect {t1 - t0:.2f}s, register {t2 - t1:.2f}s, command {end - t2:.2f}s, total {end - t0:.2f}s")

    async def _register(self, quiet=False):
        """Pair (or show the saved key). quiet: only with a saved key, and raise LookupError
        rather than prompt on the TV or exit."""
        payload = {"forcePairing": False, "pairingType": "PROMPT",
                   "manifest": {"manifestVersion": 1, "appVersion": "1.1", "permissions": PERMISSIONS}}
        keyfile = key_file()
        if keyfile.exists() and not self.force_pair:
            payload["client-key"] = keyfile.read_text().strip()
        elif quiet:
            raise LookupError("not paired")
        await self.ws.send(json.dumps({"type": "register", "id": "register", "payload": payload}))
        while True:
            try:
                msg = json.loads(await asyncio.wait_for(self.ws.recv(), 120))
            except TimeoutError:
                die("pairing prompt not accepted on the TV (timed out)")
            if msg.get("type") == "registered":
                tvcommon.write_private(keyfile, msg["payload"]["client-key"])
                return
            if quiet:
                raise LookupError("the TV didn't take the saved key")
            if msg.get("type") == "error":
                die(f"pairing refused: {msg.get('error')}")
            if msg.get("payload", {}).get("pairingType") == "PROMPT":
                print("Accept the pairing prompt on the TV...", file=sys.stderr)

    async def call(self, uri, payload=None, check=True):
        self.n += 1
        mid = f"req{self.n}"
        msg = {"type": "request", "id": mid, "uri": uri}
        if payload is not None:
            msg["payload"] = payload
        await self.ws.send(json.dumps(msg))
        while True:
            resp = json.loads(await asyncio.wait_for(self.ws.recv(), 15))
            if resp.get("id") != mid:
                continue
            if check and (resp.get("type") == "error" or resp.get("payload", {}).get("returnValue") is False):
                raise RuntimeError(resp.get("error") or resp.get("payload", {}).get("errorText") or resp)
            return resp.get("payload", {})

    async def call_any(self, uris, payload=None):
        """Try several URIs (they differ between webOS versions); return the first that works."""
        err = None
        for uri in uris:
            try:
                return await self.call(uri, payload)
            except RuntimeError as e:
                err = e
        raise err

    async def buttons(self):
        """Open the pointer/button socket for remote-key presses."""
        path = (await self.call("ssap://com.webos.service.networkinput/getPointerInputSocket"))["socketPath"]
        if path.startswith("ws://"):  # newer firmware only serves TLS on 3001
            path = "wss://" + path[5:].replace(":3000/", ":3001/", 1)
        return await open_ws(path, deadline=10.0, what="pointer socket")



async def move(sock, dx, dy):
    await sock.send(f"type:move\ndx:{dx}\ndy:{dy}\ndown:0\n\n")


async def click(sock):
    await sock.send("type:click\n\n")


async def scroll(sock, dy):
    await sock.send(f"type:scroll\ndx:0\ndy:{dy}\n\n")


NO_KEYBOARD = ("the TV's system keyboard isn't open. Apps like Plex, YouTube, Prime Video and Shahid draw "
               "their own letter grid, which only takes arrow keys; typing reaches the grey "
               "webOS keyboard (Web Browser, home search, some apps). For Plex, Prime Video "
               "and Shahid use: lgtv gridtype <text>; for YouTube: lgtv ytsearch / lgtv youtube.")


async def foreground_app(tv):
    return (await tv.call("ssap://com.webos.applicationManager/getForegroundAppInfo")).get("appId", "")


async def foreground_or_blank(tv, wait=2.0):
    """The app on screen, or "" when the TV won't say, or doesn't answer within `wait`
    seconds: commands ask it on the side, and mustn't stall or fail over it."""
    try:
        async with asyncio.timeout(wait):
            return await foreground_app(tv)
    except (RuntimeError, TimeoutError):
        return ""


# webOS has no registration that can't show a pairing prompt: a TV that has forgotten our key
# asks the viewer. So the quiet lookup only runs with a key the TV took recently (every
# successful registration rewrites the key file; moving or migrating one keeps its mtime),
# and never without one.
KEY_FRESH = 7 * 24 * 3600


def key_recently_taken():
    try:
        return time.time() - key_file().stat().st_mtime < KEY_FRESH
    except OSError:
        return False


async def peek_foreground(host, wait=3.0):
    """The app on screen, asked quietly: "" when the TV isn't paired (or its key hasn't been
    used lately) or doesn't answer within `wait` seconds. For commands that don't otherwise
    open the SSAP connection."""
    if not key_recently_taken():
        return ""          # skip before connecting: no wait, and no chance of a prompt
    tv = TV(host)
    try:
        async with asyncio.timeout(wait):
            await tv.connect(deadline=wait)
            await tv._register(quiet=True)
            return await foreground_app(tv)
    except Exception:
        return ""
    finally:   # closing is bounded too: past half a second the socket is just dropped
        if tv.ws is not None:
            await close_quickly(tv.ws)


async def close_quickly(ws, wait=0.5):
    """Close a websocket politely if the other end answers within `wait` seconds, else drop it."""
    try:
        await asyncio.wait_for(ws.close(), wait)
    except Exception:
        transport = getattr(ws, "transport", None)
        if transport is not None:
            transport.abort()


# ---------- what was on before: lgtv close goes back to it ----------
# lgtv app, open and youtube note the app (or input: com.webos.app.hdmi1, ...) that was on
# screen before the one they opened. ~/.local/state/beam/lg-previous.json, readable only by
# you: {"<tv>": {"<app opened>": {"prev": "<app or input>", "at": <unix time>}}}. webOS goes
# to its Home screen when the app on screen closes; lgtv close then opens the noted one.

def previous_file():
    return tvcommon.state_dir() / "lg-previous.json"


def previous_key():
    """Which TV the records are for: the configured one by name, an LGTV_HOST by address."""
    override, saved = os.environ.get("LGTV_HOST", ""), load_conf().get("host")
    return f"@{override}" if override and override != saved else tvcommon.current_name("lg")


@contextlib.contextmanager
def previous_locked():
    """Hold lg-previous.lock while the records are read, changed and written back, so two
    lgtv commands at once can't lose each other's changes. Without the lock (the state
    folder can't be written), it goes ahead unlocked: the records are only a convenience."""
    lock = None
    try:
        d = previous_file().parent
        d.mkdir(parents=True, exist_ok=True)
        lock = open(d / "lg-previous.lock", "a")
        fcntl.flock(lock, fcntl.LOCK_EX)
    except OSError as e:
        debug(f"couldn't lock {previous_file()}: {e}")
    with lock or contextlib.nullcontext():   # closing the file lets the lock go
        yield


def load_previous():
    """(all records, this TV's records), tolerating a missing or mangled file."""
    data = tvcommon.read_json(previous_file())
    data = data if isinstance(data, dict) else {}
    mine = data.get(previous_key())
    mine = {a: r for a, r in mine.items() if isinstance(r, dict) and isinstance(r.get("prev"), str)
            and isinstance(r.get("at"), (int, float))} if isinstance(mine, dict) else {}
    return data, mine


def save_previous(data, mine):
    data[previous_key()] = dict(list(mine.items())[-20:])   # the newest 20 are plenty
    if not data[previous_key()]:
        del data[previous_key()]
    try:
        tvcommon.write_private(previous_file(), json.dumps(data))
    except OSError as e:   # a note for later; never worth failing the command over
        debug(f"couldn't save {previous_file()}: {e}")


def note_launch(app, before):
    """Remember that `before` was on screen when `app` was opened. Opening the app that is
    already on screen keeps what was noted for it; with `before` unknown (""), an older
    record for `app` is dropped, so a later close goes Home rather than somewhere stale."""
    if not app or before == app:
        return
    with previous_locked():
        data, mine = load_previous()
        if mine.pop(app, None) is None and not before:
            return                 # nothing to forget, nothing to note: leave the file alone
        if before:
            mine[app] = {"prev": before, "at": int(time.time())}
        save_previous(data, mine)


def take_previous(app):
    """Forget what was on before `app` (it has closed) and return it, or None when there's
    no record or it is over PREVIOUS_FOR old. Apps opened over `app` now go back to that."""
    with previous_locked():
        data, mine = load_previous()
        if not mine:
            return None
        rec = mine.pop(app, None)
        prev = rec["prev"] if rec and 0 <= time.time() - rec["at"] < PREVIOUS_FOR else None
        for other, r in list(mine.items()):
            if r["prev"] == app:
                if prev and prev != other:
                    r["prev"] = prev
                else:
                    del mine[other]
        save_previous(data, mine)
        return prev


# Apps the TV opens but leaves out of its launch points (listLaunchPoints), by the name it shows
SYSTEM_TITLES = {"com.webos.app.livetv": "Live TV", HOME_APP: "Home"}


def app_label(aid, apps):
    """How to name an app or input to the user: its title, or HDMI N."""
    m = re.fullmatch(r"com\.webos\.app\.hdmi(\d+)", aid)
    return f"HDMI {m.group(1)}" if m else dict(apps).get(aid) or SYSTEM_TITLES.get(aid) or aid


async def cmd_gridtype(tv, args):
    if not args:
        die("usage: lgtv gridtype [--replace] <text>   (Plex, Prime Video or Shahid, search open)")
    replace = args[0] == "--replace"
    if replace:
        args = args[1:]
    need_decoder("lgtv gridtype")
    app = await foreground_app(tv)
    if app not in GRID_APPS:
        die(f"the app on screen ({app or 'none'}) isn't one whose letter grid I know: "
            + ", ".join(t for t, _ in GRID_APPS.values()))
    sock = await tv.buttons()
    try:
        ops = ([("clear", None)] if replace else []) + [("text", " ".join(args))]
        err = await grid_type(lambda uri: tv.call(uri), sock, app, grid_units(ops))
    finally:
        await sock.close()
    if err:
        die(err)


async def tv_keyboard_open(tv):
    """True if the webOS system keyboard has focus right now."""
    await tv.ws.send(json.dumps({"type": "subscribe", "id": "kbdcheck",
                                 "uri": "ssap://com.webos.service.ime/registerRemoteKeyboard"}))
    try:
        while True:
            msg = json.loads(await asyncio.wait_for(tv.ws.recv(), 0.8))
            widget = msg.get("payload", {}).get("currentWidget") if msg.get("id") == "kbdcheck" else None
            if isinstance(widget, dict) and "focus" in widget:
                return bool(widget["focus"])
    except TimeoutError:
        return False


# ---------- commands ----------

async def cmd_status(tv, args):
    try:
        p = await tv.call("ssap://com.webos.service.tvpower/power/getPowerState")
        print("power:  ", p.get("state", "?"))
    except RuntimeError:
        pass
    app = await tv.call("ssap://com.webos.applicationManager/getForegroundAppInfo")
    print("app:    ", app.get("appId") or "?")
    await cmd_vol(tv, [])


async def cmd_vol(tv, args):
    if not args:
        v = await tv.call("ssap://audio/getVolume")
        st = v.get("volumeStatus", v)
        muted = st.get("muteStatus", st.get("muted", False))
        print("volume: ", st.get("volume", "?"), "(muted)" if muted else "")
    elif args[0] in ("up", "+"):
        await tv.call("ssap://audio/volumeUp")
    elif args[0] in ("down", "-"):
        await tv.call("ssap://audio/volumeDown")
    elif args[0].isdigit():
        await tv.call("ssap://audio/setVolume", {"volume": max(0, min(100, int(args[0])))})
    else:
        die("usage: lgtv vol [N|up|down]")


async def cmd_mute(tv, args, on=True):
    await tv.call("ssap://audio/setMute", {"mute": on})


async def cmd_off(tv, args):
    await tv.call("ssap://system/turnOff")


async def cmd_screen(tv, args):
    if not args or args[0] not in ("on", "off"):
        die("usage: lgtv screen off|on")
    verb = "turnOffScreen" if args[0] == "off" else "turnOnScreen"
    await tv.call_any([f"ssap://com.webos.service.tvpower/power/{verb}",
                       f"ssap://com.webos.service.tv.power/{verb}"], {"standbyMode": "active"})


MEDIA = {"play": "play", "pause": "pause", "stop": "stop", "ff": "fastForward", "rew": "rewind"}


async def cmd_media(tv, args, action):
    await tv.call(f"ssap://media.controls/{MEDIA[action]}")


def input_connected(d):
    """Is something plugged into this input? `connected` follows the signal, not the cable: a real LG
    reports the input you're watching as connected: false with hdmiPlugIn: true (#92)."""
    return bool(d.get("connected") or d.get("hdmiPlugIn"))


async def cmd_input(tv, args):
    devices = (await tv.call("ssap://tv/getExternalInputList")).get("devices", [])
    if not args:
        for d in devices:
            mark = "" if input_connected(d) else "   (nothing connected)"
            print(f"{d['id']:<12} {d.get('label', '')}{mark}")
        return
    q = args[0]
    want = f"HDMI_{q}" if q.isdigit() else q
    for d in devices:
        if d["id"].lower() == want.lower() or q.lower() in d.get("label", "").lower():
            await tv.call("ssap://tv/switchInput", {"inputId": d["id"]})
            print(f"switched to {d['id']} ({d.get('label', '')})")
            return
    die(f"no input matching {q!r}; see: lgtv input")


async def list_apps(tv):
    lps = (await tv.call("ssap://com.webos.applicationManager/listLaunchPoints")).get("launchPoints", [])
    return sorted(((lp["id"], lp.get("title", "")) for lp in lps), key=lambda a: a[1].lower())


async def cmd_apps(tv, args):
    if args == ["--json"]:
        return print(json.dumps([{"id": i, "name": t} for i, t in await list_apps(tv)], ensure_ascii=False))
    for aid, title in await list_apps(tv):
        print(f"{title:<28} {aid}")


async def find_app(tv, args, apps=None):
    """The (id, title) of the installed app best matching args (apps: list_apps, if asked already)."""
    q = " ".join(args).lower()
    if not q.strip():
        die("no app named; see: lgtv apps")
    apps = apps if apps is not None else await list_apps(tv)
    match = ([a for a in apps if a[0].lower() == q or a[1].lower() == q]
             or [a for a in apps if q in a[1].lower() or q in a[0].lower()])
    if not match:
        if "." in q and " " not in q:  # an exact id the list leaves out (inputs like com.webos.app.hdmi1)
            return q, app_label(q, apps)
        die(f"no app matching {q!r}; see: lgtv apps")
    return match[0]


async def cmd_app(tv, args):
    if not args:
        return await cmd_apps(tv, args)
    params = None
    if "--params" in args:
        i = args.index("--params")
        try:
            params = json.loads(args[i + 1])
        except (IndexError, ValueError):
            die("--params needs a JSON object, e.g. --params '{\"key\": 1}'")
        args = args[:i] + args[i + 2:]
    if not args:  # an empty name would match the first app installed
        die("usage: lgtv app <name|id> [--params JSON]")
    aid, title = await find_app(tv, args)
    before = await foreground_or_blank(tv)
    r = await tv.call("ssap://system.launcher/launch", {"id": aid, **({"params": params} if params else {})})
    note_launch(r.get("id") or aid, before)
    print(f"launched {title}")


async def cmd_close(tv, args):
    home = "--home" in args
    args = [a for a in args if a != "--home"]
    if not args:
        die("usage: lgtv close [--home] <name|id>")
    apps = await list_apps(tv)
    aid, title = await find_app(tv, args, apps)
    on_screen = await foreground_or_blank(tv)
    await tv.call("ssap://system.launcher/close", {"id": aid})
    print(f"closed {title}")
    prev = take_previous(aid)
    # webOS shows Home when the app on screen closes; one closed in the background changes nothing
    if home or on_screen != aid or not prev or prev in (aid, HOME_APP):
        return
    label = app_label(prev, apps)
    try:
        for _ in range(12):   # let the close land first (about 2 s at most)
            if await foreground_or_blank(tv) != aid:
                break
            await asyncio.sleep(0.15)
        await tv.call("ssap://system.launcher/launch", {"id": prev})
    except Exception as e:   # the close worked; going back is a bonus
        print(f"lgtv: couldn't go back to {label} ({e or type(e).__name__}); the TV stays where it went",
              file=sys.stderr)
        return
    print(f"back to {label}")


async def cmd_foreground(tv, args):
    print(await foreground_app(tv))


async def cmd_open(tv, args):
    target = value_arg(args, "usage: lgtv open <url> | --stdin")
    before = await foreground_or_blank(tv)
    r = await tv.call("ssap://system.launcher/open", {"target": target})
    note_launch(r.get("id"), before)   # the browser, usually


def youtube_id(s):
    try:
        return tvcommon.parse_youtube_id(s)
    except ValueError as e:
        die(str(e))


def value_arg(args, usage, join=False):
    """The link or search a command takes: from its arguments, or from stdin with --stdin."""
    try:
        return tvcommon.arg_or_stdin(args, usage, join=join)
    except ValueError as e:
        die(str(e))


def cmd_youtube(args):
    vid = youtube_id(value_arg(args, "usage: lgtv youtube <url|id> | --stdin"))
    host = tv_host()
    before = ""
    try:
        dial_youtube(host)
    except (OSError, AttributeError):
        wake_for_youtube(host)
    else:   # it's on: note what's on screen, for lgtv close youtube
        before = asyncio.run(peek_foreground(host))

    def say(msg):
        print(msg, flush=True)

    try:
        play_video(host, vid, say=say)
    except YouTubeError as e:
        die(str(e))
    note_launch(YOUTUBE_APP, before)


def wake_for_youtube(host, wait=60):
    """The TV doesn't answer (it's off): wake it and wait until its YouTube app can be asked."""
    mac = load_conf().get("mac")
    if not mac:
        die("the TV doesn't answer; is it on?")
    print("the TV is off: turning it on", flush=True)
    tvcommon.send_wol(mac, host)
    deadline = time.monotonic() + wait
    while time.monotonic() < deadline:
        time.sleep(2)
        try:
            dial_youtube(host)
            return
        except (OSError, AttributeError):
            tvcommon.send_wol(mac, host)
    die("the TV didn't turn on; is Turn on via Wi-Fi on in its settings "
        "(General > Devices > TV Management)?")


def cmd_ytsearch(args):
    query = value_arg(args, "usage: lgtv ytsearch <query> | --stdin", join=True)
    try:
        tvcommon.print_youtube_search(query)
    except RuntimeError as e:
        die(str(e))


async def cmd_notify(tv, args):
    if not args:
        die("usage: lgtv notify <message>")
    await tv.call("ssap://system.notifications/createToast", {"message": " ".join(args)})


def pictures_dir():
    """Where screenshots go: the XDG pictures folder, as the desktop's own screenshots do."""
    d = os.environ.get("XDG_PICTURES_DIR")
    if not d:
        try:
            d = subprocess.run(["xdg-user-dir", "PICTURES"], capture_output=True, text=True,
                               timeout=2, check=False).stdout.strip()
        except (OSError, subprocess.TimeoutExpired):
            d = ""
    d = pathlib.Path(d) if d and d != str(pathlib.Path.home()) else pathlib.Path.home() / "Pictures"
    return d


def looks_black(img):
    """True if the image is (nearly) all black, as protected video comes back."""
    return img.brightest() < 16


BLACK_NOTE = ("the screenshot is black: the TV hides protected video (Netflix, Prime Video, "
              "live TV, HDMI inputs) from screenshots")


def need_decoder(what):
    """Pillow (or, without it, ffmpeg) reads the TV's screenshots: say so up front, not partway through."""
    if not can_decode():
        die(f"{what} needs Pillow to read the TV's screenshots: run lgtv with uv (which installs it), "
            "or install ffmpeg")


def is_jpeg(data):
    return data[:3] == b"\xff\xd8\xff"


async def cmd_shot(tv, args):
    out = None
    if args and args[0] != "-":
        out = pathlib.Path(args[0]).expanduser()
        if out.suffix.lower() not in (".png", ".jpg", ".jpeg"):
            die("lgtv shot saves a .png or a .jpg")
    need_decoder("lgtv shot")
    img = await tv_screenshot(tv.call)
    if looks_black(img):
        print(f"note: {BLACK_NOTE}", file=sys.stderr)
    # The TV sends a JPEG: a .jpg gets that file as it came, anything else a PNG of it
    if out is not None and out.suffix.lower() in (".jpg", ".jpeg"):
        data = img.data if is_jpeg(img.data) else img.encode("jpeg")
    else:
        data = img.encode("png")
    if args and args[0] == "-":
        sys.stdout.buffer.write(data)
        return
    if out is None:
        out = pictures_dir() / time.strftime("tv-%Y%m%d-%H%M%S.png")
        out.parent.mkdir(parents=True, exist_ok=True)
    out.write_bytes(data)
    print(out)


def peek_viewer(sock):
    """mpv, idle in its own window, taking pictures to show over its control socket."""
    if not shutil.which("mpv"):
        die("peek needs mpv to show the TV's screen (sudo pacman -S mpv)")
    return ["mpv", "--really-quiet", "--title=LG TV", "--idle=yes", "--force-window=yes",
            "--image-display-duration=inf", "--keep-open=yes", "--no-osc", "--osd-level=0",
            f"--input-ipc-server={sock}"]


async def cmd_peek(tv, args):
    # Each screenshot is a file that mpv is told to load: fed as a stream on stdin,
    # mpv stays on the first frame, as the frames carry no usable timestamps.
    try:
        every = max(0.3, float(args[0])) if args else 1.0
    except ValueError:
        die("usage: lgtv peek [seconds between frames]")
    need_decoder("lgtv peek")
    import signal
    signal.signal(signal.SIGTERM, signal.default_int_handler)  # killed: still close mpv and tidy up
    with tempfile.TemporaryDirectory(prefix="lgtv-peek-") as tmp:
        sock = os.path.join(tmp, "mpv.sock")
        viewer = subprocess.Popen(peek_viewer(sock), stdin=subprocess.DEVNULL)
        try:
            for _ in range(100):  # mpv makes its socket as it starts
                if os.path.exists(sock) or viewer.poll() is not None:
                    break
                await asyncio.sleep(0.05)
            try:
                reader, writer = await asyncio.open_unix_connection(sock)
            except OSError:
                die("mpv didn't start")

            async def drain():  # mpv's replies and events; unread, they would stall it
                while await reader.read(65536):
                    pass
            drainer = asyncio.create_task(drain())
            print("watching the TV; close the window or press Ctrl+C to stop", file=sys.stderr)
            warned, n = False, 0
            while viewer.poll() is None and not drainer.done():
                start = time.monotonic()
                try:
                    img = await tv_screenshot(tv.call)
                except (OSError, TimeoutError):
                    await asyncio.sleep(every)  # a busy TV misses one now and then; keep going
                    continue
                if looks_black(img) and not warned:
                    print(f"note: {BLACK_NOTE}", file=sys.stderr)
                    warned = True
                # Two files in turn, so mpv never reads one while the next is written
                path = os.path.join(tmp, f"frame{n % 2}.jpg")
                n += 1
                with open(path + ".part", "wb") as f:  # the TV's own JPEG, as it came
                    f.write(img.data)
                os.replace(path + ".part", path)
                try:
                    writer.write((json.dumps({"command": ["loadfile", path, "replace"]}) + "\n").encode())
                    await writer.drain()
                except (ConnectionError, BrokenPipeError):
                    break
                await asyncio.sleep(max(0.0, every - (time.monotonic() - start)))
            drainer.cancel()
        finally:
            viewer.terminate()
            viewer.wait()


async def cmd_key(tv, args):
    if not args:
        die("usage: lgtv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... (several allowed)")
    sock = await tv.buttons()
    try:
        for k in args:
            await press(sock, k.upper())
            await asyncio.sleep(0.15)
    finally:
        await sock.close()


async def cmd_type(tv, args):
    enter = "--enter" in args
    text = " ".join(a for a in args if a != "--enter")
    if not text and not enter:
        die("usage: lgtv type [--enter] <text>   (with the TV's keyboard open)")
    if not await tv_keyboard_open(tv):
        print(f"lgtv: warning: {NO_KEYBOARD}", file=sys.stderr)
    if text:
        await tv.call("ssap://com.webos.service.ime/insertText", {"text": text, "replace": 0})
    if enter:
        await tv.call("ssap://com.webos.service.ime/sendEnterKey")


REMOTE_HELP = """remote: arrows move · Enter OK · Backspace back · h home · i info · s settings
        + / - volume · m mute · space pause · p play · Tab typing · c mouse · q quit
        Typing: when the TV shows its system keyboard, typing goes to it; Esc or Tab
        returns to remote keys. (Plex/YouTube/Prime/Shahid grids take arrow keys only.)
        Mouse: arrows move the pointer (Shift = faster), Enter/space click,
        PgUp/PgDn scroll, Backspace back, Esc or c returns. Ctrl-C quits."""
REMOTE_KEYS = {"\x1b[A": "UP", "\x1b[B": "DOWN", "\x1b[C": "RIGHT", "\x1b[D": "LEFT",
               "\r": "ENTER", "\n": "ENTER", "\x7f": "BACK", "\x08": "BACK", "h": "HOME",
               "i": "INFO", "s": "MENU", "+": "VOLUMEUP", "=": "VOLUMEUP", "-": "VOLUMEDOWN",
               "m": "MUTE", " ": "PAUSE", "p": "PLAY"}
ARROWS = {k: v for k, v in REMOTE_KEYS.items() if k.startswith("\x1b[")}
# Mouse mode: escape sequences -> (dx, dy). Shift+arrow (\x1b[1;2X) moves further.
MOUSE_STEP, MOUSE_FAST = 30, 120
MOUSE_DIRS = {"A": (0, -1), "B": (0, 1), "C": (1, 0), "D": (-1, 0)}
MOUSE_TOKENS = re.compile(r"\x1b\[1;2([ABCD])|\x1b\[([ABCD])|\x1b\[([56])~|\x1b|.", re.S)


async def cmd_remote(tv, args):
    if not sys.stdin.isatty():
        die("remote needs a terminal")
    print(REMOTE_HELP)
    sock = await tv.buttons()
    loop = asyncio.get_running_loop()
    state = {"typing": False, "tv_keyboard": False, "mouse": False}

    def show(msg):
        sys.stdout.write(f"\r\x1b[K{msg}")
        sys.stdout.flush()

    def mode_line():
        if state["mouse"]:
            show("🖱  mouse  (arrows move, Shift faster, Enter click, PgUp/PgDn scroll, Esc/c: remote keys)")
        elif state["typing"] and state["tv_keyboard"]:
            show("⌨  typing on the TV  (Esc/Tab: remote keys)")
        elif state["typing"]:
            show("⌨  typing, but no TV system keyboard is open (Plex/YouTube grids: use arrows)")
        else:
            show("🎮 remote keys")

    async def mouse_input(s):
        """Handle a chunk of input in mouse mode; held keys arrive as several sequences."""
        dx = dy = 0
        for m in MOUSE_TOKENS.finditer(s):
            fast, arrow, page = m.group(1), m.group(2), m.group(3)
            tok = m.group(0)
            if fast or arrow:
                ux, uy = MOUSE_DIRS[fast or arrow]
                step = MOUSE_FAST if fast else MOUSE_STEP
                dx, dy = dx + ux * step, dy + uy * step
                continue
            if dx or dy:
                await move(sock, dx, dy)
                dx = dy = 0
            if page:
                await scroll(sock, -3 if page == "5" else 3)
            elif tok in ("\r", "\n", " "):
                await click(sock)
            elif tok in ("\x7f", "\x08"):
                await press(sock, "BACK")
            elif tok in ("\x1b", "c"):
                state["mouse"] = False
                mode_line()
                return
            elif tok == "h":
                await press(sock, "HOME")
        if dx or dy:
            await move(sock, dx, dy)

    # From here on only reader() reads the main socket; requests are sent without waiting.
    n = 0

    async def send(uri, payload=None):
        nonlocal n
        n += 1
        msg = {"type": "request", "id": f"rk{n}", "uri": uri}
        if payload is not None:
            msg["payload"] = payload
        await tv.ws.send(json.dumps(msg))

    async def reader():
        """Follow the TV's keyboard: typing mode switches on when it opens, off when it closes."""
        async for raw in tv.ws:
            try:
                msg = json.loads(raw)
            except ValueError:
                continue
            if msg.get("id") != "kbd":
                continue
            widget = msg.get("payload", {}).get("currentWidget")
            if not isinstance(widget, dict) or "focus" not in widget:
                continue
            focus = bool(widget["focus"])
            if focus != state["tv_keyboard"]:
                state["tv_keyboard"] = state["typing"] = focus
                if not state["mouse"]:
                    mode_line()

    await tv.ws.send(json.dumps({"type": "subscribe", "id": "kbd",
                                 "uri": "ssap://com.webos.service.ime/registerRemoteKeyboard"}))
    watch = asyncio.create_task(reader())
    try:
        with tvcommon.raw_terminal() as fd:
            mode_line()
            while True:
                s = (await loop.run_in_executor(None, os.read, fd, 1024)).decode(errors="ignore")
                if not s or s in ("\x03", "\x04"):
                    break
                if state["mouse"]:
                    await mouse_input(s)
                elif s == "\t":
                    state["typing"] = not state["typing"]
                    mode_line()
                elif state["typing"]:
                    if s == "\x1b":
                        state["typing"] = False
                        mode_line()
                    elif s in ARROWS:
                        await press(sock, ARROWS[s])
                    elif s in ("\r", "\n"):
                        await send("ssap://com.webos.service.ime/sendEnterKey")
                    elif s in ("\x7f", "\x08"):
                        await send("ssap://com.webos.service.ime/deleteCharacters", {"count": 1})
                    elif s.isprintable():  # one key, or a whole pasted string
                        await send("ssap://com.webos.service.ime/insertText", {"text": s, "replace": 0})
                elif s == "q":
                    break
                elif s == "c":
                    state["mouse"] = True
                    mode_line()
                    await move(sock, 0, 0)  # wakes the pointer so it shows up
                elif s in REMOTE_KEYS:
                    await press(sock, REMOTE_KEYS[s])
    finally:
        watch.cancel()
        await sock.close()


async def cmd_pipe(tv, args):
    """Read commands from stdin, one per line; report the TV keyboard on stdout as JSON."""
    sock = await tv.buttons()
    loop = asyncio.get_running_loop()
    reader = asyncio.StreamReader()
    await loop.connect_read_pipe(lambda: asyncio.StreamReaderProtocol(reader), sys.stdin)
    n = 0

    def emit(**kw):
        print(json.dumps(kw), flush=True)

    async def send(uri, payload=None):
        nonlocal n
        n += 1
        msg = {"type": "request", "id": f"p{n}", "uri": uri}
        if payload is not None:
            msg["payload"] = payload
        await tv.ws.send(json.dumps(msg))

    waiting = {}  # request id -> future, for the replies we wait on
    state = {"keyboard": False, "app": "", "power": ""}

    async def call(uri, payload=None):
        nonlocal n
        n += 1
        fut = waiting[f"w{n}"] = loop.create_future()
        msg = {"type": "request", "id": f"w{n}", "uri": uri}
        if payload is not None:
            msg["payload"] = payload
        await tv.ws.send(json.dumps(msg))
        try:
            return await asyncio.wait_for(fut, 10)
        finally:
            waiting.pop(f"w{n}", None)

    async def watch():
        async for raw in tv.ws:
            try:
                msg = json.loads(raw)
            except ValueError:
                continue
            mid, payload = msg.get("id"), msg.get("payload", {})
            if mid in waiting:
                if not waiting[mid].done():  # call() may have timed out and cancelled it
                    waiting[mid].set_result(payload)
            elif mid == "kbd":
                widget = payload.get("currentWidget")
                if isinstance(widget, dict) and "focus" in widget and bool(widget["focus"]) != state["keyboard"]:
                    state["keyboard"] = bool(widget["focus"])
                    emit(keyboard=state["keyboard"])
            elif mid == "pw" and payload.get("state") and payload["state"] != state["power"]:
                # "Active" when on; with Quick Start+ an "off" TV still answers, as
                # "Active Standby", "Suspend" or "Screen Off", and ignores the remote
                state["power"] = payload["state"]
                emit(power=state["power"])
            elif mid == "fg" and "appId" in payload and payload["appId"] != state["app"]:
                state["app"] = payload["appId"]
                emit(app=state["app"], grid=GRID_APPS.get(state["app"], ("",))[0])
                yt_follow(state["app"] == YOUTUBE_APP)

    # What YouTube is playing, for a playbar. Its reports come at each play, pause
    # and seek; in between, the position is counted on from the last one.
    yt = {"link": None, "ticker": None, "id": "", "title": "", "channel": "", "state": "",
          "position": 0.0, "duration": 0.0, "rate": 1.0, "at": 0.0,
          "reported": False}  # the position is YouTube's word, not where a seek was sent
    said = {"playing": None}
    jobs = set()  # asyncio only holds tasks weakly: keep them until they're done

    def spawn(coro):
        task = asyncio.create_task(coro)
        jobs.add(task)
        task.add_done_callback(jobs.discard)

    def yt_position():
        moved = (time.monotonic() - yt["at"]) * yt["rate"] if yt["state"] == "playing" else 0
        return max(0.0, min(yt["position"] + moved, yt["duration"] or float("inf")))

    def say_playing():
        now = None
        if yt["link"] and yt["id"] and yt["state"]:
            now = {"app": "YouTube", "id": yt["id"], "title": yt["title"], "channel": yt["channel"],
                   "state": yt["state"], "position": int(yt_position()), "duration": int(yt["duration"])}
        if now != said["playing"]:
            said["playing"] = now
            emit(playing=now)

    async def yt_title(link, vid):
        title, channel = await asyncio.to_thread(youtube_title, vid)
        if link is yt["link"] and vid == yt["id"]:
            yt.update(title=title, channel=channel)
            say_playing()

    def yt_event(link, name, data):
        if link is not yt["link"] or name not in ("nowPlaying", "onStateChange") or not isinstance(data, dict):
            return  # from a link since dropped, or not about playback

        def num(key):
            try:
                return float(data.get(key) or 0)
            except ValueError:
                return 0.0

        if name == "nowPlaying" and data.get("videoId", "") != yt["id"]:
            yt.update(id=data.get("videoId", ""), title="", channel="", state="", duration=0.0)
            if yt["id"]:
                spawn(yt_title(link, yt["id"]))
        state_now, position, at = YT_STATES.get(data.get("state"), ""), num("currentTime"), time.monotonic()
        # Two reports from one stretch of playing tell the speed it's playing at
        if (yt["reported"] and state_now == yt["state"] == "playing"
                and at - yt["at"] > 15 and position > yt["position"]):
            rate = round((position - yt["position"]) / (at - yt["at"]) * 20) / 20
            if 0.25 <= rate <= 3:
                yt["rate"] = rate
        yt.update(state=state_now, position=position, duration=num("duration") or yt["duration"],
                  at=at, reported=True)
        say_playing()

    async def yt_tick(link):
        """Say where the video is each second it plays. Every half minute ask YouTube
        where it really is: that corrects the count, and gives the playing speed."""
        n = 0
        while True:
            await asyncio.sleep(1)
            say_playing()
            n += 1
            if n % 30 == 0 and yt["state"] == "playing":
                spawn(asyncio.to_thread(link.send, "getNowPlaying"))

    def from_link(*event):
        try:
            loop.call_soon_threadsafe(yt_event, *event)
        except RuntimeError:
            pass  # the pipe is closing

    def yt_follow(on):
        """Keep a link to the YouTube app while it's the app on screen."""
        if on == bool(yt["link"]):
            return
        if yt["link"]:
            yt["link"].gone = True
            yt["ticker"].cancel()
        yt.update(link=None, ticker=None, id="", state="")
        if on:
            yt["link"] = YouTubeLink(tv.host, from_link)
            yt["link"].start()
            yt["ticker"] = asyncio.create_task(yt_tick(yt["link"]))
        say_playing()

    async def grid(first):
        """Type on the app's letter grid: gather what follows within a moment, walk once."""
        ops, pushback = [first], None
        while True:
            try:
                nxt = await asyncio.wait_for(reader.readline(), 0.35)
            except TimeoutError:
                break
            c, _, a = nxt.decode(errors="ignore").rstrip("\n").partition(" ")
            if c == "text" and a:
                ops.append(("text", a))
            elif c == "del":
                ops.append(("del", int(a or 1)))
            else:
                pushback = nxt
                break
        # A busy TV can miss a screenshot or lose the highlight for a moment: try what's
        # left again rather than let the TV fall behind the box without a word
        units = grid_units(ops)
        for _attempt in range(3):
            try:
                err = await grid_type(call, sock, state["app"], units,
                                      lambda left: emit(grid_left=left))
            except (OSError, TimeoutError, KeyError, ValueError) as e:
                err = f"couldn't read the TV's screen ({e})"
            if not err or not units:
                break
            await asyncio.sleep(1.5)
        if err:
            emit(grid_left=0, grid_error=f"{err} ({len(units)} typed in the box didn't reach the TV)")
        else:
            emit(grid_error="")
        return pushback

    await tv.ws.send(json.dumps({"type": "subscribe", "id": "kbd",
                                 "uri": "ssap://com.webos.service.ime/registerRemoteKeyboard"}))
    await tv.ws.send(json.dumps({"type": "subscribe", "id": "fg",
                                 "uri": "ssap://com.webos.applicationManager/getForegroundAppInfo"}))
    await tv.ws.send(json.dumps({"type": "subscribe", "id": "pw",
                                 "uri": "ssap://com.webos.service.tvpower/power/getPowerState"}))
    watcher = asyncio.create_task(watch())
    emit(ready=True, keyboard=False)
    pending = None
    try:
        while True:
            line, pending = pending, None
            if not line:
                # Wait on the TV too: if it drops while stdin is idle, don't sit there "connected"
                line = await next_line(reader, watcher)
            if not line:
                break  # stdin closed, or the TV went away (None)
            cmd, _, rest = line.decode(errors="ignore").rstrip("\n").partition(" ")
            on_grid = not state["keyboard"] and state["app"] in GRID_APPS
            try:
                if on_grid and cmd == "text" and rest:
                    pending = await grid(("text", rest))
                elif on_grid and cmd == "del":
                    pending = await grid(("del", int(rest or 1)))
                elif on_grid and cmd == "enter":
                    pass  # these apps search as you type
                elif cmd == "key" and rest:
                    await press(sock, rest.strip().upper())
                elif cmd == "move":
                    dx, dy = (int(float(v)) for v in rest.split()[:2])
                    await move(sock, dx, dy)
                elif cmd == "click":
                    await click(sock)
                elif cmd == "scroll":
                    await scroll(sock, int(float(rest or 0)))
                elif cmd == "text" and rest:
                    await send("ssap://com.webos.service.ime/insertText", {"text": rest, "replace": 0})
                elif cmd == "enter":
                    await send("ssap://com.webos.service.ime/sendEnterKey")
                elif cmd == "del":
                    await send("ssap://com.webos.service.ime/deleteCharacters", {"count": int(rest or 1)})
                elif cmd == "wake" and state["power"] == "Screen Off":
                    await send("ssap://com.webos.service.tvpower/power/turnOnScreen", {"standbyMode": "active"})
                elif cmd == "seek" and yt["link"] and yt["duration"]:
                    secs = max(0.0, min(float(rest), yt["duration"]))
                    # Count on from there at once; the TV's own report follows in a second or two
                    yt.update(position=secs, at=time.monotonic(), reported=False)
                    say_playing()
                    spawn(asyncio.to_thread(yt["link"].send, "seekTo", newTime=str(int(secs))))
            except ValueError:
                pass
            if watcher.done():
                break  # the TV went away
    finally:
        watcher.cancel()
        if yt["link"]:
            yt["link"].gone = True
        await sock.close()
    if watcher.done() and not watcher.cancelled():
        why = watcher.exception()
        die(f"lost the connection to the TV{f' ({why})' if why else ''}")


async def next_line(reader, watcher):
    """The next line from reader (b"" at its end), or None once the watcher task ends first."""
    line = asyncio.ensure_future(reader.readline())
    await asyncio.wait({line, watcher}, return_when=asyncio.FIRST_COMPLETED)
    if line.done():
        return line.result()
    line.cancel()
    with contextlib.suppress(asyncio.CancelledError):
        await line
    return None


async def cmd_pair(tv, args):
    print("paired.")


# ---------- no websocket needed ----------

def cmd_on(args):
    conf = load_conf()
    if host_overridden() and os.environ["LGTV_HOST"] != conf.get("host"):
        die(f"Wake-on-LAN needs the MAC address of the TV at {os.environ['LGTV_HOST']}, which is only "
            "saved for the configured TV (LGTV_HOST points elsewhere)")
    mac = conf.get("mac")
    if not mac:
        die("no MAC address saved yet; run any lgtv command once while the TV is on")
    tvcommon.send_wol(mac, conf.get("host", ""))
    print("wake packet sent (needs TV setting: General > Devices > TV Management/Mobile TV On > Turn on via Wi-Fi)")


def cmd_cast(args):
    if not args:
        die("usage: lgtv cast <file|dir|url>...   (see: cast --help)")
    try:
        os.execvp("cast", ["cast", "play", *args])
    except OSError as e:
        die(f"can't run cast, Beam's player ({e.strerror}); is Beam installed? (see: beam doctor)")


# ---------- LG Developer Mode session renewal ----------
# Sideloaded apps like moonlight-tv live under LG Developer Mode, whose 1000-hour
# session expires unless ResetDevModeSession.dev is called periodically with the
# TV's token (/var/luna/preferences/devmode_enabled). That call hits LG's servers
# directly, so the weekly user timer renews it even when the TV is off or away.

def load_devmode_token():
    tok = os.environ.get("LGTV_DEVMODE_TOKEN", "").strip()
    if tok:
        return tok
    try:
        return DEVMODE_FILE.read_text().strip()
    except OSError:
        return ""


def save_devmode_token(tok):
    tok = tok.strip()
    if not re.fullmatch(r"[A-Za-z0-9_-]{8,}", tok):
        die("that doesn't look like an LG Developer Mode sessionToken")
    tvcommon.write_private(DEVMODE_FILE, tok + "\n")


def devmode_call(url, tok):
    q = urllib.parse.urlencode({"sessionToken": tok})
    try:
        data = json.loads(http(f"{url}?{q}", timeout=15))
    except (OSError, ValueError) as e:
        die(f"couldn't reach developer.lge.com ({e})")
    if data.get("result") != "success":
        die(f"LG refused the Developer Mode token ({data.get('errorMsg') or data})")
    return str(data.get("errorMsg") or "").strip()


def fetch_devmode_token():
    """Read /var/luna/preferences/devmode_enabled over SSH using webOS Dev Manager's
    saved device entry (~/.webos/ose/novacom-devices.json)."""
    nova = pathlib.Path.home() / ".webos" / "ose" / "novacom-devices.json"
    try:
        devices = json.loads(nova.read_text())
    except (OSError, ValueError):
        die(f"no webOS Dev Manager devices in {nova}; add the TV in `lgtv devmode gui` first, "
            "or pass the token directly with `lgtv devmode set <token>`")
    if not isinstance(devices, list) or not devices:
        die(f"{nova} has no devices")
    want_host = load_conf().get("host", "")
    dev = next((d for d in devices if d.get("host") == want_host), devices[0])
    host = dev.get("host") or tv_host()
    port = str(dev.get("port") or 9922)
    user = dev.get("username") or "prisoner"
    pk = dev.get("privateKey")
    key_name = pk.get("openSsh", "") if isinstance(pk, dict) else str(pk or "")
    if not key_name:
        die(f"device {dev.get('name', host)!r} in {nova} has no SSH privateKey")
    key_path = pathlib.Path(key_name).expanduser()
    if not key_path.is_absolute():
        key_path = pathlib.Path.home() / ".ssh" / key_name
    if not key_path.exists():
        die(f"SSH key {key_path} not found")
    env = os.environ.copy()
    passphrase = str(dev.get("passphrase") or "")
    with tempfile.TemporaryDirectory() as tmp:
        # Copy the key with 0600 permissions in case webos-dev-manager left it group/world-readable.
        tmp_key = pathlib.Path(tmp) / "id_tv"
        fd = os.open(tmp_key, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "wb") as kf:
            kf.write(key_path.read_bytes())
        if passphrase:
            ask = pathlib.Path(tmp) / "askpass.sh"
            ask.write_text("#!/bin/sh\nprintf '%s\\n' \"$LGTV_SSH_PASS\"\n")
            ask.chmod(0o700)
            env.update(SSH_ASKPASS=str(ask), SSH_ASKPASS_REQUIRE="force",
                       LGTV_SSH_PASS=passphrase, DISPLAY=env.get("DISPLAY", ":0"))
        # webOS Developer Mode runs an older Dropbear SSH server with legacy ssh-rsa keys.
        r = subprocess.run(
            ["ssh", "-p", port, "-i", str(tmp_key),
             "-o", "IdentitiesOnly=yes",
             # Older OpenSSH (8.x, as on Ubuntu 22.04) refuses options it doesn't know:
             # PubkeyAcceptedAlgorithms came in 8.5 (PubkeyAcceptedKeyTypes before), RequiredRSASize in 9.1
             "-o", "IgnoreUnknown=RequiredRSASize,PubkeyAcceptedAlgorithms,PubkeyAcceptedKeyTypes",
             "-o", "HostKeyAlgorithms=+ssh-rsa",
             "-o", "PubkeyAcceptedKeyTypes=+ssh-rsa",
             "-o", "PubkeyAcceptedAlgorithms=+ssh-rsa",
             "-o", "KexAlgorithms=+diffie-hellman-group14-sha1,diffie-hellman-group1-sha1",
             "-o", "RequiredRSASize=1024",
             "-o", "StrictHostKeyChecking=no",
             "-o", "UserKnownHostsFile=/dev/null",
             "-o", "LogLevel=ERROR",
             "-o", "ConnectTimeout=8",
             f"{user}@{host}", "cat /var/luna/preferences/devmode_enabled"],
            capture_output=True, text=True, env=env, stdin=subprocess.DEVNULL, timeout=15, check=False)
    if r.returncode != 0 or not r.stdout.strip():
        err = (r.stderr.strip().splitlines() or ["SSH failed"])[-1]
        die(f"couldn't read token from {host}:{port} ({err}); is the TV on with Developer Mode Key Server active?")
    tok = r.stdout.strip()
    save_devmode_token(tok)
    return tok


def cmd_devmode(args):
    quiet = "--quiet" in args
    args = [a for a in args if a != "--quiet"]
    sub = args[0] if args else "renew"
    if sub == "gui":
        exe = next((shutil.which(b) for b in ("webos-dev-manager", "dev-manager-desktop") if shutil.which(b)), None)
        if not exe:
            die("webos-dev-manager isn't installed (run: just switch)")
        env = {**os.environ, "WEBKIT_DISABLE_DMABUF_RENDERER": "1"}
        subprocess.Popen([exe], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
        return
    if sub == "set":
        if len(args) != 2:
            die("usage: lgtv devmode set <sessionToken>")
        save_devmode_token(args[1])
        sub = "renew"
    elif sub == "fetch":
        fetch_devmode_token()
        sub = "renew"
    if sub not in ("renew", "status"):
        die("usage: lgtv devmode [renew [--quiet] | status | fetch | set <token> | gui]")
    tok = load_devmode_token()
    if not tok:
        if quiet:
            return
        die("no Developer Mode token saved; run `lgtv devmode fetch` (after adding the TV in `lgtv devmode gui`) "
            "or `lgtv devmode set <token>`")
    if sub == "renew":
        devmode_call(DEVMODE_RESET, tok)
        left = devmode_call(DEVMODE_CHECK, tok)
        print(f"Developer Mode session renewed ({left} remaining)")
    else:
        left = devmode_call(DEVMODE_CHECK, tok)
        print(f"Developer Mode session: {left} remaining")


COMMANDS = {
    "status": cmd_status, "vol": cmd_vol, "volume": cmd_vol,
    "mute": lambda tv, a: cmd_mute(tv, a, True), "unmute": lambda tv, a: cmd_mute(tv, a, False),
    "off": cmd_off, "screen": cmd_screen, "input": cmd_input, "hdmi": cmd_input,
    "apps": cmd_apps, "app": cmd_app, "close": cmd_close, "foreground": cmd_foreground, "open": cmd_open,
    "notify": cmd_notify, "shot": cmd_shot, "peek": cmd_peek, "key": cmd_key, "type": cmd_type, "gridtype": cmd_gridtype,
    "remote": cmd_remote, "pipe": cmd_pipe, "pair": cmd_pair,
    **{m: (lambda tv, a, action=m: cmd_media(tv, a, action)) for m in MEDIA},
}


async def run(cmd, args):
    async with TV(force_pair=(cmd == "pair")) as tv:
        try:
            await COMMANDS[cmd](tv, args)
        except RuntimeError as e:
            die(f"{cmd} failed: {e}")
        except TimeoutError:   # call() waits 15 s for each answer
            die(f"{cmd} failed: the TV didn't answer")


def main():
    tvcommon.migrate()
    argv = sys.argv[1:]
    if not argv or argv[0] in ("-h", "--help", "help"):
        print(__doc__.strip())
        return
    cmd, args = argv[0], argv[1:]
    if cmd == "on":
        return cmd_on(args)
    if cmd == "cast":
        return cmd_cast(args)
    if cmd == "devmode":
        return cmd_devmode(args)
    if cmd in ("youtube", "yt"):
        return cmd_youtube(args)
    if cmd == "ytsearch":
        return cmd_ytsearch(args)
    if cmd == "host":
        return print(tv_host())
    if cmd not in COMMANDS:
        die(f"unknown command {cmd!r}; see: lgtv --help")
    try:
        asyncio.run(run(cmd, args))
    except KeyboardInterrupt:
        sys.exit(130)


if __name__ == "__main__":
    main()
