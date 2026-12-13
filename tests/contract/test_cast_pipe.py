"""The Cast pipe helper's contract: the JSON-lines protocol `cast` (CastLink) drives a Google Cast
device through, so the Go helper (Go core phase 6, #101, part 4) can be held to it byte for byte.

  BEAM_IMPL=python (the default)  `uv run chromecast.py pipe <host>`, as cast runs it without
                                  beam-core beside it
  BEAM_IMPL=go                    `beam-core chromecast-pipe <host>`, as cast runs it with one

Where the two differ on purpose (docs/go-redesign.md), the test says what each does (GO). The
Caster tests run cast's own CastLink, which picks the helper.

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
import shutil
import subprocess
import sys
import time
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import cast_harness as cc  # noqa: E402
from cast_harness import GO, MODEL, NAME, NOWHERE, CastTestCase  # noqa: E402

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

    def test_without_a_model(self):
        self.sim.set(model="")
        p = self.start(ready=json.dumps({"ready": True, "name": NAME, "model": ""}))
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

    def test_values_of_the_wrong_kind(self):
        # In Python's words for them
        p = self.start()
        for cmd, args, want in (
                ("seek", {"t": "soon"}, "the Cast device didn't seek (could not convert string to float: 'soon')"),
                ("seek", {"t": [1]}, "the Cast device didn't seek (float() argument must be a string or a real number, "
                                     "not 'list')"),
                ("volume", {"level": "loud"}, "the Cast device didn't change its volume (invalid literal for int() "
                                              "with base 10: 'loud')"),
                ("volume", {"level": {"a": 1}}, "the Cast device didn't change its volume (int() argument must be a "
                                                "string, a bytes-like object or a real number, not 'dict')"),
                ("load", {"url": URL, "start": "soon"}, "bad request (could not convert string to float: 'soon')")):
            with self.subTest(cmd=cmd, args=args):
                self.reply(p, cmd, {"error": want}, **args)
        self.assertEqual(self.sim.state()["loads"], [])
        self.finish(p)

    def test_load_given_something_that_isnt_text(self):
        # Go's refuses it before anything reaches the device; Python's sent it on
        p = self.start()
        self.reply(p, "load", {"error": "bad request ('title' isn't text)"} if GO else {"ok": True}, url=URL, title=[5])
        self.assertEqual(len(self.sim.state()["loads"]), 0 if GO else 1)
        self.finish(p)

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

    def test_what_was_playing_before_it_connected(self):
        self.sim.set(playing={"url": FOREIGN_URL, "state": "PLAYING"})
        p = self.start()
        self.reply(p, "pause", {"ok": True})
        self.assertEqual(self.sim.state()["media"]["state"], "PAUSED")
        self.status(p, state="PAUSED_PLAYBACK", duration=600.0, content=FOREIGN_URL, **RECEIVER)
        self.reply(p, "stop", {"ok": True})
        self.assertIsNone(self.sim.state()["media"])
        self.finish(p)

    def test_status_starts_nothing(self):
        # Go's only asks; Python's had pychromecast open the media player on an idle device (#180)
        p = self.start()
        self.status(p, near=0)
        time.sleep(0.5)
        self.assertEqual(self.sim.state()["app"], "" if GO else "CC1AD845")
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


class NobodyReads(PipeCase):
    def test_stdout_closed(self):
        # cast went away. Go's ends quietly; Python's failed at its last flush (exit 120)
        p = self.home.pipe()
        self.addCleanup(self.close, p)
        self.assertEqual(p.stdout.readline(), READY + "\n")   # here: a thread reading it would hold it open
        p.stdout.close()
        p.stdin.write(json.dumps({"id": 1, "cmd": "volume"}) + "\n")
        p.stdin.flush()
        if not GO:   # it reads on until its input ends
            p.stdin.close()
        self.assertEqual(p.wait(30), 0 if GO else 120)


class Lost(PipeCase):
    """The connection to the device drops: it's made again, once; failing that, it's gone."""

    def state(self, p, want, timeout=20):
        """Asks for the status until its state is want."""
        got = []

        def there():
            got[:] = [json.loads(self.cmd(p, "status")[0])]
            return got[0]["state"] == want
        cc.wait_for(there, timeout, what=f"state {want}")
        return got[0]

    def test_connects_again(self):
        p = self.start()
        self.reply(p, "load", {"ok": True}, url=URL)
        self.reply(p, "pause", {"ok": True})
        self.sim.set(drop=True)
        cc.wait_for(lambda: self.sim.state()["connections"] == 1, what="a new connection")
        st = self.state(p, "PAUSED_PLAYBACK")
        self.assertEqual((st["connected"], st["content"], st["idle_reason"]), (True, URL, None))   # still ours
        self.reply(p, "play", {"ok": True})
        self.assertEqual(self.sim.state()["media"]["state"], "PLAYING")
        self.finish(p)

    def test_silent_then_back(self):
        # It takes connections and says nothing for a while (busy, or starting): once it speaks,
        # the helper has it again. 30 s of silence is a lost connection, and the 10 s after it
        # a first try that got no status
        p = self.start()
        self.reply(p, "load", {"ok": True}, url=URL)
        self.reply(p, "pause", {"ok": True})
        self.sim.set(silent=True)
        time.sleep(48)
        self.sim.set(silent=False)
        st = self.state(p, "PAUSED_PLAYBACK", timeout=30)
        self.assertEqual((st["connected"], st["content"]), (True, URL))
        self.reply(p, "play", {"ok": True})
        self.reply(p, "load", {"ok": True}, url=URL)
        self.finish(p)

    def test_gone(self):
        p = self.start()
        self.reply(p, "load", {"ok": True}, url=URL)
        self.sim.set(refuse=True)
        self.state(p, "?")
        time.sleep(1)
        line, n = self.cmd(p, "status")
        self.assertEqual(line, json.dumps({"id": n, "ok": True, "connected": False, **RECEIVER, "volume": 30,
                                           "muted": False, "name": NAME, "state": "?", "position": 0, "duration": 0,
                                           "idle_reason": None}) + "\n")
        self.reply(p, "volume", {"ok": True, "volume": 30, "muted": False})   # the last it knew
        lost = r"the connection to it was lost" if GO else r".*"   # pychromecast's words, if any
        for cmd, args, want in (("load", {"url": URL}, "the Cast device didn't take the video"),
                                ("volume", {"level": 5}, "the Cast device didn't change its volume"),
                                ("mute", {}, "the Cast device didn't mute"),
                                ("play", {}, "the Cast device didn't play")):
            with self.subTest(cmd=cmd):
                self.reply(p, cmd, re.compile(rf"\A{want} \({lost}\)\Z"), **args)
        # Nothing known to stop any more, as Python had it; Go's says it couldn't
        self.reply(p, "stop", {"error": f"the Cast device didn't stop ({lost})"} if GO else {"ok": True})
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

    def test_refused(self):
        # Go's says so; pychromecast took any answer as done
        self.sim.set(refuse_volume=True)
        p = self.start()
        why = "(the device refused it)"
        self.reply(p, "volume", {"error": f"the Cast device didn't change its volume {why}"} if GO else
                   {"ok": True, "volume": 30, "muted": False}, level=50)
        self.reply(p, "mute", {"error": f"the Cast device didn't mute {why}"} if GO else {"ok": True}, on=True)
        self.assertEqual((self.sim.state()["volume"], self.sim.state()["muted"]), (30, False))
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


class Caster(PipeCase):
    """cast's CastLink, from an installed cast: it runs the Go helper when beam-core is beside
    it, and chromecast.py through uv when it isn't (or with BEAM_NO_CORE=1)."""

    SCRIPT = """
import importlib.util, json, sys
from importlib.machinery import SourceFileLoader
loader = SourceFileLoader("cast", sys.argv[1])
cast = importlib.util.module_from_spec(importlib.util.spec_from_loader("cast", loader))
loader.exec_module(cast)
try:
    link = cast.CastLink(sys.argv[2])
except cast.CastError as e:
    sys.exit(f"CastError: {e}")
out = [link.name, link.model, link.call("load", url=sys.argv[3], title="A film"), link.call("pause"),
       link.call("status")["state"], link.soft("seek", t="soon")]
link.close()
print(json.dumps([*out, link.proc.returncode]))
"""

    def cast(self, host=None, **env):
        script = self.home.beam_path.parent / "cast"
        if not script.exists():
            shutil.copy2(cc.ROOT / ".local" / "bin" / "cast", script)
        return subprocess.run([sys.executable, "-B", "-c", self.SCRIPT, str(script), host or self.sim.host, URL],
                              capture_output=True, text=True, env={**self.home.env, **env}, cwd=self.home.root,
                              timeout=120, check=False)

    def works(self, go, **env):
        self.home.runs_log.unlink(missing_ok=True)
        self.sim.reset()
        p = self.cast(**env)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(json.loads(p.stdout), [NAME, MODEL, {"id": 1, "ok": True}, {"id": 2, "ok": True},
                                                "PAUSED_PLAYBACK", None, 0])
        self.assertEqual([media["media"]["contentId"] for media in self.sim.state()["loads"]], [URL])
        self.assertEqual(bool(self.home.chromecast_runs()), not go, "which helper ran")

    def test_the_helper_it_runs(self):
        self.works(go=GO)
        if GO:
            self.works(go=False, BEAM_NO_CORE="1")

    def test_a_device_that_isnt_there(self):
        p = self.cast(host=NOWHERE)
        self.assertEqual((p.returncode, p.stderr), (1, f"CastError: can't reach the Cast device at {NOWHERE}\n"))


if __name__ == "__main__":
    unittest.main()
