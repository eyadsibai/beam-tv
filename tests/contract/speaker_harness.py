"""What the speaker contract tests (test_beam_speakers.py) share: the speaker simulators
(Sonos, HEOS, MusicCast), and a scratch home with beam installed in it whose TV is the LG
simulator, linked to a speaker.

beam reaches a speaker through two Python scripts today, .local/share/beam/sonos.py for a
Sonos and speaker.py for HEOS and MusicCast. The tests run the real bash `beam`, as the LG
and Samsung ones do:

  BEAM_IMPL=python (the default)  the bash beam with BEAM_NO_CORE=1, which runs sonos.py
                                  and speaker.py
  BEAM_IMPL=go                    the bash beam with beam-core beside it. The home's
                                  share/beam/sonos.py and speaker.py are wrappers that note
                                  each run, then run the real one, so a Go beam that hands a
                                  speaker command back to bash can't pass. What beam-core
                                  doesn't do yet (GO_SPEAKERS below, which each part of Go
                                  core phase 4, #99, adds to) skips, saying so (not a
                                  failure, even under BEAM_CONTRACT_STRICT: there is nothing
                                  to test yet), and HandedBack checks it goes back to bash

The simulators (tests/sim/sonos_sim.py, heos_sim.py, musiccast_sim.py) are standard library
only, on 127.0.0.1 with ports of their own picking, which their first line says. beam finds
a HEOS or MusicCast one through the speaker line's port= field, and a Sonos through
BEAM_SONOS_PORT (one port for every Sonos, as a real one's is always 1400). So a second
Sonos, for -s, gets a loopback address of its own on the same port: on Linux, where all of
127.0.0.0/8 is loopback; elsewhere its tests skip.

Nothing here reaches past loopback. The home has BEAM_NO_DISCOVERY=1 (harness.Home), HTTPS
goes to a proxy that isn't there, and every simulator and the TV are on loopback addresses.
"""
import atexit
import json
import random
import re
import shutil
import socket
import subprocess
import sys
import threading
import unittest
import urllib.error
import urllib.request

import pathlib

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import skip_or_fail, stub  # noqa: E402,F401

ROOT = lg.ROOT
SIMS = ROOT / "tests" / "sim"
GO = harness.IMPL == "go"
# What of the speakers beam-core does, by part of #99: an explicit switch, not a probe, so a
# driver that starts handing commands back fails the tests instead of quietly skipping them.
#   sonos, heos, musiccast  vol, mute and unmute through that kind of speaker (and for a
#                           Sonos, beam sonos's own commands): parts 2 and 3
#   status                  beam status [--json] with a speaker: part 4
#   passthrough             beam sonos <a soco-cli command>: part 4
#   tool                    beam-core's hidden `speaker` tool, for the bash beam: part 4
# A test (or class) says what it needs with go_needs(); under BEAM_IMPL=go it skips until
# all of that is here, and from then on any sonos.py or speaker.py run in it is a failure.
GO_PARTS = ("sonos", "heos", "musiccast", "status", "passthrough", "tool")
GO_SPEAKERS = {"sonos", "heos", "musiccast", "status", "passthrough", "tool"}
SPEAKER_DRIVER = GO_SPEAKERS >= set(GO_PARTS)   # all of them: nothing is handed back


def go_lacks(needs):
    """Why beam-core can't be tested on what needs names (None when it can)."""
    missing = [n for n in needs if n not in GO_SPEAKERS]
    if GO and missing:
        return (f"beam-core doesn't have this yet ({', '.join(missing)}): it hands it back to the bash beam "
                "(Go core phase 4, #99; the HandedBack tests check that)")
    return None


def go_needs(*needs):
    """A test or class that tests these parts (GO_PARTS): skipped under BEAM_IMPL=go until
    beam-core has them all."""
    for n in needs:
        if n not in GO_PARTS:
            raise ValueError(f"go_needs: no part {n!r}")
    return unittest.skipIf(go_lacks(needs) is not None, go_lacks(needs) or "")
DIRECT = lg.DIRECT
DEAD_PROXY = lg.DEAD_PROXY
LOOPBACK = "127.0.0.1"
# What the bash beam needs on its PATH, besides uv, python3 and the stubs Home puts there
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column")
WRAPPED = ("sonos.py", "speaker.py")   # the Python tools a Go beam must not run
# The first line of beam after its hand-over to beam-core: what runs from there is bash's
HAND_OVER_END = "# ---------- the log: ~/.local/state/beam/beam.log (beam logs) ----------\n"


class SimProcess:
    """tests/sim/<script> as a child process in a process group of its own, which goes when
    the test run does. `ready` matches its first line; its groups are the ports."""

    script = None
    ready = None

    def __init__(self, *args, host=LOOPBACK):
        self.host = host
        self.proc = subprocess.Popen([sys.executable, "-B", str(SIMS / self.script), "--host", host, *args],
                                     stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                                     start_new_session=True)
        harness.reap_on_exit(self.proc)
        first = []
        reader = threading.Thread(target=lambda: first.append(self.proc.stdout.readline()), daemon=True)
        reader.start()
        reader.join(60)
        line = first[0] if first else None
        m = re.search(self.ready, line or "")
        if not m:
            self.stop()
            raise RuntimeError(f"{self.script} didn't start (exit status {self.proc.returncode}): "
                               f"{'no output in 60 s' if line is None else repr(line)}")
        self.ports = [int(g) for g in m.groups()]
        self.drain = threading.Thread(target=self.proc.stdout.read, daemon=True)
        self.drain.start()

    @property
    def sim_port(self):
        return self.ports[-1]

    def request(self, method, path, data=None):
        req = urllib.request.Request(f"http://{self.host}:{self.sim_port}{path}", data=data, method=method,
                                     headers={"Content-Type": "application/json"})
        try:
            with DIRECT.open(req, timeout=10) as r:
                return r.status, r.read()
        except urllib.error.HTTPError as e:
            with e:
                return e.code, e.read()

    def state(self):
        return json.loads(self.request("GET", "/_sim/state")[1])

    def set(self, **changes):
        status, body = self.request("POST", "/_sim/set", json.dumps(changes).encode())
        if status != 200:
            raise AssertionError(f"/_sim/set {changes}: {status} {body!r}")
        return json.loads(body)

    def stop(self):
        harness.stop_group(self.proc)
        if getattr(self, "drain", None):
            self.drain.join(5)
        self.proc.stdout.close()


class SonosSim(SimProcess):
    script = "sonos_sim.py"
    ready = r"Sonos simulator on \S+:(\d+)"

    def __init__(self, host=LOOPBACK, port=0, name="Den"):
        super().__init__("--port", str(port), "--name", name, host=host)
        self.port = self.ports[0]

    def reset(self, volume=25):
        self.set(volume=volume, muted=False, playback="PLAYING", errors={}, silent=[], garbled={}, clear=True)

    def actions(self):
        """The SOAP actions received, with their arguments (InstanceID and Channel left out)."""
        return [(a["action"], {k: v for k, v in a["args"].items() if k not in ("InstanceID", "Channel")})
                for a in self.state()["actions"]]


class HeosSim(SimProcess):
    script = "heos_sim.py"
    ready = r"HEOS simulator on \S+: CLI (\d+), /_sim/ (\d+)"

    def __init__(self, host=LOOPBACK):
        super().__init__("--port", "0", "--sim-port", "0", host=host)
        self.port = self.ports[0]

    def reset(self):
        self.set(reset=True)

    def calls(self):
        return self.state()["calls"]


class MusicCastSim(SimProcess):
    script = "musiccast_sim.py"
    ready = r"MusicCast simulator on \S+:(\d+)"

    def __init__(self, host=LOOPBACK):
        super().__init__("--port", "0", host=host)
        self.port = self.ports[0]

    def reset(self):
        self.set(reset=True)

    def paths(self):
        """The YXC requests received, without /YamahaExtendedControl/v1/."""
        return [r["path"].removeprefix("/YamahaExtendedControl/v1/") for r in self.state()["requests"]]


_sims = {}
_sims_failed = {}
_sims_skipped = {}


def shared(kind):
    """The one simulator of a kind (sonos, heos, musiccast) the tests share, started on first
    use. The second Sonos, kitchen, is on another loopback address and Sonos's port (Linux)."""
    if kind in _sims_skipped:   # this platform can't have it: a skip, even under strict
        raise unittest.SkipTest(_sims_skipped[kind])
    if kind not in _sims and kind not in _sims_failed:
        try:
            if kind == "sonos":
                sim = SonosSim()
            elif kind == "heos":
                sim = HeosSim()
            elif kind == "musiccast":
                sim = MusicCastSim()
            else:
                sim = second_sonos(shared("sonos").port)
            atexit.register(sim.stop)
            _sims[kind] = sim
        except unittest.SkipTest as e:
            _sims_skipped[kind] = str(e)
            raise
        except RuntimeError as e:   # a simulator that won't start: fails under strict
            _sims_failed[kind] = str(e)
    if kind not in _sims:
        skip_or_fail(_sims_failed[kind])
    return _sims[kind]


def second_sonos(port):
    """A Sonos simulator called Kitchen on a loopback address of its own and `port`: Linux only."""
    if not sys.platform.startswith("linux"):
        raise unittest.SkipTest("a second Sonos needs an address of its own in 127.0.0.0/8 (Linux)")
    rnd = random.Random()
    for _ in range(20):
        host = f"127.{rnd.randint(64, 250)}.{rnd.randint(0, 255)}.{rnd.randint(1, 254)}"
        with socket.socket() as s:
            try:
                s.bind((host, port))
            except OSError:
                continue
        return SonosSim(host, port, "Kitchen")
    raise RuntimeError(f"no loopback address with port {port} free for a second Sonos")


_closed = None


def closed_port():
    """A port on 127.0.0.1 that refuses a connection (a speaker that's off), and that nothing
    else can take for the whole run: the near end of a connection that stays open. Nothing
    listens on it, so a new connection gets a reset, on Linux and macOS alike. (A socket
    that's only bound keeps its port too, but macOS seems to drop a connection to one
    without a word, so a client waits out its timeout there.)"""
    global _closed
    if _closed is None:
        with socket.create_server((LOOPBACK, 0)) as server:
            near = socket.socket()
            near.bind((LOOPBACK, 0))   # a port of its own, which no outgoing connection is given
            near.connect(server.getsockname())
            far, _ = server.accept()
        _closed = (near, far)
        for s in _closed:
            atexit.register(s.close)
    return _closed[0].getsockname()[1]


class BeamHome(lg.Home):
    """A scratch HOME with beam installed in it (beam-core beside it), whose
    share/beam has wrappers for sonos.py and speaker.py that note each run, and a tripwire
    lgtv on its PATH: the Python lgtv is gone, so a run of it notes the run and fails."""

    def __init__(self, host):
        super().__init__(host)
        self.state = self.root / "state" / "beam"
        install = self.root.resolve() / "install"   # as beam's readlink -f sees it (macOS: /private/var)
        share = install / "share" / "beam"
        share.mkdir(parents=True)
        (install / "bin").mkdir()
        self.runs_log = self.root / "speaker-runs"
        for f in harness.SHARE.iterdir():
            if f.name == "__pycache__":
                continue
            if f.name in WRAPPED:
                (share / f.name).write_text(
                    "import runpy, sys\n"
                    f"with open({str(self.runs_log)!r}, 'a') as f:\n"
                    f"    f.write(' '.join([{f.name!r}, *sys.argv[1:]]) + '\\n')\n"
                    f"sys.argv[0] = {str(f)!r}\n"
                    f"runpy.run_path({str(f)!r}, run_name='__main__')\n")
            else:
                (share / f.name).symlink_to(f)
        self.beam_path = install / "bin" / "beam"
        # The copy notes each time the bash beam goes past the hand-over to beam-core, so does
        # a command itself: one beam-core handed back (BEAM_CORE_DECLINED), or never took
        self.bash_log = self.root / "bash-runs"
        script = (ROOT / ".local" / "bin" / "beam").read_text()
        if script.count(HAND_OVER_END) != 1:
            raise RuntimeError(f"beam has changed: no single {HAND_OVER_END!r} line after the hand-over to beam-core")
        mark = f'printf "%s\\n" "$*" >> "{self.bash_log}"\n'
        self.beam_path.write_text(script.replace(HAND_OVER_END, mark + HAND_OVER_END))
        self.beam_path.chmod(0o755)
        # beside it either way: with BEAM_NO_CORE=1 too, an LG TV's half is beam-core tv's
        (install / "bin" / "beam-core").symlink_to(harness.core())
        for tool in TOOLS:
            found = shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        self.lgtv_log = self.root / "lgtv-runs"
        shim = self.bin / "lgtv"
        shim.write_text(f'#!/bin/sh\necho "$*" >> "{self.lgtv_log}"\necho "lgtv: gone (a test stub)" >&2\nexit 127\n')
        shim.chmod(0o755)
        (self.root / "run").chmod(0o700)

    def write(self, text):
        self.config.write_text(text)

    def beam(self, *args, env=None, impl=None, timeout=90, input=None):
        """beam <args>; impl "python" runs the bash beam alone (BEAM_NO_CORE=1)."""
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=env,
                              timeout=timeout, cwd=self.root, check=False, input=input)

    def popen(self, *args, env=None, impl=None, **kw):
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.Popen([str(self.beam_path), *map(str, args)], env=env, cwd=self.root, **kw)

    def runs(self, log):
        try:
            return log.read_text().splitlines()
        except FileNotFoundError:
            return []

    def speaker_runs(self):
        """sonos.py and speaker.py runs, each "<script> <args>"."""
        return self.runs(self.runs_log)

    def lgtv_runs(self):
        return self.runs(self.lgtv_log)

    def bash_runs(self):
        """The bash beam's runs past the hand-over, each its arguments."""
        return self.runs(self.bash_log)


class SpeakerTestCase(unittest.TestCase):
    """The LG simulator as the TV called living, paired once per class, and the speaker
    simulators: arc (a Sonos, the old BEAM_SONOS_ line), den (HEOS), study (MusicCast's main
    zone) and upstairs (its zone2). `link` is the speaker living's line links (None: none),
    `spelling` how ("sonos" or "speaker")."""

    hands_back = False   # runs the Python tools with BEAM_IMPL=go too: the hand-back tests
    needs = None         # the parts of GO_PARTS its tests need (a test may need more: go_needs)
    link = "arc"
    spelling = "sonos"

    @classmethod
    def setUpClass(cls):
        if not cls.hands_back:
            if cls.needs is None or any(n not in GO_PARTS for n in cls.needs):
                raise AssertionError(f"{cls.__name__}: say what it needs of beam-core: needs = (...) from {GO_PARTS}")
            if go_lacks(cls.needs):
                raise unittest.SkipTest(go_lacks(cls.needs))
        if GO and cls.hands_back and SPEAKER_DRIVER:
            raise unittest.SkipTest("beam-core has the speaker drivers: nothing is handed back")
        if cls.hands_back and not GO:
            raise unittest.SkipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        if not shutil.which("jq"):
            skip_or_fail("beam needs jq")
        cls.tv = lg.sim()
        cls.tv.reset()
        cls.sonos, cls.heos, cls.mc = shared("sonos"), shared("heos"), shared("musiccast")
        cls.home = BeamHome(cls.tv.host)
        try:
            cls.hosts = [cls.tv.host, LOOPBACK]
            cls.home.env.update(BEAM_SONOS_PORT=str(cls.sonos.port))
            cls.set_proxy_env()
            cls.home.write(f"BEAM_TV=living\nBEAM_TV_living=\"lg {cls.tv.host}\"\n")
            p = cls.home.beam("vol", impl="python")   # pairs
            if p.returncode:
                raise AssertionError(f"pairing: {p.returncode} {p.stdout!r} {p.stderr!r}")
        except BaseException:   # unittest doesn't run tearDownClass when setUpClass fails
            cls.home.cleanup()
            raise

    @classmethod
    def set_proxy_env(cls):
        hosts = ",".join(cls.hosts)
        cls.home.env.update(no_proxy=hosts, NO_PROXY=hosts)

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def setUp(self):
        self.tv.reset()
        for sim in (self.sonos, self.heos, self.mc):
            sim.reset()
        self.config()
        shutil.rmtree(self.home.state, ignore_errors=True)
        shutil.rmtree(self.home.root / "run" / "beam-sleep", ignore_errors=True)
        for log in (self.home.runs_log, self.home.lgtv_log, self.home.bash_log):
            log.unlink(missing_ok=True)
        self.addCleanup(self.no_lgtv)

    def no_lgtv(self):
        # The tripwire, after every test: a run in the background or behind || true, whose
        # exit status no check saw, still fails it
        self.assertEqual(self.home.lgtv_runs(), [], "something ran lgtv, which is gone")

    def speaker_lines(self):
        return ("BEAM_SONOS_arc=127.0.0.1\n"
                f'BEAM_SPEAKER_den="heos 127.0.0.1 port={self.heos.port}"\n'
                f'BEAM_SPEAKER_study="musiccast 127.0.0.1 port={self.mc.port}"\n'
                f'BEAM_SPEAKER_upstairs="musiccast 127.0.0.1 zone=zone2 port={self.mc.port}"\n')

    def config(self, link=None, spelling=None, speakers=None, extra=""):
        """living, linked to `link` (the class's by default; "" for none), and the speakers."""
        link = self.link if link is None else link
        spelling = spelling or self.spelling
        tv = f"lg {self.tv.host}" + (f" {spelling}={link}" if link else "")
        self.home.write(f'BEAM_TV=living\nBEAM_TV_living="{tv}"\n'
                        + (self.speaker_lines() if speakers is None else speakers) + extra)

    def check(self, p, code, out, err, args):
        what = f"beam {' '.join(map(str, args))}"
        self.assertEqual(p.returncode, code, f"{what}: {p.stdout!r} {p.stderr!r}")
        if isinstance(out, re.Pattern):
            self.assertRegex(p.stdout, out, what)
        else:
            self.assertEqual(p.stdout, out, what)
        if isinstance(err, re.Pattern):
            self.assertRegex(p.stderr, err, what)
        else:
            self.assertEqual(p.stderr, err, what)
        if GO and not self.hands_back:   # the Go beam did it: neither Python tool nor bash ran
            self.assertEqual(self.home.speaker_runs(), [], f"{what} ran a Python speaker tool")
            self.assertEqual(self.home.bash_runs(), [], f"{what} was done by the bash beam (handed back, or never "
                                                        "sent to beam-core)")

    def beam(self, *args, **kw):
        self.home.bash_log.unlink(missing_ok=True)
        self.home.runs_log.unlink(missing_ok=True)
        return self.home.beam(*args, **kw)

    def ok(self, *args, out=b"", err=b"", **kw):
        """beam <args> exits 0 and prints exactly out and err (either may be a pattern)."""
        p = self.beam(*args, **kw)
        self.check(p, 0, out, err, args)
        return p

    def fails(self, *args, err, out=b"", code=1, **kw):
        """beam <args> exits code (1), prints out (nothing by default) and says exactly err."""
        p = self.beam(*args, **kw)
        self.check(p, code, out, err, args)
        return p

    def tv_untouched(self):
        """The TV wasn't asked anything: lgtv never ran, its volume and mute are as they were."""
        st = self.tv.state()
        self.assertEqual((self.home.lgtv_runs(), st["volume"], st["muted"]), ([], 12, False))

    def same_both_ways(self, *args, env=None, input=None, by_tool=True):
        """What goes back to the bash beam: the Go beam's run and the bash beam's are the same,
        and the Go beam's ran a Python speaker tool (by_tool; else only the bash beam ran).
        (For commands that leave the simulators as they found them, or set them to one value.)"""
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        go = self.beam(*args, env=env, input=input)
        what = f"beam {' '.join(map(str, args))}"
        if by_tool:
            self.assertTrue(self.home.speaker_runs(), f"{what}: beam-core didn't hand it back to sonos.py or "
                                                      "speaker.py (has it the drivers? GO_SPEAKERS)")
        self.assertTrue(self.home.bash_runs(), f"{what}: the bash beam didn't run it")
        py = self.beam(*args, env=env, input=input, impl="python")
        self.assertEqual((go.returncode, go.stdout, go.stderr), (py.returncode, py.stdout, py.stderr),
                         f"beam {' '.join(map(str, args))}")
        return go
