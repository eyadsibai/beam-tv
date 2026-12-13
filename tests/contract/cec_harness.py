"""What the CEC contract tests (test_beam_cec.py) share: a scratch home with beam installed
in it whose only TV is HDMI-CEC (BEAM_TV_desk="cec auto"), and a cec-client that is the
stand-in, tests/stubs/cec_client.py.

An HDMI-CEC TV's commands are beam-core's alone (the Python cectv they were once checked
against is gone, and what it printed is in these tests' expectations), and beam gets to them
two ways, so the tests run the real bash `beam`, beam-core beside it, in both:

  BEAM_IMPL=go                    beam hands the command to the Go beam (beam-core beam)
  BEAM_IMPL=python (the default)  beam keeps it (BEAM_NO_CORE=1), as it does a scene's lines,
                                  and beam setup's check, and has beam-core do the TV's half
                                  (beam-core tv)

Either needs beam-core: $BEAM_CORE, or built here with Go. A cectv on the PATH is a tripwire:
anything that still ran one is noted, and fails.

The PATH is minimal: the tools beam needs, the tripwire, and a cec-client that runs
the stand-in. No real cec-client is on it, so no test can open an adapter (/dev/cec*, a USB
one): every adapter is the stand-in's. The stand-in logs each run's argv and pid, each line
it's sent and the signal that stopped it, which the tests check; and after each test, that
no stand-in is left running. The adapter lock is in the scratch home's XDG_RUNTIME_DIR.
BEAM_TEST_CEC_WAIT caps the driver's waits, so a stuck adapter, a held lock or the pipe's
poll takes seconds.
"""
import contextlib
import fcntl
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import time
import unittest

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
STUB = ROOT / "tests" / "stubs" / "cec_client.py"
sys.path.insert(0, str(HERE))
import harness  # noqa: E402

GO = harness.IMPL == "go"
# What the bash beam needs on its PATH, besides python3, the cectv tripwire and cec-client
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column", "awk")
WAIT = "2"   # BEAM_TEST_CEC_WAIT: how long the driver waits for anything, in seconds
LINUX_ONLY = unittest.skipUnless(sys.platform.startswith("linux"), "HDMI-CEC is Linux only (OffLinux checks beam says so)")


class BeamHome(harness.Home):
    """A scratch HOME with beam installed in it, beam-core beside it (a shim that notes its
    runs), whose config's only TV is HDMI-CEC, the cectv tripwire on its PATH, and a cec-client
    that runs the stand-in."""

    def __init__(self):
        super().__init__()
        self.state = self.root / "state" / "beam"
        self.run_dir = self.root / "run"
        self.run_dir.mkdir(mode=0o700)
        install = self.root.resolve() / "install"   # as beam's readlink -f sees it
        (install / "bin").mkdir(parents=True)
        (install / "share").mkdir()
        (install / "share" / "beam").symlink_to(harness.SHARE)
        self.beam_path = install / "bin" / "beam"
        shutil.copy2(ROOT / ".local" / "bin" / "beam", self.beam_path)
        self.core_log = self.root / "core-runs"
        harness.core_shim(install / "bin" / "beam-core", self.core_log)
        for tool in ("python3", *TOOLS):
            found = sys.executable if tool == "python3" else shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        self.runs_log = self.root / "cectv-runs"
        self.cec_log = self.root / "cec.log"
        shim = self.bin / "cectv"
        shim.write_text(f'#!/bin/sh\necho "$*" >> "{self.runs_log}"\necho "cectv: gone (a test stub)" >&2\nexit 127\n')
        shim.chmod(0o755)
        # The stand-in, run by this Python: the only cec-client there is
        client = self.bin / "cec-client"
        client.write_text(f'#!/bin/sh\nexec "{sys.executable}" -B "{STUB}" "$@"\n')
        client.chmod(0o755)
        self.env.update(PATH=str(self.bin), XDG_RUNTIME_DIR=str(self.run_dir), CEC_STUB_LOG=str(self.cec_log),
                        BEAM_TEST_CEC_WAIT=WAIT, LANG="C.UTF-8")
        self.tv()

    def tv(self, value="cec auto", name="desk"):
        """The config: one HDMI-CEC TV, current."""
        self.config.write_text(f'BEAM_TV={name}\nBEAM_TV_{name}="{value}"\n')

    def tvs(self, *lines, current="desk"):
        """The config: TVs as (name, value) pairs, and BEAM_TV=current."""
        self.config.write_text(f"BEAM_TV={current}\n" + "".join(f'BEAM_TV_{n}="{v}"\n' for n, v in lines))

    def beam(self, *args, env=None, impl=None, timeout=90, input=None):
        """beam <args>; impl "python" keeps the command in the bash beam (BEAM_NO_CORE=1), which
        has beam-core do the TV's part (beam-core tv)."""
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=env,
                              timeout=timeout, cwd=self.root, check=False,
                              input=b"" if input is None else input)

    def core_runs(self):
        """What beam-core was run with, but for beam's beam-core --api."""
        return harness.asked(self.core_log)

    def cectv_runs(self):
        try:
            return self.runs_log.read_text().splitlines()
        except FileNotFoundError:
            return []

    def entries(self):
        try:
            return [json.loads(line) for line in self.cec_log.read_text().splitlines()]
        except FileNotFoundError:
            return []

    def sent(self, raw=False):
        """The lines cec-client was sent; without the `self` after each command, unless raw."""
        return [e["in"] for e in self.entries() if "in" in e and (raw or e["in"] != "self")]

    def argvs(self):
        return [e["argv"] for e in self.entries() if "argv" in e]

    def pids(self):
        return [e["pid"] for e in self.entries() if "pid" in e]

    def signals(self):
        return [e["signal"] for e in self.entries() if "signal" in e]

    @property
    def lock_path(self):
        return self.run_dir / "cectv" / "adapter.lock"

    @contextlib.contextmanager
    def adapter_held(self):
        """The adapter lock held, as another Beam command holds it while it uses the adapter."""
        self.lock_path.parent.mkdir(mode=0o700, exist_ok=True)
        fd = os.open(self.lock_path, os.O_RDWR | os.O_CREAT, 0o600)
        try:
            fcntl.flock(fd, fcntl.LOCK_EX)
            yield
        finally:
            os.close(fd)

    def reset(self):
        self.tv()
        shutil.rmtree(self.state, ignore_errors=True)
        self.runs_log.unlink(missing_ok=True)
        self.core_log.unlink(missing_ok=True)
        self.cec_log.unlink(missing_ok=True)


def running(pid):
    """Whether pid is a process still running (a zombie isn't)."""
    try:
        with open(f"/proc/{pid}/stat", "rb") as f:
            return f.read().rpartition(b")")[2].split()[0] != b"Z"
    except OSError:
        return False


def is_stub(pid):
    """Whether pid is still the stand-in (its number may have gone to another process since)."""
    try:
        with open(f"/proc/{pid}/cmdline", "rb") as f:
            return str(STUB).encode() in f.read().split(b"\0")
    except OSError:
        return False


@LINUX_ONLY
class BeamTestCase(unittest.TestCase):
    """beam in a scratch home whose current TV is desk, over HDMI-CEC."""

    @classmethod
    def setUpClass(cls):
        if not shutil.which("jq"):
            harness_skip("beam needs jq")
        cls.home = BeamHome()

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def setUp(self):
        self.home.reset()
        self.addCleanup(self.no_cectv)
        self.addCleanup(self.nothing_left)

    def no_cectv(self):
        # The tripwire, after every test: a run in the background or behind || true, whose
        # exit status no check saw, still fails it
        self.assertEqual(self.home.cectv_runs(), [], "something ran cectv, which is gone")

    def nothing_left(self):
        """No stand-in still runs, none was sent `q`, and each held session was stopped as
        Ctrl+C stops it."""
        # A second to go: when beam has only just ended, one that the kernel stops for it (or a
        # test that failed early) can still be there for a moment
        end = time.monotonic() + 1
        while any(running(pid) and is_stub(pid) for pid in self.home.pids()) and time.monotonic() < end:
            time.sleep(0.02)
        for pid in self.home.pids():
            if running(pid) and is_stub(pid):
                with contextlib.suppress(OSError):
                    os.kill(pid, 9)
                self.fail(f"a cec-client (pid {pid}) was left running")
        self.assertNotIn("q", self.home.sent(), "sent cec-client `q`, which may put the bus in standby")

    def beam(self, *args, **kw):
        return self.home.beam(*args, **kw)

    def check(self, p, code, out, err, args):
        what = f"beam {' '.join(map(str, args))}"
        self.assertEqual(p.returncode, code, f"{what}: {p.stdout!r} {p.stderr!r}")
        for got, want in ((p.stdout, out), (p.stderr, err)):
            if isinstance(want, re.Pattern):
                self.assertRegex(got, want, what)
            else:
                self.assertEqual(got, want, what)
        self.assertEqual(self.home.cectv_runs(), [], f"{what} ran cectv, which is gone")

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

    def session(self, *sent, argv=None):
        """cec-client ran once, held open (not -s), was sent each of sent followed by `self`,
        and was stopped with SIGINT."""
        self.assertEqual(self.home.argvs(), [argv or ["-d", "1", "-t", "p", "-o", "Beam"]])
        self.assertEqual(self.home.sent(raw=True), [x for s in sent for x in (s, "self")])
        self.assertEqual(self.home.signals(), [2])

    def single(self, sent, argv=None):
        """cec-client ran once with -s, and was sent the one line sent."""
        self.assertEqual(self.home.argvs(), [argv or ["-s", "-d", "1", "-t", "p", "-o", "Beam"]])
        self.assertEqual(self.home.sent(raw=True), [sent])

    def untouched(self):
        """No cec-client ran."""
        self.assertEqual(self.home.entries(), [])


def harness_skip(why):
    if os.environ.get("BEAM_CONTRACT_STRICT"):
        raise AssertionError(f"{why} (BEAM_CONTRACT_STRICT is set)")
    raise unittest.SkipTest(why)
