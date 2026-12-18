"""Beam cast dispatch for an explicitly configured Google Cast device."""

import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "tests" / "contract"))
import harness  # noqa: E402

os.environ["BEAM_NO_DISCOVERY"] = "1"

class BeamChromecastTests(unittest.TestCase):
    """beam on a chromecast TV, with fake tools on PATH."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.executable = harness.install_beam(pathlib.Path(self.tmp.name) / "install" / "beam")
        self.addCleanup(self.tmp.cleanup)
        root = pathlib.Path(self.tmp.name)
        fake = root / "bin"
        fake.mkdir()
        self.log = root / "calls"
        for tool in ("cast", "lgtv", "samsungtv", "androidtv", "dlna", "tv-screen", "sonos", "uv", "chromecast"):
            (fake / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{self.log}"\n')
            (fake / tool).chmod(0o755)
        # This machine's own: no CEC adapter, no firewall, whatever is installed here
        for tool, out in (("cec-client", ""), ("ufw", ""), ("systemctl", "exit 3")):
            (fake / tool).write_text(f"#!/bin/sh\n{out}\n")
            (fake / tool).chmod(0o755)
        self.conf = root / "config" / "beam" / "config"
        self.conf.parent.mkdir(parents=True)
        self.conf.write_text('BEAM_TV=kitchen\nBEAM_TV_kitchen="chromecast 192.0.2.40"\n')
        self.root, self.fake = root, fake
        self.env = {**os.environ,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "PATH": f"{fake}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "CAST_HOST", "BEAM_PYTHON"):
            self.env.pop(var, None)

    def beam(self, *args, ok=True, stdin=""):  # never the terminal's: setup would ask
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(self.executable), *args], capture_output=True, text=True, env=self.env,
                           timeout=60, check=False, input=stdin)
        if ok:
            self.assertEqual(r.returncode, 0, r.stderr)
        calls = self.log.read_text().splitlines() if self.log.exists() else []
        return calls, r

    def test_cast_routes_to_the_caster(self):
        for args, want in ((["cast", "movie.mp4"], "cast play movie.mp4"), (["tv", "cast", "movie.mp4"], "cast play movie.mp4"),
                           (["tv", "cast", "pause"], "cast pause")):
            with self.subTest(args=args):
                self.assertEqual(self.beam(*args)[0], [want])
