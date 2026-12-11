"""Real mode's restore, drilled on the simulators: never a real TV or speaker.

A RealTarget is pointed at the LG simulator and the Sonos simulator den, in a child process
of its own (the signal ends it, as it would a real run). It saves their state, a speaker
journey links the TV to den and changes the speaker, the TV's own volume is changed as a TV
journey would, and then a SIGTERM arrives mid-test. What's checked, from the simulators
just before the child's session ends: the TV and the speaker are each back as they were,
the TV's volume and mute went to the TV (not to the linked speaker), and the speaker was
put back last, at its saved volume and mute.
"""
import json
import os
import signal
import subprocess
import sys
import tempfile
import threading
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import e2e  # noqa: E402

TV_VOLUME = 12        # the LG simulator's, as reset
SPEAKER = e2e.SPEAKER_NAME


def child(out):
    """In the child: a RealTarget over this process's own simulators, then SIGTERM."""
    inst, sim = e2e.session()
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
    rt.save()

    def record():
        s, d, k = sim.sim.state(), den.state(), sim.speakers[e2e.OTHER_SPEAKER].state()
        with open(out, "w") as f:
            json.dump({"saved": rt.saved, "saved_speaker": rt.saved_speaker,
                       "tv": {"volume": s["volume"], "muted": s["muted"], "app": s["app"]},
                       "den": {"volume": d["volume"], "muted": d["muted"]},
                       "kitchen": {"volume": k["volume"], "muted": k["muted"]},
                       "config": inst.config.read_text()}, f)

    end = e2e.end_session

    def end_session():   # what on_signal calls once restore() is done: record, then end
        try:
            record()
        finally:
            end()
    e2e.end_session = end_session

    # a speaker journey, mid-way: the TV linked to den, which has been moved and muted
    rt.write_config(link=SPEAKER)
    for args in (("vol", rt.saved_speaker["volume"] + 2), ("mute",)):
        p = inst.run(*args, impl="bash")
        assert p.returncode == 0, (args, p.stderr)
    assert den.state()["volume"] == rt.saved_speaker["volume"] + 2 and den.state()["muted"], den.state()
    # and a TV journey before it left the TV's own volume elsewhere
    sim.sim.set(volume=45, muted=True)
    os.kill(os.getpid(), signal.SIGTERM)   # on_signal: restore, end the session, exit 143
    raise AssertionError("SIGTERM didn't end the run")


class RealRestoreDrill(unittest.TestCase):
    def test_a_signal_mid_speaker_journey_puts_back_the_tv_then_the_speaker(self):
        if e2e.REAL:
            self.skipTest("a drill on the simulators; in real mode it isn't run")
        with tempfile.TemporaryDirectory() as tmp:
            out = os.path.join(tmp, "after.json")
            env = {**os.environ, "BEAM_E2E_NETNS": ""}   # no second Wake-on-LAN listener beside the session's
            core = e2e.beam_core()
            if core:
                env["BEAM_CORE"] = str(core)
            p = subprocess.run([sys.executable, "-B", os.path.abspath(__file__), "--child", out], env=env,
                               capture_output=True, text=True, timeout=600, check=False)
            if p.returncode == 0 and "SKIP" in p.stdout:
                e2e.lg.skip_or_fail(p.stdout.strip())
            self.assertEqual(p.returncode, 128 + signal.SIGTERM, p.stdout + p.stderr)
            with open(out) as f:
                got = json.load(f)
        self.assertEqual(got["saved_speaker"], {"volume": e2e.SPEAKER_VOLUME[SPEAKER], "muted": False})
        self.assertEqual(got["saved"]["volume"], TV_VOLUME)
        self.assertEqual(got["den"], got["saved_speaker"], "the speaker isn't at its saved volume and mute")
        self.assertEqual(got["tv"], {"volume": TV_VOLUME, "muted": False, "app": got["saved"]["app"]},
                         "the TV's own volume and mute weren't put back")
        self.assertEqual(got["kitchen"], {"volume": e2e.SPEAKER_VOLUME[e2e.OTHER_SPEAKER], "muted": False})
        self.assertNotIn(" sonos=", got["config"], "the restore left the TV linked to the speaker")


if __name__ == "__main__":
    if sys.argv[1:2] == ["--child"]:
        try:
            child(sys.argv[2])
        except unittest.SkipTest as e:
            print(f"SKIP: {e}")
            sys.exit(0)
    else:
        unittest.main()
