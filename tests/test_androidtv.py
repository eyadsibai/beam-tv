"""An Android TV in the parts of Beam that aren't beam-core's: its line in the config (the
fields tvcommon sets and removes), what beam status --json says plays, and tv-screen's
Moonlight steps. The TV's own commands are the Go beam's: core/internal/drivers/androidtv, and
tests/contract/test_beam_androidtv.py."""

import json
import os
import pathlib
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest import mock

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN_DIR = ROOT / ".local" / "bin"
SHARE_DIR = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE_DIR))
for var in ("XDG_CONFIG_HOME", "XDG_STATE_HOME"):  # never the real settings, even run alone
    os.environ.setdefault(var, tempfile.mkdtemp(prefix="beam-androidtv-tests-"))

import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an Android TV: here, a stand-in that runs the androidtv stub on PATH
STUB_CORE = str(ROOT / "tests" / "stubs" / "beam-core")
TV = "192.0.2.31"  # TEST-NET: never a real TV


class Fields(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.env = mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": self.tmp.name + "/c", "XDG_STATE_HOME": self.tmp.name + "/s"})
        self.env.start()
        os.environ.pop("BEAM_TV", None)
        conf = pathlib.Path(self.tmp.name, "c", "beam")
        conf.mkdir(parents=True)
        (conf / "config").write_text(f'BEAM_TV_bedroom="androidtv {TV} sonos=arc"\nBEAM_TV_lounge="lg 192.0.2.20"\n')

    def tearDown(self):
        self.env.stop()
        self.tmp.cleanup()

    def test_set_and_remove(self):
        self.assertTrue(tvcommon.set_tv_fields("androidtv", adb="1", adbport=41234))
        self.assertEqual(tvcommon.tv_conf("androidtv")["adbport"], "41234")
        self.assertEqual(tvcommon.tvs()["bedroom"]["sonos"], "arc")
        tvcommon.set_tv_fields("androidtv", adbport=None)
        self.assertNotIn("adbport", tvcommon.tvs()["bedroom"])
        self.assertFalse(tvcommon.set_tv_fields("lg", adb="1"))  # the current TV isn't an LG
        for bad in ({"host": "x"}, {"adb": "1 sonos=x"}, {"Bad": "1"}, {"adb": "$(id)"}):
            with self.assertRaises(ValueError):
                tvcommon.set_tv_fields("androidtv", **bad)

    def test_a_removed_field_doesnt_come_back_from_the_learned_file(self):
        # The line was learned while the config was read-only; now the config takes it
        learned = pathlib.Path(self.tmp.name, "s", "beam", "learned")
        learned.parent.mkdir(parents=True)
        learned.write_text(f'BEAM_TV_bedroom="androidtv {TV} adb=1 adbport=41234"\n')
        self.assertEqual(tvcommon.tv_conf("androidtv").get("adb"), "1")
        tvcommon.set_tv_fields("androidtv", adb=None, adbport=None)
        self.assertNotIn("adb", tvcommon.tv_conf("androidtv"))
        self.assertNotIn("adbport", tvcommon.tv_conf("androidtv"))
        self.assertEqual(tvcommon.tvs()["bedroom"]["sonos"], "arc")

    def test_a_port_update_waits_for_adb_off_and_doesnt_undo_it(self):
        conf = pathlib.Path(self.tmp.name, "c", "beam", "config")
        conf.write_text(f'BEAM_TV_bedroom="androidtv {TV} adb=1"\n')
        done = []
        with tvcommon._locked():   # `adb off` in the middle of its update
            worker = threading.Thread(target=lambda: done.append(
                tvcommon.set_tv_fields("androidtv", requires=("adb",), adbport=41234)))
            worker.start()
            worker.join(0.3)
            self.assertTrue(worker.is_alive())   # it waits rather than read a line about to change
            tvcommon.set_tv_fields("androidtv", adb=None)  # the same thread: the lock lets it in
        worker.join(5)
        self.assertEqual(done, [False])          # adb is gone, so no port is saved either
        self.assertNotIn("adb", tvcommon.tv_conf("androidtv"))
        self.assertNotIn("adbport", tvcommon.tv_conf("androidtv"))

    def test_a_read_only_config_that_sets_it_says_so(self):
        conf = pathlib.Path(self.tmp.name, "c", "beam", "config")
        conf.write_text(f'BEAM_TV_bedroom="androidtv {TV} adb=1"\n')
        with mock.patch.object(tvcommon, "config_writable", return_value=False):
            with self.assertRaises(tvcommon.ReadOnlyConfig) as cm:
                tvcommon.set_tv_fields("androidtv", adb=None)
            self.assertIn("adb=1 on BEAM_TV_bedroom", str(cm.exception))
            self.assertTrue(tvcommon.set_tv_fields("androidtv", adb="1", adbport=41234))  # adds, changes nothing set
            self.assertEqual(tvcommon.tv_conf("androidtv")["adbport"], "41234")
        self.assertEqual(tvcommon.tv_conf("androidtv").get("adb"), "1")


class BeamStatusJson(unittest.TestCase):
    """beam status --json carries what plays when the TV's status says (an Android
    TV with network debugging), in the bash beam's own status."""

    def test_playing(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            (root / "bin").mkdir()
            status = ("tv:      Sony BRAVIA\npower:   Active\napp:     com.spotify.tv.android\nvolume:  12\n"
                      "title:   Bohemian Rhapsody\nchannel: Queen\nstate:   playing\nposition: 1:02:03\n")
            (root / "status").write_text(status)
            (root / "bin" / "androidtv").write_text(f'#!/bin/sh\ncat "{root}/status"\n')
            (root / "bin" / "tv-screen").write_text("#!/bin/sh\necho '{}'\n")
            for f in (root / "bin").iterdir():
                f.chmod(0o755)
            (root / "config" / "beam").mkdir(parents=True)
            (root / "config" / "beam" / "config").write_text(f'BEAM_TV_bedroom="androidtv {TV} adb=1"\n')
            env = {**os.environ, "HOME": tmp, "XDG_CONFIG_HOME": str(root / "config"),
                   "XDG_STATE_HOME": str(root / "state"), "BEAM_NO_CORE": "1",
                   "BEAM_CORE_BIN": STUB_CORE, "PATH": f"{root / 'bin'}{os.pathsep}{os.environ['PATH']}"}
            env.pop("BEAM_TV", None)

            def status_json():
                r = subprocess.run(["bash", str(BIN_DIR / "beam"), "status", "--json"], capture_output=True, text=True,
                                   env=env, timeout=60, check=False)
                self.assertEqual(r.returncode, 0, r.stderr)
                return json.loads(r.stdout)["tv"]
            tv = status_json()
            self.assertEqual(tv["playing"], {"app": "com.spotify.tv.android", "title": "Bohemian Rhapsody",
                                             "channel": "Queen", "state": "playing", "position": 3723,
                                             "duration": None})
            (root / "status").write_text(status.split("title:")[0])
            self.assertIsNone(status_json()["playing"])


@unittest.skipUnless(shutil.which("timeout"), "tv-screen is for Linux (it needs coreutils timeout)")
class TvScreenOnAndroidTv(unittest.TestCase):
    """tv-screen's Moonlight steps for an Android TV, run alone: what they ask of beam tv (a fake
    beam on PATH)."""

    FNS = ["tv_controllable", "status_says_on", "ensure_tv_awake", "open_android_moonlight", "launch_tv_moonlight", "restore_tv_app"]

    def run_fns(self, body, tv_sh, connected=True):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            (root / "bin").mkdir()
            (root / "bin" / "beam").write_text("#!/bin/sh\n[ \"$1\" = tv ] || exit 64\nshift\n"
                                               "echo \"$*\" >>\"$LOG\"\n" + tv_sh)
            (root / "bin" / "beam").chmod(0o755)
            src = (BIN_DIR / "tv-screen").read_text()
            fns = "".join(re.search(rf"^{n}\(\) \{{.*?^\}}\n", src, re.M | re.S).group(0) for n in self.FNS)
            head = re.search(r"^case \"\$\{BEAM_TV_KIND:-lg\}\" in\n.*?^\[\[ \$\{BEAM_TV_KIND:-lg\} == androidtv \]\][^\n]*\n",
                             src, re.M | re.S).group(0)
            script = ("CLOSE_HOME=()\n" + head +
                      f"PREV_APP_FILE={shlex.quote(str(root / 'prev'))}\n"
                      "sunshine_uuid() { echo 8D2F5E6A-1B2C-4D3E-9F00-112233445566; }\n"
                      "stream_app_id() { echo 1234; }\nwait_sunshine_ready() { :; }\nsleep() { :; }\n"
                      f"stream_connected() {{ {'true' if connected else 'false'}; }}\n" + fns + body)
            r = subprocess.run(["bash", "-c", script], capture_output=True, text=True, timeout=60, check=False,
                               env={**os.environ, "BEAM_TV_KIND": "androidtv", "LOG": str(root / "log"),
                                    "PATH": f"{root / 'bin'}{os.pathsep}{os.environ['PATH']}"})
            log = (root / "log").read_text().splitlines() if (root / "log").exists() else []
            prev = (root / "prev").read_text().strip() if (root / "prev").exists() else ""
            return r, log, prev

    TV_SH = ('case $1 in status) printf "power:   Active\\n" ;; foreground) echo com.netflix.ninja ;;\n'
             '  moonlight) echo "opened Moonlight into the stream" ;; esac\n')

    def test_straight_into_the_stream_with_adb(self):
        r, log, prev = self.run_fns("launch_tv_moonlight\n", self.TV_SH)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("moonlight 8D2F5E6A-1B2C-4D3E-9F00-112233445566 1234", log)
        self.assertEqual(prev, "com.netflix.ninja")   # to go back to on `off`
        self.assertIn("streaming to the TV", r.stdout)

    def test_without_adb_moonlight_opens_and_you_pick(self):
        sh = self.TV_SH.replace('echo "opened Moonlight into the stream"', 'echo "opened Moonlight; pick"')
        r, log, _ = self.run_fns("launch_tv_moonlight\n", sh, connected=False)
        self.assertIn("pick this computer", r.stdout)
        self.assertIn("beam tv adb setup", r.stdout)

    def test_moonlight_missing(self):
        sh = self.TV_SH.replace('echo "opened Moonlight into the stream"', 'echo "androidtv: not installed" >&2; exit 1')
        r, _, _ = self.run_fns("launch_tv_moonlight\n", sh, connected=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("Google Play", r.stdout)

    def test_a_title_doesnt_read_as_standby(self):
        sh = ('case $1 in status) printf "power:   Active\\ntitle:   Standby Me\\nstate:   playing\\n" ;; esac\n')
        r, log, _ = self.run_fns("ensure_tv_awake\n", sh)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("on", log)                    # it's on: no wake, no 35-second wait
        r, log, _ = self.run_fns("status_says_on \"$(printf 'power:   Standby\\ntitle: x')\" || echo off\n", "")
        self.assertIn("off", r.stdout)

    def test_off_puts_back_the_app(self):
        sh = self.TV_SH.replace("echo com.netflix.ninja", "echo com.limelight")
        r, log, _ = self.run_fns("echo com.netflix.ninja >\"$PREV_APP_FILE\"\nrestore_tv_app\n", sh)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(log[-2:], ["close com.limelight", "app com.netflix.ninja"])
        r, log, _ = self.run_fns("restore_tv_app\n", sh)
        self.assertEqual(log[-1], "key HOME")          # nothing saved: Home, not Moonlight's page


if __name__ == "__main__":
    unittest.main()
