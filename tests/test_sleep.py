"""The sleep timer: `beam tv off --in 45m`, `--cancel`, and what `beam status --json` says
about it. systemd-run, systemctl and every TV tool are stubs on PATH that only record
what they were asked, so nothing here reaches a real TV or the real systemd."""

import datetime
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
BEAM = ROOT / ".local" / "bin" / "beam"
SHARE = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE))
sys.dont_write_bytecode = True

import sleep  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG, Samsung or Android TV: here, a stand-in that runs
# the lgtv, samsungtv or androidtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


class ParseTests(unittest.TestCase):
    def test_durations(self):
        for text, secs in [("90s", 90), ("45m", 2700), ("1h30m", 5400), ("1h", 3600), ("45", 2700),
                           ("2h5m10s", 7510), ("1M", 60), (" 30m ", 1800), ("24h", 86400)]:
            with self.subTest(text=text):
                self.assertEqual(sleep.parse_duration(text), secs)

    def test_rejects(self):
        for text in ["", "0", "0m", "m", "-5", "1.5h", "30m1h", "45 m", "1d", "abc", "25h", "1441",
                     "1h-30m", "45m;rm"]:
            with self.subTest(text=text), self.assertRaises(ValueError):
                sleep.parse_duration(text)

    def test_human(self):
        self.assertEqual([sleep.human(s) for s in (40, 90, 2700, 3600, 5400, 1799.6)],
                         ["40 s", "1 min 30 s", "45 min", "1 h", "1 h 30 min", "30 min"])


class BeamSleepTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        self.bin = root / "bin"
        self.bin.mkdir()
        self.log = root / "calls"
        for tool in ("lgtv", "samsungtv", "androidtv", "cast", "dlna", "tv-screen", "sonos", "systemctl"):
            self.stub(tool, f'echo "{tool} [$BEAM_TV] $*" >>"{self.log}"')
        self.systemd(ok=True)
        (root / "config" / "beam").mkdir(parents=True)
        (root / "config" / "beam" / "config").write_text(
            'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_bedroom="samsung 192.0.2.30"\n'
            'BEAM_TV_box="dlna 192.0.2.40"\nBEAM_TV_kitchen="chromecast 192.0.2.45"\n')
        self.runtime = root / "run"
        self.runtime.mkdir(mode=0o700)
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "XDG_RUNTIME_DIR": str(self.runtime),
                    "PATH": f"{self.bin}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_PYTHON"):
            self.env.pop(var, None)

    def tearDown(self):
        # Stop any background timer a test left, before its folder goes
        self.beam("tv", "off", "--cancel", check=False)
        self.beam("-t", "bedroom", "tv", "off", "--cancel", check=False)
        self.tmp.cleanup()

    def stub(self, name, body):
        (self.bin / name).write_text(f"#!/bin/sh\n{body}\n")
        (self.bin / name).chmod(0o755)

    def systemd(self, ok):
        """systemd-run that takes the timer, or one that can't (no user manager)."""
        self.stub("systemd-run", f'printf "%s\\n" "$@" >"{self.log}.run"\nexit {0 if ok else 1}')

    def beam(self, *args, check=True):
        r = subprocess.run([str(BEAM), *args], capture_output=True, text=True, env=self.env, timeout=60,
                           check=False)
        if check:
            self.assertEqual(r.returncode, 0, r.stderr)
        return r

    def calls(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def run_args(self):
        return (self.log.parent / "calls.run").read_text().splitlines()

    def record(self, tv):
        path = self.runtime / "beam-sleep" / f"{tv}.json"
        return json.loads(path.read_text()) if path.exists() else None

    def status(self):
        return json.loads(self.beam("status", "--json").stdout)

    def wait_for(self, cond, secs=15):
        end = time.monotonic() + secs
        while time.monotonic() < end:
            if cond():
                return True
            time.sleep(0.1)
        return False

    def test_systemd_timer_for_the_tv_it_was_set_for(self):
        out = self.beam("tv", "off", "--in", "45m").stdout
        self.assertIn("living turns off in 45 min", out)
        rec = self.record("living")
        self.assertEqual((rec["via"], rec["tv"], rec["seconds"]), ("systemd", "living", 2700))
        args = self.run_args()
        self.assertEqual(args[:3], ["--user", "--quiet", "--collect"])
        self.assertIn(f"--unit={rec['unit']}", args)
        when = datetime.datetime.fromtimestamp(rec["at"], datetime.UTC).strftime("%Y-%m-%d %H:%M:%S UTC")
        self.assertIn(f"--on-calendar={when}", args)
        self.assertIn(f"--setenv=XDG_RUNTIME_DIR={self.runtime}", args)
        # It runs beam -t living, whatever the default is by then
        tail = args[args.index("--") + 1:]
        self.assertEqual(tail[-4:], ["fire", "living", rec["token"], str(BEAM)])
        self.assertEqual(self.calls(), [])   # nothing turned off yet

    def test_a_new_timer_replaces_the_old_and_cancel_stops_it(self):
        self.beam("tv", "off", "--in", "45m")
        first = self.record("living")
        self.beam("tv", "off", "--in=1h30m")
        second = self.record("living")
        self.assertNotEqual(first["token"], second["token"])
        self.assertEqual(second["seconds"], 5400)
        self.assertEqual(self.calls(), [f"systemctl [living] --user stop {first['unit']}.timer"])
        self.assertIn("cancelled living's sleep timer", self.beam("tv", "off", "--cancel").stdout)
        self.assertEqual(self.calls()[-1], f"systemctl [living] --user stop {second['unit']}.timer")
        self.assertIsNone(self.record("living"))
        self.assertIn("living has no sleep timer", self.beam("tv", "off", "--cancel").stdout)

    def test_each_tv_has_its_own_timer(self):
        self.beam("tv", "off", "--in", "10")
        self.beam("-t", "bedroom", "tv", "off", "--in", "90s")
        self.assertEqual(self.record("bedroom")["tv"], "bedroom")
        self.beam("-t", "bedroom", "tv", "off", "--cancel")
        self.assertIsNone(self.record("bedroom"))
        self.assertEqual(self.record("living")["seconds"], 600)

    def test_status_json_shows_the_timer(self):
        s = self.status()
        self.assertIsNone(s["tv"]["sleep_at"])
        self.assertIsNone(s["tv"]["sleep_in"])
        self.beam("-t", "bedroom", "tv", "off", "--in", "1h")
        before = time.time()
        self.beam("tv", "off", "--in", "45m")
        s = self.status()
        self.assertTrue(2600 <= s["tv"]["sleep_in"] <= 2700, s["tv"])
        at = datetime.datetime.fromisoformat(s["tv"]["sleep_at"])
        self.assertIsNotNone(at.tzinfo)
        self.assertAlmostEqual(at.timestamp(), before + 2700, delta=60)
        rows = {t["id"]: t for t in s["tvs"]}
        self.assertTrue(3500 <= rows["bedroom"]["sleep_in"] <= 3600)
        self.assertIsNone(rows["box"]["sleep_in"])
        self.assertIn("sleep:   off in 45 min", self.beam("status").stdout)

    def test_bad_times_and_tvs_are_refused(self):
        for args in (["--in", "0"], ["--in", "soon"], ["--in", "25h"], ["--in"], ["--in", "5", "6"],
                     ["--cancel", "now"]):
            with self.subTest(args=args):
                r = self.beam("tv", "off", *args, check=False)
                self.assertNotEqual(r.returncode, 0)
                self.assertIn("beam:", r.stderr)
        r = self.beam("-t", "box", "tv", "off", "--in", "5", check=False)
        self.assertIn("casting only", r.stderr)
        r = self.beam("-t", "kitchen", "tv", "off", "--in", "5", check=False)
        self.assertIn("Google Cast device, which beam can't turn off", r.stderr)
        self.assertFalse((self.runtime / "beam-sleep" / "living.json").exists())

    def test_plain_off_still_goes_to_the_tv(self):
        self.beam("tv", "off")
        self.assertEqual(self.calls(), ["lgtv [living] off"])

    def test_turning_the_tv_off_cancels_its_timer(self):
        # Off by hand, then on again later: the old timer mustn't switch it off mid-show
        self.beam("tv", "off", "--in", "45m")
        self.beam("-t", "bedroom", "tv", "off", "--in", "1h")
        unit = self.record("living")["unit"]
        self.log.unlink(missing_ok=True)
        self.beam("tv", "off")
        self.assertEqual(self.calls(), ["lgtv [living] off", f"systemctl [living] --user stop {unit}.timer"])
        self.assertIsNone(self.record("living"))
        self.assertIsNotNone(self.record("bedroom"))   # another TV's timer stays
        self.beam("-t", "bedroom", "tv", "off")
        self.assertIsNone(self.record("bedroom"))

    def test_a_scene_turning_the_tv_off_cancels_its_timer(self):
        scenes = pathlib.Path(self.env["XDG_CONFIG_HOME"]) / "beam" / "scenes"
        scenes.mkdir()
        (scenes / "bedtime").write_text("vol 10\ntv off\n")
        self.beam("tv", "off", "--in", "45m")
        self.beam("bedtime")
        self.assertIn("lgtv [living] off", self.calls())
        self.assertIsNone(self.record("living"))

    def test_an_off_that_fails_keeps_the_timer(self):
        self.beam("tv", "off", "--in", "45m")
        self.stub("lgtv", "exit 1")
        self.assertNotEqual(self.beam("tv", "off", check=False).returncode, 0)
        self.assertIsNotNone(self.record("living"))

    def test_the_timers_own_off_leaves_the_timers_alone(self):
        self.stub("lgtv", f'echo "lgtv [$BEAM_TV] $* firing=$BEAM_SLEEP_FIRING" >>"{self.log}"')
        self.beam("tv", "off", "--in", "45m")
        rec = self.record("living")
        r = subprocess.run([sys.executable, "-B", str(SHARE / "sleep.py"), "fire", "living", rec["token"], str(BEAM)],
                           capture_output=True, text=True, env=self.env, timeout=60, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.calls(), ["lgtv [living] off firing=1"])
        # and a beam tv off run that way doesn't cancel a timer set meanwhile
        self.beam("tv", "off", "--in", "1h")
        with mock.patch.dict(self.env, {"BEAM_SLEEP_FIRING": "1"}):
            self.beam("tv", "off")
        self.assertIsNotNone(self.record("living"))

    def fire_with(self, codes, new_timer_after=None):
        """sleep.fire, with `beam tv off` answering these codes in turn: the commands run."""
        ran, real_run = [], subprocess.run

        def run(argv, **kw):
            if argv[0] != str(BEAM) or argv[-1] != "off":   # beam itself, setting a timer
                return real_run(argv, **kw)
            ran.append(argv)
            if len(ran) == new_timer_after:
                self.beam("tv", "off", "--in", "1h")
            if isinstance(codes[len(ran) - 1], Exception):
                raise codes[len(ran) - 1]
            return subprocess.CompletedProcess(argv, codes[len(ran) - 1])
        self.beam("tv", "off", "--in", "45m")
        token = self.record("living")["token"]
        with mock.patch.dict(os.environ, {"XDG_RUNTIME_DIR": str(self.runtime)}), \
                mock.patch.object(sleep.subprocess, "run", side_effect=run), \
                mock.patch.object(sleep.time, "sleep") as pause:
            rc = sleep.fire("living", token, str(BEAM))
        return rc, ran, pause.call_count

    def test_an_off_that_fails_when_firing_is_tried_again(self):
        # Just after waking, the network may not be back: try again, a few times
        rc, ran, pauses = self.fire_with([1, 0])
        self.assertEqual((rc, len(ran), pauses), (0, 2, 1))
        self.assertEqual(ran[0], [str(BEAM), "-t", "living", "tv", "off"])
        rc, ran, _ = self.fire_with([1, 1, 1, 1])
        self.assertEqual((rc, len(ran)), (1, sleep.OFF_TRIES))
        # A timer set meanwhile takes over: no more tries
        rc, ran, _ = self.fire_with([1, 1, 1], new_timer_after=1)
        self.assertEqual(len(ran), 1)

    def test_a_launch_that_fails_says_why_in_the_log(self):
        # The timer's stderr goes nowhere: the log says it, with the error's kind only
        for error, said in ((subprocess.TimeoutExpired([str(BEAM)], 180), "beam tv off took over 180 s"),
                            (PermissionError(13, "Permission denied", "/secret/path/beam"),
                             "couldn't run beam to turn the TV off: PermissionError")):
            with self.subTest(error=type(error).__name__), mock.patch.object(sleep.tvcommon, "log") as log, \
                    mock.patch("sys.stderr"):
                rc, ran, _ = self.fire_with([error, 0])
                self.assertEqual((rc, len(ran)), (0, 2))   # and tried again
                log.assert_any_call("sleep", "ERROR", safe=said)
                self.assertNotIn("/secret/path", str(log.call_args_list))

    def test_without_systemd_a_background_process_turns_off_the_recorded_tv(self):
        self.systemd(ok=False)
        self.beam("-t", "bedroom", "tv", "off", "--in", "2s")
        self.assertEqual(self.record("bedroom")["via"], "process")
        self.beam("use", "living")    # the default changes; the timer keeps its TV
        self.assertTrue(self.wait_for(lambda: "samsungtv [bedroom] off" in self.calls()), self.calls())
        self.assertTrue(self.wait_for(lambda: self.record("bedroom") is None))
        self.assertIsNone(self.status()["tvs"][1]["sleep_in"])

    def test_without_systemd_replacing_and_cancelling_stop_the_process(self):
        self.systemd(ok=False)
        self.beam("tv", "off", "--in", "1h")
        first = self.record("living")
        os.kill(first["pid"], 0)   # running
        self.assertTrue(3500 <= self.status()["tv"]["sleep_in"] <= 3600)   # a slow runner takes seconds
        self.beam("tv", "off", "--in", "2h")
        self.assertTrue(self.wait_for(lambda: not alive(first["pid"])))
        second = self.record("living")
        self.beam("tv", "off", "--cancel")
        self.assertTrue(self.wait_for(lambda: not alive(second["pid"])))
        self.assertEqual(sorted(os.listdir(self.runtime / "beam-sleep")), [".lock"])
        self.assertNotIn("off", " ".join(self.calls()))

    def test_a_timer_whose_process_died_is_not_shown(self):
        self.systemd(ok=False)
        self.beam("tv", "off", "--in", "1h")
        pid = self.record("living")["pid"]
        os.kill(pid, 9)
        self.assertTrue(self.wait_for(lambda: not alive(pid)))
        self.assertIsNone(self.status()["tv"]["sleep_in"])
        self.assertIsNone(self.record("living"))

    def test_a_replaced_timer_firing_does_nothing(self):
        self.beam("tv", "off", "--in", "45m")
        old = self.record("living")
        self.beam("tv", "off", "--in", "1h")
        r = subprocess.run([sys.executable, "-B", str(SHARE / "sleep.py"), "fire", "living", old["token"], str(BEAM)],
                           capture_output=True, text=True, env=self.env, timeout=60, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("lgtv [living] off", self.calls())
        self.assertIsNotNone(self.record("living"))


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    # A zombie (the test runner isn't its parent, so it's reaped elsewhere) counts as gone
    try:
        with open(f"/proc/{pid}/stat") as f:
            return f.read().split(") ")[1][0] != "Z"
    except OSError:
        return True


if __name__ == "__main__":
    unittest.main()
