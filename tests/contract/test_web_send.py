"""Contract: `beam web`'s /cast and /tvs, the endpoints the Send to TV browser extension and
the bookmarklet use (#112).

These run the real `beam web` (beam, then its server) as a subprocess in a scratch home, over
HTTP on 127.0.0.1, with a stub `cast` first on PATH that records its arguments, what came on
its stdin and the TV beam picked. No TV is reached: the config's TVs are on TEST-NET
addresses, and nothing but the stub ever runs for them. With BEAM_IMPL=go, beam-core
is the server, and runs the same beam.
"""
import http.client
import json
import os
import shutil
import subprocess
import sys
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402

ROOT = harness.ROOT
EXT = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"

CONFIG = '''BEAM_TV=living
BEAM_TV_living="lg 192.0.2.20"
BEAM_TV_bedroom="androidtv 192.0.2.31"
'''

STUB_CAST = f'''#!{sys.executable}
import json, os, sys
data = sys.stdin.read()
with open(os.environ["CAST_STUB_LOG"], "a") as f:
    f.write(json.dumps({{"argv": sys.argv[1:], "stdin": data, "tv": os.environ.get("BEAM_TV", "")}}) + "\\n")
if "fail.example" in data:
    print("cast: yt-dlp can't play this link", file=sys.stderr)
    sys.exit(1)
'''


@unittest.skipUnless(shutil.which("bash"), "needs bash")
class WebSendContract(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.home = harness.Home()
        h = cls.home
        h.config.write_text(CONFIG)
        (h.bin / "beam").symlink_to(ROOT / ".local" / "bin" / "beam")
        cast = h.bin / "cast"
        cast.write_text(STUB_CAST)
        cast.chmod(0o755)
        cls.log = h.root / "cast.log"
        # The scratch bin comes first, and shadows every other Beam tool with one that fails,
        # so nothing installed on this machine can reach a TV; the system's tools are still found
        for tool in ("lgtv", "samsungtv", "androidtv", "cectv", "dlna", "tv-screen", "chromecast",
                     *(["beam-core"] if harness.IMPL != "go" else [])):
            (h.bin / tool).write_text("#!/bin/sh\necho \"$0: not in this test\" >&2\nexit 99\n")
            (h.bin / tool).chmod(0o755)
        if harness.IMPL == "go":
            (h.bin / "beam-core").symlink_to(harness.core())
        dirs = [str(h.bin)] + h.env.get("PATH", "").split(os.pathsep)
        cls.env = {**h.env, "PATH": os.pathsep.join(dict.fromkeys(dirs)), "CAST_STUB_LOG": str(cls.log)}
        cls.port = harness.free_port()
        cls.proc = subprocess.Popen([str(h.bin / "beam"), "web", "--host", "127.0.0.1", "--port", str(cls.port)],
                                    env=cls.env, cwd=h.root, stdin=subprocess.DEVNULL,
                                    stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        token = h.root / "state" / "beam" / "web-token"
        for _ in range(100):
            if token.exists() and cls.answers():
                break
            if cls.proc.poll() is not None:
                raise RuntimeError("beam web exited: " + cls.proc.stderr.read().decode(errors="replace"))
            time.sleep(0.1)
        else:
            cls.tearDownClass()
            raise RuntimeError("beam web didn't start")
        cls.token = token.read_text().strip()

    @classmethod
    def answers(cls):
        try:
            c = http.client.HTTPConnection("127.0.0.1", cls.port, timeout=2)
            c.request("GET", "/icon.svg")
            ok = c.getresponse().status == 200
            c.close()
            return ok
        except OSError:
            return False

    @classmethod
    def tearDownClass(cls):
        cls.proc.terminate()
        try:
            cls.proc.wait(10)
        except subprocess.TimeoutExpired:
            cls.proc.kill()
            cls.proc.wait()
        cls.proc.stderr.close()
        cls.home.cleanup()

    def setUp(self):
        self.log.write_text("")

    def casts(self):
        return [json.loads(line) for line in self.log.read_text().splitlines()]

    def req(self, method, path, body=None, headers=None):
        c = http.client.HTTPConnection("127.0.0.1", self.port, timeout=30)
        c.request(method, path, body=body, headers=headers or {})
        r = c.getresponse()
        data = r.read()
        c.close()
        return r, json.loads(data) if data and r.getheader("Content-Type") == "application/json" else data

    def cast(self, body, token=True, origin=EXT, path="/cast"):
        h = {"Content-Type": "application/json", "Origin": origin}
        if token:
            h["X-Beam-Token"] = self.token if token is True else token
        return self.req("POST", path, json.dumps(body), h)

    def test_the_key_is_needed(self):
        for token in (False, "wrong-key-wrong-key-wrong"):
            with self.subTest(token=token):
                r, j = self.cast({"url": "https://example.com/v.mp4"}, token=token)
                self.assertEqual(r.status, 403)
                self.assertEqual(j, {"ok": False, "error": "pairing rejected: the key is wrong or out of date"})
                self.assertEqual(r.getheader("Access-Control-Allow-Origin"), EXT)
        r, _ = self.req("GET", "/tvs", headers={"Origin": EXT})
        self.assertEqual(r.status, 403)
        # A web page, even with the key
        r, _ = self.cast({"url": "https://example.com/v.mp4"}, origin="https://evil.example")
        self.assertEqual(r.status, 403)
        self.assertIsNone(r.getheader("Access-Control-Allow-Origin"))
        self.assertEqual(self.casts(), [])

    def test_play_now_or_add_to_the_queue_with_the_link_on_stdin(self):
        link = "https://www.youtube.com/watch?v=aqz-KE-bpKQ&token=s3cret"
        r, j = self.cast({"url": link})
        self.assertEqual((r.status, j), (200, {"ok": True, "error": "", "data": {"tv": None, "mode": "now"}}))
        r, j = self.cast({"url": link, "mode": "queue"})
        self.assertEqual((r.status, j), (200, {"ok": True, "error": "", "data": {"tv": None, "mode": "queue"}}))
        self.assertEqual(self.casts(), [{"argv": ["play", "--stdin"], "stdin": link + "\n", "tv": "living"},
                                        {"argv": ["add", "--stdin"], "stdin": link + "\n", "tv": "living"}])

    def test_which_tv(self):
        r, j = self.cast({"url": "https://example.com/v.mp4", "tv": "bedroom"})
        self.assertEqual((r.status, j["data"]), (200, {"tv": "bedroom", "mode": "now"}))
        self.assertEqual(self.casts(), [{"argv": ["play", "--stdin"], "stdin": "https://example.com/v.mp4\n",
                                         "tv": "bedroom"}])
        r, j = self.cast({"url": "https://example.com/v.mp4", "tv": "garage"})
        self.assertEqual((r.status, j), (400, {"ok": False, "error": "unknown TV"}))
        self.assertEqual(len(self.casts()), 1)

    def test_a_youtube_start(self):
        r, _ = self.cast({"url": "https://youtu.be/aqz-KE-bpKQ?si=abc", "start": 83})
        self.assertEqual(r.status, 200)
        self.assertEqual(self.casts()[0]["stdin"], "https://youtu.be/aqz-KE-bpKQ?si=abc&t=83\n")

    def test_bad_links_are_refused(self):
        for url in ("file:///etc/passwd", "javascript:alert(1)", "ftp://example.com/v.mp4", "-x", "",
                    "https://a b", "https://a\nhttps://b", None, 5):
            with self.subTest(url=url):
                r, j = self.cast({"url": url})
                self.assertEqual(r.status, 400)
                self.assertFalse(j["ok"])
        r, j = self.cast({"url": "https://example.com/", "start": 30})
        self.assertEqual((r.status, j["error"]), (400, "start is only for YouTube links"))
        self.assertEqual(self.casts(), [])

    def test_a_link_in_the_query_string_is_refused(self):
        for path in ("/cast?url=https%3A%2F%2Fexample.com%2Fv.mp4", "/cast?t=x"):
            with self.subTest(path=path):
                r, j = self.cast({"url": "https://example.com/v.mp4"}, path=path)
                self.assertEqual((r.status, j), (400, {"ok": False,
                                                       "error": "send the link in the JSON body, not in the address"}))
        self.assertEqual(self.casts(), [])

    def test_what_cast_says_when_it_fails(self):
        r, j = self.cast({"url": "https://fail.example/v"})
        self.assertEqual((r.status, j), (200, {"ok": False, "error": "cast: yt-dlp can't play this link",
                                               "data": {"tv": None, "mode": "now"}}))

    def test_the_tvs_and_the_preflight(self):
        r, j = self.req("GET", "/tvs", headers={"Origin": EXT, "X-Beam-Token": self.token})
        self.assertEqual((r.status, j), (200, {"ok": True, "error": "", "data": {
            "tvs": [{"name": "living", "kind": "lg", "current": True},
                    {"name": "bedroom", "kind": "androidtv", "current": False}], "pinned": ""}}))
        r, _ = self.req("OPTIONS", "/cast", headers={"Origin": EXT, "Access-Control-Request-Method": "POST",
                                                     "Access-Control-Request-Headers": "content-type,x-beam-token"})
        self.assertEqual(r.status, 204)
        self.assertEqual({k: r.getheader(k) for k in ("Access-Control-Allow-Origin", "Access-Control-Allow-Methods",
                                                      "Access-Control-Allow-Headers",
                                                      "Access-Control-Allow-Credentials")},
                         {"Access-Control-Allow-Origin": EXT, "Access-Control-Allow-Methods": "GET, POST",
                          "Access-Control-Allow-Headers": "Content-Type, X-Beam-Token",
                          "Access-Control-Allow-Credentials": None})
        r, _ = self.req("OPTIONS", "/cast", headers={"Origin": "https://evil.example",
                                                     "Access-Control-Request-Method": "POST"})
        self.assertEqual(r.status, 403)


if __name__ == "__main__":
    unittest.main()
