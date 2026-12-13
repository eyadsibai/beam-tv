"""A broadcast (#139): one video on several TVs at once, of any make. The cast service against
simulators (two DLNA renderers and, when aiohttp or uv is there, the Samsung simulator, each on
its own loopback address), and its pieces in-process with stand-ins for Google Cast and the TVs'
own tools. Nothing here reaches a real TV, the real settings or a running cast service: HOME and
XDG_* are a sandbox, BEAM_TV, LGTV_HOST and CAST_HOST are blank, and the service listens on a
free port of its own."""
import atexit
import contextlib
import importlib.util
import io
import json
import os
import pathlib
import random
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.request
from importlib.machinery import SourceFileLoader
from unittest import mock

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
CAST = ROOT / ".local" / "bin" / "cast"
SIM_DIR = ROOT / "tests" / "sim"
sys.path.insert(0, str(SIM_DIR))
import dlna_sim  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

# Short: a Unix socket's path has room for 104 bytes on macOS
_SANDBOX = tempfile.mkdtemp(prefix="bbc-", dir="/tmp" if os.path.isdir("/tmp") else None)
atexit.register(shutil.rmtree, _SANDBOX, ignore_errors=True)  # also when this was only imported, to list its tests
SANDBOX_ENV = {"HOME": os.path.join(_SANDBOX, "home"), "XDG_CONFIG_HOME": os.path.join(_SANDBOX, "config"),
               "XDG_STATE_HOME": os.path.join(_SANDBOX, "state"), "XDG_RUNTIME_DIR": os.path.join(_SANDBOX, "run"),
               "XDG_CACHE_HOME": os.path.join(_SANDBOX, "cache"), "XDG_DATA_HOME": os.path.join(_SANDBOX, "data"),
               "BEAM_TV": "", "LGTV_HOST": "", "CAST_HOST": "", "SAMSUNGTV_HOST": "", "CAST_HWENC": "off"}
for _d in ("home", "config/beam", "state", "cache", "data"):
    os.makedirs(os.path.join(_SANDBOX, _d), exist_ok=True)
os.makedirs(SANDBOX_ENV["XDG_RUNTIME_DIR"], mode=0o700)


def load_cast():
    with mock.patch.dict(os.environ, SANDBOX_ENV):  # its socket and state are the sandbox's from the start
        spec = importlib.util.spec_from_loader("cast_broadcast", SourceFileLoader("cast_broadcast", str(CAST)))
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
    return mod


cast = load_cast()
REAL_LOG = cast.log  # (the unit tests quiet it; the privacy test uses it as it is)
assert cast.SOCK.startswith(_SANDBOX)


def tearDownModule():
    shutil.rmtree(_SANDBOX, ignore_errors=True)


def wait_for(pred, timeout=30, what="the condition"):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        v = pred()
        if v:
            return v
        time.sleep(0.2)
    raise AssertionError(f"timed out waiting for {what}")


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def ports_free(host, tcp=()):
    socks = []
    try:
        for port in tcp:
            s = socket.socket()
            socks.append(s)
            s.bind((host, port))
        u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        socks.append(u)
        u.bind((host, 1900))
        return True
    except OSError:
        return False
    finally:
        for s in socks:
            s.close()


def loopback(tcp=()):
    """A free address of its own in 127.0.0.0/8 (Linux: all of it is loopback), away from
    127.0.0.1, whose SSDP port other tests use."""
    rnd = random.Random()
    for _ in range(50):
        host = f"127.{rnd.randint(64, 250)}.{rnd.randint(0, 255)}.{rnd.randint(1, 254)}"
        if ports_free(host, tcp):
            return host
    raise unittest.SkipTest("no free loopback address for a simulator")


def avt(sim):
    """A simulator's DLNA player: a dlna_sim Renderer's, or the Samsung simulator's."""
    if isinstance(sim, dlna_sim.Renderer):
        return sim.state()
    with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(
            f"http://{sim['host']}:9197/_sim/state", timeout=5) as r:
        return json.loads(r.read())["dlna"]


def sim_set(sim, **changes):
    if isinstance(sim, dlna_sim.Renderer):
        return sim.set(changes)
    req = urllib.request.Request(f"http://{sim['host']}:9197/_sim/set", data=json.dumps(changes).encode(),
                                 method="POST")
    urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req, timeout=5).read()


@unittest.skipUnless(sys.platform.startswith("linux"), "needs addresses of their own in 127.0.0.0/8 (Linux)")
@unittest.skipUnless(shutil.which("ffmpeg") and shutil.which("ffprobe"), "needs ffmpeg")
class BroadcastOnSimulators(unittest.TestCase):
    """`cast play --to/--all` and the group's commands, the real cast service against simulators."""

    @classmethod
    def setUpClass(cls):
        cls.dir = pathlib.Path(tempfile.mkdtemp(prefix="bb-", dir=_SANDBOX))
        cls.bin = cls.dir / "bin"
        cls.bin.mkdir()
        # A video no TV plays as it is (MPEG-4 Part 2 in AVI): it has to be converted
        cls.clip = str(cls.dir / "holiday clip.avi")
        subprocess.run(["ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=10", "-f", "lavfi",
                        "-i", "sine=frequency=440", "-t", "90", "-c:v", "mpeg4", "-c:a", "mp3", cls.clip],
                       check=True, timeout=120)
        # ffmpeg, counted; beam, recorded (the service wakes TVs and opens apps with it), failing
        cls.ffmpeg_log, cls.beam_log = cls.dir / "ffmpeg.log", cls.dir / "beam.log"
        (cls.bin / "ffmpeg").write_text(f'#!/bin/sh\necho "$*" >> "{cls.ffmpeg_log}"\nexec "{shutil.which("ffmpeg")}" "$@"\n')
        (cls.bin / "beam").write_text(f'#!/bin/sh\necho "BEAM_TV=$BEAM_TV $*" >> "{cls.beam_log}"\nexit 1\n')
        for f in cls.bin.iterdir():
            f.chmod(0o755)
        cls.sims, cls.procs = {}, []
        for name, label in (("living", "LG"), ("bedroom", "DLNA TV")):
            for _ in range(10):
                try:
                    cls.sims[name] = dlna_sim.Renderer(loopback(), label)
                    break
                except OSError:  # another run took the address meanwhile
                    continue
        cls.samsung = cls.start_samsung()
        cls.off = loopback()  # nothing there: an LG that's off and doesn't wake
        lines = [f'BEAM_TV_living="lg {cls.sims["living"].host}"', f'BEAM_TV_bedroom="dlna {cls.sims["bedroom"].host}"']
        if cls.samsung:
            cls.sims["lounge"] = cls.samsung
            lines.append(f'BEAM_TV_lounge="samsung {cls.samsung["host"]}"')
        lines += [f'BEAM_TV_den="lg {cls.off}"', 'BEAM_TV_desk="cec"']
        (pathlib.Path(SANDBOX_ENV["XDG_CONFIG_HOME"]) / "beam" / "config").write_text("\n".join(lines) + "\n")
        cls.env = {k: v for k, v in os.environ.items() if not k.startswith(("BEAM_", "SAMSUNGTV_", "LGTV_"))}
        cls.env.update(SANDBOX_ENV, PATH=f"{cls.bin}{os.pathsep}{os.environ.get('PATH', '')}",
                       DLNA_PORT=str(free_port()), NO_PROXY="*", BEAM_NO_DISCOVERY="1")

    @classmethod
    def start_samsung(cls):
        """The Samsung simulator, with its DLNA player, as a child process; None when it can't run."""
        try:
            import aiohttp  # noqa: F401
            argv = [sys.executable, "-B", str(SIM_DIR / "samsungtv_sim.py")]
        except ImportError:
            if not shutil.which("uv"):
                return None
            argv = ["uv", "run", "-q", "--script", str(SIM_DIR / "samsungtv_sim.py")]
        host = loopback(tcp=(8001, 8002, 9197))
        proc = subprocess.Popen([*argv, "--host", host], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        cls.procs.append(proc)
        first = []
        reader = threading.Thread(target=lambda: first.append(proc.stdout.readline()), daemon=True)
        reader.start()
        reader.join(120)
        if not first or "Samsung Tizen simulator" not in first[0]:
            return None
        threading.Thread(target=proc.stdout.read, daemon=True).start()
        return {"host": host}

    @classmethod
    def tearDownClass(cls):
        with contextlib.suppress(Exception):
            subprocess.run([sys.executable, "-B", str(CAST), "quit"], check=False, env=cls.env, capture_output=True, timeout=30)
        for sim in cls.sims.values():
            if isinstance(sim, dlna_sim.Renderer):
                sim.close()
        for p in cls.procs:
            p.terminate()
            try:
                p.wait(10)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()
            p.stdout.close()

    def setUp(self):
        for sim in self.sims.values():
            sim_set(sim, clear=True, refuse=False)
        self.ffmpeg_log.write_text("")
        self.beam_log.write_text("")

    def cast(self, *args, input=None, check=True):
        r = subprocess.run([sys.executable, "-B", str(CAST), *args], check=False, env=self.env, capture_output=True, text=True,
                           timeout=90, input=input, stdin=None if input is not None else subprocess.DEVNULL)
        if check and r.returncode:
            raise AssertionError(f"cast {' '.join(args)} failed: {r.stderr}")
        return r

    def status(self):
        return json.loads(self.cast("status", "--json").stdout)

    def tvs(self):
        return {t["name"]: t for t in self.status().get("group", [])}

    def conversions(self):
        """ffmpeg runs that made a stream for the TVs (not a probe or subtitles)."""
        return [ln for ln in self.ffmpeg_log.read_text().splitlines() if "pipe:1" in ln]

    def wait_states(self, want, timeout=45):
        return wait_for(lambda: (lambda t: t if all(t.get(n, {}).get("state") == s for n, s in want.items()) else None)(
            self.tvs()), timeout, f"the TVs to be {want}")

    def fetched(self, name, n=1):
        """The TV's fetches, once n of them have read the whole stream."""
        return wait_for(lambda: (lambda f: f if len([x for x in f if x["done"]]) >= n else None)(
            avt(self.sims[name])["fetches"]), 45, f"{name} to fetch the stream")

    def test_one_video_on_every_tv_converted_once_and_steered_together(self):
        r = self.cast("play", "--all", "--stdin", input=self.clip + "\n")
        self.assertIn("cast: skipping desk: it's controlled over HDMI-CEC", r.stderr)
        playing = [n for n in self.sims]
        tvs = self.wait_states({**{n: "playing" for n in playing}, "den": "error"}, timeout=60)
        self.assertEqual(tvs["desk"]["state"], "skipped")
        self.assertIn("didn't answer DLNA discovery", tvs["den"]["message"])
        # The LG that's off was woken, the way its kind is: `beam tv on` for that TV
        self.assertIn("BEAM_TV=den tv on", self.beam_log.read_text())
        # One stream for every TV: each fetched all of it, the same bytes, converted once
        sizes = {n: [f for f in self.fetched(n) if f["done"]][0] for n in playing}
        self.assertTrue(all(f["status"] == 200 and f["bytes"] > 10000 for f in sizes.values()), sizes)
        self.assertEqual(len({f["bytes"] for f in sizes.values()}), 1, sizes)
        self.assertEqual(len(self.conversions()), 1, self.conversions())
        # How far apart the TVs were told to play (their clocks start then): the drift Beam adds
        plays = [next(t for a, t in avt(s)["action_times"] if a == "Play") for s in self.sims.values()]
        drift = max(plays) - min(plays)
        sys.stderr.write(f"\n  broadcast: Play reached {len(plays)} simulators {drift * 1000:.0f} ms apart\n")
        self.assertLess(drift, 2)
        st = self.status()
        self.assertEqual((st["state"], st["leader"], st["queue"][0]["title"]), ("playing", "living", "holiday clip.avi"))

        self.cast("pause")
        wait_for(lambda: all(avt(s)["state"] == "PAUSED_PLAYBACK" for s in self.sims.values()), 15, "all paused")
        self.assertEqual(self.status()["state"], "paused")
        self.cast("resume")
        wait_for(lambda: all(avt(s)["state"] == "PLAYING" for s in self.sims.values()), 15, "all playing again")

        # A converted stream starts again from the new point: once more, for all of them
        self.cast("seek", "40")
        uris = wait_for(lambda: (lambda u: u if all("t=40" in x for x in u) else None)(
            [avt(s)["uri"] for s in self.sims.values()]), 20, "every TV to get the stream from 0:40")
        self.assertEqual(len(set(uris)), 1)  # the same stream
        for n in playing:
            self.fetched(n, 2)
        self.assertEqual(len(self.conversions()), 2)
        self.assertIn("-ss 40", self.conversions()[-1])
        self.wait_states({n: "playing" for n in playing})

        # resync: everyone to where the leader is, the stream made once more
        self.cast("resync")
        wait_for(lambda: len(self.conversions()) == 3, 20, "the stream made again from the leader's position")
        self.wait_states({n: "playing" for n in playing})

        self.cast("stop")
        wait_for(lambda: all(avt(s)["state"] == "STOPPED" for s in self.sims.values()), 15, "all stopped")
        st = self.status()
        self.assertEqual(st["state"], "stopped")
        # Play again after a stop: the broadcast starts again, on every TV
        self.cast("resume")
        self.wait_states({n: "playing" for n in playing})
        self.cast("stop")
        wait_for(lambda: all(avt(s)["state"] == "STOPPED" for s in self.sims.values()), 15, "all stopped again")
        # Neither the video's path nor its name went into the service's log or a command line it ran
        log = (pathlib.Path(SANDBOX_ENV["XDG_STATE_HOME"]) / "cast" / "daemon.log").read_text()
        self.assertNotIn("holiday", log)
        self.assertNotIn("holiday", self.beam_log.read_text())

    def test_a_tv_that_fails_leaves_the_others_playing(self):
        sim_set(self.sims["bedroom"], refuse=True)
        self.cast("play", "--to", "bed,living", "--stdin", input=self.clip + "\n")
        tvs = self.wait_states({"living": "playing", "bedroom": "error"})
        self.assertEqual(list(tvs), ["bedroom", "living"])  # in --to's order
        self.assertEqual(tvs["bedroom"]["message"], "The TV refused the video")
        self.assertEqual(self.status()["leader"], "living")
        self.fetched("living")
        self.cast("pause")
        wait_for(lambda: avt(self.sims["living"])["state"] == "PAUSED_PLAYBACK", 15, "living paused")
        self.cast("stop")

    def test_what_a_broadcast_cant_do(self):
        def fails(*args, input=None):
            r = self.cast(*args, input=input, check=False)
            self.assertNotEqual(r.returncode, 0)
            return r.stderr
        self.assertIn("a broadcast plays one video now", fails("add", "--to", "living", self.clip))
        self.assertIn("one video at a time", fails("play", "--all", self.clip, self.clip))
        self.assertIn("no TV called 'attic'", fails("play", "--to", "living,attic", self.clip))
        self.assertIn("none of those TVs can take a video", fails("play", "--to", "desk", self.clip))
        self.assertIn("--to or --all, not both", fails("play", "--to", "living", "--all", self.clip))
        self.assertIn("--to takes the TVs' names", fails("play", self.clip, "--to"))


# ---------- the pieces, in-process ----------

class FakeLink:
    """A CastLink without a process: records requests."""

    def __init__(self, host, **_):
        self.host, self.calls, self.model, self.closed = host, [], "Chromecast Ultra", False
        self.status = {"state": "PLAYING", "position": 7.0, "duration": 90.0}

    def alive(self):
        return not self.closed

    def call(self, cmd, timeout=30, **args):
        self.calls.append((cmd, args))
        return {"ok": True, **(self.status if cmd == "status" else {})}

    def soft(self, cmd, timeout=30, **args):
        return self.call(cmd, timeout, **args)

    def close(self):
        self.closed = True

    def sent(self, cmd):
        return [a for c, a in self.calls if c == cmd]


class GroupPieces(unittest.TestCase):
    """Group, Target and SharedStream with stand-ins: DLNA answered by a recorder, Google Cast by
    FakeLink, beam by a fake run."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp(dir=_SANDBOX)
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.soaps, self.runs, self.links = [], [], []
        self.positions = {}
        self.app_fails = set()

        def soap(ctrl, service, action, args, timeout=10, soft=False):
            self.soaps.append((ctrl, action, dict(args)))
            return "<ok/>"

        def fake_run(cmd, timeout=60, env=None, input=None):
            self.runs.append({"cmd": cmd, "tv": (env or {}).get("BEAM_TV"), "input": input})
            failed = cmd[:3] == ["beam", "tv", "youtube"] and (env or {}).get("BEAM_TV") in self.app_fails
            return subprocess.CompletedProcess(cmd, 1 if failed else 0, "", "")

        links = self.links

        class Link(FakeLink):  # a class, as the service checks isinstance(ctrl, CastLink)
            def __init__(self, host, **kw):
                super().__init__(host)
                links.append(self)

        self.probe = mock.Mock(return_value={"format": {"format_name": "avi", "duration": "90"}, "streams": [
            {"index": 0, "codec_type": "video", "codec_name": "mpeg4", "pix_fmt": "yuv420p", "width": 640, "height": 360},
            {"index": 1, "codec_type": "audio", "codec_name": "mp3"}]})
        self.resolve = mock.Mock(return_value={
            "title": "A talk", "duration": 90, "live": False, "inputs": [("https://media.example/v.mp4?sig=SECRET", {})],
            "v": {"codec_name": "h264", "width": 1280, "height": 720}, "a": {"codec_name": "aac"}})
        patches = [
            mock.patch.dict(os.environ, SANDBOX_ENV),
            mock.patch.object(cast, "RUNTIME", self.tmp),
            mock.patch.object(cast, "POSITIONS", os.path.join(self.tmp, "positions.json")),
            mock.patch.object(cast.dlna, "find_service", side_effect=lambda host, st: f"http://{host}:1/avt"),
            mock.patch.object(cast.dlna, "soap", side_effect=soap),
            mock.patch.object(cast.dlna, "transport_state", return_value="PLAYING"),
            mock.patch.object(cast.dlna, "position", side_effect=lambda ctrl: (self.positions.get(ctrl, 5), 90)),
            mock.patch.object(cast.dlna, "host_addresses", side_effect=lambda h: {h}),
            mock.patch.object(cast.tvcommon, "local_ip_for", return_value="192.168.1.5"),
            mock.patch.object(cast, "CastLink", Link),
            mock.patch.object(cast, "run", side_effect=fake_run),
            mock.patch.object(cast, "probe", self.probe),
            mock.patch.object(cast, "resolve_link", self.resolve),
            mock.patch.object(cast, "youtube_title", return_value=""),
            mock.patch.object(cast, "log"),
        ]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)
        self.video = os.path.join(self.tmp, "a.avi")
        pathlib.Path(self.video).write_bytes(b"not really a video")

    def group(self, src, members, kind="file"):
        g = cast.Group({"src": src, "kind": kind, "title": os.path.basename(src), "subs": True},
                       {"group": [{"name": n, "kind": k, "host": h, "via": v} for n, k, h, v in members],
                        "skipped": [{"name": "desk", "kind": "cec", "why": "HDMI-CEC"}]})
        self.addCleanup(g.end)
        g.start()
        return g

    def targets(self, g):
        return {t.name: t for t in g.targets}

    def dlna_uri(self, host):
        return [a["CurrentURI"] for c, act, a in self.soaps if act == "SetAVTransportURI" and host in c]

    def test_each_kind_goes_its_own_way_and_each_format_is_made_once(self):
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna"), ("kitchen", "chromecast", "10.0.0.3", "chromecast"),
                                    ("bedroom", "dlna", "10.0.0.4", "dlna"), ("lounge", "samsung", "10.0.0.5", "dlna")])
        wait_for(lambda: all(t.state == "playing" for t in g.targets), 15, "every TV playing")
        self.probe.assert_called_once()  # probed once for all of them
        self.assertEqual(sorted(g.plans), ["cast", "dlna"])
        dlna_plan, cast_plan = g.plans["dlna"], g.plans["cast"]
        self.assertEqual((dlna_plan["mode"], cast_plan["mode"]), ("stream", "stream"))
        self.assertNotIn("mime", dlna_plan["stream"])  # Matroska for DLNA ...
        self.assertEqual(cast_plan["stream"]["mime"], cast.CAST_STREAM_MIME)  # ... fragmented MP4 for Google Cast
        # Every DLNA TV gets the one stream, whatever its make
        uris = {h: self.dlna_uri(h) for h in ("10.0.0.2", "10.0.0.4", "10.0.0.5")}
        self.assertEqual({u[0] for u in uris.values()},
                         {f"http://192.168.1.5:{cast.PORT}/stream/{dlna_plan['token']}/video.mkv?t=0"})
        (load,) = self.links[0].sent("load")
        self.assertEqual(load["url"], f"http://192.168.1.5:{cast.PORT}/stream/{cast_plan['token']}/video.mp4?t=0")
        self.assertIs(cast.MEDIA.shared_entry(dlna_plan["token"]), dlna_plan)
        snap = g.snapshot()
        self.assertEqual([(r["name"], r["state"]) for r in snap["group"]],
                         [("living", "playing"), ("kitchen", "playing"), ("bedroom", "playing"), ("lounge", "playing"),
                          ("desk", "skipped")])
        self.assertEqual((snap["state"], snap["leader"]), ("playing", "living"))
        self.assertEqual(g.ips(), {"10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5"})
        # Group control reaches every TV, each its own way
        g.pause()
        self.assertEqual(len(self.links[0].sent("pause")), 1)
        self.assertEqual(sum(act == "Pause" for _, act, _ in self.soaps), 3)
        g.end()
        self.assertIsNone(cast.MEDIA.shared_entry(dlna_plan["token"]))
        self.assertTrue(self.links[0].closed)

    def test_a_youtube_link_opens_in_each_tvs_youtube_app_and_the_others_get_a_cast(self):
        link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=30"
        self.app_fails.add("lounge")  # its YouTube app didn't take it: cast instead
        g = self.group(link, [("living", "lg", "10.0.0.2", "dlna"), ("kitchen", "chromecast", "10.0.0.3", "chromecast"),
                              ("bedroom", "dlna", "10.0.0.4", "dlna"), ("lounge", "samsung", "10.0.0.5", "dlna")], kind="url")
        wait_for(lambda: all(t.state in ("playing", "starting") for t in g.targets), 15, "every TV going")
        tv = self.targets(g)
        self.assertEqual((tv["living"].mode, tv["kitchen"].mode, tv["bedroom"].mode, tv["lounge"].mode),
                         ("tvapp", "app", "stream", "stream"))
        apps = [r for r in self.runs if r["cmd"][:3] == ["beam", "tv", "youtube"]]
        self.assertEqual([(r["cmd"], r["tv"], r["input"]) for r in apps],
                         [(["beam", "tv", "youtube", "--stdin"], t, link + "\n") for t in ("living", "lounge")]
                         if apps[0]["tv"] == "living" else
                         [(["beam", "tv", "youtube", "--stdin"], t, link + "\n") for t in ("lounge", "living")])
        self.assertEqual(self.links[0].sent("youtube"), [{"video": "dQw4w9WgXcQ"}])
        self.resolve.assert_called_once()  # yt-dlp once, for both TVs that get a cast
        self.assertEqual(self.dlna_uri("10.0.0.4"), self.dlna_uri("10.0.0.5"))
        # The link (and the address yt-dlp found, with its signature) is on no command line
        for r in self.runs:
            self.assertFalse(any("youtube.com" in a or "SECRET" in a for a in r["cmd"]), r)
        self.assertNotIn("SECRET", json.dumps(g.plans["dlna"]["stream"]["inputs"]))
        # The leader is the first TV whose position is known: not one in its own YouTube app
        self.assertEqual(g.snapshot()["leader"], "kitchen")
        g.pause()
        self.assertIn((["beam", "tv", "pause"], "living"), [(r["cmd"], r["tv"]) for r in self.runs])

    def test_resync_seeks_the_others_to_the_leader(self):
        src = os.path.join(self.tmp, "a.mp4")
        pathlib.Path(src).write_bytes(b"x")
        self.probe.return_value = {"format": {"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration": "90"}, "streams": [
            {"index": 0, "codec_type": "video", "codec_name": "h264", "pix_fmt": "yuv420p", "width": 640, "height": 360},
            {"index": 1, "codec_type": "audio", "codec_name": "aac"}]}
        g = self.group(src, [("living", "lg", "10.0.0.2", "dlna"), ("bedroom", "dlna", "10.0.0.4", "dlna"),
                             ("kitchen", "chromecast", "10.0.0.3", "chromecast")])
        wait_for(lambda: all(t.state == "playing" for t in g.targets), 15, "every TV playing")
        self.assertEqual(g.plans["dlna"]["mode"], "direct")  # an MP4 every one of them plays as it is
        self.assertEqual(g.plans["cast"]["mode"], "direct")
        self.positions["http://10.0.0.2:1/avt"] = 42
        self.soaps.clear()
        g.resync()
        seeks = [(c, a["Target"]) for c, act, a in self.soaps if act == "Seek"]
        self.assertEqual(seeks, [("http://10.0.0.4:1/avt", "0:00:42")])  # not the leader itself
        self.assertEqual(self.links[0].sent("seek")[-1], {"t": 42})
        # A leader that fails hands over to the next TV playing
        self.targets(g)["living"].fail("Lost the TV")
        self.assertEqual(g.snapshot()["leader"], "bedroom")

    def test_one_tv_failing_leaves_the_rest(self):
        real = cast.dlna.find_service.side_effect

        def find(host, st):
            if host == "10.0.0.9":
                raise SystemExit("dlna: 10.0.0.9 didn't answer DLNA discovery. Is the TV on?\nmore")
            return real(host, st)
        cast.dlna.find_service.side_effect = find
        g = self.group(self.video, [("den", "dlna", "10.0.0.9", "dlna"), ("living", "lg", "10.0.0.2", "dlna")])
        wait_for(lambda: self.targets(g)["living"].state == "playing", 15, "living playing")
        den = self.targets(g)["den"]
        self.assertEqual(den.state, "error")
        self.assertEqual(den.message, "10.0.0.9 didn't answer DLNA discovery. Is the TV on? more")
        self.assertFalse([r for r in self.runs if r["tv"] == "den"])  # a DLNA TV has nothing to wake it
        self.assertEqual(g.overall(), ("playing", ""))

    # ----- a TV still getting ready when the group is steered -----

    def held(self, host):
        """The TV at `host` answers discovery only once the returned event is set."""
        gate, real = threading.Event(), cast.dlna.find_service.side_effect
        self.addCleanup(gate.set)

        def find(h, st):
            if h == host:
                gate.wait(20)
            return real(h, st)
        cast.dlna.find_service.side_effect = find
        return gate

    def plays_at(self, g, name, ctrl, secs):
        self.positions[ctrl] = secs
        wait_for(lambda: self.targets(g)[name].position == secs, 10, f"{name} at {secs}s")

    def test_a_stop_reaches_a_tv_still_getting_ready_and_it_never_plays(self):
        gate = self.held("10.0.0.9")
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna"), ("den", "dlna", "10.0.0.9", "dlna")])
        wait_for(lambda: self.targets(g)["living"].state == "playing", 15, "living playing")
        g.stop()
        gate.set()  # den answers now, after the stop
        time.sleep(2)
        den = self.targets(g)["den"]
        self.assertEqual(den.state, "stopped")
        self.assertEqual(self.dlna_uri("10.0.0.9"), [])
        self.assertFalse([a for c, a, _ in self.soaps if "10.0.0.9" in c and a == "Play"])
        self.assertEqual(g.overall(), ("stopped", ""))
        self.assertEqual(g.intent, "stopped")
        # Its stream is gone for good: a TV asking for it is told so, and no ffmpeg starts
        ss = g.plans["dlna"]["shared"]
        self.assertTrue(ss.killed)
        self.assertIsNone(ss.attach("10.0.0.9"))
        self.assertEqual(ss.runs, 0)

    def test_a_pause_holds_a_tv_still_getting_ready_and_on_resume_it_joins_where_the_leader_is(self):
        gate = self.held("10.0.0.9")
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna"), ("den", "dlna", "10.0.0.9", "dlna")])
        wait_for(lambda: self.targets(g)["living"].state == "playing", 15, "living playing")
        self.plays_at(g, "living", "http://10.0.0.2:1/avt", 40)
        g.pause()
        gate.set()
        den = self.targets(g)["den"]
        wait_for(lambda: den.message.startswith("Waiting"), 10, "den waiting")
        time.sleep(1.5)
        self.assertEqual((den.state, self.dlna_uri("10.0.0.9")), ("connecting", []))  # held, not playing
        g.resume()
        wait_for(lambda: self.dlna_uri("10.0.0.9"), 10, "den loaded")
        # Late: a conversion of its own from where living is, not the group's from the start
        (uri,) = self.dlna_uri("10.0.0.9")
        self.assertTrue(uri.endswith("/video.mkv?t=40"), uri)
        self.assertNotIn(g.plans["dlna"]["token"], uri)
        late = cast.MEDIA.shared_entry(uri.split("/")[4])
        self.assertEqual((late["offset"], late["shared"], late["late"]), (40, None, True))

    def test_a_late_tv_playing_a_file_seeks_to_the_leader(self):
        src = os.path.join(self.tmp, "a.mp4")
        pathlib.Path(src).write_bytes(b"x")
        self.probe.return_value = {"format": {"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration": "90"}, "streams": [
            {"index": 0, "codec_type": "video", "codec_name": "h264", "pix_fmt": "yuv420p", "width": 640, "height": 360},
            {"index": 1, "codec_type": "audio", "codec_name": "aac"}]}
        gate = self.held("10.0.0.9")
        g = self.group(src, [("living", "lg", "10.0.0.2", "dlna"), ("den", "dlna", "10.0.0.9", "dlna")])
        wait_for(lambda: self.targets(g)["living"].state == "playing", 15, "living playing")
        self.plays_at(g, "living", "http://10.0.0.2:1/avt", 40)
        gate.set()
        wait_for(lambda: [a for c, act, a in self.soaps if "10.0.0.9" in c and act == "Seek"], 15, "den seeking")
        self.assertEqual([a["Target"] for c, act, a in self.soaps if "10.0.0.9" in c and act == "Seek"], ["0:00:40"])

    def test_a_seek_while_a_tv_is_loading_reloads_it_with_the_new_stream(self):
        gate, real = threading.Event(), cast.dlna.soap.side_effect
        self.addCleanup(gate.set)

        def soap(ctrl, service, action, args, timeout=10, soft=False):
            if "10.0.0.9" in ctrl and action == "SetAVTransportURI" and not gate.is_set():
                gate.wait(20)
            return real(ctrl, service, action, args, timeout, soft)
        cast.dlna.soap.side_effect = soap
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna"), ("den", "dlna", "10.0.0.9", "dlna")])
        wait_for(lambda: self.targets(g)["living"].state == "playing", 15, "living playing")
        first = g.plans["dlna"]["token"]
        seek = threading.Thread(target=g.seek, args=("40",), daemon=True)
        seek.start()
        time.sleep(1)
        gate.set()
        seek.join(30)
        new = g.plans["dlna"]["token"]
        self.assertNotEqual(new, first)
        uris = self.dlna_uri("10.0.0.9")
        self.assertIn(first, uris[0])  # the load under way when the seek came ...
        self.assertTrue(uris[-1].endswith(f"/stream/{new}/video.mkv?t=40"), uris)  # ... then the new stream

    def mp4(self):
        src = os.path.join(self.tmp, "a.mp4")
        pathlib.Path(src).write_bytes(b"x")
        self.probe.return_value = {"format": {"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration": "90"}, "streams": [
            {"index": 0, "codec_type": "video", "codec_name": "h264", "pix_fmt": "yuv420p", "width": 640, "height": 360},
            {"index": 1, "codec_type": "audio", "codec_name": "aac"}]}
        return src

    def test_a_stop_while_a_tv_is_being_handed_the_video_stops_it_there(self):
        gate, real = threading.Event(), cast.dlna.soap.side_effect
        self.addCleanup(gate.set)

        def soap(ctrl, service, action, args, timeout=10, soft=False):
            if "10.0.0.9" in ctrl and action == "SetAVTransportURI":
                gate.wait(20)
            return real(ctrl, service, action, args, timeout, soft)
        cast.dlna.soap.side_effect = soap
        g = self.group(self.mp4(), [("living", "lg", "10.0.0.2", "dlna"), ("den", "dlna", "10.0.0.9", "dlna")])
        wait_for(lambda: self.targets(g)["living"].state == "playing", 15, "living playing")
        wait_for(lambda: self.targets(g)["den"].loaded, 10, "den being handed the file")
        token = g.plans["dlna"]["token"]
        stop = threading.Thread(target=g.stop, daemon=True)
        stop.start()
        time.sleep(1)
        gate.set()  # the TV takes the file only now, after the stop
        stop.join(30)
        time.sleep(1)  # (Play goes on a thread of its own)
        den = [act for c, act, _ in self.soaps if "10.0.0.9" in c]
        self.assertIn("SetAVTransportURI", den)
        self.assertEqual(den[-1], "Stop", den)  # stopped there, after anything that would play it
        self.assertEqual(self.targets(g)["den"].state, "stopped")
        self.assertIsNone(cast.MEDIA.shared_entry(token))  # the file isn't served any more

    def test_a_stop_while_a_cast_device_opens_its_youtube_app_stops_the_app(self):
        gate = threading.Event()
        self.addCleanup(gate.set)
        real_soft = FakeLink.soft

        def soft(link, cmd, timeout=30, **args):
            if cmd == "youtube":
                gate.wait(20)
            return real_soft(link, cmd, timeout, **args)
        with mock.patch.object(FakeLink, "soft", soft):
            g = self.group("https://www.youtube.com/watch?v=dQw4w9WgXcQ",
                           [("kitchen", "chromecast", "10.0.0.3", "chromecast")], kind="url")
            wait_for(lambda: self.links and self.targets(g)["kitchen"].loaded, 10, "the app opening")
            g.stop()
            gate.set()  # the app opens only now, after the stop ...

            def stopped_after_the_app():
                calls = [c for c, _ in self.links[0].calls]
                return "youtube" in calls and "stop" in calls[calls.index("youtube"):]
            wait_for(stopped_after_the_app, 10, "a stop to the device after its app opened")  # ... and is stopped
        self.assertEqual(self.targets(g)["kitchen"].state, "stopped")

    def test_a_tv_stopped_from_its_remote_gets_no_stop_from_the_group(self):
        # It has moved on: on a Cast device a Stop would end whatever plays now (a phone's YouTube, say)
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna"), ("kitchen", "chromecast", "10.0.0.3", "chromecast")])
        tv = self.targets(g)
        wait_for(lambda: all(t.state == "playing" for t in g.targets), 15, "every TV playing")
        cast.dlna.transport_state.return_value = "STOPPED"
        self.links[0].status = {"state": "STOPPED", "idle_reason": "INTERRUPTED"}
        wait_for(lambda: all(t.state == "stopped" for t in g.targets), 20, "both stopped from their remotes")
        self.assertEqual((tv["living"].loaded, tv["kitchen"].loaded), (False, False))
        self.soaps.clear()
        before = len(self.links[0].sent("stop"))
        g.stop()
        g.end()
        self.assertFalse([a for c, a, _ in self.soaps if a == "Stop"])
        self.assertEqual(len(self.links[0].sent("stop")), before)

    def test_pause_after_a_stop_does_nothing(self):
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna")])
        wait_for(lambda: self.targets(g)["living"].state == "playing", 15, "living playing")
        g.stop()
        g.pause()
        self.assertEqual((g.intent, g.overall()[0]), ("stopped", "stopped"))

    def test_a_seek_ends_a_late_tvs_own_conversion(self):
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna")])
        wait_for(lambda: self.targets(g)["living"].state == "playing", 15, "living playing")
        with mock.patch.object(cast.MEDIA, "kill_streams") as kill:
            g.seek("40")
        kill.assert_called()

    # ----- a conversion that fails, and what the log says -----

    def test_a_conversion_that_stops_partway_is_a_failure_and_the_position_is_kept(self):
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna")])
        living = self.targets(g)["living"]
        wait_for(lambda: living.state == "playing", 15, "living playing")
        self.plays_at(g, "living", "http://10.0.0.2:1/avt", 25)
        g.tick()  # remembers where it is
        self.assertTrue(cast.has_saved_position(self.video))
        ss = g.plans["dlna"]["shared"]
        with ss.cond:  # ffmpeg ended with an error, 25 s into 90
            ss.done, ss.ok = True, False
        cast.dlna.transport_state.return_value = "STOPPED"
        wait_for(lambda: living.state == "error", 15, "living failed")
        self.assertIn("conversion stopped partway", living.message)
        self.assertEqual(g.tick()[0], "error")
        self.assertTrue(cast.has_saved_position(self.video))  # not forgotten as if it had finished

    def test_a_stream_read_to_the_end_finishes(self):
        g = self.group(self.video, [("living", "lg", "10.0.0.2", "dlna")])
        living = self.targets(g)["living"]
        wait_for(lambda: living.state == "playing", 15, "living playing")
        ss = g.plans["dlna"]["shared"]
        with ss.cond:
            ss.done, ss.ok = True, True
            ss.finished.add("10.0.0.2")
        cast.dlna.transport_state.return_value = "STOPPED"
        wait_for(lambda: living.state == "finished", 15, "living finished")

    def test_the_log_names_the_tv_and_the_failure_never_the_file_or_the_video(self):
        secret = os.path.join(self.tmp, "holiday-secret.avi")
        pathlib.Path(secret).write_bytes(b"x")
        self.probe.side_effect = RuntimeError(f"ffprobe couldn't read {secret}")
        self.resolve.side_effect = RuntimeError("yt-dlp: ERROR: [youtube] dQw4w9WgXcQ: Video unavailable")
        err = io.StringIO()
        with mock.patch.object(cast, "log", REAL_LOG), contextlib.redirect_stderr(err):
            g = self.group(secret, [("living", "lg", "10.0.0.2", "dlna")])
            wait_for(lambda: g.targets[0].state == "error", 15, "the file failing")
            h = self.group("https://www.youtube.com/watch?v=dQw4w9WgXcQ", [("box", "dlna", "10.0.0.4", "dlna")],
                           kind="url")
            wait_for(lambda: h.targets[0].state == "error", 15, "the link failing")
        logged = err.getvalue()
        self.assertIn("broadcast: living (lg): error (RuntimeError)", logged)
        self.assertIn("broadcast: box (dlna): error (RuntimeError)", logged)
        for leak in ("holiday", "dQw4w9WgXcQ", "youtube.com"):
            self.assertNotIn(leak, logged)
        self.assertIn("holiday-secret", g.targets[0].message)  # the detail is in the status only


class SharedStreamTests(unittest.TestCase):
    """One ffmpeg, read by several TVs."""

    DATA = bytes(range(256)) * 24576  # 6 MiB

    def setUp(self):
        p = mock.patch.object(cast, "log")
        p.start()
        self.addCleanup(p.stop)

    def stream(self, expect=(), script=None):
        script = script or f"import sys; sys.stdout.buffer.write(bytes(range(256)) * {len(self.DATA) // 256})"
        p = mock.patch.object(cast.MEDIA, "ffmpeg", return_value=[sys.executable, "-c", script])
        p.start()
        self.addCleanup(p.stop)
        ss = cast.SharedStream({"inputs": [], "vargs": [], "aargs": []}, 0, expect)
        self.addCleanup(ss.kill)
        return ss

    def reader(self, ss, addr, out):
        rid = ss.attach(addr)
        self.assertIsNotNone(rid)
        t = threading.Thread(target=lambda: (ss.read(rid, out), ss.detach(rid)), daemon=True)
        t.start()
        return t

    def test_two_tvs_read_the_same_bytes_from_one_ffmpeg(self):
        ss = self.stream()
        a, b = io.BytesIO(), io.BytesIO()
        ta = self.reader(ss, "10.0.0.2", a)
        tb = self.reader(ss, "10.0.0.3", b)
        ta.join(20)
        tb.join(20)
        self.assertEqual(a.getvalue(), self.DATA)
        self.assertEqual(b.getvalue(), self.DATA)
        self.assertEqual(ss.runs, 1)

    def test_the_start_is_let_go_once_read_and_a_late_tv_is_told(self):
        # ffmpeg writes 4 MB, then the rest once the TV has read those: what's read is dropped
        # only when more comes, in steps of 4 MB or more
        first, go = 4 << 20, pathlib.Path(_SANDBOX) / "ffmpeg-go-on"
        self.addCleanup(go.unlink, missing_ok=True)
        script = f"""if True:
            import os, sys, time
            data, out = bytes(range(256)) * {len(self.DATA) // 256}, sys.stdout.buffer
            out.write(data[:{first}])
            out.flush()
            while not os.path.exists({str(go)!r}):
                time.sleep(0.02)
            out.write(data[{first}:])"""
        with mock.patch.object(cast, "BROADCAST_JOIN", 0):
            ss = self.stream(expect={"10.0.0.2"}, script=script)
            out = io.BytesIO()
            t = self.reader(ss, "10.0.0.2", out)
            wait_for(lambda: [r[0] for r in list(ss.readers.values())] == [first], 60, "the TV to read the first 4 MB")
            self.assertEqual(ss.base, 0)
            go.touch()
            t.join(60)
            wait_for(lambda: ss.done, 60, "ffmpeg to end")
            self.assertEqual(out.getvalue(), self.DATA)
            self.assertEqual(ss.base, first)
            self.assertIsNone(ss.attach("10.0.0.3"))

    def test_a_tv_that_stops_reading_is_let_go_and_the_rest_go_on(self):
        with mock.patch.object(cast, "BROADCAST_JOIN", 0), mock.patch.object(cast, "BROADCAST_WINDOW", 1 << 20), \
                mock.patch.object(cast, "BROADCAST_STUCK", 0.5):
            ss = self.stream()
            stuck = ss.attach("10.0.0.9")  # fetches, then never reads
            out = io.BytesIO()
            self.reader(ss, "10.0.0.2", out).join(30)
            self.assertEqual(out.getvalue(), self.DATA)
            self.assertNotIn(stuck, ss.readers)

    def test_a_paused_tv_isnt_stuck(self):
        with mock.patch.object(cast, "BROADCAST_JOIN", 0), mock.patch.object(cast, "BROADCAST_WINDOW", 1 << 20), \
                mock.patch.object(cast, "BROADCAST_STUCK", 0.5):
            ss = self.stream()
            ss.set_paused(True)
            idle = ss.attach("10.0.0.9")  # paused: reads nothing
            out = io.BytesIO()
            t = self.reader(ss, "10.0.0.2", out)
            time.sleep(2)
            self.assertIn(idle, ss.readers)  # kept, however long the pause
            self.assertTrue(t.is_alive())
            ss.set_paused(False)  # resumed: it has BROADCAST_STUCK from now, and doesn't read
            t.join(30)
            self.assertEqual(out.getvalue(), self.DATA)
            self.assertNotIn(idle, ss.readers)

    def test_ffmpeg_failing_partway_isnt_the_end(self):
        ss = self.stream(script="import sys; sys.stdout.buffer.write(b'x' * 100000); sys.exit(1)")
        rid = ss.attach("10.0.0.2")
        out = io.BytesIO()
        self.assertFalse(ss.read(rid, out))
        self.assertEqual(len(out.getvalue()), 100000)
        self.assertFalse(ss.ok)
        ok = self.stream()
        rid = ok.attach("10.0.0.2")
        self.assertTrue(ok.read(rid, io.BytesIO()))
        self.assertTrue(ok.ok)


class ClientTests(unittest.TestCase):
    """cast play's --to and --all, against a sandbox config."""

    def setUp(self):
        conf = pathlib.Path(_SANDBOX) / "client-config"
        (conf / "beam").mkdir(parents=True, exist_ok=True)
        (conf / "beam" / "config").write_text(
            'BEAM_TV_living="lg 192.168.1.20"\nBEAM_TV_bedroom="samsung 192.168.1.21"\n'
            'BEAM_TV_kitchen="chromecast 192.168.1.22"\nBEAM_TV_desk="cec"\nBEAM_TV_tv2="androidtv 192.168.1.23 cast=abc"\n')
        p = mock.patch.dict(os.environ, {**SANDBOX_ENV, "XDG_CONFIG_HOME": str(conf)})
        p.start()
        self.addCleanup(p.stop)

    def test_args(self):
        self.assertEqual(cast.broadcast_args(["a.mp4", "--to", "x,y", "--stdin"]), ("x,y", False, ["a.mp4", "--stdin"]))
        self.assertEqual(cast.broadcast_args(["--to=x", "a.mp4"]), ("x", False, ["a.mp4"]))
        self.assertEqual(cast.broadcast_args(["--all", "a.mp4"]), (None, True, ["a.mp4"]))

    def test_the_tvs_named_in_order_each_its_own_way(self):
        members, skipped = cast.broadcast_group("kit, bed,living,bedroom", False)
        self.assertEqual([(m["name"], m["kind"], m["via"]) for m in members],
                         [("kitchen", "chromecast", "chromecast"), ("bedroom", "samsung", "dlna"), ("living", "lg", "dlna")])
        self.assertEqual(skipped, [])

    def test_all_skips_what_cant_take_a_video(self):
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            members, skipped = cast.broadcast_group(None, True)
        self.assertEqual([m["name"] for m in members], ["living", "bedroom", "kitchen", "tv2"])
        self.assertEqual(members[-1]["via"], "chromecast")  # an Android TV with Chromecast built-in
        self.assertEqual([s["name"] for s in skipped], ["desk"])
        self.assertIn("skipping desk", err.getvalue())

    def test_no_tvs_set_up(self):
        empty = pathlib.Path(_SANDBOX) / "empty-config"
        (empty / "beam").mkdir(parents=True, exist_ok=True)
        (empty / "beam" / "config").write_text("")
        for to, everyone in (("living", False), (None, True)):
            with mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": str(empty)}), self.assertRaises(SystemExit) as cm:
                cast.broadcast_group(to, everyone)
            self.assertEqual(cm.exception.code, "cast: no TVs are set up yet; run: beam setup")

    def test_a_group_status_lists_each_tv(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            cast.print_status({"state": "playing", "position": 61, "duration": 600, "message": "", "index": 0,
                               "queue": [{"title": "Film"}], "leader": "living", "group": [
                                   {"name": "living", "state": "playing", "position": 61, "mode": "stream"},
                                   {"name": "den", "state": "error", "message": "Lost the TV"}]})
        self.assertIn("  living  playing  1:01  [leader]\n", out.getvalue())
        self.assertIn("  den     error  (Lost the TV)\n", out.getvalue())


if __name__ == "__main__":
    unittest.main()
