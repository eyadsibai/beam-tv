"""What the Android TV contract tests (test_beam_androidtv.py) share: the remote-v2 simulator,
a stub adb, the Python androidtv, and a scratch home with beam installed in it whose only TV
is the simulator.

beam reaches an Android TV through .local/bin/androidtv today. The tests run the real bash
`beam` the way the LG and Samsung ones do:

  BEAM_IMPL=python (the default)  the bash beam with BEAM_NO_CORE=1, which runs androidtv
  BEAM_IMPL=go                    the bash beam with beam-core beside it; an androidtv on
                                  the PATH notes each run, so a Go beam that hands an
                                  Android TV command back to bash can't pass. beam-core's
                                  androidtv driver (Go core phase 5, #100: ANDROIDTV_DRIVER
                                  below) does the remote's own commands (GO_COMMANDS, and
                                  in_go); until part 4 (ANDROIDTV_REST) the rest must still
                                  go back to bash, so for those it's the other way round: a
                                  run that didn't hand them back fails

The simulator is Go (core/cmd/atv-sim, core/internal/sim/atvremote), built here with `go
build` unless BEAM_ATV_SIM names one already built. It serves the TV's pairing and remote on
random ports of a loopback address of its own (127.x.y.z on Linux, 127.0.0.1 elsewhere), and
the TV's line in the config points beam there with api_port= and pair_port=, so two runs at
once never share a port. Its /_sim/state and /_sim/set are on a third port.

adb is tests/stubs/adb.py, first on the home's PATH: it records each run's arguments (its
log is part of the contract) and answers from files in the home's adb folder. A real adb
would start a server, browse mDNS and keep a key in ~/.android.

Nothing here reaches past loopback. The home has BEAM_NO_DISCOVERY=1 (harness.Home) and no
ANDROIDTV_HOST; Wake-on-LAN is refused for a TV on this machine before any packet is made.
"""
import atexit
import json
import os
import pathlib
import random
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
ANDROIDTV = ROOT / ".local" / "bin" / "androidtv"
ADB_STUB = ROOT / "tests" / "stubs" / "adb.py"
FIXTURES = ROOT / "tests" / "fixtures"
sys.path.insert(0, str(HERE))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import skip_or_fail, wait_for  # noqa: E402,F401

GO = harness.IMPL == "go"
# Whether beam-core has an androidtv driver. An explicit switch, not a probe, so a driver
# that starts handing commands back fails the tests instead of quietly skipping them: part 3
# of #100 set it, and from then on an androidtv run under BEAM_IMPL=go fails for a command
# the driver does (in_go).
ANDROIDTV_DRIVER = True
# Whether it does the rest too (what needs network debugging, type, the pipe and remote,
# apps, close and what Android TV can't do): part 4 of #100 sets it. Until then only
# GO_COMMANDS are Go's, and status and app only without adb (in_go).
ANDROIDTV_REST = False
# The commands the driver does from part 3 on (and `beam tv on|off`)
GO_COMMANDS = {"status", "on", "off", "vol", "volume", "mute", "unmute", "key", "input", "app", "open", "youtube",
               "play", "pause", "stop", "ff", "rew", "pair"}
# What it leaves to the Python androidtv while the TV has adb=1 (they use adb)
ADB_COMMANDS = {"status", "app"}
# The bash beam's own command words: a first word that isn't one may name a TV
BEAM_WORDS = GO_COMMANDS | {"tv", "pipe", "remote", "close", "notify", "type", "gridtype", "shot", "peek", "apps",
                            "cast", "screen"}
FEATURES = 0x1 | 0x2 | 0x4 | 0x20 | 0x40 | 0x200   # ping, key, IME, power, volume, app links
MAC = "02:00:00:00:00:40"             # the simulator's (atvremote.DefaultMAC)
NAME = "BRAVIA 4K VH2"                # the name in its certificate
VENDOR, MODEL = "Sony", "BRAVIA 4K VH2"
LAUNCHER = "com.google.android.tvlauncher"
DEAD_PROXY = lg.DEAD_PROXY
KEYCODES = {n: name.removeprefix("KEYCODE_")
            for name, n in json.loads((FIXTURES / "atvremote" / "keycodes.json").read_text()).items()}
# What the bash beam needs on its PATH, besides uv, python3 and the stubs Home puts there
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column")


_androidtv = None
_androidtv_failed = None


def python_androidtv():
    """Checks the Python androidtv can start here, with what uv needs (androidtvremote2)
    fetched now when it can be; skips, or fails under strict, when it can't (offline, say)."""
    global _androidtv, _androidtv_failed
    if _androidtv:
        return _androidtv
    if _androidtv_failed:
        skip_or_fail(_androidtv_failed)
    if not shutil.which("uv"):
        skip_or_fail("the Python androidtv runs with uv, which isn't on PATH")
    tmp = tempfile.mkdtemp(prefix="beam-androidtv-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    env = lg.probe_env(tmp)
    try:
        # uv makes the script's environment (androidtvremote2 and all) before running it
        p = subprocess.run([str(ANDROIDTV), "--help"], capture_output=True, text=True, timeout=300, check=False,
                           env=env)
        why = p.returncode and (p.stderr.strip().splitlines() or [f"exit status {p.returncode}"])[-1]
    except (OSError, subprocess.TimeoutExpired) as e:
        why = str(e)
    if why:
        _androidtv_failed = f"the Python androidtv can't start here: {why}"
        skip_or_fail(_androidtv_failed)
    _androidtv = [str(ANDROIDTV)]
    return _androidtv


_sim_binary = None
_sim_binary_failed = None


def sim_binary():
    """atv-sim: $BEAM_ATV_SIM, or built from core/ into a temp folder."""
    global _sim_binary, _sim_binary_failed
    if _sim_binary:
        return _sim_binary
    if os.environ.get("BEAM_ATV_SIM"):
        _sim_binary = os.path.abspath(os.environ["BEAM_ATV_SIM"])
        return _sim_binary
    if _sim_binary_failed:
        skip_or_fail(_sim_binary_failed)
    go = shutil.which("go")
    if not go:
        _sim_binary_failed = "the Android TV simulator is Go: it needs go (or BEAM_ATV_SIM=path/to/atv-sim)"
        skip_or_fail(_sim_binary_failed)
    tmp = tempfile.mkdtemp(prefix="beam-atv-sim-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    out = pathlib.Path(tmp) / "atv-sim"
    p = subprocess.run([go, "build", "-o", str(out), "./cmd/atv-sim"], cwd=ROOT / "core", capture_output=True,
                       text=True, timeout=600, check=False)
    if p.returncode:
        _sim_binary_failed = f"couldn't build the Android TV simulator: {p.stderr.strip()[-500:]}"
        skip_or_fail(_sim_binary_failed)
    _sim_binary = str(out)
    return _sim_binary


def sim_host():
    """A loopback address of the simulator's own: on Linux all of 127.0.0.0/8 is this machine."""
    if sys.platform.startswith("linux"):
        rnd = random.Random()
        return f"127.{rnd.randint(64, 250)}.{rnd.randint(0, 255)}.{rnd.randint(1, 254)}"
    return "127.0.0.1"


class Sim:
    """core/cmd/atv-sim as a child process, in a process group of its own, which goes when
    the run does."""

    def __init__(self, *extra):
        self.host = sim_host()
        self.proc = subprocess.Popen([sim_binary(), "--host", self.host, "--stdin", *extra], stdin=subprocess.PIPE,
                                     stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                                     start_new_session=True)
        harness.reap_on_exit(self.proc)
        first = []
        reader = threading.Thread(target=lambda: first.append(self.proc.stdout.readline()), daemon=True)
        reader.start()
        reader.join(60)
        line = first[0] if first else None
        try:
            info = json.loads(line or "")
        except ValueError:
            self.stop()
            raise RuntimeError(f"atv-sim didn't start (exit status {self.proc.returncode}): "
                               f"{'no output in 60 s' if line is None else repr(line)}") from None
        self.api_port, self.pair_port, self.control_port = info["api_port"], info["pair_port"], info["control_port"]
        self.drain = threading.Thread(target=self.proc.stdout.read, daemon=True)
        self.drain.start()

    def request(self, method, path, data=None):
        req = urllib.request.Request(f"http://{self.host}:{self.control_port}{path}", data=data, method=method,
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

    def keys(self):
        """The keys the TV got, by name (DPAD_UP, POWER, ...), each SHORT."""
        out = []
        for k in self.state()["keys"]:
            name = KEYCODES.get(k["code"], str(k["code"]))
            out.append(name if k["direction"] == 3 else f"{name}/{k['direction']}")
        return out

    def reset(self):
        """A TV as just turned on, showing its launcher, all going well; pairings are kept."""
        self.set(clear=True, power="on", volume=25, max=100, muted=False, app=LAUNCHER, vendor=VENDOR, model=MODEL,
                 ime_field=False, refuse_link=0, refuse_gap=0, refuse_text=False, refuse_keys=False, silent=[],
                 close_pairing=False, drop_pairing=False, refuse_pairing=0, reject_secret=False, ping_every=0,
                 features=FEATURES)

    def stop(self):
        if self.proc.poll() is None:
            try:
                self.proc.stdin.close()
            except OSError:
                pass
            try:
                self.proc.wait(10)
            except subprocess.TimeoutExpired:
                pass
        harness.stop_group(self.proc)
        if getattr(self, "drain", None):
            self.drain.join(5)
        self.proc.stdout.close()


_sim = None
_sim_failed = None


def sim():
    """The one simulator the Android TV tests share, started on first use."""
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


def in_go(args, adb=False):
    """Whether the Go beam does `beam <args>` on an Android TV (the rest it hands back); adb:
    the TV's line has adb=1."""
    if ANDROIDTV_REST:
        return True
    words = list(map(str, args))
    while words and words[0] in ("-t", "--tv") or words and words[0].startswith("--tv="):
        words = words[2:] if words[0] in ("-t", "--tv") else words[1:]
    if len(words) > 1 and words[0] not in BEAM_WORDS:   # a TV's name, or the start of one
        words = words[1:]
    if words[:1] == ["tv"]:
        return words[1:2] in (["on"], ["off"])
    if words[:2] == ["youtube", "search"] or words[:1] == ["apps"]:
        return False
    return bool(words) and words[0] in GO_COMMANDS and not (adb and words[0] in ADB_COMMANDS)


class BeamHome(harness.Home):
    """A scratch HOME with beam installed in it (beam-core beside it with BEAM_IMPL=go), whose
    config's only TV is the simulator, an androidtv on its PATH that notes each run and then
    runs the Python one, and the stub adb."""

    def __init__(self, sim):
        super().__init__()
        self.sim = sim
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
        self.runs_log = self.root / "androidtv-runs"
        shim = self.bin / "androidtv"
        shim.write_text(f'#!/bin/sh\necho "$*" >> "{self.runs_log}"\nexec "{ANDROIDTV}" "$@"\n')
        shim.chmod(0o755)
        self.adb_dir = self.root / "adb"
        self.adb_reset()
        self.env.update(PATH=str(self.bin), XDG_RUNTIME_DIR=str(self.root / "run"), ADB_STUB=str(self.adb_dir),
                        **lg.uv_dirs())
        # No test reaches the internet, even one that goes wrong: HTTP(S) goes to a proxy
        # that isn't there. The simulator is reached directly.
        self.env.update(https_proxy=DEAD_PROXY, HTTPS_PROXY=DEAD_PROXY, http_proxy=DEAD_PROXY,
                        no_proxy=sim.host, NO_PROXY=sim.host)
        self.tv()

    def line(self, host=None, mac=MAC, adb=False, ports=True, extra=""):
        """The TV's line: the simulator, its ports, the MAC (None: none saved), adb=1."""
        host = host or self.sim.host
        words = ["androidtv", host]
        if ports:
            words += [f"api_port={self.sim.api_port}", f"pair_port={self.sim.pair_port}"]
        if mac:
            words.append(f"mac={mac}")
        if adb:
            words.append("adb=1")
        return " ".join(words) + extra

    def tv(self, name="living", **kw):
        """The config: one Android TV, current."""
        self.config.write_text(f'BEAM_TV={name}\nBEAM_TV_{name}="{self.line(**kw)}"\n')

    def tvs(self, *lines, current="living"):
        """The config: TVs as (name, value) pairs, and BEAM_TV=current (None: no BEAM_TV line)."""
        text = "" if current is None else f"BEAM_TV={current}\n"
        self.config.write_text(text + "".join(f'BEAM_TV_{n}="{v}"\n' for n, v in lines))

    @property
    def keys_dir(self):
        return self.config.parent / "keys"

    def beam(self, *args, env=None, impl=None, timeout=90, input=None):
        """beam <args>; impl "python" runs the bash beam alone (BEAM_NO_CORE=1)."""
        return subprocess.run(self.argv(*args), capture_output=True, env=self.beam_env(env, impl), timeout=timeout,
                              cwd=self.root, check=False, input=input)

    def argv(self, *args):
        return [str(self.beam_path), *map(str, args)]

    def beam_env(self, env=None, impl=None):
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return env

    def popen(self, *args, env=None, impl=None, **kw):
        return subprocess.Popen(self.argv(*args), env=self.beam_env(env, impl), cwd=self.root, **kw)

    def has_adb(self):
        """Whether the current config gives the TV adb=1 (status and app are then bash's)."""
        try:
            return " adb=1" in self.config.read_text()
        except FileNotFoundError:
            return False

    def androidtv_runs(self):
        try:
            return self.runs_log.read_text().splitlines()
        except FileNotFoundError:
            return []

    # ---------- the stub adb ----------

    def adb(self, **files):
        """Files for the stub adb: name=text (bytes for screen.png; None removes it)."""
        for name, text in files.items():
            p = self.adb_dir / name
            if text is None:
                p.unlink(missing_ok=True)
            elif isinstance(text, bytes):
                p.write_bytes(text)
            else:
                p.write_text(text)

    def adb_calls(self):
        """What adb was run with: one argv list a run."""
        log = self.adb_dir / "log"
        return [json.loads(line) for line in log.read_text().splitlines()] if log.exists() else []

    def adb_env(self):
        log = self.adb_dir / "env"
        return log.read_text().splitlines() if log.exists() else []

    def adb_reset(self):
        """The stub adb on PATH, knowing nothing yet."""
        shutil.rmtree(self.adb_dir, ignore_errors=True)
        self.adb_dir.mkdir()
        adb = self.bin / "adb"
        adb.write_text(f'#!/bin/sh\nexec "{sys.executable}" -B "{ADB_STUB}" "$@"\n')
        adb.chmod(0o755)


def fixture(*parts):
    return (FIXTURES.joinpath(*parts)).read_text()


class BeamTestCase(unittest.TestCase):
    """The simulator as the Android TV called living, paired once per class (beam tv pair)."""

    hands_back = False   # runs the Python androidtv with BEAM_IMPL=go too: the hand-back tests

    @classmethod
    def setUpClass(cls):
        if GO and not cls.hands_back and not ANDROIDTV_DRIVER:
            raise unittest.SkipTest("beam-core has no androidtv driver yet: it hands Android TVs back to the bash "
                                    "beam (Go core phase 5, #100; the HandedBack tests check that)")
        if GO and cls.hands_back and ANDROIDTV_REST:
            raise unittest.SkipTest("beam-core's androidtv driver does every command: nothing is handed back")
        python_androidtv()
        if not shutil.which("jq"):
            skip_or_fail("beam needs jq")
        cls.sim = sim()
        cls.sim.reset()
        cls.home = BeamHome(cls.sim)
        p = cls.pair_with_code(cls.home, "tv", "pair", impl="python")
        if p.returncode:
            cls.home.cleanup()
            raise AssertionError(f"pairing: {p.returncode} {p.stdout!r} {p.stderr!r}")

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    @classmethod
    def pair_with_code(cls, home, *args, codes=None, impl=None, env=None, timeout=60, sim=None):
        """beam <args> (a pairing), typing the code the simulator (sim: another one) shows when it
        shows it. codes: what to type for each code shown, a function of the code (default: the
        code itself)."""
        sim = sim or cls.sim
        codes = list(codes or [lambda c: c])
        before = sim.state()["pair_connections"]
        p = home.popen(*args, impl=impl, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                       stderr=subprocess.PIPE)
        out = []
        readers = [threading.Thread(target=lambda s=s: out.append((s, s.read())), daemon=True)
                   for s in (p.stdout, p.stderr)]
        for r in readers:
            r.start()
        try:
            for i, answer in enumerate(codes):
                def shown(i=i):
                    st = sim.state()
                    return st["code"] if st["pair_connections"] >= before + 1 + i and st["code"] else None
                code = wait_for(shown, timeout, "the code on the TV")
                p.stdin.write(answer(code).encode() + b"\n")
                p.stdin.flush()
                # the next code comes from a new pairing connection
                if i + 1 < len(codes):
                    wait_for(lambda code=code: sim.state()["code"] != code or p.poll() is not None, timeout,
                             "the next pairing")
            p.stdin.close()
            p.wait(timeout)
        finally:
            if p.poll() is None:
                p.kill()
                p.wait()
        for r in readers:
            r.join(10)
        p.stdout.close()
        p.stderr.close()
        streams = dict(out)
        return subprocess.CompletedProcess(p.args, p.returncode, streams[p.stdout], streams[p.stderr])

    def setUp(self):
        self.sim.reset()
        self.home.tv()
        self.home.adb_reset()
        shutil.rmtree(self.home.state, ignore_errors=True)
        shutil.rmtree(self.home.root / "run" / "beam-sleep", ignore_errors=True)
        self.home.runs_log.unlink(missing_ok=True)

    def beam(self, *args, **kw):
        return self.home.beam(*args, **kw)

    def check(self, p, code, out, err, args):
        what = f"beam {' '.join(map(str, args))}"
        self.assertEqual(p.returncode, code, f"{what}: {p.stdout!r} {p.stderr!r}")
        if hasattr(out, "pattern"):
            self.assertRegex(p.stdout, out, what)
        else:
            self.assertEqual(p.stdout, out, what)
        if hasattr(err, "pattern"):
            self.assertRegex(p.stderr, err, what)
        else:
            self.assertEqual(p.stderr, err, what)
        if GO and not self.hands_back:
            if in_go(args, self.home.has_adb()):   # the Go beam did it: the Python androidtv never ran
                self.assertEqual(self.home.androidtv_runs(), [], f"{what} ran the Python androidtv")
            else:   # not Go's yet: handed back to bash, which ran androidtv
                self.assertTrue(self.home.androidtv_runs(), f"{what} wasn't handed back to androidtv")

    def ok(self, *args, out=b"", err=b"", **kw):
        """beam <args> exits 0 and prints exactly out and err (either may be a pattern)."""
        # check looks at what this run ran, and only this run: a test's earlier commands
        # (beam tv pair, still the Python one) aren't this command's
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
        """What goes back to the bash beam: beam-core was asked, handed it back (the androidtv
        shim ran), and the Go beam's run and the bash beam's alone are the same, each on a
        TV just reset."""
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        what = f"beam {' '.join(map(str, args))}"
        self.sim.reset()
        self.home.runs_log.unlink(missing_ok=True)
        self.home.core_log.unlink(missing_ok=True)
        go = self.beam(*args, env=env, input=input)
        go_runs = self.home.androidtv_runs()
        self.assertTrue(harness.asked(self.home.core_log), f"{what}: beam-core never ran")
        self.assertTrue(go_runs, f"{what}: beam-core didn't hand it back to androidtv (does its "
                                 "androidtv driver do it? in_go)")
        self.sim.reset()
        self.home.runs_log.unlink(missing_ok=True)
        py = self.beam(*args, env=env, input=input, impl="python")
        self.assertTrue(self.home.androidtv_runs(), f"{what}: the bash beam didn't run androidtv")
        self.assertEqual((go.returncode, go.stdout, go.stderr), (py.returncode, py.stdout, py.stderr), what)
        self.assertEqual(go_runs, self.home.androidtv_runs(), f"{what}: androidtv's arguments")
        return go
