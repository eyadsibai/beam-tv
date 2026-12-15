"""beam open, type, gridtype, shot, peek, the media keys (play, pause, stop, ff, rew), pair
and devmode on an LG TV. With the scratch install and simulator of beam_lg_harness.py,
each test runs the real `beam` against the LG simulator, with BEAM_IMPL=go: the bash beam
with beam-core beside it, which does them in Go. The tests check that nothing ran an lgtv.

Every run has a scratch HOME, config, state, data and cache (lg_harness.Home), and no
BEAM_TV or LGTV_HOST from outside: nothing here can read the real config or reach a real TV.
HTTPS goes to a dead proxy, so devmode's calls to LG's server go nowhere unless pointed at
the simulator's stand-in (LGTV_DEVMODE_URL). The simulator can't draw an app's letter grid,
so grid typing is covered as far as "the grid isn't on the screen".
"""
import json
import os
import pathlib
import re
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
from lg_harness import SCREEN  # noqa: E402
from beam_lg_harness import GO, PROMPT, BeamTestCase, unreachable  # noqa: E402
from test_lg_screen import BLACK, NO_KEYBOARD, PEEKING, b64, png_info, solid_jpeg, solid_png  # noqa: E402

TYPE_USAGE = b"lgtv: usage: beam tv type [--enter] <text> | --stdin   (with the TV's keyboard open)\n"
OPEN_USAGE = b"lgtv: usage: beam tv open <url> | --stdin\n"
GRID_USAGE = b"lgtv: usage: beam tv gridtype [--replace] <text>   (Plex, Prime Video or Shahid, search open)\n"
NO_TOKEN = (b"lgtv: no Developer Mode token saved; run `beam tv devmode fetch` (after adding the TV in "
            b"`beam tv devmode gui`) or `beam tv devmode set <token>`\n")
UNREACHABLE_LG = re.compile(rb"lgtv: couldn't reach developer\.lge\.com \(.+\)\n\Z")
MPV = """
import json, os, socket, sys
log = {log!r}
sock = next(a.split("=", 1)[1] for a in sys.argv if a.startswith("--input-ipc-server="))
srv = socket.socket(socket.AF_UNIX)
srv.bind(sock)
srv.listen(1)
conn, _ = srv.accept()
frames, buf = [], b""
while len(frames) < {frames}:
    data = conn.recv(65536)
    if not data:
        break
    buf += data
    while b"\\n" in buf:
        line, buf = buf.split(b"\\n", 1)
        cmd = json.loads(line)["command"]
        frames.append(open(cmd[1], "rb").read().hex())
        conn.sendall(b'{{"request_id": 0, "error": "success"}}\\n')
        with open(log + ".part", "w") as f:
            json.dump({{"pid": os.getpid(), "argv": [a.replace(sock, "SOCK") for a in sys.argv[1:]],
                       "frames": frames}}, f)
        os.replace(log + ".part", log)
"""


class Links(BeamTestCase):
    URL = "https://example.com/watch?v=1&t=2"

    def test_open(self):
        self.ok("open", self.URL)
        s = self.sim.state()
        self.assertEqual(s["launches"], [{"id": "com.webos.app.browser", "params": {"target": self.URL}}])
        self.assertEqual(s["app"], "com.webos.app.browser")
        # what was on is noted, for close
        self.ok("close", "browser", out=b"closed Web Browser\nback to Live TV\n")

    def test_open_from_stdin(self):
        self.ok("open", "--stdin", input=f"  {self.URL}  \nignored\n".encode())
        self.assertEqual(self.sim.state()["launches"][0]["params"], {"target": self.URL})

    def test_open_needs_one_link(self):
        self.fails("open", err=OPEN_USAGE)
        self.fails("open", "a", "b", err=OPEN_USAGE)
        self.fails("open", "--stdin", "a", err=OPEN_USAGE, input=b"")
        self.fails("open", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"")
        self.fails("open", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"  \n")
        self.fails("open", "--stdin", err=b"lgtv: what came on stdin isn't UTF-8 text\n", input=b"\xff\n")
        self.assertEqual(self.sim.state()["launches"], [])

    def test_refused(self):
        self.sim.set(errors={"ssap://system.launcher/open": "401 insufficient permissions"})
        self.fails("open", self.URL, err=b"lgtv: open failed: 401 insufficient permissions\n")


class Typing(BeamTestCase):
    def test_type_into_the_tv_keyboard(self):
        self.sim.set(keyboard=True)
        self.ok("type", "hello", "world")
        self.assertEqual(self.sim.state()["text"], "hello world")
        self.ok("type", "--enter", "!")
        s = self.sim.state()
        self.assertEqual((s["text"], s["keys"]), ("hello world!", ["ENTER"]))

    def test_enter_alone(self):
        self.sim.set(keyboard=True)
        self.ok("type", "--enter")
        self.assertEqual(self.sim.state()["keys"], ["ENTER"])

    def test_type_warns_without_the_keyboard_but_still_types(self):
        self.ok("type", "hi", err=NO_KEYBOARD)
        self.assertEqual(self.sim.state()["text"], "hi")

    def test_type_needs_text(self):
        self.fails("type", err=TYPE_USAGE)

    def test_type_takes_the_text_on_stdin(self):
        self.sim.set(keyboard=True)
        self.ok("type", "--enter", "--stdin", input=b"hello world\n")
        s = self.sim.state()
        self.assertEqual((s["text"], s["keys"]), ("hello world", ["ENTER"]))
        self.fails("type", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"")
        self.fails("type", "--stdin", "more", err=TYPE_USAGE, input=b"x\n")

    def test_typed_text_keeps_its_spaces(self):
        self.sim.set(keyboard=True)
        self.ok("type", "--stdin", input=b"dune \n")
        self.ok("type", "--stdin", input=b"part two\r\n")
        self.assertEqual(self.sim.state()["text"], "dune part two")

    def test_refused(self):
        self.sim.set(keyboard=True, errors={"ssap://com.webos.service.ime/insertText": "401 insufficient permissions"})
        self.fails("type", "hi", err=b"lgtv: type failed: 401 insufficient permissions\n")

    def test_gridtype_needs_a_grid_app(self):
        self.fails("gridtype", "hello",
                   err=b"lgtv: the app on screen (com.webos.app.livetv) isn't one whose letter grid I know: "
                       b"Plex, Prime Video, Shahid\n")
        self.assertEqual(self.sim.state()["keys"], [])

    def test_gridtype_says_to_open_the_search_first(self):
        for app, title in (("cdp-30", "Plex"), ("amazon", "Prime Video")):
            with self.subTest(app=app):
                self.sim.set(app=app, clear=True)
                for args in (("hello",), ("--replace", "hello")):
                    self.fails("gridtype", *args,
                               err=f"lgtv: open {title}'s search first: its letter grid isn't on the screen\n".encode())
                self.assertEqual(self.sim.state()["keys"], [])

    def test_gridtype_needs_text(self):
        self.fails("gridtype", err=GRID_USAGE)

    def test_gridtype_refused(self):
        self.sim.set(errors={"ssap://com.webos.applicationManager/getForegroundAppInfo": "401 insufficient permissions"})
        self.fails("gridtype", "x", err=b"lgtv: gridtype failed: 401 insufficient permissions\n")


class Screenshots(BeamTestCase):
    def test_shot_saves_a_png_in_pictures(self):
        p = self.beam("shot")
        self.check(p, 0, p.stdout, b"", ("shot",))
        m = re.fullmatch(re.escape(str(self.home.pictures)).encode() + rb"/tv-\d{8}-\d{6}\.png\n", p.stdout)
        self.assertTrue(m, p.stdout)
        w, h, rgb = png_info(pathlib.Path(p.stdout.decode().strip()).read_bytes())
        self.assertEqual((w, h), (960, 540))
        for got, want in zip(rgb, SCREEN, strict=True):
            self.assertLessEqual(abs(got - want), 3, rgb)

    def test_shot_to_a_jpg_is_the_tvs_own_picture(self):
        self.ok("shot", "tv.jpg", out=b"tv.jpg\n")
        self.assertEqual((self.home.root / "tv.jpg").read_bytes(), solid_jpeg(SCREEN))
        (self.home.root / "sub").mkdir(exist_ok=True)
        self.ok("shot", "./sub/../tv2.JPEG", out=b"sub/../tv2.JPEG\n")
        self.ok("shot", "~/tv3.jpg", out=f"{self.home.root}/tv3.jpg\n".encode())

    def test_shot_to_stdout_is_a_png(self):
        p = self.beam("shot", "-")
        self.check(p, 0, p.stdout, b"", ("shot", "-"))
        self.assertEqual(png_info(p.stdout)[:2], (960, 540))

    def test_a_png_from_the_tv(self):
        self.sim.set(screenshot=b64(solid_png(64, 36, (200, 10, 10))))
        self.ok("shot", "a.png", out=b"a.png\n")
        self.assertEqual(png_info((self.home.root / "a.png").read_bytes()), (64, 36, (200, 10, 10)))
        self.ok("shot", "a.jpg", out=b"a.jpg\n")
        self.assertTrue((self.home.root / "a.jpg").read_bytes().startswith(b"\xff\xd8\xff"))

    def test_a_black_screenshot_says_why(self):
        self.sim.set(screenshot=[0, 0, 0])
        self.ok("shot", "black.png", out=b"black.png\n", err=BLACK)

    def test_shot_saves_png_or_jpg_only(self):
        for name in ("tv.gif", "tv", ".png", ""):
            with self.subTest(name=name):
                self.fails("shot", name, err=b"lgtv: beam tv shot saves a .png or a .jpg\n")
        self.assertEqual(self.sim.state()["shots"], 0)

    def test_refused(self):
        self.sim.set(errors={"ssap://tv/executeOneShot": "401 insufficient permissions"})
        self.fails("shot", "x.png", err=b"lgtv: shot failed: 401 insufficient permissions\n")
        self.mpv(1)
        self.fails("peek", err=PEEKING + b"lgtv: peek failed: 401 insufficient permissions\n")

    def mpv(self, frames):
        """A stand-in for mpv on beam's PATH, which notes its pid, its arguments and the frames
        it's sent (up to `frames`), then quits."""
        self.mpv_log = self.home.root / "mpv.log"
        self.mpv_log.unlink(missing_ok=True)
        stub = lg.stub(self.home.bin / "mpv", MPV.format(log=str(self.mpv_log), frames=frames))
        self.addCleanup(stub.unlink, missing_ok=True)

    def test_peek_needs_mpv(self):
        self.fails("peek", err=b"lgtv: peek needs mpv to show the TV's screen (sudo pacman -S mpv)\n")

    def test_peek_bad_interval(self):
        for arg in ("soon", "1,5", ""):
            with self.subTest(arg=arg):
                self.fails("peek", arg, err=b"lgtv: usage: beam tv peek [seconds between frames]\n")

    def test_peek_shows_frames_in_mpv(self):
        self.mpv(2)
        self.sim.set(screenshot=[0, 0, 0])
        self.ok("peek", "0.3", err=PEEKING + BLACK)
        seen = json.loads(self.mpv_log.read_text())
        self.assertEqual(seen["argv"], ["--really-quiet", "--title=LG TV", "--idle=yes", "--force-window=yes",
                                        "--image-display-duration=inf", "--keep-open=yes", "--no-osc",
                                        "--osd-level=0", "--input-ipc-server=SOCK"])
        self.assertEqual(seen["frames"], [solid_jpeg([0, 0, 0]).hex()] * 2)

    def test_peek_reads_the_interval_as_python_does(self):
        # float() takes any script's digits, and NaN with a sign: max(0.3, nan) is 0.3;
        # ASCII separators \x1c-\x1f are not float() whitespace
        for arg in ("٠.٣", "-nan", "+NaN"):
            with self.subTest(arg=arg):
                self.mpv(1)
                self.sim.set(screenshot=[0, 0, 0])
                self.ok("peek", arg, err=PEEKING + BLACK)
        for arg in ("\x1c1", "\x1f1"):
            with self.subTest(arg=arg):
                self.mpv(1)
                self.fails("peek", arg, err=b"lgtv: usage: beam tv peek [seconds between frames]\n")

    @unittest.skipUnless(GO, "lgtv exited 130, and the script went on")
    def test_ctrl_c_at_peek_stops_a_script_too(self):
        self.mpv(10 ** 6)
        harness.ctrl_c_ends_a_loop(self, [self.home.beam_path, "peek", "0.3"], lambda t: self.two_frames(),
                                   self.home.env, self.home.root)
        self.assertFalse(alive(json.loads(self.mpv_log.read_text())["pid"]), "mpv is still there")

    @unittest.skipUnless(GO, "signals the Go beam (BEAM_IMPL=go)")
    def test_peek_with_ctrl_c_ignored(self):
        self.mpv(20)
        p = harness.ignoring(self, "INT", [self.home.beam_path, "peek", "0.3"], self.home.env, self.home.root,
                             stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.two_frames()
        harness.outlives(self, p, signal.SIGINT)
        self.assertEqual((p.communicate(timeout=60), p.returncode), ((b"", PEEKING), 0))

    def two_frames(self):
        def shown():
            try:
                return len(json.loads(self.mpv_log.read_text())["frames"]) >= 2
            except (OSError, ValueError):   # not there yet, or half written
                return False
        lg.wait_for(shown, timeout=60, what="two frames")

    def test_peek_stops_on_sigterm_or_sighup_and_closes_mpv(self):
        # The Go beam is the process the bash beam execs; the Python lgtv is a child of the
        # bash beam's, which a SIGTERM to beam doesn't reach
        if not GO:
            self.skipTest("signals the Go beam (BEAM_IMPL=go)")
        # Where its folder of screenshots goes, mpv's socket in it: its path must stay short
        frames = pathlib.Path(tempfile.mkdtemp(prefix="bpk-", dir="/tmp"))
        self.addCleanup(shutil.rmtree, frames)
        for sig in (signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig):
                self.mpv(10 ** 6)
                p = subprocess.Popen([str(self.home.beam_path), "peek", "0.3"], cwd=self.home.root,
                                     env={**self.home.env, "TMPDIR": str(frames)}, stdout=subprocess.PIPE,
                                     stderr=subprocess.PIPE)
                try:
                    self.two_frames()
                    mpv = json.loads(self.mpv_log.read_text())["pid"]
                    self.assertTrue(list(frames.iterdir()))
                    p.send_signal(sig)
                    out, err = p.communicate(timeout=30)
                    self.assertEqual((p.returncode, out, err), (-sig, b"", PEEKING))
                    self.assertFalse(alive(mpv), "mpv is still there")
                    self.assertEqual(list(frames.iterdir()), [], "the TV's screenshots are still there")
                finally:
                    if p.poll() is None:
                        p.kill()
                        p.communicate()
                p.wait()
        self.assertEqual(self.home.lgtv_runs(), [])


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


class MediaKeys(BeamTestCase):
    def test_media_keys(self):
        for cmd in ("play", "pause", "stop", "ff", "rew"):
            self.ok(cmd)
        self.assertEqual(self.sim.state()["media"], ["play", "pause", "stop", "fastForward", "rewind"])

    def test_refused(self):
        self.sim.set(errors={"ssap://media.controls/fastForward": "401 insufficient permissions"})
        self.fails("ff", err=b"lgtv: ff failed: 401 insufficient permissions\n")

    def test_unanswered(self):
        self.sim.set(unanswered=["ssap://media.controls/pause"])
        self.fails("pause", err=b"lgtv: pause failed: the TV didn't answer\n")


class Pairing(BeamTestCase):
    def test_pair_asks_the_tv_again_and_keeps_the_key_private(self):
        prompts = self.sim.state()["prompts"]
        self.ok("pair", out=b"paired.\n", err=PROMPT)
        self.assertEqual(self.sim.state()["prompts"], prompts + 1)
        self.assertEqual(self.home.key.stat().st_mode & 0o777, 0o600)
        self.assertRegex(self.home.key.read_text(), r"^[0-9a-f]{32}\n?$")
        self.ok("vol", out=b"volume:  12 \n")   # the new key works

    def test_pairing_denied_on_the_tv(self):
        self.sim.set(forget=True, pairing="deny")
        self.fails("pair", err=PROMPT + b"lgtv: pairing refused: 403 User denied access\n")
        # An address names another TV: never this one paired instead
        prompts = self.sim.state()["prompts"]
        for args in (("pair", "127.0.0.9"), ("tv", "pair", "127.0.0.9")):
            self.fails(*args, code=2, err=b"beam: beam pair takes no address for the living (lg); to set up the TV at "
                                          b"an address: beam setup <ip>\n")
        self.assertEqual(self.sim.state()["prompts"], prompts)
        self.sim.set(pairing="accept")
        self.ok("pair", out=b"paired.\n", err=PROMPT)


class TheTVOff(BeamTestCase):
    def test_says_so_before_a_missing_argument(self):
        self.sim.set(power="off")
        for args in (("open", "https://example.com"), ("open",), ("type", "hi"), ("type",), ("gridtype", "x"),
                     ("gridtype",), ("shot",), ("shot", "x.gif"), ("peek", "soon"), ("play",), ("rew",), ("pair",)):
            with self.subTest(args=args):
                self.fails(*args, err=unreachable(self.sim.host))


class DevMode(BeamTestCase):
    TOKEN = "abcdEFGH1234_-"

    def token_file(self, tv="living"):
        return self.home.config.parent / "keys" / f"{tv}.lg-devmode-token"

    def setUp(self):
        super().setUp()
        for f in self.token_file().parent.glob("*.lg-devmode-token"):
            f.unlink()
        self.url = {"LGTV_DEVMODE_URL": f"http://{self.sim.host}:1817"}

    def test_no_token(self):
        for args in ((), ("renew",), ("status",)):
            with self.subTest(args=args):
                self.fails("devmode", *args, err=NO_TOKEN)

    def test_quiet_without_a_token(self):
        self.ok("devmode", "--quiet")
        self.ok("devmode", "renew", "--quiet")

    def test_status_and_renew_at_lgs_stand_in(self):
        self.sim.set(devmode_token=self.TOKEN)
        env = {**self.url, "LGTV_DEVMODE_TOKEN": self.TOKEN}
        self.ok("devmode", "status", env=env, out=b"Developer Mode session: 512:00:00 remaining\n")
        self.assertEqual(self.sim.state()["devmode"], {"checks": 1, "resets": 0})
        self.ok("devmode", "renew", env=env, out=b"Developer Mode session renewed (512:00:00 remaining)\n")
        self.ok("devmode", env=env, out=b"Developer Mode session renewed (512:00:00 remaining)\n")
        self.assertEqual(self.sim.state()["devmode"], {"checks": 3, "resets": 2})
        self.fails("devmode", "status", env={**self.url, "LGTV_DEVMODE_TOKEN": "otherToken123"},
                   err=b"lgtv: LG refused the Developer Mode token (Invalid session token)\n")

    def test_a_refusal_never_says_the_token(self):
        # LG's server saying the token back in its refusal: not in the journal
        self.sim.set(devmode_token=self.TOKEN, devmode_echo=True)
        self.addCleanup(self.sim.set, devmode_echo=False)
        self.fails("devmode", "status", env={**self.url, "LGTV_DEVMODE_TOKEN": "otherToken123"},
                   err=b"lgtv: LG refused the Developer Mode token (Invalid session token ... (sessionToken=...))\n")

    def test_set_saves_the_token_then_renews(self):
        self.sim.set(devmode_token=self.TOKEN)
        self.ok("devmode", "set", self.TOKEN, env=self.url, out=b"Developer Mode session renewed (512:00:00 remaining)\n")
        self.assertEqual(self.token_file().read_text(), self.TOKEN + "\n")
        self.assertEqual(self.token_file().stat().st_mode & 0o777, 0o600)
        self.ok("devmode", "status", env=self.url, out=b"Developer Mode session: 512:00:00 remaining\n")

    def test_lgs_server_out_of_reach(self):
        p = self.beam("devmode", "set", self.TOKEN)   # HTTPS goes to a dead proxy here
        self.check(p, 1, b"", UNREACHABLE_LG, ("devmode", "set"))
        self.assertEqual(self.token_file().read_text(), self.TOKEN + "\n")

    def test_a_hang_up_keeps_the_token_out(self):
        # The weekly renew's errors go to the journal: a server that hangs up without an
        # answer is said as Python says it, and the link (whose query is the token) isn't.
        srv = socket.create_server(("127.0.0.1", 0))
        self.addCleanup(srv.close)

        def hang_up():
            while True:
                try:
                    c, _ = srv.accept()
                except OSError:
                    return
                c.recv(4096)
                c.close()

        threading.Thread(target=hang_up, daemon=True).start()
        env = {"LGTV_DEVMODE_URL": f"http://127.0.0.1:{srv.getsockname()[1]}", "LGTV_DEVMODE_TOKEN": self.TOKEN}
        for args in (("status",), ("renew",)):
            with self.subTest(args=args):
                p = self.beam("devmode", *args, env=env)
                self.assertNotIn(self.TOKEN.encode(), p.stderr + p.stdout)
                self.check(p, 1, b"", b"lgtv: couldn't reach developer.lge.com "
                                      b"(Remote end closed connection without response)\n", ("devmode", *args))

    def test_bad_tokens_and_usage(self):
        for tok in ("short", "has space in it", "semi;colon;s"):
            with self.subTest(tok=tok):
                self.fails("devmode", "set", tok, err=b"lgtv: that doesn't look like an LG Developer Mode sessionToken\n")
        for tok in ("short", "other Tok+en/1&2", r"bad\tok/123", "toké123456"):
            with self.subTest(env_tok=tok):
                self.fails("devmode", "status", env={**self.url, "LGTV_DEVMODE_TOKEN": tok},
                           err=b"lgtv: LGTV_DEVMODE_TOKEN doesn't look like an LG Developer Mode token; "
                               b"unset LGTV_DEVMODE_TOKEN or set it to the token\n")
        self.token_file().parent.mkdir(parents=True, exist_ok=True)
        self.token_file().write_text("bad\\tok/123\n")
        self.fails("devmode", "status", env=self.url,
                   err=f"lgtv: {self.token_file()} doesn't look like an LG Developer Mode token; "
                       f"run `beam tv devmode fetch` (after adding the TV in `beam tv devmode gui`) "
                       f"or `beam tv devmode set <token>`\n".encode())
        self.token_file().unlink()
        self.fails("devmode", "set", err=b"lgtv: usage: beam tv devmode set <sessionToken>\n")
        self.fails("devmode", "frob",
                   err=b"lgtv: usage: beam tv devmode [renew [--quiet] | status | fetch | set <token> | gui]\n")
        self.fails("devmode", "gui", err=b"lgtv: webos-dev-manager isn't installed (run: just switch)\n")
        self.assertFalse(self.token_file().exists())

    def test_fetch_needs_dev_manager_devices(self):
        nova = self.home.root / ".webos" / "ose" / "novacom-devices.json"
        self.addCleanup(lambda: nova.unlink(missing_ok=True))
        self.fails("devmode", "fetch",
                   err=f"lgtv: no webOS Dev Manager devices in {nova}; add the TV in `beam tv devmode gui` first, "
                       "or pass the token directly with `beam tv devmode set <token>`\n".encode())
        nova.parent.mkdir(parents=True, exist_ok=True)
        nova.write_text("[]")
        self.fails("devmode", "fetch", err=f"lgtv: {nova} has no devices\n".encode())
        nova.write_text(json.dumps([{"name": "tv", "host": self.sim.host, "port": 9922}]))
        self.fails("devmode", "fetch", err=f"lgtv: device 'tv' in {nova} has no SSH privateKey\n".encode())
        nova.write_text(json.dumps([{"name": "tv", "host": self.sim.host, "privateKey": {"openSsh": "tv_key"}}]))
        self.fails("devmode", "fetch", err=f"lgtv: SSH key {self.home.root / '.ssh' / 'tv_key'} not found\n".encode())

    def test_renew_goes_to_every_lg_tv_with_a_token(self):
        # The weekly timer's beam devmode renew: each LG TV with a token, in the config's order;
        # one refused doesn't stop the rest, and makes the exit 1
        self.home.tvs(("den", "lg 127.0.0.9"), ("living", f"lg {self.sim.host}"), ("box", "samsung 127.0.0.9"),
                      ("attic", "lg 127.0.0.8"))
        self.token_file("den").parent.mkdir(parents=True, exist_ok=True)
        self.token_file("den").write_text("denToken1234\n")
        self.token_file("living").write_text(self.TOKEN + "\n")
        self.token_file("box").write_text("boxToken1234\n")   # not an LG TV: left alone
        self.token_file("attic").write_text("")               # empty: no token
        self.sim.set(devmode_token=self.TOKEN)
        self.fails("devmode", "renew", env=self.url, out=b"Developer Mode session renewed (512:00:00 remaining)\n",
                   err=b"lgtv: LG refused the Developer Mode token (Invalid session token)\n")
        self.assertEqual(self.sim.state()["devmode"], {"checks": 1, "resets": 1})
        # named, only that TV
        self.ok("living", "devmode", "renew", env=self.url, out=b"Developer Mode session renewed (512:00:00 remaining)\n")
        self.fails("-t", "den", "devmode", "renew", env=self.url,
                   err=b"lgtv: LG refused the Developer Mode token (Invalid session token)\n")
        self.ok("devmode", "renew", "--quiet", env={**self.url, "BEAM_TV": "attic"})
        self.assertEqual(self.sim.state()["devmode"], {"checks": 2, "resets": 2})


class Scenes(BeamTestCase):
    def test_a_command_wins_over_a_scene_called_like_it(self):
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir(exist_ok=True)
        (scenes / "pause").write_text("notify from the scene\n")
        self.addCleanup((scenes / "pause").unlink)
        self.ok("pause")
        s = self.sim.state()
        self.assertEqual((s["media"], s["toasts"]), (["pause"], []))


class Speaker(BeamTestCase):
    def test_a_linked_speaker_changes_nothing_here(self):
        self.home.tvs(("living", f"lg {self.sim.host} speaker=den"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.9"\n')
        self.ok("play")
        self.ok("open", "https://example.com")
        self.assertEqual(self.sim.state()["media"], ["play"])


@unittest.skipUnless(sys.platform.startswith("linux"),
                     "two simulators need two loopback addresses, and only Linux has more than 127.0.0.1")
class WhichTV(BeamTestCase):
    two_tvs = True

    def test_the_tv_named_first(self):
        self.ok("bedroom", "play")
        self.ok("bed", "open", "https://example.com")
        self.sim2.set(keyboard=True)
        self.ok("-t", "bedroom", "type", "hi")
        self.ok("bed", "shot", "bed.jpg", out=b"bed.jpg\n")
        self.assertEqual([s.state()["media"] for s in self.sims()], [[], ["play"]])
        self.assertEqual([s.state()["text"] for s in self.sims()], ["", "hi"])
        self.assertEqual([s.state()["shots"] for s in self.sims()], [0, 1])
        self.assertEqual(self.sim2.state()["app"], "com.webos.app.browser")


class HandedBack(BeamTestCase):
    """Another kind of TV, one only set up for casting: the bash beam answers, as before. (The
    kinds with a driver have contracts of their own.)"""

    hands_back = True

    def test_another_kind_of_tv(self):
        self.home.tvs(("living", f"lg {self.sim.host}"), ("box", "dlna 127.0.0.9"))
        for args in (("box", "open", "https://example.com"), ("-t", "box", "type", "hi"), ("box", "gridtype", "x"),
                     ("box", "shot"), ("box", "peek"), ("box", "play"), ("box", "rew"), ("box", "pair")):
            with self.subTest(args=args):
                p = self.same_both_ways(*args)
                self.assertEqual(p.returncode, 1)
                self.assertIn(b"is set up for casting only", p.stderr)
        p = self.same_both_ways("box", "devmode", "status")
        self.assertEqual((p.returncode, p.stderr), (1, b"beam: devmode is for LG webOS TVs only\n"))


def tearDownModule():
    if not sys.platform.startswith("linux"):
        lg.release_sim()


if __name__ == "__main__":
    unittest.main()
