"""What the contract tests of beam's own commands share (test_beam_settings.py,
test_beam_logs.py, test_beam_discover.py, test_beam_setup.py, test_beam_status.py,
test_beam_scenes.py, test_beam_library.py, test_beam_doctor.py, test_beam_mcp.py): a scratch home with beam installed in it. They are
part A1 (the library, B2) of Go core phase 8 (#103): what today's bash beam and its Python do,
held for the Go beam that takes each command over.

  BEAM_IMPL=python (the default)  the bash beam with BEAM_NO_CORE=1, which runs tvcommon.py,
                                  and library.py, and beam-core discover for a search of the
                                  network
  BEAM_IMPL=go                    the bash beam with beam-core beside it. What beam-core
                                  doesn't do yet (GO_HAS below, which each part of phase 8
                                  adds to) skips, saying so (not a failure, even under
                                  BEAM_CONTRACT_STRICT: there is nothing to test yet), and
                                  the HandedBack tests check that the bash beam does it

The installed beam is a copy that notes each time it goes past the hand-over to beam-core, so
once GO_HAS names a part, a command of it that the bash beam still does fails the test.

No device is on the other end of most of these: the addresses in their configs are TEST-NET's
(192.0.2.0/24, on no real network), and no command in them opens a connection to one. A class
that needs a TV has the LG simulator on loopback (LGTestCase), which the bash beam too reaches
through beam-core, and test_beam_library.py's two servers are on loopback. The home has
BEAM_NO_DISCOVERY=1 (harness.Home); only test_beam_discover.py and test_beam_setup.py turn
discovery on, inside a network of their own (discovery_lab.py).
"""
import os
import pathlib
import re
import shutil
import subprocess
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402

ROOT = harness.ROOT
GO = harness.IMPL == "go"
STRICT = bool(os.environ.get("BEAM_CONTRACT_STRICT"))
# What of these commands beam-core does, by part of #103: an explicit switch, not a probe, so
# a Go beam that starts handing commands back fails the tests instead of quietly skipping.
#   settings  tvs, speakers, use, link, forget, and the move from the old layout: part A2
#   logs      log, logs: part A2
#   discover  discover: part A3
#   setup     setup, firewall, wait-tv: part A4
#   sleep     the sleep timer: part A5
#   status    status --json for whatever is set up, apps, videos: part A5
#   dispatch  scenes, the menu, and which command a line is: part A6
#   library   library: part B2
#   doctor    doctor: part B1
#   mcp       mcp: part B3
GO_PARTS = ("settings", "logs", "discover", "setup", "sleep", "status", "dispatch", "library", "doctor", "mcp", "web",
            "help", "menu")
GO_HAS = {"settings", "logs", "discover", "setup", "sleep", "library", "doctor", "mcp", "web", "help", "menu"}
# What the bash beam needs on its PATH for these commands, besides python3
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "tail", "mktemp", "cat", "rm", "readlink", "dirname", "tr",
         "grep", "ls", "sleep", "mkdir", "rmdir", "mv", "cp", "awk", "seq", "find", "touch", "wc", "sort", "column",
         "ip", "ifconfig")
# The tools a TV or a speaker is reached with: none of these commands runs one
DEVICE_TOOLS = ("lgtv", "samsungtv", "androidtv", "cectv", "cast", "dlna", "tv-screen", "sonos", "uv",
                "cec-client", "adb", "avahi-resolve")
# The first line of beam after its hand-over to beam-core: what runs from there is bash's
HAND_OVER_END = "# ---------- the log: ~/.local/state/beam/beam.log (beam logs) ----------\n"


def skip_or_fail(why):
    """Skip, or under BEAM_CONTRACT_STRICT fail: in CI a skip mustn't pass for a pass."""
    if STRICT:
        raise AssertionError(f"{why} (BEAM_CONTRACT_STRICT is set)")
    raise unittest.SkipTest(why)


class BeamHome(harness.Home):
    """A scratch HOME with beam installed in it, and a PATH of its own: the programs the bash
    beam needs, and tripwires for the tools that reach a TV or a speaker. core: beam-core is
    beside beam under BEAM_IMPL=python too (with BEAM_NO_CORE=1), for an LG TV's half."""

    def __init__(self, core=GO):
        super().__init__()
        install = self.root.resolve() / "install"   # as beam's readlink -f sees it (macOS: /private/var)
        (install / "bin").mkdir(parents=True)
        (install / "share").mkdir()
        (install / "share" / "beam").symlink_to(harness.SHARE)
        self.bash_log = self.root / "bash-runs"
        script = (ROOT / ".local" / "bin" / "beam").read_text()
        if script.count(HAND_OVER_END) != 1:
            raise RuntimeError(f"beam has changed: no single {HAND_OVER_END!r} line after the hand-over to beam-core")
        mark = f'printf "%s\\n" "$*" >> "{self.bash_log}"\n'
        self.beam_path = install / "bin" / "beam"
        self.beam_path.write_text(script.replace(HAND_OVER_END, mark + HAND_OVER_END))
        self.beam_path.chmod(0o755)
        if core:
            (install / "bin" / "beam-core").symlink_to(harness.core())
        for tool in TOOLS:
            found = shutil.which(tool)
            if found:
                (self.bin / tool).symlink_to(found)
        (self.bin / "python3").symlink_to(sys.executable)
        (self.bin / "beam").symlink_to(self.beam_path)   # what Beam's own programs run
        self.device_log = self.root / "device-runs"
        for tool in DEVICE_TOOLS:
            shim = self.bin / tool
            shim.write_text(f'#!/bin/sh\necho "{tool} $*" >> "{self.device_log}"\nexit 99\n')
            shim.chmod(0o755)
        (self.root / "run").mkdir(mode=0o700)
        self.env.update(PATH=str(self.bin), XDG_RUNTIME_DIR=str(self.root / "run"), TZ="UTC",
                        LC_ALL="C.UTF-8" if sys.platform.startswith("linux") else "en_US.UTF-8")
        self.state = self.root / "state" / "beam"
        self.learned = self.state / "learned"
        self.log = self.state / "beam.log"
        self.keys = self.config.parent / "keys"

    def stub(self, name, script):
        """A program of the test's own on PATH, in sh, in place of what was there."""
        path = self.bin / name
        path.unlink(missing_ok=True)
        path.write_text(f"#!/bin/sh\n{script}\n")
        path.chmod(0o755)
        return path

    def argv(self, *args):
        return [str(self.beam_path), *map(str, args)]

    def environ(self, env=None, impl=None):
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return env

    def beam(self, *args, env=None, impl=None, timeout=60, input=None):
        """beam <args>; impl "python" runs the bash beam alone (BEAM_NO_CORE=1)."""
        kw = {"input": input} if input is not None else {"stdin": subprocess.DEVNULL}
        return subprocess.run(self.argv(*args), capture_output=True, env=self.environ(env, impl),
                              timeout=timeout, cwd=self.root, check=False, **kw)

    def run_as_systemd(self, argv, env, timeout=60):
        """argv as systemd's user manager starts it: with its own environment and `env` only,
        plus what keeps a test's beam from a real network (and the bash beam alone in Python mode)."""
        keep = {k: v for k, v in self.environ().items() if k in ("BEAM_NO_DISCOVERY", "BEAM_NO_CORE")
                or k.lower().endswith("_proxy")}
        return subprocess.run(argv, capture_output=True, env={**keep, **env}, timeout=timeout, cwd="/",
                              stdin=subprocess.DEVNULL, check=False)

    def ran(self, log):
        try:
            return log.read_text().splitlines()
        except FileNotFoundError:
            return []


class BeamTestCase(unittest.TestCase):
    """A BeamHome per test. `part` is what of GO_PARTS the class tests."""

    part = None
    core = GO            # beam-core beside beam (BeamHome)
    hands_back = False   # compares the Go beam with the bash beam, for what Go hasn't yet
    runs_bash = False   # a test that has the bash beam run on purpose, to compare

    @classmethod
    def setUpClass(cls):
        if cls.part not in GO_PARTS:
            raise AssertionError(f"{cls.__name__}: say which part it tests: part = one of {GO_PARTS}")
        if cls.hands_back:
            if not GO:
                raise unittest.SkipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
            if cls.part in GO_HAS:
                raise unittest.SkipTest(f"beam-core has this ({cls.part}): nothing is handed back")
        elif GO and cls.part not in GO_HAS:
            raise unittest.SkipTest(f"beam-core doesn't have this yet ({cls.part}): the bash beam does it "
                                    "(Go core phase 8, #103; the HandedBack tests check that)")
        if not shutil.which("jq"):
            skip_or_fail("beam needs jq")
        if cls.core:
            harness.core()   # skips without Go

    def setUp(self):
        self.home = BeamHome(self.core)
        self.addCleanup(self.home.cleanup)
        self.addCleanup(self.no_device_tool_ran)
        if GO and not self.hands_back and not self.runs_bash:
            self.addCleanup(self.no_bash_ran, "a command")   # one a test started without check, too

    def no_bash_ran(self, what):
        self.assertEqual(self.home.ran(self.home.bash_log), [],
                         f"{what} was done by the bash beam (handed back, or never sent to beam-core)")

    def no_device_tool_ran(self):
        self.assertEqual(self.home.ran(self.home.device_log), [], "a command that only reads or changes settings, "
                                                                  "the log or the network ran a device's tool")

    def write(self, config, learned=None):
        self.home.config.write_text(config)
        if learned is not None:
            self.home.learned.parent.mkdir(parents=True, exist_ok=True)
            self.home.learned.write_text(learned)

    def conf(self):
        return self.home.config.read_text()

    def read_only(self, config, learned=None):
        """The config as a dotfiles manager leaves it: a link to a file nobody may write, in a
        folder nobody may write. Returns that file."""
        if os.geteuid() == 0:
            self.skipTest("root can write a read-only file")
        store = self.home.root / "store"
        store.mkdir()
        real = store / "config"
        real.write_text(config)
        real.chmod(0o444)
        store.chmod(0o555)
        self.addCleanup(store.chmod, 0o755)
        self.home.config.symlink_to(real)
        if learned is not None:
            self.home.learned.parent.mkdir(parents=True, exist_ok=True)
            self.home.learned.write_text(learned)
        return real

    def check(self, p, code, out, err, args):
        what = f"beam {' '.join(map(str, args))}"
        self.assertEqual(p.returncode, code, f"{what}: {p.stdout!r} {p.stderr!r}")
        for got, want, stream in ((p.stdout.decode(), out, "stdout"), (p.stderr.decode(), err, "stderr")):
            if isinstance(want, re.Pattern):
                self.assertRegex(got, want, f"{what}: {stream}")
            else:
                self.assertEqual(got, want, f"{what}: {stream}")
        if GO and not self.hands_back:
            self.no_bash_ran(what)

    def ok(self, *args, out="", err="", **kw):
        """beam <args> exits 0 and prints exactly out and err (either may be a pattern)."""
        p = self.home.beam(*args, **kw)
        self.check(p, 0, out, err, args)
        return p

    def fails(self, *args, err, out="", code=1, **kw):
        """beam <args> exits code (1), prints out (nothing by default) and says exactly err."""
        p = self.home.beam(*args, **kw)
        self.check(p, code, out, err, args)
        return p

    def same_both_ways(self, *args, env=None, input=None, but=lambda text: text):
        """The bash beam did it under the Go beam too, and as it does alone. `but` takes out what
        differs between two runs (a time, a pid)."""
        self.home.bash_log.unlink(missing_ok=True)
        go = self.home.beam(*args, env=env, input=input)
        what = f"beam {' '.join(map(str, args))}"
        self.assertTrue(self.home.ran(self.home.bash_log),
                        f"{what}: the bash beam didn't run it (has beam-core got it? GO_HAS)")
        py = self.home.beam(*args, env=env, input=input, impl="python")
        self.assertEqual((go.returncode, but(go.stdout.decode()), but(go.stderr.decode())),
                         (py.returncode, but(py.stdout.decode()), but(py.stderr.decode())), what)
        return go


class LGTestCase(BeamTestCase):
    """With the LG simulator as the TV called living, already paired."""

    core = True

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        import lg_harness
        # It goes with the module: off Linux its port 1900 is the one test_dlna needs
        unittest.addModuleCleanup(lg_harness.release_sim)
        cls.lg = lg_harness
        cls.tv = lg_harness.sim()

    def setUp(self):
        super().setUp()
        self.tv.reset()
        self.config()
        self.home.env.update(https_proxy=self.lg.DEAD_PROXY, HTTPS_PROXY=self.lg.DEAD_PROXY, no_proxy=self.tv.host,
                             NO_PROXY=self.tv.host)
        p = self.home.beam("tv", "status", impl="python")   # pairs
        self.assertEqual(p.returncode, 0, p.stderr)
        self.home.bash_log.unlink()
        self.home.log.unlink(missing_ok=True)

    def config(self, more="", fields=""):
        """The config: living, the simulator (with `fields` on its line), and more lines."""
        self.write(f'BEAM_TV=living\nBEAM_TV_living="lg {self.tv.host}{fields}"\n{more}')

    def off(self):
        return self.tv.state()["power"] == "off"
