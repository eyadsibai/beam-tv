"""What the Google Cast contract tests (test_beam_chromecast.py, test_cast_pipe.py) share: the
Cast simulator, the Python chromecast.py, and a scratch home with beam installed in it whose
only TV is the simulator.

beam reaches a Cast device through .local/share/beam/chromecast.py today (pychromecast, run
by uv), and `cast` drives it through `chromecast.py pipe`. The tests run both ways:

  BEAM_IMPL=python (the default)  the bash beam with BEAM_NO_CORE=1, which runs chromecast.py
                                  through uv; the pipe tests run `chromecast.py pipe`
  BEAM_IMPL=go                    the bash beam with beam-core beside it; a uv on the PATH notes
                                  each run of chromecast.py, so a Go beam that hands a Cast
                                  command back to bash can't pass. The pipe tests run
                                  `beam-core chromecast-pipe`. Until beam-core has a chromecast
                                  driver (Go core phase 6, #101: CAST_DRIVER below, which part 3
                                  sets) and the pipe (CAST_PIPE, part 4), those tests skip,
                                  saying so (not a failure, even under BEAM_CONTRACT_STRICT:
                                  there's nothing to test yet), and HandedBack checks every
                                  command goes back to bash unchanged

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
import os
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
CHROMECAST = ROOT / ".local" / "share" / "beam" / "chromecast.py"
sys.path.insert(0, str(HERE))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import Lines, skip_or_fail, stub, uv_dirs, wait_for  # noqa: E402,F401

GO = harness.IMPL == "go"
# Whether beam-core has a chromecast driver (part 3 of #101 sets it), and the pipe helper
# `beam-core chromecast-pipe` (part 4). Explicit switches, not probes, so a driver that starts
# handing commands back fails the tests instead of quietly skipping them.
CAST_DRIVER = False
CAST_PIPE = False
PORTS = (8009, 8443, 8008)   # CASTV2 (TLS), eureka_info over HTTPS, and HTTP (eureka, /_sim/)
NAME, MODEL = "Kitchen TV", "Chromecast Ultra"
DEAD_PROXY = lg.DEAD_PROXY
NOWHERE = "127.0.0.9"        # a loopback address nothing answers on
# What the bash beam needs on its PATH, besides uv, python3 and the stubs BeamHome puts there
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column")

_chromecast_failed = None
_chromecast_ok = False


def python_chromecast():
    """Checks the Python chromecast.py can start here, with pychromecast in uv's cache (fetched
    now when it can be); skips, or fails under strict, when it can't (offline, say)."""
    global _chromecast_ok, _chromecast_failed
    if _chromecast_ok:
        return
    if _chromecast_failed:
        skip_or_fail(_chromecast_failed)
    uv = shutil.which("uv")
    if not uv:
        _chromecast_failed = "the Python chromecast.py runs with uv, which isn't on PATH"
        skip_or_fail(_chromecast_failed)
    tmp = tempfile.mkdtemp(prefix="beam-chromecast-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    # uv sets up the script's packages (pychromecast) before it runs, --help too
    try:
        p = subprocess.run([uv, "run", "-q", "--script", str(CHROMECAST), "--help"], capture_output=True, text=True,
                           timeout=300, check=False, env=lg.probe_env(tmp))
        why = p.returncode and (p.stderr.strip().splitlines() or [f"exit status {p.returncode}"])[-1]
    except (OSError, subprocess.TimeoutExpired) as e:
        why = str(e)
    if why:
        _chromecast_failed = f"the Python chromecast.py can't start here: {why}"
        skip_or_fail(_chromecast_failed)
    _chromecast_ok = True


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
    """A scratch HOME with beam installed in it (beam-core beside it with BEAM_IMPL=go), whose
    config's only TV is the simulator (kind chromecast, called kitchen), and a uv on its PATH
    that notes each run of chromecast.py, then runs the real uv."""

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
        if GO:
            (install / "bin" / "beam-core").symlink_to(harness.core())
            os.utime(self.beam_path, (0, 0))   # beam doesn't run a beam-core older than itself
        for tool in ("python3", *TOOLS):
            found = sys.executable if tool == "python3" else shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        stub(self.bin / "avahi-resolve", "import sys; sys.exit(1)\n")    # mDNS finds no TV
        self.runs_log = self.root / "chromecast-runs"
        uv = shutil.which("uv") or "/nonexistent/uv"
        shim = self.bin / "uv"
        shim.write_text("#!/bin/sh\ncase \"$*\" in *chromecast.py*) "
                        f"echo \"$*\" >> \"{self.runs_log}\" ;; esac\nexec \"{uv}\" \"$@\"\n")
        shim.chmod(0o755)
        self.env.update(PATH=str(self.bin), XDG_RUNTIME_DIR=str(self.root / "run"), **uv_dirs())
        # No test reaches the internet, even one that goes wrong: HTTPS goes to a proxy that
        # isn't there (YouTube's lounge, which pychromecast's requests takes it for). The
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
        """beam <args>; impl "python" runs the bash beam alone (BEAM_NO_CORE=1)."""
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=env,
                              timeout=timeout, cwd=self.root, check=False, input=input)

    def pipe_argv(self, host=None, impl=None):
        """The pipe helper: `chromecast.py pipe <host>` through uv, or `beam-core chromecast-pipe <host>`."""
        host = host or self.host
        if (impl or harness.IMPL) == "go":
            return [harness.core(), "chromecast-pipe", host]
        return [str(self.bin / "uv"), "run", "-q", "--script", str(CHROMECAST), "pipe", host]

    def pipe(self, host=None, env=None, impl=None):
        """The pipe helper as a child, its stdin and stdout pipes, stderr captured to a file."""
        err = tempfile.TemporaryFile()
        p = subprocess.Popen(self.pipe_argv(host, impl), stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=err,
                             env={**self.env, **(env or {})}, cwd=self.root, text=True, start_new_session=True)
        harness.reap_on_exit(p)
        p.err_file = err
        return p

    def chromecast_runs(self):
        try:
            return self.runs_log.read_text().splitlines()
        except FileNotFoundError:
            return []

    def log(self):
        try:
            return (self.state / "beam.log").read_text()
        except FileNotFoundError:
            return ""


class CastTestCase(unittest.TestCase):
    """The simulator as the Cast device called kitchen, reset before each test."""

    hands_back = False   # runs the Python chromecast.py with BEAM_IMPL=go too: the hand-back tests
    needs = "driver"     # what of beam-core's the class tests: "driver" (beam) or "pipe"

    @classmethod
    def setUpClass(cls):
        have = CAST_PIPE if cls.needs == "pipe" else CAST_DRIVER
        if GO and not cls.hands_back and not have:
            raise unittest.SkipTest(
                "beam-core has no `chromecast-pipe` yet (Go core phase 6, #101, part 4)" if cls.needs == "pipe" else
                "beam-core has no chromecast driver yet: it hands Cast devices back to the bash beam (Go core "
                "phase 6, #101; the HandedBack tests check that)")
        if GO and cls.hands_back and CAST_DRIVER:
            raise unittest.SkipTest("beam-core has a chromecast driver: nothing is handed back")
        python_chromecast()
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
        self.home.runs_log.unlink(missing_ok=True)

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
        if GO and not self.hands_back:   # the Go beam did it: the Python chromecast.py never ran
            self.assertEqual(self.home.chromecast_runs(), [], f"{what} ran the Python chromecast.py")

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

    def same_both_ways(self, *args, runs, env=None, input=None):
        """What goes back to the bash beam: the Go beam's run and the bash beam's are the same,
        each from a device as just reset. runs: whether the command reaches chromecast.py,
        checked straight after the Go run (before the bash run can note one), so a Go beam
        that answers a Cast command itself fails here. A command that doesn't (off, key, ...)
        is held to the bash beam's output only."""
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        what = f"beam {' '.join(map(str, args))}"
        self.home.runs_log.unlink(missing_ok=True)
        go = self.beam(*args, env=env, input=input)
        if runs:
            self.assertTrue(self.home.chromecast_runs(), f"{what}: beam-core didn't hand it back to chromecast.py "
                                                         "(has it a chromecast driver? CAST_DRIVER)")
        else:
            self.assertEqual(self.home.chromecast_runs(), [], f"{what} ran chromecast.py")
        self.home.runs_log.unlink(missing_ok=True)
        self.sim.reset()   # the same device for both: vol up starts from 30 again
        py = self.beam(*args, env=env, input=input, impl="python")
        self.assertEqual((go.returncode, go.stdout, go.stderr), (py.returncode, py.stdout, py.stderr), what)
        return go
