"""beam web: the remote for phones, over HTTP as a phone's browser, the browser extension and a
stranger on the network would use it. Part B4 of Go core phase 8 (#103); see beam_harness.py.
test_web_send.py has what the extension does with the real beam behind it.

`beam web` starts as installed. Then a stand-in takes the place of beam, and of cast, which
notes what it's run with, what's on its stdin and, for `beam tv pipe`, each line it gets: the
server runs both for all it does, so that shows every command, with no TV anywhere.

After each test the key, the links, the searches and the typed text (all with "s3cret" in them)
are looked for in every command line and in Beam's log.
"""
import concurrent.futures
import http.client
import json
import os
import pathlib
import re
import signal
import socket
import stat
import subprocess
import sys
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import GO, BeamTestCase  # noqa: E402

EXT = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"
JSON = {"Content-Type": "application/json"}
NOT_JSON = "beam status didn't return its usual JSON"
CONFIG = 'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_bedroom="lg 192.0.2.30"\n'
# What the stand-in prints for a command, unless a test says otherwise (answer)
ANSWERS = {
    "beam status --json": {"tv": {"id": "living", "backend": "lg", "on": True}, "tvs": [], "scenes": []},
    "beam tvs --json": [{"name": "living", "kind": "lg", "host": "192.0.2.20", "current": True},
                        {"name": "bedroom", "kind": "lg", "host": "192.0.2.30", "current": False}],
    "cast status --json": {"state": "idle"},
    # the favourites: two that the TV can open
    "beam -t living apps --json": {"tv": "living", "kind": "lg", "checked": True, "apps": [
        {"name": "Netflix", "label": "Netflix", "id": "netflix", "available": True},
        {"name": "Prime", "label": "Prime Video", "id": "amazon", "available": True},
        {"name": "Shahid", "label": "Shahid", "id": "", "available": False, "reason": "not installed"}]},
}
BUTTONS = [{"id": "netflix", "label": "Netflix"}, {"id": "amazon", "label": "Prime Video"}]

STAND_IN = r'''#!{python}
import json, os, sys
here = {here!r}
def note(what):
    with open(here + "/calls", "a") as f:
        f.write(json.dumps(what) + "\n")
argv = [os.path.basename(sys.argv[0]), *sys.argv[1:]]
with open(here + "/.env-%d" % os.getpid(), "w") as f:   # whole, for a test reading it while others run
    json.dump(dict(os.environ), f)
os.replace(f.name, here + "/env")
if argv[-2:] == ["tv", "pipe"]:
    note([argv, None])
    for line in sys.stdin:
        note(["pipe", line])
        if os.path.exists(here + "/pipe-breaks-at") and line == open(here + "/pipe-breaks-at").read():
            os._exit(1)
    note(["pipe", "closed"])
    sys.exit()
note([argv, sys.stdin.read() if "--stdin" in argv else None])
answers = json.load(open(here + "/answers"))
says = answers.get(" ".join(argv), "")
if isinstance(says, dict) and "fails" in says:
    print("beam: first\n" + says["fails"], file=sys.stderr)
    sys.exit(1)
print(says if isinstance(says, str) else json.dumps(says))
'''


class WebTestCase(BeamTestCase):
    part = "web"
    core = True    # beam web is the Go beam's, whichever does the rest
    options = ()   # beam's, before web

    def setUp(self):
        super().setUp()
        self.root = self.home.root
        self.here = self.root / "stand-in"
        self.here.mkdir()
        self.calls_file = self.here / "calls"
        self.write(CONFIG)
        self.answers = dict(ANSWERS)
        self.answer()
        self.home.env["BEAM_DEBUG"] = "1"   # every line there is, to look for what mustn't be in it
        self.token_file = self.home.state / "web-token"
        self.keys = []   # every key the test has had: one that was replaced mustn't leak either
        self.beam = self.home.beam_path.read_text()
        self.addCleanup(self.nothing_leaked)   # before the home goes

    @property
    def token(self):
        return self.keys[-1]

    @token.setter
    def token(self, key):
        self.keys.append(key)

    def nothing_leaked(self):
        secrets = ["s3cret", *self.keys]
        if self.token_file.exists():
            secrets.append(self.token_file.read_text().strip())
        for argv, _ in self.calls():
            self.assertFalse([a for a in argv if any(s in a for s in secrets)], "in a command's line")
        if self.home.log.exists():
            log = self.home.log.read_text()
            self.assertFalse([s for s in secrets if s in log], log)

    # ---- the stand-in ----
    def answer(self, **by_command):
        """What the stand-in prints: command="...", with _ for a space and __ for " --"."""
        for command, says in by_command.items():
            self.answers[command.replace("__", " --").replace("_", " ")] = says
        new = self.here / ".answers"
        new.write_text(json.dumps(self.answers))
        os.replace(new, self.here / "answers")

    def stand_in(self):
        text = STAND_IN.replace("{python}", sys.executable).replace("{here!r}", repr(str(self.here)))
        for path in (self.home.beam_path, self.home.bin / "cast"):
            new = path.with_name(".new")
            new.write_text(text)
            new.chmod(0o755)
            os.replace(new, path)

    def calls(self):
        """Each command run, with what it got on stdin, and each line the pipe got."""
        return [json.loads(line) for line in self.home.ran(self.calls_file)]

    def commands(self):
        """The commands that do something: not the lists and the status that are asked for."""
        return [c for c in self.calls() if c[0] != "pipe" and c[0][-1] not in ("--json", "pipe")]

    def piped(self):
        return [line for what, line in self.calls() if what == "pipe"]

    def wait(self, what, until, seconds=20):
        deadline = time.monotonic() + seconds
        while not (got := until()):
            self.assertLess(time.monotonic(), deadline, what)
            time.sleep(0.02)
        return got

    # ---- the server ----
    def start(self, *args, options=None, stub=True, env=None, host="127.0.0.1", program=None):
        """`beam web`, answering; then the stand-in takes beam's place."""
        self.port = harness.free_port()
        self.out = self.root / "web-out"
        with open(self.out, "wb") as out:
            self.proc = p = subprocess.Popen(
                [str(program or self.home.beam_path), *(self.options if options is None else options), "web",
                 "--host", host, "--port", str(self.port), *args],
                env=self.home.environ(env), cwd=self.root, stdin=subprocess.DEVNULL, stdout=out, stderr=subprocess.STDOUT)
        self.addCleanup(self.stop, p)
        self.host = host
        self.wait("beam web to answer", lambda: p.poll() is not None or self.answers_at())
        self.assertIsNone(p.poll(), self.out.read_text())
        self.token = self.token_file.read_text().strip()
        if stub:
            self.stand_in()
        return p

    def answers_at(self):
        try:
            return self.req("GET", "/icon.svg")[0].status == 200
        except OSError:
            return False

    def stop(self, p, sig=signal.SIGTERM):
        if p.poll() is None:
            p.send_signal(sig)
            try:
                p.wait(20)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()
        return p.returncode

    def req(self, method, path, body=None, headers=None):
        c = http.client.HTTPConnection(self.host, self.port, timeout=60)
        try:
            c.request(method, path, body=body, headers=headers or {})
            r = c.getresponse()
            data = r.read()
        finally:
            c.close()
        return r, json.loads(data) if (r.getheader("Content-Type") or "").startswith("application/json") else data

    def cookie(self, **more):
        return {**JSON, "Cookie": f"beam_web={self.token}", **more}

    def api(self, action, body=None, code=200):
        """An action from the page that's signed in."""
        r, j = self.req("POST", f"/api/{action}", json.dumps(body or {}), self.cookie())
        self.assertEqual(r.status, code, (action, body, j))
        self.assertEqual(set(j), {"ok", "error", "data"} if code == 200 else {"ok", "error"})
        return j

    def refused(self, action, body):
        before = self.commands()
        j = self.api(action, body, code=400)
        self.assertFalse(j["ok"])
        self.assertEqual(self.commands(), before, (action, body))
        return j["error"]

    def status(self):
        """The status, asked of beam: the last one is shown for 2 s, but not after a command."""
        self.api("cast", {"cmd": "pause"})
        return self.api("status")["data"]

    def status_with_apps(self):
        """The status once the app buttons, asked for behind it, are there."""
        return self.wait("the app buttons", lambda: (s := self.status())["apps"] and s)


class SignedIn(WebTestCase):
    """Who may use it."""

    def setUp(self):
        super().setUp()
        self.start()

    def test_the_page_needs_the_link(self):
        for path in ("/", "/?t=wrong", "/?t=", "/?t=%FF"):
            with self.subTest(path=path):
                r, text = self.req("GET", path)
                self.assertEqual(r.status, 403)
                self.assertNotIn(self.token.encode(), text)
                self.assertIsNone(r.getheader("Set-Cookie"))
        r, _ = self.req("GET", f"/?t={self.token}")
        self.assertEqual((r.status, r.getheader("Location")), (303, "/"))
        self.assertEqual(r.getheader("Set-Cookie"),
                         f"beam_web={self.token}; Path=/; Max-Age=31536000; HttpOnly; SameSite=Strict")
        r, page = self.req("GET", "/", headers={"Cookie": f"a=1; beam_web={self.token}; b=2"})
        self.assertEqual(r.status, 200)
        self.assertIn(b"<title>Beam</title>", page)
        self.assertNotIn(self.token.encode(), page)
        self.assertEqual(r.getheader("Content-Security-Policy"),
                         "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; "
                         "connect-src 'self'; img-src 'self' https://i.ytimg.com; manifest-src 'self'")

    def test_every_answer_is_kept_out_of_caches_frames_and_referrers(self):
        for method, path, headers in (("GET", "/", {}), ("GET", "/", self.cookie()), ("GET", "/send", {}),
                                      ("GET", "/nothing", {}), ("GET", "/manifest.webmanifest", self.cookie()),
                                      ("POST", "/api/status", self.cookie()), ("POST", "/api/status", JSON)):
            with self.subTest(method=method, path=path):
                r, _ = self.req(method, path, "{}" if method == "POST" else None, headers)
                self.assertEqual({h: r.getheader(h) for h in ("Cache-Control", "X-Content-Type-Options",
                                                              "Referrer-Policy", "X-Frame-Options")},
                                 {"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
                                  "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY"})
                self.assertTrue(r.getheader("Server").startswith("beam-web"))

    def test_the_manifest_the_icon_and_the_send_page_are_public(self):
        r, j = self.req("GET", "/manifest.webmanifest")
        self.assertEqual(r.getheader("Content-Type"), "application/manifest+json")
        self.assertEqual(json.loads(j)["start_url"], "/")
        # A signed-in phone's home-screen app starts from the link (iPhones keep its cookies apart)
        _, j = self.req("GET", "/manifest.webmanifest", headers=self.cookie())
        self.assertEqual(json.loads(j), {
            "name": "Beam", "short_name": "Beam", "start_url": f"/?t={self.token}", "display": "standalone",
            "background_color": "#080b17", "theme_color": "#080b17",
            "icons": [{"src": "/icon.svg", "sizes": "any", "type": "image/svg+xml"}]})
        _, j = self.req("GET", "/manifest.webmanifest", headers={"Cookie": "beam_web=nope"})
        self.assertEqual(json.loads(j)["start_url"], "/")
        r, icon = self.req("GET", "/icon.svg")
        self.assertEqual((r.status, r.getheader("Content-Type"), icon[:4]), (200, "image/svg+xml", b"<svg"))
        r, page = self.req("GET", "/send")
        self.assertEqual(r.status, 200)
        self.assertIn(b"<title>Send to TV</title>", page)
        self.assertEqual(r.getheader("Content-Security-Policy"),
                         "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; "
                         "connect-src 'self'; img-src 'self'")

    def test_nothing_else_is_there(self):
        for path in ("/web.py", "/web.html", "/../web.html", "/%2e%2e/web-token", "/api/status", "/cast", "/index.html"):
            with self.subTest(path=path):
                self.assertEqual(self.req("GET", path, headers=self.cookie())[0].status, 404)
        self.assertEqual(self.req("POST", "/", "{}", self.cookie())[0].status, 404)
        self.assertEqual(self.req("POST", "/tvs", "{}", self.cookie())[0].status, 404)
        for method in ("PUT", "DELETE", "HEAD"):
            self.assertEqual(self.req(method, "/", headers=self.cookie())[0].status, 501)
        self.assertEqual(self.calls(), [])

    def test_an_action_needs_the_key_and_json(self):
        body = json.dumps({"key": "ok"})
        for headers in (JSON, {**JSON, "Cookie": "beam_web=nope"}, {**JSON, "Cookie": "beam_web="},
                        {**JSON, "X-Beam-Token": "nope"}, {**self.cookie(), "X-Beam-Token": "nope"},
                        {**JSON, "Cookie": f"other={self.token}"}):
            with self.subTest(headers=list(headers)):
                r, j = self.req("POST", "/api/key", body, headers)
                self.assertEqual((r.status, j), (403, {"ok": False, "error": "not signed in"}))
                self.assertEqual(self.req("POST", f"/api/key?t={self.token}", body, headers)[0].status, 403)
        for kind in ("application/x-www-form-urlencoded", "text/plain", ""):   # a form of another site's could be these
            with self.subTest(kind=kind):
                r, j = self.req("POST", "/api/key", body, {**self.cookie(), "Content-Type": kind})
                self.assertEqual((r.status, j), (415, {"ok": False, "error": "send JSON"}))
        self.assertEqual(self.calls(), [])
        for headers in (self.cookie(), {**JSON, "X-Beam-Token": self.token},
                        {"Content-Type": "application/json; charset=utf-8", "X-Beam-Token": self.token}):
            r, j = self.req("POST", "/api/key", body, headers)
            self.assertEqual((r.status, j), (200, {"ok": True, "error": "", "data": None}))
        self.assertEqual(self.commands(), [[["beam", "tv", "key", "ENTER"], None]] * 3)

    def test_bad_requests(self):
        for path, body, code, why in (
                ("/api/key", '{"key": "POWER"}', 400, "unknown key"), ("/api/nope", "{}", 400, "unknown action 'nope'"),
                ("/api/do_key", "{}", 400, "unknown action 'do_key'"), ("/api/", "{}", 400, "unknown action ''"),
                ("/api/../status", "{}", 400, "unknown action '../status'"), ("/api/beam", "{}", 400, "unknown action 'beam'"),
                ("/api/key", "[1]", 400, "bad JSON"), ("/api/key", "{", 400, "bad JSON"), ("/api/key", '{"key": "up"} x', 400, "bad JSON"),
                ("/api/key", "[" * 8000, 400, "bad JSON"), ("/api/key", "x" * 8193, 413, "too large")):
            with self.subTest(path=path, body=body[:20]):
                r, j = self.req("POST", path, body, self.cookie())
                self.assertEqual((r.status, j), (code, {"ok": False, "error": why}))
        self.assertEqual(self.calls(), [])
        r, j = self.req("POST", "/api/status", "", self.cookie())   # no body is an empty one
        self.assertEqual((r.status, j["ok"]), (200, True))

    def test_a_long_body_that_does_not_say_so(self):
        c = http.client.HTTPConnection(self.host, self.port, timeout=30)
        self.addCleanup(c.close)
        c.request("POST", "/api/key", iter([b'{"key": "ok"', b" " * 9000, b"}"]), self.cookie(), encode_chunked=True)
        self.assertEqual(c.getresponse().status, 413)
        self.assertEqual(self.calls(), [])

    def test_a_silent_or_short_request_is_dropped(self):
        short = (f"POST /api/key HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nX-Beam-Token: {self.token}\r\n"
                 "Content-Length: 100\r\n\r\n{}").encode()

        def send(what):
            with socket.create_connection((self.host, self.port), timeout=25) as s:
                s.sendall(what)
                return s.recv(100)
        with concurrent.futures.ThreadPoolExecutor() as pool:
            # closed by the server, after 10 s, not by the timeout here
            silent, cut, unfinished = pool.map(send, (b"", b"GET / HT", short))
        self.assertEqual((silent, unfinished), (b"", b""))
        self.assertTrue(cut == b"" or cut.startswith(b"HTTP/1.1 400 "), cut)
        self.assertEqual(self.calls(), [])

    def test_a_new_key_signs_everybody_out(self):
        # The app buttons first: the page's next lookup isn't due while the real beam stands in below
        self.status_with_apps()
        self.assertEqual(stat.S_IMODE(self.token_file.stat().st_mode), 0o600)
        self.assertRegex(self.token, r"^[A-Za-z0-9_-]{32}$")
        old = self.cookie()
        self.home.beam_path.write_text(self.beam)
        p = self.home.beam("web", "--host", "127.0.0.1", "--port", self.port, "--new-token")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.token = self.token_file.read_text().strip()
        self.assertNotIn(self.token, old["Cookie"])
        self.assertTrue(p.stdout.decode().startswith(
            "beam web is already running: it takes only this new link now, and every phone is signed out.\n\n"
            f"Open this on your phone (on the same Wi-Fi):\n\n  http://127.0.0.1:{self.port}/?t={self.token}\n"), p.stdout)
        self.assertNotIn(b"Ctrl+C", p.stdout)
        self.assertEqual(stat.S_IMODE(self.token_file.stat().st_mode), 0o600)
        self.assertEqual([f.name for f in self.home.state.iterdir() if "token" in f.name], ["web-token"])
        self.stand_in()
        self.assertEqual(self.req("POST", "/api/status", "{}", old)[0].status, 403)
        self.assertEqual(self.req("POST", "/api/status", "{}", self.cookie())[0].status, 200)
        self.home.beam_path.write_text(self.beam)
        p = self.home.beam("web", "--host", "127.0.0.1", "--port", self.port)
        self.assertTrue(p.stdout.decode().startswith("beam web is already running.\n"), p.stdout)
        self.assertEqual(self.token_file.read_text().strip(), self.token)
        self.stand_in()
        # a file that's gone, or cut short, keeps the key in use
        for text in ("short\n", None):
            self.token_file.write_text(text) if text else self.token_file.unlink()
            self.assertEqual(self.req("POST", "/api/status", "{}", self.cookie())[0].status, 200)
        self.token_file.write_text(self.token)


class Extension(WebTestCase):
    """/cast and /tvs, for the browser extension and the /send page. (The rest is test_web_send.py's.)"""

    def setUp(self):
        super().setUp()
        self.start()

    def casts(self):
        return [c for c in self.commands() if "cast" in c[0]]

    def test_an_extension_may_ask_and_read_the_answers(self):
        for origin in (EXT, "moz-extension://0b7f6a2e-8c3d-4f5e-9a1b-2c3d4e5f6a7b"):
            with self.subTest(origin=origin):
                r, _ = self.req("OPTIONS", "/cast", headers={
                    "Origin": origin, "Access-Control-Request-Method": "POST",
                    "Access-Control-Request-Headers": "content-type,x-beam-token",
                    "Access-Control-Request-Private-Network": "true"})
                self.assertEqual(r.status, 204)
                self.assertEqual({h: v for h, v in r.getheaders() if h.startswith("Access-Control") or h == "Vary"}, {
                    "Access-Control-Allow-Origin": origin, "Vary": "Origin", "Access-Control-Allow-Methods": "GET, POST",
                    "Access-Control-Allow-Headers": "Content-Type, X-Beam-Token", "Access-Control-Max-Age": "600",
                    "Access-Control-Allow-Private-Network": "true"})
                r, j = self.req("GET", "/tvs", headers={"Origin": origin, "X-Beam-Token": self.token})
                self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin"), r.getheader("Vary")), (200, origin, "Origin"))
                self.assertEqual([t["name"] for t in j["data"]["tvs"]], ["living", "bedroom"])

    def test_any_other_site_is_refused_whatever_it_sends(self):
        body = json.dumps({"url": "https://example.com/s3cret"})
        for origin in ("https://evil.example", "null", "", "http://chrome-extension.example", "chrome-extension://a/b",
                       f"https://127.0.0.1:{self.port}", "http://127.0.0.1", f"{EXT} "):
            with self.subTest(origin=origin):
                r, _ = self.req("OPTIONS", "/cast", headers={"Origin": origin, "Access-Control-Request-Method": "POST"})
                self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin")), (403, None))
                r, j = self.req("POST", "/cast", body, {**self.cookie(), "Origin": origin, "X-Beam-Token": self.token})
                self.assertEqual((r.status, j["error"]), (403, "only the Beam extension or this server's own pages can send"))
                self.assertIsNone(r.getheader("Access-Control-Allow-Origin"))
                r, _ = self.req("GET", "/tvs", headers={**self.cookie(), "Origin": origin})
                self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin")), (403, None))
        for path in ("/api/key", "/", "/send"):
            self.assertEqual(self.req("OPTIONS", path, headers={"Origin": EXT})[0].status, 403)
        self.assertEqual(self.calls(), [])

    def test_from_an_extension_only_the_key_in_its_header_counts(self):
        body = json.dumps({"url": "https://example.com/v.mp4"})
        for extra in ({}, {"X-Beam-Token": "wrong"}, {"Cookie": f"beam_web={self.token}"}):
            with self.subTest(extra=list(extra)):
                r, j = self.req("POST", "/cast", body, {**JSON, "Origin": EXT, **extra})
                self.assertEqual((r.status, j["error"]), (403, "pairing rejected: the key is wrong or out of date"))
                self.assertEqual(r.getheader("Access-Control-Allow-Origin"), EXT)   # so that it can say why
        self.assertEqual(self.calls(), [])

    def test_the_send_page_uses_the_cookie_from_the_same_origin(self):
        same = {**JSON, "Origin": f"http://127.0.0.1:{self.port}"}
        body = json.dumps({"url": "https://example.com/v.mp4", "mode": "queue"})
        self.assertEqual(self.req("POST", "/cast", body, same)[0].status, 403)
        r, j = self.req("POST", "/cast", body, {**self.cookie(), **same})
        self.assertEqual((r.status, j["ok"], r.getheader("Access-Control-Allow-Origin")), (200, True, None))
        self.assertEqual(self.req("GET", "/tvs", headers=self.cookie())[0].status, 200)
        self.assertEqual(self.casts(), [[["beam", "cast", "add", "--stdin"], "https://example.com/v.mp4\n"]])

    def send(self, body, code=200):
        r, j = self.req("POST", "/cast", body if isinstance(body, str) else json.dumps(body),
                        {**JSON, "Origin": EXT, "X-Beam-Token": self.token})
        self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin")), (code, EXT), (body, j))
        return j

    def test_what_it_sends_and_where(self):
        link = "https://www.youtube.com/watch?v=aqz-KE-bpKQ&list=PL1&token=s3cret"
        for extra, argv, data in (
                ({}, ["play", "--stdin"], {"tv": None, "mode": "now"}),
                ({"mode": "queue"}, ["add", "--stdin"], {"tv": None, "mode": "queue"}),
                ({"tv": "bedroom"}, ["-t", "bedroom", "play", "--stdin"], {"tv": "bedroom", "mode": "now"}),
                ({"tv": "", "mode": "queue"}, ["add", "--stdin"], {"tv": None, "mode": "queue"}),
                ({"tv": None}, ["play", "--stdin"], {"tv": None, "mode": "now"}),
                ({"all": True}, ["play", "--all", "--stdin"], {"tv": None, "all": True, "mode": "now"})):
            with self.subTest(extra=extra):
                at = argv.index("play") if "play" in argv else argv.index("add")
                self.assertEqual(self.send({"url": link, **extra}), {"ok": True, "error": "", "data": data})
                self.assertEqual(self.casts()[-1], [["beam", *argv[:at], "cast", *argv[at:]], link + "\n"])

    def test_a_youtube_start_sets_t_and_keeps_the_rest_of_the_link(self):
        for url, start, sent in (
                ("https://www.youtube.com/watch?v=aqz-KE-bpKQ", 90, "https://www.youtube.com/watch?v=aqz-KE-bpKQ&t=90"),
                ("https://youtu.be/aqz-KE-bpKQ?t=5&si=x%20y", 75, "https://youtu.be/aqz-KE-bpKQ?si=x%20y&t=75"),
                ("https://youtu.be/aqz-KE-bpKQ?t=5", 0, "https://youtu.be/aqz-KE-bpKQ"),
                ("https://m.youtube.com/watch?start=3&v=aqz-KE-bpKQ#c", 0, "https://m.youtube.com/watch?v=aqz-KE-bpKQ#c")):
            with self.subTest(url=url):
                self.send({"url": url, "start": start})
                self.assertEqual(self.casts()[-1][1], sent + "\n")

    def test_bad_requests_run_nothing(self):
        u, yt = "https://a/", "https://youtu.be/x"
        for body in ({}, {"url": 5}, {"url": ""}, {"url": "file:///etc/passwd"}, {"url": "javascript:alert(1)"},
                     {"url": "ftp://example.com/v.mp4"}, {"url": "-x"}, {"url": "https://"}, {"url": "http://[::1"},
                     {"url": "https://a b"}, {"url": "https://a\nhttps://b"}, {"url": "https://a b"},
                     {"url": "https://a/\x00"}, {"url": "https://a/" + "x" * 2000},
                     {"url": "http://x\uff0fy/"}, {"url": "https://a\u2100b.com/"},   # a / under NFKC, as IDNA reads it
                     {"url": u, "mode": "later"}, {"url": u, "mode": ["now"]}, {"url": u, "mode": None},
                     {"url": u, "tv": "garage"}, {"url": u, "tv": "-t"}, {"url": u, "tv": 3}, {"url": u, "tv": False},
                     {"url": u, "start": 30}, {"url": yt, "start": -1}, {"url": yt, "start": "30"}, {"url": yt, "start": True},
                     {"url": yt, "start": 1.5}, {"url": yt, "start": 10 ** 6},
                     {"url": u, "all": "yes"}, {"url": u, "all": 1}, {"url": u, "all": True, "tv": "bedroom"},
                     {"url": u, "all": True, "mode": "queue"}, "[1]", "{"):
            with self.subTest(body=body):
                j = self.send(body, code=400)
                self.assertFalse(j["ok"])
                self.assertTrue(j["error"])
        r, _ = self.req("POST", "/cast", "url=https://a/", {"Origin": EXT, "X-Beam-Token": self.token,
                                                            "Content-Type": "text/plain"})
        self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin")), (415, EXT))
        self.assertEqual(self.casts(), [])

    def test_the_tv_list(self):
        self.answer(beam_tvs__json=[{"name": "living", "kind": "lg", "host": "192.0.2.2", "current": True},
                                    {"name": "bedroom", "kind": "androidtv"}, {"kind": "odd"}, "x"])
        headers = {"Origin": EXT, "X-Beam-Token": self.token}
        self.assertEqual(self.req("GET", "/tvs", headers=headers)[1], {"ok": True, "error": "", "data": {
            "tvs": [{"name": "living", "kind": "lg", "current": True},
                    {"name": "bedroom", "kind": "androidtv", "current": False}], "pinned": ""}})
        for odd in ("not json", "5"):
            self.answer(beam_tvs__json=odd)
            self.assertEqual(self.req("GET", "/tvs", headers=headers)[1],
                             {"ok": False, "error": "beam tvs didn't return its usual JSON", "data": None})


class Actions(WebTestCase):
    """What the page can do: a fixed list of commands, and nothing else."""

    def setUp(self):
        super().setUp()
        self.start()

    def scene(self, *names):
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir(exist_ok=True)
        for name in names:
            (scenes / name).write_text("tv on\n")

    def test_the_command_each_runs(self):
        self.answer(beam_status__json={"tv": {"id": "living", "backend": "samsung"}, "tvs": [], "scenes": []})   # no pipe
        self.scene("movie")
        self.status_with_apps()
        for action, body, argv, stdin in (
                ("power", {"on": True}, ["beam", "tv", "on"], None),
                ("power", {"on": False}, ["beam", "tv", "off"], None),
                ("sleep", {"cancel": True}, ["beam", "tv", "off", "--cancel"], None),
                ("key", {"key": "ok"}, ["beam", "tv", "key", "ENTER"], None),
                ("key", {"key": "back"}, ["beam", "tv", "key", "BACK"], None),
                ("media", {"cmd": "pause"}, ["beam", "tv", "pause"], None),
                ("volume", {"step": "up"}, ["beam", "vol", "up"], None),
                ("volume", {"mute": True}, ["beam", "mute"], None),
                ("volume", {"mute": False}, ["beam", "unmute"], None),
                ("app", {"app": "amazon"}, ["beam", "tv", "app", "amazon"], None),
                ("scene", {"name": "movie"}, ["beam", "movie"], None),
                ("cast", {"cmd": "next"}, ["cast", "next"], None),
                ("cast", {"cmd": "resync"}, ["cast", "resync"], None),
                ("use", {"tv": "bedroom"}, ["beam", "use", "bedroom"], None),
                # links, searches and text: on stdin, never in a command's line
                ("type", {"text": "s3cret ", "enter": True}, ["beam", "tv", "type", "--enter", "--stdin"], "s3cret \n"),
                ("type", {"text": "-x"}, ["beam", "tv", "type", "--stdin"], "-x\n"),
                ("youtube", {"id": "dQw4w9WgXcQ"}, ["beam", "tv", "youtube", "--stdin"], "dQw4w9WgXcQ\n"),
                ("search", {"q": "s3cret search"}, ["beam", "tv", "ytsearch", "--stdin"], "s3cret search\n"),
                ("tvsearch", {"q": "s3cret search"}, ["beam", "youtube", "search", "--on-tv", "--stdin"], "s3cret search\n"),
                ("link", {"url": "https://example.com/v?token=s3cret"}, ["beam", "cast", "--stdin"],
                 "https://example.com/v?token=s3cret\n"),
                ("link", {"url": "https://example.com/s3cret", "all": True}, ["beam", "cast", "--all", "--stdin"],
                 "https://example.com/s3cret\n")):
            with self.subTest(action=action, body=body):
                self.assertTrue(self.api(action, body)["ok"])
                self.assertEqual(self.commands()[-1], [argv, stdin])

    def test_what_is_refused_runs_nothing(self):
        self.scene("setup", "doctor", "off")
        for action, body in (
                ("power", {"on": "yes"}), ("power", {}), ("sleep", {}), ("sleep", {"cancel": "yes"}), ("sleep", {"in": "45m"}),
                ("key", {"key": "POWER"}), ("key", {}), ("key", {"key": []}), ("media", {"cmd": "rm"}), ("media", {"cmd": ["play"]}),
                ("volume", {"step": 50}), ("volume", {"step": ["up"]}), ("volume", {"mute": "1"}), ("volume", {}),
                ("app", {"app": "prime video"}), ("app", {"app": "netflix; rm"}), ("app", {"app": ""}), ("app", {"app": {}}),
                ("type", {"text": ""}), ("type", {"text": "a\nb"}), ("type", {"text": "x" * 301}), ("type", {"text": 5}),
                ("type", {"text": "https://example.com/v?token=s3cret"}),   # it'd stay in the TV's search history
                ("search", {"q": "a\x1b"}), ("search", {"q": "x" * 121}), ("tvsearch", {"q": "a\x1b"}), ("tvsearch", {"q": ""}),
                ("youtube", {"id": "not-an-id"}), ("youtube", {"id": "--help"}), ("youtube", {}),
                ("link", {"url": "file:///etc/passwd"}), ("link", {"url": "https://a b"}), ("link", {"url": "-x"}),
                ("link", {"url": "https://a/" + "x" * 2000}), ("link", {}),
                ("link", {"url": "https://a/", "all": 1}), ("link", {"url": "https://a/", "all": True, "tv": "bedroom"}),
                ("cast", {"cmd": "play"}), ("cast", {"cmd": "quit"}), ("cast", {"cmd": 1}),
                # a scene called as one of beam's commands would run the command
                ("scene", {"name": "setup"}), ("scene", {"name": "doctor"}), ("scene", {"name": "off"}),
                ("scene", {"name": "../scenes/off"}), ("scene", {"name": "movie"}), ("scene", {"name": "-t"}), ("scene", {}),
                ("use", {"tv": "garage"}), ("use", {"tv": "-t"}), ("use", {"tv": "liv"}), ("use", {})):
            with self.subTest(action=action, body=body):
                self.assertNotIn("s3cret", self.refused(action, body))

    def test_the_status(self):
        s = self.status_with_apps()
        self.assertEqual(s, {**ANSWERS["beam status --json"], "cast": {"state": "idle"}, "pinned": False, "apps": BUTTONS})
        # asked of the TV that the status named, in case it changes meanwhile
        self.assertIn([["beam", "-t", "living", "apps", "--json"], None], self.calls())
        self.answer(beam_status__json={"tv": {"id": "living", "backend": "lg"}, "scenes": [
            {"name": "mcp", "description": ""}, {"name": "movie", "description": "lights down"}, "x"]})
        self.assertEqual(self.status()["scenes"], [{"name": "movie", "description": "lights down"}, "x"])

    def test_a_status_that_cannot_be_had(self):
        for says, error in (("[1, 2]", NOT_JSON), ("not json", NOT_JSON),
                            ({"fails": "beam: no TV set up"}, "beam: no TV set up")):
            with self.subTest(says=says):
                self.answer(beam_status__json=says, cast_status__json="nonsense")
                s = self.status()
                self.assertEqual((s["error"], s["cast"], s["pinned"]), (error, {}, False))

    def test_a_status_is_kept_for_two_seconds(self):
        self.status()
        asked = self.calls().count([["beam", "status", "--json"], None])
        self.api("status")
        self.assertEqual(self.calls().count([["beam", "status", "--json"], None]), asked)

    def test_the_app_buttons_follow_the_tv(self):
        self.status_with_apps()
        # beam answers for another TV (it changed in between), or with something else: no buttons
        for says in ({"tv": "living", "apps": ANSWERS["beam -t living apps --json"]["apps"]}, [1], "nonsense",
                     {"tv": "bedroom", "apps": 5}, {"apps": [5, "x", {"id": 3}]}):
            with self.subTest(says=says):
                self.answer(beam_status__json={"tv": {"id": "bedroom", "backend": "lg"}})
                self.answers["beam -t bedroom apps --json"] = says
                self.answer()
                before = self.calls().count([["beam", "-t", "bedroom", "apps", "--json"], None])
                self.assertEqual(self.status()["apps"], [])
                self.wait("the question", lambda n=before: self.calls().count([["beam", "-t", "bedroom", "apps", "--json"], None]) > n)
                time.sleep(0.2)
                self.assertEqual(self.status()["apps"], [])
                self.refused("app", {"app": "netflix"})
                self.answer(beam_status__json=ANSWERS["beam status --json"])
                self.status_with_apps()

    def test_a_tv_over_hdmi_cec_has_no_apps_and_a_pipe(self):
        self.answer(beam_status__json={"tv": {"id": "desk", "backend": "cec"}})
        self.assertEqual(self.status()["apps"], [])
        self.api("key", {"key": "ok"})
        self.wait("the key", lambda: self.piped() == ["key ENTER\n"])
        self.assertFalse([c for c in self.calls() if "apps" in c[0]])

    def test_keys_and_text_go_through_one_pipe(self):
        self.status()
        n = len(self.commands())
        self.api("key", {"key": "left"})
        self.api("type", {"text": "s3cret", "enter": True})
        self.wait("the lines", lambda: self.piped() == ["key LEFT\n", "text s3cret\n", "enter\n"])
        self.assertEqual(self.calls().count([["beam", "tv", "pipe"], None]), 1)
        self.assertEqual(len(self.commands()), n)
        # another TV, picked here or on the bar: a new pipe, to that one
        self.api("use", {"tv": "bedroom"})
        self.wait("the pipe to close", lambda: self.piped()[-1] == "closed" or not self.pipes())
        self.answer(beam_status__json={"tv": {"id": "bedroom", "backend": "lg"}})
        self.status()
        self.api("key", {"key": "down"})
        self.wait("the key", lambda: self.piped()[-1] == "key DOWN\n")
        self.answer(beam_status__json=ANSWERS["beam status --json"])
        self.status()
        self.api("key", {"key": "up"})
        self.wait("the key", lambda: self.piped()[-1] == "key UP\n")
        self.assertEqual(self.calls().count([["beam", "tv", "pipe"], None]), 3)

    def pipes(self):
        """The stand-in pipes that run."""
        p = subprocess.run(["pgrep", "-f", f"{self.home.root}.* tv pipe"], capture_output=True, check=False)
        return p.stdout.split()

    def test_when_only_the_enter_fails_the_text_is_not_typed_again(self):
        (self.here / "pipe-breaks-at").write_text("text dune\n")
        self.status()
        self.api("key", {"key": "up"})
        self.wait("the key", lambda: self.piped() == ["key UP\n"])
        n = len(self.commands())
        for _ in range(2):   # the pipe goes as the text arrives: the Enter may still get into it, the key after can't
            self.assertTrue(self.api("type", {"text": "dune", "enter": True})["ok"])
            time.sleep(0.3)
        self.assertLessEqual(self.piped().count("text dune\n"), 2)
        self.assertFalse([c for c in self.commands()[n:] if "type" in c[0]])

    def test_a_youtube_link_plays_in_the_tvs_youtube_app(self):
        # the whole link goes: its start time (t=) comes along
        for url in ("https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1&token=s3cret", " https://youtu.be/dQw4w9WgXcQ\n",
                    "HTTPS://M.YOUTUBE.COM/shorts/dQw4w9WgXcQ"):
            with self.subTest(url=url):
                self.assertTrue(self.api("link", {"url": url})["ok"])
                self.assertEqual(self.commands()[-1], [["beam", "tv", "youtube", "--stdin"], url.strip() + "\n"])
        for action in ("search", "tvsearch"):   # a link isn't words to search for
            j = self.api(action, {"q": " https://youtu.be/dQw4w9WgXcQ"})
            self.assertEqual((j["ok"], j["data"]), (True, [] if action == "search" else None))
            self.assertEqual(self.commands()[-1], [["beam", "tv", "youtube", "--stdin"], "https://youtu.be/dQw4w9WgXcQ\n"])
        for kind in ("dlna", "cec"):   # it has no app: cast, as any other link
            self.answer(beam_status__json={"tv": {"id": kind, "backend": kind}})
            self.status()
            self.api("link", {"url": "https://youtu.be/dQw4w9WgXcQ"})
            self.assertEqual(self.commands()[-1], [["beam", "cast", "--stdin"], "https://youtu.be/dQw4w9WgXcQ\n"])

    def test_a_youtube_link_with_no_video_says_so_and_runs_nothing(self):
        for kind in ("lg", "dlna"):
            self.answer(beam_status__json={"tv": {"id": "living", "backend": kind}})
            self.status()
            before = len(self.commands())
            for url, why in (("https://www.youtube.com/playlist?list=PLs3cret", "playlist"),
                             ("https://www.youtube.com/embed/videoseries?list=PLx", "playlist"),
                             ("https://www.youtube.com/@s3cret?dev=abcdefghijk", "channel")):
                with self.subTest(kind=kind, url=url):
                    j = self.api("link", {"url": url})
                    self.assertFalse(j["ok"])
                    self.assertIn(why, j["error"])
                    self.assertNotIn("s3cret", j["error"])
            self.assertEqual(len(self.commands()), before)

    def test_a_search_keeps_only_videos(self):
        rows = [{"id": f"abcdefghij{i % 10}", "title": f"t{i}", "channel": "c", "duration": 60, "live": False} for i in range(14)]
        lines = [json.dumps(r) for r in rows]
        self.answers["beam tv ytsearch --stdin"] = "\n".join(["not json", '{"id": "x"}', "[1]", *lines])
        self.answer()
        j = self.api("search", {"q": "rick"})
        self.assertEqual(j["data"], [{k: r[k] for k in ("id", "title", "channel", "duration")} for r in rows[:12]])
        self.answer(beam_tv_ytsearch__stdin={"fails": "beam: YouTube search needs yt-dlp"})
        self.assertEqual(self.api("search", {"q": "rick"}), {"ok": False, "error": "beam: YouTube search needs yt-dlp", "data": None})

    def test_a_search_on_the_tv_says_how_it_went(self):
        for said, how in (("looking\nthe results are on the TV: pick one with the arrows", "shown"),
                          ("you left YouTube on the TV, so the search wasn't sent again", "left"),
                          ("asked the TV's YouTube app to search; the TV didn't say what's on screen, so check it", "unsure")):
            with self.subTest(how=how):
                self.answers["beam youtube search --on-tv --stdin"] = said
                self.answer()
                self.assertEqual(self.api("tvsearch", {"q": "rain"}), {"ok": True, "error": "", "data": {"outcome": how}})

    def test_a_failed_command_says_why(self):
        self.answer(beam_tv_play={"fails": "beam: the TV isn't answering"})
        self.assertEqual(self.api("media", {"cmd": "play"}), {"ok": False, "error": "beam: the TV isn't answering", "data": None})

    def test_the_environment_a_command_runs_in(self):
        """Not the TV and the speaker that were the current ones as beam web started."""
        self.api("power", {"on": True})
        env = json.loads((self.here / "env").read_text())
        self.assertFalse({"BEAM_TV", "BEAM_TV_KIND", "BEAM_TV_HOST", "BEAM_SONOS", "BEAM_SPEAKER", "BEAM_SPEAKER_KIND",
                          "BEAM_SCRIPT", "BEAM_ERRFILE", "BEAM_LOG_CMD", "BEAM_WEB_NO_CORE"} & set(env))
        self.assertEqual(env.get("BEAM_NO_CORE") or None, None if GO else "1")   # as beam was given it
        self.assertIn(str(self.home.bin), env["PATH"].split(":"))


class Environment(WebTestCase):
    def test_nothing_about_the_tv_and_the_speaker_it_started_with(self):
        """A stale address would win over what beam finds for itself."""
        stale = ("BEAM_TV_KIND", "BEAM_TV_HOST", "BEAM_SONOS_HOST", "BEAM_SPEAKER_KIND", "BEAM_SPEAKER_OPTS")
        self.start(env=dict.fromkeys(stale, "stale"))
        self.api("power", {"on": True})
        self.assertFalse(set(stale) & set(json.loads((self.here / "env").read_text())))

    def test_an_update_that_moves_beam(self):
        """As Homebrew's does: the folder of the version that started it goes, and the link it was
        started by leads to the new one."""
        link = self.home.bin / "beam"
        self.start(program=link)
        old = self.home.beam_path.parent.parent
        new = old.with_name("install-2")
        old.rename(new)
        link.unlink()
        link.symlink_to(new / "bin" / "beam")
        self.assertTrue(self.api("power", {"on": True})["ok"])
        self.assertEqual(self.commands()[-1][0], ["beam", "tv", "on"])


class Pinned(WebTestCase):
    options = ("-t", "bedroom", "-s", "heos:192.0.2.50")

    def test_it_keeps_to_its_tv_and_speaker(self):
        self.start()
        pin = ["beam", "-t", "bedroom", "-s", "heos:192.0.2.50"]
        self.api("media", {"cmd": "play"})
        self.assertEqual(self.commands()[-1][0], [*pin, "tv", "play"])
        self.assertEqual(json.loads((self.here / "env").read_text())["BEAM_TV"], "bedroom")
        self.assertIs(self.api("status")["data"]["pinned"], True)
        self.assertEqual(self.refused("use", {"tv": "living"}), "this page is pinned to bedroom (beam -t)")
        why = "this beam web is pinned to bedroom (beam -t)"
        self.assertEqual(self.refused("link", {"url": "https://a/", "all": True}), why)
        headers = {**JSON, "X-Beam-Token": self.token}
        for extra in ({"tv": "living"}, {"all": True}):
            r, j = self.req("POST", "/cast", json.dumps({"url": "https://a/", **extra}), headers)
            self.assertEqual((r.status, j["error"]), (400, why))
        self.answers[" ".join([*pin, "tvs", "--json"])] = ANSWERS["beam tvs --json"]
        self.answer()
        for extra in ({}, {"tv": "bedroom"}):
            r, j = self.req("POST", "/cast", json.dumps({"url": "https://a/", **extra}), headers)
            self.assertEqual((r.status, j["data"]), (200, {"tv": "bedroom", "mode": "now"}))
            self.assertEqual(self.commands()[-1], [[*pin, "cast", "play", "--stdin"], "https://a/\n"])
        self.assertEqual(self.req("GET", "/tvs", headers=headers)[1]["data"]["pinned"], "bedroom")


class Start(WebTestCase):
    """What `beam web` says as it starts, and how it ends."""

    def test_what_it_prints(self):
        self.start(stub=False)
        said = (f"\nOpen this on your phone (on the same Wi-Fi):\n\n  http://127.0.0.1:{self.port}/?t={self.token}\n\n"
                "Keep the link to yourself: it's the key to the remote. On the phone, add the page to\n"
                "the home screen. To send pages from a browser, paste it into the Send to TV extension.\n"
                "`beam web --new-token` signs every phone and browser out. Ctrl+C stops it.\n\n")
        self.wait("all of it", lambda: self.out.read_text() == said)

    def test_a_qr_code_and_the_firewall(self):
        (self.root / "qr").mkdir()
        self.home.stub("qrencode", f'echo "$*" >"{self.root}/qr/argv"; cat >"{self.root}/qr/stdin"; echo QR-CODE')
        self.home.stub("ufw", "exit 0")
        self.home.stub("systemctl", '[ "$*" = "is-active -q ufw" ]')
        self.start(stub=False)
        linux = sys.platform.startswith("linux")   # ufw is Linux's: a Mac gets no hint about it
        self.wait("the hint" if linux else "the end of what it prints",
                  lambda: ("sudo ufw allow" if linux else "Ctrl+C stops it.") in self.out.read_text())
        text = self.out.read_text()
        self.assertIn("QR-CODE\n", text)
        link = f"http://127.0.0.1:{self.port}/?t={self.token}"
        argv, stdin = ((self.root / "qr" / f).read_text() for f in ("argv", "stdin"))
        # the link is the key: any program on the computer can read a command's line
        self.assertEqual((argv, stdin), ("-t ANSIUTF8 -m 2\n", link))
        if not linux:
            self.assertNotIn("ufw", text)
        else:
            self.assertIn("The firewall (ufw) is on. If the phone can't open the page, allow your network, e.g.\n"
                          f"  sudo ufw allow from 192.168.1.0/24 to any port {self.port} proto tcp\n", text)

    def test_the_port_from_the_config(self):
        port = harness.free_port()
        self.write(f"{CONFIG}BEAM_WEB_PORT={port}\n")
        with open(self.root / "out", "wb") as out:
            p = subprocess.Popen(self.home.argv("web", "--host=127.0.0.1"), env=self.home.environ(), stdin=subprocess.DEVNULL,
                                 stdout=out, stderr=out)
        self.addCleanup(self.stop, p)
        self.host, self.port = "127.0.0.1", port
        self.wait("it to answer there", self.answers_at)

    def test_ipv6(self):
        try:
            socket.create_server(("::1", 0), family=socket.AF_INET6).close()
        except OSError:
            self.skipTest("no IPv6 here")
        self.start(host="::1", stub=False)
        self.assertIn(f"  http://[::1]:{self.port}/?t=", self.wait("the link", self.out.read_text))

    def test_a_port_that_is_taken(self):
        """By another program: no phone is signed out, --new-token or not."""
        self.home.state.mkdir(parents=True, exist_ok=True)
        self.token_file.write_text("the-key-the-phones-have-now\n")
        for args in ((), ("--new-token",)):
            with self.subTest(args=args), socket.create_server(("127.0.0.1", 0)) as s:
                port = s.getsockname()[1]
                p = self.home.beam("web", "--host", "127.0.0.1", "--port", port, *args)
                self.assertEqual((p.returncode, p.stdout), (1, b""))
                self.assertEqual(p.stderr.decode(), f"beam web: can't listen on 127.0.0.1:{port} (Address already in use); try --port\n")
                self.assertEqual(self.token_file.read_text(), "the-key-the-phones-have-now\n")
        self.assertIn("web: exit 1 in ", self.home.log.read_text())

    def test_a_tv_that_is_not_there(self):
        p = self.home.beam("-t", "nope", "web")
        self.assertEqual((p.returncode, p.stdout), (2, b""))
        self.assertIn(b"no TV called 'nope'", p.stderr)

    def test_the_help_and_wrong_options(self):
        p = self.home.beam("web", "--help", env={"COLUMNS": "80"})
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        for words in (b"usage: beam web [-h] [--host HOST] [--port PORT] [--new-token]\n", b"--new-token", b"extension/README.md"):
            self.assertIn(words, p.stdout)
        for args, why in ((("--port", "x"), "argument --port: invalid int value: 'x'"),
                          (("--port",), "argument --port: expected one argument"), (("now",), "unrecognized arguments: now")):
            with self.subTest(args=args):
                p = self.home.beam("web", *args, env={"COLUMNS": "80"})
                self.assertEqual((p.returncode, p.stdout, p.stderr.decode()), (
                    2, b"", "usage: beam web [-h] [--host HOST] [--port PORT] [--new-token]\n" f"beam web: error: {why}\n"))

    def test_how_it_ends(self):
        for sig, code in ((signal.SIGINT, 0), (signal.SIGTERM, -signal.SIGTERM)):
            with self.subTest(sig=sig):
                self.start()
                self.status()
                self.api("key", {"key": "up"})
                self.wait("the pipe", lambda: "key UP\n" in self.piped())
                self.assertEqual(self.stop(self.proc, sig), code)
                self.assertRegex(self.home.log.read_text(), rf" INFO \[\d+\] web: exit {code if code >= 0 else 128 - code} in ")
                self.assertNotIn(" ERROR ", self.home.log.read_text())   # it's how it ends
                self.assertFalse(self.still_piping())
                self.calls_file.unlink()
                self.home.beam_path.write_text(self.beam)

    def still_piping(self):
        """Whether a pipe outlives the server, after a moment to go."""
        for _ in range(100):
            if not subprocess.run(["pgrep", "-f", f"{self.home.beam_path} tv pipe"], capture_output=True, check=False).stdout:
                return False
            time.sleep(0.05)
        return True


class StandIn(WebTestCase):
    """The stand-in itself: the server runs it from several threads at once (the status, the pipe,
    a key), and a test reads what the last one was run with while the others go on."""

    def test_its_env_is_whole_while_other_runs_write_it(self):
        self.stand_in()
        stop = time.monotonic() + 3

        def runs():
            while time.monotonic() < stop:
                subprocess.run([str(self.home.beam_path), "status", "--json"], env=self.home.environ(),
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, check=True)

        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            running = [pool.submit(runs) for _ in range(4)]
            while not (self.here / "env").exists():
                time.sleep(0.001)
            broken = 0
            while time.monotonic() < stop:
                try:
                    json.loads((self.here / "env").read_text())
                except ValueError:
                    broken += 1
            for r in running:
                r.result()
        self.assertEqual(broken, 0, "reads of env that found it half written")


class NoCore(WebTestCase):
    """BEAM_NO_CORE=1, which has the bash beam do what it can, leaves beam web as it is."""
    runs_bash = True

    def test_it_is_for_the_current_tv_or_the_one_it_is_told(self):
        for options in ((), ("-t", "bedroom")):
            with self.subTest(options=options):
                self.start(options=options, env={"BEAM_NO_CORE": "1"})
                self.assertIs(self.status()["pinned"], bool(options))
                self.api("media", {"cmd": "play"})
                self.assertEqual(self.commands()[-1][0], ["beam", *options, "tv", "play"])
                env = json.loads((self.here / "env").read_text())   # what it runs is the bash beam's too
                self.assertEqual((env.get("BEAM_NO_CORE"), env.get("BEAM_WEB_NO_CORE")), ("1", None))
                self.stop(self.proc)
                self.home.beam_path.write_text(self.beam)


class Log(WebTestCase):
    def setUp(self):
        super().setUp()
        self.start()

    def test_a_line_a_request_and_what_the_page_says(self):
        self.req("GET", f"/?t={self.token}")
        self.req("GET", "/films/s3cret?x=s3cret")
        self.req("POST", "/api/s3cret", "{}", self.cookie())
        self.req("POST", "/api/key?s3cret", "{}", JSON)
        self.api("type", {"text": "s3cret"})
        for message in ("TypeError at https://example.com/s3cret",
                        # the closing quote comes after the 300 characters that are kept, or never
                        f'RangeError: "s3cret {"x" * 400}" at the end', f"SyntaxError: “s3cret {'y' * 50}", "it isn't s3" + "-x"):
            self.api("log", {"message": message})
        self.api("log", {"message": 5})
        self.req("POST", "/api/log", json.dumps({"message": "not signed in"}), JSON)
        log = self.home.log.read_text()
        for line in (r"web DEBUG \[\d+\] GET / 303 in \d+\.\d\ds from 127\.0\.0\.1\n", r"web DEBUG \[\d+\] GET \(a path\) 404 in ",
                     r"web WARN \[\d+\] POST \(a path\) 400 in ", r"web INFO \[\d+\] POST /api/type 200 in ",
                     r"web INFO \[\d+\] POST /api/key 403 in ", r"web-page WARN \[\d+\] TypeError at the link\n",
                     r'web-page WARN \[\d+\] RangeError: "…" at the end\n', "web-page WARN \\[\\d+\\] SyntaxError: “…",
                     r"web-page WARN \[\d+\] it isn't s3-x\n"):
            self.assertRegex(log, line)
        self.assertNotIn("not signed in", log)

    def test_requests_too_broken_to_answer_get_one_line(self):
        def raw(data):
            with socket.create_connection((self.host, self.port), timeout=10) as s:
                s.sendall(data)
                got = b""
                while b"\r\n" not in got and len(got) < 4096 and (chunk := s.recv(200)):
                    got += chunk
                return got.split(b"\r\n", 1)[0].split()[1]
        for _ in range(3):
            self.assertEqual(raw(b"GET / HTTP/9.9\r\n\r\n"), b"505")
            self.assertEqual(raw(b"GARBAGE\r\n\r\n"), b"400")
            self.assertEqual(raw(b"GET /" + b"a" * 90000 + b"?t=s3cret HTTP/1.1\r\n\r\n"), b"431")
        lines = [line for line in self.home.log.read_text().splitlines() if " web " in line and " - - " in line]
        self.assertEqual(sorted(re.search(r" web WARN \[\d+\] - - (\d+) in \d+\.\d\ds from 127\.0\.0\.1$", line).group(1)
                                for line in lines), ["400", "431", "505"])


if __name__ == "__main__":
    unittest.main()
