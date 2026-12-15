"""What test_names.py needs of a Samsung TV: the Samsung simulator, and a scratch home with
beam installed in it whose only TV is the simulator. Samsung's own contract tests are in Go
(core/internal/contract/samsung).

A Samsung TV's commands are beam-core's: the Go beam does them, and the bash beam has
beam-core do the TV's part of what it keeps (beam-core tv). So the tests run the real bash
`beam` with beam-core beside it, with BEAM_IMPL=go only. A tripwire samsungtv (the Python
tool, which is gone) on the PATH notes each run, and fails the test that made it.

The simulator (tests/sim/samsungtv_sim.py) serves on the fixed ports a real TV uses (8001
and 8002 for the remote API, 9197 for DLNA and its /_sim/ endpoints) and answers SSDP on
1900 (dlna asks the TV's address for its RenderingControl there). So it gets an address of
its own: on Linux a free one in 127.0.0.0/8; elsewhere 127.0.0.1, when those ports are free.
When they aren't, the tests skip; BEAM_CONTRACT_STRICT=1 (CI) fails instead.

Nothing here reaches past loopback: the home has BEAM_NO_DISCOVERY=1 (harness.Home).
"""
import atexit
import json
import pathlib
import random
import shutil
import socket
import subprocess
import sys
import threading
import unittest
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
SIM = ROOT / "tests" / "sim" / "samsungtv_sim.py"
sys.path.insert(0, str(HERE))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import skip_or_fail, stub, wait_for  # noqa: E402,F401

GO = harness.IMPL == "go"
TCP_PORTS = (8001, 8002, 9197)   # the remote API (ws/REST, wss/REST), DLNA and /_sim/
MAC = "02:00:00:00:00:30"        # the simulator's wifiMac
DEAD_PROXY = lg.DEAD_PROXY
# What the bash beam needs on its PATH, besides python3 and the stubs Home puts there
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column")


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
                 refuse=False, refusal="", reason="", fault="")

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


class BeamHome(harness.Home):
    """A scratch HOME with beam installed in it, beam-core beside it, whose config's only TV is
    the simulator, and a tripwire samsungtv on its PATH."""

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
        self.core_path = install / "bin" / "beam-core"
        harness.core_shim(self.core_path, self.core_log)
        for tool in ("python3", *TOOLS):
            found = sys.executable if tool == "python3" else shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        stub(self.bin / "avahi-resolve", "import sys; sys.exit(1)\n")    # mDNS finds no TV
        self.runs_log = self.root / "samsungtv-runs"
        shim = self.bin / "samsungtv"
        shim.write_text(f'#!/bin/sh\necho "$*" >> "{self.runs_log}"\necho "samsungtv: gone (a test stub)" >&2\nexit 127\n')
        shim.chmod(0o755)
        self.env.update(PATH=str(self.bin), XDG_RUNTIME_DIR=str(self.root / "run"))
        # No test reaches the internet, even one that goes wrong: HTTPS goes to a proxy that
        # isn't there. The simulator is reached directly.
        self.env.update(https_proxy=DEAD_PROXY, HTTPS_PROXY=DEAD_PROXY, no_proxy=host, NO_PROXY=host)
        self.tv(host, mac)

    def tv(self, host=None, mac=MAC, name="living"):
        """The config: one Samsung TV, current (mac None: none saved)."""
        extra = f" mac={mac}" if mac else ""
        self.config.write_text(f'BEAM_TV={name}\nBEAM_TV_{name}="samsung {host or self.host}{extra}"\n')

    def beam(self, *args, env=None, impl=None, timeout=90, input=None):
        """beam <args>; impl "python" keeps the command in the bash beam (BEAM_NO_CORE=1),
        which still has beam-core do the TV's part (beam-core tv)."""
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

    @classmethod
    def setUpClass(cls):
        if not GO:   # the bash beam runs beam-core for a Samsung TV's commands: nothing to test without it
            raise unittest.SkipTest("beam's Samsung commands are the Go beam's (beam-core): BEAM_IMPL=go")
        if not shutil.which("jq"):
            skip_or_fail("beam needs jq")
        cls.sim = sim()
        cls.sim.reset()
        cls.home = BeamHome(cls.sim.host)
        p = cls.home.beam("tv", "pair")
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
        self.addCleanup(self.no_samsungtv)

    def no_samsungtv(self):
        # The tripwire, after every test: a run in the background or behind || true, whose
        # exit status no check saw, still fails it
        self.assertEqual(self.home.samsungtv_runs(), [], "something ran samsungtv, which is gone")

    def beam(self, *args, **kw):
        return self.home.beam(*args, **kw)
