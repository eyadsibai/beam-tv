"""The public Beam speaker settings list."""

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

class BeamSpeakerTests(unittest.TestCase):
    """beam setup and beam speakers, with every TV tool a stub."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.executable = harness.install_beam(pathlib.Path(self.tmp.name) / "install" / "beam")
        self.root = pathlib.Path(self.tmp.name)
        stubs = self.root / "stubs"
        stubs.mkdir()
        self.log = self.root / "calls"
        for tool in ("lgtv", "samsungtv", "androidtv", "cast", "dlna", "tv-screen", "sonos"):
            (stubs / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{self.log}"\n'
                                      + ("exit 1\n" if tool in ("lgtv", "tv-screen") else "exit 0\n"))
            (stubs / tool).chmod(0o755)
        self.conf = self.root / "config" / "beam" / "config"
        self.conf.parent.mkdir(parents=True)
        self.env = {**os.environ,
                    "HOME": str(self.root), "XDG_CONFIG_HOME": str(self.root / "config"),
                    "XDG_STATE_HOME": str(self.root / "state"), "PATH": f"{stubs}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_SPEAKER", "BEAM_PYTHON"):
            self.env.pop(var, None)
        self.conf.write_text(
            'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20 sonos=arc"\n'
            'BEAM_TV_den="lg 192.0.2.21 speaker=den"\nBEAM_TV_study="lg 192.0.2.22 speaker=study"\n'
            'BEAM_TV_desk="cec auto speaker=den"\n'
            "BEAM_SONOS_arc=127.0.0.1\n"
            'BEAM_SPEAKER_den="heos 127.0.0.1 port=1"\n'
            'BEAM_SPEAKER_study="musiccast 127.0.0.1 port=1"\n')

    def tearDown(self):
        self.tmp.cleanup()

    def beam(self, *args, ok=True):
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(self.executable), *args], capture_output=True, text=True, env=self.env, timeout=60,
                           check=False)
        if ok:
            self.assertEqual(r.returncode, 0, r.stderr)
        return r

    def calls(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def test_speakers_lists_the_kinds(self):
        out = self.beam("speakers").stdout
        self.assertRegex(out, r"den\s+heos\s+127\.0\.0\.1")
        self.assertRegex(out, r"arc\s+sonos\s+127\.0\.0\.1")
