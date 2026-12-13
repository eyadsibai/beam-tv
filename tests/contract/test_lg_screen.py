"""An LG TV's commands (beam tv), part 2: what goes to the screen and comes back from it. Remote
keys and the pointer socket, typing (the TV's keyboard, and the letter grids of Plex, Prime
Video and Shahid), toasts, links, screenshots and peek, `beam tv pipe` (the bar's
connection) and `beam tv remote`. See test_lg.py for how these run.

The simulator can't draw an app's letter grid, so grid typing is covered as far as "the grid
isn't on the screen"; walking a real grid is left to the Go tests (core/internal/drivers/lg/grid_test.go).
"""
import ast
import base64
import json
import os
import pathlib
import pty
import re
import select
import struct
import subprocess
import sys
import threading
import time
import unittest
import zlib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import lg_harness as lg  # noqa: E402
from lg_harness import HOME_APP, LIVETV, SCREEN  # noqa: E402

NO_KEYBOARD = (b"lgtv: warning: the TV's system keyboard isn't open. Apps like Plex, YouTube, Prime Video and "
               b"Shahid draw their own letter grid, which only takes arrow keys; typing reaches the grey webOS "
               b"keyboard (Web Browser, home search, some apps). For Plex, Prime Video and Shahid use: "
               b"beam tv gridtype <text>; for YouTube: beam tv ytsearch / beam tv youtube.\n")
BLACK = (b"note: the screenshot is black: the TV hides protected video (Netflix, Prime Video, live TV, "
         b"HDMI inputs) from screenshots\n")
PEEKING = b"watching the TV; close the window or press Ctrl+C to stop\n"


def solid_jpeg(rgb):
    """The simulator's own screenshot JPEG, from its solid_jpeg() (which needs only struct)."""
    tree = ast.parse(lg.SIM.read_text())
    fn = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "solid_jpeg")
    ns = {"struct": struct}
    exec(compile(ast.Module([fn], []), str(lg.SIM), "exec"), ns)  # noqa: S102 (our own file)
    return ns["solid_jpeg"](rgb)


def png_info(data):
    """(width, height, (r, g, b) of the top-left pixel) of an 8-bit RGB or RGBA PNG."""
    assert data.startswith(b"\x89PNG\r\n\x1a\n"), data[:8]
    pos, idat, size = 8, b"", None
    while pos < len(data):
        n, kind = struct.unpack(">I4s", data[pos:pos + 8])
        body = data[pos + 8:pos + 8 + n]
        if kind == b"IHDR":
            w, h, depth, color = struct.unpack(">IIBB", body[:10])
            assert depth == 8 and color in (2, 6), (depth, color)
            size = (w, h)
        elif kind == b"IDAT":
            idat += body
        pos += 12 + n
    raw = zlib.decompress(idat)
    return (*size, tuple(raw[1:4]))


def solid_png(w, h, rgb):
    def chunk(kind, body):
        return struct.pack(">I", len(body)) + kind + body + struct.pack(">I", zlib.crc32(kind + body))
    rows = (b"\0" + bytes(rgb) * w) * h
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


def b64(data):
    return base64.b64encode(data).decode()


class Keys(lg.LGTestCase):
    def test_keys(self):
        self.ok("key", "up", "DOWN", "Enter", "back")
        self.assertEqual(self.sim.state()["keys"], ["UP", "DOWN", "ENTER", "BACK"])

    def test_keys_do_what_the_remote_does(self):
        self.ok("key", "volumeup", "home")
        s = self.sim.state()
        self.assertEqual((s["volume"], s["app"]), (13, HOME_APP))

    def test_key_needs_a_key(self):
        self.fails("key", err=b"lgtv: usage: beam tv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... "
                              b"(several allowed)\n")


class Typing(lg.LGTestCase):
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
        self.fails("type", err=b"lgtv: usage: beam tv type [--enter] <text> | --stdin   (with the TV's keyboard open)\n")

    def test_type_takes_the_text_on_stdin(self):
        # Off the command line, which any program on the computer can read
        self.sim.set(keyboard=True)
        self.ok("type", "--enter", "--stdin", input=b"hello world\n")
        s = self.sim.state()
        self.assertEqual((s["text"], s["keys"]), ("hello world", ["ENTER"]))
        self.fails("type", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"")
        self.fails("type", "--stdin", "more", err=b"lgtv: usage: beam tv type [--enter] <text> | --stdin   "
                                                  b"(with the TV's keyboard open)\n", input=b"x\n")

    def test_typed_text_keeps_its_spaces(self):
        # beam web types as you go: "dune " then "part two" is "dune part two", not "dunepart two"
        self.sim.set(keyboard=True)
        self.ok("type", "--stdin", input=b"dune \n")
        self.ok("type", "--stdin", input=b"part two\r\n")
        self.assertEqual(self.sim.state()["text"], "dune part two")

    def test_gridtype_needs_a_grid_app(self):
        self.fails("gridtype", "hello",
                   err=b"lgtv: the app on screen (com.webos.app.livetv) isn't one whose letter grid I know: "
                       b"Plex, Prime Video, Shahid\n")
        self.assertEqual(self.sim.state()["keys"], [])

    def test_gridtype_says_to_open_the_search_first(self):
        # The simulator can't draw an app's letter grid, so this is as far as grid typing goes here
        for app, title in (("cdp-30", "Plex"), ("amazon", "Prime Video")):
            with self.subTest(app=app):
                self.sim.set(app=app, clear=True)
                for args in (("hello",), ("--replace", "hello")):
                    self.fails("gridtype", *args,
                               err=f"lgtv: open {title}'s search first: its letter grid isn't on the screen\n".encode())
                self.assertEqual(self.sim.state()["keys"], [])

    def test_gridtype_needs_text(self):
        self.fails("gridtype", err=b"lgtv: usage: beam tv gridtype [--replace] <text>   "
                                   b"(Plex, Prime Video or Shahid, search open)\n")


class Toasts(lg.LGTestCase):
    def test_notify(self):
        self.ok("notify", "dinner", "is", "ready")
        self.assertEqual(self.sim.state()["toasts"], ["dinner is ready"])

    def test_notify_needs_a_message(self):
        self.fails("notify", err=b"lgtv: usage: beam tv notify <message>\n")


class Links(lg.LGTestCase):
    URL = "https://example.com/watch?v=1&t=2"

    def test_open(self):
        self.ok("open", self.URL)
        s = self.sim.state()
        self.assertEqual(s["launches"], [{"id": "com.webos.app.browser", "params": {"target": self.URL}}])
        self.assertEqual(s["app"], "com.webos.app.browser")
        self.ok("close", "browser", out=b"closed Web Browser\nback to Live TV\n")

    def test_open_from_stdin(self):
        self.ok("open", "--stdin", input=f"{self.URL}\nignored\n".encode())
        self.assertEqual(self.sim.state()["launches"][0]["params"], {"target": self.URL})

    def test_open_needs_one_link(self):
        usage = b"lgtv: usage: beam tv open <url> | --stdin\n"
        self.fails("open", err=usage)
        self.fails("open", "a", "b", err=usage)
        self.fails("open", "--stdin", "a", err=usage, input=b"")
        self.fails("open", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"")
        self.fails("open", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"  \n")
        self.assertEqual(self.sim.state()["launches"], [])


class Screenshots(lg.LGTestCase):
    def test_shot_saves_a_png_in_pictures(self):
        p = self.lgtv("shot")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        m = re.fullmatch(re.escape(str(self.home.pictures)).encode() + rb"/tv-\d{8}-\d{6}\.png\n", p.stdout)
        self.assertTrue(m, p.stdout)
        w, h, rgb = png_info(pathlib.Path(p.stdout.decode().strip()).read_bytes())
        self.assertEqual((w, h), (960, 540))
        for got, want in zip(rgb, SCREEN, strict=True):
            self.assertLessEqual(abs(got - want), 3, rgb)
        self.assertEqual(self.sim.state()["fetches"], 1)

    def test_shot_to_a_jpg_is_the_tvs_own_picture(self):
        self.ok("shot", "tv.jpg", out=b"tv.jpg\n")
        self.assertEqual((self.home.root / "tv.jpg").read_bytes(), solid_jpeg(SCREEN))

    def test_shot_to_stdout_is_a_png(self):
        p = self.lgtv("shot", "-")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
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
        self.assertEqual(png_info((self.home.root / "black.png").read_bytes())[2], (0, 0, 0))

    def test_shot_saves_png_or_jpg_only(self):
        self.fails("shot", "tv.gif", err=b"lgtv: beam tv shot saves a .png or a .jpg\n")
        self.assertEqual(self.sim.state()["shots"], 0)

    def test_peek_needs_mpv(self):
        self.fails("peek", err=b"lgtv: peek needs mpv to show the TV's screen (sudo pacman -S mpv)\n")

    def test_peek_bad_interval(self):
        self.fails("peek", "soon", err=b"lgtv: usage: beam tv peek [seconds between frames]\n")

    def test_peek_shows_frames_in_mpv(self):
        log = self.home.root / "mpv.log"
        mpv = lg.stub(self.home.bin / "mpv", f"""
import json, os, shutil, socket, sys
log = {str(log)!r}
sock = next(a.split("=", 1)[1] for a in sys.argv if a.startswith("--input-ipc-server="))
srv = socket.socket(socket.AF_UNIX)
srv.bind(sock)
srv.listen(1)
conn, _ = srv.accept()
frames, buf = [], b""
while len(frames) < 2:
    data = conn.recv(65536)
    if not data:
        break
    buf += data
    while b"\\n" in buf:
        line, buf = buf.split(b"\\n", 1)
        cmd = json.loads(line)["command"]
        frames.append(open(cmd[1], "rb").read().hex())
        conn.sendall(b'{{"request_id": 0, "error": "success"}}\\n')
with open(log, "w") as f:
    json.dump({{"argv": [a.replace(sock, "SOCK") for a in sys.argv[1:]], "frames": frames}}, f)
""")
        try:
            self.sim.set(screenshot=[0, 0, 0])
            p = self.lgtv("peek", "0.3", timeout=60)
            self.assertEqual((p.returncode, p.stdout, p.stderr), (0, b"", PEEKING + BLACK))
            seen = json.loads(log.read_text())
            self.assertEqual(seen["argv"], ["--really-quiet", "--title=LG TV", "--idle=yes", "--force-window=yes",
                                            "--image-display-duration=inf", "--keep-open=yes", "--no-osc",
                                            "--osd-level=0", "--input-ipc-server=SOCK"])
            self.assertEqual(seen["frames"], [solid_jpeg([0, 0, 0]).hex()] * 2)
        finally:
            mpv.unlink()


class Pipe(lg.LGTestCase):
    """lgtv pipe: commands on stdin, one per line; what changes on the TV, as JSON lines."""

    def start(self):
        p = self.home.popen("pipe", stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(self.reap, p)
        return p, lg.Lines(p.stdout)

    def reap(self, p):
        if p.poll() is None:
            p.kill()
        p.wait()
        for f in (p.stdin, p.stdout, p.stderr):
            if f and not f.closed:
                f.close()

    def send(self, p, *lines):
        for line in lines:
            p.stdin.write(line.encode() + b"\n")
        p.stdin.flush()

    def expect(self, lines, *want):
        for w in want:
            self.assertEqual(lines.next(), w.encode() + b"\n")

    def opened(self):
        p, lines = self.start()
        self.expect(lines, '{"ready": true, "keyboard": false}', f'{{"app": "{LIVETV}", "grid": ""}}',
                    '{"power": "Active"}')
        return p, lines

    def test_keys_pointer_and_text(self):
        p, lines = self.opened()
        self.send(p, "key up", "key Back", "move 3 -4", "move 2.6 1", "click", "scroll -5",
                  "text héllo", "del 2", "enter", "key")
        lg.wait_for(lambda: "ENTER" in self.sim.state()["keys"], what="enter")
        s = self.sim.state()
        self.assertEqual(s["keys"], ["UP", "BACK", "ENTER"])
        self.assertEqual(s["pointer"], [{"type": "move", "dx": "3", "dy": "-4", "down": "0"},
                                        {"type": "move", "dx": "2", "dy": "1", "down": "0"},
                                        {"type": "click"}, {"type": "scroll", "dx": "0", "dy": "-5"}])
        self.assertEqual(s["text"], "hél")
        p.stdin.close()
        self.assertEqual(p.wait(15), 0)
        self.assertEqual(p.stderr.read(), b"")
        self.assertIsNone(lines.next(1))

    def test_bad_lines_are_ignored(self):
        p, lines = self.opened()
        self.send(p, "frob", "move x y", "del many", "scroll", "seek 10", "wake", "key down")
        lg.wait_for(lambda: self.sim.state()["keys"] == ["DOWN"], what="the key after the bad lines")
        p.stdin.close()
        self.assertEqual(p.wait(15), 0)
        self.assertEqual(p.stderr.read(), b"")

    def test_what_changes_on_the_tv(self):
        p, lines = self.opened()
        self.sim.set(keyboard=True)
        self.expect(lines, '{"keyboard": true}')
        self.sim.set(keyboard=False)
        self.expect(lines, '{"keyboard": false}')
        self.sim.set(app="netflix")
        self.expect(lines, '{"app": "netflix", "grid": ""}')
        self.sim.set(app="cdp-30")
        self.expect(lines, '{"app": "cdp-30", "grid": "Plex"}')
        self.sim.set(app="amazon")
        self.expect(lines, '{"app": "amazon", "grid": "Prime Video"}')
        self.sim.set(power="Screen Off")
        self.expect(lines, '{"power": "Screen Off"}')
        self.send(p, "wake")
        self.expect(lines, '{"power": "Active"}')
        p.stdin.close()
        self.assertEqual(p.wait(15), 0)

    def test_text_on_a_letter_grid(self):
        p, lines = self.opened()
        self.sim.set(app="cdp-30")
        self.expect(lines, '{"app": "cdp-30", "grid": "Plex"}')
        self.send(p, "text abc")
        # The simulator draws no grid: after three tries, what's in the bar's box didn't arrive
        self.expect(lines, '{"grid_left": 0, "grid_error": "open Plex\'s search first: its letter grid isn\'t on '
                           'the screen (3 typed in the box didn\'t reach the TV)"}')
        self.assertEqual(self.sim.state()["text"], "")
        self.sim.set(keyboard=True)   # with the TV's own keyboard up, text goes there instead
        self.expect(lines, '{"keyboard": true}')
        self.send(p, "text abc", "enter")
        lg.wait_for(lambda: self.sim.state()["keys"] == ["ENTER"], what="enter")
        self.assertEqual(self.sim.state()["text"], "abc")
        p.stdin.close()
        self.assertEqual(p.wait(15), 0)

    def test_the_tv_turning_off(self):
        p, lines = self.opened()
        self.sim.set(power="off")
        # On the way down a real TV says "Active" with processing "Request Power Off" (no
        # change to say), then "Active Standby"; then the connection goes
        self.expect(lines, '{"power": "Active Standby"}')
        self.assertEqual(p.wait(15), 1)
        self.assertEqual(p.stderr.read(), b"lgtv: lost the connection to the TV\n")


class Remote(lg.LGTestCase):
    def test_remote_needs_a_terminal(self):
        self.fails("remote", err=b"lgtv: remote needs a terminal\n", input=b"")

    def test_remote_in_a_terminal(self):
        master, slave = pty.openpty()
        p = self.home.popen("remote", stdin=slave, stdout=slave, stderr=subprocess.PIPE)
        os.close(slave)
        out = bytearray()

        def read():
            while True:
                try:
                    ready, _, _ = select.select([master], [], [], 0.2)
                    if ready:
                        chunk = os.read(master, 4096)
                        if not chunk:
                            return
                        out.extend(chunk)
                    elif p.poll() is not None:
                        return
                except OSError:
                    return
        reader = threading.Thread(target=read, daemon=True)
        reader.start()
        try:
            lg.wait_for(lambda: "🎮 remote keys".encode() in out, what="the remote's prompt")
            for keys, want in ((b"\x1b[A", ["UP"]), (b"h", ["UP", "HOME"]), (b"+", ["UP", "HOME", "VOLUMEUP"])):
                os.write(master, keys)
                lg.wait_for(lambda w=want: self.sim.state()["keys"] == w, what=f"keys {want}")
            os.write(master, b"c")
            lg.wait_for(lambda: b"mouse  (arrows move" in out, what="mouse mode")
            os.write(master, b"\x1b[C")
            lg.wait_for(lambda: {"type": "move", "dx": "30", "dy": "0", "down": "0"} in self.sim.state()["pointer"],
                        what="the pointer to move")
            os.write(master, b"\r")
            lg.wait_for(lambda: {"type": "click"} in self.sim.state()["pointer"], what="a click")
            # The pointer is woken (a move of nothing) as mouse mode starts
            self.assertEqual(self.sim.state()["pointer"], [{"type": "move", "dx": "0", "dy": "0", "down": "0"},
                                                           {"type": "move", "dx": "30", "dy": "0", "down": "0"},
                                                           {"type": "click"}])
            os.write(master, b"c")   # back to remote keys
            time.sleep(0.3)
            os.write(master, b"q")
            self.assertEqual(p.wait(15), 0)
            self.assertEqual(p.stderr.read(), b"")
            self.assertIn(b"remote: arrows move", out)
        finally:
            if p.poll() is None:
                p.kill()
                p.wait()
            p.stderr.close()
            reader.join(5)
            os.close(master)


if __name__ == "__main__":
    unittest.main()
