"""The MPRIS bridge's decisions (what to show, when to be on the bus). No D-Bus needed."""
import os
import pathlib
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
# Never read or migrate the real settings
_SANDBOX = tempfile.mkdtemp(prefix="beam-tests-")
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / ".local" / "share" / "beam"))

import mpris  # noqa: E402

TV_NETFLIX = {"reachable": True, "on": True, "app": "netflix", "name": "Living room", "volume": 20, "muted": False}


def casting(state="playing", **kw):
    cs = {"state": state, "index": 0, "title": "Movie", "src": "/v/My Movie.mkv", "position": 60, "duration": 5400,
          "queue": [{"src": "/v/My Movie.mkv"}, {"src": "/v/Next.mkv"}]}
    cs.update(kw)
    return cs


class ParseTvStatus(unittest.TestCase):
    def test_lg_on(self):
        tv = mpris.parse_tv_status("power:   Active\napp:     netflix\nvolume:  12 (muted)\n", 0)
        self.assertEqual(tv, {"reachable": True, "on": True, "app": "netflix", "name": "", "volume": 12, "muted": True})

    def test_quick_start_standby_answers_but_is_off(self):
        for power in ("Active Standby", "Suspend", "Screen Off"):
            self.assertFalse(mpris.parse_tv_status(f"power: {power}\napp: ?\n", 0)["on"], power)

    def test_unreachable(self):
        tv = mpris.parse_tv_status("", 1)
        self.assertFalse(tv["reachable"])
        self.assertFalse(tv["on"])
        self.assertIsNone(tv["volume"])

    def test_samsung_has_no_app(self):
        tv = mpris.parse_tv_status("tv:      Samsung Q80 QE55\npower:   on\nvolume:  8\n", 0)
        self.assertTrue(tv["on"])
        self.assertEqual(tv["name"], "Samsung Q80 QE55")
        self.assertEqual(tv["app"], "")


class Apps(unittest.TestCase):
    def test_pretty_names(self):
        self.assertEqual(mpris.pretty_app("youtube.leanback.v4"), "YouTube")
        self.assertEqual(mpris.pretty_app("com.webos.app.hdmi2"), "HDMI 2")
        self.assertEqual(mpris.pretty_app("com.example.coolStream"), "CoolStream")
        self.assertEqual(mpris.pretty_app("?"), "")

    def test_media_apps(self):
        self.assertTrue(mpris.is_media_app("netflix"))
        self.assertTrue(mpris.is_media_app(""))  # Samsung: unknown, the TV is on
        for app in ("com.webos.app.home", "com.webos.app.hdmi1", "com.limelight.webos", "com.webos.app.externalinput.av1"):
            self.assertFalse(mpris.is_media_app(app), app)


class Decide(unittest.TestCase):
    def test_nothing_to_control_means_off_the_bus(self):
        self.assertIsNone(mpris.decide({}, {}))
        self.assertIsNone(mpris.decide({"state": "idle"}, dict(TV_NETFLIX, on=False)))
        self.assertIsNone(mpris.decide({"state": "stopped"}, dict(TV_NETFLIX, app="com.limelight.webos")))

    def test_dlna_backend_is_cast_only(self):
        self.assertIsNone(mpris.decide({}, TV_NETFLIX, backend="dlna"))
        self.assertEqual(mpris.decide(casting(), {}, backend="dlna")["source"], "cast")

    def test_cast_wins_over_the_tv(self):
        view = mpris.decide(casting(), TV_NETFLIX)
        self.assertEqual(view["source"], "cast")
        self.assertEqual(view["status"], "Playing")
        self.assertEqual(view["title"], "Movie")
        self.assertEqual(view["artist"], "Living room")
        self.assertEqual(view["length"], 5400 * 1_000_000)
        self.assertEqual(view["position"], 60 * 1_000_000)
        self.assertEqual(view["url"], "file:///v/My%20Movie.mkv")
        self.assertTrue(view["can_seek"])
        self.assertTrue(view["can_next"])
        self.assertTrue(view["can_prev"])  # past 10s, previous restarts the video
        self.assertIsNone(view["volume"])

    def test_cast_states(self):
        self.assertEqual(mpris.decide(casting("paused"), {})["status"], "Paused")
        starting = mpris.decide(casting("starting", position=0, duration=0), {})
        self.assertEqual(starting["status"], "Playing")
        self.assertFalse(starting["can_seek"])
        last = mpris.decide(casting(index=1, src="https://example.com/x"), {})
        self.assertFalse(last["can_next"])
        self.assertEqual(last["url"], "https://example.com/x")
        self.assertEqual(last["track"], "/org/beam_tv/cast/1")

    def test_tv_view(self):
        view = mpris.decide({}, TV_NETFLIX, assumed="Paused")
        self.assertEqual(view["source"], "tv")
        self.assertEqual(view["status"], "Paused")
        self.assertEqual(view["title"], "Netflix")
        self.assertFalse(view["can_seek"])
        self.assertEqual(view["volume"], 0.2)

    def test_no_volume_with_sonos_or_unknown(self):
        self.assertIsNone(mpris.decide({}, TV_NETFLIX, sonos=True)["volume"])
        self.assertIsNone(mpris.decide({}, dict(TV_NETFLIX, volume=None))["volume"])

    def test_metadata(self):
        fields = {k: (sig, v) for k, sig, v in mpris.metadata_fields(mpris.decide(casting(), {}))}
        self.assertEqual(fields["mpris:length"], ("x", 5400 * 1_000_000))
        self.assertEqual(fields["xesam:artist"], ("as", ["TV"]))
        tv_fields = {k for k, _, _ in mpris.metadata_fields(mpris.decide({}, TV_NETFLIX))}
        self.assertNotIn("mpris:length", tv_fields)


class Commands(unittest.TestCase):
    def test_tv_play_pause_follows_what_it_assumes(self):
        self.assertEqual(mpris.tv_command("PlayPause", "Playing"), ("pause", "Paused"))
        self.assertEqual(mpris.tv_command("PlayPause", "Paused"), ("play", "Playing"))
        self.assertEqual(mpris.tv_command("Stop", "Playing"), ("stop", "Stopped"))
        self.assertEqual(mpris.tv_command("Next", "Paused"), ("ff", "Paused"))
        self.assertEqual(mpris.tv_command("Previous", "Playing"), ("rew", "Playing"))

    def test_cast(self):
        self.assertEqual(mpris.cast_command("PlayPause"), "toggle")
        self.assertEqual(mpris.cast_command("Play"), "resume")
        self.assertEqual(mpris.cast_command("Previous"), "prev")


class BackoffTest(unittest.TestCase):
    def test_doubles_to_the_cap_and_resets(self):
        b = mpris.Backoff(15, 120)
        self.assertEqual([b.next() for _ in range(6)], [15, 30, 60, 120, 120, 120])
        b.reset()
        self.assertEqual(b.next(), 15)


if __name__ == "__main__":
    unittest.main()
