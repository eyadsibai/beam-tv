"""Beam's log, ~/.local/state/beam/beam.log: its one line format, rotation, writers at once,
that it never breaks a command, beam logs, beam log, the bundle, and that no secret reaches
it. Every test runs in a scratch HOME with no TV of the user's: BEAM_TV and LGTV_HOST blank."""
import concurrent.futures
import contextlib
import http.client
import importlib.util
import io
import json
import os
import pathlib
import re
import select
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from importlib.machinery import SourceFileLoader
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
SHARE = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE))
sys.path.insert(0, str(ROOT / "tests" / "contract"))
import lg_harness  # noqa: E402
import tvcommon  # noqa: E402

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

LINE = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}[+-]\d{4} [a-z][a-z0-9-]* (DEBUG|INFO|WARN|ERROR) \[\d+\] .*$")
SECRET = "s3cretT0ken"
LINK = f"https://www.youtube.com/watch?v=dQw4w9WgXcQ&token={SECRET}"


def sandbox_env(home):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("BEAM_", "LGTV_", "XDG_"))}
    env.update(HOME=str(home), XDG_CONFIG_HOME=str(home / "config"), XDG_STATE_HOME=str(home / "state"),
               XDG_RUNTIME_DIR=str(home / "run"), BEAM_TV="", BEAM_NO_CORE="1", BEAM_NO_DISCOVERY="1",
               BEAM_CORE_BIN=str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core"),
               # Any TV a tool looks for is at a loopback address nothing listens on: never a
               # blank one, which sends lgtv looking for a TV on the network (mDNS)
               LGTV_HOST="127.0.0.9", SAMSUNGTV_HOST="127.0.0.9", ANDROIDTV_HOST="127.0.0.9",
               CAST_HOST="127.0.0.9", BEAM_SONOS_HOST="127.0.0.9",
               # The simulators on loopback are reached directly, whatever proxy the caller has
               # (sonos.py's urllib takes HTTP_PROXY)
               NO_PROXY="127.0.0.1,localhost", no_proxy="127.0.0.1,localhost",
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
                  "for i in range(200): tvcommon.log('t' + sys.argv[2], 'INFO', f'{i:03d} ' + sys.argv[2] * 400)\n")
        with concurrent.futures.ThreadPoolExecutor(6) as pool:
            list(pool.map(lambda c: subprocess.run([sys.executable, "-c", script, str(SHARE), c], check=True,
                                                   env=self.env, timeout=60), "ghijkl"))
        lines = self.lines()
        self.assertEqual(len(lines), 1200)
        for ln in lines:
            self.assertRegex(ln, r" t([g-l]) INFO \[\d+\] \d{3} \1{400}$")

    def test_a_log_that_cant_be_written_breaks_nothing(self):
        (self.home / "state").write_text("a file where the folder should be")
        tvcommon.log("lgtv", "ERROR", "nowhere")   # no exception
        (self.home / "state").unlink()   # the folder can be made again; now the disk is full
        with mock.patch("os.write", side_effect=OSError(28, "No space left on device")) as write:
            tvcommon.log("lgtv", "ERROR", "disk full")   # no exception
        write.assert_called()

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
        self.assertIn("tv1 at ip1 doesn't answer; speaker1 at ip2; host1", text)
        for leak in ("192.168", "living_room", " arc "):
            self.assertNotIn(leak, text)

    def test_bundle_replaces_a_one_word_host_name(self):
        # No domain to know it by: it's replaced as a configured host, and --keep-ips doesn't keep it
        # In any case, given with a port, and localhost left as it is
        self.config('BEAM_TV_den="lg Receiver"\nBEAM_SONOS_arc=192.168.1.40\nBEAM_SPEAKER_amp="heos amp:1255"\n'
                    'BEAM_TV_emu="lg localhost"\n')
        tvcommon.log("lgtv", "ERROR", "receiver doesn't answer; arc at 192.168.1.40; AMP too; localhost is fine")
        for keep in (False, True):
            with self.subTest(keep_ips=keep):
                text = tvcommon.log_bundle(self.home / "bundle.txt", keep_ips=keep).read_text()
                self.assertIn("tvhost1 doesn't answer; speaker1 at ", text)
                self.assertIn("; tvhost2 too; localhost is fine", text)
                self.assertNotIn("eceiver", text)
                self.assertEqual("192.168.1.40" in text, keep)

    def test_bundle_wont_overwrite_the_log(self):
        tvcommon.log("lgtv", "ERROR", "kept")
        for own in (self.log, self.log.with_name("beam.log.1")):
            own.touch()
            with self.subTest(own=own.name), self.assertRaisesRegex(ValueError, "Beam's own log"):
                tvcommon.log_bundle(own)
        self.assertIn("kept", self.log.read_text())


class HandledFailuresAreLogged(Sandbox):
    """A tool that catches its own error and returns 1 still says why in the log (redacted)."""

    def test_each_tool_logs_the_error_it_handled(self):
        import library
        import screensetup
        import sonos
        import speaker
        cases = (("sonos", lambda: mock.patch.object(sonos, "run", side_effect=sonos.SonosError(f"no answer from {LINK}")),
                  lambda: sonos.main(["192.0.2.5", "status"])),
                 ("speaker", lambda: mock.patch.object(speaker, "run", side_effect=speaker.SpeakerError(f"refused at {LINK}")),
                  lambda: speaker.main(["heos", "192.0.2.5", "status"])),
                 ("screen", lambda: mock.patch.object(screensetup, "pair",
                                                     side_effect=screensetup.SunshineError(f"no Sunshine at {LINK}")),
                  lambda: screensetup.main(["pair"])),
                 ("library", contextlib.nullcontext, lambda: library.main(["frobnicate"])))
        for tool, patch, run in cases:
            with self.subTest(tool=tool), patch(), contextlib.redirect_stderr(io.StringIO()):
                self.assertEqual(run(), 1)
                self.assertRegex(self.lines()[-1], rf" {tool} ERROR \[\d+\] ")
        self.assertIn("unknown command", self.lines()[-1])
        self.assertNotIn(LINK, self.log.read_text())


class HandledFailuresCarryNoDeviceText(Sandbox):
    """A speaker's (or Sunshine's) words in the error a tool handles: the user sees them on
    stderr, but neither the log, DEBUG lines on, nor BEAM_ERRFILE (beam's reason for the
    command's line) gets any of them. Only Beam's own words, and what kind of failure it was."""

    DEVICE = f"Bad\x1b]0;pwned\x07 {SECRET} refusal"

    def test_no_device_text_in_the_log_or_the_reason(self):
        import urllib.error
        import screensetup
        import sonos
        import speaker

        def refused():
            try:
                raise urllib.error.HTTPError("http://192.0.2.5:1400/", 500, self.DEVICE, {}, None)
            except urllib.error.HTTPError as e:
                raise sonos.SonosError(f"the speaker refused it: {self.DEVICE}") from e
        cases = (
            ("speaker", lambda: mock.patch.object(speaker, "run", side_effect=speaker.SpeakerError(
                f"127.0.0.1 refused player/set_volume: {self.DEVICE}")),
             lambda: speaker.main(["heos", "127.0.0.1", "volume", "20"]),
             "the heos speaker failed at volume (SpeakerError; its message is on stderr)"),
            ("sonos", lambda: mock.patch.object(sonos, "run", side_effect=lambda *a: refused()),
             lambda: sonos.main(["127.0.0.1", "volume", "20"]),
             "the Sonos refused it at volume (SonosError; its message is on stderr)"),
            ("sonos", lambda: mock.patch.object(sonos, "run", side_effect=sonos.SonosError(f"odd: {self.DEVICE}")),
             lambda: sonos.main(["127.0.0.1", "status"]),
             "the Sonos answered something odd at status (SonosError; its message is on stderr)"),
            ("screen", lambda: mock.patch.object(screensetup, "pair", side_effect=screensetup.SunshineError(
                f"Sunshine answered 500: {self.DEVICE}", log_message="Sunshine answered 500")),
             lambda: screensetup.main(["pair"]), "Sunshine answered 500"))
        errfile = self.home / "errfile"
        for tool, patch, run, said in cases:
            with self.subTest(tool=tool, said=said), patch(), contextlib.redirect_stderr(io.StringIO()) as err, \
                    mock.patch.dict(os.environ, {"BEAM_DEBUG": "1", "BEAM_ERRFILE": str(errfile)}):
                errfile.unlink(missing_ok=True)
                self.assertEqual(run(), 1)
                self.assertIn(SECRET, err.getvalue())   # the user is still told
                self.assertEqual(errfile.read_text(), said + "\n")
                self.assertTrue(self.lines()[-1].endswith(f" {tool} DEBUG [{os.getpid()}] failed: {said}"),
                                self.lines()[-1])
        text = self.log.read_text()
        for word in (SECRET, "pwned", "refusal", "Bad"):
            self.assertNotIn(word, text)
        self.assertTrue(text.replace("\n", "").isprintable(), repr(text))

    def test_a_garbled_reply_from_sunshine_stays_out_of_the_log(self):
        """A status line that isn't HTTP comes back in http.client's own exception: the
        transport error keeps it for stderr, and gives the log Beam's words."""
        import screensetup
        sun = screensetup.Sunshine(47990, "/nonexistent")
        conn = mock.MagicMock()
        conn.getresponse.side_effect = http.client.BadStatusLine(self.DEVICE)
        with mock.patch.object(screensetup.http.client, "HTTPSConnection", return_value=conn), \
                mock.patch.object(sun, "check_cert"):
            with self.assertRaises(screensetup.SunshineError) as caught:
                sun.call("GET", "/api/apps")
        e = caught.exception
        self.assertIn(self.DEVICE, str(e))   # the user still sees it
        self.assertEqual(e.log_message, "couldn't talk to Sunshine on port 47990 (BadStatusLine)")


class ToleratedSpeakerFailures(Sandbox):
    def test_a_speaker_that_doesnt_answer_leaves_no_reason_behind(self):
        # beam status goes on past a speaker that fails: its error mustn't stay in BEAM_ERRFILE
        # to become the reason on the command's line. jq, run after the speaker, looks.
        self.config('BEAM_TV_living="lg 127.0.0.1 speaker=den"\nBEAM_SPEAKER_den="heos 127.0.0.1 port=9"\n')
        seen = self.home / "errfile-seen"
        self.stub("jq", f"import os, sys\nf = os.environ.get('BEAM_ERRFILE', '')\n"
                        f"if f and os.path.exists(f):\n    open({str(seen)!r}, 'a').write(open(f).read())\n"
                        f"os.execv({shutil.which('jq')!r}, ['jq', *sys.argv[1:]])\n")
        for args in (("status",), ("status", "--json")):
            with self.subTest(args=args):
                r = self.beam(*args)
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertFalse(seen.exists(), seen.read_text() if seen.exists() else "")

    def test_no_job_of_status_json_sees_another_ones_reason(self):
        # The TV, the speaker, the screen and sleep are asked side by side. A tv-screen that looks
        # late, after the TV and the speaker have failed, must find no reason of theirs in its
        # BEAM_ERRFILE: each job has its own file, so none is left in one they share.
        self.config('BEAM_TV_living="lg 127.0.0.1 speaker=den"\nBEAM_SPEAKER_den="heos 127.0.0.1 port=9"\n')
        seen = self.home / "errfile-seen"
        self.stub("tv-screen", f"import os, sys, time\ntime.sleep(3)\nf = os.environ.get('BEAM_ERRFILE', '')\n"
                               f"if f and os.path.exists(f):\n    open({str(seen)!r}, 'a').write(open(f).read())\n"
                               f"print('{{}}')\n")
        r = self.beam("status", "--json")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse(seen.exists(), seen.read_text() if seen.exists() else "")

    def test_a_speaker_that_doesnt_answer_writes_no_error_line(self):
        # The bar asks for status --json every few seconds; a speaker that's off is reported in
        # the JSON, not as an ERROR in beam.log each time
        self.config('BEAM_TV_living="lg 127.0.0.1 speaker=den"\nBEAM_SPEAKER_den="heos 127.0.0.1 port=9"\n')
        r = self.beam("status", "--json")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual([line for line in self.lines() if " ERROR " in line and "speaker" in line], [])


class BashBeamLogTests(Sandbox):
    def test_each_command_gets_a_line(self):
        self.assertEqual(self.beam("frobnicate").returncode, 1)
        self.assertEqual(self.beam("-t").returncode, 2)
        self.beam("tvs")                                    # asked often: no line unless it fails
        lines = self.lines()
        self.assertEqual(len(lines), 2, lines)
        for ln in lines:
            self.assertRegex(ln, LINE)
        # What was typed is quoted, so it's left out
        self.assertRegex(lines[0], r" beam ERROR \[\d+\] unknown: exit 1 in \d+\.\d\ds: unknown command or scene "
                                   r"'…' \(beam --help, beam scenes\)$")
        self.assertRegex(lines[1], r" beam ERROR \[\d+\] beam: exit 2")

    def test_a_tools_error_is_on_the_commands_line(self):
        self.stub("lgtv", f"import sys; sys.path.insert(0, {str(SHARE)!r}); import tvcommon\n"
                          "tvcommon.run_logged('lgtv', lambda: sys.exit('lgtv: the TV doesn\\'t answer'))\n")
        r = self.beam("tv", "volume", "20")
        self.assertEqual(r.returncode, 1)
        (line,) = self.lines()
        self.assertRegex(line, r" beam ERROR \[\d+\] tv volume: exit 1 in \S+: the TV doesn't answer$")
        self.assertEqual(list((self.home / "state" / "beam").glob(".err.*")), [])

    def test_beam_tv_hands_over_and_the_line_is_written(self):
        # beam tv ... is beam's last act: beam becomes tvcommon's supervise, which runs the tool
        # and writes the command's line once, as beam would have
        self.stub("lgtv", f"import sys; sys.path.insert(0, {str(SHARE)!r}); import tvcommon\n"
                          "tvcommon.run_logged('lgtv', lambda: print('volume 20'))\n")
        r = self.beam("tv", "volume", "20")
        self.assertEqual(r.returncode, 0, r.stderr)
        (line,) = self.lines()
        self.assertRegex(line, r" beam INFO \[\d+\] tv volume: exit 0 in \d+\.\d\ds$")
        self.assertEqual(list((self.home / "state" / "beam").glob(".err.*")), [])

    def test_a_tool_that_never_starts_still_gets_the_line(self):
        # as when uv can't fetch what the tool needs (offline), or its Python is gone
        self.config('BEAM_TV=sam\nBEAM_TV_sam="samsung 127.0.0.9"\n')
        p = self.home / "bin" / "samsungtv"
        p.write_text("#!/nonexistent/python\n")
        p.chmod(0o755)
        r = self.beam("tv", "youtube", LINK)
        self.assertEqual(r.returncode, 126, r.stderr)
        (line,) = self.lines()
        self.assertRegex(line, r" beam ERROR \[\d+\] tv youtube: exit 126 in \S+: samsungtv: cannot run: ")
        self.assertNotIn(SECRET, line)
        p.write_text("#!/bin/sh\necho 'error: Failed to download samsungtvws' >&2\nexit 1\n")
        r = self.beam("tv", "volume", "20")
        self.assertEqual(r.returncode, 1)
        self.assertIn("] tv volume: exit 1 in ", self.lines()[-1])

    def test_a_beam_core_that_never_starts_still_gets_the_line(self):
        # An LG TV's command is beam-core's (beam-core tv): one that can't run is said so
        core = self.home / "bin" / "beam-core"
        core.write_text("#!/nonexistent/go\n")
        core.chmod(0o755)
        r = self.beam("tv", "youtube", LINK, BEAM_CORE_BIN=str(core))
        self.assertEqual(r.returncode, 126, r.stderr)
        (line,) = self.lines()
        self.assertRegex(line, r" beam ERROR \[\d+\] tv youtube: exit 126 in \S+: .*cannot run: ")
        self.assertNotIn(SECRET, line)

    def test_a_broken_tool_never_falls_through_to_another_on_path(self):
        # The stub's interpreter is gone; a decoy samsungtv later on PATH must never run instead
        self.config('BEAM_TV=sam\nBEAM_TV_sam="samsung 127.0.0.9"\n')
        decoy_dir, marker = self.home / "decoy", self.home / "decoy-ran"
        decoy_dir.mkdir()
        decoy = decoy_dir / "samsungtv"
        decoy.write_text(f"#!/bin/sh\n: > {marker}\n")
        decoy.chmod(0o755)
        broken = self.home / "bin" / "samsungtv"
        broken.write_text("#!/nonexistent/python\n")
        broken.chmod(0o755)
        path = f"{self.home / 'bin'}{os.pathsep}{decoy_dir}{os.pathsep}{self.env['PATH']}"
        r = self.beam("tv", "volume", "20", PATH=path)
        self.assertEqual(r.returncode, 126, r.stderr)
        self.assertFalse(marker.exists(), "another samsungtv on PATH ran")
        self.assertRegex(self.lines()[-1], r" beam ERROR \[\d+\] tv volume: exit 126 in \S+: samsungtv: cannot run: ")
        broken.unlink()   # with none before it, the decoy is the one run
        self.assertEqual(self.beam("tv", "volume", "20", PATH=path).returncode, 0)
        self.assertTrue(marker.exists())

    def wait_for(self, path):
        for _ in range(100):
            if path.exists():
                return
            time.sleep(0.1)
        self.fail(f"no {path.name}")

    def test_an_interrupt_sent_to_beam_reaches_the_tool(self):
        # From a launcher or a GUI (no terminal): kill -INT <beam's pid> goes on to the tool
        started, got = self.home / "started", self.home / "got-int"
        self.stub("lgtv", "import pathlib, signal, sys, time\n"
                          f"signal.signal(signal.SIGINT, lambda *a: (pathlib.Path({str(got)!r}).touch(), sys.exit(130)))\n"
                          f"pathlib.Path({str(started)!r}).touch()\ntime.sleep(30)\n")
        p = subprocess.Popen([str(BIN / "beam"), "tv", "volume", "20"], env=self.env, start_new_session=True,
                             stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.wait_for(started)
        os.kill(p.pid, 2)   # beam's pid only, not its group
        self.assertEqual(p.wait(10), 130)
        self.assertTrue(got.exists())
        self.assertIn("] tv volume: exit 130 in ", self.lines()[-1])

    def test_an_ignored_interrupt_stays_ignored_in_the_tool(self):
        # A background job of a script: SIGINT comes ignored, and the tool inherits that
        seen = self.home / "seen"
        self.stub("lgtv", "import pathlib, signal\n"
                          f"pathlib.Path({str(seen)!r}).write_text(str(signal.getsignal(signal.SIGINT) == signal.SIG_IGN))\n")
        r = subprocess.run(["sh", "-c", f'"{BIN / "beam"}" tv volume 20 & wait'], env=self.env, timeout=60,
                           capture_output=True, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(seen.read_text(), "True")

    def test_a_tool_that_dumps_core_leaves_beam_with_its_code(self):
        # beam doesn't die of SIGABRT itself (Python would leave a core, and get the blame)
        self.stub("lgtv", "import os, resource, signal\nresource.setrlimit(resource.RLIMIT_CORE, (0, 0))\n"
                          "os.kill(os.getpid(), signal.SIGABRT)\n")
        r = self.beam("tv", "volume", "20")
        self.assertEqual(r.returncode, 134)
        self.assertIn("] tv volume: exit 134 in ", self.lines()[-1])

    def test_stopping_beam_stops_the_tool(self):
        # The remote stops beam (TERM) to start a search afresh: the tool goes too
        started = self.home / "started"
        self.stub("lgtv", f"import os, pathlib, time\npathlib.Path({str(started)!r}).write_text(str(os.getpid()))\n"
                          "time.sleep(30)\n")
        p = subprocess.Popen([str(BIN / "beam"), "tv", "volume", "20"], env=self.env,
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        for _ in range(100):
            if started.exists():
                break
            time.sleep(0.1)
        t = time.monotonic()
        p.terminate()
        self.assertEqual(p.wait(10), -15)
        self.assertLess(time.monotonic() - t, 5)
        self.assertIn("] tv volume: exit 143 in ", self.lines()[-1])
        # The tool is gone (no pgrep: a build sandbox, Nix's, hasn't one), and reaped
        with self.assertRaises(ProcessLookupError):
            os.kill(int(started.read_text()), 0)

    def test_a_failed_youtube_search_says_why_without_the_search(self):
        self.stub("yt-dlp", "import sys; d = sys.stdin.read(); sys.stderr.write('ERROR: ' + d + '\\n'); sys.exit(1)\n")
        r = self.beam("youtube", "search", f"cats {SECRET}")
        self.assertEqual(r.returncode, 1)
        self.assertRegex(self.lines()[-1], r" beam ERROR \[\d+\] youtube search: exit 1 in \S+: YouTube search failed$")
        self.assertNotIn(SECRET, self.log.read_text())

    def test_beam_youtube_search_hands_over_and_writes_the_line(self):
        self.stub("yt-dlp", "import sys, json\nsys.stdin.read()\nprint(json.dumps({'entries': []}))\n")
        r = self.beam("youtube", "search", f"cats {SECRET}")
        self.assertEqual(r.returncode, 0, r.stderr)
        lines = [ln for ln in self.lines() if " beam " in ln]
        self.assertEqual(len(lines), 1, self.lines())
        self.assertRegex(lines[0], r" beam INFO \[\d+\] youtube search: exit 0 in ")
        self.assertNotIn(SECRET, self.log.read_text())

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

    @unittest.skipIf(os.geteuid() == 0, "root can write a read-only file")
    def test_debug_on_with_a_read_only_config_says_where_to_set_it(self):
        managed = self.home / "managed"
        managed.mkdir()
        (managed / "config").write_text("BEAM_LOG_DEBUG=0\n")
        conf = self.home / "config" / "beam" / "config"
        conf.parent.mkdir(parents=True, exist_ok=True)
        conf.symlink_to(managed / "config")
        managed.chmod(0o555)
        (managed / "config").chmod(0o444)
        self.addCleanup(managed.chmod, 0o755)
        r = self.beam("logs", "--debug-on")
        self.assertEqual(r.returncode, 1)
        self.assertNotIn("now on", r.stdout)
        self.assertIn("read-only", r.stderr)
        self.assertIn(str(conf), r.stderr)
        learned = self.home / "state" / "beam" / "learned"
        self.assertNotIn("BEAM_LOG_DEBUG", learned.read_text() if learned.exists() else "")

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


class NoSecretReachesTheLog(Sandbox):
    """The main flows, with secrets in what they're given: none of it may reach the log, with
    DEBUG lines on too. The TV is on 127.0.0.1, where nothing answers."""

    @classmethod
    def setUpClass(cls):
        # An LG TV's commands are beam-core's (beam-core tv): $BEAM_CORE, or one built from
        # core/; skipped without Go (a build sandbox such as Nix's), but not in a strict run
        try:
            cls.core = lg_harness.harness.core()
        except unittest.SkipTest as e:
            lg_harness.skip_or_fail(str(e))

    def setUp(self):
        super().setUp()
        self.env["BEAM_CORE_BIN"] = self.core

    def test_links_searches_and_text_stay_out(self):
        self.config('BEAM_TV_living="lg 127.0.0.1"\n')
        # yt-dlp fails quoting what it was given, as it does
        self.stub("yt-dlp", "import sys; d = sys.stdin.read(); sys.stderr.write('ERROR: ' + d + '\\n'); sys.exit(1)\n")
        search = f"cats {SECRET}"
        for debug in ("0", "1"):
            with self.subTest(debug=debug):
                self.beam("tv", "youtube", "--stdin", input=LINK + "\n", BEAM_DEBUG=debug)
                self.beam("tv", "ytsearch", "--stdin", input=search + "\n", BEAM_DEBUG=debug)
                # Each got as far as the TV (which isn't there), past reading what it was given
                for r in (self.beam("tv", "type", f"typed {SECRET}", BEAM_DEBUG=debug),
                          self.beam("tv", "open", "--stdin", input=LINK + "\n", BEAM_DEBUG=debug)):
                    self.assertEqual(r.returncode, 1, r.stderr)
                    self.assertIn("not reachable", r.stderr)
                self.beam("log", "plugin", "WARN", "--stdin", input=LINK + "\n", BEAM_DEBUG=debug)
        text = self.log.read_text()
        self.assertIn("tv youtube: exit 1", text)
        self.assertIn("tv ytsearch: exit 1", text)
        self.assertEqual(text.count("] tv type: exit 1 in "), 2, text)   # once in each DEBUG mode
        self.assertEqual(text.count("] tv open: exit 1 in "), 2, text)
        self.assertNotIn(SECRET, text)
        self.assertNotIn("dQw4w9WgXcQ", text)
        for ln in text.splitlines():
            self.assertRegex(ln, LINE)

    def test_file_names_stay_out(self):
        """cast and dlna with files that aren't there, or a folder with no videos: they say the
        path on stderr; the log says "no such file: …"."""
        self.config('BEAM_TV_living="lg 127.0.0.1"\n')
        missing = self.home / f"Videos {SECRET}" / f"{SECRET} film.mkv"
        empty = self.home / f"empty {SECRET}"
        empty.mkdir()
        real = self.home / "real.mkv"
        real.write_bytes(b"")
        for debug in ("0", "1"):
            with self.subTest(debug=debug):
                r = self.beam("cast", "play", str(missing), BEAM_DEBUG=debug)
                self.assertIn(SECRET, r.stderr)      # the user still sees it
                self.beam("cast", "play", str(empty), BEAM_DEBUG=debug)
                self.beam("cast", "--stdin", input=f"{missing}\n", BEAM_DEBUG=debug)
                for args in ([str(missing)], [str(real), f"{missing}.srt"]):
                    subprocess.run([sys.executable, "-B", str(SHARE / "dlna.py"), "cast", "127.0.0.1", *args],
                                   env={**self.env, "BEAM_DEBUG": debug}, capture_output=True, timeout=60,
                                   check=False)
        text = self.log.read_text()
        self.assertIn("no such file: …", text)
        self.assertIn("no videos in …", text)
        self.assertIn("no such subtitle file: …", text)
        self.assertNotIn(SECRET, text)
        self.assertNotIn(str(self.home), text)
        for ln in text.splitlines():
            self.assertRegex(ln, LINE)

    def test_beam_log_with_debug_from_the_config(self):
        for on in ("1", "0"):
            with self.subTest(debug=on):
                self.config(f"BEAM_LOG_DEBUG={on}\n")
                self.beam("log", "plugin", "DEBUG", "--stdin", input=f"opened {LINK} and /home/u/{SECRET}.mkv\n")
                self.beam("log", "plugin", "WARN", f"cast \"/home/u/{SECRET} x.mkv\" failed: mac a1b2c3d4e5f6")
        text = self.log.read_text()
        self.assertRegex(text, r" plugin DEBUG \[\d+\] opened the link and a file\n")
        self.assertEqual(text.count(" plugin DEBUG "), 1)
        self.assertIn('cast "…" failed: mac the MAC', text)
        self.assertNotIn(SECRET, text)

    def test_mcp(self):
        """An AI app asks for a file that isn't there and a search that fails: neither reaches
        the log. (Not a link: casting one would start the cast service.)"""
        self.config('BEAM_TV_living="lg 127.0.0.1"\n')
        msgs = [{"jsonrpc": "2.0", "id": 1, "method": "initialize",
                 "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}}},
                {"jsonrpc": "2.0", "method": "notifications/initialized"},
                {"jsonrpc": "2.0", "id": 2, "method": "tools/call",
                 "params": {"name": "cast", "arguments": {"source": f"/home/u/{SECRET}/film.mkv"}}},
                {"jsonrpc": "2.0", "id": 4, "method": "tools/call",
                 "params": {"name": "youtube_search", "arguments": {"query": f"cats {SECRET}"}}}]
        self.stub("yt-dlp", "import sys; d = sys.stdin.read(); sys.stderr.write('ERROR: ' + d + '\\n'); sys.exit(1)\n")
        r = self.beam("mcp", input="".join(json.dumps(m) + "\n" for m in msgs), BEAM_DEBUG="1")
        self.assertEqual(r.returncode, 0, r.stderr)
        text = self.log.read_text()
        self.assertIn("mcp: exit 0", text)
        self.assertNotIn(SECRET, text)
        self.assertNotIn("dQw4w9WgXcQ", text)

    def test_mpris_logs_a_commands_verb(self):
        import mpris
        with mock.patch("sys.stderr"):
            argv = ("/usr/bin/cast", "play", f"/home/u/{SECRET} film.mkv")
            mpris.log(" ".join(argv[1:]), "failed:", f"cast: no such file: {argv[2]}",
                      safe=f"{mpris.what(argv)}: exit 1", detail=f"cast: no such file: {argv[2]}")
            mpris.log("can't run beam:", OSError(2, "No such file", f"/home/u/{SECRET}"))
        text = self.log.read_text()
        self.assertIn("] cast play: exit 1: cast: no such file: …", text)
        self.assertNotIn(SECRET, text)

    def test_a_library_title_never(self):
        import importlib.machinery
        import importlib.util
        import types
        loader = importlib.machinery.SourceFileLoader("beamcast_log", str(BIN / "cast"))
        spec = importlib.util.spec_from_loader("beamcast_log", loader)
        cast = importlib.util.module_from_spec(spec)
        loader.exec_module(cast)
        import library
        e = library.LibraryError(f"{SECRET} Movie is split into 2 files on home; Beam plays videos that are one file",
                                 log_message="library: the item is split into 2 files")
        player = types.SimpleNamespace(state="playing", index=0, items=[{"kind": "library"}], message="")
        cast.Player.set_state(player, "error", str(e), e.log_message)
        other = library.LibraryError(f"home has no file for {SECRET} Movie")
        cast.Player.set_state(player, "error", str(other))
        text = self.log.read_text()
        self.assertIn("] error (library, 1 of 1): library: the item is split into 2 files\n", text)
        self.assertIn("] error (library, 1 of 1): home has no file for …\n", text)
        self.assertNotIn(SECRET, text)

    def load_cast(self):
        import importlib.machinery
        import importlib.util
        loader = importlib.machinery.SourceFileLoader("beamcast_log2", str(BIN / "cast"))
        spec = importlib.util.spec_from_loader("beamcast_log2", loader)
        cast = importlib.util.module_from_spec(spec)
        loader.exec_module(cast)
        return cast

    def test_a_video_or_file_cast_cant_play_isnt_named(self):
        import types
        cast = self.load_cast()
        os.environ["CAST_HWENC"] = "off"
        vid = f"{SECRET[:5]}Ab_12"
        self.stub("yt-dlp", f"import sys\nsys.stdin.read()\nprint('ERROR: [youtube] {vid}: Private video', "
                            f"file=sys.stderr)\nsys.exit(1)\n")
        self.stub("ffprobe", "import sys\nprint('Invalid data found', file=sys.stderr)\nsys.exit(1)\n")
        player = types.SimpleNamespace(state="playing", index=0, items=[{"kind": "link"}], message="")
        with self.assertRaises(cast.NamedError) as e:
            cast.resolve_link(f"https://youtu.be/{vid}")
        self.assertIn(vid, str(e.exception))   # the status says which
        cast.Player.set_state(player, "error", str(e.exception), e.exception.log_message)
        with self.assertRaises(cast.NamedError) as e:
            cast.probe(str(self.home / f"The {SECRET} Part II.rmvb"))
        cast.Player.set_state(player, "error", str(e.exception), e.exception.log_message)
        text = self.log.read_text()
        self.assertIn(": the link couldn't be played\n", text)
        self.assertIn(": can't read the file\n", text)
        self.assertNotIn(SECRET, text)
        self.assertNotIn(vid, text)

    def test_started_names_only_a_command_word(self):
        os.environ["BEAM_LOG_DEBUG"] = "1"
        cast = self.load_cast()
        for argv, word in ((["cast", f"{SECRET} movie"], "…"), (["cast", "movie"], "…"), (["cast", "play"], "play"),
                           (["cast"], "(no arguments)")):
            with mock.patch.object(sys, "argv", argv):
                # a main that does nothing, of cast's code (its globals)
                tvcommon.run_logged("cast", type(lambda: 0)((lambda: 0).__code__, vars(cast)))
                self.assertTrue(self.lines()[-1].endswith(f"] started: {word}"), self.lines()[-1])
        # A TV tool's words are its COMMANDS
        g = {"COMMANDS": {"vol": None}}
        main = type(lambda: 0)((lambda: 0).__code__, g)
        with mock.patch.object(sys, "argv", ["lgtv", "vol"]):
            tvcommon.run_logged("lgtv", main)
        self.assertTrue(self.lines()[-1].endswith("] started: vol"), self.lines()[-1])
        self.assertNotIn(SECRET, self.log.read_text())

    def test_beam_tv_names_only_a_tv_command(self):
        r = self.beam("tv", f"cats{SECRET}")
        self.assertNotEqual(r.returncode, 0)
        (line,) = [ln for ln in self.lines() if " beam " in ln and ": exit " in ln]
        self.assertIn("] tv: exit ", line)
        self.assertNotIn(SECRET, line)


class SpeakerTextStaysOut(Sandbox):
    """What a speaker says (a HEOS refusal's text, its players' names, a broken reply that
    Python's own words quote) is the device's, and may hold a terminal's escapes: with DEBUG
    lines on, none of it reaches the log, raw or at all. The speakers are the simulators
    (tests/sim/heos_sim.py, musiccast_sim.py, sonos_sim.py) on 127.0.0.1."""

    @classmethod
    def setUpClass(cls):
        import speaker_harness
        cls.sims = []
        try:
            for kind in (speaker_harness.HeosSim, speaker_harness.MusicCastSim, speaker_harness.SonosSim):
                cls.sims.append(kind())
        except BaseException:
            cls.tearDownClass()
            raise
        cls.heos, cls.mc, cls.sonos = cls.sims

    @classmethod
    def tearDownClass(cls):
        for sim in cls.sims:
            sim.stop()

    def setUp(self):
        super().setUp()
        for sim in self.sims:
            sim.reset()
        self.config(f'BEAM_LOG_DEBUG=1\nBEAM_TV=living\nBEAM_TV_living="lg 127.0.0.9 speaker=den"\n'
                    f'BEAM_SPEAKER_den="heos 127.0.0.1 port={self.heos.port}"\n'
                    f'BEAM_SPEAKER_study="musiccast 127.0.0.1 port={self.mc.port}"\n'
                    'BEAM_SONOS_arc=127.0.0.1\n')

    def check_log(self, *device_words):
        text = self.log.read_text()
        self.assertFalse(any(not c.isprintable() for c in text.replace("\n", "")), repr(text))
        for word in device_words:
            self.assertNotIn(word, text)
        for ln in text.splitlines():
            self.assertRegex(ln, LINE)
        return text

    def test_a_refusal(self):
        self.heos.set(refuse={"eid": 2, "text": f"Bad\x1b]0;pwned\x07 {SECRET}\nrefusal"})
        for args in (["vol"], ["vol", "20"], ["vol", "up"], ["mute"], ["unmute"]):
            with self.subTest(args=args):
                r = self.beam(*args)
                self.assertEqual(r.returncode, 1, r.stderr)
                self.assertIn("refused player/", r.stderr)
                self.assertNotIn("\x1b", r.stderr)
        text = self.check_log(SECRET, "pwned", "refusal")
        self.assertIn("vol: exit 1", text)

    def test_player_names(self):
        self.heos.set(players=[{"name": f"Room\x1b[2J{SECRET}", "pid": "1", "ip": "192.0.2.1"},
                               {"name": "Den\x07", "pid": "2", "ip": "192.0.2.2"}])
        r = self.beam("vol")
        self.assertEqual(r.returncode, 1, r.stderr)
        self.assertIn(f"Room[2J{SECRET} (pid=1)", r.stderr)   # the user is told which there are
        text = self.check_log(SECRET, "Room")
        self.assertIn("vol: exit 1", text)

    def test_broken_replies_python_quotes(self):
        # http.client's BadStatusLine quotes the line the device sent; the tools print it cleaned
        self.mc.set(mode="bad-status")
        self.sonos.set(garbled={a: "badstatus" for a in ("GetVolume", "SetMute", "GetTransportInfo")})
        for args in (["-s", "study", "vol"], ["-s", "study", "mute"], ["-s", "arc", "vol"], ["-s", "arc", "mute"],
                     ["-s", "arc", "sonos", "playback"]):
            with self.subTest(args=args):
                r = self.beam(*args, BEAM_SONOS_PORT=str(self.sonos.port))
                self.assertEqual(r.returncode, 1, r.stderr)
                self.assertIn("device nonsense", r.stderr)   # the user still sees what came
                self.assertNotIn("\x1b", r.stderr)
        text = self.check_log("nonsense", "owned")
        self.assertIn("vol: exit 1", text)


class SpeakerTextStaysOutGo(SpeakerTextStaysOut):
    """The same through the Go beam: beam-core beside a copy of beam, as an install has it.
    It does every speaker's vol and mute, and beam sonos, itself (Go core phase 4, #99,
    parts 2 and 3)."""

    @classmethod
    def setUpClass(cls):
        import harness   # tests/contract: builds beam-core (or takes $BEAM_CORE) only when it's needed
        try:
            core = harness.core()
        except unittest.SkipTest as e:   # no Go; under BEAM_CONTRACT_STRICT that's a failure
            lg_harness.skip_or_fail(str(e))
        cls.install = pathlib.Path(tempfile.mkdtemp(prefix="beam-go-log-"))
        try:
            share = cls.install / "share" / "beam"
            share.mkdir(parents=True)
            for f in SHARE.iterdir():
                if f.name != "__pycache__":
                    (share / f.name).symlink_to(f)
            (cls.install / "bin").mkdir()
            cls.beam_path = cls.install / "bin" / "beam"
            shutil.copy(BIN / "beam", cls.beam_path)
            (cls.install / "bin" / "beam-core").symlink_to(core)
            super().setUpClass()
        except BaseException:
            shutil.rmtree(cls.install, ignore_errors=True)
            raise

    @classmethod
    def tearDownClass(cls):
        super().tearDownClass()
        shutil.rmtree(cls.install, ignore_errors=True)

    def beam(self, *args, input=None, **env):
        env = {k: v for k, v in {**self.env, **env}.items() if k not in ("BEAM_NO_CORE", "BEAM_CORE_BIN")}
        return subprocess.run([str(self.beam_path), *args], capture_output=True, text=True, timeout=120,
                              env=env, input=input, check=False)

    def test_the_go_beam_said_the_sonos_failures(self):
        self.sonos.set(errors={"GetVolume": 501}, garbled={"SetMute": "badstatus"})
        for args, said in ((["-s", "arc", "vol"], "the Sonos refused it"), (["-s", "arc", "mute"], "the Sonos didn't answer")):
            with self.subTest(args=args):
                r = self.beam(*args, BEAM_SONOS_PORT=str(self.sonos.port))
                self.assertEqual(r.returncode, 1, r.stderr)
                self.assertRegex(self.lines()[-1], rf" beam-core ERROR \[\d+\] {args[-1]}: exit 1 in .*: {said} "
                                                   r"\(its message is on stderr\)$")
                self.assertRegex(self.lines()[-2], rf" sonos DEBUG \[\d+\] failed: {said} ")
        self.check_log("nonsense", "owned")

    def test_the_go_beam_said_the_other_speakers_failures(self):
        self.heos.set(refuse={"eid": 2, "text": f"{SECRET} refusal"})
        self.mc.set(mode="bad-header")   # Go's own error would quote the header line
        for args, kind, said in ((["vol"], "HEOS", "refused it"), (["-s", "study", "mute"], "MusicCast", "answered something odd")):
            with self.subTest(args=args):
                r = self.beam(*args)
                self.assertEqual(r.returncode, 1, r.stderr)
                self.assertRegex(self.lines()[-1], rf" beam-core ERROR \[\d+\] {args[-1]}: exit 1 in .*: the {kind} speaker "
                                                   rf"{said} \(its message is on stderr\)$")
                self.assertRegex(self.lines()[-2], rf" speaker DEBUG \[\d+\] failed: the {kind} speaker {said} ")
                self.assertNotIn("secret", r.stderr)
        self.check_log(SECRET, "refusal", "secret")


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
        # quoted words whose closing quote comes after the 300 characters kept, and a quote the
        # page's own cut left open: made private before the message is cut short
        call("POST", "/api/log", {"message": f'RangeError: "{SECRET} {"x" * 400}" at the end'})
        call("POST", "/api/log", {"message": f"SyntaxError: \u201c{SECRET} {'y' * 50}"})
        call("POST", "/api/key", {"key": "up"})
        call("POST", "/api/log", {"message": "not signed in"}, cookie=False)
        text = self.log.read_text()
        self.assertIn("web-page WARN", text)
        self.assertIn("TypeError at the link", text)
        self.assertIn('RangeError: "…" at the end', text)
        self.assertIn("SyntaxError: \u201c…", text)
        self.assertRegex(text, r" web INFO \[\d+\] POST /api/key 200 in \d+\.\d\ds from 127\.0\.0\.1")
        self.assertNotIn("not signed in", text)
        self.assertNotIn(token, text)
        self.assertNotIn(SECRET, text)


    def test_a_timed_out_call_leaves_nothing_running(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location("beamweb_session", SHARE / "web.py")
        web = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(web)
        pidfile = self.home / "tool.pid"
        # as beam, which runs the tool: killing only the first would leave the second running
        ok, msg = web.Beam().call(["sh", "-c", f"sleep 30 & echo $! > {pidfile}; wait"], timeout=1)
        self.assertEqual((ok, msg), (False, "the TV took too long to answer"))
        pid = int(pidfile.read_text())
        for _ in range(50):
            try:
                os.kill(pid, 0)
            except ProcessLookupError:
                break
            time.sleep(0.1)
        else:
            os.kill(pid, 9)
            self.fail("the tool beam ran is still running")

    def test_malformed_requests_get_their_answer_and_one_line(self):
        """A request too broken to have a path still gets its 400, 414 or 505, and the log a
        line for it, not a crash; the same again within a minute isn't logged again."""
        import importlib.util
        import socket
        spec = importlib.util.spec_from_file_location("beamweb_log2", SHARE / "web.py")
        web = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(web)
        beam = web.Beam(run=mock.Mock(return_value=mock.Mock(returncode=0, stdout="{}", stderr="")),
                        popen=mock.Mock(side_effect=OSError))
        server = web.make_server("127.0.0.1", 0, web.make_handler(beam, "t" * 32))
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        port = server.server_address[1]

        def raw(data):
            with socket.create_connection(("127.0.0.1", port), timeout=10) as s:
                s.sendall(data)
                got = b""   # the status line, which one recv may not bring whole
                while b"\r\n" not in got and len(got) < 4096:
                    chunk = s.recv(200)
                    if not chunk:
                        break
                    got += chunk
                return got.decode(errors="replace").split("\r\n", 1)[0]
        for _ in range(3):
            self.assertIn(" 505 ", raw(b"GET / HTTP/9.9\r\n\r\n"))
            self.assertIn(" 400 ", raw(b"GARBAGE\r\n\r\n"))
            self.assertIn(" 414 ", raw(b"GET /" + b"a" * 70000 + f"?t={SECRET} HTTP/1.1\r\n\r\n".encode()))
        text = self.log.read_text()
        self.assertNotIn("crashed", text)
        self.assertNotIn(SECRET, text)
        self.assertEqual(len(text.splitlines()), 3)
        self.assertRegex(text, r" web WARN \[\d+\] - - 505 in \d+\.\d\ds from 127\.0\.0\.1\n")
        self.assertRegex(text, r" web WARN \[\d+\] - - 414 in ")

CORPUS = json.loads((ROOT / "tests" / "redact_corpus.json").read_text(encoding="utf-8"))["cases"]


class RedactorTests(Sandbox):
    """The one redactor's table (tests/redact_corpus.json): the Python and bash ones here, the
    Go one in beamlog_test.go, the Swift one in macos/Tests/ShellTests (CI's macOS job)."""

    def test_corpus_python(self):
        self.assertGreaterEqual(len(CORPUS), 40)
        for c in CORPUS:
            with self.subTest(text=c["in"][:60]):
                self.assertEqual(tvcommon.redact(c["in"]), c["out"])
                self.assertEqual(tvcommon.redact(c["out"]), c["out"])   # redacting again changes nothing

    def test_corpus_bash(self, **env):
        # Through `beam log`, as the plugin and the Mac app write: a component each, so no two
        # lines are the same (the same line twice in a minute is left out)
        for i, c in enumerate(CORPUS):
            if not c["in"]:
                continue
            with self.subTest(text=c["in"][:60]):
                r = self.beam("log", f"c{i}", "INFO", c["in"], **env)
                self.assertEqual(r.returncode, 0, r.stderr)
                (line,) = [ln for ln in self.lines() if f" c{i} INFO [" in ln]
                self.assertEqual(line.split("] ", 1)[1] if "] " in line else "", c["out"])


    def test_corpus_bash_in_a_c_locale(self):
        self.test_corpus_bash(LC_ALL="C", LANG="C")


SAMSUNG_TOKEN = "12345678"   # what a Samsung TV issues: 8 digits, which no pattern takes for a key
SAMSUNG_URL = ("wss://127.0.0.9:8002/api/v2/channels/samsung.remote.control?name=QmVhbQ=="
               f"&token={SAMSUNG_TOKEN}")


class StoredSecretsStayOut(Sandbox):
    """A pairing key or token Beam keeps (config/beam/keys) never reaches the log, whatever it
    looks like (a Samsung token is all digits), nor does any token= value; numbers that aren't
    secrets (sizes, PINs, times) stay readable. beamlog_test.go has the same for Go."""

    def keys(self):
        d = self.home / "config" / "beam" / "keys"
        d.mkdir(parents=True, exist_ok=True)
        return d

    def test_a_stored_samsung_token_is_redacted_wherever_it_is(self):
        (self.keys() / "samsung.samsung-token").write_text(SAMSUNG_TOKEN + "\n")
        for text, out in [
            (f"the TV refused token {SAMSUNG_TOKEN}", "the TV refused token a key"),
            (f"{SAMSUNG_TOKEN}: unauthorized", "a key: unauthorized"),
            (f"got ({SAMSUNG_TOKEN})", "got (a key)"),
            # not the token: one inside a longer number, and other numbers, stay
            ("at 1712345678 sent 123456789 bytes, PIN 87654321", "at 1712345678 sent 123456789 bytes, PIN 87654321"),
        ]:
            with self.subTest(text=text):
                self.assertEqual(tvcommon.redact(text), out)
                self.assertEqual(tvcommon.redact(out), out)

    def test_escaped_text_around_a_stored_secret_doesnt_hide_it(self):
        """An escape's last character (%22, %3D, a literal \\n) is no neighbour; for an all-digit
        secret only a digit is."""
        k = self.keys()
        (k / "samsung.samsung-token").write_text(SAMSUNG_TOKEN)
        (k / "lg.lg-client-key").write_text("abcDEF123xyz")
        for text, out in [
            (f"url%3Fx%3D1%26tok%3D{SAMSUNG_TOKEN}%26y", "url%3Fx%3D1%26tok%3Da key%26y"),
            (f"a%22{SAMSUNG_TOKEN}%22", "a%22a key%22"),
            (f"{{\\n{SAMSUNG_TOKEN}\\n}}", "{\\na key\\n}"),
            (f"id x{SAMSUNG_TOKEN}y", "id xa keyy"),
            ("got %22abcDEF123xyz%22 and \\nabcDEF123xyz", "got %22a key%22 and \\na key"),
            ("zabcDEF123xyz and 1712345678 stay", "zabcDEF123xyz and 1712345678 stay"),
            (f"\\x00{SAMSUNG_TOKEN} \\u0012{SAMSUNG_TOKEN} \\U0001f600{SAMSUNG_TOKEN}", "\\x00a key \\u0012a key \\U0001f600a key"),
            ("\\x00abcDEF123xyz \\u0012abcDEF123xyz \\U0001F600abcDEF123xyz", "\\x00a key \\u0012a key \\U0001F600a key"),
            ("x1abcDEF123xyz and 912345678", "x1abcDEF123xyz and 912345678"),
        ]:
            with self.subTest(text=text):
                self.assertEqual(tvcommon.redact(text), out)
                self.assertEqual(tvcommon.scrub_secrets(text), out)

    def test_a_linked_key_file_is_followed(self):
        """sops-nix and agenix put a link in keys/ to a file elsewhere: its text is known; a link
        to a folder, a FIFO or too big a file isn't read."""
        elsewhere = self.home / "run" / "secrets"
        elsewhere.mkdir()
        (elsewhere / "samsung-token").write_text(SAMSUNG_TOKEN + "\n")
        (elsewhere / "big").write_text("9" * 600)
        os.mkfifo(elsewhere / "fifo")
        k = self.keys()
        (k / "samsung.samsung-token").symlink_to(elsewhere / "samsung-token")
        (k / "big.lg-client-key").symlink_to(elsewhere / "big")
        (k / "fifo.lg-client-key").symlink_to(elsewhere / "fifo")
        (k / "dir.lg-client-key").symlink_to(elsewhere)
        self.assertEqual(tvcommon.redact(f"token {SAMSUNG_TOKEN} and 99999999"), "token a key and 99999999")

    def test_scrub_secrets_for_stderr(self):
        """What samsungtv says on stderr: tokens out, in any shape a TV's reply has them, even
        before one is saved; the rest kept."""
        (self.keys() / "samsung.samsung-token").write_text(SAMSUNG_TOKEN)
        for text, out in [
            (f"token={SAMSUNG_TOKEN} ({SAMSUNG_TOKEN})", "token=… (a key)"),
            ("x?token%3D87651234 at /home/u/x.mkv", "x?token%3D… at /home/u/x.mkv"),
            ('{"token":87651234}', '{"token":…}'),
            ('{"token":"99887766"}', '{"token":"…"}'),
            ('{"token" : "87651234"}', '{"token" : "…"}'),
            ("{'data': {'token': '87651234'}}", "{'data': {'token': '…'}}"),
            ("token:\t\t87651234, then refused", "token:\t\t…, then refused"),
            ("TV at 127.0.0.9 refused", "TV at 127.0.0.9 refused"),
            # the rest of what it says stays as it is: a typo in quotes, an error's own text
            ("unknown command 'sttaus'; see: samsungtv --help", "unknown command 'sttaus'; see: samsungtv --help"),
            ("pairing failed: 'ms.channel.unauthorized' (\"the TV said no\")",
             "pairing failed: 'ms.channel.unauthorized' (\"the TV said no\")"),
            ("invalid token: the TV refused", "invalid token: the TV refused"),
        ]:
            with self.subTest(text=text):
                self.assertEqual(tvcommon.scrub_secrets(text), out)

    def test_a_unicode_digit_isnt_a_neighbour(self):
        """Digits are ASCII ones, as in Go: an Arabic-Indic digit next to the token is no part of it."""
        (self.keys() / "samsung.samsung-token").write_text(SAMSUNG_TOKEN)
        self.assertEqual(tvcommon.redact(f"\u0663{SAMSUNG_TOKEN}\u0663"), "\u0663a key\u0663")

    def test_a_token_being_paired_into_and_a_new_one_are_known(self):
        staged = self.keys() / "samsung.samsung-token.x1.new"   # cmd_pair's file, as samsungtvws fills it
        staged.write_text("")
        self.assertEqual(tvcommon.redact("token 24681357 issued"), "token 24681357 issued")
        staged.write_text("24681357")
        self.assertEqual(tvcommon.redact("token 24681357 issued"), "token a key issued")
        staged.unlink()
        (self.keys() / "override-192.0.2.9.token").write_text("1357924680")
        self.assertEqual(tvcommon.redact("token 24681357 and 1357924680"), "token 24681357 and a key")

    def test_certificates_and_short_or_empty_files_are_not_looked_for(self):
        k = self.keys()
        (k / "androidtv-cert.pem").write_text("BEGINCERT")
        (k / "tiny.samsung-token").write_text("12345")
        (k / "empty.samsung-token").write_text("")
        (k / "big.lg-client-key").write_text("9" * 600)
        text = "BEGINCERT 12345 and 99999999"
        self.assertEqual(tvcommon.redact(text), text)

    def test_a_samsung_failure_leaves_no_token_in_the_log_or_on_stderr(self):
        """samsungtv's errors (die) with samsungtvws failing on a URL that has the token in it:
        stderr keeps what the user needs, without the token; the log has neither."""
        (self.keys() / "samsung.samsung-token").write_text(SAMSUNG_TOKEN)
        unstored = "token=87651234"   # a token= the redactor can't know: its value goes too
        fake = mock.Mock()
        fake.SamsungTVWS.return_value.send_key.side_effect = OSError(
            f"Handshake status 401: {SAMSUNG_URL} ({SAMSUNG_TOKEN}, {unstored})")
        spec = importlib.util.spec_from_loader("samsungtv", SourceFileLoader("samsungtv", str(BIN / "samsungtv")))
        samsungtv = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(samsungtv)
        for debug in ("0", "1"):
            with self.subTest(debug=debug), mock.patch.dict(os.environ, {"BEAM_DEBUG": debug}), \
                    mock.patch.dict(sys.modules, {"samsungtvws": fake}):
                tvcommon._debug = None
                with self.assertRaises(SystemExit) as e:
                    samsungtv.keys("HOME")
                tvcommon.log_failure("samsungtv", e.exception)
                said = e.exception.code
                self.assertIn("didn't take the key press", said)
                self.assertIn("&token=…", said)
                self.assertIn("(a key, token=…", said)
                self.assertNotIn(SAMSUNG_TOKEN, said)
                self.assertNotIn("87651234", said)
                text = self.log.read_text()
                self.assertIn("samsungtv ERROR", text)
                self.assertNotIn(SAMSUNG_TOKEN, text)
                self.assertNotIn("87651234", text)
                for ln in text.splitlines():
                    self.assertRegex(ln, LINE)

    def test_beam_log_drops_any_token_value(self):
        """What the plugin and the Mac app send (bash's redactor): a token= value goes."""
        self.beam("log", "plugin", "WARN", f"pairing failed: name=QmVhbQ==&token={SAMSUNG_TOKEN} {SAMSUNG_URL}")
        text = self.log.read_text()
        self.assertRegex(text, r" plugin WARN \[\d+\] pairing failed: name=QmVhbQ==&token=… the link\n")
        self.assertNotIn(SAMSUNG_TOKEN, text)


class MoreLogTests(Sandbox):
    def test_safe_words_are_kept_and_the_message_redacted(self):
        tvcommon.log("web", "INFO", "no such file: /home/u/Secret Film.mkv", safe="GET /api/key 200")
        (line,) = self.lines()
        self.assertTrue(line.endswith("] GET /api/key 200: no such file: …"), line)

    def test_a_traceback_names_code_files_only(self):
        def crash():
            raise OSError(2, "No such file or directory", f"{self.home}/Videos/{SECRET} film.mkv")
        with self.assertRaises(OSError):
            tvcommon.run_logged("cast", crash)
        text = self.log.read_text()
        self.assertIn("cast ERROR", text)
        self.assertRegex(text, r"\] crashed: FileNotFoundError: \[Errno 2\] No such file or directory: …\n")
        self.assertRegex(text, r"\] trace: test_log\.py:\d+ in crash\n")
        self.assertRegex(text, r"\] trace: tvcommon\.py:\d+ in run_logged\n")
        self.assertNotIn(SECRET, text)
        self.assertNotIn(str(self.home), text)
        self.assertNotIn(str(ROOT), text)

    def test_a_crash_while_handling_another(self):
        def crash():
            try:
                raise ValueError(f"bad {LINK}")
            except ValueError:
                raise KeyError(f"/home/u/{SECRET}.srt") from None
        with self.assertRaises(KeyError):
            tvcommon.run_logged("dlna", crash)

        def chained():
            try:
                raise ValueError(f"bad {LINK}")
            except ValueError as e:
                raise RuntimeError("wrapped") from e
        with self.assertRaises(RuntimeError):
            tvcommon.run_logged("dlna", chained)
        text = self.log.read_text()
        self.assertIn("crashed: KeyError: '…'", text)
        self.assertIn("trace: while handling ValueError: bad the link", text)
        self.assertNotIn(SECRET, text)

    def test_the_same_line_again_within_a_minute_is_left_out(self):
        for i in range(5):
            tvcommon.log("plugin", "WARN", f"beam cast watch: exit 1 in 0.0{i}s: no service")
        tvcommon.log("plugin", "WARN", "something else")
        tvcommon.log("plugin", "ERROR", "something else")      # another level: another line
        self.assertEqual(len(self.lines()), 3)
        # Long after, it's written again
        old = self.lines()
        rest = old[-1].split(" ", 1)[1]
        self.log.write_text("".join(ln + "\n" for ln in old[:-1]) + f"2000-01-01T00:00:00.000+0000 {rest}\n")
        tvcommon.log("plugin", "ERROR", "something else")
        self.assertEqual(len(self.lines()), 4)

    def test_hide_search_leaves_out_every_line_about_it(self):
        err = ("[youtube:search] Downloading page 1\n"
               "ERROR: [youtube] 'Cats  And Dogs' query failed\n"
               "ERROR: no results for cats%20and%20dogs\n"
               "WARNING: ytsearch15 took long\n"
               f"ERROR: Unsupported URL: {LINK}\n"
               "ERROR: unable to download")
        out = tvcommon.hide_search(err, " cats and   dogs ")
        self.assertNotRegex(out.lower(), r"cats|dogs|ytsearch|dQw4")
        self.assertIn("ERROR: unable to download", out)
        self.assertIn("Unsupported URL: the link", out)

    def test_a_pipe_session_says_when_it_opens_and_closes(self):
        with tvcommon.logged_session("lgtv", "192.168.1.20"):
            pass
        with self.assertRaises(SystemExit), tvcommon.logged_session("androidtv", "192.168.1.21"):
            sys.exit("androidtv: gone")
        lines = [ln.split("] ", 1)[1] for ln in self.lines()]
        self.assertEqual(lines[:2], ["pipe: opened for 192.168.1.20", "pipe: closed after 0s"])
        self.assertEqual(lines[2:], ["pipe: opened for 192.168.1.21", "pipe: ended by a failure after 0s"])

    def test_debug_from_the_config_doesnt_migrate(self):
        self.config("BEAM_LOG_DEBUG=1\n")
        with mock.patch.object(tvcommon, "migrate", side_effect=AssertionError("migrated")), \
                mock.patch.object(tvcommon, "settings", side_effect=AssertionError("settings read")):
            self.assertTrue(tvcommon.debugging())
        tvcommon._debug = None
        with mock.patch.dict(os.environ, {"BEAM_LOG_DEBUG": "0"}):
            self.assertFalse(tvcommon.debugging())

    def test_rotation_under_the_lock_bash_and_python_at_once(self):
        """Writers past the size at once, Python and bash: the log moves once each time it's
        full, never a new small one over beam.log.1, no line is mixed, the lock goes."""
        env = {**self.env, "BEAM_LOG_MAX": "3000"}
        py = ("import sys; sys.path.insert(0, sys.argv[1]); import tvcommon\n"
              "for i in range(150): tvcommon.log('p' + sys.argv[2], 'INFO', f'{i:03d} ' + sys.argv[2] * 40)\n")
        sh = (f'for i in $(seq 100 140); do "{BIN / "beam"}" log b$1 INFO "$i $1$1$1$1$1$1$1$1$1$1"; done')
        procs = [subprocess.Popen([sys.executable, "-c", py, str(SHARE), c], env=env) for c in "ghij"]
        procs += [subprocess.Popen(["bash", "-c", sh, "-", c], env=env) for c in "kl"]
        sizes = set()
        while any(p.poll() is None for p in procs):
            with contextlib.suppress(OSError):
                sizes.add((self.log.parent / "beam.log.1").stat().st_size)
        self.assertEqual([p.returncode for p in procs], [0] * 6)
        self.assertTrue(sizes, "never rotated")
        self.assertGreaterEqual(min(sizes), 3000)
        for f in (self.log, self.log.parent / "beam.log.1"):
            for ln in f.read_text().splitlines():
                self.assertRegex(ln, r" (p[g-j]|b[kl]) INFO \[\d+\] \d{3} ([g-l])\2+$")
        self.assertFalse((self.log.parent / "beam.log.lock").exists())

    def test_a_rotated_log_stays_private_under_any_umask(self):
        self.log.parent.mkdir(parents=True)
        self.log.write_text("x" * 5000)
        r = subprocess.run(["bash", "-c", f'umask 022; "{BIN / "beam"}" log plugin WARN after'],
                           env={**self.env, "BEAM_LOG_MAX": "4000"}, capture_output=True, text=True, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(stat.S_IMODE(self.log.stat().st_mode), 0o600)
        self.assertEqual(len(self.lines()), 1)

    def test_a_tool_beam_became_writes_the_commands_line(self):
        env = {"BEAM_LOG_CMD": "web", "BEAM_LOG_START": str(time.time_ns() // 1000 - 1500000)}
        with mock.patch.dict(os.environ, env), self.assertRaises(SystemExit):
            tvcommon.run_logged("web", lambda: sys.exit(f"web: can't listen: {LINK}"))
        (line,) = self.lines()
        self.assertRegex(line, r" beam ERROR \[\d+\] web: exit 1 in 1\.\d\ds: can't listen: the link$")
        self.assertNotIn("BEAM_LOG_CMD", os.environ)

    def test_bundle_hides_home_user_ipv6_hosts_and_macs(self):
        import getpass
        user = getpass.getuser()
        self.config('BEAM_TV_den="lg 10.0.0.7"\n')
        self.log.parent.mkdir(parents=True)
        # Lines as an older Beam may have written them, before a rule
        self.log.write_text(
            f"2026-12-11T10:00:00.000+0000 cast ERROR [1] crashed at {self.home}/Videos/{SECRET}.mkv\n"
            f"2026-12-11T10:00:01.000+0000 lgtv INFO [1] den at 10.0.0.7 fe80::1c2b:3cff:fe4d:5e6f%wlan0 "
            f"2001:db8::7 lgwebostv.lan tv.home.arpa mac a1b2c3d4e5f6 aa-bb-cc-dd-ee-ff\n"
            f"2026-12-11T10:00:02.000+0000 web INFO [1] POST /api/key 200 in 0.01s from 10.0.0.9\n"
            f"2026-12-11T10:00:03.000+0000 plugin WARN [1] {user} ran it\n")
        out = tvcommon.log_bundle(self.home / "b.txt")
        text = out.read_text()
        for leak in (SECRET, str(self.home), "10.0.0", "fe80", "2001:db8", "lgwebostv", "home.arpa", "a1b2c3",
                     "aa-bb", " den "):
            self.assertNotIn(leak, text)
        if len(user) > 1:
            self.assertNotIn(f" {user} ", text)
        self.assertIn("tv1 at ip1 ipv6-1 ipv6-2 host1 host2 mac the MAC the MAC", text)
        self.assertIn("POST /api/key 200 in 0.01s from ip2", text)
        kept = tvcommon.log_bundle(self.home / "b2.txt", keep_ips=True).read_text()
        self.assertIn("tv1 at 10.0.0.7", kept)

    def test_bundle_keeps_times_and_only_the_webs_own_paths(self):
        self.log.parent.mkdir(parents=True)
        self.log.write_text(
            "2026-12-11T10:00:00.000+0000 cast INFO [1] resumed at 12:30:45 of 1:02:03\n"
            "2026-12-11T10:00:01.000+0000 web WARN [1] GET /Movies/x 404 in 0.01s from 10.0.0.9\n"
            "2026-12-11T10:00:02.000+0000 web INFO [1] POST /api/volume 200 in 0.01s from 10.0.0.9\n")
        text = tvcommon.log_bundle(self.home / "b.txt").read_text()
        self.assertIn("resumed at 12:30:45 of 1:02:03", text)
        self.assertIn("GET a file 404", text)
        self.assertIn("POST /api/volume 200 in 0.01s", text)

    def test_the_webs_routes_are_its_own(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location("beamweb_routes", SHARE / "web.py")
        web = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(web)
        actions = {f"/api/{n[3:]}" for n in dir(web.Beam) if n.startswith("do_")}
        self.assertEqual({r for r in tvcommon.WEB_ROUTES if r.startswith("/api/")} - {"/api/log"}, actions)

    def test_the_same_crash_again_is_left_out(self):
        def crash():
            raise ValueError("bad")
        for _ in range(3):
            try:
                crash()
            except ValueError as e:
                tvcommon.log_traceback("cast", e)
        self.assertEqual(sum("crashed: ValueError" in ln for ln in self.lines()), 1)

    def test_a_crash_whose_message_breaks(self):
        class Odd(Exception):
            def __str__(self):
                raise RuntimeError("no")
        tvcommon.log_traceback("cast", Odd())
        self.assertIn("crashed: ", self.lines()[0])

    def test_a_stale_lock_is_broken_once_and_a_fresh_one_kept(self):
        self.log.parent.mkdir(parents=True)
        lock = self.log.with_name("beam.log.lock")
        self.log.write_text("x" * 100)
        left = self.log.with_name("beam.log.lock.99999")   # set aside by a writer that died there
        left.mkdir()
        os.utime(left, (time.time() - 120, time.time() - 120))
        with mock.patch.object(tvcommon, "_log_max", return_value=10):
            lock.mkdir()
            tvcommon._rotate(self.log)
            self.assertTrue(self.log.exists())   # held now: not moved
            os.utime(lock, (time.time() - 60, time.time() - 60))
            tvcommon._rotate(self.log)
        self.assertFalse(self.log.exists())
        self.assertEqual(sorted(p.name for p in self.log.parent.iterdir()), ["beam.log.1"])

    def test_beams_error_file_is_private_and_removed(self):
        r = self.beam("tv", "on", BEAM_TV="nosuch")
        self.assertNotEqual(r.returncode, 0)
        self.assertEqual([p.name for p in self.log.parent.iterdir() if p.name.startswith(".err")], [])

    def test_a_search_with_a_link_in_it_is_left_out_before_the_link_is_rewritten(self):
        out = tvcommon.hide_search("ERROR: no results for cats https://example.test/x\nERROR: done",
                                   "cats https://example.test/x")
        self.assertNotIn("cats", out)
        self.assertIn("ERROR: done", out)
        # and the error shown (and logged) when the search fails
        self.stub("yt-dlp", "import sys\nsys.stdin.read()\n"
                  "sys.stderr.write('ERROR: no results for Cats https://example.test/x\\n'); sys.exit(1)\n")
        with mock.patch.dict(os.environ, {"BEAM_DEBUG": "1"}), \
                self.assertRaises(RuntimeError) as cm:
            tvcommon.print_youtube_search("cats   https://example.test/x")
        self.assertEqual(str(cm.exception), "ERROR: no results for the search")
        self.assertNotIn("cats", self.log.read_text().lower())

    def test_a_search_inside_a_link_leaves_none_of_the_link(self):
        for err, query, want in (
                ("ERROR: no results at https://www.youtube.com/results?search_query=cats&sp=SeCrEt9 now",
                 "cats", "ERROR: no results at the link now"),
                ("ERROR: no results for cats at https://www.youtube.com/results?q=cats",
                 "cats", "ERROR: no results for the search at the link"),
                ("ERROR: no results for Cats https://example.test/?t=SeCrEt9",
                 "cats  https://example.test/?t=SeCrEt9", "ERROR: no results for the search"),
                ("ERROR: no results for cats beamsearchmark0 at https://x.test/?q=cats%20dogs&k=SeCrEt9",
                 "cats dogs", "ERROR: no results for cats  at the link"),
                ("ERROR: bad https://x.test/?token=SeCrEt9", "https", "ERROR: bad the link"),
                ("ERROR: no results for a at https://x.test/?a=1&k=SeCrEt9", "a",
                 "ERROR: no results for the search at the link"),
                ("q=a%2Fb%20c a/b+c a%2fb+C a/b\u00a0c", "a/b c", "q=the search the search the search the search"),
                ("no results for cats dogs (catsdogs)", "cats dogs", "no results for the search (catsdogs)")):
            with self.subTest(err=err):
                self.assertEqual(tvcommon.search_error(err, query), want)

    def test_a_failed_search_names_no_form_of_it(self):
        self.assertEqual(tvcommon.name_no_search("no results for CATS  and Dogs at cats%20and%20dogs, cats+and+dogs",
                                                 " cats and dogs "),
                         "no results for the search at the search, the search")

    def test_bundle_mode_and_a_missing_folder(self):
        old = self.home / "old.txt"
        old.write_text("before")
        old.chmod(0o644)
        r = self.beam("logs", "--bundle", str(old))
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(stat.S_IMODE(old.stat().st_mode), 0o600)
        r = self.beam("logs", "--bundle", "/missing/dir/x")
        self.assertEqual(r.returncode, 2)
        self.assertEqual(r.stderr, "beam: no folder /missing/dir to write the bundle in\n")
        self.assertNotIn("Traceback", r.stderr)


@unittest.skipUnless(sys.platform.startswith("linux"), "beam screen is Linux's")
class CtrlC(Sandbox):
    """Ctrl-C in a loop that runs beam: beam dies of it as bash would, so the loop stops, and its
    line says 130."""

    def loop(self, tool):
        self.stub("tv-screen", tool)
        marks = self.home / "marks"
        p = subprocess.Popen(["bash", "-c", f'for i in 1 2 3; do beam screen status; echo "$i $?" >>"{marks}"; done'],
                             env=self.env, start_new_session=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        for _ in range(100):   # until tv-screen runs
            time.sleep(0.1)
            if (self.home / "started").exists():
                break
        os.killpg(p.pid, 2)
        try:
            p.wait(timeout=10)
        except subprocess.TimeoutExpired:   # the loop went on (as it should when beam ended well)
            os.killpg(p.pid, 9)
            p.wait()
        return p.returncode, marks.read_text() if marks.exists() else ""

    def test_the_loop_stops_and_beam_dies_of_it(self):
        code, marks = self.loop("import pathlib, time, os\n"
                                f"pathlib.Path({str(self.home / 'started')!r}).touch()\n"
                                "import signal\nsignal.signal(signal.SIGINT, signal.SIG_DFL)\ntime.sleep(30)\n")
        self.assertEqual((code, marks), (-2, ""))
        self.assertTrue(any("] screen status: exit 130" in ln for ln in self.lines()), self.lines())


class CtrlCAtAPrompt(Sandbox):
    def test_ctrl_c_at_a_prompt_ends_beam(self):
        import pty
        tvs = json.dumps([{"ip": f"192.0.2.{i}", "kind": "lg", "name": f"TV {i}", "cast": "", "setup_as": ""}
                          for i in (1, 2)])
        # A Python that finds two TVs (so setup asks which), and is the real one otherwise
        self.stub("py", f"import os, sys\nif any(a.endswith('discover.py') for a in sys.argv[1:]):\n"
                        f"    print({tvs!r}); sys.exit(0)\nos.execv({sys.executable!r}, [{sys.executable!r}, *sys.argv[1:]])\n")
        main, child = pty.openpty()
        self.addCleanup(os.close, main)
        p = subprocess.Popen([str(BIN / "beam"), "setup"], stdin=child, stdout=child, stderr=child,
                             env={**self.env, "BEAM_PYTHON": str(self.home / "bin" / "py")}, start_new_session=True)
        os.close(child)

        def stop():   # whatever happens to the test: nothing left running
            with contextlib.suppress(ProcessLookupError, PermissionError):
                os.killpg(p.pid, signal.SIGKILL)
            p.wait()
        self.addCleanup(stop)
        seen, end = b"", time.monotonic() + 60
        while b"Which TV?" not in seen and p.poll() is None:
            # Wait for the prompt no longer than the time left: a read would block for good
            left = end - time.monotonic()
            if left <= 0 or not select.select([main], [], [], left)[0]:
                break
            try:
                seen += os.read(main, 4096)
            except OSError:   # the terminal's other side closed: setup is gone
                break
        self.assertIn(b"Which TV?", seen)
        os.killpg(p.pid, 2)
        self.assertEqual(p.wait(timeout=10), -2)
        self.assertTrue(any("] setup: exit 130" in ln for ln in self.lines()), self.lines())


TVCOMMON = SHARE / "tvcommon.py"
# TERM sent this long after starting the supervisor, stepping through the time it forks and
# execs (after Python's own start)
RACE_RUNS, RACE_FROM, RACE_STEP = 300, 0.012, 0.0006


class Supervisor(Sandbox):
    """tvcommon's supervise, what beam becomes for its last act."""

    def supervise(self, *argv, **kw):
        kw.setdefault("env", self.env)
        return subprocess.Popen([sys.executable, "-B", str(TVCOMMON), "supervise", *argv], **kw)

    def test_a_signal_while_it_starts_the_program_isnt_lost(self):
        # TERM at any moment, the fork and exec included, ends the program (it never runs on)
        # (each run in a session of its own, so a program left running is killed with its group)
        for i in range(RACE_RUNS):
            p = self.supervise("sleep", "30", stdin=subprocess.DEVNULL, start_new_session=True)
            time.sleep(RACE_FROM + (i % 40) * RACE_STEP)
            p.terminate()
            try:
                self.assertEqual(p.wait(5), -15, f"run {i}")
            except subprocess.TimeoutExpired:
                os.killpg(p.pid, signal.SIGKILL)
                p.wait()
                self.fail(f"run {i}: the TERM was lost; the program ran on")

    @unittest.skipUnless(os.path.exists("/proc/self/status"), "reads /proc")
    def test_the_program_gets_the_mask_and_ignored_sigchld_it_would_from_bash(self):
        # a SIGCHLD that came ignored stays ignored in the program, and a signal that came
        # blocked stays blocked (SIGCHLD itself unblocked), as bash leaves them
        def started_with(script):
            r = subprocess.run([sys.executable, "-c", script], env=self.env, capture_output=True,
                               text=True, timeout=30, check=False)
            fields = dict(ln.split(":\t", 1) for ln in r.stdout.splitlines() if ln.startswith("Sig"))
            return int(fields["SigBlk"], 16), int(fields["SigIgn"], 16), r
        call = ("import os, signal, subprocess, sys\n{}\n"
                f"sys.exit(subprocess.call([sys.executable, '-B', {str(TVCOMMON)!r}, 'supervise', "
                "'grep', '-E', '^Sig(Blk|Ign)', '/proc/self/status']))")
        bit = lambda s: 1 << (s - 1)   # noqa: E731
        blk, ign, r = started_with(call.format(
            "signal.signal(signal.SIGCHLD, signal.SIG_IGN); "
            "signal.pthread_sigmask(signal.SIG_BLOCK, {signal.SIGUSR1, signal.SIGTERM, signal.SIGCHLD})"))
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue(ign & bit(signal.SIGCHLD), hex(ign))
        self.assertEqual(blk & (bit(signal.SIGUSR1) | bit(signal.SIGTERM) | bit(signal.SIGCHLD)),
                         bit(signal.SIGUSR1) | bit(signal.SIGTERM), hex(blk))
        blk, ign, r = started_with(call.format(""))
        self.assertEqual((blk, ign & bit(signal.SIGCHLD)), (0, 0), r.stderr)

    def test_ctrl_c_reaches_the_program_once_with_stdin_redirected(self):
        # beam youtube search <<<"$q": stdin isn't the terminal, stdout is; beam is its foreground
        import fcntl
        import pty
        import termios
        count = self.home / "count"
        tool = self.home / "bin" / "counter"
        tool.write_text(f"#!{sys.executable}\nimport pathlib, signal, time\nn = []\n"
                        "signal.signal(signal.SIGINT, lambda *a: n.append(1))\n"
                        f"pathlib.Path({str(count) + '.ready'!r}).touch()\ntime.sleep(1.5)\n"
                        f"pathlib.Path({str(count)!r}).write_text(str(len(n)))\n")
        tool.chmod(0o755)
        main, child = pty.openpty()
        self.addCleanup(os.close, main)

        def own_terminal():
            os.setsid()
            fcntl.ioctl(child, termios.TIOCSCTTY, 0)
        p = self.supervise("counter", stdin=subprocess.PIPE, stdout=child, stderr=child, preexec_fn=own_terminal)
        os.close(child)
        ready = pathlib.Path(str(count) + ".ready")
        for _ in range(100):
            if ready.exists():
                break
            time.sleep(0.05)
        os.killpg(p.pid, signal.SIGINT)   # Ctrl-C: the terminal's foreground group
        p.stdin.close()
        self.assertEqual(p.wait(10), 0)
        self.assertEqual(count.read_text(), "1")

    def test_the_program_gets_sigpipe_at_its_default(self):
        tool = self.home / "bin" / "piper"
        tool.write_text("#!/bin/sh\nyes | head -n 1 >/dev/null\n")
        tool.chmod(0o755)
        p = self.supervise("piper", stderr=subprocess.PIPE)
        _, err = p.communicate(timeout=20)
        self.assertEqual((p.returncode, err), (0, b""))

    def test_a_program_killed_outright(self):
        tool = self.home / "bin" / "killed"
        tool.write_text("#!/bin/sh\nkill -9 $$\n")
        tool.chmod(0o755)
        p = self.supervise("killed", stderr=subprocess.PIPE, env={**self.env, "BEAM_LOG_CMD": "tv volume"})
        _, err = p.communicate(timeout=20)
        self.assertEqual((p.returncode, err), (-9, b""))
        self.assertIn("] tv volume: exit 137", self.lines()[-1])

    def test_an_exception_in_the_child_before_exec(self):
        # (not an OSError: a NUL in an argument) the forked child ends there, 127
        import importlib.util
        spec = importlib.util.spec_from_file_location("tvcommon_sup", TVCOMMON)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        saved = {s: signal.getsignal(s) for s in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP, signal.SIGCHLD)}
        try:
            self.assertEqual(mod._supervise(["/bin/true", "a\x00b"]), 127)
        finally:
            for s, h in saved.items():
                signal.signal(s, h)

    def test_what_bash_would_say_when_it_cant_run(self):
        cwd = self.home / "here"
        cwd.mkdir()
        local = cwd / "onlyhere"
        local.write_text(f"#!/bin/sh\n: > {self.home / 'ran'}\n")
        local.chmod(0o755)
        env = {**self.env, "PATH": "/usr/bin:/bin"}
        p = self.supervise("onlyhere", cwd=cwd, env=env, stderr=subprocess.PIPE)
        self.assertEqual((p.communicate(timeout=20)[1], p.returncode), (b"beam: onlyhere: not found\n", 127))
        self.assertFalse((self.home / "ran").exists())   # not the one in the current folder
        p = self.supervise("onlyhere", cwd=cwd, env={**env, "PATH": "/usr/bin::/bin"}, stderr=subprocess.PIPE)
        p.communicate(timeout=20)
        self.assertEqual(p.returncode, 0)   # PATH names the current folder (an empty entry)
        broken = self.home / "bin" / "broken"
        broken.write_text("#!/nonexistent/sh\n")
        broken.chmod(0o755)
        p = self.supervise("broken", stderr=subprocess.PIPE)
        _, err = p.communicate(timeout=20)
        self.assertEqual(p.returncode, 126)
        self.assertTrue(err.startswith(b"beam: broken: cannot run: "), err)


class BashDebugAndLines(Sandbox):
    def test_debug_on_reaches_beam_log_and_commands_before_the_config(self):
        self.beam("log", "plugin", "DEBUG", "hidden")
        self.beam("tvs")
        self.assertEqual(self.lines(), [])
        self.beam("logs", "--debug-on")
        self.beam("log", "plugin", "DEBUG", "shown")
        self.beam("tvs")
        text = self.log.read_text()
        self.assertRegex(text, r" plugin DEBUG \[\d+\] shown\n")
        self.assertRegex(text, r" beam DEBUG \[\d+\] tvs: exit 0")
        self.beam("logs", "--debug-off")
        self.beam("log", "plugin", "DEBUG", "hidden again")
        self.assertNotIn("hidden", self.log.read_text())

    def test_a_tolerated_failure_leaves_no_error_behind(self):
        self.config('BEAM_TV_living="lg 127.0.0.1"\n')
        self.stub("lgtv", f"import sys; sys.path.insert(0, {str(SHARE)!r}); import tvcommon\n"
                          "tvcommon.run_logged('lgtv', lambda: sys.exit('lgtv: the TV doesn\\'t answer'))\n")
        self.beam("status")
        self.assertEqual(list((self.home / "state" / "beam").glob(".err.*")), [])
        self.assertNotIn("ERROR", "\n".join(self.lines()))

    def test_mcp_writes_its_own_line_after_beam_becomes_it(self):
        r = self.beam("mcp", input="")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertRegex(self.log.read_text(), r" beam INFO \[\d+\] mcp: exit 0 in \d+\.\d\ds\n")


if __name__ == "__main__":
    unittest.main()
