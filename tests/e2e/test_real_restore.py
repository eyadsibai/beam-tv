"""Real mode's restore, drilled on the simulators: never a real TV or speaker.

A RealTarget is pointed at the LG simulator and the Sonos simulator den, in a child process
of its own (a signal ends it, as it would a real run). It saves their state, a speaker
journey links the TV to den and changes the speaker, the TV's own volume is changed as a TV
journey would, and then the journey ends badly: a SIGTERM or a SIGINT mid-test, or the test
failing (its cleanups then put things back, as test_speaker_journeys.py's do). What's
checked, from the simulators once that's done: the TV and the speaker are each back as they
were, the TV's volume and mute went to the TV (not to the linked speaker), and the last
things the speaker was told were SetVolume and SetMute, to its saved volume and mute. And
with a TV that's off, nothing runs (waking it would reach a soundbar over HDMI-CEC).
"""
import io
import json
import os
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import e2e  # noqa: E402

TV_VOLUME = 12        # the LG simulator's, as reset
TOUCH = 77            # what the drills' TV restore leaves den at, if the speaker isn't put back after it
IN_FLIGHT = 7         # above den's saved volume: what a beam run cut short by the signal would set
SPEAKER = e2e.SPEAKER_NAME


def child(out, how):
    """In the child: a RealTarget over this process's own simulators, then `how` (sigterm,
    sigint, fail, or inflight: a SIGTERM with a beam run still going) mid speaker journey."""
    assert not e2e.REAL, "a drill on the simulators only"
    inst, sim = e2e.session()
    sim.start_speakers()
    sim.reset()
    den = sim.speakers[SPEAKER]

    rt = e2e.RealTarget.__new__(e2e.RealTarget)
    rt.host, rt.second, rt.saved, rt.saved_speaker, rt.restored = sim.host, None, None, None, False
    rt.lock = threading.Lock()
    rt.inst = inst
    rt.info = {"name": e2e.TV_NAME, "host": sim.host, "mac": "", "files": [], "speaker": None}
    rt.speaker = {"name": SPEAKER, "host": den.host}
    rt.speaker_name = SPEAKER
    rt.cast_port_free = False
    rt.write_config()
    if how == "off":   # with a real speaker the TV is never woken (HDMI-CEC): nothing runs
        sim.sim.set(power="off")
        try:
            rt.save()
        except RuntimeError as e:
            sets = [a["action"] for a in den.state()["actions"] if a["action"].startswith("Set")]
            print(f"REFUSED {sim.sim.state()['power']} {sets}: {e}")
            sys.exit(3)
        raise AssertionError("save() went on with the TV off")
    rt.save()

    # "The speaker last", made visible: the TV's restore here ends with a step that reaches den,
    # so unless the speaker is put back after it, den is left at TOUCH
    def touching(orig):
        def touched():
            try:
                orig()
            finally:
                p = inst.run("-s", SPEAKER, "vol", TOUCH, impl="bash")
                assert p.returncode == 0, p.stderr
        return touched
    for name in ("restore_tv", "restore_some_tv"):
        setattr(rt, name, touching(getattr(rt, name)))
    in_flight = {}

    def record():
        if in_flight:   # time for what the cut-short run would have done to land, if it still could
            time.sleep(6)
            try:
                os.killpg(in_flight["pgid"], 0)
                in_flight["group_alive"] = True
            except ProcessLookupError:
                in_flight["group_alive"] = False
        s, d, k = sim.sim.state(), den.state(), sim.speakers[e2e.OTHER_SPEAKER].state()
        sets = [(a["action"], a["args"].get("DesiredVolume") or a["args"].get("DesiredMute") or a["args"].get("Adjustment"))
                for a in d["actions"] if a["action"].startswith("Set")]
        with open(out, "w") as f:
            json.dump({"saved": rt.saved, "saved_speaker": rt.saved_speaker,
                       "tv": {"volume": s["volume"], "muted": s["muted"], "app": s["app"]},
                       "den": {"volume": d["volume"], "muted": d["muted"]}, "den_sets": sets,
                       "kitchen": {"volume": k["volume"], "muted": k["muted"]},
                       "config": inst.config.read_text(), "in_flight": in_flight}, f)

    end = e2e.end_session

    def end_session():   # what on_signal calls once restore() is done: record, then end
        try:
            record()
        finally:
            end()
    e2e.end_session = end_session

    def mid_journey():
        """A speaker journey, mid-way: the TV linked to den, which has been moved and muted;
        and a TV journey before it left the TV's own volume elsewhere."""
        rt.write_config(link=SPEAKER)
        for args in (("vol", rt.saved_speaker["volume"] + 2), ("mute",)):
            p = inst.run(*args, impl="bash")
            assert p.returncode == 0, (args, p.stderr)
        assert den.state()["volume"] == rt.saved_speaker["volume"] + 2 and den.state()["muted"], den.state()
        sim.sim.set(volume=45, muted=True)

    if how == "fail":
        class Journey(unittest.TestCase):
            def test_it(self):
                # test_speaker_journeys.py's cleanups (the last added runs first)
                self.addCleanup(rt.restore_some)
                self.addCleanup(rt.write_config)
                mid_journey()
                self.fail("a speaker journey that fails mid-way")
        result = unittest.TextTestRunner(stream=io.StringIO()).run(
            unittest.defaultTestLoader.loadTestsFromTestCase(Journey))
        assert len(result.failures) == 1 and not result.errors, (result.failures, result.errors)
        record()
        e2e.end_session = end   # the run's end as usual: restore() (all put back already), then the session
        rt.stop()
        return
    mid_journey()
    if how == "inflight":
        # a journey's beam vol, its beam-core speaker slow to start (BEAM_CORE_BIN, a wrapper
        # that waits 4 s before that, and only it): still going when the signal comes, past the
        # point where beam chose the speaker, and it must never reach den
        mark = inst.root / "slow-speaker-started"
        slow = inst.root / "slow-core"
        slow.write_text(f'#!/bin/sh\ncase "$1" in speaker) touch "{mark}"; sleep 4 ;; esac\n'
                        f'exec "{inst.bin_dir / "beam-core"}" "$@"\n')
        slow.chmod(0o755)
        proc = inst.popen("vol", rt.saved_speaker["volume"] + IN_FLIGHT, impl="bash", env={"BEAM_CORE_BIN": str(slow)},
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        e2e.wait_for(mark.exists, timeout=20, what="the slow beam run to start")
        in_flight["pgid"] = proc.pid
    sig = {"sigterm": signal.SIGTERM, "sigint": signal.SIGINT, "inflight": signal.SIGTERM}[how]
    os.kill(os.getpid(), sig)   # on_signal: restore, end the session, exit 128 + sig
    raise AssertionError(f"{how} didn't end the run")


class RealRestoreDrill(unittest.TestCase):
    def test_sigterm_mid_speaker_journey(self):
        self.drill("sigterm", 128 + signal.SIGTERM)

    def test_sigint_mid_speaker_journey(self):
        self.drill("sigint", 128 + signal.SIGINT)

    def test_sigterm_with_a_beam_run_in_flight(self):
        got = self.drill("inflight", 128 + signal.SIGTERM)
        self.assertIs(got["in_flight"]["group_alive"], False, "the cut-short run's process group outlived the restore")
        late = str(got["saved_speaker"]["volume"] + IN_FLIGHT)
        self.assertNotIn(["SetVolume", late], got["den_sets"], "the cut-short run reached the speaker")

    def test_a_speaker_journey_that_fails(self):
        self.drill("fail", 0)

    def test_a_tv_thats_off_is_refused(self):
        p = self.child("off")
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertIn("REFUSED off []: real-Sonos mode stopped before any test: the TV is off", p.stdout)
        self.assertIn("HDMI-CEC", p.stdout)

    def child(self, how, out=os.devnull):
        if e2e.REAL:
            self.skipTest("a drill on the simulators; in real mode it isn't run")
        env = {**os.environ, "BEAM_E2E_NETNS": ""}   # no second Wake-on-LAN listener beside the session's
        core = e2e.beam_core()
        if core:
            env["BEAM_CORE"] = str(core)
        p = subprocess.run([sys.executable, "-B", os.path.abspath(__file__), "--child", out, how], env=env,
                           capture_output=True, text=True, timeout=600, check=False)
        if p.returncode == 0 and "SKIP" in p.stdout:
            e2e.lg.skip_or_fail(p.stdout.strip())
        return p

    def drill(self, how, status):
        with tempfile.TemporaryDirectory() as tmp:
            out = os.path.join(tmp, "after.json")
            p = self.child(how, out)
            self.assertEqual(p.returncode, status, p.stdout + p.stderr)
            with open(out) as f:
                got = json.load(f)
        self.assertEqual(got["saved_speaker"], {"volume": e2e.SPEAKER_VOLUME[SPEAKER], "muted": False})
        self.assertEqual(got["saved"]["volume"], TV_VOLUME)
        self.assertIn(["SetVolume", str(TOUCH)], got["den_sets"], "the drill's TV restore didn't reach the speaker")
        self.assertEqual(got["den"], got["saved_speaker"], "the speaker isn't at its saved volume and mute")
        saved = got["saved_speaker"]
        self.assertEqual(got["den_sets"][-2:], [["SetVolume", str(saved["volume"])],
                                                ["SetMute", "1" if saved["muted"] else "0"]],
                         f"the speaker wasn't put back last: {got['den_sets']}")
        self.assertEqual(got["tv"], {"volume": TV_VOLUME, "muted": False, "app": got["saved"]["app"]},
                         "the TV's own volume and mute weren't put back")
        self.assertEqual(got["kitchen"], {"volume": e2e.SPEAKER_VOLUME[e2e.OTHER_SPEAKER], "muted": False})
        self.assertNotIn(" sonos=", got["config"], "the restore left the TV linked to the speaker")
        return got


if __name__ == "__main__":
    if sys.argv[1:2] == ["--child"]:
        try:
            child(sys.argv[2], sys.argv[3])
        except unittest.SkipTest as e:
            print(f"SKIP: {e}")
            sys.exit(0)
    else:
        unittest.main()
