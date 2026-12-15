"""What the remotes ask beam for: beam status --json for whatever is set up, the sleep timer,
the favourite apps and the videos. Part A1 of Go core phase 8 (#103), for part A5; see
beam_harness.py.

Who depends on it: the Omarchy bar, the Mac app, beam web and the MCP server all draw their
remote from `beam status --json` and `beam apps --json`, the caster lists `beam videos`, and
each sets the timer with `beam tv off --in` and `--cancel`. Each kind of TV's own half of the
status is in its own suite (core/internal/contract/lg and core/internal/contract/samsung, ...), and
so is a search on YouTube (test_beam_lg_youtube.py).
"""
import datetime
import json
import os
import pathlib
import re
import sys
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402,F401  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import BeamTestCase, LGTestCase  # noqa: E402

OTHERS = ('BEAM_TV_box="dlna 192.0.2.40"\nBEAM_TV_kitchen="chromecast 192.0.2.45"\n'
          'BEAM_SONOS_arc=192.0.2.50\nBEAM_SPEAKER_den="heos 192.0.2.51 pid=5"\n')


def jq(value):
    return json.dumps(value, indent=2, ensure_ascii=False) + "\n"


class Status(BeamTestCase):
    part = "status"
    core = True

    def json(self, tvs=(), speakers=(), scenes=(), screen=None, configured=False, **tv):
        """What it prints with no TV answering; tv: what differs in the TV's part."""
        speaker = {"id": "", "kind": "", "host": "", "reachable": False, "volume": None, "muted": False, "playback": ""}
        return {"tv": {"id": "", "backend": "lg", "reachable": False, "power": "", "app": "", "name": "",
                       "app_name": "", "app_builtin": "", "on": False, "screen_off": False, "volume": None,
                       "muted": False, "sleep_at": None, "sleep_in": None, "playing": None, **tv},
                "speaker": speaker, "screen": screen or {}, "setup": {"configured": configured},
                "tvs": list(tvs), "speakers": list(speakers), "scenes": list(scenes), "sonos": speaker}

    def test_nothing_set_up(self):
        # What the bar shows its Set up button for: it still answers, and exits 0
        self.home.stub("tv-screen", "exit 1")
        self.ok("status", "--json", out=jq(self.json()))


class StatusOfAHouse(LGTestCase):
    part = "status"

    def test_everything_at_once(self):
        self.config(OTHERS.replace("192.0.2.50", "127.0.0.1"), " sonos=arc")
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir()
        (scenes / "movie").write_text("# Lights down\\, sound up\n# and more\ntv on\n")
        (scenes / "plain").write_text("tv on\n")
        (scenes / "folder").mkdir()
        self.home.stub("tv-screen", '[ "$*" = "status --json" ] && echo \'{"active": true, "layout": "extend"}\'')
        self.tv.set(volume=7, muted=True)
        p = self.home.beam("status", "--json", env={"BEAM_SONOS_PORT": "9"})   # nothing answers there
        got = json.loads(p.stdout or "null")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertEqual(p.stdout.decode(), jq(got))
        self.assertEqual(list(got), ["tv", "speaker", "screen", "setup", "tvs", "speakers", "scenes", "sonos"])
        tv = got.pop("tv")
        self.assertEqual({k: tv[k] for k in ("id", "backend", "reachable", "app_name", "app_builtin", "on", "screen_off",
                                             "volume", "muted", "sleep_at", "sleep_in", "playing")},
                         {"id": "living", "backend": "lg", "reachable": True, "app_name": "Live TV",
                          "app_builtin": "liveTv", "on": True, "screen_off": False, "volume": 7, "muted": True,
                          "sleep_at": None, "sleep_in": None, "playing": None})

        def row(name, kind, host, speaker="", current=False):
            return {"id": name, "kind": kind, "host": host, "speaker": speaker, "sonos": speaker, "current": current,
                    "sleep_at": None, "sleep_in": None}
        speaker = {"id": "arc", "kind": "sonos", "host": "127.0.0.1", "reachable": False, "volume": None,
                   "muted": False, "playback": ""}
        self.assertEqual(got, {
            "speaker": speaker, "screen": {"active": True, "layout": "extend"}, "setup": {"configured": True},
            "tvs": [row("living", "lg", self.tv.host, "arc", True), row("box", "dlna", "192.0.2.40"),
                    row("kitchen", "chromecast", "192.0.2.45")],
            "speakers": [{"id": "arc", "kind": "sonos", "host": "127.0.0.1", "current": True},
                         {"id": "den", "kind": "heos", "host": "192.0.2.51", "current": False}],
            "scenes": [{"name": "movie", "description": "Lights down\\, sound up"}, {"name": "plain", "description": ""}],
            "sonos": speaker})

    def test_the_app_on_screen_by_name(self):
        # The same name in every remote; for a webOS screen that isn't an app, the key the bar
        # translates. (core/internal/contract/apps has the rest, through a DLNA TV's status.)
        self.home.stub("tv-screen", "exit 1")
        for app, name, builtin in (("youtube.leanback.v4", "YouTube", ""), ("netflix", "Netflix", ""),
                                   ("cdp-30", "Plex", ""), ("com.webos.app.home", "Home", "home"),
                                   ("com.webos.app.hdmi2", "HDMI 2", ""),
                                   ("com.webos.app.mediadiscovery", "Media player", "mediaPlayer")):
            with self.subTest(app=app):
                self.tv.set(app=app)
                tv = json.loads(self.ok("status", "--json", out=re.compile(r"\A\{\n")).stdout)["tv"]
                self.assertEqual((tv["app"], tv["app_name"], tv["app_builtin"]), (app, name, builtin))


class Sleep(LGTestCase):
    """beam tv off --in and --cancel. systemd-run and systemctl are stubs: what the timer runs
    is run by the test."""

    part = "sleep"

    def setUp(self):
        super().setUp()
        self.config(OTHERS)
        self.home.stub("tv-screen", "echo '{}'")
        self.units = self.home.root / "units"
        self.units.mkdir()
        # One file a unit, named after it, holding what it was given, a line each
        self.home.stub("systemd-run", f'for a; do case "$a" in --unit=*) u="${{a#--unit=}}" ;; esac; done\n'
                                      f'printf "%s\\n" "$@" > "{self.units}/$u"')
        self.stopped = self.home.root / "systemctl-runs"
        self.home.stub("systemctl", f'echo "$*" >> "{self.stopped}"')

    def unit(self):
        (f,) = self.units.iterdir()
        return f.name, f.read_text().splitlines()

    def fire(self):
        """Does what systemd does when the time comes."""
        name, args = self.unit()
        (self.units / name).unlink()
        env = dict(a.removeprefix("--setenv=").split("=", 1) for a in args if a.startswith("--setenv="))
        return self.home.run_as_systemd(args[args.index("--") + 1:], env)

    def nothing_sent(self, *private):
        """The timer goes off and sends nothing to the TV, which is on; the log says why, with
        none of `private` (names, addresses)."""
        self.home.log.unlink(missing_ok=True)
        self.assertEqual(self.fire().returncode, 2)
        self.assertFalse(self.off())
        (line,) = [x for x in self.home.log.read_text().splitlines() if " sleep WARN " in x]
        self.assertIn("the sleep timer turned nothing off: ", line)
        for word in (self.tv.host, *private):
            self.assertNotIn(word, line)

    def waiter(self):
        """The beam that waits, without systemd, to turn the TV off."""
        try:
            return json.loads((self.home.root / "run" / "beam-sleep" / "living.json").read_text())["pid"]
        except FileNotFoundError:   # it has fired already, on a slow machine
            return None

    def ended(self, pid):
        if pid is None:
            return True
        try:
            os.kill(pid, 0)
        except (ProcessLookupError, PermissionError):   # gone; or the pid is another user's process now
            return True
        try:   # ended, not yet reaped (Linux; there's no /proc on macOS, whose launchd reaps it at once)
            return pathlib.Path(f"/proc/{pid}/stat").read_text().rsplit(") ", 1)[1][0] == "Z"
        except FileNotFoundError:
            return pathlib.Path("/proc/self").exists()   # Linux: reaped meanwhile; macOS: it runs

    def sleeping(self, tv="living"):
        got = json.loads(self.home.beam("-t", "living", "status", "--json").stdout)
        return next((t["sleep_at"], t["sleep_in"]) for t in got["tvs"] if t["id"] == tv)

    def test_set_shown_and_cancelled(self):
        before = time.time()
        p = self.ok("tv", "off", "--in", "45m", out=re.compile(
            r"\Aliving turns off in 45 min, at \d\d:\d\d \(cancel: beam -t living tv off --cancel\)\n\Z"))
        at, left = self.sleeping()
        when = datetime.datetime.fromisoformat(at)
        self.assertRegex(at, r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\+00:00$")
        self.assertLess(abs(when.timestamp() - before - 45 * 60), 30)
        self.assertTrue(45 * 60 - 60 < left <= 45 * 60, left)
        self.assertIn(f"at {when:%H:%M} ", p.stdout.decode())
        self.assertEqual(self.sleeping("box"), (None, None))
        self.assertRegex(self.home.beam("status").stdout.decode(), r"(?m)^sleep:   off in 4[45] min")
        self.assertFalse(self.off())
        # systemd wakes it by the clock (the computer may sleep meanwhile), once
        name, args = self.unit()
        self.assertIn("--user", args)
        self.assertIn(f"--on-calendar={when:%Y-%m-%d %H:%M:%S} UTC", args)
        self.ok("tv", "off", "--cancel", out="cancelled living's sleep timer\n")
        self.assertEqual(self.stopped.read_text(), f"--user stop {name}.timer\n")
        self.assertEqual(self.sleeping(), (None, None))
        self.ok("tv", "off", "--cancel", out="living has no sleep timer\n")

    def test_how_a_time_is_written(self):
        for said, means in (("90s", "1 min 30 s"), ("45", "45 min"), ("1h30m", "1 h 30 min"), ("40s", "40 s"),
                            ("2H", "2 h"), ("24h", "24 h"), ("11m30s", "12 min")):
            with self.subTest(said=said):
                for f in self.units.iterdir():
                    f.unlink()
                self.ok("tv", "off", f"--in={said}", out=re.compile(rf"\Aliving turns off in {means}, at "))

    def test_whats_refused(self):
        for said, why in (("soon", "'soon' isn't a time: use 90s, 45m, 1h30m or a number of minutes"),
                          ("", "'' isn't a time: use 90s, 45m, 1h30m or a number of minutes"),
                          ("1.5h", "'1.5h' isn't a time: use 90s, 45m, 1h30m or a number of minutes"),
                          ("0", "the time must be more than zero"), ("25h", "the longest sleep timer is 24h")):
            with self.subTest(said=said):
                self.fails("tv", "off", "--in", said, code=2, err=f"beam: {why}\n")
        usage = "usage: beam tv off --in <time>   (90s, 45m, 1h30m, or a number of minutes)"
        for args, why in ((("--in",), usage), (("--in", "1h", "30m"), usage),
                          (("--in=1h", "30m"), "usage: beam tv off --in <time>"),
                          (("--cancel", "now"), "usage: beam tv off --cancel")):
            with self.subTest(args=args):
                self.fails("tv", "off", *args, err=f"beam: {why}\n")
        self.fails("-t", "box", "tv", "off", "--in", "1h",
                   err="beam: box is set up for casting only, so beam can't turn it off\n")
        self.fails("-t", "kitchen", "tv", "off", "--in", "1h",
                   err="beam: kitchen is a Google Cast device, which beam can't turn off\n")
        self.assertEqual(list(self.units.iterdir()), [])
        self.write("")
        self.fails("tv", "off", "--in", "1h", err="beam: no TV set up yet; run: beam setup\n")

    def test_it_turns_off_the_tv_it_was_set_for(self):
        self.ok("tv", "off", "--in", "1h", out=re.compile("^living turns off"))
        self.home.beam("use", "box")
        p = self.fire()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.lg.wait_for(self.off, what="the TV to turn off")
        self.assertEqual(self.sleeping(), (None, None))

    def test_a_timer_replaced_or_cancelled_does_nothing_when_it_fires(self):
        self.ok("tv", "off", "--in", "1h", out=re.compile("^living"))
        name, old = self.unit()
        (self.units / name).unlink()
        self.ok("tv", "off", "--in", "2h", out=re.compile("^living turns off in 2 h,"))
        self.assertEqual(self.stopped.read_text(), f"--user stop {name}.timer\n")
        run = old[old.index("--") + 1:]
        env = dict(a.removeprefix("--setenv=").split("=", 1) for a in old if a.startswith("--setenv="))
        self.assertEqual(self.home.run_as_systemd(run, env).returncode, 0)
        self.assertGreater(self.sleeping()[1], 6000)   # the new one is still there
        self.ok("tv", "off", "--cancel", out="cancelled living's sleep timer\n")
        self.assertEqual(self.fire().returncode, 0)
        self.assertFalse(self.off())

    def test_turning_the_tv_off_yourself_cancels_it(self):
        self.ok("tv", "off", "--in", "1h", out=re.compile("^living"))
        self.assertEqual(self.home.beam("tv", "off").returncode, 0)
        self.assertEqual(self.sleeping(), (None, None))

    def test_one_the_tv_didnt_hear_keeps_it(self):
        self.config(OTHERS + 'BEAM_TV_gone="lg 127.0.0.9"\n')
        self.ok("-t", "gone", "tv", "off", "--in", "1h", out=re.compile("^gone"))
        self.assertNotEqual(self.home.beam("-t", "gone", "tv", "off").returncode, 0)
        self.assertGreater(self.sleeping("gone")[1], 3500)

    def test_another_tvs_off_leaves_it(self):
        self.config(OTHERS + 'BEAM_TV_gone="lg 127.0.0.9"\n')
        self.ok("-t", "gone", "tv", "off", "--in", "1h", out=re.compile("^gone"))
        self.assertEqual(self.home.beam("tv", "off").returncode, 0)
        self.assertGreater(self.sleeping("gone")[1], 3500)

    def test_forgetting_the_tv_stops_it(self):
        self.config('BEAM_TV_liv="lg 192.0.2.77"\n' + OTHERS)
        self.ok("-t", "liv", "tv", "off", "--in", "30m", out=re.compile("^liv turns off"))
        name, _ = self.unit()
        self.ok("forget", "liv", out="forgot liv\n")
        self.assertEqual(self.stopped.read_text(), f"--user stop {name}.timer\n")
        self.assertEqual(list((self.home.root / "run" / "beam-sleep").glob("*.json")), [])
        # and one that systemd runs all the same does nothing: living starts the same
        self.assertEqual(self.fire().returncode, 0)
        self.assertFalse(self.off())

    def test_a_tv_whose_name_starts_the_same_isnt_it(self):
        self.config('BEAM_TV_liv="lg 192.0.2.77"\n' + OTHERS)
        self.ok("-t", "liv", "tv", "off", "--in", "30m", out=re.compile("^liv turns off"))
        self.config(OTHERS)   # taken out by hand
        self.nothing_sent("living", "192.0.2.77")

    def test_nor_is_the_only_one_of_its_kind(self):
        self.config('BEAM_TV_lg="lg 192.0.2.77"\n' + OTHERS)
        self.ok("-t", "lg", "tv", "off", "--in", "30m", out=re.compile("^lg turns off"))
        self.config(OTHERS)
        self.nothing_sent("192.0.2.77")

    def test_nor_is_another_tv_with_its_name(self):
        for was, now in (("192.0.2.77", ""), ("192.0.2.77 mac=aa:bb:cc:dd:ee:ff", " mac=aa:bb:cc:dd:ee:00"),
                         (f"{self.tv.host} mac=aa:bb:cc:dd:ee:ff", " mac=aa:bb:cc:dd:ee:00")):
            with self.subTest(was=was):
                self.write(f'BEAM_TV_living="lg {was}"\n{OTHERS}')
                self.ok("-t", "living", "tv", "off", "--in", "30m", out=re.compile("^living turns off"))
                self.config(OTHERS, now)
                self.assertEqual(self.sleeping(), (None, None))   # nor is it shown as this one's
                self.nothing_sent("living", "192.0.2.77", "aa:bb", "aabb")

    def test_a_new_address_doesnt_make_it_another_tv(self):
        mac = " mac=aa:bb:cc:dd:ee:ff"
        self.write(f'BEAM_TV_living="lg 192.0.2.77{mac}"\n{OTHERS}')
        self.ok("-t", "living", "tv", "off", "--in", "30m", out=re.compile("^living turns off"))
        self.config(OTHERS, mac)
        self.assertEqual(self.fire().returncode, 0)
        self.lg.wait_for(self.off, what="the TV to turn off")

    def test_a_config_only_a_shell_reads(self):
        # It's bash's to read, and the timer reads it again when it goes off
        self.write(f'WHERE=$(echo {self.tv.host})\nBEAM_TV_living="lg $WHERE"\n{OTHERS}')
        self.ok("-t", "living", "tv", "off", "--in", "30m", out=re.compile("^living turns off"))
        self.assertEqual(self.fire().returncode, 0)
        self.lg.wait_for(self.off, what="the TV to turn off")

    def test_the_current_tv_stays_as_it_was(self):
        # What the TV's driver learns as it turns it off is this TV's, not the default one's
        for shell in ("", "WHERE=$(echo x)\n"):
            with self.subTest(shell=shell):
                self.tv.reset()
                conf = (f'{shell}BEAM_TV=bed\nBEAM_TV_bed="lg 192.0.2.77 mac=aa:bb:cc:dd:ee:01"\n'
                        f'BEAM_TV_living="lg {self.tv.host}"\n')
                self.write(conf)
                self.ok("-t", "living", "tv", "off", "--in", "30m", out=re.compile("^living turns off"))
                self.assertEqual(self.fire().returncode, 0)
                self.lg.wait_for(self.off, what="the TV to turn off")
                self.assertIn('BEAM_TV=bed\nBEAM_TV_bed="lg 192.0.2.77 mac=aa:bb:cc:dd:ee:01"\n', self.home.config.read_text())
                learned = self.home.root / "state" / "beam" / "learned"
                self.assertNotIn("BEAM_TV_bed", learned.read_text() if learned.exists() else "")

    def old(self, via="systemd", **more):
        """living's timer as the Python sleep.py of Beam 0.8.0 left it."""
        d = self.home.root / "run" / "beam-sleep"
        d.mkdir(mode=0o700, exist_ok=True)
        rec = {"tv": "living", "token": "abc123abc123", "at": time.time() + 1800, "seconds": 1800, "via": via, **more}
        (d / "living.json").write_text(json.dumps(rec))

    def test_one_set_before_the_update(self):
        unit = "beam-sleep-living-abc123abc123"
        self.old(unit=unit)
        self.ok("tv", "off", "--cancel", out="cancelled living's sleep timer\n")
        self.assertEqual(self.stopped.read_text(), f"--user stop {unit}.timer\n")
        # beam status shows it, and sets it again for this Beam: sleep.py is gone
        self.old(unit=unit)
        self.assertGreater(self.sleeping()[1], 1700)
        self.assertGreater(self.sleeping()[1], 1700)
        self.assertEqual(self.fire().returncode, 0)
        self.lg.wait_for(self.off, what="the TV to turn off")

    def test_one_set_before_the_update_that_still_waits(self):
        # Without systemd the old sleep.py waits on, and runs this beam: for exactly that name
        self.config('BEAM_TV_bed_2="lg 192.0.2.77"\n' + OTHERS)
        fires = {"env": {"BEAM_SLEEP_FIRING": "1"}}
        for gone in ("liv", "bed", "lg"):
            with self.subTest(gone=gone):
                self.assertEqual(self.home.beam("-t", gone, "tv", "off", **fires).returncode, 2)
        self.assertFalse(self.off())
        self.assertEqual(self.home.beam("-t", "living", "tv", "off", **fires).returncode, 0)
        self.lg.wait_for(self.off, what="the TV to turn off")

    def test_without_systemd_it_waits_by_itself(self):
        self.home.stub("systemd-run", "exit 1")
        self.ok("tv", "off", "--in", "1h", out=re.compile("^living turns off in 1 h,"))
        self.assertGreater(self.sleeping()[1], 3500)
        self.ok("tv", "off", "--cancel", out="cancelled living's sleep timer\n")
        self.ok("tv", "off", "--in", "2s", out=re.compile("^living turns off in 2 s,"))
        waiter = self.waiter()
        self.lg.wait_for(self.off, timeout=30, what="the TV to turn off")
        # it still writes in the home (the log, its lock) for a moment after the TV is off
        self.lg.wait_for(lambda: self.ended(waiter), timeout=30, what="the sleep timer's beam to end")
        self.assertEqual(self.sleeping(), (None, None))

    def test_without_systemd_and_beam_no_core_in_the_config(self):
        self.home.stub("systemd-run", "exit 1")
        self.config(OTHERS + "BEAM_NO_CORE=1\n")
        self.ok("tv", "off", "--in", "2s", out=re.compile("^living turns off in 2 s,"))
        waiter = self.waiter()
        self.lg.wait_for(self.off, timeout=30, what="the TV to turn off")
        # it still writes in the home (the log, its lock) for a moment after the TV is off
        self.lg.wait_for(lambda: self.ended(waiter), timeout=30, what="the sleep timer's beam to end")


class SleepInAScene(LGTestCase):
    """The sleep timer in a scene, whose lines the bash beam runs."""

    part = "sleep"
    runs_bash = True

    def test_a_scene_sets_and_stops_it(self):
        self.home.stub("systemd-run", "exit 0")
        self.home.stub("systemctl", "exit 0")
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir()
        (scenes / "later").write_text("tv off --in 1h\n")
        (scenes / "bedtime").write_text("off\n")
        (scenes / "awake").write_text("tv off --cancel\n")
        rec = self.home.root / "run" / "beam-sleep" / "living.json"
        for scene in ("awake", "bedtime"):
            p = self.home.beam("later")
            self.assertEqual(p.returncode, 0, p.stderr)
            self.assertIn(b"living turns off in 1 h, at ", p.stdout)
            self.assertTrue(rec.exists())
            p = self.home.beam(scene)
            self.assertEqual(p.returncode, 0, p.stderr)
            self.assertFalse(rec.exists(), scene)
        self.assertTrue(self.off())


class Apps(LGTestCase):
    """beam apps: the favourites (BEAM_APPS), and which of them the TV can open. (beam apps
    --all is each TV's own.)"""

    part = "status"

    def setUp(self):
        super().setUp()
        self.config('BEAM_APPS="Netflix, nosuchapp ,Prime"\n' + OTHERS + 'BEAM_TV_bed="androidtv 192.0.2.30"\n'
                    'BEAM_TV_desk="cec auto"\n')

    def apps(self, *args):
        p = self.home.beam(*args, "--json")
        self.assertEqual((p.returncode, p.stderr), (0, b""), args)
        got = json.loads(p.stdout)
        self.assertEqual(p.stdout.decode(), json.dumps(got, ensure_ascii=False) + "\n")   # one line
        return got

    def test_which_the_tv_can_open(self):
        listed = {a["title"]: a["id"] for a in json.loads(self.home.beam("apps", "--all", "--json").stdout)}
        got = self.apps("apps")
        self.assertEqual((got["tv"], got["kind"], got["checked"]), ("living", "lg", True))
        rows = {a["name"]: a for a in got["apps"]}
        self.assertEqual(list(rows), ["Netflix", "nosuchapp", "Prime"])
        self.assertEqual((rows["Netflix"]["label"], rows["Netflix"]["id"], rows["Netflix"]["available"]),
                         ("Netflix", listed["Netflix"], True))
        self.assertEqual(rows["nosuchapp"], {"name": "nosuchapp", "label": "nosuchapp", "id": "", "available": False,
                                             "reason": "not installed on the TV"})
        self.ok("apps", out=re.compile(
            r"\Afavourites \(BEAM_APPS\) on living \(lg\)\n  ok  Netflix +netflix\n  --  nosuchapp +not installed on "
            r"the TV\n  (ok|--)  Prime Video +\S.*\n\Z"))

    def test_the_list_is_kept_for_a_while(self):
        self.apps("apps")
        self.tv.set(power="off")
        self.assertTrue(self.apps("apps")["checked"])
        stale = self.apps("apps", "--refresh")   # it doesn't answer: the old list, and it says so
        self.assertFalse(stale["checked"])
        self.assertTrue(stale["apps"][0]["available"])
        self.ok("apps", "--refresh", out=re.compile(r"\Afavourites \(BEAM_APPS\) on living \(lg\), not checked with the TV\n"))

    def test_other_kinds(self):
        def reasons(tv):
            return [a.get("reason", a["id"]) for a in self.apps("-t", tv, "apps")["apps"]]
        self.assertEqual(reasons("box"), ["this TV is for casting only"] * 3)
        self.assertEqual(reasons("desk"), ["HDMI-CEC can't open apps"] * 3)
        self.assertEqual(reasons("bed"), ["com.netflix.ninja",
                                          "not an app Beam knows on Android TV; put its package name in BEAM_APPS",
                                          "com.amazon.amazonvideo.livingroom"])
        self.write("")
        got = self.apps("apps")
        self.assertEqual((got["tv"], got["kind"]), ("", ""))
        self.assertEqual({a["reason"] for a in got["apps"]}, {"no TV set up (beam setup)"})

    def test_a_google_cast_device(self):
        # The bash beam called it an unknown kind of TV; part A5 put that right
        self.assertEqual([a["reason"] for a in self.apps("-t", "kitchen", "apps")["apps"]],
                         ["a Google Cast device can't open apps"] * 3)

    def test_the_favourites_by_default(self):
        self.config(OTHERS)
        self.assertEqual([a["name"] for a in self.apps("apps")["apps"]], ["Netflix", "YouTube", "Prime Video", "Plex"])

    def test_whats_refused(self):
        self.fails("apps", "--yaml", code=2, err=re.compile(r"\S"))
        self.ok("apps", "--help", out=re.compile(r"\Abeam apps \[--json\] \[--refresh\]\n"))


class Videos(BeamTestCase):
    part = "status"
    core = True   # beam videos is beam-core's, from the bash beam too

    def video(self, path, mtime, size=3):
        f = self.home.root / path
        f.parent.mkdir(parents=True, exist_ok=True)
        f.write_bytes(b"x" * size)
        os.utime(f, (mtime, mtime))
        return f

    def test_newest_first_with_subtitles(self):
        self.video("Videos/Old [1].mkv", 1000, 5)
        self.video("Videos/Old [1].en.srt", 1)
        self.video("Downloads/a/b/c/Néw.MP4", 3000)
        self.video("Movies/Mid.webm", 2000)
        self.video("Movies/Mid.srt", 1)
        for path in ("Videos/.hidden.mkv", "Videos/.dir/x.mkv", "Videos/notes.txt", "Downloads/a/b/c/d/deep.mkv",
                     "Elsewhere/x.mkv"):
            self.video(path, 9000)
        (self.home.root / "Videos" / "link.mkv").symlink_to(self.home.root / "Elsewhere" / "x.mkv")

        def row(mtime, size, subs, folder, name):
            return {"mtime": mtime, "size": size, "subtitles": subs, "path": f"{self.home.root}/{folder}/{name}",
                    "name": name, "folder": f"~/{folder}"}
        self.ok("videos", out=jq([row(3000, 3, False, "Downloads/a/b/c", "Néw.MP4"),
                                  row(2000, 3, True, "Movies", "Mid.webm"),
                                  row(1000, 5, True, "Videos", "Old [1].mkv")]))

    def test_what_counts_as_a_video(self):
        for n, ending in enumerate(("mp4", "mkv", "webm", "mov", "m4v", "avi", "ts", "mp3", "mkv.part", "jpg")):
            self.video(f"Videos/{n}.{ending}", 2000 - n)
        got = json.loads(self.ok("videos", out=re.compile(r"\A\[\n")).stdout)
        self.assertEqual([v["name"] for v in got], ["0.mp4", "1.mkv", "2.webm", "3.mov", "4.m4v", "5.avi", "6.ts"])

    def test_the_folders_in_the_config(self):
        self.video("Elsewhere/x.mkv", 1000)
        self.video("Videos/y.mkv", 2000)
        self.write(f'BEAM_VIDEO_DIRS="{self.home.root}/Elsewhere:/nowhere"\n')
        got = json.loads(self.ok("videos", out=re.compile(r"\A\[\n")).stdout)
        self.assertEqual([v["name"] for v in got], ["x.mkv"])

    def test_a_folder_outside_home(self):
        # Shown whole: only what's in the home folder has a ~, and a folder whose name starts the same isn't in it
        home = self.home.root / "Videos"
        self.home.env["HOME"] = str(home)
        self.video("Videos/in.mkv", 3000)
        self.video("Videos/sub/in.mkv", 2000)
        self.video("Videos2/out.mkv", 1000)
        got = json.loads(self.home.beam("videos", env={"BEAM_VIDEO_DIRS": f"{home}:{home}2"}).stdout)
        self.assertEqual([(v["folder"], v["path"]) for v in got], [
            ("~", f"{home}/in.mkv"), ("~/sub", f"{home}/sub/in.mkv"), (f"{home}2", f"{home}2/out.mkv")])

    def test_none(self):
        self.ok("videos", out="[]\n")
        (self.home.root / "Videos").mkdir()
        self.ok("videos", out="[]\n")

    def test_the_500_newest(self):
        for n in range(510):
            self.video(f"Videos/{n}.mkv", 1000 + n)
        got = json.loads(self.ok("videos", out=re.compile(r"\A\[\n")).stdout)
        self.assertEqual([v["name"] for v in got], [f"{n}.mkv" for n in range(509, 9, -1)])


class HandedBack(LGTestCase):
    """The status of a TV of a kind beam-core doesn't drive yet (DLNA) is the bash beam's,
    beam-core beside it or not, until the dispatch is all Go's (part A6)."""

    part = "dispatch"
    hands_back = True

    def test_the_bash_beam_does_it(self):
        self.config(OTHERS)
        self.home.stub("tv-screen", "echo '{}'")
        self.home.stub("dlna", "exit 1")   # box's off
        self.same_both_ways("-t", "box", "status", "--json")


if __name__ == "__main__":
    unittest.main()
