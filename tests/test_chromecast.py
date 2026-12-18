"""Google Cast (#16): the bash beam wrapper for Chromecast TVs with fake tools.
The Go driver is in core/internal/drivers/chromecast and its commands are checked in
core/internal/contract/chromecast. Caster playback is checked in core/internal/caster
and tests/contract/test_caster.py, with simulators."""

import contextlib
import io
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

sys.dont_write_bytecode = True
_SANDBOX = tempfile.mkdtemp(prefix="beam-cc-tests-")
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")
os.environ["XDG_RUNTIME_DIR"] = os.path.join(_SANDBOX, "run")  # never a running cast service's
os.makedirs(os.environ["XDG_RUNTIME_DIR"], mode=0o700)

ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN_DIR = ROOT / ".local" / "bin"
SHARE_DIR = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE_DIR))

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for a Cast device or an Android TV: here, a stand-in that runs
# the chromecast or androidtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


UUID = "01234567-89ab-cdef-0123-456789abcdef"


# ---------- discovery ----------


# ---------- the cast service ----------


# ---------- beam with a Chromecast TV ----------


class BeamChromecastTests(unittest.TestCase):
    """beam on a chromecast TV, with fake tools on PATH."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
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
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "PATH": f"{fake}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "CAST_HOST", "BEAM_PYTHON"):
            self.env.pop(var, None)

    def beam(self, *args, ok=True, stdin=""):  # never the terminal's: setup would ask
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(BIN_DIR / "beam"), *args], capture_output=True, text=True, env=self.env,
                           timeout=60, check=False, input=stdin)
        if ok:
            self.assertEqual(r.returncode, 0, r.stderr)
        calls = self.log.read_text().splitlines() if self.log.exists() else []
        return [c.replace(str(SHARE_DIR.resolve()), "$SHARE").replace(str(SHARE_DIR), "$SHARE") for c in calls], r

    def test_volume_status_and_media_keys_go_to_the_device(self):
        for args, want in ((["vol", "30"], "vol 30"), (["vol", "up"], "vol up"), (["mute"], "mute"), (["unmute"], "unmute"),
                           (["tv", "status"], "status"), (["tv", "pause"], "pause"), (["tv", "host"], "host"),
                           (["tv", "input"], "input"),   # beam-core says it can't
                           (["tv", "youtube", "https://youtu.be/dQw4w9WgXcQ"],
                            "youtube https://youtu.be/dQw4w9WgXcQ")):
            with self.subTest(args=args):
                calls, _ = self.beam(*args)
                self.assertEqual(calls, ["chromecast " + want])
        for args, want in ((["cast", "movie.mp4"], "cast play movie.mp4"), (["tv", "cast", "movie.mp4"], "cast play movie.mp4"),
                           (["tv", "cast", "pause"], "cast pause")):
            with self.subTest(args=args):
                self.assertEqual(self.beam(*args)[0], [want])

    def test_without_beam_core_its_commands_say_so(self):
        self.env["BEAM_CORE_BIN"] = "/nonexistent/beam-core"
        want = "beam: an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are in beam-core, which isn't installed beside "
        for args in (["vol", "30"], ["tv", "status"], ["tv", "pause"]):
            with self.subTest(args=args):
                calls, r = self.beam(*args, ok=False)
                self.assertEqual((r.returncode, calls), (1, []))
                self.assertTrue(r.stderr.startswith(want), r.stderr)
                self.assertEqual(len(r.stderr.splitlines()), 1)
        for args in (["key", "up"], ["tv", "apps"], ["off"]):   # what no beam-core would change
            with self.subTest(args=args):
                calls, r = self.beam(*args, ok=False)
                self.assertEqual((r.returncode, calls), (1, []))
                self.assertEqual(r.stderr, "beam: kitchen is a Google Cast device (kind chromecast): beam cast, vol, mute, and beam "
                                           f"tv play, pause, stop, youtube work; '{args[-1] if args[0] == 'tv' else args[0]}' doesn't\n")

    def test_status_json_reports_the_kind(self):
        (self.fake / "chromecast").write_text(
            '#!/bin/sh\nprintf "tv:      Kitchen\\npower:   Active\\napp:     YouTube\\nvolume:  25\\n"\n')
        (self.fake / "tv-screen").write_text("#!/bin/sh\necho '{}'\n")
        _, r = self.beam("status", "--json")
        st = json.loads(r.stdout)
        self.assertEqual((st["tv"]["backend"], st["tv"]["volume"], st["tv"]["app"], st["tv"]["on"]),
                         ("chromecast", 25, "YouTube", True))


class TvSetTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        env = mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": self.tmp.name,
                                           "XDG_STATE_HOME": os.path.join(self.tmp.name, "state")})
        env.start()
        self.addCleanup(env.stop)
        import tvcommon
        self.tvcommon = tvcommon
        self.conf = pathlib.Path(self.tmp.name, "beam", "config")
        self.conf.parent.mkdir(parents=True)
        self.conf.write_text('BEAM_TV_bedroom="androidtv 192.0.2.31 mac=aa:bb:cc:dd:ee:ff"\n')

    def test_cast_is_the_one_field_it_sets_and_only_to_a_plain_id(self):
        tc = self.tvcommon
        self.assertEqual(tc._main(["tv-set", "bedroom", "cast", UUID]), 0)
        self.assertEqual(tc.tvs()["bedroom"]["cast"], UUID)
        self.assertIn("mac=aa:bb:cc:dd:ee:ff", self.conf.read_text())
        with contextlib.redirect_stderr(io.StringIO()):
            for bad in (["bedroom", "cast", "x$(reboot)"], ["bedroom", "mac", "00:11"], ["nope", "cast", "a"],
                        ["bedroom", "cast", 'a"b']):
                self.assertEqual(tc._main(["tv-set", *bad]), 2, bad)
        self.assertEqual(tc.tvs()["bedroom"]["cast"], UUID)
        self.assertEqual(tc._main(["tv-set", "bedroom", "cast", ""]), 0)
        self.assertNotIn("cast", tc.tvs()["bedroom"])
        self.assertEqual(tc.TV_KINDS["googlecast"], "chromecast")

    def test_a_field_a_read_only_config_sets_isnt_changed_behind_its_back(self):
        tc = self.tvcommon
        self.conf.write_text(f'BEAM_TV_bedroom="androidtv 192.0.2.31 cast={UUID}"\nBEAM_TV_den="androidtv 192.0.2.32"\n')
        with mock.patch.object(tc, "config_writable", return_value=False):
            for value in ("0000", ""):
                err = io.StringIO()
                with contextlib.redirect_stderr(err):
                    self.assertEqual(tc._main(["tv-set", "bedroom", "cast", value]), 2)
                self.assertIn("read-only", err.getvalue())
            self.assertEqual(tc.tvs()["bedroom"]["cast"], UUID)
            # A field it doesn't set goes to the learned file, and counts
            self.assertEqual(tc._main(["tv-set", "den", "cast", "yes"]), 0)
            self.assertEqual(tc.tvs()["den"]["cast"], "yes")
        self.assertNotIn("cast=yes", self.conf.read_text())

    def test_clearing_a_learned_field_in_a_writable_config_clears_it(self):
        tc = self.tvcommon
        self.conf.write_text('BEAM_TV_den="androidtv 192.0.2.32"\n')
        with mock.patch.object(tc, "config_writable", return_value=False):
            self.assertEqual(tc._main(["tv-set", "den", "cast", "yes"]), 0)  # learned, the config read-only
        self.assertEqual(tc.tvs()["den"]["cast"], "yes")
        self.assertEqual(tc._main(["tv-set", "den", "cast", ""]), 0)  # writable again
        self.assertNotIn("cast", tc.tvs()["den"])
        self.assertNotIn("cast=", tc.learned_file().read_text())

    def test_cast_is_only_for_an_android_tv(self):
        tc = self.tvcommon
        self.conf.write_text('BEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_kitchen="chromecast 192.0.2.40"\n')
        for name in ("living", "kitchen"):
            err = io.StringIO()
            with contextlib.redirect_stderr(err):
                self.assertEqual(tc._main(["tv-set", name, "cast", "yes"]), 2)
            self.assertIn("only for an Android/Google TV", err.getvalue())
            self.assertNotIn("cast", tc.tvs()[name])
        self.assertEqual(tc._main(["tv-set", "living", "cast", ""]), 0)  # clearing it is fine


if __name__ == "__main__":
    unittest.main()
