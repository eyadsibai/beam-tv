"""beam web: the token, the action whitelist and the beam commands each action runs."""
import http.client
import importlib.util
import json
import os
import pathlib
import re
import shutil
import socket
import stat
import subprocess
import tempfile
import threading
import unittest
from unittest import mock
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("beamweb", ROOT / ".local" / "share" / "beam" / "web.py")
web = importlib.util.module_from_spec(spec)
spec.loader.exec_module(web)

TOKEN = "t" * 32


class FakeRun:
    """Stands in for subprocess.run: records argv, answers status and tvs."""

    def __init__(self):
        self.calls = []
        self.inputs = []                # what each call got on stdin (None: nothing)
        self.timeouts = []
        self.current = "living_room"   # what `beam status` says is current (both are LGs)
        self.status_out = None          # replaces beam status's output when set
        self.tvs_out = None             # replaces beam tvs's output when set
        # beam apps --json: the favourites, two the TV can open
        self.apps = [{"name": "Netflix", "label": "Netflix", "id": "netflix", "available": True},
                     {"name": "Prime", "label": "Prime Video", "id": "amazon", "available": True},
                     {"name": "Shahid", "label": "Shahid", "id": "", "available": False, "reason": "not installed"}]

    def __call__(self, argv, **kw):
        self.calls.append(argv)
        self.inputs.append(kw.get("input"))
        self.timeouts.append(kw.get("timeout"))
        out = ""
        if argv[-2:] == ["status", "--json"] and argv[0] == "beam":
            out = self.status_out if self.status_out is not None else json.dumps(
                {"tv": {"id": self.current, "backend": "lg", "on": True}, "tvs": [], "scenes": []})
        elif argv[-2:] == ["apps", "--json"]:
            out = json.dumps({"tv": self.current, "kind": "lg", "checked": True, "apps": self.apps})
        elif argv[-2:] == ["tvs", "--json"]:
            out = self.tvs_out if self.tvs_out is not None else json.dumps([{"name": "living_room"}, {"name": "bedroom"}])
        elif argv[:2] == ["cast", "status"]:
            out = json.dumps({"state": "idle"})
        return mock.Mock(returncode=0, stdout=out, stderr="")


class ActionTests(unittest.TestCase):
    def setUp(self):
        scenes = tempfile.TemporaryDirectory()
        self.addCleanup(scenes.cleanup)
        patcher = mock.patch.object(web, "SCENES", pathlib.Path(scenes.name))
        patcher.start()
        self.addCleanup(patcher.stop)
        self.run = FakeRun()
        self.beam = web.Beam(run=self.run, popen=mock.Mock(side_effect=OSError))
        self.beam.spawn = lambda fn, *args: fn(*args)   # the app lookup runs here, not in a thread

    def last(self):
        return self.run.calls[-1]

    def test_actions_run_these_commands(self):
        cases = [
            ("power", {"on": True}, ["beam", "tv", "on"]),
            ("power", {"on": False}, ["beam", "tv", "off"]),
            ("sleep", {"cancel": True}, ["beam", "tv", "off", "--cancel"]),
            ("key", {"key": "ok"}, ["beam", "tv", "key", "ENTER"]),
            ("key", {"key": "back"}, ["beam", "tv", "key", "BACK"]),
            ("media", {"cmd": "pause"}, ["beam", "tv", "pause"]),
            ("volume", {"step": "up"}, ["beam", "vol", "up"]),
            ("volume", {"mute": True}, ["beam", "mute"]),
            ("volume", {"mute": False}, ["beam", "unmute"]),
            ("app", {"app": "amazon"}, ["beam", "tv", "app", "amazon"]),
            ("type", {"text": "dune", "enter": True}, ["beam", "tv", "type", "--enter", "--stdin"]),
            ("type", {"text": "-x"}, ["beam", "tv", "type", "--stdin"]),
            ("youtube", {"id": "dQw4w9WgXcQ"}, ["beam", "tv", "youtube", "--stdin"]),
            ("tvsearch", {"q": "rain"}, ["beam", "youtube", "search", "--on-tv", "--stdin"]),
            ("link", {"url": "https://example.com/v"}, ["beam", "cast", "--stdin"]),
            ("cast", {"cmd": "next"}, ["cast", "next"]),
            ("use", {"tv": "bedroom"}, ["beam", "use", "bedroom"]),
        ]
        self.beam.act("status", {})   # the app buttons come with the status
        for action, body, argv in cases:
            with self.subTest(action=action, body=body):
                ok, _, _ = self.beam.act(action, body)
                self.assertTrue(ok)
                self.assertEqual(self.last(), argv)

    def test_links_and_searches_go_on_stdin_never_in_argv(self):
        # Any program on the computer can read a command line; a link may carry a token.
        cases = [("link", {"url": "https://example.com/v?token=s3cret"}, "https://example.com/v?token=s3cret\n"),
                 ("search", {"q": "s3cret search"}, "s3cret search\n"),
                 ("tvsearch", {"q": "s3cret search"}, "s3cret search\n"),
                 ("youtube", {"id": "dQw4w9WgXcQ"}, "dQw4w9WgXcQ\n"),
                 ("type", {"text": "s3cret words"}, "s3cret words\n")]
        for action, body, sent in cases:
            with self.subTest(action=action):
                self.beam.act(action, body)
                self.assertEqual(self.run.inputs[-1], sent)
                self.assertIn("--stdin", self.last())
                for argv in self.run.calls:
                    self.assertFalse(any("s3cret" in a or "dQw4w9WgXcQ" in a for a in argv), argv)

    def test_a_broadcast_goes_to_every_tv_with_the_link_on_stdin(self):
        ok, _, _ = self.beam.act("link", {"url": "https://example.com/v?token=s3cret", "all": True})
        self.assertTrue(ok)
        self.assertEqual(self.last(), ["beam", "cast", "--all", "--stdin"])
        self.assertEqual(self.run.inputs[-1], "https://example.com/v?token=s3cret\n")
        ok, _, data = self.beam.send({"url": "https://example.com/v", "all": True})
        self.assertEqual((ok, data), (True, {"tv": None, "all": True, "mode": "now"}))
        self.assertEqual(self.last(), ["beam", "cast", "play", "--all", "--stdin"])
        with self.assertRaisesRegex(web.BadRequest, "no queue"):
            self.beam.send({"url": "https://example.com/v", "all": True, "mode": "queue"})
        self.assertTrue(self.beam.act("cast", {"cmd": "resync"})[0])  # the group's "line them up"
        self.assertEqual(self.last(), ["cast", "resync"])
        before = len(self.run.calls)
        for body in ({"url": "https://example.com/v", "all": "yes"}, {"url": "https://example.com/v", "all": 1},
                     {"url": "https://example.com/v", "all": True, "tv": "bedroom"}):
            with self.subTest(body=body):
                with self.assertRaises(web.BadRequest):
                    self.beam.send(body)
                with self.assertRaises(web.BadRequest):
                    self.beam.act("link", body)
        self.assertEqual(len(self.run.calls), before)

    def test_a_youtube_link_plays_in_the_tvs_youtube_app(self):
        # Cast through yt-dlp it plays, but without the app's account, captions and controls.
        # The whole link goes, on stdin: its start time (t=) comes along
        for url in ("https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1&token=s3cret", " https://youtu.be/dQw4w9WgXcQ\n",
                    "HTTPS://M.YOUTUBE.COM/shorts/dQw4w9WgXcQ"):
            with self.subTest(url=url):
                ok, _, _ = self.beam.act("link", {"url": url})
                self.assertTrue(ok)
                self.assertEqual(self.last(), ["beam", "tv", "youtube", "--stdin"])
                self.assertEqual(self.run.inputs[-1], url.strip() + "\n")
                # Waking an off TV (60 s) and waiting for its app (90 s) fit in it
                self.assertGreater(self.run.timeouts[-1], 150)
        ok, _, _ = self.beam.act("link", {"url": "https://vimeo.com/1?token=s3cret"})
        self.assertEqual((self.last(), self.run.inputs[-1]), (["beam", "cast", "--stdin"], "https://vimeo.com/1?token=s3cret\n"))

    def test_a_youtube_link_with_no_video_says_so_and_runs_nothing(self):
        self.beam.act("status", {})
        for url, why in (("https://www.youtube.com/playlist?list=PLs3cret", "playlist"),
                         ("https://www.youtube.com/@s3cret", "channel")):
            with self.subTest(url=url):
                before = len(self.run.calls)
                ok, msg, _ = self.beam.act("link", {"url": url})
                self.assertFalse(ok)
                self.assertIn(why, msg)
                self.assertNotIn("s3cret", msg)
                self.assertEqual(len(self.run.calls), before)

    def test_a_youtube_link_with_no_video_is_refused_on_a_tv_that_only_takes_casting_too(self):
        self.run.status_out = json.dumps({"tv": {"id": "box", "backend": "dlna"}, "tvs": [], "scenes": []})
        self.beam.act("status", {})
        for url in ("https://www.youtube.com/playlist?list=PLs3cret", "https://www.youtube.com/embed/videoseries?list=PLx",
                    "https://www.youtube.com/@s3cret?dev=abcdefghijk"):
            with self.subTest(url=url):
                before = len(self.run.calls)
                ok, msg, _ = self.beam.act("link", {"url": url})
                self.assertFalse(ok)
                self.assertNotIn("s3cret", msg)
                self.assertEqual(len(self.run.calls), before)

    def test_a_link_is_never_typed_into_the_tv(self):
        # It would land in the TV's search history: Play link plays it instead
        before = len(self.run.calls)
        with self.assertRaises(web.BadRequest):
            self.beam.act("type", {"text": "https://example.com/v?token=s3cret"})
        self.assertEqual(len(self.run.calls), before)

    def test_a_tv_that_only_takes_casting_gets_a_youtube_link_cast(self):
        self.run.status_out = json.dumps({"tv": {"id": "box", "backend": "dlna"}, "tvs": [], "scenes": []})
        self.beam.act("status", {})
        self.beam.act("link", {"url": "https://youtu.be/dQw4w9WgXcQ"})
        self.assertEqual(self.last(), ["beam", "cast", "--stdin"])

    def test_a_link_searched_for_plays(self):
        # yt-dlp would search for the words of the link and find junk
        ok, _, results = self.beam.act("search", {"q": "https://youtu.be/dQw4w9WgXcQ"})
        self.assertTrue(ok)
        self.assertEqual(results, [])
        self.assertEqual(self.last(), ["beam", "tv", "youtube", "--stdin"])
        self.assertFalse(any("ytsearch" in c for c in self.run.calls))

    def test_a_link_searched_for_on_the_tv_plays(self):
        # A link isn't words for the TV's YouTube search: it plays, as Play link would
        ok, _, _ = self.beam.act("tvsearch", {"q": "https://youtu.be/dQw4w9WgXcQ"})
        self.assertTrue(ok)
        self.assertEqual(self.last(), ["beam", "tv", "youtube", "--stdin"])
        self.assertFalse(any("--on-tv" in c for c in self.run.calls))

    def test_the_page_plays_a_link_from_either_button(self):
        page = (ROOT / ".local" / "share" / "beam" / "web.html").read_text()
        search = page[page.index("async function search()"):]
        self.assertIn("if (isLink(q)) { castLink(); return; }", search[:search.index("\n}")])
        self.assertIn('const isLink = (t) => linkKind(t) !== "";', page)
        type_text = page[page.index("async function typeText("):]
        self.assertIn("if (isLink(text)) { castLink(); return; }", type_text[:type_text.index("\n}")])
        # The Type button hides for a link; the toasts follow what the link does on this TV
        self.assertIn("$(\"do-type\").hidden = !canType || link;", page)
        # Search on TV hides for a link too, and plays one if it gets it
        self.assertIn("$(\"do-tvsearch\").hidden = !canTvSearch || link;", page)
        tv_search = page[page.index("async function searchOnTv()"):]
        self.assertIn("if (isLink(q)) { castLink(); return; }", tv_search[:tv_search.index("\n}")])
        cast_link = page[page.index("async function castLink()"):]
        cast_link = cast_link[:cast_link.index("\n}")]
        self.assertIn('if (linkKind(url) !== "youtubeNoVideo") toast(', cast_link)
        self.assertIn("opensApp(url)", cast_link)

    def test_bad_arguments_are_refused_and_run_nothing(self):
        cases = [
            ("nope", {}), ("do_key", {}), ("../status", {}), ("", {}),
            ("power", {"on": "yes"}),
            ("sleep", {}), ("sleep", {"cancel": "yes"}), ("sleep", {"in": "45m"}),
            ("key", {"key": "POWER"}), ("key", {}),
            ("media", {"cmd": "rm"}),
            ("volume", {"step": 50}), ("volume", {"mute": "1"}),
            ("app", {"app": "prime video"}), ("app", {"app": "netflix; rm"}), ("app", {"app": ""}),
            ("type", {"text": ""}), ("type", {"text": "a\nb"}), ("type", {"text": "x" * 301}), ("type", {"text": 5}),
            ("search", {"q": "a\x1b"}), ("tvsearch", {"q": "a\x1b"}), ("tvsearch", {"q": ""}),
            ("youtube", {"id": "not-an-id"}), ("youtube", {"id": "--help"}),
            ("link", {"url": "file:///etc/passwd"}), ("link", {"url": "https://a b"}), ("link", {"url": "-x"}),
            ("cast", {"cmd": "play"}), ("cast", {"cmd": "quit"}),
            ("scene", {"name": "setup"}), ("scene", {"name": "../x"}), ("scene", {"name": "movie"}),
            ("use", {"tv": "garage"}), ("use", {"tv": "-t"}),
        ]
        for action, body in cases:
            with self.subTest(action=action, body=body):
                before = [c for c in self.run.calls if "tvs" not in c]
                with self.assertRaises(web.BadRequest):
                    self.beam.act(action, body)
                self.assertEqual([c for c in self.run.calls if "tvs" not in c], before)

    def test_scenes_must_exist_and_not_shadow_a_command(self):
        with tempfile.TemporaryDirectory() as d, mock.patch.object(web, "SCENES", pathlib.Path(d)):
            for name in ("movie", "setup", "doctor"):
                pathlib.Path(d, name).write_text("tv on\n")
            self.beam.act("scene", {"name": "movie"})
            self.assertEqual(self.last(), ["beam", "movie"])
            for name in ("setup", "doctor"):
                with self.assertRaises(web.BadRequest):
                    self.beam.act("scene", {"name": name})

    def test_a_scene_named_like_a_command_gets_no_button(self):
        self.run.status_out = json.dumps({"tv": {"id": "living_room", "backend": "lg"},
                                          "scenes": [{"name": "mcp", "description": ""},
                                                     {"name": "movie", "description": "lights down"}]})
        self.assertEqual([s["name"] for s in self.beam.status()["scenes"]], ["movie"])

    def test_a_pinned_page_passes_the_tv_and_speaker_and_cannot_switch(self):
        beam = web.Beam(tv="bedroom", sonos="arc", run=self.run, popen=mock.Mock(side_effect=OSError))
        beam.act("key", {"key": "up"})
        self.assertEqual(self.last(), ["beam", "-t", "bedroom", "-s", "arc", "tv", "key", "UP"])
        self.assertEqual(beam.env["BEAM_TV"], "bedroom")
        with self.assertRaises(web.BadRequest):
            beam.act("use", {"tv": "living_room"})

    def test_commands_follow_the_current_tv_unless_pinned(self):
        with mock.patch.dict(os.environ, {"BEAM_TV": "living_room", "BEAM_TV_HOST": "10.0.0.2",
                                          "BEAM_SPEAKER": "den", "BEAM_SPEAKER_KIND": "heos"}):
            env = web.Beam(run=self.run).env
        for name in ("BEAM_TV", "BEAM_TV_HOST", "BEAM_SPEAKER", "BEAM_SPEAKER_KIND"):
            self.assertNotIn(name, env)

    def test_keys_and_text_go_through_the_pipe_on_lg(self):
        proc = mock.Mock()
        proc.poll.return_value = None
        proc.stdout = iter(())
        popen = mock.Mock(return_value=proc)
        beam = web.Beam(run=self.run, popen=popen)
        beam.status()   # learns the TV is an LG
        n = len(self.run.calls)
        beam.act("key", {"key": "left"})
        beam.act("type", {"text": "dune", "enter": True})
        self.assertEqual(popen.call_args[0][0], ["beam", "tv", "pipe"])
        self.assertEqual(popen.call_count, 1)
        self.assertEqual([c.args[0] for c in proc.stdin.write.call_args_list], ["key LEFT\n", "text dune\n", "enter\n"])
        self.assertEqual(len(self.run.calls), n)

    def pipe_beam(self):
        procs = []

        def popen(*a, **kw):
            proc = mock.Mock()
            proc.poll.return_value = None
            proc.stdout = iter(())
            procs.append(proc)
            return proc
        return web.Beam(run=self.run, popen=mock.Mock(side_effect=popen)), procs

    def test_switching_between_two_lgs_opens_a_new_pipe(self):
        beam, procs = self.pipe_beam()
        beam.status()
        beam.act("key", {"key": "up"})
        beam.act("use", {"tv": "bedroom"})
        self.assertTrue(procs[0].terminate.called)       # the pipe to the living room is closed
        self.run.current = "bedroom"
        beam.status()
        beam.act("key", {"key": "down"})
        self.assertEqual(len(procs), 2)
        self.assertEqual([c.args[0] for c in procs[1].stdin.write.call_args_list], ["key DOWN\n"])

    def test_a_switch_made_elsewhere_closes_the_pipe(self):
        beam, procs = self.pipe_beam()
        beam.status()
        beam.act("key", {"key": "up"})
        self.run.current = "bedroom"                    # switched on the bar or with beam use
        beam.forget_status()
        beam.status()
        self.assertTrue(procs[0].terminate.called)
        beam.act("key", {"key": "up"})
        self.assertEqual(len(procs), 2)

    def test_when_only_the_enter_fails_the_text_is_not_typed_again(self):
        beam, procs = self.pipe_beam()
        beam.status()
        beam.act("key", {"key": "up"})                  # opens the pipe

        def write(line):
            if line == "enter\n":
                raise BrokenPipeError
        procs[0].stdin.write.side_effect = write
        n = len(self.run.calls)
        ok, _, _ = beam.act("type", {"text": "dune", "enter": True})
        self.assertTrue(ok)
        self.assertEqual(self.run.calls[n:], [["beam", "tv", "key", "ENTER"]])

    def test_values_that_are_not_strings_are_refused(self):
        for action, body in (("key", {"key": []}), ("app", {"app": {}}), ("media", {"cmd": ["play"]}),
                             ("cast", {"cmd": 1}), ("volume", {"step": ["up"]})):
            with self.subTest(action=action):
                with self.assertRaises(web.BadRequest):
                    self.beam.act(action, body)

    def test_status_that_is_not_an_object_is_an_error(self):
        self.run.status_out = "[1, 2]"
        s = self.beam.status()
        self.assertIn("error", s)
        self.assertEqual(s["cast"], {"state": "idle"})

    def test_search_on_the_tv_says_how_it_went(self):
        # lgtv's last line: shown, the viewer left YouTube, or the TV didn't say
        for said, outcome in (("the results are on the TV: pick one with the arrows", "shown"),
                              ("you left YouTube on the TV, so the search wasn't sent again", "left"),
                              ("asked the TV's YouTube app to search; the TV didn't say what's on screen, "
                               "so check it", "unsure")):
            with self.subTest(outcome=outcome), mock.patch.object(self.beam, "beam", return_value=(True, said)):
                self.assertEqual(self.beam.act("tvsearch", {"q": "rain"}), (True, "", {"outcome": outcome}))
        with mock.patch.object(self.beam, "beam", return_value=(False, "lgtv: the TV doesn't answer")):
            self.assertEqual(self.beam.act("tvsearch", {"q": "rain"}), (False, "lgtv: the TV doesn't answer", None))

    def test_scenes_named_like_commands_are_tvcommons_command_words(self):
        self.assertIs(web.BUILTINS, web.tvcommon.COMMAND_WORDS)

    def test_search_keeps_only_videos(self):
        lines = "\n".join([json.dumps({"id": "dQw4w9WgXcQ", "title": "a", "channel": "c", "duration": 212}),
                           "not json", json.dumps({"id": "x"})])
        self.run.calls.clear()
        with mock.patch.object(self.beam, "beam", return_value=(True, lines)):
            ok, _, data = self.beam.act("search", {"q": "rick"})
        self.assertEqual(data, [{"id": "dQw4w9WgXcQ", "title": "a", "channel": "c", "duration": 212}])

    def test_status_adds_casting_and_the_apps(self):
        ok, _, s = self.beam.act("status", {})
        self.assertEqual(s["cast"], {"state": "idle"})
        self.assertEqual(s["apps"], [{"id": "netflix", "label": "Netflix"}, {"id": "amazon", "label": "Prime Video"}])
        self.assertFalse(s["pinned"])

    def test_apps_are_asked_for_the_tv_the_status_named(self):
        self.beam.act("status", {})
        self.assertIn(["beam", "-t", "living_room", "apps", "--json"], self.run.calls)
        # beam answering for another TV (it changed in between): those buttons aren't shown
        self.beam.forget_status()
        self.run.current = "bedroom"
        real = self.run.__call__

        def other_tv(argv, **kw):
            r = real(argv, **kw)
            if argv[-2:] == ["apps", "--json"]:
                r.stdout = json.dumps({"tv": "living_room", "apps": self.run.apps})
            return r
        self.beam.run_ = other_tv
        _, _, s = self.beam.act("status", {})
        self.assertEqual(s["apps"], [])

    def test_an_old_tvs_late_answer_is_dropped(self):
        self.beam.act("status", {})
        gen = self.beam.apps_gen
        self.beam.forget_status()
        self.run.current, self.run.apps = "bedroom", []
        self.beam.act("status", {})
        self.run.current = "living_room"   # what the old lookup was answered with
        self.run.apps = [{"name": "Plex", "label": "Plex", "id": "plex", "available": True}]
        # the old TV's lookup finishing late: neither it nor the new TV gets the other's buttons
        self.assertEqual(self.beam.load_apps(("lg", "living_room"), gen), [])
        self.assertEqual(self.beam.apps, [])
        self.run.current, self.run.apps = "bedroom", [{"name": "Plex", "label": "Plex", "id": "plex", "available": True}]
        self.beam.apps_at = 0.0
        self.assertEqual(self.beam.load_apps(("lg", "bedroom"), self.beam.apps_gen)[0]["id"], "plex")
        self.assertEqual(self.beam.load_apps(("lg", "living_room"), gen), [])   # not bedroom's

    def test_apps_are_asked_again_when_the_tv_changes_or_after_a_minute(self):
        def asks():
            return sum(c[-2:] == ["apps", "--json"] for c in self.run.calls)
        self.beam.act("status", {})
        self.beam.forget_status()
        self.beam.act("status", {})
        self.assertEqual(asks(), 1)
        self.run.current = "bedroom"
        self.run.apps = []
        self.beam.forget_status()
        _, _, s = self.beam.act("status", {})
        self.assertEqual((asks(), s["apps"]), (2, []))
        with self.assertRaises(web.BadRequest):   # the other TV's button is gone
            self.beam.act("app", {"app": "netflix"})
        self.beam.apps_at -= web.APPS_EVERY + 1
        self.beam.forget_status()
        self.run.apps = [{"name": "Plex", "label": "Plex", "id": "plex", "available": True}]
        self.beam.act("status", {})
        _, _, s = self.beam.act("status", {})
        self.assertEqual((asks(), s["apps"]), (3, [{"id": "plex", "label": "Plex"}]))

    def test_the_first_lookup_doesnt_hold_up_the_status(self):
        started = []
        self.beam.spawn = lambda fn, *args: started.append((fn, args))
        _, _, s = self.beam.act("status", {})
        self.assertEqual((s["apps"], len(started)), ([], 1))   # the status comes back at once
        self.assertFalse(any(c[-2:] == ["apps", "--json"] for c in self.run.calls))
        fn, args = started[0]
        fn(*args)
        self.beam.forget_status()
        _, _, s = self.beam.act("status", {})
        self.assertEqual([a["id"] for a in s["apps"]], ["netflix", "amazon"])

    def test_an_unchecked_list_is_asked_again_once_the_tv_answers(self):
        def asks():
            return sum(c[-2:] == ["apps", "--json"] for c in self.run.calls)
        real = self.run.__call__

        def unchecked(argv, **kw):
            r = real(argv, **kw)
            if argv[-2:] == ["apps", "--json"]:
                r.stdout = json.dumps({"tv": self.run.current, "checked": False, "apps": []})
            return r
        self.beam.run_ = unchecked
        self.run.status_out = json.dumps({"tv": {"id": "living_room", "backend": "lg", "reachable": False},
                                          "tvs": [], "scenes": []})
        self.beam.act("status", {})
        self.beam.forget_status()
        self.beam.act("status", {})
        self.assertEqual(asks(), 1)   # still away: not asked again within the minute
        self.run.status_out = json.dumps({"tv": {"id": "living_room", "backend": "lg", "reachable": True},
                                          "tvs": [], "scenes": []})
        self.beam.forget_status()
        self.beam.act("status", {})
        self.assertEqual(asks(), 2)   # it answers now: asked at once
        self.beam.forget_status()
        self.beam.act("status", {})
        self.assertEqual(asks(), 2)   # answers but can't list: not again within the minute

    def test_odd_output_from_beam_apps_is_no_buttons_and_asked_again_later(self):
        real = self.run.__call__
        for odd in ('{"tv": "living_room", "apps": 5}', '[1, 2]', 'nonsense', '{"apps": [5, "x", {"id": 3}]}'):
            with self.subTest(odd=odd):
                def run(argv, odd=odd, **kw):
                    r = real(argv, **kw)
                    if argv[-2:] == ["apps", "--json"]:
                        r.stdout = odd
                    return r
                beam = web.Beam(run=run, popen=mock.Mock(side_effect=OSError))
                beam.spawn = lambda fn, *args: fn(*args)
                _, _, s = beam.act("status", {})
                self.assertFalse(beam.apps_loading)
                self.assertEqual(s["apps"], [])


    def test_a_tv_over_hdmi_cec_has_no_apps_and_keys_go_through_its_pipe(self):
        self.run.status_out = json.dumps({"tv": {"id": "desk", "backend": "cec", "on": True}, "tvs": [], "scenes": []})
        beam, procs = self.pipe_beam()
        ok, _, s = beam.act("status", {})
        self.assertEqual(s["apps"], [])
        beam.act("key", {"key": "ok"})
        self.assertEqual([c.args[0] for c in procs[0].stdin.write.call_args_list], ["key ENTER\n"])

class SendTests(unittest.TestCase):
    """POST /cast's work: which cast command, which TV, and the link only ever on stdin."""

    def setUp(self):
        self.run = FakeRun()
        self.beam = web.Beam(run=self.run, popen=mock.Mock(side_effect=OSError))

    def casts(self):
        return [(c, i) for c, i in zip(self.run.calls, self.run.inputs, strict=True) if "cast" in c]

    def test_now_or_queue_on_the_current_or_a_named_tv(self):
        link = "https://www.youtube.com/watch?v=aqz-KE-bpKQ&list=PL1&token=s3cret"
        cases = [({}, ["beam", "cast", "play", "--stdin"]),
                 ({"mode": "now"}, ["beam", "cast", "play", "--stdin"]),
                 ({"mode": "queue"}, ["beam", "cast", "add", "--stdin"]),
                 ({"tv": "bedroom"}, ["beam", "-t", "bedroom", "cast", "play", "--stdin"]),
                 ({"tv": "", "mode": "queue"}, ["beam", "cast", "add", "--stdin"])]
        for extra, argv in cases:
            with self.subTest(extra=extra):
                ok, _, data = self.beam.send({"url": link, **extra})
                self.assertTrue(ok)
                self.assertEqual(self.casts()[-1], (argv, link + "\n"))
                self.assertEqual(data["mode"], extra.get("mode", "now"))
        for argv in self.run.calls:
            self.assertFalse(any("s3cret" in a or "youtube" in a for a in argv), argv)

    def test_a_youtube_start_sets_t_and_keeps_the_rest_of_the_link(self):
        cases = [("https://www.youtube.com/watch?v=aqz-KE-bpKQ", 90, "https://www.youtube.com/watch?v=aqz-KE-bpKQ&t=90"),
                 ("https://youtu.be/aqz-KE-bpKQ?t=5&si=x%20y", 75, "https://youtu.be/aqz-KE-bpKQ?si=x%20y&t=75"),
                 ("https://m.youtube.com/watch?start=3&v=aqz-KE-bpKQ#c", 0, "https://m.youtube.com/watch?v=aqz-KE-bpKQ#c")]
        for url, start, sent in cases:
            with self.subTest(url=url):
                self.beam.send({"url": url, "start": start})
                self.assertEqual(self.run.inputs[-1], sent + "\n")

    def test_bad_requests_run_nothing(self):
        cases = [{}, {"url": 5}, {"url": ""}, {"url": "file:///etc/passwd"}, {"url": "javascript:alert(1)"},
                 {"url": "ftp://example.com/v.mp4"}, {"url": "-x"}, {"url": "https://"}, {"url": "http://[::1"},
                 {"url": "https://a b"}, {"url": "https://a\nhttps://b"}, {"url": "https://a\u2028b"},
                 {"url": "https://a/\x00"}, {"url": "https://a/" + "x" * 2000},
                 {"url": "https://a/", "mode": "later"}, {"url": "https://a/", "mode": ["now"]},
                 {"url": "https://a/", "tv": "garage"}, {"url": "https://a/", "tv": "-t"}, {"url": "https://a/", "tv": 3},
                 {"url": "https://a/", "tv": False}, {"url": "https://a/", "mode": None},
                 {"url": "https://a/", "start": 30}, {"url": "https://youtu.be/x", "start": -1},
                 {"url": "https://youtu.be/x", "start": "30"}, {"url": "https://youtu.be/x", "start": True},
                 {"url": "https://youtu.be/x", "start": 1.5}, {"url": "https://youtu.be/x", "start": 10 ** 6}]
        for body in cases:
            with self.subTest(body=body), self.assertRaises(web.BadRequest):
                self.beam.send(body)
        self.assertEqual(self.casts(), [])

    def test_a_pinned_server_casts_to_its_tv(self):
        beam = web.Beam(tv="living_room", run=self.run)
        beam.send({"url": "https://example.com/v.mp4"})
        beam.send({"url": "https://example.com/v.mp4", "tv": "living_room"})
        self.assertEqual([c for c, _ in self.casts()],
                         [["beam", "-t", "living_room", "cast", "play", "--stdin"]] * 2)
        with self.assertRaises(web.BadRequest):
            beam.send({"url": "https://example.com/v.mp4", "tv": "bedroom"})

    def test_what_cast_says_when_it_fails(self):
        with mock.patch.object(web.Beam, "call", return_value=(False, "yt-dlp: Unsupported URL")):
            self.assertEqual(self.beam.send({"url": "https://example.com/"})[:2], (False, "yt-dlp: Unsupported URL"))

    def test_the_tv_list(self):
        self.run.tvs_out = json.dumps([{"name": "living_room", "kind": "lg", "host": "10.0.0.2", "current": True},
                                       {"name": "bedroom", "kind": "androidtv"}, {"kind": "odd"}, "x"])
        ok, _, data = self.beam.tv_list()
        self.assertTrue(ok)
        self.assertEqual(data, {"tvs": [{"name": "living_room", "kind": "lg", "current": True},
                                        {"name": "bedroom", "kind": "androidtv", "current": False}], "pinned": ""})
        self.run.tvs_out = "not json"
        self.assertFalse(self.beam.tv_list()[0])


class TokenFileTests(unittest.TestCase):
    def test_kept_private_and_reused_until_renewed(self):
        with tempfile.TemporaryDirectory() as d, mock.patch.object(web, "STATE", pathlib.Path(d)):
            a = web.load_token()
            self.assertEqual(stat.S_IMODE(os.stat(pathlib.Path(d, "web-token")).st_mode), 0o600)
            self.assertGreaterEqual(len(a), 32)
            self.assertEqual(web.load_token(), a)
            self.assertNotEqual(web.load_token(new=True), a)
            self.assertEqual(os.listdir(d), ["web-token"])   # no temporary file left
            self.assertEqual(stat.S_IMODE(os.stat(pathlib.Path(d, "web-token")).st_mode), 0o600)

    def test_a_running_server_takes_a_new_token(self):
        with tempfile.TemporaryDirectory() as d, mock.patch.object(web, "STATE", pathlib.Path(d)):
            old = web.load_token()
            token = web.Token(old, pathlib.Path(d, "web-token"))
            self.assertEqual(token.get(), old)
            new = web.load_token(new=True)   # what a second `beam web --new-token` does
            self.assertEqual(token.get(), new)
            os.remove(pathlib.Path(d, "web-token"))   # a missing file keeps the token in use
            self.assertEqual(token.get(), new)
        self.assertEqual(web.Token("x" * 32).get(), "x" * 32)


class LinkTests(unittest.TestCase):
    def test_a_wildcard_address_prints_the_lan_address(self):
        with mock.patch.object(web, "lan_address", return_value="192.168.1.5"):
            for host in ("0.0.0.0", "::"):
                self.assertEqual(web.link_for(host, 8770, "k"), "http://192.168.1.5:8770/?t=k")
            self.assertEqual(web.link_for("10.0.0.2", 80, "k"), "http://10.0.0.2:80/?t=k")
            self.assertEqual(web.link_for("fd00::5", 80, "k"), "http://[fd00::5]:80/?t=k")

    def test_an_ipv6_address_listens_on_ipv6(self):
        try:
            server = web.make_server("::1", 0, web.make_handler(web.Beam(run=FakeRun()), TOKEN))
        except OSError:
            self.skipTest("no IPv6 here")
        self.addCleanup(server.server_close)
        self.assertEqual(server.socket.family, socket.AF_INET6)
        self.assertTrue(server.daemon_threads)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.shutdown)
        self.assertTrue(web.running_there("::1", server.server_address[1]))

    def test_a_second_new_token_signs_the_running_servers_phones_out(self):
        with tempfile.TemporaryDirectory() as d, mock.patch.object(web, "STATE", pathlib.Path(d)), \
                mock.patch.object(web, "show_link") as show:
            old = web.load_token()
            handler = web.make_handler(web.Beam(run=FakeRun()), web.Token(old, pathlib.Path(d, "web-token")))
            server = web.make_server("127.0.0.1", 0, handler)
            self.addCleanup(server.server_close)
            threading.Thread(target=server.serve_forever, daemon=True).start()
            self.addCleanup(server.shutdown)
            port = server.server_address[1]

            def status(t):
                c = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
                c.request("POST", "/api/status", "{}", {"Content-Type": "application/json", "X-Beam-Token": t})
                code = c.getresponse().status
                c.close()
                return code

            self.assertEqual(status(old), 200)
            with mock.patch("builtins.print"):
                web.main(["--host", "127.0.0.1", "--port", str(port), "--new-token"])
            new = pathlib.Path(d, "web-token").read_text().strip()
            self.assertNotEqual(new, old)
            self.assertEqual(show.call_args.args[0], f"http://127.0.0.1:{port}/?t={new}")
            self.assertEqual((status(old), status(new)), (403, 200))


class ServerTests(unittest.TestCase):
    def setUp(self):
        self.run = FakeRun()
        beam = web.Beam(run=self.run, popen=mock.Mock(side_effect=OSError))
        self.server = web.http.server.ThreadingHTTPServer(("127.0.0.1", 0), web.make_handler(beam, TOKEN))
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)

    def req(self, method, path, body=None, headers=None):
        c = http.client.HTTPConnection("127.0.0.1", self.server.server_address[1], timeout=5)
        c.request(method, path, body=body, headers=headers or {})
        r = c.getresponse()
        data = r.read()
        c.close()
        return r, data

    def test_the_page_needs_the_link(self):
        r, _ = self.req("GET", "/")
        self.assertEqual(r.status, 403)
        r, _ = self.req("GET", "/?t=wrong")
        self.assertEqual(r.status, 403)
        r, _ = self.req("GET", f"/?t={TOKEN}")
        self.assertEqual(r.status, 303)
        self.assertEqual(r.getheader("Location"), "/")
        cookie = r.getheader("Set-Cookie")
        for part in ("HttpOnly", "SameSite=Strict", f"beam_web={TOKEN}"):
            self.assertIn(part, cookie)
        r, page = self.req("GET", "/", headers={"Cookie": f"beam_web={TOKEN}"})
        self.assertEqual(r.status, 200)
        self.assertIn(b"<title>Beam</title>", page)
        self.assertIn("default-src 'none'", r.getheader("Content-Security-Policy"))

    def test_the_manifest_and_icon_are_public(self):
        r, data = self.req("GET", "/manifest.webmanifest")
        self.assertEqual((r.status, json.loads(data)["start_url"]), (200, "/"))
        self.assertEqual(r.getheader("Cache-Control"), "no-store")
        # A signed-in phone's home-screen app starts from the link (iPhones keep its cookies apart)
        r, data = self.req("GET", "/manifest.webmanifest", headers={"Cookie": f"beam_web={TOKEN}"})
        self.assertEqual(json.loads(data)["start_url"], f"/?t={TOKEN}")
        r, data = self.req("GET", "/manifest.webmanifest", headers={"Cookie": "beam_web=nope"})
        self.assertEqual(json.loads(data)["start_url"], "/")
        self.assertEqual(self.req("GET", "/icon.svg")[0].status, 200)
        self.assertEqual(self.req("GET", "/web.py")[0].status, 404)

    def test_the_api_needs_the_token_and_json(self):
        body = json.dumps({"key": "ok"})
        js = {"Content-Type": "application/json"}
        r, _ = self.req("POST", "/api/key", body, js)
        self.assertEqual(r.status, 403)
        r, _ = self.req("POST", "/api/key", body, {**js, "Cookie": "beam_web=nope"})
        self.assertEqual(r.status, 403)
        r, _ = self.req("POST", "/api/key", "key=ok",
                        {"Content-Type": "application/x-www-form-urlencoded", "Cookie": f"beam_web={TOKEN}"})
        self.assertEqual(r.status, 415)
        self.assertEqual(self.run.calls, [])
        r, data = self.req("POST", "/api/key", body, {**js, "Cookie": f"other=1; beam_web={TOKEN}"})
        self.assertEqual((r.status, json.loads(data)["ok"]), (200, True))
        r, data = self.req("POST", "/api/key", body, {**js, "X-Beam-Token": TOKEN})
        self.assertEqual(r.status, 200)
        self.assertEqual(self.run.calls, [["beam", "tv", "key", "ENTER"]] * 2)

    def test_bad_requests_are_400(self):
        h = {"Content-Type": "application/json", "X-Beam-Token": TOKEN}
        for path, body in (("/api/key", '{"key": "POWER"}'), ("/api/nope", "{}"), ("/api/key", "[1]"),
                           ("/api/key", "{"), ("/api/key", '{"key": []}'), ("/api/app", '{"app": {}}')):
            with self.subTest(path=path, body=body):
                self.assertEqual(self.req("POST", path, body, h)[0].status, 400)
        self.assertEqual(self.req("POST", "/api/key", "x" * 9000, h)[0].status, 413)

    def test_a_silent_or_short_request_is_dropped(self):
        handler = web.make_handler(web.Beam(run=self.run), TOKEN)
        self.assertEqual(handler.timeout, 10)
        handler.timeout = 0.3
        server = web.make_server("127.0.0.1", 0, handler)
        self.addCleanup(server.server_close)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.shutdown)
        short = (f"POST /api/status HTTP/1.1\r\nContent-Type: application/json\r\nX-Beam-Token: {TOKEN}\r\n"
                 "Content-Length: 100\r\n\r\n{}").encode()
        for sent in (b"", b"GET / HT", short):
            with self.subTest(sent=sent), socket.create_connection(server.server_address, timeout=5) as s:
                s.sendall(sent)
                self.assertEqual(s.recv(100), b"")   # closed by the server, not the 5s timeout here
        self.assertEqual(self.run.calls, [])

    def test_a_failed_command_says_why(self):
        with mock.patch.object(web.Beam, "call", return_value=(False, "TV at 10.0.0.2 isn't answering")):
            r, data = self.req("POST", "/api/media", '{"cmd": "play"}',
                               {"Content-Type": "application/json", "X-Beam-Token": TOKEN})
        self.assertEqual(json.loads(data), {"ok": False, "error": "TV at 10.0.0.2 isn't answering", "data": None})


    # ---- /cast and /tvs: the extension and the bookmarklet ----
    EXT = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"

    def cast_calls(self):
        return [c for c in self.run.calls if "cast" in c]

    def test_an_extension_may_preflight_and_read_the_answers(self):
        for origin in (self.EXT, "moz-extension://0b7f6a2e-8c3d-4f5e-9a1b-2c3d4e5f6a7b"):
            with self.subTest(origin=origin):
                r, _ = self.req("OPTIONS", "/cast", headers={
                    "Origin": origin, "Access-Control-Request-Method": "POST",
                    "Access-Control-Request-Headers": "content-type,x-beam-token",
                    "Access-Control-Request-Private-Network": "true"})
                self.assertEqual(r.status, 204)
                self.assertEqual(r.getheader("Access-Control-Allow-Origin"), origin)
                self.assertEqual(r.getheader("Access-Control-Allow-Headers"), "Content-Type, X-Beam-Token")
                self.assertEqual(r.getheader("Access-Control-Allow-Private-Network"), "true")
                self.assertIsNone(r.getheader("Access-Control-Allow-Credentials"))
                r, data = self.req("GET", "/tvs", headers={"Origin": origin, "X-Beam-Token": TOKEN})
                self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin")), (200, origin))
                self.assertEqual([t["name"] for t in json.loads(data)["data"]["tvs"]], ["living_room", "bedroom"])

    def test_a_web_page_gets_no_cors_and_is_refused(self):
        for origin in ("https://evil.example", "null", "http://chrome-extension.example", "chrome-extension://a/b"):
            with self.subTest(origin=origin):
                r, _ = self.req("OPTIONS", "/cast", headers={"Origin": origin, "Access-Control-Request-Method": "POST"})
                self.assertEqual(r.status, 403)
                self.assertIsNone(r.getheader("Access-Control-Allow-Origin"))
                # Even with the key (a leaked one), another site can't cast
                r, _ = self.req("POST", "/cast", json.dumps({"url": "https://example.com/"}),
                                {"Origin": origin, "Content-Type": "application/json", "X-Beam-Token": TOKEN})
                self.assertEqual(r.status, 403)
                self.assertIsNone(r.getheader("Access-Control-Allow-Origin"))
        self.assertEqual(self.req("OPTIONS", "/api/key", headers={"Origin": self.EXT})[0].status, 403)
        self.assertEqual(self.cast_calls(), [])

    def test_cast_needs_the_key_in_a_header_from_an_extension(self):
        body = json.dumps({"url": "https://example.com/v.mp4"})
        h = {"Origin": self.EXT, "Content-Type": "application/json"}
        for extra in ({}, {"X-Beam-Token": "wrong"}, {"Cookie": f"beam_web={TOKEN}"}):
            with self.subTest(extra=extra):
                r, data = self.req("POST", "/cast", body, {**h, **extra})
                self.assertEqual(r.status, 403)
                self.assertEqual(r.getheader("Access-Control-Allow-Origin"), self.EXT)   # so it can say why
                self.assertIn("pairing rejected", json.loads(data)["error"])
        self.assertEqual(self.req("GET", "/tvs", headers={"Origin": self.EXT})[0].status, 403)
        self.assertEqual(self.cast_calls(), [])
        r, data = self.req("POST", "/cast", body, {**h, "X-Beam-Token": TOKEN})
        self.assertEqual((r.status, json.loads(data)["ok"]), (200, True))
        self.assertEqual(self.cast_calls(), [["beam", "cast", "play", "--stdin"]])

    def test_the_send_page_uses_the_cookie_from_the_same_origin(self):
        port = self.server.server_address[1]
        r, page = self.req("GET", "/send")
        self.assertEqual(r.status, 200)
        self.assertIn(b"<title>Send to TV</title>", page)
        self.assertIn("connect-src 'self'", r.getheader("Content-Security-Policy"))
        self.assertEqual(r.getheader("X-Frame-Options"), "DENY")
        same = {"Origin": f"http://127.0.0.1:{port}", "Content-Type": "application/json"}
        body = json.dumps({"url": "https://example.com/v.mp4", "mode": "queue"})
        self.assertEqual(self.req("POST", "/cast", body, same)[0].status, 403)
        r, data = self.req("POST", "/cast", body, {**same, "Cookie": f"beam_web={TOKEN}"})
        self.assertEqual((r.status, json.loads(data)["ok"]), (200, True))
        self.assertIsNone(r.getheader("Access-Control-Allow-Origin"))
        self.assertEqual(self.req("GET", "/tvs", headers={"Cookie": f"beam_web={TOKEN}"})[0].status, 200)
        self.assertEqual(self.cast_calls(), [["beam", "cast", "add", "--stdin"]])

    def test_a_link_in_the_address_is_refused(self):
        h = {"Origin": self.EXT, "Content-Type": "application/json", "X-Beam-Token": TOKEN}
        for path in ("/cast?url=https%3A%2F%2Fexample.com%2F", "/cast?t=" + TOKEN, "/tvs?x=1"):
            with self.subTest(path=path):
                method = "GET" if path.startswith("/tvs") else "POST"
                r, data = self.req(method, path, json.dumps({"url": "https://example.com/"}), h)
                self.assertEqual(r.status, 400)
                self.assertIn("JSON body", json.loads(data)["error"])
        self.assertEqual(self.cast_calls(), [])

    def test_bad_cast_requests_are_400_with_cors(self):
        h = {"Origin": self.EXT, "Content-Type": "application/json", "X-Beam-Token": TOKEN}
        for body in ('{"url": "file:///etc/passwd"}', '{"url": "https://a/", "mode": "soon"}', "[1]", "{"):
            with self.subTest(body=body):
                r, data = self.req("POST", "/cast", body, h)
                self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin")), (400, self.EXT))
                self.assertFalse(json.loads(data)["ok"])
        r, _ = self.req("POST", "/cast", "url=https://a/", {**h, "Content-Type": "text/plain"})
        self.assertEqual(r.status, 415)
        self.assertEqual(self.cast_calls(), [])

@unittest.skipUnless(shutil.which("node"), "needs node")
class PageTests(unittest.TestCase):
    def test_lists_are_rebuilt_only_when_they_change(self):
        page = (ROOT / ".local" / "share" / "beam" / "web.html").read_text()
        render = page[page.index("function render"):page.index("async function poll")]
        self.assertNotIn("replaceChildren", render)   # the lists go through rebuild
        start = page.index("const built = {};")
        code = page[start:page.index("function render", start)]
        script = code + """
const box = { n: 0, replaceChildren(...k) { this.n++; this.kids = k; } };
const $ = () => box;
const make = (t) => t.id;
rebuild("tvs", [{id: "a", current: true}, {id: "b"}], (t) => [t.id, !!t.current], make);
rebuild("tvs", [{id: "a", current: true}, {id: "b"}], (t) => [t.id, !!t.current], make);
const same = box.n;
rebuild("tvs", [{id: "a"}, {id: "b", current: true}], (t) => [t.id, !!t.current], make);
console.log(JSON.stringify([same, box.n, box.kids]));
"""
        out = subprocess.run(["node", "-e", script], capture_output=True, text=True, check=True).stdout
        self.assertEqual(json.loads(out), [1, 2, ["a", "b"]])


class BuiltinsTests(unittest.TestCase):
    def test_builtins_are_the_bash_beams_commands(self):
        # A scene named like a command can't be run (beam runs the command), so web must
        # refuse every word the bash beam's is_command takes (but the help flags, which
        # can't name a scene anyway)
        src = (ROOT / ".local" / "bin" / "beam").read_text(encoding="utf-8")
        words = re.search(r"^is_command\(\) {\n  \[\[ \$1 == @\(([^)]*)\) \]\]", src, re.M).group(1).split("|")
        self.assertEqual(web.BUILTINS - {"-h", "--help"}, set(words) - {"", "-h", "--help"})


if __name__ == "__main__":
    unittest.main()
