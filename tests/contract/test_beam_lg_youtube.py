"""beam youtube <url|id> and beam youtube search [--on-tv] <query> on an LG TV. With
the scratch install and simulator of beam_lg_harness.py, each test runs the real
`beam` against the LG simulator, with BEAM_IMPL=go: the bash beam with beam-core beside
it, which does them in Go. The tests check that nothing ran an lgtv.

Every run has a scratch HOME, config, state, data and cache (lg_harness.Home), and no
BEAM_TV or LGTV_HOST from outside: nothing here can read the real config or reach a real TV.
Playing a video goes over DIAL (the simulator's) and then YouTube's lounge servers, which
no test reaches (HTTPS goes to a dead proxy): those tests stop beam once DIAL has given it
the app's screen id. A listed search runs a stand-in yt-dlp. Wake-on-LAN packets are made
and never sent (BEAM_TEST_NO_WOL=1); the simulator wakes as if they had come.
"""
import json
import os
import signal
import subprocess
import sys
import time
import unittest
from select import select

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import LIVETV  # noqa: E402
from beam_lg_harness import GO, BeamTestCase  # noqa: E402

YT = "youtube.leanback.v4"
VIDEO = "jNQXAC9IVRw"
MAC = "a0:b1:c2:d3:e4:f5"
NO_WOL = {"BEAM_TEST_NO_WOL": "1"}
FAST = {"LGTV_YT_SETTLE": "0"}   # no waiting for a real app to load
DONE = b"the results are on the TV: pick one with the arrows\n"
NOT_ON = b"lgtv: the TV doesn't answer; is it on?\n"
WAKING = b"the TV is off: turning it on\n"
PLAY_USAGE = b"lgtv: usage: beam tv youtube <url|id> | --stdin\n"
SEARCH_USAGE = b"beam: usage: beam youtube search [--on-tv] <query> | --stdin\n"
A_LINK = (b"lgtv: that's a link, not a search: play it with beam tv youtube (a YouTube video) "
          b"or beam cast (any other link)\n")


def launch(q):
    return {"id": YT, "params": {"contentTarget": "https://www.youtube.com/tv?launch=search&q=" + q}}


class YouTubeCase(BeamTestCase):
    def popen(self, *args, env=None, **kw):
        """beam <args>, running, in a session of its own (so a stop reaches the Python lgtv
        that uv runs too)."""
        env = {**self.home.env, **(env or {})}
        if not GO:
            env["BEAM_NO_CORE"] = "1"
        return subprocess.Popen([str(self.home.beam_path), *map(str, args)], env=env, cwd=self.home.root,
                                start_new_session=True, **kw)

    def stop(self, p, sig=signal.SIGKILL):
        try:
            os.killpg(p.pid, sig)
        except ProcessLookupError:
            pass

    def play_until(self, done, what, *args, env=None, input=None, timeout=40, tv=()):
        """beam youtube, stopped once done() (or it ends, which here is always a failure)."""
        p = self.popen(*tv, "youtube", *(args or (VIDEO,)), env={**NO_WOL, **(env or {})},
                       stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        p.stdin.write(input or b"")
        p.stdin.close()
        try:
            lg.wait_for(lambda: done() or p.poll() is not None, timeout=timeout, what=what)
            ended = p.poll() is not None
        finally:
            self.stop(p)
            out, err = p.stdout.read(), p.stderr.read()
            p.wait(10)
            p.stdout.close()
            p.stderr.close()
        self.assertFalse(ended, f"beam youtube ended first ({p.returncode}): {out!r} {err!r}")
        self.no_lgtv()
        return out, err

    def no_lgtv(self):
        if GO:
            self.assertEqual(self.home.lgtv_runs(), [], "the Go beam ran the Python lgtv")


class SearchOnTV(YouTubeCase):
    """beam youtube search --on-tv: the YouTube app launched with a leanback search link, so its
    own results fill the TV's screen. A launch that starts the app is said again once it's up,
    and only while it's still on screen."""

    def test_from_another_app_it_starts_youtube_and_says_it_again(self):
        self.ok("youtube", "search", "--on-tv", "nature", "documentary", out=DONE, env=FAST)
        st = self.sim.state()
        self.assertEqual((st["app"], st["youtube_search"]), (YT, "nature documentary"))
        self.assertEqual(st["launches"], [launch("nature%20documentary")] * 2)

    def test_search_on_an_awake_tv_registers_once(self):
        before = self.sim.state()["registrations"]
        self.ok("youtube", "search", "--on-tv", "rain", out=DONE, env=FAST)
        self.assertEqual(self.sim.state()["registrations"], before + 1)

    def test_an_awake_tv_that_forgot_its_key_prompts_once(self):
        self.sim.set(forget=True)
        before = self.sim.state()["prompts"]
        self.ok("youtube", "search", "--on-tv", "rain", out=DONE,
                err=b"Accept the pairing prompt on the TV...\n", env=FAST)
        self.assertEqual(self.sim.state()["prompts"], before + 1)

    def test_youtube_on_screen_takes_it_at_once(self):
        self.sim.set(app=YT)
        self.ok("youtube", "search", "--on-tv", "--stdin", out=DONE, input=b"cats  &  dogs #shorts/~x\n")
        st = self.sim.state()
        self.assertEqual(st["youtube_search"], "cats & dogs #shorts/~x")
        self.assertEqual(st["launches"], [launch("cats%20%26%20dogs%20%23shorts%2F~x")])

    def test_an_arabic_search_with_flags_in_any_order(self):
        self.sim.set(app=YT)
        self.ok("youtube", "search", "--stdin", "--on-tv", out=DONE, input="وثائقي طبيعة\n".encode())
        st = self.sim.state()
        self.assertEqual(st["youtube_search"], "وثائقي طبيعة")
        self.assertEqual(st["launches"], [launch("%D9%88%D8%AB%D8%A7%D8%A6%D9%82%D9%8A%20"
                                                 "%D8%B7%D8%A8%D9%8A%D8%B9%D8%A9")])

    def test_only_the_first_line_of_a_search_goes(self):
        self.sim.set(app=YT)
        self.ok("youtube", "search", "--on-tv", "rain\nsnow", out=DONE)
        self.assertEqual(self.sim.state()["launches"], [launch("rain")])

    def test_closing_youtube_goes_back_to_what_was_on(self):
        self.ok("youtube", "search", "--on-tv", "rain", out=DONE, env=FAST)
        self.ok("close", "youtube", out=b"closed YouTube\nback to Live TV\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)

    def test_a_slow_start_is_waited_for(self):
        self.sim.set(launch_delay=1.5)
        self.ok("youtube", "search", "--on-tv", "rain", out=DONE, env=FAST)
        st = self.sim.state()
        self.assertEqual((st["app"], st["youtube_search"], len(st["launches"])), (YT, "rain", 2))

    def test_a_start_slower_than_the_wait_still_goes_back_on_close(self):
        self.sim.set(launch_delay=3)
        self.fails("youtube", "search", "--on-tv", "rain", env={**FAST, "LGTV_YT_START": "1"},
                   err=b"lgtv: the TV's YouTube app didn't come on screen; once it's up, search again\n")
        self.assertEqual(len(self.sim.state()["launches"]), 1)   # not said again to what's on screen
        lg.wait_for(lambda: self.sim.state()["app"] == YT, what="YouTube on screen")
        self.ok("close", "youtube", out=b"closed YouTube\nback to Live TV\n")

    def test_a_lost_launch_reply_still_goes_back_on_close(self):
        # What was on is noted before the launch: the TV takes it, its reply never comes
        self.sim.set(unanswered=["ssap://system.launcher/launch"])
        self.fails("youtube", "search", "--on-tv", "rain", env=FAST,
                   err=b"lgtv: ytsearch failed: the TV didn't answer\n")
        self.sim.set(unanswered=[], app=YT)
        self.ok("close", "youtube", out=b"closed YouTube\nback to Live TV\n")

    def test_another_app_opened_while_youtube_settles_isnt_launched_over(self):
        p = self.popen("youtube", "search", "--on-tv", "rain", env={"LGTV_YT_SETTLE": "3"},
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            lg.wait_for(lambda: self.sim.state()["app"] == YT, what="YouTube on screen")
            self.sim.set(app="netflix")   # the viewer moves on during the settle
            out, err = p.communicate(timeout=30)
        finally:
            self.stop(p)
        self.assertEqual((p.returncode, out, err),
                         (0, b"you left YouTube on the TV, so the search wasn't sent again\n", b""))
        st = self.sim.state()
        self.assertEqual((st["app"], len(st["launches"])), ("netflix", 1))
        self.no_lgtv()

    def test_a_tv_that_wont_say_whats_on_gets_one_launch_and_nothing_noted(self):
        self.sim.set(errors={"ssap://com.webos.applicationManager/getForegroundAppInfo": "401 insufficient permissions"})
        self.ok("youtube", "search", "--on-tv", "rain", env=FAST,
                out=b"asked the TV's YouTube app to search; the TV didn't say what's on screen, so check it\n")
        self.assertEqual(self.sim.state()["launches"], [launch("rain")])
        self.sim.set(errors={})
        self.ok("close", "youtube", out=b"closed YouTube\n")   # nothing to go back to: Home
        self.assertEqual(self.sim.state()["app"], lg.HOME_APP)

    def test_a_refused_launch(self):
        self.sim.set(errors={"ssap://system.launcher/launch": "401 insufficient permissions"})
        self.fails("youtube", "search", "--on-tv", "rain", err=b"lgtv: ytsearch failed: 401 insufficient permissions\n")

    def test_usage(self):
        for args, stdin in ((("--on-tv",), None), (("--on-tv", "--stdin"), b"  \n"), (("--on-tv", "--stdin"), b""),
                            (("--on-tv", "--stdin", "x"), b"y\n"), (("--on-tv", " \t "), None)):
            with self.subTest(args=args, stdin=stdin):
                self.fails("youtube", "search", *args, input=stdin, err=SEARCH_USAGE)
        self.assertEqual(self.sim.state()["launches"], [])

    def test_what_lgtv_said_of_its_stdin(self):
        for stdin, err in ((b"\xff\n", b"lgtv: what came on stdin isn't UTF-8 text\n"),
                           (b"a" * 16385 + b"\n", b"lgtv: the line on stdin is longer than 16 KB\n"),
                           # cut off at its CRs: not the whole line, so too long too
                           (b"a" * 16384 + b"\r\rb\n", b"lgtv: the line on stdin is longer than 16 KB\n")):
            with self.subTest(stdin=stdin[:8]):
                self.fails("youtube", "search", "--on-tv", "--stdin", input=stdin, err=err)
        # An em space is white space to bash only in a UTF-8 locale; to Python, always
        for locale, err in (("C", b"lgtv: nothing came on stdin\n"), ("C.UTF-8", SEARCH_USAGE)):
            with self.subTest(locale=locale):
                self.fails("youtube", "search", "--on-tv", "\u2003", env={"LC_ALL": locale}, err=err)
        self.assertEqual(self.sim.state()["launches"], [])

    def test_a_tv_that_is_off_with_no_mac(self):
        self.sim.set(power="off")
        self.fails("youtube", "search", "--on-tv", "rain", err=NOT_ON)
        self.assertEqual(self.sim.state()["launches"], [])

    def test_a_link_is_refused_never_searched_for(self):
        # A pasted link plays (beam youtube, beam cast): its words would find junk
        for stdin in (b"https://youtu.be/dQw4w9WgXcQ?t=s3cret\n", b"  HTTP://example.com/x?k=s3cret  \n"):
            with self.subTest(stdin=stdin):
                self.fails("youtube", "search", "--on-tv", "--stdin", input=stdin, err=A_LINK)
        self.fails("youtube", "search", "--on-tv", "https://example.com/s3cret", err=A_LINK)
        self.assertEqual(self.sim.state()["launches"], [])

    def test_a_tv_that_is_off_is_woken_with_its_mac(self):
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"))
        self.sim.set(power="off")
        p = self.popen("youtube", "search", "--on-tv", "rain", env={**FAST, **NO_WOL}, stdout=subprocess.PIPE,
                       stderr=subprocess.PIPE)
        try:
            self.assertEqual(p.stdout.readline(), WAKING)
            self.sim.set(power="on")   # as if the packet had come
            out, err = p.communicate(timeout=60)
        finally:
            self.stop(p)
        self.assertEqual((p.returncode, out, err), (0, DONE, b""))
        self.assertEqual(self.sim.state()["youtube_search"], "rain")
        self.no_lgtv()

    def test_quick_start_standby_is_woken_before_search(self):
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"))
        self.sim.set(quick_start=True, power="Active Standby", standby_dial=False)
        p = self.popen("youtube", "search", "--on-tv", "rain", env={**FAST, **NO_WOL}, stdout=subprocess.PIPE,
                       stderr=subprocess.PIPE)
        try:
            readable, _, _ = select([p.stdout], [], [], 10)
            self.assertTrue(readable, "beam did not report waking the TV")
            self.assertEqual(p.stdout.readline(), WAKING)
            st = self.sim.state()
            self.assertEqual((st["power"], st["launches"]), ("Active Standby", []))
            self.sim.set(power="on")
            out, err = p.communicate(timeout=20)
        finally:
            self.stop(p)
            p.wait(10)
            p.stdout.close()
            p.stderr.close()
        self.assertEqual((p.returncode, out, err), (0, DONE, b""))
        self.assertEqual(self.sim.state()["youtube_search"], "rain")
        self.no_lgtv()

    def test_quick_start_standby_without_mac_cannot_be_woken(self):
        self.sim.set(quick_start=True, power="Active Standby", standby_dial=False)
        self.fails("youtube", "search", "--on-tv", "rain", err=NOT_ON)
        self.assertEqual(self.sim.state()["launches"], [])

    def test_ctrl_c_while_it_settles(self):
        p = self.popen("youtube", "search", "--on-tv", "rain", env={"LGTV_YT_SETTLE": "30"},
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            lg.wait_for(lambda: self.sim.state()["app"] == YT, what="YouTube on screen")
            time.sleep(0.5)
            self.stop(p, signal.SIGINT)
            out, err = p.communicate(timeout=20)
        finally:
            self.stop(p)
        self.assertEqual((p.returncode, out, err), (-signal.SIGINT if GO else 130, b"", b""))
        self.assertEqual(len(self.sim.state()["launches"]), 1)
        self.no_lgtv()

    @unittest.skipUnless(GO, "lgtv ended in a traceback")
    def test_ctrl_c_while_it_wakes_the_tv(self):
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"))
        self.sim.set(power="off")
        harness.ctrl_c_ends_a_loop(self, [self.home.beam_path, "youtube", "search", "--on-tv", "rain"],
                                   lambda t: t.wait_for(WAKING.strip()), {**self.home.env, **FAST, **NO_WOL},
                                   self.home.root)

    @unittest.skipUnless(GO, "lgtv exited 130, and the script went on")
    def test_ctrl_c_stops_a_script_too(self):
        harness.ctrl_c_ends_a_loop(self, [self.home.beam_path, "youtube", "search", "--on-tv", "rain"],
                                   lambda t: lg.wait_for(lambda: self.sim.state()["app"] == YT, what="YouTube on screen"),
                                   {**self.home.env, "LGTV_YT_SETTLE": "30"}, self.home.root)
        self.assertEqual(len(self.sim.state()["launches"]), 1)

    def test_an_ignored_ctrl_c(self):
        env = {**self.home.env, "LGTV_YT_SETTLE": "3", **({} if GO else {"BEAM_NO_CORE": "1"})}
        p = harness.ignoring(self, "INT", [self.home.beam_path, "youtube", "search", "--on-tv", "rain"], env,
                             self.home.root, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        lg.wait_for(lambda: self.sim.state()["app"] == YT, what="YouTube on screen")
        harness.outlives(self, p, signal.SIGINT)
        self.assertEqual((p.communicate(timeout=60), p.returncode), ((DONE, b""), 0))


class SearchListed(YouTubeCase):
    """beam youtube search without --on-tv: yt-dlp's results, a JSON line each, no TV asked."""

    LINE = b'{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60, "live": false, "views": null}\n'

    def ytdlp(self, script=None):
        """A stand-in yt-dlp that notes its arguments and stdin, then runs script (or finds one video)."""
        seen = self.home.root / "yt-dlp-seen"
        lg.stub(self.home.bin / "yt-dlp", f"""
import json, sys
open({str(seen)!r}, "w").write(json.dumps([sys.argv[1:], sys.stdin.read()]))
""" + (script or """
print(json.dumps({"entries": [{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60},
                              {"title": "no id"}]}))
"""))
        self.addCleanup((self.home.bin / "yt-dlp").unlink)
        return seen

    def test_the_results_and_the_search_on_yt_dlps_stdin(self):
        seen = self.ytdlp()
        self.ok("youtube", "search", "cats", "#shorts", "s3cret", out=self.LINE)
        self.assertEqual(json.loads(seen.read_text()),
                         [["--flat-playlist", "-J", "--no-warnings", "--config-locations", "-"],
                          "'ytsearch15:cats #shorts s3cret'\n"])
        self.ok("youtube", "search", "--stdin", input=b"  it's   raining \nmore\n", out=self.LINE)
        self.assertEqual(json.loads(seen.read_text())[1], "'ytsearch15:it'\"'\"'s raining'\n")
        # A newline in an argument can't start another line of yt-dlp's options: beam's own
        # search is the first line, as from stdin; the TV's tool's joins them
        for cmd, query in ((("youtube", "search"), "cats"), (("tv", "ytsearch"), "cats https://evil.example/x")):
            with self.subTest(cmd=cmd):
                self.ok(*cmd, "cats\nhttps://evil.example/x", out=self.LINE)
                want = f"'ytsearch15:{query}'\n" if " " in query else f"ytsearch15:{query}\n"
                self.assertEqual(json.loads(seen.read_text())[1], want)
        self.assertEqual(self.sim.state()["launches"], [])

    def test_every_field(self):
        self.ytdlp("""
print(json.dumps({"entries": [{"id": "bbbbbbbbbbb", "title": "Ünïcode ☔", "channel": None, "duration": 61.5,
                               "live_status": "is_live", "view_count": 12}]}))
""")
        self.ok("youtube", "search", "x", out='{"id": "bbbbbbbbbbb", "title": "Ünïcode ☔", "channel": "", '
                                              '"duration": 61.5, "live": true, "views": 12}\n'.encode())

    def test_yt_dlps_error_never_says_the_search_or_a_link(self):
        self.ytdlp("""
sys.stderr.write("WARNING: x\\nERROR: [youtube:search] query 'rain s3cret' page 1 via https://www.youtube.com/s?q=s3cret failed\\n")
sys.exit(1)
""")
        self.fails("youtube", "search", "rain", "s3cret",
                   err=b"beam: ERROR: [youtube:search] query 'the search' page 1 via the link failed\n")

    def test_an_answer_that_isnt_json(self):
        """Exit 2, as tvcommon's ValueError; only the prefix is the same (Go says it more plainly)."""
        self.ytdlp('print("notjson")\n')
        p = self.beam("youtube", "search", "rain")
        self.assertEqual((p.returncode, p.stdout), (2, b""))
        self.assertTrue(p.stderr.startswith(b"beam: "), p.stderr)
        self.assertNotIn(b"rain", p.stderr)

    def test_without_yt_dlp(self):
        self.fails("youtube", "search", "rain", err=b"beam: YouTube search needs yt-dlp\n")

    def test_a_link_isnt_searched_for(self):
        seen = self.ytdlp()
        self.fails("youtube", "search", "--stdin", input=b"https://youtu.be/dQw4w9WgXcQ?t=s3cret\n",
                   err=b"beam: that's a link, not a search: play it with beam tv youtube (a YouTube video) "
                       b"or beam cast (any other link)\n")
        self.assertFalse(seen.exists())

    def test_usage_and_stdin(self):
        self.fails("youtube", "search", err=SEARCH_USAGE)
        self.fails("youtube", "search", "--stdin", input=b"\n", err=SEARCH_USAGE)
        self.fails("youtube", "search", "--stdin", input=b"\xff\n", code=2,
                   err=b"beam: what came on stdin isn't UTF-8 text\n")
        self.fails("youtube", "search", "--stdin", input=b"a" * 20000, code=2,
                   err=b"beam: the line on stdin is longer than 16 KB\n")
        self.fails("youtube", "search", "--stdin", input=b"a" * 16384 + b"\r\rb\n", code=2,
                   err=b"beam: the line on stdin is longer than 16 KB\n")


class Play(YouTubeCase):
    """beam youtube <url|id>: DIAL starts the YouTube app and names its screen, which YouTube's
    lounge is then told to play (not reached here)."""

    def screen(self):
        return self.sim.state()["dial"]["screen"]

    def started_over_ssap_then_left(self):
        """YouTube opened from the TV's launcher, then another app over it."""
        self.ok("app", "youtube", out=b"launched YouTube\n")
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.assertIsNone(self.screen())

    def test_a_video_starts_youtube_over_dial_and_close_goes_back(self):
        out, err = self.play_until(self.screen, "a screen id from DIAL", f"https://youtu.be/{VIDEO}?t=90")
        self.assertEqual((out, err), (b"", b""))
        st = self.sim.state()
        self.assertEqual((st["app"], st["dial"]["log"]), (YT, ["POST"]))
        # what was on was noted before the wait: close goes back to it (over DIAL, which launched it)
        self.ok("close", "youtube", out=b"closed YouTube\nback to Live TV\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)

    def test_the_link_on_stdin(self):
        self.play_until(self.screen, "a screen id from DIAL", "--stdin",
                        input=f"  https://www.youtube.com/watch?v={VIDEO}  \nignored\n".encode())
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST"])

    def test_a_youtube_without_a_screen_id_is_relaunched_over_dial(self):
        self.started_over_ssap_then_left()
        out, err = self.play_until(self.screen, "a screen id from DIAL")
        st = self.sim.state()
        self.assertEqual((st["app"], st["dial"]["log"]), (YT, ["POST"]))
        self.assertNotIn(WAKING, out)
        self.ok("close", "youtube", out=b"closed YouTube\nback to Netflix\n")

    def test_one_that_wont_reattach_is_stopped_and_started_again(self):
        self.sim.set(dial_reattach=False)
        self.started_over_ssap_then_left()
        self.play_until(self.screen, "a screen id from DIAL")
        st = self.sim.state()
        self.assertEqual((st["app"], st["dial"]["log"]), (YT, ["POST", "DELETE", "POST"]))

    def test_a_screen_that_never_comes_is_given_up_on_in_time(self):
        self.sim.set(dial_screens=False)
        self.started_over_ssap_then_left()
        began = time.monotonic()
        self.fails("youtube", VIDEO, env={**NO_WOL, "LGTV_YT_DIAL": "3"},
                   err=b"lgtv: the TV's YouTube app didn't give a screen id\n")
        self.assertLess(time.monotonic() - began, 20)
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST"])

    def test_a_refused_stop_says_so(self):
        self.sim.set(dial_reattach=False, dial_stop_refused=True)
        self.started_over_ssap_then_left()
        self.fails("youtube", VIDEO, env={**NO_WOL, "LGTV_YT_DIAL": "15"},
                   err=b"lgtv: couldn't stop the TV's YouTube app over DIAL to start it again "
                       b"(HTTP Error 403: Forbidden)\n")

    def test_dial_stumbling_isnt_taken_for_the_tv_being_off(self):
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"))
        self.sim.set(dial_errors=1)
        out, err = self.play_until(self.screen, "a screen id from DIAL")
        self.assertNotIn(WAKING, out)
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST"])

    def test_a_tv_off_with_quick_start_and_dial_silent_is_woken(self):
        self.home.tvs(("living", f"lg {self.sim.host} mac={MAC}"))
        self.sim.set(quick_start=True, standby_dial=False)
        self.sim.set(power="off")
        p = self.popen("youtube", VIDEO, env=NO_WOL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        out = lg.Lines(p.stdout)
        try:
            self.assertEqual(out.next(timeout=30), WAKING)
            self.sim.set(power="on")
            lg.wait_for(lambda: self.screen() or p.poll() is not None, timeout=40, what="a screen id from DIAL")
            self.assertIsNone(p.poll(), "beam youtube ended first")
        finally:
            self.stop(p)
            p.wait(10)
            while out.next(timeout=5) is not None:
                pass
            p.stdout.close()
            p.stderr.close()
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST"])
        self.no_lgtv()

    def test_a_tv_that_is_off_with_no_mac(self):
        self.sim.set(power="off")
        self.fails("youtube", f"https://www.youtube.com/watch?v={VIDEO}", err=NOT_ON)
        self.assertEqual(self.sim.state()["dial"]["log"], [])

    def test_usage_and_links_with_no_video(self):
        for args, stdin, err in ((("a", "b"), None, PLAY_USAGE), ((), None, PLAY_USAGE),
                                 (("--stdin", "x"), b"y\n", PLAY_USAGE),
                                 (("--stdin",), b"\n", b"lgtv: nothing came on stdin\n"),
                                 (("--stdin",), b"https://example.com/x?token=s3cret\n",
                                  b"lgtv: can't find a YouTube video id in the link\n"),
                                 (("https://www.youtube.com/playlist?list=PL0123456789",), None,
                                  b"lgtv: that YouTube link is a playlist with no video picked: open a video in it "
                                  b"and copy that link\n")):
            with self.subTest(args=args):
                self.fails("youtube", *args, input=stdin, err=err)
        self.assertEqual(self.sim.state()["dial"]["log"], [])


@unittest.skipUnless(sys.platform.startswith("linux"),
                     "two simulators need two loopback addresses, and only Linux has more than 127.0.0.1")
class WhichTV(YouTubeCase):
    two_tvs = True

    def test_the_tv_named_first(self):
        self.ok("bed", "youtube", "search", "--on-tv", "rain", out=DONE, env=FAST)
        self.assertEqual([len(s.state()["launches"]) for s in self.sims()], [0, 2])
        self.ok("-t", "bedroom", "close", "youtube", out=b"closed YouTube\nback to Live TV\n")
        self.play_until(lambda: self.sim2.state()["dial"]["screen"], "bedroom's screen id", tv=("bedroom",))
        self.assertEqual([s.state()["dial"]["log"] for s in self.sims()], [[], ["POST"]])


class Speaker(YouTubeCase):
    def test_a_linked_speaker_changes_nothing_here(self):
        self.home.tvs(("living", f"lg {self.sim.host} speaker=den"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.9"\n')
        self.ok("youtube", "search", "--on-tv", "rain", out=DONE, env=FAST)


class HandedBack(YouTubeCase):
    """Another kind of TV: the bash beam does it, through that TV's tool, as before."""

    hands_back = True

    def test_another_kind_of_tv(self):
        # (Samsung's and Android TV's youtube are Go's now: core/internal/contract/samsung and
        # core/internal/contract/androidtv have them; their search --on-tv isn't)
        self.home.tvs(("living", f"lg {self.sim.host}"), ("sam", "samsung 127.0.0.9"), ("box", "dlna 127.0.0.9"),
                      ("atv", "androidtv 127.0.0.9"))
        p = self.same_both_ways("box", "youtube", VIDEO)
        self.assertEqual(p.returncode, 1)
        for tv in ("sam", "atv"):
            p = self.same_both_ways(tv, "youtube", "search", "--on-tv", "rain")
            self.assertEqual(p.returncode, 2)
        self.assertEqual(self.sim.state()["launches"], [])


def tearDownModule():
    if not sys.platform.startswith("linux"):
        lg.release_sim()


if __name__ == "__main__":
    unittest.main()
