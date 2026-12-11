#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["dbus-fast>=2.21,<6"]
# ///
"""mpris — show the living-room TV as a media player (MPRIS) on the session bus.

  mpris.py            run in the foreground until SIGTERM / Ctrl-C

Desktop media keys, playerctl, and bar media widgets (Omarchy's included) then
control what's on the TV:

  - while `cast` plays something: title, length, position, play/pause, seek,
    next/previous, stop, all through the cast service;
  - otherwise, while the TV is on with a media app in front (not the home
    screen, an HDMI input, or Moonlight): play/pause/stop and fast-forward /
    rewind (as next / previous) through `beam tv`.

The player (org.mpris.MediaPlayer2.beam_tv) is only on the bus while there's
something on the TV to control, so the laptop's own players keep the media keys
the rest of the time. A second copy exits quietly. Settings come from
~/.config/beam/config (or the environment): BEAM_TV (dlna, chromecast: casting only), BEAM_SPEAKER or
BEAM_SONOS (when a speaker is linked, volume isn't offered here, since `beam vol` would change the speaker).
"""
# dbus-fast reads D-Bus signatures ("s", "b", "a{sv}") from annotations, which ruff takes for names
# ruff: noqa: F821, F722
import asyncio
import contextlib
import json
import os
import re
import shutil
import signal
import sys
import time
import urllib.parse

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.realpath(__file__)))
import tvcommon  # noqa: E402

BUS_NAME = "org.mpris.MediaPlayer2.beam_tv"
LOCK_NAME = "io.github.beamtv.MprisBridge"  # held for life: one bridge per session
OBJECT_PATH = "/org/mpris/MediaPlayer2"
NO_TRACK = "/org/mpris/MediaPlayer2/TrackList/NoTrack"

HERE = os.path.dirname(os.path.realpath(__file__))
RUNTIME = tvcommon.runtime_dir("cast")
CAST_SOCK = os.path.join(RUNTIME, "control.sock")  # the cast service's; never started from here

CAST_ACTIVE = {"preparing", "starting", "playing", "paused"}
CAST_ONLY = ("dlna", "chromecast")  # TV kinds with no remote: only what cast plays is shown
TV_ON_INTERVAL = 10          # seconds between TV checks while it's on
TV_OFF_BACKOFF = (15, 120)   # first and longest wait while it's off or away
CAST_SOCK_CHECK = 2          # how often to look for the cast service to appear
NAME_RETRY = (30, 600)       # first and longest wait before asking again for a player name someone else holds

# App ids (LG, Android TV) where the media keys mean nothing, or belong to the laptop:
# the home screen, settings, an HDMI input, the wireless screen (Moonlight).
NON_MEDIA_APPS = {
    "com.webos.app.home", "com.webos.app.homeconnect", "com.webos.app.settings", "com.palm.app.settings",
    "com.palmdts.devmode", "com.limelight.webos", "com.webos.app.miracast", "com.webos.app.connectionwizard",
    "com.google.android.apps.tv.launcherx", "com.google.android.tvlauncher", "com.google.android.leanbacklauncher",
    "com.android.tv.settings", "com.limelight",
}
KNOWN_APPS = {
    "com.google.android.youtube.tv": "YouTube",
    "com.netflix.ninja": "Netflix",
    "com.amazon.amazonvideo.livingroom": "Prime Video",
    "com.disney.disneyplus": "Disney+",
    "com.plexapp.android": "Plex",
    "com.spotify.tv.android": "Spotify",
    "youtube.leanback.v4": "YouTube",
    "netflix": "Netflix",
    "amazon": "Prime Video",
    "com.disney.disneyplus-prod": "Disney+",
    "com.apple.appletv": "Apple TV",
    "spotify-beehive": "Spotify",
    "com.webos.app.livetv": "Live TV",
    "com.webos.app.browser": "Browser",
    "com.webos.app.photovideo": "Photos & videos",
    "com.webos.app.mediadiscovery": "Media player",
    "com.webos.app.dlnadmr": "Casting",
    "plex": "Plex",
    "cdp-30": "Plex",
    "shahid": "Shahid",
}


# ---------- what to show (no D-Bus here, so tests run without the dependency) ----------

def pretty_app(app_id):
    """A display name for a TV app id ("netflix" -> "Netflix", "com.foo.bar" -> "Bar")."""
    s = str(app_id or "").strip()
    if s in ("", "?"):
        return ""
    if s in KNOWN_APPS:
        return KNOWN_APPS[s]
    hdmi = re.search(r"hdmi(\d)", s, re.I)
    if hdmi:
        return f"HDMI {hdmi.group(1)}"
    last = s.split(".")[-1]
    return last[:1].upper() + last[1:]


def is_media_app(app_id):
    """Whether the media keys mean something in this app. Unknown ("" or "?", as Samsung
    reports nothing) counts as yes: the TV is on and that's all that's known."""
    s = str(app_id or "").strip()
    if s in NON_MEDIA_APPS:
        return False
    return not re.search(r"hdmi\d|externalinput", s, re.I)


def parse_tv_status(text, rc):
    """`beam tv status` output ("power: Active", "app: netflix", "volume: 12 (muted)",
    "tv: Name") and exit code -> {reachable, on, app, name, volume, muted}."""
    fields = {}
    for line in str(text or "").splitlines():
        key, sep, val = line.partition(":")
        if sep and key.strip() and key.strip() not in fields:
            fields[key.strip().lower()] = val.strip()
    power = fields.get("power", "")
    vol = fields.get("volume", "")
    m = re.match(r"(\d+)", vol)
    reachable = rc == 0
    return {
        "reachable": reachable,
        # same rule as `beam status --json`: Quick Start+ standby still answers, and an LG
        # TV in Screen Off is on (the panel dark, the sound playing)
        "on": reachable and (power.lower() == "screen off" or not re.search(r"standby|suspend|off$", power, re.I)),
        "app": fields.get("app", ""),
        "name": fields.get("tv", "").strip(),
        "volume": int(m.group(1)) if m else None,
        "muted": "muted" in vol,
    }


def decide(cast, tv, backend="lg", assumed="Playing", sonos=False):
    """What the player should be right now, from the cast service's state and the TV's.

    Returns None when the player shouldn't be on the bus, otherwise a dict with
    source ("cast" | "tv"), status, title, artist, track, length/position (µs),
    url, and the can_* flags. `assumed` is the TV's playback status as inferred
    from the keys sent (TVs don't report it)."""
    cast = cast or {}
    tv = tv or {}
    if cast.get("state") in CAST_ACTIVE:
        state = cast["state"]
        queue = cast.get("queue") or []
        index = cast.get("index", -1)
        src = str(cast.get("src") or "")
        url = ""
        if src.startswith(("http://", "https://")):
            url = src
        elif src.startswith("/"):
            url = "file://" + urllib.parse.quote(src)
        return {
            "source": "cast",
            # preparing/starting: it was asked to play and is on its way
            "status": "Paused" if state == "paused" else "Playing",
            "title": str(cast.get("title") or os.path.basename(src) or "Casting"),
            "artist": tv.get("name") or "TV",
            "track": f"/org/beam_tv/cast/{max(0, int(index))}",
            "length": max(0, int(cast.get("duration") or 0)) * 1_000_000,
            "position": max(0, int(cast.get("position") or 0)) * 1_000_000,
            "url": url,
            "can_seek": state in ("playing", "paused") and bool(cast.get("duration")),
            "can_next": index + 1 < len(queue),
            "can_prev": index > 0 or int(cast.get("position") or 0) > 10,
            "volume": None,
        }
    if backend in CAST_ONLY or not tv.get("on") or not is_media_app(tv.get("app")):
        return None
    return {
        "source": "tv",
        "status": assumed,
        "title": pretty_app(tv.get("app")) or "TV",
        "artist": tv.get("name") or "TV",
        "track": "/org/beam_tv/tv",
        "length": 0,
        "position": 0,
        "url": "",
        "can_seek": False,
        "can_next": True,   # fast-forward
        "can_prev": True,   # rewind
        "volume": None if sonos or tv.get("volume") is None else max(0.0, min(1.0, tv["volume"] / 100)),
    }


def metadata_fields(view):
    """The MPRIS Metadata entries for a view, as (key, dbus signature, value)."""
    out = [("mpris:trackid", "o", view["track"]), ("xesam:title", "s", view["title"]),
           ("xesam:artist", "as", [view["artist"]])]
    if view["length"]:
        out.append(("mpris:length", "x", view["length"]))
    if view["url"]:
        out.append(("xesam:url", "s", view["url"]))
    return out


def tv_command(action, assumed):
    """MPRIS action -> (`beam tv` verb, the playback status to assume after it)."""
    if action == "PlayPause":
        action = "Pause" if assumed == "Playing" else "Play"
    return {
        "Play": ("play", "Playing"), "Pause": ("pause", "Paused"), "Stop": ("stop", "Stopped"),
        "Next": ("ff", assumed), "Previous": ("rew", assumed),
    }[action]


def cast_command(action):
    return {"Play": "resume", "Pause": "pause", "PlayPause": "toggle", "Stop": "stop",
            "Next": "next", "Previous": "prev"}[action]


class Backoff:
    """Waits that double from `first` up to `cap`, back to `first` on reset()."""

    def __init__(self, first, cap):
        self.first, self.cap, self.current = first, cap, first

    def next(self):
        wait = self.current
        self.current = min(self.cap, self.current * 2)
        return wait

    def reset(self):
        self.current = self.first


def sibling(name):
    """Our own copy of a command (bin/ next to share/beam), else whatever's on PATH."""
    path = os.path.normpath(os.path.join(HERE, "..", "..", "bin", name))
    return path if os.access(path, os.X_OK) else (shutil.which(name) or name)


# ---------- the bridge ----------

def log(*a, safe=None, detail=""):
    """A note on stderr, and in beam's log: there `safe` (Beam's own words) and `detail` (free
    text, redacted) when given, else the note redacted."""
    print("beam mpris:", *a, file=sys.stderr, flush=True)
    if safe is not None:
        tvcommon.log("mpris", "WARN", detail, safe=safe)
    else:
        tvcommon.log("mpris", "WARN", " ".join(str(x) for x in a))


def what(argv):
    """A command for the log: its program's name and its first word, if that's a command word."""
    words = [os.path.basename(str(argv[0]))] + [str(a) for a in argv[1:2]]
    return tvcommon.log_args(words)


REAP_WAIT = 2  # seconds to wait for a killed command's pipes to close


async def start(*argv, **kw):
    """Run a command in a session of its own, so communicate() can kill all of it."""
    return await asyncio.create_subprocess_exec(*argv, stdin=asyncio.subprocess.DEVNULL,
                                                start_new_session=True, **kw)


def kill_tree(p):
    """Kill p and everything in its process group (see start()), else just p."""
    try:
        os.killpg(p.pid, signal.SIGKILL)  # only p can lead a group with its pid
    except (ProcessLookupError, PermissionError):  # not a group leader, or all gone
        with contextlib.suppress(ProcessLookupError):  # it ended just now
            p.kill()


async def communicate(p, timeout):
    """p.communicate(), but a command that runs past `timeout`, or outlives a cancelled
    caller, is killed with its children rather than left behind. Waiting for it ends
    once its pipes close, which a child that left the group can delay: give up after
    REAP_WAIT rather than block the caller."""
    try:
        return await asyncio.wait_for(p.communicate(), timeout)
    except (TimeoutError, asyncio.CancelledError):
        kill_tree(p)
        with contextlib.suppress(TimeoutError):
            await asyncio.wait_for(asyncio.shield(p.wait()), REAP_WAIT)
        raise


class BusName:
    """Hold a bus name while there's something to control. When another program holds it,
    say so once and ask again only after a wait that backs off, not on every update.
    Calls are serialized and each one acts on the latest wish, so a release that arrives
    while a request is pending is carried out once the request is answered."""

    def __init__(self, request, release, retry=NAME_RETRY, clock=time.monotonic, sleep=asyncio.sleep):
        self.request, self.release, self.clock, self.sleep = request, release, clock, sleep  # request() -> bool
        self.backoff = Backoff(*retry)
        self.lock = asyncio.Lock()
        self.owned = self.wanted = False
        self.retry_at = None
        self.retry_task = None
        self.warned = False

    def close(self):
        """Drop a pending retry (at shutdown)."""
        t, self.retry_task = self.retry_task, None
        if t is not None and t is not asyncio.current_task():
            t.cancel()

    async def _retry(self, delay, name):
        """Ask again once the wait is over, even if nothing else calls want() by then."""
        await self.sleep(delay)
        async with self.lock:
            self.retry_at = None  # this is the retry, however the clocks line up
            await self._settle(name)

    async def want(self, want, name=""):
        self.wanted = want
        async with self.lock:
            await self._settle(name or "the player name")

    async def _settle(self, name):
        want = self.wanted
        if want == self.owned:
            return
        if not want:
            self.owned = False
            try:
                await self.release()
            except Exception as e:  # the bus went away, say
                log(f"couldn't release {name}:", e)
            return
        if self.retry_at is not None and self.clock() < self.retry_at:
            return
        try:
            ok, why = await self.request(), "is taken by something else"
        except Exception as e:
            ok, why = False, f"couldn't be requested ({e})"
        if ok:
            self.owned = True
            self.backoff.reset()
            self.retry_at, self.warned = None, False
            self.close()
            if not self.wanted:  # released while we waited for the answer
                await self._settle(name)
            return
        wait = self.backoff.next()
        self.retry_at = self.clock() + wait
        self.close()
        self.retry_task = asyncio.create_task(self._retry(wait, name))
        if not self.warned:
            self.warned = True
            log(f"{name} {why}; trying again now and then")


async def supervise(stop, workers, bus_gone=None):
    """Wait for `stop`, the bus going away, or a worker ending. A worker that ends (it
    should run forever) leaves the bridge half-working: return 1, so systemd restarts it."""
    waiter = asyncio.ensure_future(stop.wait())
    watched = [waiter, *workers] + ([bus_gone] if bus_gone else [])
    try:
        done, _ = await asyncio.wait(watched, return_when=asyncio.FIRST_COMPLETED)
    finally:
        waiter.cancel()
    if waiter in done or (bus_gone is not None and bus_gone in done):
        return 0
    for t in done:
        exc = None if t.cancelled() else t.exception()
        log(f"{t.get_name()} stopped" + (f": {exc!r}" if exc else ""))
    return 1


async def run():
    from dbus_fast import BusType, RequestNameReply, Variant
    from dbus_fast.aio import MessageBus
    from dbus_fast.constants import NameFlag, PropertyAccess
    from dbus_fast.service import ServiceInterface, dbus_property, method, signal as dbus_signal

    backend = tvcommon.tv_brand()
    backend = {"lgtv": "lg", "samsungtv": "samsung", "other": "dlna"}.get(backend, backend)
    try:
        sonos = bool(tvcommon.resolve_sonos(tv=tvcommon.resolve_tv())[1])
    except LookupError:
        sonos = False
    beam, cast_bin = sibling("beam"), sibling("cast")
    fake_tv = os.environ.get("BEAM_MPRIS_FAKE_TV")  # status text to use instead of asking the TV (testing)

    bus = await MessageBus(bus_type=BusType.SESSION).connect()
    if await bus.request_name(LOCK_NAME, NameFlag.DO_NOT_QUEUE) != RequestNameReply.PRIMARY_OWNER:
        bus.disconnect()
        return 0  # another bridge is running

    st = {"cast": {}, "tv": {}, "assumed": "Playing", "app": None, "view": None, "pos_at": time.monotonic()}
    tv_wake = asyncio.Event()
    tasks = set()

    def spawn(coro):
        t = asyncio.create_task(coro)
        tasks.add(t)
        t.add_done_callback(tasks.discard)

    async def call(*argv):
        try:
            p = await start(*argv, stdout=asyncio.subprocess.DEVNULL, stderr=asyncio.subprocess.PIPE)
            _, err = await communicate(p, 30)
            if p.returncode:
                last = (err.decode(errors="replace").strip().splitlines() or [""])[-1]
                # The log names the command by its verb (an OpenUri's file never)
                log(" ".join(argv[1:]), "failed:", last, safe=f"{what(argv)}: exit {p.returncode}", detail=last)
        except (OSError, TimeoutError) as e:
            log(" ".join(argv[1:]), "failed:", e, safe=f"{what(argv)}: failed", detail=str(e))

    def act(action):
        view = st["view"]
        if not view:
            return
        if view["source"] == "cast":
            spawn(call(cast_bin, cast_command(action)))
        else:
            verb, st["assumed"] = tv_command(action, st["assumed"])
            spawn(call(beam, "tv", verb))
            update()
            tv_wake.set()

    class Root(ServiceInterface):
        def __init__(self):
            super().__init__("org.mpris.MediaPlayer2")

        @method()
        def Raise(self):
            if shutil.which("omarchy-shell"):
                spawn(call("omarchy-shell", "eyad.beam", "remote"))

        @method()
        def Quit(self):
            pass

        @dbus_property(access=PropertyAccess.READ)
        def CanQuit(self) -> "b":
            return False

        @dbus_property(access=PropertyAccess.READ)
        def CanRaise(self) -> "b":
            return shutil.which("omarchy-shell") is not None

        @dbus_property(access=PropertyAccess.READ)
        def HasTrackList(self) -> "b":
            return False

        @dbus_property(access=PropertyAccess.READ)
        def Identity(self) -> "s":
            return st["tv"].get("name") or "Living room TV"

        @dbus_property(access=PropertyAccess.READ)
        def SupportedUriSchemes(self) -> "as":
            return ["file", "http", "https"]

        @dbus_property(access=PropertyAccess.READ)
        def SupportedMimeTypes(self) -> "as":
            return ["video/mp4", "video/x-matroska", "video/webm", "video/quicktime"]

    class Player(ServiceInterface):
        def __init__(self):
            super().__init__("org.mpris.MediaPlayer2.Player")

        @method()
        def Next(self):
            act("Next")

        @method()
        def Previous(self):
            act("Previous")

        @method()
        def Pause(self):
            act("Pause")

        @method()
        def PlayPause(self):
            act("PlayPause")

        @method()
        def Stop(self):
            act("Stop")

        @method()
        def Play(self):
            act("Play")

        @method()
        def Seek(self, offset: "x"):
            view = st["view"]
            if view and view["can_seek"]:
                secs = max(0, (current_position() + offset) // 1_000_000)
                spawn(call(cast_bin, "seek", str(secs)))

        @method()
        def SetPosition(self, track: "o", position: "x"):
            view = st["view"]
            if view and view["can_seek"] and track == view["track"] and 0 <= position <= view["length"]:
                spawn(call(cast_bin, "seek", str(position // 1_000_000)))

        @method()
        def OpenUri(self, uri: "s"):
            target = urllib.parse.unquote(uri[7:]) if uri.startswith("file://") else uri
            if target.startswith(("/", "http://", "https://")):
                spawn(call(cast_bin, "play", target))

        @dbus_signal()
        def Seeked(self, position) -> "x":
            return position

        @dbus_property(access=PropertyAccess.READ)
        def PlaybackStatus(self) -> "s":
            return st["view"]["status"] if st["view"] else "Stopped"

        @dbus_property(access=PropertyAccess.READ)
        def Rate(self) -> "d":
            return 1.0

        @dbus_property(access=PropertyAccess.READ)
        def MinimumRate(self) -> "d":
            return 1.0

        @dbus_property(access=PropertyAccess.READ)
        def MaximumRate(self) -> "d":
            return 1.0

        @dbus_property(access=PropertyAccess.READ)
        def Metadata(self) -> "a{sv}":
            return metadata_variants(st["view"])

        @dbus_property()
        def Volume(self) -> "d":
            view = st["view"]
            return view["volume"] if view and view["volume"] is not None else 1.0

        @Volume.setter
        def Volume(self, value: "d"):
            view = st["view"]
            if view and view["volume"] is not None:
                spawn(call(beam, "vol", str(round(max(0.0, min(1.0, value)) * 100))))

        @dbus_property(access=PropertyAccess.READ)
        def Position(self) -> "x":
            return current_position()

        @dbus_property(access=PropertyAccess.READ)
        def CanGoNext(self) -> "b":
            return bool(st["view"] and st["view"]["can_next"])

        @dbus_property(access=PropertyAccess.READ)
        def CanGoPrevious(self) -> "b":
            return bool(st["view"] and st["view"]["can_prev"])

        @dbus_property(access=PropertyAccess.READ)
        def CanPlay(self) -> "b":
            return st["view"] is not None

        @dbus_property(access=PropertyAccess.READ)
        def CanPause(self) -> "b":
            return st["view"] is not None

        @dbus_property(access=PropertyAccess.READ)
        def CanSeek(self) -> "b":
            return bool(st["view"] and st["view"]["can_seek"])

        @dbus_property(access=PropertyAccess.READ)
        def CanControl(self) -> "b":
            return True

    def metadata_variants(view):
        if not view:
            return {"mpris:trackid": Variant("o", NO_TRACK)}
        return {k: Variant(sig, v) for k, sig, v in metadata_fields(view)}

    def current_position():
        """The cast position, counted on from its last report while playing."""
        view = st["view"]
        if not view or view["source"] != "cast":
            return 0
        pos = view["position"]
        if view["status"] == "Playing" and st["cast"].get("state") == "playing":
            pos += int((time.monotonic() - st["pos_at"]) * 1_000_000)
        return min(pos, view["length"]) if view["length"] else pos

    root, player = Root(), Player()
    bus.export(OBJECT_PATH, root)
    bus.export(OBJECT_PATH, player)

    props = ("PlaybackStatus", "Metadata", "CanGoNext", "CanGoPrevious", "CanPlay", "CanPause", "CanSeek", "Volume")
    last = {}

    def snapshot():
        view = st["view"]
        return {
            "PlaybackStatus": Variant("s", view["status"] if view else "Stopped"),
            "Metadata": Variant("a{sv}", metadata_variants(view)),
            "CanGoNext": Variant("b", bool(view and view["can_next"])),
            "CanGoPrevious": Variant("b", bool(view and view["can_prev"])),
            "CanPlay": Variant("b", view is not None), "CanPause": Variant("b", view is not None),
            "CanSeek": Variant("b", bool(view and view["can_seek"])),
            "Volume": Variant("d", view["volume"] if view and view["volume"] is not None else 1.0),
        }

    def update():
        prev = st["view"]
        app = st["tv"].get("app")
        if app != st["app"]:  # a new app in front: assume it's playing until a key says otherwise
            st["app"], st["assumed"] = app, "Playing"
        view = decide(st["cast"], st["tv"], backend, st["assumed"], sonos)
        expected = current_position()
        st["view"] = view
        st["pos_at"] = time.monotonic()
        snap = snapshot()
        changed = {k: snap[k].value for k in props if last.get(k) != (snap[k].signature, repr(snap[k].value))}
        for k in props:
            last[k] = (snap[k].signature, repr(snap[k].value))
        if changed:
            player.emit_properties_changed(changed)
        if view and prev and view["source"] == prev["source"] == "cast" and view["track"] == prev["track"] \
                and abs(view["position"] - expected) > 3_000_000:
            player.Seeked(view["position"])
        spawn(own(view is not None))

    async def request_player_name():
        reply = await bus.request_name(BUS_NAME, NameFlag.DO_NOT_QUEUE)
        return reply in (RequestNameReply.PRIMARY_OWNER, RequestNameReply.ALREADY_OWNER)

    player_name = BusName(request_player_name, lambda: bus.release_name(BUS_NAME))

    async def own(want):
        await player_name.want(want, BUS_NAME)

    async def watch_cast():
        """Follow the cast service while it runs; never start it (that's `cast watch`'s job)."""
        while True:
            if not os.path.exists(CAST_SOCK):
                await asyncio.sleep(CAST_SOCK_CHECK)
                continue
            try:
                reader, writer = await asyncio.open_unix_connection(CAST_SOCK, limit=4 << 20)
            except OSError:
                await asyncio.sleep(CAST_SOCK_CHECK)
                continue
            try:
                writer.write(b'{"cmd": "watch"}\n')
                await writer.drain()
                while line := await reader.readline():
                    try:
                        cs = json.loads(line)
                    except ValueError:
                        continue
                    was = st["cast"].get("state") in CAST_ACTIVE
                    st["cast"] = cs if isinstance(cs, dict) else {}
                    update()
                    if was and st["cast"].get("state") not in CAST_ACTIVE:
                        tv_wake.set()  # see what the TV went back to
            except (OSError, ValueError):
                pass
            finally:
                writer.close()
            st["cast"] = {}
            update()
            await asyncio.sleep(CAST_SOCK_CHECK)

    async def watch_tv():
        """Ask the TV now and then: every 10s while it's on, backing off to 2 min while it isn't."""
        backoff = Backoff(*TV_OFF_BACKOFF)
        while True:
            if fake_tv is not None:
                text, rc = fake_tv.replace("\\n", "\n"), 0
            else:
                text, rc = "", 1
                try:
                    p = await start(beam, "tv", "status", stdout=asyncio.subprocess.PIPE,
                                    stderr=asyncio.subprocess.DEVNULL)
                    out, _ = await communicate(p, 20)
                    text, rc = out.decode(errors="replace"), p.returncode
                except TimeoutError:
                    pass
                except OSError as e:
                    log("can't run beam:", e)
            st["tv"] = parse_tv_status(text, rc)
            update()
            if st["tv"]["on"]:
                backoff.reset()
                wait = TV_ON_INTERVAL
            else:
                wait = backoff.next()
            tv_wake.clear()
            try:
                await asyncio.wait_for(tv_wake.wait(), wait)
                await asyncio.sleep(1.5)  # let a key or a cast settle before asking
            except TimeoutError:
                pass

    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        loop.add_signal_handler(sig, stop.set)
    update()
    workers = [asyncio.create_task(watch_cast(), name="watch_cast")]
    # A DLNA TV or a Chromecast has nothing to ask, and one over HDMI-CEC doesn't say what plays
    # (and asking every 10 s would keep its adapter busy)
    if backend not in (*CAST_ONLY, "cec"):
        workers.append(asyncio.create_task(watch_tv(), name="watch_tv"))
    bus_gone = asyncio.create_task(bus.wait_for_disconnect())
    rc = await supervise(stop, workers, bus_gone)
    player_name.close()
    for t in [*workers, bus_gone, *tasks]:
        t.cancel()
    if bus.connected:
        bus.disconnect()
    return rc


def main():
    if len(sys.argv) > 1 and sys.argv[1] in ("-h", "--help", "help"):
        print(__doc__.strip())
        return 0
    try:
        return asyncio.run(run())
    except KeyboardInterrupt:
        return 0
    except Exception as e:  # no session bus, say
        log(e)
        return 1


if __name__ == "__main__":
    sys.exit(tvcommon.run_logged("mpris", main))
