"""What the Samsung contract tests (test_beam_samsung.py) share: the Samsung simulator, the
Python samsungtv, and a scratch home with beam installed in it whose only TV is the simulator.

beam reaches a Samsung TV through .local/bin/samsungtv today. The tests run the real bash
`beam` the way the LG ones do (test_beam_lg.py):

  BEAM_IMPL=python (the default)  the bash beam with BEAM_NO_CORE=1, which runs samsungtv
  BEAM_IMPL=go                    the bash beam with beam-core beside it; a samsungtv on
                                  the PATH notes each run, so a Go beam that hands a Samsung
                                  command back to bash can't pass. beam-core's samsung driver
                                  (Go core phase 3, #98: SAMSUNG_DRIVER below) does them all
                                  (SAMSUNG_REST) but what in_go says still goes back to bash
                                  (devmode, youtube search, beam pair <address> and beam tv
                                  <command>): for those it's the other way round, a run that
                                  didn't hand them back fails

The simulator (tests/sim/samsungtv_sim.py) serves on the fixed ports a real TV uses (8001
and 8002 for the remote API, 9197 for DLNA and its /_sim/ endpoints) and answers SSDP on
1900 (dlna asks the TV's address for its RenderingControl there). So it gets an address of
its own: on Linux a free one in 127.0.0.0/8; elsewhere 127.0.0.1, when those ports are free.
When they aren't, the tests skip; BEAM_CONTRACT_STRICT=1 (CI) fails instead.

Nothing here reaches past loopback. The home has BEAM_NO_DISCOVERY=1 (harness.Home), and
the Wake-on-LAN tests make the packet without sending it (BEAM_TEST_NO_WOL=1), or send it
where it stays on this machine.
"""
import atexit
import json
import os
import pathlib
import random
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
SIM = ROOT / "tests" / "sim" / "samsungtv_sim.py"
SAMSUNGTV = ROOT / ".local" / "bin" / "samsungtv"
sys.path.insert(0, str(HERE))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import skip_or_fail, stub, uv_dirs, wait_for  # noqa: E402,F401

GO = harness.IMPL == "go"
# Whether beam-core has a samsung driver. An explicit switch, not a probe, so a driver that
# starts handing commands back fails the tests instead of quietly skipping them: part 3 of
# #98 sets it to True, and from then on every samsungtv run under BEAM_IMPL=go is a failure.
SAMSUNG_DRIVER = True
# Whether it does the rest too (youtube, open, the media keys, remote, pair and what Samsung
# can't do): part 4 of #98 set it. Before, only GO_COMMANDS were Go's.
SAMSUNG_REST = True
# The commands the driver did from part 3 on (and `beam tv on|off`)
GO_COMMANDS = {"status", "on", "off", "vol", "volume", "mute", "unmute", "key", "input", "app", "apps"}
# What still goes back to bash with the whole driver: devmode (LG's alone, which the bash
# beam says), youtube search (the bash beam refuses --on-tv for any TV but LG's), beam pair
# <address> (it adds the TV), and beam tv <command> but on and off (until part 5)
BASH_COMMANDS = {"devmode"}
# The bash beam's own command words: a first word that isn't one may name a TV
BEAM_WORDS = GO_COMMANDS | {"tv", "pipe", "remote", "close", "notify", "open", "type", "gridtype", "shot", "peek",
                            "play", "pause", "stop", "ff", "rew", "pair", "youtube", "cast", "screen", "devmode"}
TCP_PORTS = (8001, 8002, 9197)   # the remote API (ws/REST, wss/REST), DLNA and /_sim/
MAC = "02:00:00:00:00:30"        # the simulator's wifiMac
NAME, MODEL = "[TV] Samsung Q60 Series (55)", "QE55Q60AAUXXU"
DEAD_PROXY = lg.DEAD_PROXY
# What the bash beam needs on its PATH, besides uv, python3 and the stubs Home puts there
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column")


_samsungtv = None
_samsungtv_failed = None


def python_samsungtv():
    """Checks the Python samsungtv can start here, with what uv needs (samsungtvws) fetched
    now when it can be; skips, or fails under strict, when it can't (offline, say)."""
    global _samsungtv, _samsungtv_failed
    if _samsungtv:
        return _samsungtv
    if _samsungtv_failed:
        skip_or_fail(_samsungtv_failed)
    if not shutil.which("uv"):
        skip_or_fail("the Python samsungtv runs with uv, which isn't on PATH")
    tmp = tempfile.mkdtemp(prefix="beam-samsungtv-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    env = lg.probe_env(tmp)
    try:
        p = subprocess.run([str(SAMSUNGTV), "--help"], capture_output=True, text=True, timeout=300, check=False,
                           env=env)
        why = p.returncode and (p.stderr.strip().splitlines() or [f"exit status {p.returncode}"])[-1]
    except (OSError, subprocess.TimeoutExpired) as e:
        why = str(e)
    if why:
        _samsungtv_failed = f"the Python samsungtv can't start here: {why}"
        skip_or_fail(_samsungtv_failed)
    _samsungtv = [str(SAMSUNGTV)]
    return _samsungtv


def ports_free(host):
    """Whether the simulator can have its ports on host (and SSDP's 1900)."""
    socks = []
    try:
        for port in TCP_PORTS:
            s = socket.socket()
            socks.append(s)
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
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


def sim_host():
    if sys.platform.startswith("linux"):
        rnd = random.Random()
        for _ in range(20):
            host = f"127.{rnd.randint(64, 250)}.{rnd.randint(0, 255)}.{rnd.randint(1, 254)}"
            if ports_free(host):
                return host
    if ports_free("127.0.0.1"):
        return "127.0.0.1"
    skip_or_fail("the Samsung simulator needs ports 8001, 8002, 9197 and 1900 on 127.0.0.1, and they're taken")


def sim_argv():
    try:
        import aiohttp  # noqa: F401
        return [sys.executable, "-B", str(SIM)]
    except ImportError:
        pass
    uv = shutil.which("uv")
    if not uv:
        skip_or_fail("the Samsung simulator needs aiohttp, or uv to fetch it")
    return [uv, "run", "-q", "--script", str(SIM)]


class Sim:
    """tests/sim/samsungtv_sim.py as a child process on its own loopback address."""

    def __init__(self, *extra):
        self.host = sim_host()
        self.proc = subprocess.Popen([*sim_argv(), "--host", self.host, *extra], stdout=subprocess.PIPE,
                                     stderr=subprocess.STDOUT, text=True)
        first = []
        reader = threading.Thread(target=lambda: first.append(self.proc.stdout.readline()), daemon=True)
        reader.start()
        reader.join(120)   # uv may fetch aiohttp first
        line = first[0] if first else None
        if not line or "Samsung Tizen simulator on" not in line:
            self.stop()
            raise RuntimeError(f"samsungtv_sim.py didn't start (exit status {self.proc.returncode}): "
                               f"{'no output in 120 s' if line is None else repr(line)}")
        self.drain = threading.Thread(target=self.proc.stdout.read, daemon=True)
        self.drain.start()

    def request(self, method, path, data=None):
        req = urllib.request.Request(f"http://{self.host}:9197{path}", data=data, method=method,
                                     headers={"Content-Type": "application/json"})
        try:
            with lg.DIRECT.open(req, timeout=10) as r:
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

    def reset(self):
        """A TV as just turned on, paired with whoever was, showing TV, all going well."""
        self.set(clear=True, pairing="accept", power="on", volume=15, muted=False, app="", list_apps=True,
                 issue_token=True, next_token="", garbled=None, silent=[], eden_update=True, noise=False, apps=None,
                 refuse=False)

    def stop(self):
        if self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(10)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()
        if getattr(self, "drain", None):
            self.drain.join(5)
        self.proc.stdout.close()


_sim = None
_sim_failed = None


def sim():
    """The one simulator the Samsung tests share, started on first use."""
    global _sim, _sim_failed
    if _sim is None and _sim_failed is None:
        if not sys.platform.startswith("linux"):
            lg.release_sim()   # on 127.0.0.1 there, the LG simulator holds 1900 too
        try:
            _sim = Sim()
            atexit.register(_sim.stop)
        except RuntimeError as e:
            _sim_failed = str(e)
    if _sim is None:
        skip_or_fail(_sim_failed)
    return _sim


def release_sim():
    """Stops the shared simulator: off Linux it's on 127.0.0.1, where 1900 is the one the
    DLNA and LG tests need."""
    global _sim
    if _sim is not None:
        _sim.stop()
        _sim = None


def in_go(args):
    """Whether the Go beam does `beam <args>` on a Samsung TV (the rest it hands back)."""
    words = list(map(str, args))
    while words and words[0] in ("-t", "--tv") or words and words[0].startswith("--tv="):
        words = words[2:] if words[0] in ("-t", "--tv") else words[1:]
    if len(words) > 1 and words[0] not in BEAM_WORDS:   # a TV's name, or the start of one
        words = words[1:]
    if words[:1] == ["tv"]:
        return words[1:2] in (["on"], ["off"])
    if not SAMSUNG_REST:
        return bool(words) and words[0] in GO_COMMANDS
    if words[:2] == ["youtube", "search"] or words[:1] == ["pair"] and len(words) > 1:
        return False
    return bool(words) and words[0] not in BASH_COMMANDS


class BeamHome(harness.Home):
    """A scratch HOME with beam installed in it (beam-core beside it with BEAM_IMPL=go), whose
    config's only TV is the simulator, and a samsungtv on its PATH that notes each run, then
    runs the Python one."""

    def __init__(self, host, mac=MAC):
        super().__init__()
        self.host = host
        self.state = self.root / "state" / "beam"
        (self.root / "run").mkdir(mode=0o700)
        install = self.root.resolve() / "install"   # as beam's readlink -f sees it (macOS: /private/var)
        (install / "bin").mkdir(parents=True)
        (install / "share").mkdir()
        (install / "share" / "beam").symlink_to(harness.SHARE)
        self.beam_path = install / "bin" / "beam"
        self.core_log = self.root / "beam-core-runs"
        shutil.copy2(ROOT / ".local" / "bin" / "beam", self.beam_path)
        if GO:
            self.core_path = install / "bin" / "beam-core"
            harness.core_shim(self.core_path, self.core_log)
            os.utime(self.beam_path, (0, 0))   # beam doesn't run a beam-core older than itself
        for tool in ("uv", "python3", *TOOLS):
            found = sys.executable if tool == "python3" else shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        (self.bin / "dlna").symlink_to(ROOT / ".local" / "bin" / "dlna")   # samsungtv's volume and mute
        stub(self.bin / "avahi-resolve", "import sys; sys.exit(1)\n")    # mDNS finds no TV
        self.runs_log = self.root / "samsungtv-runs"
        shim = self.bin / "samsungtv"
        shim.write_text(f'#!/bin/sh\necho "$*" >> "{self.runs_log}"\nexec "{SAMSUNGTV}" "$@"\n')
        shim.chmod(0o755)
        self.env.update(PATH=str(self.bin), XDG_RUNTIME_DIR=str(self.root / "run"), **uv_dirs())
        # No test reaches the internet, even one that goes wrong: HTTPS goes to a proxy that
        # isn't there. The simulator is reached directly.
        self.env.update(https_proxy=DEAD_PROXY, HTTPS_PROXY=DEAD_PROXY, no_proxy=host, NO_PROXY=host)
        self.tv(host, mac)

    def tv(self, host=None, mac=MAC, name="living"):
        """The config: one Samsung TV, current (mac None: none saved)."""
        extra = f" mac={mac}" if mac else ""
        self.config.write_text(f'BEAM_TV={name}\nBEAM_TV_{name}="samsung {host or self.host}{extra}"\n')

    def tvs(self, *lines, current="living"):
        """The config: TVs as (name, value) pairs, and BEAM_TV=current (None: no BEAM_TV line)."""
        text = "" if current is None else f"BEAM_TV={current}\n"
        self.config.write_text(text + "".join(f'BEAM_TV_{n}="{v}"\n' for n, v in lines))

    @property
    def keys_dir(self):
        return self.config.parent / "keys"

    def token(self, name="living"):
        return self.keys_dir / f"{name}.samsung-token"

    def beam(self, *args, env=None, impl=None, timeout=90, input=None):
        """beam <args>; impl "python" runs the bash beam alone (BEAM_NO_CORE=1)."""
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=env,
                              timeout=timeout, cwd=self.root, check=False, input=input)

    def samsungtv_runs(self):
        try:
            return self.runs_log.read_text().splitlines()
        except FileNotFoundError:
            return []


class BeamTestCase(unittest.TestCase):
    """The simulator as the Samsung TV called living, paired once per class (beam tv pair)."""

    hands_back = False   # runs the Python samsungtv with BEAM_IMPL=go too: the hand-back tests

    @classmethod
    def setUpClass(cls):
        if GO and not cls.hands_back and not SAMSUNG_DRIVER:
            raise unittest.SkipTest("beam-core has no samsung driver yet: it hands Samsung TVs back to the bash "
                                    "beam (Go core phase 3, #98; the HandedBack tests check that)")
        python_samsungtv()
        if not shutil.which("jq"):
            skip_or_fail("beam needs jq")
        cls.sim = sim()
        cls.sim.reset()
        cls.home = BeamHome(cls.sim.host)
        p = cls.home.beam("tv", "pair", impl="python")
        if p.returncode:
            cls.home.cleanup()
            raise AssertionError(f"pairing: {p.returncode} {p.stdout!r} {p.stderr!r}")

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def setUp(self):
        self.sim.reset()
        self.home.tv()
        shutil.rmtree(self.home.state, ignore_errors=True)
        shutil.rmtree(self.home.root / "run" / "beam-sleep", ignore_errors=True)
        self.home.runs_log.unlink(missing_ok=True)

    def beam(self, *args, **kw):
        return self.home.beam(*args, **kw)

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
        if GO and not self.hands_back:
            if in_go(args):   # the Go beam did it: the Python samsungtv never ran
                self.assertEqual(self.home.samsungtv_runs(), [], f"{what} ran the Python samsungtv")
            else:   # not Go's yet: handed back to bash, which ran samsungtv
                self.assertTrue(self.home.samsungtv_runs(), f"{what} wasn't handed back to samsungtv")

    def ok(self, *args, out=b"", err=b"", **kw):
        """beam <args> exits 0 and prints exactly out and err (either may be a pattern)."""
        # check looks at what this run ran, and only this run: a test's earlier commands (beam
        # tv pair, still the Python one) aren't this command's
        self.home.runs_log.unlink(missing_ok=True)
        p = self.beam(*args, **kw)
        self.check(p, 0, out, err, args)
        return p

    def fails(self, *args, err, out=b"", code=1, **kw):
        """beam <args> exits code (1), prints out (nothing by default) and says exactly err."""
        self.home.runs_log.unlink(missing_ok=True)   # this run's alone, as in ok
        p = self.beam(*args, **kw)
        self.check(p, code, out, err, args)
        return p

    def same_both_ways(self, *args, env=None, input=None):
        """What goes back to the bash beam: beam-core was asked, handed it back (the samsungtv
        shim ran), and the Go beam's run and the bash beam's alone are the same, each on a
        TV just reset."""
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        what = f"beam {' '.join(map(str, args))}"
        self.sim.reset()
        self.home.runs_log.unlink(missing_ok=True)
        self.home.core_log.unlink(missing_ok=True)
        go = self.beam(*args, env=env, input=input)
        go_runs = self.home.samsungtv_runs()
        self.assertTrue(harness.asked(self.home.core_log), f"{what}: beam-core never ran")
        self.assertTrue(go_runs, f"{what}: beam-core didn't hand it back to samsungtv (has it a samsung driver? "
                                 "SAMSUNG_DRIVER)")
        self.sim.reset()
        self.home.runs_log.unlink(missing_ok=True)
        py = self.beam(*args, env=env, input=input, impl="python")
        self.assertTrue(self.home.samsungtv_runs(), f"{what}: the bash beam didn't run samsungtv")
        self.assertEqual((go.returncode, go.stdout, go.stderr), (py.returncode, py.stdout, py.stderr), what)
        # and samsungtv was asked the same (a "key up back" handed on as "key down back" would
        # still exit 0 and print nothing)
        self.assertEqual(go_runs, self.home.samsungtv_runs(), f"{what}: samsungtv's arguments")
        return go
