"""beam's contract on an LG TV: the commands the Go beam has (status [--json], on, off,
vol, mute, unmute, and beam tv on/off), which TV a command goes to, and what goes back to
the bash beam.

Each test runs the real `beam` (.local/bin/beam, copied into a scratch install with its
share/beam beside it) in a scratch home against the LG simulator (tests/sim/lgtv_sim.py),
and checks stdout and stderr byte for byte, the exit code, and what the simulator did.
They run with BEAM_IMPL=go only: the bash beam has beam-core do an LG TV's part whatever
it keeps (beam-core tv), so there is nothing to test without it.

The tests that hand back to the bash beam (a TV of another kind, a
command Go hasn't got) compare the Go beam's run with the bash beam's (BEAM_NO_CORE=1).
Nothing here reaches past loopback, except the Wake-on-LAN test, which runs
only where a broadcast can't wake anything real (see test_lg.py).
"""
import fcntl
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import LIVETV  # noqa: E402

sys.path.insert(0, str(harness.SHARE))
import tvapps  # noqa: E402

MAC = "02:00:00:00:00:20"   # the simulator's
STATUS = b"power:   Active\napp:     com.webos.app.livetv\nvolume:  12 \n"
WAKE = b"wake packet sent (needs TV setting: General > Devices > TV Management/Mobile TV On > Turn on via Wi-Fi)\n"
PROMPT = b"Accept the pairing prompt on the TV...\n"
# What the bash beam needs on its PATH, besides what lg_harness.Home puts there
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column")
GO = harness.IMPL == "go"


def unreachable(host):
    return re.compile(rb"lgtv: TV at " + re.escape(host.encode()) + rb" not reachable \(.+\)\. "
                      rb"Is it on\? Try: beam on\n\Z")


class BeamHome(lg.Home):
    """A scratch home with beam installed in it, beam-core beside it, and a tripwire lgtv on
    its PATH: the Python lgtv is gone, so anything that still ran one is noted, and fails."""

    def __init__(self, host, mac=None):
        super().__init__(host, mac)
        install = self.root.resolve() / "install"   # as beam's readlink -f sees it (macOS: /private/var)
        (install / "bin").mkdir(parents=True)
        (install / "share").mkdir()
        (install / "share" / "beam").symlink_to(harness.SHARE)
        self.beam_path = install / "bin" / "beam"
        shutil.copy2(lg.ROOT / ".local" / "bin" / "beam", self.beam_path)
        (install / "bin" / "beam-core").symlink_to(harness.core())
        os.utime(self.beam_path, (0, 0))   # older than beam-core: beam goes by beam-core --api, not times
        for tool in TOOLS:
            found = shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        self.lgtv_log = self.root / "lgtv-runs"
        lgtv = self.bin / "lgtv"
        lgtv.write_text(f'#!/bin/sh\necho "$*" >> "{self.lgtv_log}"\necho "lgtv: gone (a test stub)" >&2\nexit 127\n')
        lgtv.chmod(0o755)
        (self.root / "run").chmod(0o700)

    def tvs(self, *lines, current="living"):
        """The config: TVs as (name, value) pairs, and BEAM_TV=current (None: no BEAM_TV line)."""
        text = "" if current is None else f"BEAM_TV={current}\n"
        self.config.write_text(text + "".join(f'BEAM_TV_{n}="{v}"\n' for n, v in lines))

    def beam(self, *args, env=None, impl=None, timeout=90, input=None):
        """beam <args>; impl "python" keeps the command in the bash beam (BEAM_NO_CORE=1),
        which still has beam-core do the TV's part (beam-core tv)."""
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=env,
                              timeout=timeout, cwd=self.root, check=False, input=input)

    def lgtv_runs(self):
        try:
            return self.lgtv_log.read_text().splitlines()
        except FileNotFoundError:
            return []


class BeamTestCase(unittest.TestCase):
    """The simulator as the TV called living; a second simulator as bedroom when a class
    asks for it (two_tvs)."""

    two_tvs = False
    hands_back = False   # what the Go beam hands back to the bash beam

    @classmethod
    def setUpClass(cls):
        if not GO:   # the bash beam runs beam-core for an LG TV's commands: nothing to test without it
            raise unittest.SkipTest("beam's LG commands are the Go beam's (beam-core): BEAM_IMPL=go")
        if not shutil.which("jq"):
            lg.skip_or_fail("beam needs jq")
        cls.sim = lg.sim()
        cls.sim.reset()
        cls.sim2 = None
        if cls.two_tvs:
            try:
                cls.sim2 = lg.Sim()
            except RuntimeError as e:
                lg.skip_or_fail(str(e))
            cls.sim2.reset()
        cls.home = BeamHome(cls.sim.host)
        cls.home.env.update(NO_PROXY=",".join(s.host for s in cls.sims()), no_proxy=",".join(s.host for s in cls.sims()))
        cls.config()
        for name in cls.names():   # pair once with each
            p = cls.home.beam("-t", name, "vol")
            if p.returncode:
                cls.tearDownClass()
                raise AssertionError(f"pairing {name}: {p.returncode} {p.stdout!r} {p.stderr!r}")

    @classmethod
    def sims(cls):
        return [s for s in (cls.sim, cls.sim2) if s]

    @classmethod
    def names(cls):
        return ["living", "bedroom"][:len(cls.sims())]

    @classmethod
    def config(cls):
        lines = [("living", f"lg {cls.sim.host}")]
        if cls.sim2:
            lines.append(("bedroom", f"lg {cls.sim2.host}"))
        cls.home.tvs(*lines)

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()
        if cls.sim2:
            cls.sim2.stop()

    def setUp(self):
        for s in self.sims():
            s.reset()
        self.config()
        shutil.rmtree(self.home.state, ignore_errors=True)
        shutil.rmtree(self.home.root / "run" / "beam-sleep", ignore_errors=True)
        self.home.lgtv_log.unlink(missing_ok=True)
        self.addCleanup(self.no_lgtv)

    def no_lgtv(self):
        # The tripwire, after every test: a run in the background or behind || true, whose
        # exit status no check saw, still fails it
        self.assertEqual(self.home.lgtv_runs(), [], "something ran lgtv, which is gone")

    def beam(self, *args, **kw):
        return self.home.beam(*args, **kw)

    def check(self, p, code, out, err, args):
        self.assertEqual(p.returncode, code, f"beam {' '.join(map(str, args))}: {p.stdout!r} {p.stderr!r}")
        self.assertEqual(p.stdout, out, f"beam {' '.join(map(str, args))}")
        if isinstance(err, re.Pattern):
            self.assertRegex(p.stderr, err)
        else:
            self.assertEqual(p.stderr, err, f"beam {' '.join(map(str, args))}")
        if GO:   # the Go beam did it: the Python lgtv never ran
            self.assertEqual(self.home.lgtv_runs(), [], f"beam {' '.join(map(str, args))} ran the Python lgtv")

    def ok(self, *args, out=b"", err=b"", **kw):
        p = self.beam(*args, **kw)
        self.check(p, 0, out, err, args)
        return p

    def fails(self, *args, err, out=b"", code=1, **kw):
        p = self.beam(*args, **kw)
        self.check(p, code, out, err, args)
        return p

    def same_both_ways(self, *args, env=None):
        """What goes back to the bash beam: the Go beam's run and the bash beam's are the same."""
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        go = self.beam(*args, env=env)
        py = self.beam(*args, env=env, impl="python")
        self.assertEqual((go.returncode, go.stdout, go.stderr), (py.returncode, py.stdout, py.stderr),
                         f"beam {' '.join(map(str, args))}")
        # the bash beam's LG TV is beam-core's (beam-core tv) too: the Python lgtv never ran
        self.assertEqual(self.home.lgtv_runs(), [], f"beam {' '.join(map(str, args))} ran the Python lgtv")
        return go


def jq(obj):
    """obj as jq prints it (which for these values is json.dumps with an indent of 2)."""
    return (json.dumps(obj, indent=2, ensure_ascii=False) + "\n").encode()


def no_speaker():
    return {"id": "", "kind": "", "host": "", "reachable": False, "volume": None, "muted": False, "playback": ""}


class Status(BeamTestCase):
    def test_status(self):
        self.ok("status", out=STATUS)

    def test_the_power_state_the_tv_reports(self):
        for state in ("Screen Off", "Active Standby"):
            with self.subTest(state=state):
                self.sim.set(power=state)
                self.ok("status", out=STATUS.replace(b"Active", state.encode()))

    def test_power_left_out_when_the_tv_wont_say(self):
        self.sim.set(errors={"ssap://com.webos.service.tvpower/power/getPowerState": "401 insufficient permissions"})
        self.ok("status", out=STATUS.replace(b"power:   Active\n", b""))

    def test_muted(self):
        self.sim.set(muted=True)
        self.ok("status", out=STATUS.replace(b"12 ", b"12 (muted)"))

    def test_a_refused_request_after_the_power(self):
        # lgtv printed what it had before the refusal; beam status still exits 0
        self.sim.set(errors={"ssap://com.webos.applicationManager/getForegroundAppInfo": "401 insufficient permissions"})
        self.ok("status", out=b"power:   Active\n", err=b"lgtv: status failed: 401 insufficient permissions\n")

    def test_the_tv_off(self):
        # Today's beam status exits 0 even then (the TV's own status would exit 1)
        self.sim.set(power="off")
        self.ok("status", err=unreachable(self.sim.host))

    def test_a_tv_that_forgot_the_key_asks_again(self):
        self.sim.set(forget=True)
        self.ok("status", out=STATUS, err=PROMPT)
        self.ok("status", out=STATUS)

    def json(self, **tv):
        name = tvapps.screen_name(LIVETV)
        want = {"tv": {"id": "living", "backend": "lg", "reachable": True, "power": "Active", "app": LIVETV,
                       "name": "", "app_name": name["name"], "app_builtin": name["builtin"], "on": True,
                       "screen_off": False, "volume": 12, "muted": False, "sleep_at": None, "sleep_in": None, "playing": None},
                "speaker": no_speaker(), "screen": {}, "setup": {"configured": True},
                "tvs": [{"id": "living", "kind": "lg", "host": self.sim.host, "speaker": "", "sonos": "",
                         "current": True, "sleep_at": None, "sleep_in": None}],
                "speakers": [], "scenes": [], "sonos": no_speaker()}
        want["tv"].update(tv)
        return want

    def test_json(self):
        self.ok("status", "--json", out=jq(self.json()))

    def test_json_in_standby_isnt_on(self):
        self.sim.set(power="Active Standby", muted=True)
        self.ok("status", "--json", out=jq(self.json(power="Active Standby", on=False, muted=True)))

    def test_json_in_screen_off_is_on(self):
        # The panel is dark but the sound plays (#131): on, and screen_off says why it's dark
        self.sim.set(power="Screen Off")
        self.ok("status", "--json", out=jq(self.json(power="Screen Off", on=True, screen_off=True)))

    def test_json_with_the_tv_off(self):
        self.sim.set(power="off")
        self.ok("status", "--json", out=jq(self.json(reachable=False, power="", app="", app_name="",
                                                     app_builtin="", on=False, volume=None)))

    def test_json_lists_whats_set_up(self):
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir(exist_ok=True)
        self.addCleanup(shutil.rmtree, scenes)
        (scenes / "movie").write_text("# Lights down, the TV on\ntv on\n")
        (scenes / "bare").write_text("tv off\n")
        (scenes / ".hidden").write_text("# no\n")
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"), ("box", "dlna 127.0.0.9 sonos=x"),
                      ("desk", "cec auto"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.8"\n')
        want = self.json()
        want["tvs"] = [{"id": "living", "kind": "lg", "host": self.sim.host, "speaker": "", "sonos": "", "current": True,
                        "sleep_at": None, "sleep_in": None},
                       {"id": "box", "kind": "dlna", "host": "127.0.0.9", "speaker": "x", "sonos": "x", "current": False,
                        "sleep_at": None, "sleep_in": None},
                       {"id": "desk", "kind": "cec", "host": "auto", "speaker": "", "sonos": "", "current": False,
                        "sleep_at": None, "sleep_in": None}]
        want["speakers"] = [{"id": "den", "kind": "heos", "host": "127.0.0.8", "current": False}]
        want["scenes"] = [{"name": "bare", "description": ""}, {"name": "movie", "description": "Lights down, the TV on"}]
        self.ok("status", "--json", out=jq(want))


class SleepTimer(BeamTestCase):
    """A sleep timer, as Beam keeps one: a record, and a waiting process holding a lock
    on its pidfile (here the test holds it)."""

    def timer(self, tv="living", secs=2700):
        d = self.home.root / "run" / "beam-sleep"
        d.mkdir(mode=0o700, exist_ok=True)
        waiting = subprocess.Popen(["sleep", "60"])   # the process cancel stops
        self.addCleanup(waiting.wait)
        self.addCleanup(waiting.kill)
        rec = {"tv": tv, "token": "abc123", "at": time.time() + secs, "via": "process", "pid": waiting.pid,
               "beam": str(self.home.beam_path), "is": {"kind": "lg", "host": self.sim.host}}
        (d / f"{tv}.json").write_text(json.dumps(rec))
        fd = os.open(d / f"{tv}.abc123.pid", os.O_RDWR | os.O_CREAT, 0o600)
        fcntl.flock(fd, fcntl.LOCK_EX)
        self.addCleanup(os.close, fd)
        return d / f"{tv}.json"

    def test_status_says_when_the_tv_turns_off(self):
        self.timer()
        self.ok("status", out=STATUS + b"sleep:   off in 45 min\n")

    def test_another_tvs_timer_isnt_this_ones(self):
        self.timer("bedroom")
        self.ok("status", out=STATUS)

    def test_json_has_it(self):
        self.timer()
        p = self.beam("status", "--json")
        self.assertEqual(p.returncode, 0, p.stderr)
        tv = json.loads(p.stdout)["tv"]
        self.assertRegex(tv["sleep_at"], r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[+-]\d\d:\d\d$")
        self.assertIn(tv["sleep_in"], range(2690, 2701))
        if GO:
            self.assertEqual(self.home.lgtv_runs(), [])

    def test_off_cancels_it(self):
        rec = self.timer()
        self.ok("off")
        self.assertFalse(rec.exists())
        lg.wait_for(lambda: self.sim.state()["power"] == "off", what="the TV to turn off")

    def test_but_not_when_its_the_timer_turning_it_off(self):
        rec = self.timer()
        self.ok("--sleep-timer", "off", "living", "abc123")
        lg.wait_for(lambda: self.sim.state()["power"] == "off", what="the TV to turn off")
        self.assertTrue(rec.exists())


class Power(BeamTestCase):
    def test_off(self):
        for args in (("off",), ("tv", "off")):
            with self.subTest(args=args):
                self.sim.reset()
                self.ok(*args)
                lg.wait_for(lambda: self.sim.state()["power"] == "off", what="the TV to turn off")

    def test_off_when_its_off(self):
        self.sim.set(power="off")
        self.fails("off", err=unreachable(self.sim.host))

    def test_off_refused(self):
        self.sim.set(errors={"ssap://system/turnOff": "401 insufficient permissions"})
        self.fails("off", err=b"lgtv: off failed: 401 insufficient permissions\n")

    def test_on_without_a_saved_mac(self):
        for args in (("on",), ("tv", "on")):
            with self.subTest(args=args):
                self.fails(*args, err=b"lgtv: no MAC address saved yet; run any beam command once while the TV is on\n")

    def test_on_for_a_tv_given_by_lgtv_host(self):
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"))
        self.fails("on", env={"LGTV_HOST": "127.0.0.9"},
                   err=b"lgtv: Wake-on-LAN needs the MAC address of the TV at 127.0.0.9, which is only "
                       b"saved for the configured TV (LGTV_HOST points elsewhere)\n")

    @unittest.skipUnless(sys.platform.startswith("linux") and (os.environ.get("GITHUB_ACTIONS") == "true"
                                                             or os.environ.get("BEAM_LIVINGROOM") == "1"),
                         "sends a real Wake-on-LAN broadcast: runs in CI on Linux, or inside scripts/tv-emulator run")
    def test_on_sends_the_wake_packet(self):
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"))
        self.ok("on", out=WAKE)
        self.ok("tv", "on", out=WAKE)

    # After the wake packet (BEAM_TEST_NO_WOL: made, not sent), beam tv on asks a TV that
    # answers whether its screen is off, and turns it on (#131)
    NO_WOL = {"BEAM_TEST_NO_WOL": "1"}

    def on(self, *args, out=WAKE, err=b"", env=None):
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"))
        start = time.monotonic()
        self.ok(*args, out=out, err=err, env=self.NO_WOL if env is None else env)
        return time.monotonic() - start

    def test_on_turns_the_screen_on_in_screen_off(self):
        for args in (("on",), ("tv", "on")):
            with self.subTest(args=args):
                self.sim.set(power="Screen Off")
                # The screen comes on, and no wake packet goes (nor its hint)
                self.on(*args, out=b"the screen was off: turned it on\n")
                self.assertEqual(self.sim.state()["power"], "Active")

    def test_on_leaves_standby_alone(self):
        self.sim.set(power="Active Standby")
        self.on("tv", "on")
        self.assertEqual(self.sim.state()["power"], "Active Standby")

    def test_on_without_a_saved_key_asks_nothing(self):
        self.sim.set(power="Screen Off")
        self.addCleanup(self.beam, "vol")   # pairs again, for the tests after this one
        self.home.key.unlink(missing_ok=True)
        before = self.sim.state()["registrations"]
        self.on("tv", "on")
        self.assertEqual((self.sim.state()["registrations"], self.sim.state()["power"]), (before, "Screen Off"))

    def test_on_with_a_key_not_used_for_a_week_asks_nothing(self):
        self.sim.set(power="Screen Off")
        week_ago = time.time() - 8 * 24 * 3600
        os.utime(self.home.key, (week_ago, week_ago))
        self.addCleanup(os.utime, self.home.key, None)
        before = self.sim.state()["registrations"]
        self.on("tv", "on")
        self.assertEqual((self.sim.state()["registrations"], self.sim.state()["power"]), (before, "Screen Off"))

    def test_on_with_a_key_the_tv_forgot_hangs_up(self):
        # The TV shows its prompt for an unknown key; beam hangs up at once, keeps its key
        self.sim.set(power="Screen Off", forget=True)
        self.addCleanup(self.beam, "vol")   # pairs again, for the tests after this one
        key = self.home.key.read_bytes()
        prompts = self.sim.state()["prompts"]
        self.assertLess(self.on("tv", "on"), 4)
        self.assertEqual((self.sim.state()["prompts"], self.home.key.read_bytes()), (prompts + 1, key))
        self.assertEqual(self.sim.state()["power"], "Screen Off")

    def test_on_doesnt_wait_long_for_a_tv_that_wont_connect(self):
        self.sim.set(power="Screen Off", stall_handshakes=4)
        self.assertLess(self.on("tv", "on"), 4.5)   # 2 s to connect, and a moment to start

    def test_on_doesnt_wait_long_for_a_tv_that_wont_say(self):
        self.sim.set(power="Screen Off", unanswered=["ssap://com.webos.service.tvpower/power/getPowerState"])
        self.assertLess(self.on("tv", "on"), 9)     # 6 s in all, and a bounded hang-up
        self.assertEqual(self.sim.state()["power"], "Screen Off")


class Sound(BeamTestCase):
    def test_volume(self):
        self.ok("vol", out=b"volume:  12 \n")
        self.ok("volume", out=b"volume:  12 \n")
        self.sim.set(muted=True)
        self.ok("vol", out=b"volume:  12 (muted)\n")

    def test_set_volume(self):
        for arg, want in (("30", 30), ("150", 100), ("0", 0), ("007", 7), ("٣", 3)):
            with self.subTest(arg=arg):
                self.ok("vol", arg)
                self.assertEqual(self.sim.state()["volume"], want)

    def test_steps(self):
        for args, want in ((("vol", "up"), 13), (("vol", "+"), 14), (("volume", "down"), 13), (("vol", "-"), 12)):
            with self.subTest(args=args):
                self.ok(*args)
                self.assertEqual(self.sim.state()["volume"], want)

    def test_a_bad_level(self):
        for arg in ("loud", "-5", "1.5", ""):
            with self.subTest(arg=arg):
                self.fails("vol", arg, err=b"lgtv: usage: beam tv vol [N|up|down]\n")
        self.assertEqual(self.sim.state()["volume"], 12)

    def test_the_tv_off_says_so_before_a_bad_level(self):
        self.sim.set(power="off")
        self.fails("vol", err=unreachable(self.sim.host))
        self.fails("vol", "loud", err=unreachable(self.sim.host))

    def test_refused(self):
        self.sim.set(errors={"ssap://audio/setVolume": "401 insufficient permissions"})
        self.fails("vol", "20", err=b"lgtv: vol failed: 401 insufficient permissions\n")
        self.fails("volume", "20", err=b"lgtv: vol failed: 401 insufficient permissions\n")

    def test_mute_and_unmute(self):
        self.ok("mute")
        self.assertTrue(self.sim.state()["muted"])
        self.ok("unmute")
        self.assertFalse(self.sim.state()["muted"])

    def test_mute_refused_and_the_tv_off(self):
        self.sim.set(errors={"ssap://audio/setMute": "401 insufficient permissions"})
        self.fails("mute", err=b"lgtv: mute failed: 401 insufficient permissions\n")
        self.fails("unmute", err=b"lgtv: unmute failed: 401 insufficient permissions\n")
        self.sim.set(power="off")
        self.fails("mute", err=unreachable(self.sim.host))

    def slow_mute(self, delay):
        """A TV that answers setMute at once but takes the change later (#132)."""
        self.sim.set(mute_delay=delay)
        self.addCleanup(self.sim.set, mute_delay=0)

    def test_unmute_straight_after_mute_ends_unmuted(self):
        # The mute lands late: an unmute sent as soon as the TV answered it would land first
        self.slow_mute({"on": 0.8, "off": 0.05})
        self.ok("mute")
        self.ok("unmute")
        time.sleep(1)   # anything still on its way has landed
        self.assertFalse(self.sim.state()["muted"])
        self.ok("status", out=STATUS)

    def test_status_straight_after_unmute(self):
        self.sim.set(muted=True)
        self.slow_mute(0.5)
        self.ok("unmute")
        self.ok("status", out=STATUS)
        self.ok("mute")
        self.ok("status", out=STATUS.replace(b"12 ", b"12 (muted)"))

    def test_a_slow_mute_isnt_asked_twice(self):
        # A second setMute sent while the first was on its way would land after the
        # unmute that follows, and leave the TV muted
        self.slow_mute({"on": 2.0, "off": 0.05})
        self.ok("mute")
        self.ok("unmute")
        time.sleep(3)
        self.assertFalse(self.sim.state()["muted"])

    def popen(self, *args, **kw):
        env = {**self.home.env, **({"BEAM_NO_CORE": "1"} if harness.IMPL == "python" else {})}
        return subprocess.Popen([str(self.home.beam_path), *args], env=env, cwd=self.home.root,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, **kw)

    def test_mute_waits_its_turn(self):
        # Another mute or unmute for this TV holds lg-<host>.lock: this one waits for it
        self.home.state.mkdir(parents=True, exist_ok=True)
        with open(self.home.state / f"lg-{self.sim.host}.lock", "a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            p = self.popen("mute")
            time.sleep(1.5)
            self.assertIsNone(p.poll(), "beam mute didn't wait for the lock")
            self.assertFalse(self.sim.state()["muted"])
        out, err = p.communicate(timeout=60)
        self.assertEqual((p.returncode, out, err), (0, b"", b""))
        self.assertTrue(self.sim.state()["muted"])

    def test_the_last_one_asked_wins(self):
        # Waiting for the lock, they'd take their turns in any order; the last one asked
        # decides what the TV ends with
        lock_file = self.home.state / f"lg-{self.sim.host}.lock"
        self.home.state.mkdir(parents=True, exist_ok=True)
        for cmds in (("mute", "unmute", "mute"), ("unmute", "mute", "unmute")) * 3:
            with self.subTest(cmds=cmds):
                self.sim.set(muted=cmds[-1] == "unmute")
                with open(lock_file, "a") as lock:
                    fcntl.flock(lock, fcntl.LOCK_EX)
                    procs = []
                    for cmd in cmds:
                        procs.append(self.popen(cmd))
                        time.sleep(0.3)
                for p in procs:
                    out, err = p.communicate(timeout=60)
                    self.assertEqual((p.returncode, out, err), (0, b"", b""))
                self.assertEqual(self.sim.state()["muted"], cmds[-1] == "mute")

    def test_a_later_request_killed_while_it_waits_doesnt_count(self):
        # mute waits; unmute asks after it, then is stopped (Ctrl-C, a timeout) before its
        # turn: the mute still happens
        self.home.state.mkdir(parents=True, exist_ok=True)
        with open(self.home.state / f"lg-{self.sim.host}.lock", "a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            a = self.popen("mute")
            time.sleep(0.5)
            b = self.popen("unmute", start_new_session=True)
            time.sleep(1)
            os.killpg(b.pid, signal.SIGINT)
            b.communicate(timeout=30)
            time.sleep(0.3)
        out, err = a.communicate(timeout=60)
        self.assertEqual((a.returncode, out, err), (0, b"", b""))
        self.assertTrue(self.sim.state()["muted"])

    def test_mute_and_unmute_at_once(self):
        self.slow_mute(0.3)
        procs = [self.popen(cmd) for cmd in ("mute", "unmute", "mute", "unmute")]
        for p in procs:
            out, err = p.communicate(timeout=60)
            self.assertEqual((p.returncode, out, err), (0, b"", b""))
        # Whichever asked last (the file says which) decided, and nothing is on its way
        last = (self.home.state / f"lg-{self.sim.host}.want").read_text().split()[-1]
        self.assertEqual(self.sim.state()["muted"], last == "mute")
        self.ok("status", out=STATUS.replace(b"12 ", b"12 (muted)") if last == "mute" else STATUS)

    def test_a_tv_that_never_says_it_took_it(self):
        self.slow_mute(10)
        start = time.monotonic()
        self.ok("mute", err=b"lgtv: mute sent; the TV hasn't confirmed it yet\n")
        self.assertLess(time.monotonic() - start, 6)

    def test_a_tv_that_wont_say_the_volume(self):
        self.sim.set(unanswered=["ssap://audio/getVolume"])
        start = time.monotonic()
        self.ok("unmute", err=b"lgtv: unmute sent; the TV hasn't confirmed it yet\n")
        self.ok("mute", err=b"lgtv: mute sent; the TV hasn't confirmed it yet\n")
        self.assertTrue(self.sim.state()["muted"])
        self.assertLess(time.monotonic() - start, 9)
        self.sim.set(unanswered=[], errors={"ssap://audio/getVolume": "401 insufficient permissions"})
        self.ok("unmute", err=b"lgtv: unmute sent; the TV hasn't confirmed it yet\n")
        self.assertFalse(self.sim.state()["muted"])


@unittest.skipUnless(sys.platform.startswith("linux"),
                     "two simulators need two loopback addresses, and only Linux has more than 127.0.0.1")
class WhichTV(BeamTestCase):
    """Two LG TVs, living (current) and bedroom, each a simulator of its own."""

    two_tvs = True

    def vols(self):
        return [s.state()["volume"] for s in self.sims()]

    def test_the_current_tv(self):
        self.ok("vol", "20")
        self.assertEqual(self.vols(), [20, 12])

    def test_beam_use_changes_it(self):
        self.ok("use", "bedroom", out=b"commands now go to bedroom\n")
        self.ok("vol", "21")
        self.assertEqual(self.vols(), [12, 21])

    def test_the_tv_named_first(self):
        for args in (("bedroom", "vol", "22"), ("bed", "vol", "22"), ("bed", "tv", "on")):
            with self.subTest(args=args):
                self.sim2.reset()
                if args[-1] == "on":
                    self.fails(*args, err=b"lgtv: no MAC address saved yet; run any beam command once while the TV is on\n")
                    continue
                self.ok(*args)
                self.assertEqual(self.vols(), [12, 22])
        self.ok("bedroom", "status", out=STATUS)
        self.ok("living", "mute")
        self.assertEqual([s.state()["muted"] for s in self.sims()], [True, False])

    def test_t_and_beam_tv(self):
        for args, env in ((("-t", "bedroom", "vol", "23"), None), (("--tv=bed", "vol", "23"), None),
                          (("vol", "23"), {"BEAM_TV": "bedroom"}), (("-t", "bedroom", "vol", "23"), {"BEAM_TV": "living"})):
            with self.subTest(args=args, env=env):
                self.sim2.reset()
                self.ok(*args, env=env)
                self.assertEqual(self.vols(), [12, 23])

    def test_the_only_tv(self):
        self.home.tvs(("bedroom", f"lg {self.sim2.host}"), current=None)
        self.ok("vol", "24")
        self.assertEqual(self.vols(), [12, 24])

    def test_status_json_says_which(self):
        p = self.beam("bed", "status", "--json")
        self.assertEqual(p.returncode, 0, p.stderr)
        got = json.loads(p.stdout)
        self.assertEqual(got["tv"]["id"], "bedroom")
        self.assertEqual([(t["id"], t["current"]) for t in got["tvs"]], [("living", False), ("bedroom", True)])

    def test_a_word_that_names_no_tv_is_an_unknown_command(self):
        # Not a name, a prefix of two (bedroom, bed2), or a kind: beam doesn't know the word
        self.home.tvs(("living", f"lg {self.sim.host}"), ("bedroom", f"lg {self.sim2.host}"), ("bed2", "lg 127.0.0.9"))
        for word in ("kitchen", "be", "lg"):
            with self.subTest(word=word):
                self.fails(word, "vol", err=f"beam: unknown command or scene '{word}' (beam --help, beam scenes)\n".encode())
        self.assertEqual(self.vols(), [12, 12])

    def test_a_command_wins_over_a_tv_named_like_it(self):
        # A TV called status: beam status is the current TV's; -t, BEAM_TV and beam use reach it
        self.home.tvs(("living", f"lg {self.sim.host}"), ("status", f"lg {self.sim2.host}"))
        self.sim.set(volume=30)
        self.ok("status", out=STATUS.replace(b"12", b"30"))
        for args, env, err in ((("-t", "status", "vol", "25"), None, PROMPT),   # a new name: its own key
                               (("vol", "25"), {"BEAM_TV": "status"}, b"")):
            with self.subTest(args=args, env=env):
                self.sim2.reset()
                self.ok(*args, env=env, err=err)
                self.assertEqual(self.vols(), [30, 25])
        self.ok("use", "status", out=b"commands now go to status\n")
        self.ok("vol", "26")
        self.assertEqual(self.vols(), [30, 26])

    def test_a_tv_thats_not_set_up(self):
        self.fails("-t", "kitchen", "vol", code=2,
                   err=b"beam: no TV called 'kitchen' (known: living, bedroom)\n")

    def test_beam_use_refuses_a_tv_thats_not_set_up(self):
        # as -t does: the TVs there are, exit 2, and the current TV stays
        self.fails("use", "kitchen", code=2, err=b"beam: no TV called 'kitchen' (known: living, bedroom)\n")
        self.home.tvs(("living", f"lg {self.sim.host}"), ("bedroom", f"lg {self.sim2.host}"), ("bed2", "lg 127.0.0.9"))
        self.fails("use", "be", code=2, err=b"beam: no TV called 'be' (several match: bedroom, bed2)\n")
        self.ok("vol", "27")
        self.assertEqual(self.vols(), [27, 12])

    def test_beam_use_puts_right_a_current_tv_thats_gone(self):
        self.home.tvs(("living", f"lg {self.sim.host}"), ("bedroom", f"lg {self.sim2.host}"), current="attic")
        self.fails("vol", "28", code=2, err=b"beam: no TV called 'attic' (known: living, bedroom)\n")
        self.ok("use", "bedroom", out=b"commands now go to bedroom\n")
        self.ok("vol", "28")
        self.assertEqual(self.vols(), [12, 28])


class YouTubeSearch(BeamTestCase):
    """beam youtube: a video, a search listed here (yt-dlp, whatever the TV), or with --on-tv
    the search in the LG TV's own YouTube app: the bash beam's through lgtv, with the search on
    its stdin; the Go beam's for an LG TV in Go (test_beam_lg_youtube.py has the rest)."""
    FAST = {"LGTV_YT_SETTLE": "0"}
    DONE = b"the results are on the TV: pick one with the arrows\n"
    NOT_ON = b"lgtv: the TV doesn't answer; is it on?\n"

    def yt(self, *args, input=None, env=None):
        return self.beam(*args, env={**self.FAST, **(env or {})}, input=input)

    def expect(self, p, code, out, err, args):
        self.assertEqual((p.returncode, p.stdout, p.stderr), (code, out, err), f"beam {' '.join(args)}")

    def run_ok(self, *args, input=None):
        self.expect(self.yt(*args, input=input), 0, self.DONE, b"", args)

    def ytdlp(self):
        """A stand-in yt-dlp that notes its stdin and finds one video."""
        seen = self.home.root / "yt-dlp-stdin"
        lg.stub(self.home.bin / "yt-dlp", f"""
import json, sys
open({str(seen)!r}, "w").write(sys.stdin.read())
print(json.dumps({{"entries": [{{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60}}]}}))
""")
        self.addCleanup((self.home.bin / "yt-dlp").unlink)
        return seen

    def scene(self, name, text):
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir(exist_ok=True)
        self.addCleanup(shutil.rmtree, scenes, True)
        (scenes / name).write_text(text)

    def test_on_the_tv(self):
        self.run_ok("youtube", "search", "--on-tv", "nature", "documentary")
        self.assertEqual(self.sim.state()["youtube_search"], "nature documentary")
        # never in lgtv's arguments; and the Go beam never runs lgtv
        self.assertEqual(self.home.lgtv_runs(), [] if GO else ["ytsearch --on-tv --stdin"])

    def test_on_the_tv_from_the_bash_beam(self):
        # The bash beam has beam-core do it, with the search on its stdin, never an argument
        ran, core = self.home.root / "beam-core-runs", self.home.beam_path.parent / "beam-core"
        was = core.readlink()
        core.unlink()
        harness.core_shim(core, ran)
        self.addCleanup(lambda: (core.unlink(), core.symlink_to(was)))
        for tvs, env in ((None, {}), ((), {"LGTV_HOST": self.sim.host})):   # an LG TV, and none set up
            with self.subTest(tvs=tvs):
                if tvs is not None:
                    self.home.tvs(*tvs, current=None)
                self.sim.reset()
                ran.unlink(missing_ok=True)
                p = self.beam("youtube", "search", "--on-tv", "nature", "film", env={**self.FAST, **env}, impl="python")
                self.assertEqual((p.returncode, p.stdout), (0, self.DONE), p.stderr)
                self.assertEqual(self.sim.state()["youtube_search"], "nature film")
                self.assertEqual(harness.asked(ran), ["tv ytsearch --on-tv --stdin"])

    def test_the_tv_named_first_and_the_search_on_stdin(self):
        self.run_ok("living", "youtube", "search", "--stdin", "--on-tv", input="مطر وثائقي\n".encode())
        self.assertEqual(self.sim.state()["youtube_search"], "مطر وثائقي")

    def test_an_lg_tv_given_by_lgtv_host_with_none_set_up(self):
        self.home.tvs(current=None)
        p = self.yt("youtube", "search", "--on-tv", "rain", env={"LGTV_HOST": self.sim.host})
        self.expect(p, 0, self.DONE, PROMPT, ("youtube", "search", "--on-tv", "rain"))
        self.assertEqual(self.sim.state()["youtube_search"], "rain")

    def test_usage(self):
        usage = b"beam: usage: beam youtube search [--on-tv] <query> | --stdin\n"
        for args, stdin in ((("--on-tv",), None), (("--on-tv", "--stdin"), b"  \n"), (("--stdin", "x"), b"y\n"),
                            ((), None)):
            with self.subTest(args=args):
                self.expect(self.yt("youtube", "search", *args, input=stdin), 1, b"", usage, args)
        self.assertEqual(self.sim.state()["launches"], [])

    def test_a_search_listed_here_for_any_kind_of_tv(self):
        seen = self.ytdlp()
        self.home.tvs(("living", f"lg {self.sim.host}"), ("sam", "samsung 127.0.0.9"),
                      ("cc", "chromecast 127.0.0.9"), ("box", "dlna 127.0.0.9"))
        line = b'{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60, "live": false, "views": null}\n'
        for tv in ("living", "sam", "cc", "box"):
            with self.subTest(tv=tv):
                self.expect(self.yt(tv, "youtube", "search", "rain", "s3cret"), 0, line, b"", (tv,))
                self.assertEqual(seen.read_text(), "'ytsearch15:rain s3cret'\n")
        self.assertEqual((self.home.lgtv_runs(), self.sim.state()["launches"]), ([], []))

    def test_a_failed_search_leaves_none_of_it_or_a_link(self):
        # yt-dlp's error with the search in a link, a link in the search, and the search as a
        # link's scheme or one letter: none of the search and none of a link is said
        lg.stub(self.home.bin / "yt-dlp", """
import sys
sys.stdin.read()
print("ERROR: no results for Cats https://example.test/?t=SeCrEt9 at "
      "https://www.youtube.com/results?search_query=cats&sp=SeCrEt9", file=sys.stderr)
sys.exit(1)
""")
        self.addCleanup((self.home.bin / "yt-dlp").unlink)
        self.home.tvs(("living", f"lg {self.sim.host}"))
        for search, said in ((("cats", "https://example.test/?t=SeCrEt9"), b"the search at the link"),
                             (("cats",), b"the search the link at the link"),
                             (("https",), b"Cats the link at the link"),
                             (("a",), b"Cats the link at the link")):
            with self.subTest(search=search):
                p = self.yt("youtube", "search", *search)
                self.expect(p, 1, b"", b"beam: ERROR: no results for " + said + b"\n", search)

    def test_other_kinds_of_tv_say_on_the_tv_isnt_supported(self):
        self.home.tvs(("living", f"lg {self.sim.host}"), ("sam", "samsung 127.0.0.9"),
                      ("cc", "chromecast 127.0.0.9"), ("box", "dlna 127.0.0.9"))
        for tv, kind in (("sam", "samsung"), ("cc", "chromecast"), ("box", "dlna")):
            with self.subTest(kind=kind):
                self.expect(self.yt(tv, "youtube", "search", "--on-tv", "rain"), 2, b"", (
                    f"beam: YouTube search on the TV isn't supported for {kind} TVs (LG only); "
                    "without --on-tv it lists the results here\n").encode(), (tv,))
        self.assertEqual(self.home.lgtv_runs(), [])

    def test_a_video_goes_to_lgtv_youtube(self):
        # Playing goes over DIAL and YouTube's servers (not here): its errors show the route
        self.expect(self.yt("youtube", "--stdin", input=b"https://example.com/x?token=s3cret\n"), 1, b"",
                    b"lgtv: can't find a YouTube video id in the link\n", ("youtube", "--stdin"))
        self.sim.set(power="off")
        self.expect(self.yt("youtube", "https://youtu.be/dQw4w9WgXcQ"), 1, b"", self.NOT_ON, ("youtube",))
        self.assertEqual(self.home.lgtv_runs(), [] if GO else ["youtube --stdin", "youtube https://youtu.be/dQw4w9WgXcQ"])

    def test_a_scene_called_youtube_still_runs_alone_and_is_warned_about(self):
        self.scene("youtube", "vol 20\n")
        warn = (b"beam: the scene 'youtube' has the name of a beam command: 'beam youtube' with nothing after it "
                b"still runs it, but beam web and the MCP server hide it; rename it: mv ")
        p = self.yt("youtube")
        self.assertEqual((p.returncode, p.stdout), (0, b"> beam vol 20\n"))
        self.assertTrue(p.stderr.startswith(warn), p.stderr)
        self.assertEqual(self.sim.state()["volume"], 20)
        p = self.yt("scenes")
        self.assertEqual((p.returncode, p.stdout), (0, b"youtube\n"))
        self.assertTrue(p.stderr.startswith(warn), p.stderr)

    def test_a_scene_called_like_a_new_command_is_warned_about(self):
        # notify became a beam command (#123): a scene of that name is warned about, as any
        self.scene("notify", "vol 20\n")
        p = self.yt("scenes")
        self.assertEqual((p.returncode, p.stdout), (0, b"notify\n"))
        self.assertIn(b"the scene 'notify' has the name of a beam command: 'beam notify' runs the command instead",
                      p.stderr)
        self.assertIn(b"rename it: mv ", p.stderr)
        self.assertTrue(p.stderr.rstrip().endswith(b"/notify-scene"), p.stderr)


class HandedBack(BeamTestCase):
    """What the Go beam hands back to the bash beam: the same either way."""

    hands_back = True

    def test_another_kind_of_tv(self):
        # (Samsung's and Android TV's are Go's now: core/internal/contract/samsung and test_beam_androidtv.py)
        self.home.tvs(("living", f"lg {self.sim.host}"), ("box", "dlna 127.0.0.9"))
        for args in (("-t", "box", "status"), ("box", "vol", "5"), ("-t", "box", "on"), ("box", "off")):
            with self.subTest(args=args):
                self.same_both_ways(*args)

    def test_a_config_that_uses_its_own_settings(self):
        # $TV_MAC, set on the line before: the bash beam sources the config in order
        self.home.tvs(("living", f"lg {self.sim.host} mac=$TV_MAC"))
        self.home.config.write_text("TV_HOST=127.0.0.9\n" + self.home.config.read_text()
                                    + 'BEAM_TV_box="dlna $TV_HOST"\n')
        for args in (("-t", "box", "status"), ("vol",), ("off",)):
            with self.subTest(args=args):
                self.same_both_ways(*args)

    def test_the_rest(self):
        for args in (("tv", "foreground"), ("help",), ("nope", "x")):
            with self.subTest(args=args):
                self.same_both_ways(*args)

    def test_a_beam_core_older_than_beam_still_works(self):
        # A git pull leaves beam newer than beam-core: what counts is the API they agree on
        st = self.home.beam_path.stat()
        self.addCleanup(os.utime, self.home.beam_path, (st.st_atime, st.st_mtime))
        later = os.stat(harness.core()).st_mtime + 60
        os.utime(self.home.beam_path, (later, later))
        for env in ({}, {"BEAM_NO_CORE": "1"}):
            with self.subTest(env=env):
                self.ok("vol", env=env, out=b"volume:  12 \n")
        self.assertEqual(self.home.lgtv_runs(), [])

    def test_no_beam_core_says_so_for_an_lg_tv(self):
        core = self.home.beam_path.with_name("beam-core")
        target = os.readlink(core)
        core.unlink()
        self.addCleanup(core.symlink_to, target)
        p = self.beam("vol")
        self.assertEqual((p.returncode, p.stdout), (1, b""))
        self.assertRegex(p.stderr, rb"^beam: an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are in beam-core, "
                                   rb"which isn't installed beside \S+/beam; install Go and run \./install\.sh in the checkout, or install "
                                   rb"Beam's package\n\Z")
        self.assertEqual(self.home.lgtv_runs(), [])
        p = self.beam("help")
        self.assertEqual(p.returncode, 0, p.stderr)


class SpeakerLinked(BeamTestCase):
    """A speaker linked, or picked by the config: the Go beam's output and the bash beam's are
    the same (what each kind of speaker says is test_beam_speakers')."""

    def test_a_linked_speaker(self):
        # The same as the bash beam: volume goes to the speaker (nothing answers at its address); status adds its line
        self.home.tvs(("living", f"lg {self.sim.host} speaker=den"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.9"\n')
        for args in (("vol",), ("mute",), ("status",), ("status", "--json")):
            with self.subTest(args=args):
                self.same_both_ways(*args)
        self.assertEqual(self.sim.state()["volume"], 12)

    def test_a_speaker_the_config_picks(self):
        # BEAM_SPEAKER in the config, with none linked to the TV: volume goes to it
        self.home.tvs(("living", f"lg {self.sim.host}"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.9"\nBEAM_SPEAKER=den\n')
        for args in (("vol",), ("mute",), ("status",), ("status", "--json")):
            with self.subTest(args=args):
                self.same_both_ways(*args)
        self.assertEqual((self.sim.state()["volume"], self.sim.state()["muted"]), (12, False))


class TVCommands(BeamTestCase):
    """beam tv <command>: the TV's own commands, in the Go beam whatever speaker is linked, and
    beam-core tv <command>, which the bash beam runs for an LG TV's half of what it does."""

    def speaker(self):
        self.home.tvs(("living", f"lg {self.sim.host} speaker=den"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.9"\n')

    def test_status_is_the_tvs_alone(self):
        self.ok("tv", "status", out=STATUS)
        self.speaker()
        self.ok("tv", "status", out=STATUS)

    def test_status_of_a_tv_that_is_off_fails(self):
        self.sim.set(power="off")
        self.fails("tv", "status", err=unreachable(self.sim.host))

    def test_volume_is_the_tvs_with_a_speaker_linked(self):
        self.speaker()
        self.ok("tv", "vol", "30")
        self.ok("tv", "volume", out=b"volume:  30 \n")
        self.ok("tv", "mute")
        self.assertEqual((self.sim.state()["volume"], self.sim.state()["muted"]), (30, True))

    def test_screen_off_and_on(self):
        self.ok("tv", "screen", "off")
        self.assertEqual(self.sim.state()["power"], "Screen Off")
        self.ok("tv", "screen", "on")
        self.assertEqual(self.sim.state()["power"], "Active")
        self.fails("tv", "screen", err=b"lgtv: usage: beam tv screen off|on\n")

    def test_host_and_foreground(self):
        self.ok("tv", "host", out=f"{self.sim.host}\n".encode())
        self.ok("tv", "foreground", out=f"{LIVETV}\n".encode())

    def test_apps_as_lgtv_listed_them(self):
        p = self.beam("tv", "apps", "--json")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertEqual(p.stdout.count(b"\n"), 1)
        apps = json.loads(p.stdout)
        self.assertTrue(apps and all(set(a) == {"id", "name"} for a in apps), apps)
        table = self.beam("tv", "apps")
        self.assertEqual(table.stdout.decode().splitlines(), [f"{a['name']:<28} {a['id']}" for a in apps])
        self.assertEqual(self.home.lgtv_runs(), [])

    def test_help_and_an_unknown_command(self):
        p = self.beam("tv", "--help")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertTrue(p.stdout.startswith(b"beam tv "))
        self.fails("tv", "frob", err=b"lgtv: unknown command 'frob'; see: beam tv --help\n")

    def test_the_bash_beams_tv_half(self):
        # beam status in the bash beam (BEAM_NO_CORE=1), which asks beam-core for the TV; and in Go
        self.speaker()
        for impl in ("python", None):
            with self.subTest(impl=impl):
                p = self.beam("status", impl=impl)
                self.assertEqual(p.returncode, 0, p.stderr)
                self.assertEqual(p.stdout, STATUS + b"heos:    volume ?\n")
                p = self.beam("status", "--json", impl=impl)
                self.assertEqual(p.returncode, 0, p.stderr)
                tv = json.loads(p.stdout)["tv"]
                self.assertEqual((tv["reachable"], tv["power"], tv["app"], tv["volume"]), (True, "Active", LIVETV, 12))
        self.assertEqual(self.home.lgtv_runs(), [])

    def test_a_scenes_lines(self):
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir(exist_ok=True)
        (scenes / "evening").write_text("# an evening in\nvol 20\nnotify hello\ntv screen off\n")
        self.addCleanup((scenes / "evening").unlink)
        self.ok("evening", out=b"> beam vol 20\n> beam notify hello\n> beam tv screen off\n")
        s = self.sim.state()
        self.assertEqual((s["volume"], s["toasts"], s["power"]), (20, ["hello"], "Screen Off"))

    def test_wait_tv(self):
        self.ok("wait-tv", "5", out=b"waiting for the TV (up to 5s)...\n")

    def test_an_option_without_its_value(self):
        for args in (("-t",), ("status", "-t"), ("-s",)):
            with self.subTest(args=args):
                self.same_both_ways(*args)


def tearDownModule():
    if not sys.platform.startswith("linux"):
        lg.release_sim()


if __name__ == "__main__":
    unittest.main()
