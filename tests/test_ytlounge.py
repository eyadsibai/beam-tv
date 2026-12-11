"""ytlounge.youtube_screen against a stand-in DIAL server on loopback: the overall deadline,
the re-attach of a YouTube started over SSAP, and never stopping one this process launched
moments ago (#148). See tests/contract/test_lg.py for the same through lgtv and the simulator.
"""
import http.server
import os
import sys
import threading
import time
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / ".local" / "share" / "beam"))
import ytlounge  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN


class DIAL(http.server.ThreadingHTTPServer):
    """The TV's DIAL server for YouTube: running or not, the screen id it names (if it ever
    does: screens), and the requests that change things."""

    def __init__(self, running=False, screens=True, reattach=True, refuse_stop=False):
        self.running, self.screens, self.reattach, self.refuse_stop = running, screens, reattach, refuse_stop
        self.screen, self.log = None, []
        super().__init__(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.serve_forever, daemon=True).start()

    def stop(self):
        self.shutdown()
        self.server_close()


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, status, body=b""):
        self.send_response(status)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        d = self.server
        extra = ""
        if d.running:
            extra = f"<additionalData>{f'<screenId>{d.screen}</screenId>' if d.screen else ''}</additionalData>"
        self.reply(200, f"<service><state>{'running' if d.running else 'stopped'}</state>{extra}</service>".encode())

    def do_POST(self):
        d = self.server
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        d.log.append("POST")
        if d.screens and (not d.running or d.reattach):
            d.screen = "s1"
        d.running = True
        self.reply(201)

    def do_DELETE(self):
        d = self.server
        d.log.append("DELETE")
        if d.refuse_stop:
            return self.reply(403)
        d.running, d.screen = False, None
        self.reply(200)


class YouTubeScreen(unittest.TestCase):
    def dial(self, **kw):
        d = DIAL(**kw)
        self.addCleanup(d.stop)
        patches = [mock.patch.object(ytlounge, "DIAL_PORT", d.server_address[1]),
                   mock.patch.object(ytlounge, "REATTACH", 1),
                   mock.patch.object(ytlounge, "SETTLE", 0),
                   mock.patch.object(ytlounge, "_launched", {})]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)
        return d

    def screen(self, wait):
        return ytlounge.youtube_screen("127.0.0.1", wait)

    def test_a_running_app_without_a_screen_is_launched_again(self):
        d = self.dial(running=True)
        self.assertEqual(self.screen(10), "s1")
        self.assertEqual(d.log, ["POST"])

    def test_one_that_wont_reattach_is_stopped_and_started(self):
        d = self.dial(running=True, reattach=False)
        self.assertEqual(self.screen(10), "s1")
        self.assertEqual(d.log, ["POST", "DELETE", "POST"])

    def test_the_whole_wait_is_bounded(self):
        d = self.dial(running=True, screens=False)
        began = time.monotonic()
        with self.assertRaisesRegex(ytlounge.YouTubeError, "didn't give a screen id"):
            self.screen(4)
        self.assertLess(time.monotonic() - began, 8)
        self.assertEqual(d.log, ["POST", "DELETE", "POST"])   # re-attach gave up (1 s) with time left

    def test_no_restart_when_the_reattach_wait_outlasts_the_deadline(self):
        d = self.dial(running=True, screens=False)
        with mock.patch.object(ytlounge, "REATTACH", 10), \
                self.assertRaisesRegex(ytlounge.YouTubeError, "didn't give a screen id"):
            self.screen(2)
        self.assertEqual(d.log, ["POST"])

    def test_an_app_this_process_just_launched_isnt_stopped(self):
        d = self.dial(screens=False)
        with self.assertRaises(ytlounge.YouTubeError):
            self.screen(2)   # launched it; it's still starting, with no screen yet
        self.assertEqual(d.log, ["POST"])
        with self.assertRaises(ytlounge.YouTubeError):
            self.screen(3)   # running now, but only just launched: launched again, never stopped
        self.assertEqual(d.log, ["POST", "POST"])

    def test_a_refused_stop_says_so(self):
        d = self.dial(running=True, reattach=False, refuse_stop=True)
        with self.assertRaisesRegex(ytlounge.YouTubeError,
                                    r"^couldn't stop the TV's YouTube app over DIAL to start it again \(HTTP Error 403"):
            self.screen(10)
        self.assertEqual(d.log, ["POST", "DELETE"])


if __name__ == "__main__":
    unittest.main()
