"""The Cast pipe helper's contract: the JSON-lines protocol `cast` (CastLink) drives a Google Cast
device through, so the Go helper (Go core phase 6, #101, part 4) can be held to it byte for byte.

  BEAM_IMPL=python (the default)  `uv run chromecast.py pipe <host>`, as cast runs it today
  BEAM_IMPL=go                    `beam-core chromecast-pipe <host>`; until it exists
                                  (cast_harness.CAST_PIPE) these tests skip

In: one JSON object a line, {"id": N, "cmd": ...}. Out: {"ready": true, "name", "model"} once
connected (or {"ready": false, "error"} and exit 1), then one reply a line, in order, as
Python's json.dumps writes them (", " and ": "), and exit 0 when stdin closes.

A reply's position moves with the clock, so status replies are checked by their keys in order
and their values, the position to within a margin; everything else is byte for byte. The
simulator plays the device (tests/sim/cast_sim.py); the media URLs point nowhere, as only the
device would fetch them. The log test loads a URL holding a token with DEBUG lines on, and
checks neither the token, the subtitle URL nor a YouTube video id reaches beam.log or stderr.
"""
import json
import os
import re
import subprocess
import sys
import time
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import cast_harness as cc  # noqa: E402
from cast_harness import MODEL, NAME, NOWHERE, CastTestCase  # noqa: E402

TOKEN = "Tk9tdXN0TmV2ZXJMZWFr"
URL = f"http://192.0.2.5:8080/media/{TOKEN}/film.mp4?token={TOKEN}"
SUBS = f"http://192.0.2.5:8080/subs/{TOKEN}.vtt"
VIDEO = "Zz9VideoId1"
FOREIGN_URL = "http://192.0.2.99/someone-else.mp4"   # what the simulator's other sender loads
READY = json.dumps({"ready": True, "name": NAME, "model": MODEL})
# The keys of a status reply, in order
STATUS_KEYS = ["id", "ok", "connected", "app", "app_id", "volume", "muted", "name", "state", "position", "duration",
               "idle_reason", "content", "other_app"]
LOUNGE_DOWN = re.compile(r"\Athe YouTube app didn't take the video \(.+\)\Z", re.S)
RECEIVER = {"app": "Default Media Receiver", "app_id": "CC1AD845"}


class PipeCase(CastTestCase):
    needs = "pipe"

    def start(self, host=None, env=None, ready=READY):
        """The helper, connected: its first line is `ready` (a str: exactly that)."""
        p = self.home.pipe(host=host, env=env)
        self.addCleanup(self.close, p)
        p.lines = cc.Lines(p.stdout)
        first = p.lines.next(60)
        if ready is not None:
            self.assertEqual(first, ready + "\n")
        p.first = first
        p.next_id = 1
        return p

    def close(self, p):
        try:
            p.stdin.close()
        except OSError:
            pass
        try:
            p.wait(20)
        except subprocess.TimeoutExpired:
            pass
        cc.harness.stop_group(p)   # (waits for it)
        p.stdout.close()
        p.err_file.close()

    def send(self, p, line, timeout=30):
        """Writes one line and returns the reply line, as text (newline included)."""
        p.stdin.write(line + "\n")
        p.stdin.flush()
        reply = p.lines.next(timeout)
        self.assertIsNotNone(reply, f"no reply to {line!r}")
        return reply

    def cmd(self, p, cmd, **args):
        """Sends {"id": <next>, "cmd": cmd, **args}; returns (the reply line, its id)."""
        n = p.next_id
        p.next_id += 1
        return self.send(p, json.dumps({"id": n, "cmd": cmd, **args})), n

    def reply(self, p, cmd, want, **args):
        """The reply to cmd is exactly {"id": n, **want}, as json.dumps writes it; or, want a
        pattern, {"id": n, "error": <matching it>}."""
        line, n = self.cmd(p, cmd, **args)
        if hasattr(want, "pattern"):   # an error carrying a library's words: by its shape
            self.assertEqual(list(json.loads(line)), ["id", "error"])
            self.assertEqual(json.loads(line)["id"], n)
            self.assertRegex(json.loads(line)["error"], want, f"{cmd} {args}")
        else:
            self.assertEqual(line, json.dumps({"id": n, **want}) + "\n", f"{cmd} {args}")

    def status(self, p, near=None, **want):
        """A status reply: its keys in order, and the values in want (position: within 1.5 s of near)."""
        line, n = self.cmd(p, "status")
        self.assertEqual(line, json.dumps(json.loads(line)) + "\n", "json.dumps's own spacing")
        got = json.loads(line)
        self.assertEqual(list(got), STATUS_KEYS)
        full = {"id": n, "ok": True, "connected": True, "app": "", "app_id": "", "volume": 30, "muted": False,
                "name": NAME, "state": "STOPPED", "duration": 0, "idle_reason": None, "content": "",
                "other_app": False, **want}
        pos = got.pop("position")
        self.assertEqual(got, full)
        if near is not None:
            self.assertAlmostEqual(pos, near, delta=1.5)
        return {**got, "position": pos}

    def finish(self, p, code=0):
        p.stdin.close()
        self.assertEqual(p.wait(30), code)
        self.assertIsNone(p.lines.next(5))   # nothing after the last reply
        p.err_file.seek(0)
        return p.err_file.read()


class Ready(PipeCase):
    def test_ready(self):
        p = self.start()
        self.assertEqual(self.finish(p), b"")
        self.assertEqual(self.sim.state()["connections"], 0)

    def test_without_eureka(self):
        self.sim.set(no_eureka=True)
        p = self.start(ready=json.dumps({"ready": True, "name": "", "model": ""}))
        self.finish(p)

    def test_not_reachable(self):
        for host, setup in ((None, {"refuse": True}), (NOWHERE, {})):
            with self.subTest(host=host):
                self.sim.reset()
                if setup:
                    self.sim.set(**setup)
                p = self.start(host=host, ready=None)
                want = json.dumps({"ready": False, "error": f"can't reach the Cast device at {host or self.sim.host}"})
                self.assertEqual(p.first, want + "\n")
                self.assertEqual(p.wait(30), 1)
                self.assertIsNone(p.lines.next(5))

    def test_silent(self):
        self.sim.set(silent=True)
        p = self.start(ready=None)
        self.assertEqual(p.first, json.dumps({"ready": False,
                                              "error": f"can't reach the Cast device at {self.sim.host}"}) + "\n")
        self.assertEqual(p.wait(30), 1)

    def test_eof_with_nothing_sent(self):
        p = self.start()
        self.assertEqual(self.finish(p), b"")


class Requests(PipeCase):
    def test_bad_lines(self):
        p = self.start()
        for line, want in (("not json", {"error": "bad request"}), ("[1]", {"error": "bad request"}),
                           ('"status"', {"error": "bad request"}), ("{", {"error": "bad request"})):
            with self.subTest(line=line):
                self.assertEqual(self.send(p, line), json.dumps(want) + "\n")
        for req, want in (({"id": 7, "cmd": "bogus"}, {"id": 7, "error": "unknown command 'bogus'"}),
                          ({"id": 8}, {"id": 8, "error": "unknown command None"}),
                          ({"cmd": "bogus"}, {"id": None, "error": "unknown command 'bogus'"}),
                          ({"id": "x", "cmd": "seek"}, {"id": "x", "error": "bad request ('t')"}),
                          ({"id": 9, "cmd": "youtube"}, {"id": 9, "error": "bad request ('video')"}),
                          ({"id": 10, "cmd": "load"}, {"id": 10, "error": "bad request ('url')"})):
            with self.subTest(req=req):
                self.assertEqual(self.send(p, json.dumps(req)), json.dumps(want) + "\n")
        self.status(p)   # it lives on
        self.assertEqual(self.finish(p), b"")

    def test_blank_lines_are_skipped(self):
        p = self.start()
        p.stdin.write("\n  \n")
        self.reply(p, "volume", {"ok": True, "volume": 30, "muted": False})
        self.finish(p)


class Load(PipeCase):
    def test_load(self):
        p = self.start()
        self.status(p, near=0)
        self.reply(p, "load", {"ok": True}, url=URL, mime="video/webm", title="A film", subs=SUBS, start=30)
        st = self.sim.state()
        self.assertEqual(st["app"], "CC1AD845")
        self.assertEqual(st["loads"], [{
            "media": {"contentId": URL, "streamType": "BUFFERED", "contentType": "video/webm",
                      "metadata": {"title": "A film", "metadataType": 0},
                      "tracks": [{"trackId": 1, "trackContentId": SUBS, "language": "en", "subtype": "SUBTITLES",
                                  "type": "TEXT", "trackContentType": "text/vtt", "name": "en - 1 Subtitle"}],
                      "textTrackStyle": {"backgroundColor": "#FFFFFF00", "edgeType": "OUTLINE",
                                         "edgeColor": "#000000FF"}},
            "currentTime": 30.0, "autoplay": True, "activeTrackIds": [1]}])
        self.status(p, near=30, state="PLAYING", duration=600.0, content=URL, **RECEIVER)
        self.finish(p)

    def test_the_defaults(self):
        # No mime: video/mp4; no title: none; no start or subtitles: neither sent
        p = self.start()
        self.reply(p, "load", {"ok": True}, url=URL)
        self.assertEqual(self.sim.state()["loads"], [{
            "media": {"contentId": URL, "streamType": "BUFFERED", "contentType": "video/mp4", "metadata": {}},
            "currentTime": None, "autoplay": True, "activeTrackIds": None}])
        self.finish(p)

    def test_live(self):
        p = self.start()
        self.reply(p, "load", {"ok": True}, url=URL, live=True)
        self.assertEqual(self.sim.state()["loads"][0]["media"]["streamType"], "LIVE")
        self.finish(p)

    def test_only_http(self):
        p = self.start()
        for url in ("https://192.0.2.5/a.mp4", "file:///tmp/a.mp4", 5):
            with self.subTest(url=url):
                self.reply(p, "load", {"error": "only http:// links from this machine are sent"}, url=url)
        self.assertEqual(self.sim.state()["loads"], [])
        self.finish(p)

    def test_refused(self):
        self.sim.set(refuse_load=True)
        p = self.start()
        self.reply(p, "load", {"error": "the Cast device refused the video (LOAD_FAILED)"}, url=URL)
        # Its receiver is ours, with no session yet
        self.status(p, state="TRANSITIONING", **RECEIVER)
        self.finish(p)

    def test_a_second_load_replaces_the_first(self):
        p = self.start()
        self.reply(p, "load", {"ok": True}, url=URL)
        other = URL.replace("film", "other")
        self.reply(p, "load", {"ok": True}, url=other)
        self.assertEqual(self.sim.types("receiver").count("LAUNCH"), 1)
        self.status(p, near=0, state="PLAYING", duration=600.0, content=other, **RECEIVER)
        self.finish(p)


class States(PipeCase):
    def loaded(self, **args):
        p = self.start()
        self.reply(p, "load", {"ok": True}, url=URL, **args)
        return p

    def test_pause_play_seek_stop(self):
        p = self.loaded()
        self.reply(p, "pause", {"ok": True})
        self.status(p, state="PAUSED_PLAYBACK", duration=600.0, content=URL, **RECEIVER)
        self.reply(p, "seek", {"ok": True}, t=100)
        self.assertAlmostEqual(self.sim.state()["media"]["position"], 100, delta=1.5)
        self.assertEqual(self.sim.state()["media"]["state"], "PLAYING")   # SEEK resumes playing
        self.reply(p, "pause", {"ok": True})
        self.reply(p, "play", {"ok": True})
        self.assertEqual(self.sim.state()["media"]["state"], "PLAYING")
        self.reply(p, "seek", {"ok": True}, t=-20)
        self.assertLess(self.sim.state()["media"]["position"], 1.5)   # before the start: the start
        self.reply(p, "stop", {"ok": True})
        self.assertIsNone(self.sim.state()["media"])
        self.status(p, state="STOPPED", idle_reason="CANCELLED", duration=600.0, content=URL, **RECEIVER)
        self.assertEqual([t for t in self.sim.types("media") if t != "GET_STATUS"],
                         ["LOAD", "PAUSE", "SEEK", "PAUSE", "PLAY", "SEEK", "STOP"])
        self.finish(p)

    def test_finished(self):
        self.sim.set(duration=4, speed=20)
        p = self.loaded()
        cc.wait_for(lambda: self.sim.state()["media"] is None, what="the video to finish")
        self.status(p, state="STOPPED", idle_reason="FINISHED", duration=4.0, content=URL, **RECEIVER)
        self.finish(p)

    def test_stop_with_nothing_playing(self):
        # A silent success, once it has asked (and waited 3 s for a session)
        p = self.start()
        self.reply(p, "stop", {"ok": True})
        self.assertNotIn("STOP", self.sim.types("media"))
        self.finish(p)

    def test_play_with_nothing_playing(self):
        # Today: pychromecast's words, after 3 s waiting for a session
        p = self.start()
        self.reply(p, "play", {"error": "the Cast device didn't play (Failed to execute play.)"})
        self.finish(p)

    def test_another_sender_loads(self):
        p = self.loaded()
        self.sim.set(foreign="load")
        time.sleep(0.5)   # the device's MEDIA_STATUS comes unasked
        self.status(p, state="STOPPED", duration=600.0, content=FOREIGN_URL, other_app=True, **RECEIVER)
        self.finish(p)

    def test_another_app_takes_over(self):
        p = self.loaded()
        self.sim.set(foreign="app")
        time.sleep(0.5)   # the device's RECEIVER_STATUS comes unasked
        self.status(p, state="STOPPED", app="Netflix", app_id="CA5E8412", other_app=True)
        self.finish(p)

    def test_the_backdrop_isnt_another_app(self):
        p = self.loaded()
        self.sim.set(app="E8C28D3C")
        time.sleep(0.5)
        self.status(p, state="STOPPED", app="Backdrop", app_id="E8C28D3C")
        self.finish(p)


class Sound(PipeCase):
    def test_volume_and_mute(self):
        p = self.start()
        self.reply(p, "volume", {"ok": True, "volume": 30, "muted": False})
        for level, want in ((55, 55), (0, 0), (150, 100), (-5, 0), (5.9, 5), ("40", 40)):
            with self.subTest(level=level):
                self.reply(p, "volume", {"ok": True, "volume": want, "muted": False}, level=level)
                self.assertEqual(self.sim.state()["volume"], want)
        self.reply(p, "mute", {"ok": True}, on=True)
        self.assertTrue(self.sim.state()["muted"])
        self.reply(p, "volume", {"ok": True, "volume": 40, "muted": True})
        self.reply(p, "mute", {"ok": True}, on=False)
        self.assertFalse(self.sim.state()["muted"])
        self.reply(p, "mute", {"ok": True})   # no "on": mute
        self.assertTrue(self.sim.state()["muted"])
        self.status(p, volume=40, muted=True)
        self.finish(p)

    def test_a_bad_level(self):
        p = self.start()
        # Today: the device is blamed, with Python's words for the level
        for level in ("loud", [1]):
            with self.subTest(level=level):
                self.reply(p, "volume", re.compile(r"\Athe Cast device didn't change its volume \(.+\)\Z"),
                           level=level)
        self.assertNotIn("SET_VOLUME", self.sim.types("receiver"))
        self.finish(p)


class YouTube(PipeCase):
    def test_youtube(self):
        p = self.start()
        line, n = self.cmd(p, "youtube", video=VIDEO)
        got = json.loads(line)
        self.assertEqual(list(got), ["id", "error"])
        self.assertEqual(got["id"], n)
        # The lounge (YouTube's servers) is behind a proxy that isn't there: requests' words follow
        self.assertRegex(got["error"], LOUNGE_DOWN)
        st = self.sim.state()
        self.assertEqual(st["app"], "233637DE")
        self.assertEqual(st["screen_ids"], ["sim-screen-1"])
        # Not ours yet (it didn't take the video): no state of its own
        self.status(p, state="STOPPED", app="YouTube", app_id="233637DE")
        self.finish(p)


class Log(PipeCase):
    def test_no_token_video_or_subtitles_in_the_log(self):
        env = {"BEAM_LOG_DEBUG": "1"}
        p = self.start(env=env)
        self.reply(p, "load", {"ok": True}, url=URL, subs=SUBS, title="A film")
        self.cmd(p, "youtube", video=VIDEO)
        self.status(p, app="YouTube", app_id="233637DE", other_app=True)
        err = self.finish(p)
        log = self.home.log()
        self.assertIn("chromecast", log)   # DEBUG lines were on, and written
        for secret in (TOKEN, VIDEO, SUBS, "192.0.2.5"):
            with self.subTest(secret=secret):
                self.assertNotIn(secret, log)
                self.assertNotIn(secret.encode(), err)


if __name__ == "__main__":
    unittest.main()
