"""Loopback LG simulator and Beam TV command helpers. Every command uses a scratch home and the normal beam tv entry point.

The Go simulator (core/cmd/lg-sim) serves on the fixed ports a real TV uses (3000, 3001, 36866
and 1817 for its /_sim/ endpoints). It binds every required port on its own loopback address:
on Linux a free one in 127.0.0.0/8, elsewhere 127.0.0.1. When it cannot start, the tests skip;
BEAM_CONTRACT_STRICT=1 (CI) fails instead.

beam tv runs with a PATH of its own (Home.bin): stubs for what it would otherwise find
on this computer. avahi-resolve answers nothing, so a test can't
find a real TV through mDNS; mpv, yt-dlp and cast are stubs a test puts there when it needs
them. Nothing here reaches past loopback, except the Wake-on-LAN test, which only runs where
a broadcast can't wake anything real (the sealed emulator/e2e namespace)."""
import atexit
import ipaddress
import json
import os
import pathlib
import queue
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(HERE))
import harness  # noqa: E402
sys.path.insert(0, str(ROOT / "tests"))
from sim.go_sim import SimBinaryError, sim_binary  # noqa: E402

STRICT = bool(os.environ.get("BEAM_CONTRACT_STRICT"))
# Where an unknown command points: beam tv's own help in Go, lgtv's in Python
SEE_HELP = b"see: beam tv --help"
SCREEN = [24, 32, 48]           # the simulator's default screenshot: a dark launcher, not black
LIVETV = "com.webos.app.livetv"
DEAD_PROXY = "http://127.0.0.1:9"
HOME_APP = "com.webos.app.home"
INPUTS = {"HDMI_1": {"connected": False, "hdmiPlugIn": True}, "HDMI_2": {"connected": True, "hdmiPlugIn": True},
          "HDMI_3": {"connected": False, "hdmiPlugIn": False}, "HDMI_4": {"connected": False, "hdmiPlugIn": False}}


def skip_or_fail(why):
    """Skip, or under BEAM_CONTRACT_STRICT fail: in CI a skip mustn't pass for a pass."""
    if STRICT:
        raise AssertionError(f"{why} (BEAM_CONTRACT_STRICT is set)")
    raise unittest.SkipTest(why)


_argv = None


def implementation():
    """Run the installed Beam through its public tv command."""
    global _argv
    if _argv:
        return _argv
    tmp = tempfile.mkdtemp(prefix="beam-lgtv-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    link = pathlib.Path(tmp) / "beam"
    harness.install_beam(link)
    _argv = [str(link), "tv"]
    return _argv


def sim_argv():
    """The test-only Go simulator, ready for e2e's preparation too."""
    try:
        return [sim_binary("lg-sim")]
    except SimBinaryError as e:
        if e.explicit:
            raise AssertionError(str(e)) from e
        skip_or_fail(str(e))


# The simulator is on a loopback address of its own (127.x.y.z), which NO_PROXY's 127.0.0.1
# doesn't cover: never send its control requests through HTTP(S)_PROXY
DIRECT = urllib.request.build_opener(urllib.request.ProxyHandler({}))


class Sim:
    """core/cmd/lg-sim on its own loopback address, in a process group of its own,
    which goes when the run does."""

    def __init__(self, *extra):
        """extra: more of lg-sim's options (--dlna, --wol, --mac ...)."""
        # Let the Go simulator bind its fixed ports before exposing its address.
        # A separate free-port check followed by launch can lose a port to another test.
        self.proc = subprocess.Popen([*sim_argv(), *extra, "--host", ""], stdout=subprocess.PIPE,
                                     stderr=subprocess.STDOUT, text=True, start_new_session=True)
        harness.reap_on_exit(self.proc)
        first = []
        reader = threading.Thread(target=lambda: first.append(self.proc.stdout.readline()), daemon=True)
        reader.start()
        reader.join(120)
        line = first[0] if first else None
        prefix = "LG webOS simulator on "
        host = (line or "").removeprefix(prefix).partition(":")[0]
        try:
            loopback = ipaddress.IPv4Address(host).is_loopback
        except ValueError:
            loopback = False
        ready = (f"{prefix}{host}: SSAP 3000/3001, pointer socket, DIAL 36866, SSDP; "
                 "state on :1817/_sim/state\n")
        if not loopback or line != ready:
            self.stop()
            why = (f"lg-sim didn't start (exit status {self.proc.returncode}): "
                   f"{'no output in 120 s' if line is None else repr(line)}")
            if os.environ.get("BEAM_SIM_DIR"):
                # A caller-supplied binary that cannot run the required simulator
                # is a failed fixture, even outside strict mode.
                raise AssertionError(why)
            raise RuntimeError(why)
        self.host = host
        self.drain = threading.Thread(target=self.proc.stdout.read, daemon=True)
        self.drain.start()

    def request(self, method, path, data=None):
        req = urllib.request.Request(f"http://{self.host}:1817{path}", data=data, method=method,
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

    def reset(self):
        """A TV as just turned on, paired with whoever was, showing Live TV."""
        self.set(clear=True, pairing="accept", power="Active", keyboard=False, text="", app=LIVETV,
                 screenshot=SCREEN, sound_output="tv_speaker", stall_handshakes=0, volume=12, muted=False,
                 inputs=INPUTS, errors={}, unanswered=[], quick_start=False, dial_reattach=True, dial_errors=0,
                 dial_garbled=0, dial_screens=True, standby_dial=True,
                 dial_stop_refused=False)

    def stop(self):
        harness.stop_group(self.proc)
        if getattr(self, "drain", None):
            self.drain.join(5)
        self.proc.stdout.close()


_sim = None
_sim_failed = None


def sim():
    """The one simulator every LG contract test shares, started on first use. When it can't
    start, the tests skip, or fail under strict."""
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


def release_sim():
    """Stops the shared simulator (the next sim() starts another): off Linux it's on
    127.0.0.1, where its SSDP port (1900) is the one the DLNA tests need."""
    global _sim
    if _sim is not None:
        _sim.stop()
        _sim = None


def stub(path, script):
    """An executable Python script at path, run by this Python."""
    path.write_text(f"#!{sys.executable}\n{script}")
    path.chmod(0o755)
    return path


def probe_env(tmp):
    """The environment for a start-up probe: a scratch HOME and XDG folders, since a Python
    tool moves old settings into Beam's before it even reads --help, and the real ones must
    never be touched; uv's own cache and Pythons stay, so nothing is fetched again."""
    tmp = pathlib.Path(tmp)
    env = {**os.environ, **uv_dirs(), "HOME": str(tmp), "BEAM_NO_DISCOVERY": "1"}
    for name, sub in (("XDG_CONFIG_HOME", "config"), ("XDG_STATE_HOME", "state"),
                      ("XDG_DATA_HOME", "share"), ("XDG_CACHE_HOME", "cache")):
        env[name] = str(tmp / sub)
    return env


def uv_dirs():
    """uv's own cache and Pythons, so a uv script starts from what's already fetched."""
    env = {k: v for k, v in os.environ.items() if k.startswith("UV_")}
    cache = os.environ.get("XDG_CACHE_HOME") or os.path.expanduser("~/.cache")
    env.setdefault("UV_CACHE_DIR", os.path.join(cache, "uv"))
    data = os.environ.get("XDG_DATA_HOME") or os.path.expanduser("~/.local/share")
    if os.path.isdir(os.path.join(data, "uv", "python")):
        env.setdefault("UV_PYTHON_INSTALL_DIR", os.path.join(data, "uv", "python"))
    return env


class Home(harness.Home):
    """A scratch HOME whose config's only TV is the simulator, with a PATH of its own."""

    def __init__(self, host, mac=None):
        super().__init__()
        self.host = host
        self.pictures = self.root / "Pictures"
        self.state = self.root / "state" / "beam"
        (self.root / "run").mkdir(mode=0o700)
        for tool in ("uv", "python3"):
            found = shutil.which("uv") if tool == "uv" else sys.executable
            if found:
                (self.bin / tool).symlink_to(found)
        stub(self.bin / "avahi-resolve", "import sys; sys.exit(1)\n")   # mDNS finds no TV
        self.env.update(PATH=str(self.bin), XDG_RUNTIME_DIR=str(self.root / "run"),
                        XDG_PICTURES_DIR=str(self.pictures), **uv_dirs())
        # HTTPS (developer.lge.com, YouTube) goes to a proxy that isn't there, so no test
        # reaches the internet, even one that goes wrong; the simulator is reached directly
        # (websockets takes the proxy for wss:// too). Plain HTTP (screenshots) goes direct.
        self.env.update(https_proxy=DEAD_PROXY, HTTPS_PROXY=DEAD_PROXY, no_proxy=host, NO_PROXY=host)
        self.tv(host, mac)

    def tv(self, host, mac=None):
        extra = f" mac={mac}" if mac else ""
        self.config.write_text(f'BEAM_TV=living\nBEAM_TV_living="lg {host}{extra}"\n')

    @property
    def key(self):
        return self.config.parent / "keys" / "living.lg-client-key"

    def argv(self, tool="lgtv"):
        return list(implementation())

    def lgtv(self, *args, env=None, timeout=60, input=None):
        return subprocess.run(self.argv() + [str(a) for a in args], capture_output=True, input=input,
                              env={**self.env, **(env or {})}, timeout=timeout, cwd=self.root, check=False)

    def popen(self, *args, env=None, **kw):
        return subprocess.Popen(self.argv() + [str(a) for a in args], env={**self.env, **(env or {})},
                                cwd=self.root, **kw)


class Lines:
    """A child's stdout, line by line, with a deadline: a reader thread feeds a queue, so a
    child that goes quiet can't block a test past it. EOF ends the lines."""

    def __init__(self, stream):
        self.queue = queue.Queue()
        threading.Thread(target=self._read, args=(stream,), daemon=True).start()

    def _read(self, stream):
        for line in stream:
            self.queue.put(line)
        self.queue.put(None)

    def next(self, timeout=15):
        """The next line, or None at EOF or after timeout seconds."""
        try:
            line = self.queue.get(timeout=timeout)
        except queue.Empty:
            return None
        if line is None:
            self.queue.put(None)
        return line


def wait_for(fn, timeout=15, what="the condition"):
    end = time.monotonic() + timeout
    last = None
    while time.monotonic() < end:
        last = fn()
        if last:
            return last
        time.sleep(0.1)
    raise AssertionError(f"timed out after {timeout}s waiting for {what} (last: {last!r})")


class LGTestCase(unittest.TestCase):
    """One scratch home per class, paired with the simulator once; the simulator and the
    home's state are reset before each test."""

    mac = None

    @classmethod
    def setUpClass(cls):
        implementation()
        cls.sim = sim()
        cls.sim.reset()
        cls.home = Home(cls.sim.host, cls.mac)
        p = cls.home.lgtv("pair")
        if p.returncode:
            cls.home.cleanup()
            raise AssertionError(f"lgtv pair failed ({p.returncode}): {p.stdout!r} {p.stderr!r}")

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def setUp(self):
        self.sim.reset()
        self.home.tv(self.sim.host, self.mac)
        shutil.rmtree(self.home.state, ignore_errors=True)   # what was on before, from other tests

    def lgtv(self, *args, **kw):
        return self.home.lgtv(*args, **kw)

    def ok(self, *args, out=b"", err=b"", **kw):
        """lgtv <args> exits 0 and prints exactly out and err."""
        p = self.lgtv(*args, **kw)
        self.assertEqual((p.returncode, p.stdout, p.stderr), (0, out, err), f"lgtv {' '.join(map(str, args))}")
        return p

    def fails(self, *args, err, out=b"", **kw):
        """lgtv <args> exits 1, prints out (nothing by default), and says exactly err on stderr."""
        p = self.lgtv(*args, **kw)
        self.assertEqual((p.returncode, p.stdout, p.stderr), (1, out, err), f"lgtv {' '.join(map(str, args))}")
        return p
