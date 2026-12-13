"""What the Google Cast contract tests (test_beam_chromecast.py, test_cast_pipe.py) share: the
Cast simulator, and a scratch home with beam and beam-core installed in it whose only TV is the
simulator.

A Cast device's commands are beam-core's, whichever beam takes them. The tests run both ways:

  BEAM_IMPL=python (the default)  the bash beam keeps the command (BEAM_NO_CORE=1), as it does a
                                  scene's lines, and runs beam-core tv for the device
  BEAM_IMPL=go                    the bash beam hands it to the Go beam (beam-core beam)

Either way the same is printed and the same reaches the device, and uv never runs (a stand-in on
the PATH notes it, and fails): chromecast.py, the uv script before this, is gone.

The simulator (tests/sim/cast_sim.py, stdlib) serves on the fixed ports a real device uses
(8009 for CASTV2, 8443 and 8008 for eureka_info, and 8008 for its /_sim/ endpoints), so it
gets an address of its own: on Linux a free one in 127.0.0.0/8; elsewhere 127.0.0.1, when
those ports are free. When they aren't, the tests skip; BEAM_CONTRACT_STRICT=1 (CI) fails.

Nothing here reaches past loopback: the home has BEAM_NO_DISCOVERY=1 (harness.Home), and
HTTPS other than the simulator's goes to a proxy that isn't there, so YouTube's lounge
servers are never reached (the YouTube tests stop once the simulator has handed out a
screen id).
"""
import atexit
import json
import pathlib
import random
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
SIM = ROOT / "tests" / "sim" / "cast_sim.py"
sys.path.insert(0, str(HERE))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import Lines, skip_or_fail, stub, wait_for  # noqa: E402,F401

GO = harness.IMPL == "go"
PORTS = (8009, 8443, 8008)   # CASTV2 (TLS), eureka_info over HTTPS, and HTTP (eureka, /_sim/)
NAME, MODEL = "Kitchen TV", "Chromecast Ultra"
DEAD_PROXY = lg.DEAD_PROXY
NOWHERE = "127.0.0.9"        # a loopback address nothing answers on
# What the bash beam needs on its PATH, besides python3 and the stubs BeamHome puts there
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column")

def ports_free(host):
    socks = []
    try:
        for port in PORTS:
            s = socket.socket()
            socks.append(s)
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            s.bind((host, port))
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
    skip_or_fail("the Cast simulator needs ports 8009, 8443 and 8008 on 127.0.0.1, and they're taken")


class Sim:
    """tests/sim/cast_sim.py as a child process on its own loopback address, in a process group
    of its own, which goes when the run does."""

    def __init__(self):
        self.host = sim_host()
        self.proc = subprocess.Popen([sys.executable, "-B", str(SIM), "--host", self.host], stdout=subprocess.PIPE,
                                     stderr=subprocess.STDOUT, text=True, start_new_session=True)
        harness.reap_on_exit(self.proc)
        first = []
        reader = threading.Thread(target=lambda: first.append(self.proc.stdout.readline()), daemon=True)
        reader.start()
        reader.join(60)
        line = first[0] if first else None
        if not line or "Cast simulator on" not in line:
            self.stop()
            raise RuntimeError(f"cast_sim.py didn't start (exit status {self.proc.returncode}): "
                               f"{'no output in 60 s' if line is None else repr(line)}")
        self.drain = threading.Thread(target=self.proc.stdout.read, daemon=True)
        self.drain.start()

    def request(self, method, path, data=None):
        req = urllib.request.Request(f"http://{self.host}:8008{path}", data=data, method=method,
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
        """A device as just plugged in: idle, volume 30, unmuted, every mode off, nothing recorded."""
        self.set(reset=True, refuse=False)

    def sent(self, ns=None, skip_heartbeat=True):
        """The messages the device received: (namespace, type, destination), in order."""
        return [(m["ns"], m["type"], m["dest"]) for m in self.state()["messages"]
                if (ns is None or m["ns"] == ns) and not (skip_heartbeat and m["ns"] == "tp.heartbeat")]

    def types(self, ns):
        return [t for _, t, _ in self.sent(ns)]

    def stop(self):
        harness.stop_group(self.proc)
        if getattr(self, "drain", None):
            self.drain.join(5)
        self.proc.stdout.close()


_sim = None
_sim_failed = None


def sim():
    """The one simulator the Cast tests share, started on first use."""
    global _sim, _sim_failed
    if _sim is None and _sim_failed is None:
        try:
            _sim = Sim()
            atexit.register(_sim.stop)
        except RuntimeError as e:
            _sim_failed = str(e)
    if _sim is None:
        skip_or_fail(_sim_failed)
    return _sim


class CastHome(harness.Home):
    """A scratch HOME with beam and beam-core installed in it, whose config's only TV is the
    simulator (kind chromecast, called kitchen), and a uv on its PATH that notes each run and
    fails: nothing for a Cast device needs it."""

    def __init__(self, host):
        super().__init__()
        self.host = host
        self.state = self.root / "state" / "beam"
        (self.root / "run").mkdir(mode=0o700)
        install = self.root.resolve() / "install"   # as beam's readlink -f sees it (macOS: /private/var)
        (install / "bin").mkdir(parents=True)
        (install / "share").mkdir()
        (install / "share" / "beam").symlink_to(harness.SHARE)
        self.beam_path = install / "bin" / "beam"
        shutil.copy2(ROOT / ".local" / "bin" / "beam", self.beam_path)
        (install / "bin" / "beam-core").symlink_to(harness.core())
        for tool in ("python3", *TOOLS):
            found = sys.executable if tool == "python3" else shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        stub(self.bin / "avahi-resolve", "import sys; sys.exit(1)\n")    # mDNS finds no TV
        self.uv_log = self.root / "uv-runs"
        shim = self.bin / "uv"
        shim.write_text(f'#!/bin/sh\necho "$*" >> "{self.uv_log}"\n'
                        'echo "uv: not here (a test stub)" >&2\nexit 127\n')
        shim.chmod(0o755)
        self.env.update(PATH=str(self.bin), XDG_RUNTIME_DIR=str(self.root / "run"))
        # No test reaches the internet, even one that goes wrong: HTTPS goes to a proxy that
        # isn't there (YouTube's lounge). The
        # simulator is reached directly.
        self.env.update(https_proxy=DEAD_PROXY, HTTPS_PROXY=DEAD_PROXY, no_proxy=host, NO_PROXY=host)
        self.tv()

    def tv(self, host=None, name="kitchen"):
        """The config: one Cast device, current."""
        self.config.write_text(f'BEAM_TV={name}\nBEAM_TV_{name}="chromecast {host or self.host}"\n')

    def tvs(self, *lines, current="kitchen"):
        text = "" if current is None else f"BEAM_TV={current}\n"
        self.config.write_text(text + "".join(f'BEAM_TV_{n}="{v}"\n' for n, v in lines))

    def beam(self, *args, env=None, impl=None, timeout=90, input=None):
        """beam <args>; impl "python": the bash beam keeps it (BEAM_NO_CORE=1)."""
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=env,
                              timeout=timeout, cwd=self.root, check=False, input=input)

    def pipe(self, host=None, env=None):
        """`beam-core chromecast-pipe <host>` as a child, its stdin and stdout pipes, stderr
        captured to a file."""
        err = tempfile.TemporaryFile()
        p = subprocess.Popen([harness.core(), "chromecast-pipe", host or self.host],
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=err,
                             env={**self.env, **(env or {})}, cwd=self.root, text=True, start_new_session=True)
        harness.reap_on_exit(p)
        p.err_file = err
        return p

    def uv_runs(self):
        return harness.runs(self.uv_log)

    def log(self):
        try:
            return (self.state / "beam.log").read_text()
        except FileNotFoundError:
            return ""


class CastTestCase(unittest.TestCase):
    """The simulator as the Cast device called kitchen, reset before each test."""

    needs = "driver"     # what of beam-core's the class tests: "driver" (through beam) or "pipe"

    @classmethod
    def setUpClass(cls):
        if cls.needs == "driver" and not shutil.which("jq"):
            skip_or_fail("beam needs jq")
        cls.sim = sim()
        cls.sim.reset()
        cls.home = CastHome(cls.sim.host)

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def setUp(self):
        self.sim.reset()
        self.home.tv()
        shutil.rmtree(self.home.state, ignore_errors=True)
        self.home.uv_log.unlink(missing_ok=True)

    def beam(self, *args, **kw):
        return self.home.beam(*args, **kw)

    def check(self, p, code, out, err, args):
        what = f"beam {' '.join(map(str, args))}"
        self.assertEqual(p.returncode, code, f"{what}: {p.stdout!r} {p.stderr!r}")
        for got, want, name in ((p.stdout, out, "stdout"), (p.stderr, err, "stderr")):
            if hasattr(want, "pattern"):
                self.assertRegex(got, want, f"{what}: {name}")
            else:
                self.assertEqual(got, want, f"{what}: {name}")
        self.assertEqual(self.home.uv_runs(), [], f"{what} ran uv")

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

    def same_both_ways(self, *args):
        """The Go beam's run and the bash beam's are the same, each from a device as just reset."""
        what = f"beam {' '.join(map(str, args))}"
        go = self.beam(*args, impl="go")
        self.sim.reset()
        bash = self.beam(*args, impl="python")
        self.assertEqual((go.returncode, go.stdout, go.stderr), (bash.returncode, bash.stdout, bash.stderr), what)
        return go
