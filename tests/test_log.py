"""Beam's log, ~/.local/state/beam/beam.log: its one line format, rotation, writers at once,
that it never breaks a command, beam logs, beam log, the bundle, and that no secret reaches
it. Every test runs in a scratch HOME with no TV of the user's: BEAM_TV and LGTV_HOST blank."""
import concurrent.futures
import http.client
import json
import os
import pathlib
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
SHARE = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE))
import tvcommon  # noqa: E402

LINE = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}[+-]\d{4} [a-z][a-z0-9-]* (DEBUG|INFO|WARN|ERROR) \[\d+\] .*$")
SECRET = "s3cretT0ken"
LINK = f"https://www.youtube.com/watch?v=dQw4w9WgXcQ&token={SECRET}"


def sandbox_env(home):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("BEAM_", "LGTV_", "XDG_"))}
    env.update(HOME=str(home), XDG_CONFIG_HOME=str(home / "config"), XDG_STATE_HOME=str(home / "state"),
               XDG_RUNTIME_DIR=str(home / "run"), BEAM_TV="", LGTV_HOST="", BEAM_NO_CORE="1",
               PATH=f"{home / 'bin'}{os.pathsep}{BIN}{os.pathsep}{os.environ['PATH']}")
    return env


class Sandbox(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = pathlib.Path(tmp.name)
        (self.home / "bin").mkdir()
        (self.home / "run").mkdir(mode=0o700)
        self.env = sandbox_env(self.home)
        patcher = mock.patch.dict(os.environ, self.env, clear=True)
        patcher.start()
        self.addCleanup(patcher.stop)
        tvcommon._debug = None
        self.addCleanup(setattr, tvcommon, "_debug", None)
        self.log = self.home / "state" / "beam" / "beam.log"

    def lines(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def beam(self, *args, input=None, **env):
        return subprocess.run([str(BIN / "beam"), *args], capture_output=True, text=True, timeout=120,
                              env={**self.env, **env}, input=input, check=False)

    def config(self, text):
        p = self.home / "config" / "beam" / "config"
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)

    def stub(self, name, body):
        p = self.home / "bin" / name
        p.write_text(f"#!{sys.executable}\n{body}")
        p.chmod(0o755)


class PythonLogTests(Sandbox):
    def test_one_line_format_made_private(self):
        tvcommon.log("lgtv", "ERROR", f"no answer from 192.168.1.20 for {LINK} (aa:bb:cc:dd:ee:ff)\nsecond line")
        (line,) = self.lines()
        self.assertRegex(line, LINE)
        self.assertIn(" lgtv ERROR [", line)
        self.assertIn("no answer from 192.168.1.20 for the link (the MAC) second line", line)
        self.assertNotIn(SECRET, line)
        self.assertEqual(stat.S_IMODE(self.log.stat().st_mode), 0o600)

    def test_debug_lines_only_when_asked(self):
        tvcommon.log("lgtv", "DEBUG", "hidden")
        self.assertEqual(self.lines(), [])
        with mock.patch.dict(os.environ, {"BEAM_DEBUG": "1"}):
            tvcommon.log("lgtv", "DEBUG", "shown")
        self.config("BEAM_LOG_DEBUG=1\n")
        tvcommon._debug = None
        tvcommon.log("lgtv", "DEBUG", "kept on")
        self.assertEqual([ln.split("] ", 1)[1] for ln in self.lines()], ["shown", "kept on"])

    def test_rotation_keeps_one(self):
        self.log.parent.mkdir(parents=True)
        self.log.write_text("x" * tvcommon.LOG_MAX)
        tvcommon.log("web", "INFO", "after")
        self.assertEqual((self.log.parent / "beam.log.1").stat().st_size, tvcommon.LOG_MAX)
        self.assertEqual(len(self.lines()), 1)

    def test_writers_at_once_never_mix_lines(self):
        script = ("import sys; sys.path.insert(0, sys.argv[1]); import tvcommon\n"
                  "for _ in range(200): tvcommon.log('t' + sys.argv[2], 'INFO', sys.argv[2] * 400)\n")
        with concurrent.futures.ThreadPoolExecutor(6) as pool:
            list(pool.map(lambda c: subprocess.run([sys.executable, "-c", script, str(SHARE), c], check=True,
                                                   env=self.env, timeout=60), "abcdef"))
        lines = self.lines()
        self.assertEqual(len(lines), 1200)
        for ln in lines:
            self.assertRegex(ln, r" t([a-f]) INFO \[\d+\] \1{400}$")

    def test_a_log_that_cant_be_written_breaks_nothing(self):
        (self.home / "state").write_text("a file where the folder should be")
        tvcommon.log("lgtv", "ERROR", "nowhere")   # no exception
        with mock.patch("os.write", side_effect=OSError(28, "No space left on device")):
            tvcommon.log("lgtv", "ERROR", "disk full")

    def test_run_logged_logs_an_error_and_a_crash(self):
        def die():
            sys.exit(f"lgtv: the TV at {LINK} doesn't answer")

        def crash():
            raise ValueError(f"bad reply for {LINK}")
        with self.assertRaises(SystemExit):
            tvcommon.run_logged("lgtv", die)
        with self.assertRaises(ValueError):
            tvcommon.run_logged("lgtv", crash)
        text = "\n".join(self.lines())
        self.assertIn("lgtv ERROR", text)
        self.assertIn("the TV at the link doesn't answer", text)
        self.assertIn("crashed: ValueError: bad reply for the link", text)
        self.assertIn("in crash", text)          # the traceback, a line each
        self.assertNotIn(SECRET, text)
        for ln in self.lines():
            self.assertRegex(ln, LINE)

    def test_under_beam_an_error_goes_to_its_line(self):
        errfile = self.home / "err"
        with mock.patch.dict(os.environ, {"BEAM_ERRFILE": str(errfile)}), self.assertRaises(SystemExit):
            tvcommon.run_logged("lgtv", lambda: sys.exit("lgtv: no answer"))
        self.assertEqual(errfile.read_text(), "no answer\n")
        self.assertNotIn("BEAM_ERRFILE", os.environ)   # what it starts doesn't report to beam's line

    def test_bundle_replaces_addresses_and_names(self):
        self.config('BEAM_TV_living_room="lg 192.168.1.20"\nBEAM_SONOS_arc=192.168.1.40\n')
        tvcommon.log("lgtv", "ERROR", "living_room at 192.168.1.20 doesn't answer; arc at 192.168.1.40; tv.local")
        out = tvcommon.log_bundle(self.home / "bundle.txt")
        text = out.read_text()
        self.assertEqual(stat.S_IMODE(out.stat().st_mode), 0o600)
        self.assertIn("tv1 at ip1 doesn't answer; speaker1 at ip2; host.local", text)
        for leak in ("192.168", "living_room", " arc "):
            self.assertNotIn(leak, text)


class BashBeamLogTests(Sandbox):
    def test_each_command_gets_a_line(self):
        self.assertEqual(self.beam("frobnicate").returncode, 1)
        self.assertEqual(self.beam("-t").returncode, 2)
        self.beam("tvs")                                    # asked often: no line unless it fails
        lines = self.lines()
        self.assertEqual(len(lines), 2, lines)
        for ln in lines:
            self.assertRegex(ln, LINE)
        self.assertRegex(lines[0], r" beam ERROR \[\d+\] unknown: exit 1 in \d+\.\d\ds: unknown command or scene "
                                   r"'frobnicate'")
        self.assertRegex(lines[1], r" beam ERROR \[\d+\] beam: exit 2")

    def test_a_tools_error_is_on_the_commands_line(self):
        self.stub("lgtv", f"import sys; sys.path.insert(0, {str(SHARE)!r}); import tvcommon\n"
                          "tvcommon.run_logged('lgtv', lambda: sys.exit('lgtv: the TV doesn\\'t answer'))\n")
        r = self.beam("tv", "volume", "20")
        self.assertEqual(r.returncode, 1)
        (line,) = self.lines()
        self.assertRegex(line, r" beam ERROR \[\d+\] tv volume: exit 1 in \S+: the TV doesn't answer$")
        self.assertEqual(list((self.home / "state" / "beam").glob(".err.*")), [])

    def test_beam_log_and_beam_logs(self):
        r = self.beam("log", "plugin", "WARN", "--stdin", input=f"beam tv youtube: exit 1: {LINK}\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.beam("frobnicate")
        self.assertEqual(self.beam("log", "Plugin", "LOUD", "x").returncode, 1)   # refused, logged as failed
        out = self.beam("logs").stdout
        self.assertIn("plugin WARN", out)
        self.assertIn("beam tv youtube: exit 1: the link", out)
        self.assertNotIn(SECRET, self.log.read_text())
        self.assertNotIn("frobnicate", self.beam("logs", "--component", "plugin").stdout)
        self.assertNotIn("plugin WARN", self.beam("logs", "--level", "ERROR").stdout)
        self.assertEqual(len(self.beam("logs", "-n", "1").stdout.splitlines()), 1)
        self.assertEqual(self.beam("logs", "--path").stdout.strip(), str(self.log))

    def test_debug_on_and_off_are_kept_in_the_config(self):
        self.assertIn("on", self.beam("logs", "--debug-on").stdout)
        self.assertIn("BEAM_LOG_DEBUG=1", (self.home / "config" / "beam" / "config").read_text())
        self.beam("tvs")
        self.assertRegex(self.log.read_text(), r" beam DEBUG \[\d+\] tvs: exit 0")
        self.beam("logs", "--debug-off")
        self.assertIn("BEAM_LOG_DEBUG=0", (self.home / "config" / "beam" / "config").read_text())

    def test_bundle(self):
        self.config('BEAM_TV_den="lg 10.0.0.7"\n')
        self.beam("log", "plugin", "ERROR", "den at 10.0.0.7 is off")
        r = self.beam("logs", "--bundle", str(self.home / "b.txt"))
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("tv1 at ip1 is off", (self.home / "b.txt").read_text())

    def test_an_unwritable_log_breaks_no_command(self):
        (self.home / "state").write_text("a file where the folder should be")
        r = self.beam("frobnicate")
        self.assertEqual(r.returncode, 1)
        self.assertEqual(r.stderr, "beam: unknown command or scene 'frobnicate' (beam --help, beam scenes)\n")
        self.assertEqual(self.beam("tvs").returncode, 0)


@unittest.skipUnless(shutil.which("uv"), "the Python lgtv runs with uv")
class NoSecretReachesTheLog(Sandbox):
    """The main flows, with secrets in what they're given: none of it may reach the log, with
    DEBUG lines on too. The TV is on 127.0.0.1, where nothing answers."""

    def test_links_searches_and_text_stay_out(self):
        self.config('BEAM_TV_living="lg 127.0.0.1"\n')
        # yt-dlp fails quoting what it was given, as it does
        self.stub("yt-dlp", "import sys; d = sys.stdin.read(); sys.stderr.write('ERROR: ' + d + '\\n'); sys.exit(1)\n")
        search = f"cats {SECRET}"
        for debug in ("0", "1"):
            with self.subTest(debug=debug):
                self.beam("tv", "youtube", "--stdin", input=LINK + "\n", BEAM_DEBUG=debug)
                self.beam("tv", "ytsearch", "--stdin", input=search + "\n", BEAM_DEBUG=debug)
                self.beam("tv", "type", f"typed {SECRET}", BEAM_DEBUG=debug)
                self.beam("tv", "open", "--stdin", input=LINK + "\n", BEAM_DEBUG=debug)
                self.beam("log", "plugin", "WARN", "--stdin", input=LINK + "\n", BEAM_DEBUG=debug)
        text = self.log.read_text()
        self.assertIn("tv youtube: exit 1", text)
        self.assertIn("tv ytsearch: exit 1", text)
        self.assertNotIn(SECRET, text)
        self.assertNotIn("dQw4w9WgXcQ", text)
        for ln in text.splitlines():
            self.assertRegex(ln, LINE)


class WebLogTests(Sandbox):
    def test_requests_and_page_errors_are_logged_without_the_token(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location("beamweb_log", SHARE / "web.py")
        web = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(web)
        token = "t" * 32
        beam = web.Beam(run=mock.Mock(return_value=mock.Mock(returncode=0, stdout="{}", stderr="")),
                        popen=mock.Mock(side_effect=OSError))
        server = web.make_server("127.0.0.1", 0, web.make_handler(beam, token))
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        port = server.server_address[1]

        def call(method, path, body=None, cookie=True):
            c = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
            headers = {"Content-Type": "application/json"}
            if cookie:
                headers["Cookie"] = f"{web.COOKIE}={token}"
            c.request(method, path, body=json.dumps(body) if body is not None else None, headers=headers)
            r = c.getresponse()
            r.read()
            c.close()
            return r.status
        call("GET", f"/?t={token}", cookie=False)
        call("POST", "/api/log", {"message": f"TypeError at {LINK}"})
        call("POST", "/api/key", {"key": "up"})
        call("POST", "/api/log", {"message": "not signed in"}, cookie=False)
        text = self.log.read_text()
        self.assertIn("web-page WARN", text)
        self.assertIn("TypeError at the link", text)
        self.assertRegex(text, r" web INFO \[\d+\] POST /api/key 200 in \d+\.\d\ds from 127\.0\.0\.1")
        self.assertNotIn("not signed in", text)
        self.assertNotIn(token, text)
        self.assertNotIn(SECRET, text)


if __name__ == "__main__":
    unittest.main()
