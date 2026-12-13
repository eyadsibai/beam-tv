"""What the CEC contract tests (test_beam_cec.py) share: a scratch home with beam installed
in it whose only TV is HDMI-CEC (BEAM_TV_desk="cec auto"), and a cec-client that is the
stand-in, tests/stubs/cec_client.py.

beam reaches a TV over HDMI-CEC through .local/bin/cectv today. The tests run the real bash
`beam` the way the Samsung ones do (test_beam_samsung.py):

  BEAM_IMPL=python (the default)  the bash beam with BEAM_NO_CORE=1, which runs cectv
  BEAM_IMPL=go                    the bash beam with beam-core beside it; a cectv on the
                                  PATH notes each run, so a Go beam that hands a CEC
                                  command back to bash can't pass. beam-core has a cec driver
                                  (Go core phase 7, #102: CEC_DRIVER below, set by part 3);
                                  what part 4 brings is marked `later` and, while CEC_LATER
                                  is set, must still go back to cectv (HandedBack checks it
                                  goes back unchanged)

The PATH is minimal: the tools beam needs, the recording cectv, and a cec-client that runs
the stand-in. No real cec-client is on it, so no test can open an adapter (/dev/cec*, a USB
one): every adapter is the stand-in's. The stand-in logs each run's argv and pid, each line
it's sent and the signal that stopped it, which the tests check; and after each test, that
no stand-in is left running. The adapter lock is in the scratch home's XDG_RUNTIME_DIR.
BEAM_TEST_CEC_WAIT caps cectv's waits (and so, once it has one, the Go driver's), so a stuck
adapter, a held lock or the pipe's poll takes seconds.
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
import unittest

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
CECTV = ROOT / ".local" / "bin" / "cectv"
STUB = ROOT / "tests" / "stubs" / "cec_client.py"
sys.path.insert(0, str(HERE))
import harness  # noqa: E402

GO = harness.IMPL == "go"
# Whether beam-core has a cec driver. An explicit switch, not a probe, so a driver that
# starts handing commands back fails the tests instead of quietly skipping them: part 3 of
# #102 sets it to True, and from then on every cectv run under BEAM_IMPL=go is a failure.
CEC_DRIVER = True
# Part 3 had the core commands in Go; remote, pipe and `beam tv find|host|--help` came in
# part 4, which set this to False. While it was True, under BEAM_IMPL=go, the tests of those
# (marked `later`) checked that beam-core still handed them back to cectv, and HandedBack
# that they went back unchanged; now every command is the Go driver's, and HandedBack skips.
CEC_LATER = False
# What the bash beam needs on its PATH, besides python3, the cectv shim and cec-client
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column", "awk")
WAIT = "2"   # BEAM_TEST_CEC_WAIT: how long cectv waits for anything, in seconds
LINUX_ONLY = unittest.skipUnless(sys.platform.startswith("linux"), "HDMI-CEC is Linux only (cectv says so elsewhere)")


class BeamHome(harness.Home):
    """A scratch HOME with beam installed in it (beam-core beside it with BEAM_IMPL=go), whose
    config's only TV is HDMI-CEC, a cectv on its PATH that notes each run, then runs the
    Python one, and a cec-client that runs the stand-in."""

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
        if GO:
            (install / "bin" / "beam-core").symlink_to(harness.core())
            os.utime(self.beam_path, (0, 0))   # beam doesn't run a beam-core older than itself
        for tool in ("python3", *TOOLS):
            found = sys.executable if tool == "python3" else shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        self.runs_log = self.root / "cectv-runs"
        self.cec_log = self.root / "cec.log"
        shim = self.bin / "cectv"
        shim.write_text(f'#!/bin/sh\necho "$*" >> "{self.runs_log}"\nexec "{CECTV}" "$@"\n')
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
        """beam <args>; impl "python" runs the bash beam alone (BEAM_NO_CORE=1)."""
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=env,
                              timeout=timeout, cwd=self.root, check=False,
                              input=b"" if input is None else input)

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

    hands_back = False   # runs the Python cectv with BEAM_IMPL=go too: the hand-back tests
    later = False        # what part 4 brings into Go (CEC_LATER): handed back until then
    speaker_linked = False   # handed back for good, for now: a TV with a linked speaker

    @classmethod
    def setUpClass(cls):
        if GO and not cls.hands_back and not CEC_DRIVER:
            raise unittest.SkipTest("beam-core has no cec driver yet: it hands HDMI-CEC TVs back to the bash beam "
                                    "(Go core phase 7, #102; the HandedBack tests check that)")
        if GO and cls.hands_back and CEC_DRIVER and not CEC_LATER and not cls.speaker_linked:
            raise unittest.SkipTest("beam-core has a cec driver: nothing is handed back")
        if not shutil.which("jq"):
            harness_skip("beam needs jq")
        cls.home = BeamHome()

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def setUp(self):
        self.home.reset()
        self.addCleanup(self.nothing_left)

    def nothing_left(self):
        """No stand-in still runs, none was sent `q`, and each held session was stopped as
        Ctrl+C stops it."""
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
        if GO and not self.hands_back:
            if self.handed_back():   # not in Go yet: it went back to the Python cectv
                self.assertTrue(self.home.cectv_runs(), f"{what} didn't go back to cectv (CEC_LATER)")
            else:   # the Go beam did it: the Python cectv never ran
                self.assertEqual(self.home.cectv_runs(), [], f"{what} ran the Python cectv")

    @contextlib.contextmanager
    def part4(self):
        """The commands run in here are among what part 4 brings into Go (CEC_LATER)."""
        was, self.later = self.later, True
        try:
            yield
        finally:
            self.later = was

    def handed_back(self):
        """Whether this test's commands still go back to the Python cectv under BEAM_IMPL=go."""
        return GO and self.later and CEC_LATER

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

    def same_both_ways(self, *args, env=None, input=None):
        """What goes back to the bash beam: the Go beam's run and the bash beam's are the same,
        and so is what cec-client was sent."""
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        runs = []
        for impl in (None, "python"):
            self.home.reset()
            p = self.beam(*args, env=env, input=input, impl=impl)
            runs.append((p.returncode, p.stdout, p.stderr, self.home.sent(raw=True)))
            if impl is None:
                self.assertTrue(self.home.cectv_runs(), f"beam {' '.join(map(str, args))}: beam-core didn't hand it "
                                                        "back to cectv (has it a cec driver? CEC_DRIVER)")
        self.assertEqual(runs[0], runs[1], f"beam {' '.join(map(str, args))}")


def harness_skip(why):
    if os.environ.get("BEAM_CONTRACT_STRICT"):
        raise AssertionError(f"{why} (BEAM_CONTRACT_STRICT is set)")
    raise unittest.SkipTest(why)
