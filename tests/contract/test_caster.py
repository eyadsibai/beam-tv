"""Contract tests for the caster's service (#215, part C1): what `beam cast` and `cast` say, the
queue and the player on a TV, positions, the background service and its control socket, and a
broadcast to several TVs. How a video is prepared and served is in test_caster_media.py. See
caster_harness.py for what's real here and what stands in."""
import json
import os
import pathlib
import re
import shutil
import signal
import socket
import stat
import subprocess
import sys
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import cast_harness as gcast  # noqa: E402
import caster_harness as ch  # noqa: E402
import harness  # noqa: E402
from caster_harness import IDLE, OFF, CasterTestCase, alive, wait_for  # noqa: E402

USAGE = "usage: cast {} <file|dir|url>...  (or --stdin: one a line on stdin)"
TO_USAGE = "--to takes the TVs' names, with commas between them: --to living,bedroom"
AVI = {"format": {"duration": "600.0", "format_name": "avi"},
       "streams": [{"index": 0, "codec_type": "video", "codec_name": "mpeg4", "pix_fmt": "yuv420p", "width": 640,
                    "height": 480}, {"index": 1, "codec_type": "audio", "codec_name": "mp3"}]}
OUT_OF_DATE = ("cast: the background service is out of date ({}); it restarts at the next `cast play` or `cast add`\n")


class Words(CasterTestCase):
    """What the command says before any service is asked."""

    def tearDown(self):
        self.assertFalse(self.home.sock.exists(), "a command that can't work started the service")

    def test_help(self):
        text = self.ok("--help", out=ANYTHING).stdout
        for word in ("play", "add", "--folder", "--stdin", "--to", "seek", "status", "watch", "quit"):
            self.assertIn(word, text)
        for args in ((), ("-h",), ("help",)):
            self.ok(*args, out=text)
        if ch.GO:
            self.assertIn("(`status`, `stop`, `quit`, `videos` and `thumbs` start none)", " ".join(text.split()))

    def test_what_starts_no_service(self):
        if not ch.GO:
            self.skipTest("cast started its service for any command")
        self.ok("stop", out="nothing is playing\n")
        self.ok("status", out="nothing queued\n")
        self.ok("quit")

    def test_words_it_doesnt_know(self):
        self.fails("dance", err="unknown command 'dance'; see: cast --help")
        self.fails("play", "--loud", "x.mp4", err="unknown option --loud")
        self.fails("add", "--zz", "--aa", err="unknown option --aa")
        for args in (("seek",), ("seek", "1", "2"), ("jump",), ("remove",), ("move", "1")):
            self.fails(*args, err="usage: see cast --help")
        self.fails("play", err=USAGE.format("play"))
        self.fails("add", "--folder", err=USAGE.format("add"))
        self.fails("play", "--stdin", input="\n\n", err="nothing came on stdin")

    def test_things_that_arent_there(self):
        empty = self.home.videos / "empty"
        empty.mkdir()
        (empty / ".hidden.mp4").write_text("x")
        (empty / "notes.txt").write_text("x")
        self.fails("play", "gone.mp4", err="no such file: gone.mp4")
        self.fails("play", str(empty), err=f"no videos in {empty}")
        # A line from stdin is never quoted back: it may hold a token
        good = self.home.video("a.mp4")
        self.fails("play", "--stdin", input=f"{good}\n/secret/gone.mp4\n", err="no such file: line 2 of stdin")
        self.fails("add", good, "--stdin", input=f"{empty}\n", err="no videos in line 1 of stdin")

    def test_a_tv_with_no_address(self):
        good = self.home.video("a.mp4")
        self.fails("play", good, env={"BEAM_TV": "attic"},
                   err="can't find the address of the TV 'attic'; is it on? (`beam tvs` lists them)")

    def test_broadcast_words(self):
        a, b = self.home.video("a.mp4"), self.home.video("b.mp4")
        self.home.tvs(("living", f"dlna {self.tv.host}"), ("desk", "cec"))
        self.fails("play", a, "--to", err=TO_USAGE)
        self.fails("play", "--to", "--all", a, err=TO_USAGE)
        self.fails("play", "--to", " , ", a, err=TO_USAGE)
        self.fails("play", "--to=living", "--all", a, err="--to or --all, not both")
        self.fails("add", "--to", "living", a,
                   err="a broadcast plays one video now; use: cast play <file|link> --to A,B (or --all)")
        self.fails("play", "--all", a, b, err="a broadcast plays one video at a time")
        skipping = "skipping desk: it's controlled over HDMI-CEC, which can't take a video\ncast: "
        self.fails("play", "--to", "desk", a, err=skipping + "none of those TVs can take a video")
        self.home.tvs()
        self.fails("play", "--all", a, err="no TVs are set up yet; run: beam setup")

    def test_status_and_quit_start_nothing(self):
        p = self.ok("status", "--json", out=ANYTHING)
        self.assertEqual(json.loads(p.stdout), IDLE)
        self.ok("status", out="nothing queued\n")
        self.ok("quit")


class Any:
    def __eq__(self, other):
        return True

    def __hash__(self):
        return 0


ANYTHING = Any()


class ThroughBeam(CasterTestCase):
    """beam cast: a file or one of the caster's own words."""

    def setUp(self):
        super().setUp()
        if not shutil.which("jq"):
            ch.lg.skip_or_fail("beam needs jq")

    def test_a_file_then_its_commands(self):
        film = self.home.video("a film.mp4")
        self.clock_stands()
        self.ok(film, tool="beam-cast")
        self.until(state="playing", title="a film.mp4")
        self.ok("pause", tool="beam-cast")
        self.until(state="paused")
        self.ok("add", self.home.video("b.mp4"), tool="beam-cast")
        self.ok("status", tool="beam-cast", out="paused  0:00 / 10:00\n▶  1. a film.mp4\n   2. b.mp4\n")

    def test_a_command_wins_over_a_file_of_its_name(self):
        (self.home.root / "next").write_text("not a video")
        self.addCleanup((self.home.root / "next").unlink)
        self.ok("next", tool="beam-cast")
        self.assertEqual(self.status()["queue"], [])
        self.ok("./next", tool="beam-cast")
        self.until(state="playing", title="next")

    def test_a_tv_over_hdmi_cec_cant_take_a_video(self):
        film = self.home.video("a film.mp4")
        self.home.tvs(("desk", "cec"), ("living", f"dlna {self.tv.host}"))
        p = self.cast(film, tool="beam-cast")
        self.assertEqual((p.returncode, p.stdout, p.stderr),
                         (1, "", "beam: desk is controlled over HDMI-CEC, which can't cast; cast to another TV: "
                                 "beam -t <tv> cast ...\n"))
        self.assertFalse(self.home.sock.exists())


class Player(CasterTestCase):
    """One video on one TV."""

    def test_a_file_plays_as_it_is(self):
        film = self.home.video("a film.mp4")
        self.clock_stands()
        st = self.play(film)
        self.assertEqual(st, {
            "state": "playing", "message": "", "index": 0, "title": "a film.mp4", "src": film, "kind": "file",
            "position": 0, "duration": 600, "mode": "direct", "subtitles": False, "resumed_from": 0, "via": "dlna",
            "queue": [{"title": "a film.mp4", "src": film, "kind": "file", "duration": 600}]})
        self.assertEqual(self.actions(), ["Stop", "SetAVTransportURI", "Play"])
        self.assertRegex(self.tv.state()["uri"],
                         rf"^http://127\.0\.0\.1:{self.home.port}/file/[\w-]{{16}}/a%20film\.mp4$")
        fetch = wait_for(lambda: [f for f in self.tv.state()["fetches"] if f["done"]], "the TV to fetch the video")[0]
        self.assertEqual((fetch["status"], fetch["bytes"]), (206, os.path.getsize(film)))
        self.ok("status", out="playing  0:00 / 10:00\n▶  1. a film.mp4\n")

    def test_pause_resume_toggle_stop(self):
        film = self.home.video("a.mp4")
        self.play(film)
        for word, state, told in (("pause", "paused", "Pause"), ("pause", "paused", None), ("resume", "playing", "Play"),
                                  ("resume", "playing", None), ("toggle", "paused", "Pause"),
                                  ("toggle", "playing", "Play"), ("stop", "stopped", "Stop"), ("pause", "stopped", None)):
            with self.subTest(word, state=state, told=told):
                before = len(self.actions())
                self.ok(word)
                self.assertEqual(self.status()["state"], state)
                if told:   # (Play isn't waited for: an LG answers it when its player has opened)
                    wait_for(lambda n=before: len(self.actions()) > n, f"the TV to be told {told}")
                self.assertEqual(self.actions()[before:], [told] if told else [])
        # Stopped, resume plays it again from the queue
        self.ok("resume")
        self.until(state="playing")

    def test_seek(self):
        self.play(self.home.video("a.mp4"))

        def seek(to, at):
            self.ok("seek", to)
            here, tv = self.status()["position"], self.tv.state()["position"]
            self.assertIn(here, range(at, at + 20), to)
            self.assertIn(tv, range(at, at + 20), to)
        seek("100", 100)
        seek("+30", 130)
        seek("-100", 30)
        seek("-500", 0)
        seek("0:02:30", 150)
        seek("9:59:59", 597)   # never past the end
        for words in ("later", "1:30"):   # (minutes and seconds alone aren't a time here: 0:01:30 is)
            self.fails("seek", words, err=f"can't read '{words}' as a time")
        self.ok("stop")
        told = self.actions()
        self.ok("seek", "10")   # nothing plays: nothing to do
        self.assertEqual(self.actions(), told)

    def test_a_tv_that_refuses_the_video(self):
        self.tv.set({"refuse": True})
        self.ok("play", self.home.video("a.mp4"), self.home.video("b.mp4"))
        self.until(state="error", message="The TV refused the video", index=0)
        self.ok("status", out="error  (The TV refused the video)\n▶  1. a.mp4\n   2. b.mp4\n")
        self.tv.set({"refuse": False})
        self.ok("next")   # the next one is tried
        self.until(state="playing", title="b.mp4")

    def test_paused_and_resumed_with_the_tvs_own_remote(self):
        self.play(self.home.video("a.mp4"))
        self.tv.avt.soap("Pause", "")
        self.until(state="paused")
        self.tv.avt.soap("Play", "")
        self.until(state="playing")

    def test_stopped_with_the_tvs_own_remote(self):
        film = self.home.video("a.mp4")
        self.play(film, self.home.video("b.mp4"))
        self.ok("seek", "200")
        self.ends()
        self.until(state="stopped", message="Stopped on the TV", index=0)   # the next one doesn't start
        self.assertIn(self.home.saved("positions.json")[film]["pos"], range(200, 230))

    def test_the_end_of_a_video_starts_the_next(self):
        a, b = self.home.video("a.mp4"), self.home.video("b.mp4")
        self.play(a, b)
        self.ok("seek", "595")
        self.ends()
        self.until(state="playing", index=1, title="b.mp4")
        self.ok("seek", "595")
        self.ends()
        self.until(state="idle", message="Finished", index=1)
        self.assertEqual(self.home.saved("positions.json"), {})   # both seen to the end

    def test_the_end_of_a_converted_video(self):
        # Its length isn't known to the TV, nor here: what was sent has all been played
        video = {**AVI, "format": {"format_name": "avi"}}
        a, b = self.home.video("a.avi", probe=video), self.home.video("b.mp4")
        st = self.play(a, b)
        self.assertEqual((st["mode"], st["duration"]), ("stream", 0))
        wait_for(lambda: [f for f in self.tv.state()["fetches"] if f["done"]], "the TV to have the stream")
        self.ends()
        self.until(state="playing", title="b.mp4")

    def test_a_converted_video_seeks_by_starting_over(self):
        self.play(self.home.video("a.avi", probe=AVI), mode="stream")
        wait_for(lambda: self.home.tool_runs("ffmpeg"), "the first conversion")
        first = self.tv.state()["uri"]
        self.ok("seek", "100")
        st = self.until(state="playing", position=lambda p: p >= 100)
        self.assertIn(st["position"], range(100, 130))
        second = self.tv.state()["uri"]
        path = re.compile(rf"^http://127\.0\.0\.1:{self.home.port}/stream/([\w-]{{16}})/video\.mkv\?t=(\d+)&n=\d+$")
        self.assertRegex(first, path)
        self.assertRegex(second, path)
        self.assertEqual((path.match(first)[2], path.match(second)[2]), ("0", "100"))
        self.assertNotEqual(path.match(first)[1], path.match(second)[1])
        self.assertNotIn("Seek", self.actions())
        wait_for(lambda: len(self.home.tool_runs("ffmpeg")) > 1, "the second conversion")
        runs = [r["args"] for r in self.home.tool_runs("ffmpeg")]
        self.assertNotIn("-ss", runs[0])
        self.assertEqual(runs[1][runs[1].index("-ss") + 1], "100.0")

    def test_a_newer_play_wins(self):
        self.home.set_plan(hold=["ffprobe"])
        a, b = self.home.video("a.mp4"), self.home.video("b.mp4")
        self.ok("play", a)
        wait_for((self.home.tools_dir / "held-ffprobe").exists, "the first video to be looked at")
        self.until(state="preparing")
        self.ok("play", b)
        wait_for(lambda: len(self.home.tool_runs("ffprobe")) == 2, "the second to be looked at too")
        (self.home.tools_dir / "go-ffprobe").touch()
        self.until(state="playing", title="b.mp4")
        self.assertEqual(self.actions().count("SetAVTransportURI"), 1)
        self.assertTrue(self.tv.state()["uri"].endswith("/b.mp4"))

    def test_stop_while_it_gets_ready(self):
        self.home.set_plan(hold=["ffprobe"])
        self.ok("play", self.home.video("a.mp4"))
        wait_for((self.home.tools_dir / "held-ffprobe").exists, "the video to be looked at")
        self.ok("stop")
        (self.home.tools_dir / "go-ffprobe").touch()
        self.until(state="stopped")
        self.ok("play", self.home.video("b.mp4"))   # (and by then the first has come to its end)
        self.until(state="playing", title="b.mp4")
        self.assertEqual(self.actions().count("SetAVTransportURI"), 1)

    def test_a_tv_thats_off_is_woken(self):
        self.tv.set({"power": "off"})
        self.ok("play", self.home.video("a.mp4"))
        wait_for(lambda: "living|wait-tv 45" in self.home.beam_runs(), "the TV to be woken")
        self.assertEqual(self.home.beam_runs(), ["living|tv on", "living|wait-tv 45"])
        self.tv.set({"power": "on"})
        self.until(state="playing")

    def test_a_tv_thats_off_and_stays_off(self):
        self.home.tvs(("living", f"dlna {OFF}"))
        self.ok("play", self.home.video("a.mp4"))
        st = self.until(state="error")
        self.assertEqual(st["message"], f"{OFF} didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n"
                                        "probably dropping the reply. Fix it once with:  beam firewall")
        self.assertEqual(self.home.beam_runs(), ["living|tv on", "living|wait-tv 45"])

    def test_a_file_thats_gone(self):
        a = self.home.video("a.mp4")
        self.ok("play", self.home.video("b.mp4"), a)
        self.until(state="playing")
        os.unlink(a)
        self.ok("next")
        self.until(state="error", message=f"file is gone: {a}")

    def test_a_file_ffprobe_cant_read(self):
        self.ok("play", self.home.video("holiday.mp4", probe={"fails": "holiday.mp4: Invalid data found"}))
        self.until(state="error", message="can't read holiday.mp4: holiday.mp4: Invalid data found")
        self.assertIn("error (file, 1 of 1): can't read the file", self.home.beam_text())
        self.assertNotIn("holiday", self.home.beam_text())


class Queue(CasterTestCase):
    """Several videos."""

    def titles(self):
        return [i["title"] for i in self.status()["queue"]]

    def three(self):
        return [self.home.video(n) for n in ("a.mp4", "b.mp4", "c.mp4")]

    def test_a_folder_in_its_order(self):
        for n in ("ep 10.mkv", "ep 2.mp4", "Ep 1.webm", ".hidden.mp4", "notes.txt", "ep 3.MOV"):
            self.home.video(f"show/{n}")
        (self.home.videos / "show" / "extras.mkv").mkdir()
        in_order = ["Ep 1.webm", "ep 2.mp4", "ep 3.MOV", "ep 10.mkv"]
        show = self.home.videos / "show"
        self.play(str(show), index=0)
        self.assertEqual(self.titles(), in_order)
        # One of its files, and the rest of the folder: it starts at that file
        self.play("--folder", str(show / "ep 3.MOV"), index=2, title="ep 3.MOV")
        self.assertEqual(self.titles(), in_order)
        self.play(str(show / "ep 3.MOV"), index=0)
        self.assertEqual(self.titles(), ["ep 3.MOV"])

    def test_add(self):
        a, b, c = self.three()
        self.ok("add", a)   # nothing plays: it plays
        self.until(state="playing", title="a.mp4")
        self.ok("add", b)   # something does: it waits
        self.assertEqual((self.status()["title"], self.titles()), ("a.mp4", ["a.mp4", "b.mp4"]))
        self.ok("stop")
        self.ok("add", "--stdin", input=f"{c}\n")   # stopped: what's added plays, the rest stays
        self.until(state="playing", title="c.mp4", index=2)
        self.assertEqual(self.titles(), ["a.mp4", "b.mp4", "c.mp4"])
        self.assertEqual(self.actions().count("SetAVTransportURI"), 2)

    def test_next_prev_jump(self):
        self.clock_stands()   # further than ten seconds, prev goes to the video's own start
        self.play(*self.three())
        for args, title in ((("next",), "b.mp4"), (("next",), "c.mp4"), (("next",), "c.mp4"), (("prev",), "b.mp4"),
                            (("jump", "1"), "a.mp4"), (("prev",), "a.mp4"), (("jump", "3"), "c.mp4"),
                            (("jump", "4"), "c.mp4"), (("jump", "0"), "c.mp4")):
            with self.subTest(args):
                self.ok(*args)
                self.until(state="playing", title=title)
        self.assertEqual(self.actions().count("SetAVTransportURI"), 6)   # a step to nowhere restarts nothing
        self.fails("jump", "two", err="can't read 'two' as a video's number; cast status lists them" if ch.GO
                   else "invalid literal for int() with base 10: 'two'")

    def test_prev_goes_to_the_start_first(self):
        self.clock_stands()
        self.play(*self.three())
        self.ok("next")
        self.until(state="playing", index=1)
        self.ok("seek", "100")
        self.ok("prev")
        self.assertLess(self.status()["position"], 20)
        self.assertEqual(self.status()["index"], 1)
        self.ok("prev")
        self.until(state="playing", index=0)

    def test_remove_and_move(self):
        self.play(*self.three())
        self.ok("move", "1", "3")   # what plays goes on, wherever it is
        self.assertEqual((self.titles(), self.status()["index"]), (["b.mp4", "c.mp4", "a.mp4"], 2))
        self.ok("remove", "1")
        self.assertEqual((self.titles(), self.status()["index"]), (["c.mp4", "a.mp4"], 1))
        self.ok("move", "1", "9")
        self.ok("remove", "9")
        self.assertEqual(self.titles(), ["c.mp4", "a.mp4"])
        self.assertEqual(self.actions(), ["Stop", "SetAVTransportURI", "Play"])
        self.ok("jump", "1")
        self.until(state="playing", title="c.mp4")
        self.ok("remove", "1")   # what plays: the one after it plays now
        self.until(state="playing", title="a.mp4", index=0)
        self.ok("remove", "1")
        st = self.status()
        self.assertEqual((st["state"], st["index"], st["queue"]), ("idle", -1, []))
        self.assertEqual(self.tv.state()["state"], "STOPPED")

    def test_clear(self):
        self.clock_stands()
        self.play(*self.three())
        self.ok("clear")
        # (cast left the last video's length in the status; Go clears it too)
        self.assertEqual({k: v for k, v in self.status().items() if k in IDLE}, {**IDLE, "duration": 0 if ch.GO else 600})
        self.assertEqual(self.tv.state()["state"], "STOPPED")
        self.ok("status", out="nothing queued\n")
        self.assertEqual(self.home.saved("queue.json"), {"items": [], "index": -1})

    def test_commands_with_nothing_queued(self):
        for word in ("pause", "resume", "toggle", "next", "prev", "restart", "stop", "clear"):
            with self.subTest(word):
                self.ok(word)
                self.assertEqual(self.status()["state"], "idle")
        self.ok("jump", "1")
        self.ok("remove", "1")
        self.fails("resync", err="nothing is being broadcast; start with: cast play <file|link> --to A,B (or --all)")
        self.assertEqual(self.tv.state()["actions"], [])


class Positions(CasterTestCase):
    """Where each video was stopped."""

    def stopped_at(self, film, at):
        self.ok("seek", at)
        self.ok("stop")
        return (self.home.saved("positions.json") or {}).get(film)

    def test_a_video_goes_on_where_it_stopped(self):
        film = self.home.video("a.mp4")
        self.play(film)
        p = self.stopped_at(film, "200")
        self.assertIn(p["pos"], range(200, 220))
        self.assertEqual((sorted(p), p["dur"]), (["dur", "pos", "t"], 600))
        st = self.play(film, position=lambda s: s >= 200)
        self.assertEqual(st["resumed_from"], p["pos"])
        self.assertIn(self.tv.state()["position"], range(200, 230))
        self.assertIn("Seek", self.actions())
        # restart: from the beginning, and it's forgotten
        self.tv.set({"clear": True})
        self.ok("restart")
        st = self.until(state="playing")
        self.assertEqual(st["resumed_from"], 0)
        self.assertNotIn("Seek", self.actions())

    def test_not_from_the_first_half_minute_or_the_last_minute(self):
        film = self.home.video("a.mp4")
        self.play(film)
        self.assertIn(self.stopped_at(film, "15")["pos"], range(15, 30))   # kept, but not used
        self.assertEqual(self.play(film)["resumed_from"], 0)
        self.assertIsNone(self.stopped_at(film, "590"))
        self.assertEqual(self.play(film)["resumed_from"], 0)

    def test_a_converted_video_starts_there(self):
        film = self.home.video("a.avi", probe=AVI)
        self.play(film)
        self.ok("seek", "200")
        self.until(state="playing", position=lambda s: s >= 200)
        self.ok("stop")
        pos = self.home.saved("positions.json")[film]["pos"]
        self.play(film, resumed_from=pos)
        self.assertIn(f"?t={pos}&", self.tv.state()["uri"])

    def test_its_remembered_while_it_plays(self):
        film = self.home.video("a.mp4")
        self.play(film)
        self.ok("seek", "300")
        wait_for(lambda: (self.home.saved("positions.json") or {}).get(film, {}).get("pos", 0) >= 300,
                 "the position to be saved")
        mode = stat.S_IMODE(os.stat(self.home.state_dir / "positions.json").st_mode)
        self.assertEqual(mode, 0o600)

    def test_next_remembers_it_too(self):
        self.clock_stands()
        a, b = self.home.video("a.mp4"), self.home.video("b.mp4")
        self.play(a, b)
        self.ok("seek", "100")
        self.ok("next")
        self.assertIn(self.home.saved("positions.json")[a]["pos"], range(100, 120))
        self.until(state="playing", title="b.mp4")
        self.ok("prev")
        self.until(state="playing", title="a.mp4", resumed_from=lambda s: s >= 100)

    def test_the_thousand_newest_are_kept(self):
        film = self.home.video("a.mp4")
        self.home.state_dir.mkdir(parents=True)
        old = {f"/v/{i}.mp4": {"pos": 100, "dur": 600, "t": 1000 + i} for i in range(1000)}
        (self.home.state_dir / "positions.json").write_text(json.dumps(old))
        self.play(film)
        self.stopped_at(film, "200")
        kept = self.home.saved("positions.json")
        self.assertEqual(len(kept), 1000)
        self.assertNotIn("/v/0.mp4", kept)
        self.assertIn("/v/1.mp4", kept)
        self.assertIn(film, kept)


class SeveralTVs(CasterTestCase):
    """One service, another TV."""

    TVS = ("living", "bedroom")

    def test_play_on_another_tv(self):
        living, bedroom = self.sims["living"], self.sims["bedroom"]
        a, b = self.home.video("a.mp4"), self.home.video("b.mp4")
        self.play(a)
        self.ok("play", a, b, env={"BEAM_TV": "bedroom"})
        self.until(state="playing")
        self.assertEqual(bedroom.state()["state"], "PLAYING")
        self.assertEqual((living.state()["state"], self.actions(living)[-1]), ("STOPPED", "Stop"))
        # A step through a queue that plays stays on its TV, whichever is the current one
        self.ok("next", env={"BEAM_TV": "living"})
        self.until(state="playing", title="b.mp4")
        self.assertEqual((bedroom.state()["state"], living.state()["state"]), ("PLAYING", "STOPPED"))
        # Stopped, it starts on the TV the command means
        self.ok("stop")
        self.ok("resume")
        self.until(state="playing")
        self.assertEqual((bedroom.state()["state"], living.state()["state"]), ("STOPPED", "PLAYING"))

    def test_cast_host_names_one_by_its_address(self):
        self.ok("play", self.home.video("a.mp4"), env={"CAST_HOST": self.sims["bedroom"].host})
        self.until(state="playing")
        self.assertEqual(self.sims["bedroom"].state()["state"], "PLAYING")
        self.assertEqual(self.tv.state()["actions"], [])


# A service of another build, as a client finds it on the socket: what hello and quit answer is in
# argv. "silent" reads and never answers.
OTHER_SERVICE = """
import json, os, socket, sys
sock, log, hello, state = sys.argv[1:]
s = socket.socket(socket.AF_UNIX)
s.bind(sock)
s.listen(8)
print("ready", flush=True)
held = []
while True:
    c, _ = s.accept()
    if hello == "silent":
        held.append(c)
        continue
    req = json.loads(c.makefile().readline() or "{}")
    with open(log, "a") as f:
        f.write(json.dumps(req) + chr(10))
    st = {"state": state, "message": "", "index": 0, "title": "old one", "position": 5, "duration": 60,
          "queue": [{"title": "old one"}]}
    out = {"ok": True, "state": st}
    if req.get("cmd") == "hello":
        # one from before hello: an error, and its state
        out = {"error": "unknown command 'hello'", "state": st} if hello == "old" else \\
            {**json.loads(hello), "ok": True, "state": state, "pid": os.getpid()}
    c.sendall(json.dumps(out).encode() + b"\\n")
    c.close()
    if req.get("cmd") == "quit":
        os.unlink(sock)
        sys.exit(0)
"""


class Service(CasterTestCase):
    """The background service: its start, its end, and the socket its clients use."""

    def test_the_first_command_starts_it_and_the_rest_use_it(self):
        self.ok("pause")   # not stop, status or quit: there's nothing for them to do (Go's; cast started one)
        pid = self.home.pid()
        self.assertTrue(pid)
        self.ok("stop")
        self.ok("status", out="nothing queued\n")
        self.assertEqual(self.home.pid(), pid)
        self.assertEqual(stat.S_IMODE(os.stat(self.home.sock).st_mode), 0o600)
        self.assertEqual(stat.S_IMODE(os.stat(self.home.runtime).st_mode), 0o700)
        self.assertEqual(stat.S_IMODE(os.stat(self.home.state_dir / "daemon.log").st_mode), 0o600)
        self.assertRegex(self.home.daemon_log(),
                         rf"(?m)^\d\d:\d\d:\d\d cast daemon on :{self.home.port}, control {re.escape(str(self.home.sock))}$")

    def test_its_log_is_yours_alone_even_an_old_one(self):
        self.home.state_dir.mkdir(parents=True)
        log = self.home.state_dir / "daemon.log"
        log.write_text("from before\n")
        log.chmod(0o644)
        self.ok("pause")
        self.assertEqual(stat.S_IMODE(log.stat().st_mode), 0o600)
        self.assertTrue(log.read_text().startswith("from before\n"))

    def test_several_clients_at_once_start_one(self):
        ps = [self.home.popen("cast", "pause", stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
              for _ in range(6)]
        outs = [(p.communicate(timeout=60)[0], p.returncode) for p in ps]
        self.assertEqual(outs, [(b"", 0)] * 6)
        # Each client that found none started one. All but the first find its port taken, and
        # end: on a busy computer only after their clients have their answer.
        pid = self.home.pid()
        self.assertTrue(pid)
        wait_for(lambda: self.home.services() == [pid], "the others to end")
        self.assertEqual(self.home.pid(), pid)
        self.assertEqual(self.home.daemon_log().count("cast daemon on :"), 1)

    def test_quit(self):
        film = self.home.video("a.mp4")
        self.play(film)
        self.ok("seek", "200")
        pid = self.home.pid()
        self.ok("quit")
        wait_for(lambda: not alive(pid), "the service to end")
        self.assertEqual(self.tv.state()["state"], "STOPPED")
        self.assertIn(self.home.saved("positions.json")[film]["pos"], range(200, 220))
        self.ok("status", out="nothing queued\n")

    def test_sigterm_is_a_quit(self):
        film = self.home.video("a.mp4")
        self.play(film)
        self.ok("seek", "200")
        pid = self.home.signal(signal.SIGTERM)
        self.assertTrue(pid)
        wait_for(lambda: not alive(pid), "the service to end")
        self.assertEqual(self.tv.state()["state"], "STOPPED")
        self.assertIn(self.home.saved("positions.json")[film]["pos"], range(200, 220))

    def test_after_a_crash(self):
        a, b = self.home.video("a.mp4"), self.home.video("b.mp4")
        self.play(a, b)
        self.ok("next")
        self.until(state="playing", title="b.mp4")
        pid = self.home.signal(signal.SIGKILL)
        self.assertTrue(pid)
        wait_for(lambda: not alive(pid), "the service to be gone")
        left = self.home.runtime / "item7"   # what it was preparing
        left.mkdir()
        (left / "subs.srt").write_text("x")
        self.assertTrue(self.home.sock.exists())   # its socket is still there, and nobody answers
        p = self.ok("status", "--json", out=ANYTHING)
        self.assertEqual(json.loads(p.stdout), IDLE)
        self.ok("pause")   # a new one, with the queue as it was, playing nothing
        st = self.status()
        self.assertEqual((st["state"], st["index"], [i["title"] for i in st["queue"]]), ("idle", 1, ["a.mp4", "b.mp4"]))
        self.assertFalse(left.exists())
        self.ok("resume")
        self.until(state="playing", title="b.mp4")

    def test_a_queue_file_that_isnt_one(self):
        self.home.state_dir.mkdir(parents=True)
        for text in ("not json", '{"items": [{"title": "no src"}, "x"], "index": 4}'):
            with self.subTest(text):
                (self.home.state_dir / "queue.json").write_text(text)
                self.ok("pause")
                self.assertEqual({k: v for k, v in self.status().items() if k in IDLE}, IDLE)
                self.ok("quit")

    def test_its_port_is_taken(self):
        with socket.socket() as s:
            # An earlier test's connection to the service may still be closing on this port
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            s.bind(("0.0.0.0", self.home.port))
            s.listen()
            if ch.GO:   # it starts all the same, and a cast says it, with who has the port
                self.ok("pause")
                self.ok("play", self.home.video("a.mp4"))
                said = rf"^can't listen on \S+ port {self.home.port} \(.*\)[:;] .*" \
                       r", or set DLNA_PORT to a free port and run: cast quit; beam firewall$"
                self.until(state="error", message=lambda m: re.search(said, m or ""))
                return
            self.fails("stop", err=f"the background service didn't start; see {self.home.state_dir / 'daemon.log'}")
        self.assertRegex(self.home.daemon_log(), rf"(?m)^cast: can't listen on port {self.home.port} \(.*\); is `dlna cast` running\?$")

    def test_the_socket(self):
        self.ok("pause")
        self.assertEqual(self.home.ask(b"not json\n"), {"error": "bad request"})
        self.assertEqual(self.home.ask({"args": []}), {"error": "bad request"})
        hello = self.home.ask({"cmd": "hello"})
        self.assertEqual({k: hello[k] for k in ("ok", "state", "host", "tv", "via")},
                         {"ok": True, "state": "idle", "host": None, "tv": None, "via": "dlna"})
        self.assertTrue({"script", "build", "pid"} <= set(hello))
        st = self.home.ask({"cmd": "status"})
        self.assertEqual((st["ok"], st["state"]["state"]), (True, "idle"))
        r = self.home.ask({"cmd": "dance"})
        self.assertEqual((r["error"], r["state"]["state"]), ("unknown command 'dance'", "idle"))
        film = self.home.video("a.mp4")   # args and opts as the command line sends them
        r = self.home.ask({"cmd": "play", "args": [film], "opts": {"host": self.tv.host, "tv": "living"}})
        self.assertEqual((r["ok"], r["state"]["state"], r["state"]["title"]), (True, "preparing", "a.mp4"))
        self.until(state="playing")
        hello = self.home.ask({"cmd": "hello"})
        self.assertEqual((hello["state"], hello["host"], hello["tv"]), ("playing", self.tv.host, "living"))

    def test_a_client_that_says_nothing_holds_nobody_up(self):
        self.ok("pause")
        with self.home.connect(), self.home.connect() as half:
            half.sendall(b'{"cmd": "sta')
            self.ok("status", out="nothing queued\n")

    def test_watch(self):
        w = ch.Watcher(self, self.home)   # it starts the service
        wait_for(lambda: w.states, "the first state")
        self.assertEqual({k: v for k, v in w.states[0].items() if k in IDLE}, IDLE)
        self.play(self.home.video("a.mp4"))
        self.ok("pause")
        wait_for(lambda: w.states[-1]["state"] == "paused", "paused")
        self.ok("stop")
        wait_for(lambda: w.states[-1]["state"] == "stopped", "stopped")
        seen = [s["state"] for s in w.states]
        self.assertEqual([s for i, s in enumerate(seen) if i == 0 or seen[i - 1] != s],
                         ["idle", "preparing", "starting", "playing", "paused", "stopped"])
        self.assertEqual(w.states[-1], self.status())
        for a, b in zip(w.states, w.states[1:], strict=False):
            self.assertNotEqual(a, b)   # a line is a change
        self.ok("quit")
        self.assertEqual(w.proc.wait(30), 0)   # it ends with the service

    def test_a_watcher_that_stops_reading_is_dropped(self):
        for i in range(100):
            self.home.video(f"show/episode {i:03} {'x' * 100}.mp4")
        self.play(str(self.home.videos / "show"))
        with self.home.connect() as s, s.makefile("rb") as f:
            s.sendall(b'{"cmd": "watch"}\n')
            line = len(f.readline())
            self.assertGreater(line, 30_000)
            for _ in range(40):   # each a line as long: in all, far more than its socket holds
                self.assertTrue(self.home.ask({"cmd": "move", "args": ["100", "2"]})["ok"])
            left = b"".join(f.readline() for _ in range(41))   # what was sent before it was dropped, then the end
            self.assertLess(len(left), 40 * line)
            self.assertEqual(f.read(1), b"")
        self.assertEqual(self.status()["state"], "playing")

    # ---------- another build ----------

    def upgraded(self):
        """The install is another build from here on: a new file in its place, as an upgrade puts
        there (the running service's own can't be written to)."""
        path = self.home.program()
        was = path.read_bytes()

        def put(data):
            new = path.with_name(path.name + ".new")
            new.write_bytes(data)
            new.chmod(0o755)
            new.replace(path)
        self.addCleanup(put, was)
        put(was + b"\n# upgraded\n")

    def test_an_upgrade_replaces_an_idle_one(self):
        self.ok("pause")
        pid = self.home.pid()
        self.upgraded()
        self.ok("status", out="nothing queued\n")
        self.assertNotIn(self.home.pid(), (None, pid))
        wait_for(lambda: not alive(pid), "the old service to end")

    def test_an_idle_one_whose_install_changed_ends_by_itself(self):
        self.ok("pause")
        pid = self.home.pid()
        self.upgraded()
        wait_for(lambda: not alive(pid), "the old service to end")
        self.assertIn("this install of cast is gone or was upgraded; exiting", self.home.daemon_log())

    def test_an_upgrade_while_it_plays(self):
        a, b = self.home.video("a.mp4"), self.home.video("b.mp4")
        self.play(a)
        pid = self.home.pid()
        self.upgraded()
        note = OUT_OF_DATE.format("it's from another install of cast")
        self.ok("pause", err=note)
        self.ok("resume", err=note)
        self.ok("seek", "200", err=note)
        self.assertEqual(self.home.pid(), pid)
        # add: the new one goes on with the video that played, where it was, then adds
        self.ok("add", b, err="cast: restarting the background service (it's from another install of cast)\n")
        self.assertNotEqual(self.home.pid(), pid)
        st = self.until(state="playing", title="a.mp4", resumed_from=lambda s: s >= 200)
        self.assertEqual([i["title"] for i in st["queue"]], ["a.mp4", "b.mp4"])

    def test_its_program(self):
        self.ok("pause")
        self.assertEqual(self.home.ask({"cmd": "hello"})["script"], str(self.home.program().resolve()))

    def test_a_python_one_while_it_plays(self):
        """The switch to Go, with cast's own service playing: Go's takes over at the next play or
        add, as from an upgrade."""
        if not ch.GO:
            self.skipTest("the Python cast's own")
        a, b = self.home.video("a.mp4"), self.home.video("b.mp4")
        python = {"BEAM_CAST_IMPL": "python"}
        self.ok("play", a, env=python)
        self.until(state="playing", title="a.mp4")
        pid = self.home.pid()
        self.assertEqual(self.home.ask({"cmd": "hello"})["script"], str((self.home.install / "bin" / "cast").resolve()))
        self.ok("seek", "200", env=python)
        self.until(state="playing", position=lambda s: s >= 200)
        note = OUT_OF_DATE.format("it's from another install of cast")
        self.ok("pause", err=note)
        self.ok("resume", err=note)
        self.assertEqual(self.home.pid(), pid)
        self.ok("add", b, err="cast: restarting the background service (it's from another install of cast)\n")
        wait_for(lambda: not alive(pid), "the Python service to end")
        st = self.until(state="playing", title="a.mp4", resumed_from=lambda s: s >= 200)
        self.assertEqual([i["title"] for i in st["queue"]], ["a.mp4", "b.mp4"])
        self.assertEqual(self.home.ask({"cmd": "hello"})["script"], str(self.home.program().resolve()))

    def other(self, hello, state="idle"):
        """A service of another kind on the socket, and what it was asked."""
        self.home.runtime.mkdir(mode=0o700, exist_ok=True)
        log = self.home.root / "other-service"
        log.unlink(missing_ok=True)
        p = subprocess.Popen([sys.executable, "-I", "-c", OTHER_SERVICE, str(self.home.sock), str(log), hello, state],
                             stdout=subprocess.PIPE, start_new_session=True)
        harness.reap_on_exit(p)
        self.addCleanup(p.stdout.close)
        self.addCleanup(harness.stop_group, p)
        self.assertEqual(p.stdout.readline(), b"ready\n")
        return p, lambda: [json.loads(line)["cmd"] for line in log.read_text().splitlines()]

    def test_one_from_before_hello(self):
        p, asked = self.other("old")
        self.ok("next")
        self.assertEqual(p.wait(30), 0)   # asked to quit, and it did
        self.assertEqual(asked(), ["hello", "quit"])
        self.assertTrue(self.home.pid())

    def test_one_that_never_answers(self):
        p, _ = self.other("silent")
        self.ok("next")
        self.assertEqual(p.wait(30), -signal.SIGTERM)
        self.assertTrue(self.home.pid())

    def test_one_from_an_install_thats_gone(self):
        hello = json.dumps({"script": "/nonexistent/cast", "build": "0123456789abcdef", "host": self.tv.host, "tv": "living"})
        p, asked = self.other(hello, "playing")
        self.ok("pause", err=OUT_OF_DATE.format("its install is gone"))
        self.ok("status", out="playing  0:05 / 1:00\n▶  1. old one\n", err=OUT_OF_DATE.format("its install is gone"))
        self.assertEqual(asked(), ["hello", "pause", "hello", "status"])
        self.ok("play", self.home.video("a.mp4"), err="cast: restarting the background service (its install is gone)\n")
        self.assertEqual(p.wait(30), 0)
        self.until(state="playing", title="a.mp4")

    def test_quit_is_for_whichever_there_is(self):
        p, asked = self.other("old", "playing")
        self.ok("quit")
        self.assertEqual((p.wait(30), asked()), (0, ["quit"]))


class Private(CasterTestCase):
    """What's never in a log, nor on a command line."""

    def test_names_and_links(self):
        link = "https://example.invalid/watch/wedding?token=s3cret"
        self.home.set_plan(link={"fails": f"ERROR: [generic] can't open {link}: gone"})
        film = self.home.video("wedding.mp4")
        self.play(film)
        self.ok("play", "--stdin", input=link + "\n")
        st = self.until(state="error")
        self.assertNotIn("s3cret", st["message"])
        self.assertEqual(st["title"], "example.invalid/watch/wedding")
        self.ok("stop")
        for text in (self.home.beam_text(), self.home.daemon_log(), json.dumps([r["args"] for r in self.home.tool_runs("yt-dlp")])):
            self.assertNotIn("wedding", text)
            self.assertNotIn("s3cret", text)
        self.assertIn("cast INFO", self.home.beam_text())
        self.assertEqual(stat.S_IMODE(os.stat(self.home.state_dir / "queue.json").st_mode), 0o600)

    @unittest.skipUnless(ch.LINUX, "reads /proc")
    def test_a_link_from_stdin_isnt_on_the_services_command_line(self):
        link = "https://example.invalid/v?token=s3cret"
        self.home.set_plan(hold=["yt-dlp"], link={"fails": "ERROR: no"})
        self.ok("play", "--stdin", input=link + "\n")
        wait_for((self.home.tools_dir / "held-yt-dlp").exists, "yt-dlp to run")
        lines = []
        for d in pathlib.Path("/proc").iterdir():
            if d.name.isdigit():
                try:
                    if f"HOME={self.home.root}".encode() in (d / "environ").read_bytes().split(b"\0"):
                        lines.append((d / "cmdline").read_bytes())
                except OSError:
                    continue
        self.assertTrue(any(b"yt-dlp" in x for x in lines), lines)
        self.assertFalse([x for x in lines if b"s3cret" in x])
        (self.home.tools_dir / "go-yt-dlp").touch()
        self.until(state="error", message="no")


class OnACastDevice(CasterTestCase):
    """The same player, on a TV reached over Google Cast (tests/sim/cast_sim.py)."""

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.home.with_core()
        cls.device = gcast.sim()
        cls.home.env.update(NO_PROXY=cls.device.host, no_proxy=cls.device.host)

    def setUp(self):
        super().setUp()
        self.device.reset()
        self.home.tvs(("kitchen", f"chromecast {self.device.host}"))

    def loads(self):
        return self.device.state()["loads"]

    def test_a_file(self):
        film = self.home.video("a film.mp4")
        st = self.play(film)
        self.assertEqual((st["via"], st["mode"], st["title"]), ("chromecast", "direct", "a film.mp4"))
        load, = self.loads()
        url = load["media"].pop("contentId")
        self.assertRegex(url, rf"^http://127\.0\.0\.1:{self.home.port}/file/[\w-]{{16}}/a%20film\.mp4$")
        self.assertEqual(load, {"media": {"streamType": "BUFFERED", "contentType": "video/mp4",
                                          "metadata": {"title": "a film.mp4", "metadataType": 0}},
                                "currentTime": None, "autoplay": True, "activeTrackIds": None})
        self.ok("pause")
        self.until(state="paused")
        self.ok("resume")
        self.until(state="playing")
        self.ok("seek", "100")
        self.assertIn(int(self.device.state()["media"]["position"]), range(100, 130))
        self.ok("stop")
        self.assertEqual(self.status()["state"], "stopped")
        told = [t for t in self.device.types("media") if t != "GET_STATUS"]
        self.assertEqual(told, ["LOAD", "PAUSE", "PLAY", "SEEK", "STOP"])
        # Played again, it goes on from there: the place is sent with the video
        self.play(film)
        self.assertIn(int(self.loads()[-1]["currentTime"]), range(100, 130))

    def test_another_kind_of_file_is_converted_to_mp4(self):
        self.play(self.home.video("a.mkv"), mode="stream")
        load, = self.loads()
        self.assertRegex(load["media"]["contentId"], rf":{self.home.port}/stream/[\w-]{{16}}/video\.mp4\?t=0&n=\d+$")
        self.assertEqual(load["media"]["contentType"], "video/mp4")

    def test_the_end_starts_the_next(self):
        self.play(self.home.video("a.mp4"), self.home.video("b.mp4"))
        self.device.set(finish=True)
        self.until(state="playing", title="b.mp4")

    def test_another_app_takes_over(self):
        self.play(self.home.video("a.mp4"), self.home.video("b.mp4"))
        self.device.set(foreign="app")
        self.until(state="stopped", message="Stopped on the TV", index=0)

    def test_it_refuses_the_video(self):
        self.device.set(refuse_load=True)
        self.ok("play", self.home.video("a.mp4"))
        self.until(state="error", message="The Cast device refused the video: the Cast device refused the video (LOAD_FAILED)")

    def test_it_isnt_there(self):
        self.device.set(refuse=True)
        self.ok("play", self.home.video("a.mp4"))
        self.until(state="error", message=f"can't reach the Cast device at {self.device.host}")
        self.assertEqual(self.home.beam_runs(), [])   # a Chromecast can't be woken

    def test_a_youtube_link_its_app_doesnt_take_is_streamed(self):
        # YouTube's own servers, which its app is asked through, are never reached here
        self.home.set_plan(link={"title": "A song", "duration": 100, "requested_formats": [
            {"url": "https://media.invalid/v", "vcodec": "avc1.64", "acodec": "none", "width": 1280, "height": 720},
            {"url": "https://media.invalid/a", "vcodec": "none", "acodec": "mp4a.40.2"}]})
        self.ok("play", "https://www.youtube.com/watch?v=dQw4w9WgXcQ")
        st = self.until(state="playing", timeout=120)
        self.assertEqual((st["mode"], st["title"]), ("stream", "A song"))


class Broadcast(CasterTestCase):
    """One video on several TVs."""

    TVS = ("living", "bedroom")

    def states(self, **want):
        return {t["name"]: t for t in self.until(group=lambda g: {t["name"]: t["state"] for t in g or []} == want)["group"]}

    def both(self, **kw):
        return [self.sims[n].state() for n in self.TVS]

    def test_a_file_on_both(self):
        film = self.home.video("a film.mp4")
        self.ok("play", film, "--to", "liv,bedroom")
        tvs = self.states(living="playing", bedroom="playing")
        self.assertEqual({k: v for k, v in tvs["living"].items() if k != "position"},
                         {"name": "living", "kind": "dlna", "via": "dlna", "state": "playing", "message": "",
                          "mode": "direct", "duration": 600})
        st = self.status()
        self.assertEqual((st["state"], st["leader"], st["title"], st["index"], len(st["queue"])),
                         ("playing", "living", "a film.mp4", 0, 1))
        p = self.ok("status", out=ANYTHING)
        self.assertRegex(p.stdout, r"\Aplaying  0:\d\d / 10:00\n  living   playing  0:\d\d  \[leader\]\n"
                                   r"  bedroom  playing  0:\d\d\n▶  1\. a film\.mp4\n\Z")
        self.assertEqual(len({s["uri"] for s in self.both()}), 1)
        for word, state in (("pause", "PAUSED_PLAYBACK"), ("resume", "PLAYING"), ("toggle", "PAUSED_PLAYBACK"),
                            ("toggle", "PLAYING")):
            with self.subTest(word):
                self.ok(word)
                wait_for(lambda s=state: all(t["state"] == s for t in self.both()), f"both {state}")
        self.ok("seek", "100")
        wait_for(lambda: all(100 <= t["position"] < 130 for t in self.both()), "both at 1:40")
        self.ok("stop")
        wait_for(lambda: all(t["state"] == "STOPPED" for t in self.both()), "both stopped")
        self.assertEqual(self.status()["state"], "stopped")

    def test_a_converted_one_is_converted_once(self):
        self.ok("play", self.home.video("a.avi", probe=AVI), "--all")
        self.states(living="playing", bedroom="playing")
        got = wait_for(lambda: (lambda f: f if len(f) == 2 else None)(
            [f for t in self.both() for f in t["fetches"] if f["done"]]), "both to have the stream")
        self.assertEqual([(f["status"], f["bytes"]) for f in got], [(200, ch.media_tools.STREAM_BYTES)] * 2)
        self.assertEqual(len(self.home.tool_runs("ffmpeg")), 1)

    def test_one_that_fails_leaves_the_other(self):
        self.sims["bedroom"].set({"refuse": True})
        self.home.tvs(("living", f"dlna {self.tv.host}"), ("bedroom", f"dlna {self.sims['bedroom'].host}"), ("desk", "cec"))
        self.ok("play", self.home.video("a.mp4"), "--all",
                err="cast: skipping desk: it's controlled over HDMI-CEC, which can't take a video\n")
        tvs = self.states(living="playing", bedroom="error", desk="skipped")
        self.assertEqual(tvs["bedroom"]["message"], "The TV refused the video")
        self.assertEqual(tvs["desk"]["message"], "it's controlled over HDMI-CEC, which can't take a video")
        self.assertEqual(self.status()["leader"], "living")

    def test_what_it_doesnt_do(self):
        self.ok("play", self.home.video("a.mp4"), "--all")
        self.states(living="playing", bedroom="playing")
        for args in (("next",), ("prev",), ("jump", "1"), ("remove", "1"), ("move", "1", "1")):
            self.fails(*args, err="a broadcast plays one video; play something on one TV to use the queue")
        # Something on one TV ends it: the other stops
        self.ok("play", self.home.video("b.mp4"))
        st = self.until(state="playing", title="b.mp4")
        self.assertNotIn("group", st)
        self.assertEqual([t["state"] for t in self.both()], ["PLAYING", "STOPPED"])

    def test_youtube_opens_in_an_lgs_own_app(self):
        self.home.tvs(("living", f"lg {self.tv.host}"), ("bedroom", f"dlna {self.sims['bedroom'].host}"))
        self.home.set_plan(link={"title": "A song", "duration": 100, "requested_formats": [
            {"url": "https://media.invalid/v", "vcodec": "avc1.64", "acodec": "none", "width": 1280, "height": 720},
            {"url": "https://media.invalid/a", "vcodec": "none", "acodec": "mp4a.40.2"}]})
        link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
        self.ok("play", link, "--all")
        tvs = self.states(living="playing", bedroom="playing")
        self.assertEqual((tvs["living"]["mode"], tvs["bedroom"]["mode"]), ("tvapp", "stream"))
        runs = self.home.beam_runs()
        self.assertIn("living|tv youtube --stdin", runs)
        self.assertIn(link, runs)   # on its stdin, which the stand-in notes too
        self.assertNotIn("SetAVTransportURI", self.actions(self.sims["living"]))


if __name__ == "__main__":
    unittest.main()
