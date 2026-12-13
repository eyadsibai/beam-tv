"""End-to-end speaker journeys through `beam`: a TV whose volume goes to a Sonos (see e2e.py).

The TV is linked to a speaker (`sonos=<name>` on its line). On the simulators that's den,
a simulated Sonos (tests/sim/sonos_sim.py) beside a second one, kitchen, for -s to pick;
the TV is the LG simulator. `beam vol` and `mute` must change the speaker and leave the TV
alone, and both simulators are checked for it. `beam status`, its --json and what the bar
makes of that are checked against the speaker's own state.

Every journey runs twice, as test_journeys.py's do. The Go beam does vol, mute and unmute
through a Sonos, and beam sonos's own commands (Go core phase 4, #99, part 2): the Go
journeys check it did (beam-core was run, and every change the speaker heard came from Go).
The rest it hands back to the bash beam (status with a speaker, beam sonos's soco-cli
commands), and the Go journeys check that too (the speaker heard from Beam's own sonos.py).

On a real TV with a real Sonos (BEAM_E2E_REAL=1, BEAM_E2E_HOST and BEAM_E2E_SPEAKER), only
volume +-2 (or set to its value +-2) and mute/unmute are done to the speaker; its volume
and mute are saved first and put back after each test and at the end. Journeys that would
do anything else (vol up/down step by 5; play, pause and stop; a refused action) skip.
"""
import json
import os
import re
import shutil
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import e2e  # noqa: E402
from e2e import REAL, wait_for  # noqa: E402

PLUGIN = e2e.ROOT / ".config" / "omarchy" / "plugins" / "eyad.beam"


def setUpModule():
    e2e.session()   # shared with test_journeys.py; ended (and a real TV and speaker put back) at exit


def bar_view(status):
    """What the bar shows for volume, from beam status --json, as its Service.qml works it out
    (see test_the_bar_reads_the_speakers_volume, which checks Service.qml still says so)."""
    sonos = status.get("speaker") or status.get("sonos") or {}
    tv = status["tv"]
    has_sonos = bool(sonos.get("host"))
    reported = sonos.get("volume") if has_sonos else tv.get("volume")
    return {"has_speaker": has_sonos,
            "brand": {"heos": "HEOS", "musiccast": "MusicCast"}.get(str(sonos.get("kind") or ""), "Sonos"),
            "reachable": sonos.get("reachable") is True if has_sonos else tv.get("on") is True,
            "muted": sonos.get("muted") is True if has_sonos else tv.get("muted") is True,
            "volume": 0 if reported is None else reported}


class SpeakerJourneys:
    impl = None

    @classmethod
    def setUpClass(cls):
        if not e2e.beam_core():   # the bash beam has it do an LG TV's part too
            if e2e.STRICT:
                raise AssertionError("the journeys need beam-core (Go, or BEAM_CORE=)")
            raise unittest.SkipTest("the journeys need beam-core: Go isn't installed (or set BEAM_CORE=)")
        cls.inst, cls.tv = e2e.session()
        if cls.tv.real and not cls.tv.speaker_name:
            raise unittest.SkipTest("real-Sonos mode is off: on a real TV the speaker journeys need "
                                    "BEAM_E2E_SPEAKER=<the Sonos's name in your config> too")
        if not cls.tv.real:
            cls.tv.start_speakers()   # these journeys' alone: where they can't start, only these skip
        cls.spk_name = cls.tv.speaker_name

    def setUp(self):
        self.real = self.tv.real
        self.tv.write_config(link=self.spk_name)
        if not self.real:
            self.tv.reset()
            self.sim = self.tv.sim
            self.den = self.tv.speakers[e2e.SPEAKER_NAME]
            self.kitchen = self.tv.speakers[e2e.OTHER_SPEAKER]
            shutil.rmtree(self.inst.state, ignore_errors=True)
        self.inst.core_log.unlink(missing_ok=True)
        self.inst.lgtv_log.unlink(missing_ok=True)
        self.tv_before = self.tv_sound()
        # Each cleanup on its own (an error in one doesn't skip the other); the last added runs
        # first: the TV unlinked, then (real mode) the TV and the speaker put back, then the
        # tripwire's check, which so sees what those ran too
        self.addCleanup(self.inst.assert_no_lgtv)
        if self.real:
            self.addCleanup(self.tv.restore_some)
        self.addCleanup(self.tv.write_config)

    # -- running beam --

    def beam(self, *args, **kw):
        kw.setdefault("impl", self.impl)
        return self.inst.run(*args, **kw)

    def ok(self, *args, **kw):
        p = self.beam(*args, **kw)
        self.assertEqual(p.returncode, 0, f"beam {' '.join(map(str, args))} ({self.impl}): {p.stdout!r} {p.stderr!r}")
        return p

    def status_json(self):
        p = self.ok("status", "--json")
        return json.loads(p.stdout)

    # -- what the speaker and the TV say --

    def spk(self, name=None):
        return self.tv.speaker_state(name or self.spk_name)

    def tv_sound(self):
        if self.real:
            st = self.tv.state()
            return {"volume": st["volume"], "muted": st["muted"]}
        s = self.tv.sim.state()
        # and beam status, as a real TV's state() reads it: the harness's own look, which
        # mustn't show up as a run of beam-core in core_runs() (handed_back checks those)
        st = self.inst.status()
        self.assertEqual((st["volume"], st["muted"]), (s["volume"], s["muted"]))
        return {"volume": s["volume"], "muted": s["muted"]}

    def tv_untouched(self):
        """The TV's own volume and mute are as they were, and beam never ran lgtv for them."""
        self.assertEqual(self.tv_sound(), self.tv_before)
        self.assertEqual([r for r in self.inst.lgtv_runs() if r.split()[:1] in (["vol"], ["mute"], ["unmute"])], [])

    def near(self, v):
        """A level 2 from v (up, unless that's past 100): the most a real speaker is moved."""
        return v + 2 if v <= 98 else v - 2

    GO_AGENT = "Go-http-client"   # the Go driver's user agent, Go's own

    def changed_by_go(self, *args):
        """With beam-core beside beam: it was run for `beam <args>`, and made its changes: every
        change (Set...) the simulated speakers heard came from the Go driver. Without it:
        beam-core only read the LG TV (the bash beam's status asks it for the TV's half, which
        is nowhere else), and every change came from Beam's own sonos.py. Reads aren't
        checked here: these journeys also read through `beam status`, which is still the bash
        beam's (test_beam_sonos_commands_of_its_own checks a read of the Go driver's own)."""
        runs = self.inst.core_runs()
        if self.impl == "go":
            self.assertIn(" ".join(["beam", *map(str, args)]), runs)
        else:
            self.assertEqual([r for r in runs if r != "tv status"], [])
        if not self.real:
            self.changes_by(self.GO_AGENT if self.impl == "go" else "Python-urllib")

    def changes_by(self, agent):
        """Every Set action the simulated speakers heard came from agent."""
        for s in self.tv.speakers.values():
            agents = {a["agent"].split("/")[0] for a in s.state()["actions"] if a["action"].startswith("Set")}
            self.assertLessEqual(agents, {agent}, s.name)

    def handed_back(self, *args):
        """With beam-core beside beam: it was run for `beam <args>`, and (not having that with
        a speaker yet) handed it to the bash beam. With BEAM_NO_CORE=1 it was never run for the
        command, only to read the LG TV for it (beam-core tv status)."""
        runs = self.inst.core_runs()
        if self.impl == "go":
            self.assertIn(" ".join(["beam", *map(str, args)]), runs)
        else:
            self.assertEqual([r for r in runs if r != "tv status"], [])
        if not self.real:
            self.by_sonos_py()

    def by_sonos_py(self, *speakers):
        """Every action the simulated speakers heard came from Beam's own sonos.py (Python's
        urllib), not from Go or soco-cli."""
        for s in speakers or self.tv.speakers.values():
            agents = {a["agent"].split("/")[0] for a in s.state()["actions"]}
            self.assertLessEqual(agents, {"Python-urllib"}, s.name)

    def wait_spk(self, what, name=None, **want):
        return wait_for(lambda: all(self.spk(name).get(k) == v for k, v in want.items()) and self.spk(name),
                        what=what)

    def sim_only(self, why):
        if self.real:
            self.skipTest(f"not on a real speaker: {why}")

    def simulator_only_from_here(self, why):
        """On a real speaker, the rest of the test is skipped (and reported as a skipped
        subtest): True, so the test returns."""
        if self.real:
            with self.subTest("the simulator-only part"):
                self.skipTest(f"not on a real speaker: {why}")
        return self.real

    # ---------- beam vol, mute and unmute go to the speaker ----------

    def test_vol_up_down_and_set_go_to_the_speaker(self):
        self.sim_only("vol up and down move a Sonos by 5, more than the 2 these tests may on a real one")
        self.ok("vol", "up")
        self.assertEqual(self.spk(), {"volume": 30, "muted": False})
        self.ok("vol", "down")
        self.assertEqual(self.spk()["volume"], 25)
        self.ok("vol", 42)
        self.assertEqual(self.spk()["volume"], 42)
        self.ok("volume", 43)
        self.assertEqual(self.spk()["volume"], 43)
        self.assertEqual(self.ok("vol").stdout, "43\n")
        acts = [(a["action"], a["args"].get("Adjustment") or a["args"].get("DesiredVolume"))
                for a in self.den.state()["actions"] if a["action"].startswith("Set")]
        self.assertEqual(acts, [("SetRelativeVolume", "5"), ("SetRelativeVolume", "-5"), ("SetVolume", "42"),
                                ("SetVolume", "43")])
        self.assertEqual(self.spk(e2e.OTHER_SPEAKER)["volume"], 40)
        self.tv_untouched()
        self.changed_by_go("vol", "up")
        self.changed_by_go("vol", 42)
        # held to 0-100, as the speaker holds it
        self.ok("vol", 100)
        self.ok("vol", "up")
        self.assertEqual(self.spk()["volume"], 100)

    def test_vol_set_goes_to_the_speaker(self):
        v0 = self.spk()["volume"]
        v = self.near(v0)
        self.ok("vol", v)
        self.wait_spk(f"the speaker at {v}", volume=v)
        self.assertEqual(self.ok("vol").stdout, f"{v}\n")
        self.ok("vol", v0)
        self.wait_spk(f"the speaker back at {v0}", volume=v0)
        self.tv_untouched()
        self.changed_by_go("vol", v)

    def test_mute_and_unmute_go_to_the_speaker(self):
        m0 = self.spk()["muted"]
        self.ok("mute")
        self.wait_spk("the speaker muted", muted=True)
        self.assertEqual(self.ok("sonos", "mute").stdout, "on\n")
        self.ok("unmute")
        self.wait_spk("the speaker unmuted", muted=False)
        self.assertEqual(self.ok("sonos", "mute").stdout, "off\n")
        if m0:
            self.ok("mute")
        self.tv_untouched()
        self.changed_by_go("mute")
        self.changed_by_go("unmute")
        self.changed_by_go("sonos", "mute")

    # ---------- -s / --speaker picks one ----------

    def test_s_picks_the_speaker(self):
        if self.real:
            return self.one_speaker_by_name()
        den, kitchen = e2e.SPEAKER_NAME, e2e.OTHER_SPEAKER

        def vols():
            return [self.spk(den)["volume"], self.spk(kitchen)["volume"]]
        self.ok("-s", kitchen, "vol", 20)
        self.assertEqual(vols(), [25, 20])
        self.ok("--speaker", kitchen, "vol", 21)
        self.assertEqual(vols(), [25, 21])
        self.ok("--speaker=kitchen", "vol", 22)
        self.assertEqual(vols(), [25, 22])
        self.ok("--sonos", kitchen, "vol", 23)          # its old name
        self.assertEqual(vols(), [25, 23])
        self.ok("-s", "kit", "vol", 24)                  # the start of its name
        self.assertEqual(vols(), [25, 24])
        self.ok("vol", 26, env={"BEAM_SPEAKER": kitchen})
        self.assertEqual(vols(), [25, 26])
        self.ok("vol", 27, env={"BEAM_SONOS": kitchen})
        self.assertEqual(vols(), [25, 27])
        self.ok("-s", kitchen, "mute")
        self.assertEqual([self.spk(den)["muted"], self.spk(kitchen)["muted"]], [False, True])
        self.assertEqual(self.ok("-s", kitchen, "vol").stdout, "27\n")
        self.ok("-s", kitchen, "unmute")
        self.assertFalse(self.spk(kitchen)["muted"])
        self.ok("vol", 30)                               # and without -s, the TV's own speaker again
        self.assertEqual(vols(), [30, 27])
        self.tv_untouched()
        self.changed_by_go("-s", kitchen, "vol", 20)
        self.changed_by_go("vol", 26)
        # -s with a TV that has no speaker linked: still the one picked; without it, the TV
        self.tv.write_config()
        self.ok("-s", den, "vol", 31)
        self.assertEqual(vols(), [31, 27])
        self.tv_untouched()
        self.ok("vol", 15)
        wait_for(lambda: self.sim.state()["volume"] == 15, what="the TV's own volume")
        self.assertEqual(vols(), [31, 27])
        # a speaker that isn't there, and one -s must pick for beam sonos
        p = self.beam("-s", "attic", "vol", 20)
        self.assertEqual(p.returncode, 2, p.stderr)
        self.assertIn("no speaker called 'attic'", p.stderr)
        p = self.beam("sonos", "volume")
        self.assertEqual(p.returncode, 1, p.stderr)
        self.assertIn("which speaker? beam -s <name> ... (den, kitchen)", p.stderr)
        self.assertEqual(vols(), [31, 27])

    def one_speaker_by_name(self):
        """On a real Sonos (one speaker): -s, --speaker= and BEAM_SPEAKER, with the TV linked
        and with it not, each moving the speaker 2 at most."""
        name = self.spk_name
        v0 = self.spk()["volume"]
        v = self.near(v0)
        for args, env in ((("-s", name, "vol", v), None), ((f"--speaker={name}", "vol", v0), None),
                          (("vol", v), {"BEAM_SPEAKER": name})):
            with self.subTest(args=args, env=env):
                self.ok(*args, env=env)
                self.wait_spk(f"volume {args[-1]}", volume=args[-1])
        self.tv.write_config()   # the TV's own volume, and the speaker only with -s
        self.ok("-s", name, "vol", v0)
        self.wait_spk(f"volume {v0}", volume=v0)
        p = self.beam("-s", "no-such-speaker", "vol", v)
        self.assertEqual(p.returncode, 2, p.stderr)
        self.assertIn("no speaker called 'no-such-speaker'", p.stderr)
        self.tv_untouched()
        self.changed_by_go("-s", name, "vol", v)

    # ---------- beam sonos ----------

    def test_beam_sonos_commands_of_its_own(self):
        """volume, relative_volume, mute and playback: Beam's own, the Go driver's (sonos.py's without beam-core)."""
        if not self.real:   # what setUp's own look (beam status, handed back) asked isn't this test's
            self.den.set(clear=True)
        v0, m0 = self.spk()["volume"], self.spk()["muted"]
        self.assertEqual(self.ok("sonos", "volume").stdout, f"{v0}\n")
        v = self.near(v0)
        self.ok("sonos", "relative_volume", v - v0)
        self.wait_spk(f"volume {v}", volume=v)
        self.ok("sonos", "relative_volume", f"{v0 - v:+d}")
        self.wait_spk(f"volume {v0}", volume=v0)
        self.ok("sonos", "volume", v)
        self.wait_spk(f"volume {v}", volume=v)
        self.assertEqual(self.ok("sonos", "volume").stdout, f"{v}\n")
        self.ok("sonos", "volume", v0)
        self.assertEqual(self.ok("sonos", "mute").stdout, "on\n" if m0 else "off\n")
        self.ok("sonos", "mute", "off" if m0 else "on")
        self.wait_spk("mute changed", muted=not m0)
        self.ok("sonos", "mute", "on" if m0 else "off")
        self.wait_spk("mute back", muted=m0)
        p = self.ok("sonos", "playback")
        self.assertIn(p.stdout.strip(), ("PLAYING", "PAUSED_PLAYBACK", "STOPPED", "TRANSITIONING"))
        if not self.real:
            self.assertEqual(p.stdout, "PLAYING\n")
            # what asked it: the Go driver (the harness's own looks, through beam status and
            # sonos.py, come later or ask other things)
            agents = {a["agent"].split("/")[0] for a in self.den.state()["actions"] if a["action"] == "GetTransportInfo"}
            self.assertEqual(agents, {self.GO_AGENT if self.impl == "go" else "Python-urllib"})
        # what it refuses, before it reaches the speaker
        for args, err in ((("sonos",), "usage: beam sonos volume [N]"), (("sonos", "volume", "-5"), "usage: volume [0-100]"),
                          (("sonos", "relative_volume", "x"), "usage: relative_volume <+/-N>"),
                          (("sonos", "mute", "maybe"), "usage: sonos.py HOST mute")):
            with self.subTest(args=args):
                p = self.beam(*args)
                self.assertNotEqual(p.returncode, 0)
                self.assertIn(err, p.stderr)
        self.assertEqual(self.spk(), {"volume": v0, "muted": m0})
        self.tv_untouched()
        self.changed_by_go("sonos", "relative_volume", v - v0)
        self.changed_by_go("sonos", "volume", v)

    def test_beam_sonos_other_commands_through_soco_cli(self):
        self.sim_only("play, pause and stop change what the speaker plays")
        if not e2e.soco_cli():
            e2e.lg.skip_or_fail(f"the commands beam sonos hands to soco-cli need uv to fetch {e2e.SOCO_CLI}")
        self.ok("sonos", "pause")
        self.assertEqual(self.den.state()["playback"], "PAUSED_PLAYBACK")
        self.assertEqual(self.ok("sonos", "state").stdout, "PAUSED_PLAYBACK\n")
        self.assertEqual(self.ok("sonos", "playback").stdout, "PAUSED_PLAYBACK\n")   # sonos.py's, the same
        self.ok("sonos", "play")
        self.assertEqual(self.den.state()["playback"], "PLAYING")
        self.ok("sonos", "stop")
        self.assertEqual(self.den.state()["playback"], "STOPPED")
        self.assertIn("Beam test tone", self.ok("sonos", "track").stdout)
        # the speaker refuses: soco-cli's error reaches the user, and beam fails
        p = self.beam("sonos", "pause")
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn("UPnP Error 701", p.stderr)
        # -s picks the speaker soco-cli is given too
        self.ok("-s", e2e.OTHER_SPEAKER, "sonos", "pause")
        self.assertEqual([self.den.state()["playback"], self.kitchen.state()["playback"]], ["STOPPED", "PAUSED_PLAYBACK"])
        agents = {a["agent"].split("/")[0] for a in self.den.state()["actions"]
                  if a["action"] in ("Play", "Pause", "Stop", "GetPositionInfo")}
        self.assertEqual(agents, {"python-requests"})   # SoCo's
        self.assertEqual(self.den.state()["unknown"], [])
        # soco-cli's commands: beam-core hands them back to the bash beam (without it, never asked)
        runs = self.inst.core_runs()
        self.assertEqual("beam sonos pause" in runs, self.impl == "go", runs)
        self.tv_untouched()
        # without soco-cli, beam says what to install
        bare = self.inst.root / "tools-without-soco-cli"
        if not bare.exists():
            bare.mkdir()
            for tool in self.inst.tools.iterdir():
                if tool.name != "sonos":
                    (bare / tool.name).symlink_to(tool.resolve() if tool.is_symlink() else tool)
        p = self.beam("sonos", "play", env={"PATH": f"{self.inst.bin_dir}{os.pathsep}{bare}"})
        self.assertEqual(p.returncode, 1)
        self.assertIn("beam sonos knows volume, relative_volume, mute and playback; for 'play', install soco-cli",
                      p.stderr)
        self.assertEqual(self.den.state()["playback"], "STOPPED")

    # ---------- beam status, and the bar ----------

    def test_status_reports_the_speaker(self):
        spk = self.spk()
        tv = self.tv_sound()
        play = "PLAYING" if not self.real else None
        p = self.ok("status")
        m = re.search(r"^sonos: +volume (\d+)(, muted)?, (\S+)$", p.stdout, re.M)
        self.assertTrue(m, p.stdout)
        self.assertEqual((int(m[1]), bool(m[2])), (spk["volume"], spk["muted"]))
        if play:
            self.assertEqual(m[3], play)
        if tv["volume"] is not None:
            self.assertRegex(p.stdout, rf"(?m)^volume: +{tv['volume']}\b")   # the TV's own, still
        st = self.status_json()
        want = {"id": self.spk_name, "kind": "sonos", "host": self.tv.speaker["host"] if self.real else self.den.host,
                "reachable": True, "volume": spk["volume"], "muted": spk["muted"]}
        self.assertEqual({k: st["speaker"][k] for k in want}, want)
        if play:
            self.assertEqual(st["speaker"]["playback"], play)
        self.assertEqual(st["sonos"], st["speaker"])   # for what read "sonos" before other speakers came
        self.assertEqual((st["tv"]["volume"], st["tv"]["muted"]), (tv["volume"], tv["muted"]))
        self.assertEqual([t["speaker"] for t in st["tvs"] if t["current"]], [self.spk_name])
        self.assertEqual([s["id"] for s in st["speakers"] if s["current"]], [self.spk_name])
        self.handed_back("status", "--json")
        self.handed_back("status")
        if self.simulator_only_from_here("a muted speaker, and one that doesn't answer, are set on the simulator"):
            return
        # muted, the line says so
        self.den.set(muted=True)
        self.assertIn("sonos:   volume 25, muted, PLAYING\n", self.ok("status").stdout)
        self.assertIs(self.status_json()["speaker"]["muted"], True)
        # a speaker that doesn't answer: status still works (the bar runs it), and says so
        self.den.set(errors={"GetVolume": 501, "GetMute": 501, "GetTransportInfo": 501})
        self.assertIn("sonos:   volume ?, ?\n", self.ok("status").stdout)
        sp = self.status_json()["speaker"]
        self.assertEqual((sp["reachable"], sp["volume"], sp["playback"]), (False, None, ""))
        self.assertTrue(self.status_json()["tv"]["reachable"])

    def test_the_bar_reads_the_speakers_volume(self):
        """The bar (Service.qml) shows the speaker's volume and mute when the TV has one, and
        its slider and mute button run beam vol N and beam mute/unmute."""
        qml = (PLUGIN / "Service.qml").read_text()
        for line in ("sonos = parsed.speaker || parsed.sonos || {}",
                     "readonly property bool hasSonos: !!sonos.host",
                     "readonly property bool muted: hasSonos ? sonosMuted : tv.muted === true",
                     "readonly property var _reportedVolume: hasSonos ? sonos.volume : tv.volume",
                     "readonly property bool volumeReachable: hasSonos ? sonosReachable : tvOn",
                     'onTriggered: root.runVolume(["vol", String(root._volume)])',
                     'runVolume([muted ? "mute" : "unmute"])'):
            self.assertIn(line, qml, "Service.qml no longer reads the volume as bar_view() does: update both")
        self.assertIn('command: ["beam", "status", "--json"]', qml.replace("'", '"'))
        remote = (PLUGIN / "RemoteWindow.qml").read_text()
        self.assertIn("win.svc.volume", remote)   # the remote shows the bar's (the Service's) volume

        spk = self.spk()
        view = bar_view(self.status_json())
        self.assertEqual(view, {"has_speaker": True, "brand": "Sonos", "reachable": True,
                                "muted": spk["muted"], "volume": spk["volume"]})
        # the slider: beam vol N, to the speaker
        v = self.near(spk["volume"])
        self.ok("vol", str(v))
        self.assertEqual(bar_view(self.status_json())["volume"], v)
        # the mute button: beam mute, then beam unmute (or the other way round)
        first, then = ("unmute", "mute") if spk["muted"] else ("mute", "unmute")
        self.ok(first)
        self.assertEqual(bar_view(self.status_json())["muted"], first == "mute")
        self.ok(then)
        self.assertEqual(bar_view(self.status_json())["muted"], spk["muted"])
        self.ok("vol", str(spk["volume"]))
        self.tv_untouched()
        self.changed_by_go("vol", str(v))
        if self.simulator_only_from_here("no speaker linked, and one that doesn't answer, are the simulator's"):
            return
        # without a speaker linked, the bar shows the TV's own volume
        self.tv.write_config()
        view = bar_view(self.status_json())
        self.assertEqual((view["has_speaker"], view["volume"], view["muted"]), (False, 12, False))
        # and a linked speaker that doesn't answer: the bar says it's not found, not the TV's volume
        self.tv.write_config(link=self.spk_name)
        self.den.set(errors={"GetVolume": 501, "GetMute": 501, "GetTransportInfo": 501})
        view = bar_view(self.status_json())
        self.assertEqual((view["has_speaker"], view["reachable"], view["volume"]), (True, False, 0))


class RealSonos(unittest.TestCase):
    def test_real_sonos_mode(self):
        """Says, in every run, whether the speaker journeys went to a real Sonos."""
        if not (REAL and e2e.REAL_SPEAKER):
            self.skipTest("real-Sonos mode is off: it runs only with BEAM_E2E_REAL=1, BEAM_E2E_HOST=<the TV's "
                          "address> and BEAM_E2E_SPEAKER=<the Sonos's name in your config> (never in CI); "
                          "these runs used the Sonos simulator")
        inst, tv = e2e.session()
        self.assertEqual(tv.speaker_name, e2e.REAL_SPEAKER)


class GoSpeakerJourneys(SpeakerJourneys, unittest.TestCase):
    """beam with beam-core beside it: with a speaker, the Go beam hands the command back."""
    impl = "go"


class BashSpeakerJourneys(SpeakerJourneys, unittest.TestCase):
    """beam with BEAM_NO_CORE=1: the bash beam and Beam's own sonos.py alone."""
    impl = "bash"


if __name__ == "__main__":
    unittest.main()
