"""beam web: the token, the action whitelist and the beam commands each action runs."""
import http.client
import importlib.util
import json
import os
import pathlib
import stat
import tempfile
import threading
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("beamweb", ROOT / ".local" / "share" / "beam" / "web.py")
web = importlib.util.module_from_spec(spec)
spec.loader.exec_module(web)

TOKEN = "t" * 32


class FakeRun:
    """Stands in for subprocess.run: records argv, answers status and tvs."""

    def __init__(self):
        self.calls = []
        self.current = "living_room"   # what `beam status` says is current (both are LGs)
        self.status_out = None          # replaces beam status's output when set

    def __call__(self, argv, **kw):
        self.calls.append(argv)
        out = ""
        if argv[-2:] == ["status", "--json"] and argv[0] == "beam":
            out = self.status_out if self.status_out is not None else json.dumps(
                {"tv": {"id": self.current, "backend": "lg", "on": True}, "tvs": [], "scenes": []})
        elif argv[-2:] == ["tvs", "--json"]:
            out = json.dumps([{"name": "living_room"}, {"name": "bedroom"}])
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

    def last(self):
        return self.run.calls[-1]

    def test_actions_run_these_commands(self):
        cases = [
            ("power", {"on": True}, ["beam", "tv", "on"]),
            ("power", {"on": False}, ["beam", "tv", "off"]),
            ("key", {"key": "ok"}, ["beam", "tv", "key", "ENTER"]),
            ("key", {"key": "back"}, ["beam", "tv", "key", "BACK"]),
            ("media", {"cmd": "pause"}, ["beam", "tv", "pause"]),
            ("volume", {"step": "up"}, ["beam", "vol", "up"]),
            ("volume", {"mute": True}, ["beam", "mute"]),
            ("volume", {"mute": False}, ["beam", "unmute"]),
            ("app", {"app": "prime"}, ["beam", "tv", "app", "prime video"]),
            ("type", {"text": "dune", "enter": True}, ["beam", "tv", "type", "--enter", "dune"]),
            ("type", {"text": "-x"}, ["beam", "tv", "type", "-x"]),
            ("youtube", {"id": "dQw4w9WgXcQ"}, ["beam", "tv", "youtube", "dQw4w9WgXcQ"]),
            ("link", {"url": "https://example.com/v"}, ["beam", "cast", "https://example.com/v"]),
            ("cast", {"cmd": "next"}, ["cast", "next"]),
            ("use", {"tv": "bedroom"}, ["beam", "use", "bedroom"]),
        ]
        for action, body, argv in cases:
            with self.subTest(action=action, body=body):
                ok, _, _ = self.beam.act(action, body)
                self.assertTrue(ok)
                self.assertEqual(self.last(), argv)

    def test_bad_arguments_are_refused_and_run_nothing(self):
        cases = [
            ("nope", {}), ("do_key", {}), ("../status", {}), ("", {}),
            ("power", {"on": "yes"}),
            ("key", {"key": "POWER"}), ("key", {}),
            ("media", {"cmd": "rm"}),
            ("volume", {"step": 50}), ("volume", {"mute": "1"}),
            ("app", {"app": "prime video"}), ("app", {"app": "netflix; rm"}),
            ("type", {"text": ""}), ("type", {"text": "a\nb"}), ("type", {"text": "x" * 301}), ("type", {"text": 5}),
            ("search", {"q": "a\x1b"}),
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
            for name in ("movie", "setup"):
                pathlib.Path(d, name).write_text("tv on\n")
            self.beam.act("scene", {"name": "movie"})
            self.assertEqual(self.last(), ["beam", "movie"])
            with self.assertRaises(web.BadRequest):
                self.beam.act("scene", {"name": "setup"})

    def test_a_pinned_page_passes_the_tv_and_speaker_and_cannot_switch(self):
        beam = web.Beam(tv="bedroom", sonos="arc", run=self.run, popen=mock.Mock(side_effect=OSError))
        beam.act("key", {"key": "up"})
        self.assertEqual(self.last(), ["beam", "-t", "bedroom", "-s", "arc", "tv", "key", "UP"])
        self.assertEqual(beam.env["BEAM_TV"], "bedroom")
        with self.assertRaises(web.BadRequest):
            beam.act("use", {"tv": "living_room"})

    def test_commands_follow_the_current_tv_unless_pinned(self):
        with mock.patch.dict(os.environ, {"BEAM_TV": "living_room", "BEAM_TV_HOST": "10.0.0.2"}):
            env = web.Beam(run=self.run).env
        self.assertNotIn("BEAM_TV", env)
        self.assertNotIn("BEAM_TV_HOST", env)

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
        self.assertEqual([a["id"] for a in s["apps"]], ["plex", "youtube", "prime", "shahid"])
        self.assertFalse(s["pinned"])


class TokenFileTests(unittest.TestCase):
    def test_kept_private_and_reused_until_renewed(self):
        with tempfile.TemporaryDirectory() as d, mock.patch.object(web, "STATE", pathlib.Path(d)):
            a = web.load_token()
            self.assertEqual(stat.S_IMODE(os.stat(pathlib.Path(d, "web-token")).st_mode), 0o600)
            self.assertGreaterEqual(len(a), 32)
            self.assertEqual(web.load_token(), a)
            self.assertNotEqual(web.load_token(new=True), a)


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

    def test_a_failed_command_says_why(self):
        with mock.patch.object(web.Beam, "call", return_value=(False, "TV at 10.0.0.2 isn't answering")):
            r, data = self.req("POST", "/api/media", '{"cmd": "play"}',
                               {"Content-Type": "application/json", "X-Beam-Token": TOKEN})
        self.assertEqual(json.loads(data), {"ok": False, "error": "TV at 10.0.0.2 isn't answering", "data": None})


if __name__ == "__main__":
    unittest.main()
