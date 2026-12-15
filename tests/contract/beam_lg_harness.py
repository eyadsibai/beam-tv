"""What the Python suites of beam on an LG TV share (test_beam_lg_apps.py, _pipe.py, _screen.py
and _youtube.py): a scratch install of the real `beam` with beam-core beside it, against the
LG simulator (tests/sim/lgtv_sim.py), checking stdout and stderr byte for byte, the exit code,
and that nothing ran the Python lgtv, which is gone. They run with BEAM_IMPL=go only.

beam's own contract on an LG TV (status, on, off, the volume, which TV, what's handed back
to the bash beam) is Go's now: core/internal/contract/lg.
"""
import os
import re
import shutil
import subprocess
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402

PROMPT = b"Accept the pairing prompt on the TV...\n"
# What the bash beam needs on its PATH, besides what lg_harness.Home puts there
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep",
         "ls", "sleep", "mkdir", "sort", "column")
GO = harness.IMPL == "go"


def unreachable(host):
    return re.compile(rb"lgtv: TV at " + re.escape(host.encode()) + rb" not reachable \(.+\)\. "
                      rb"Is it on\? Try: beam on\n\Z")


class BeamHome(lg.Home):
    """A scratch home with beam installed in it, beam-core beside it, and a tripwire lgtv on
    its PATH: the Python lgtv is gone, so anything that still ran one is noted, and fails."""

    def __init__(self, host, mac=None):
        super().__init__(host, mac)
        install = self.root.resolve() / "install"   # as beam's readlink -f sees it (macOS: /private/var)
        (install / "bin").mkdir(parents=True)
        (install / "share").mkdir()
        (install / "share" / "beam").symlink_to(harness.SHARE)
        self.beam_path = install / "bin" / "beam"
        shutil.copy2(lg.ROOT / ".local" / "bin" / "beam", self.beam_path)
        (install / "bin" / "beam-core").symlink_to(harness.core())
        os.utime(self.beam_path, (0, 0))   # older than beam-core: beam goes by beam-core --api, not times
        for tool in TOOLS:
            found = shutil.which(tool)
            if found and not (self.bin / tool).exists():
                (self.bin / tool).symlink_to(found)
        self.lgtv_log = self.root / "lgtv-runs"
        lgtv = self.bin / "lgtv"
        lgtv.write_text(f'#!/bin/sh\necho "$*" >> "{self.lgtv_log}"\necho "lgtv: gone (a test stub)" >&2\nexit 127\n')
        lgtv.chmod(0o755)
        (self.root / "run").chmod(0o700)

    def tvs(self, *lines, current="living"):
        """The config: TVs as (name, value) pairs, and BEAM_TV=current (None: no BEAM_TV line)."""
        text = "" if current is None else f"BEAM_TV={current}\n"
        self.config.write_text(text + "".join(f'BEAM_TV_{n}="{v}"\n' for n, v in lines))

    def beam(self, *args, env=None, impl=None, timeout=90, input=None):
        """beam <args>; impl "python" keeps the command in the bash beam (BEAM_NO_CORE=1),
        which still has beam-core do the TV's part (beam-core tv)."""
        env = {**self.env, **(env or {})}
        if (impl or harness.IMPL) == "python":
            env["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=env,
                              timeout=timeout, cwd=self.root, check=False, input=input)

    def lgtv_runs(self):
        try:
            return self.lgtv_log.read_text().splitlines()
        except FileNotFoundError:
            return []


class BeamTestCase(unittest.TestCase):
    """The simulator as the TV called living; a second simulator as bedroom when a class
    asks for it (two_tvs)."""

    two_tvs = False
    hands_back = False   # what the Go beam hands back to the bash beam

    @classmethod
    def setUpClass(cls):
        if not GO:   # the bash beam runs beam-core for an LG TV's commands: nothing to test without it
            raise unittest.SkipTest("beam's LG commands are the Go beam's (beam-core): BEAM_IMPL=go")
        if not shutil.which("jq"):
            lg.skip_or_fail("beam needs jq")
        cls.sim = lg.sim()
        cls.sim.reset()
        cls.sim2 = None
        if cls.two_tvs:
            try:
                cls.sim2 = lg.Sim()
            except RuntimeError as e:
                lg.skip_or_fail(str(e))
            cls.sim2.reset()
        cls.home = BeamHome(cls.sim.host)
        cls.home.env.update(NO_PROXY=",".join(s.host for s in cls.sims()), no_proxy=",".join(s.host for s in cls.sims()))
        cls.config()
        for name in cls.names():   # pair once with each
            p = cls.home.beam("-t", name, "vol")
            if p.returncode:
                cls.tearDownClass()
                raise AssertionError(f"pairing {name}: {p.returncode} {p.stdout!r} {p.stderr!r}")

    @classmethod
    def sims(cls):
        return [s for s in (cls.sim, cls.sim2) if s]

    @classmethod
    def names(cls):
        return ["living", "bedroom"][:len(cls.sims())]

    @classmethod
    def config(cls):
        lines = [("living", f"lg {cls.sim.host}")]
        if cls.sim2:
            lines.append(("bedroom", f"lg {cls.sim2.host}"))
        cls.home.tvs(*lines)

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()
        if cls.sim2:
            cls.sim2.stop()

    def setUp(self):
        for s in self.sims():
            s.reset()
        self.config()
        shutil.rmtree(self.home.state, ignore_errors=True)
        shutil.rmtree(self.home.root / "run" / "beam-sleep", ignore_errors=True)
        self.home.lgtv_log.unlink(missing_ok=True)
        self.addCleanup(self.no_lgtv)

    def no_lgtv(self):
        # The tripwire, after every test: a run in the background or behind || true, whose
        # exit status no check saw, still fails it
        self.assertEqual(self.home.lgtv_runs(), [], "something ran lgtv, which is gone")

    def beam(self, *args, **kw):
        return self.home.beam(*args, **kw)

    def check(self, p, code, out, err, args):
        self.assertEqual(p.returncode, code, f"beam {' '.join(map(str, args))}: {p.stdout!r} {p.stderr!r}")
        self.assertEqual(p.stdout, out, f"beam {' '.join(map(str, args))}")
        if isinstance(err, re.Pattern):
            self.assertRegex(p.stderr, err)
        else:
            self.assertEqual(p.stderr, err, f"beam {' '.join(map(str, args))}")
        if GO:   # the Go beam did it: the Python lgtv never ran
            self.assertEqual(self.home.lgtv_runs(), [], f"beam {' '.join(map(str, args))} ran the Python lgtv")

    def ok(self, *args, out=b"", err=b"", **kw):
        p = self.beam(*args, **kw)
        self.check(p, 0, out, err, args)
        return p

    def fails(self, *args, err, out=b"", code=1, **kw):
        p = self.beam(*args, **kw)
        self.check(p, code, out, err, args)
        return p

    def same_both_ways(self, *args, env=None):
        """What goes back to the bash beam: the Go beam's run and the bash beam's are the same."""
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        go = self.beam(*args, env=env)
        py = self.beam(*args, env=env, impl="python")
        self.assertEqual((go.returncode, go.stdout, go.stderr), (py.returncode, py.stdout, py.stderr),
                         f"beam {' '.join(map(str, args))}")
        # the bash beam's LG TV is beam-core's (beam-core tv) too: the Python lgtv never ran
        self.assertEqual(self.home.lgtv_runs(), [], f"beam {' '.join(map(str, args))} ran the Python lgtv")
        return go


def tearDownModule():
    if not sys.platform.startswith("linux"):
        lg.release_sim()
