"""The installed Go beam in a scratch home, for contract tests of its commands.

A PATH made of harmless tools and stand-ins guards against unexpected device helpers."""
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
STRICT = bool(os.environ.get("BEAM_CONTRACT_STRICT"))
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "tail", "mktemp", "cat", "rm", "readlink", "dirname", "tr",
         "grep", "ls", "sleep", "mkdir", "rmdir", "mv", "cp", "awk", "seq", "find", "touch", "wc", "sort", "column",
         "ip", "ifconfig")
# The tools a TV or a speaker is reached with: none of these commands runs one
DEVICE_TOOLS = ("lgtv", "samsungtv", "androidtv", "cectv", "cast", "dlna", "tv-screen", "sonos", "uv",
                "cec-client", "adb", "avahi-resolve")

def skip_or_fail(why):
    """Skip, or under BEAM_CONTRACT_STRICT fail: in CI a skip mustn't pass for a pass."""
    if STRICT:
        raise AssertionError(f"{why} (BEAM_CONTRACT_STRICT is set)")
    raise unittest.SkipTest(why)


class BeamHome(harness.Home):
    """A scratch HOME with the packaged Go executable and a restricted PATH."""

    def __init__(self):
        super().__init__()
        self.beam_path = harness.install_beam(self.root.resolve() / "install" / "bin" / "beam")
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

    def environ(self, env=None):
        return {**self.env, **(env or {})}

    def beam(self, *args, env=None, timeout=60, input=None):
        kw = {"input": input} if input is not None else {"stdin": subprocess.DEVNULL}
        return subprocess.run(self.argv(*args), capture_output=True, env=self.environ(env),
                              timeout=timeout, cwd=self.root, check=False, **kw)

    def run_as_systemd(self, argv, env, timeout=60):
        keep = {k: v for k, v in self.environ().items() if k == "BEAM_NO_DISCOVERY" or k.lower().endswith("_proxy")}
        return subprocess.run(argv, capture_output=True, env={**keep, **env}, timeout=timeout, cwd="/",
                              stdin=subprocess.DEVNULL, check=False)

    def ran(self, log):
        try:
            return log.read_text().splitlines()
        except FileNotFoundError:
            return []


class BeamTestCase(unittest.TestCase):
    """A BeamHome per test, with exact exit-code and output assertions."""

    @classmethod
    def setUpClass(cls):
        harness.beam_binary()

    def setUp(self):
        self.home = BeamHome()
        self.addCleanup(self.home.cleanup)
        self.addCleanup(self.no_device_tool_ran)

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

class LGTestCase(BeamTestCase):
    """With the LG simulator as the TV called living, already paired."""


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
        p = self.home.beam("tv", "status")   # pairs
        self.assertEqual(p.returncode, 0, p.stderr)
        self.home.log.unlink(missing_ok=True)

    def config(self, more="", fields=""):
        """The config: living, the simulator (with `fields` on its line), and more lines."""
        self.write(f'BEAM_TV=living\nBEAM_TV_living="lg {self.tv.host}{fields}"\n{more}')

    def off(self):
        return self.tv.state()["power"] == "off"
