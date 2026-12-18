"""Beam's log, ~/.local/state/beam/beam.log: its one line format, rotation, writers at once,
that it never breaks a command, beam logs, beam log, the bundle, and that no secret reaches
it. Every test runs in a scratch HOME with no TV of the user's: BEAM_TV and LGTV_HOST blank."""
import json
import os
import pathlib
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "tests" / "contract"))
import harness  # noqa: E402

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

LINE = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}[+-]\d{4} [a-z][a-z0-9-]* (DEBUG|INFO|WARN|ERROR) \[\d+\] .*$")
SECRET = "s3cretT0ken"
LINK = f"https://www.youtube.com/watch?v=dQw4w9WgXcQ&token={SECRET}"


def sandbox_env(home):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("BEAM_", "LGTV_", "XDG_"))}
    env.update(HOME=str(home), XDG_CONFIG_HOME=str(home / "config"), XDG_STATE_HOME=str(home / "state"),
               XDG_RUNTIME_DIR=str(home / "run"), BEAM_TV="", BEAM_NO_DISCOVERY="1",
               # Any TV a tool looks for is at a loopback address nothing listens on: never a
               # blank one, which sends lgtv looking for a TV on the network (mDNS)
               LGTV_HOST="127.0.0.9", SAMSUNGTV_HOST="127.0.0.9", ANDROIDTV_HOST="127.0.0.9",
               CAST_HOST="127.0.0.9", BEAM_SONOS_HOST="127.0.0.9",
               # The simulators on loopback are reached directly, whatever proxy the caller has
               # (Python's urllib takes HTTP_PROXY)
               NO_PROXY="127.0.0.1,localhost", no_proxy="127.0.0.1,localhost",
               PATH=f"{home / 'bin'}{os.pathsep}{os.environ['PATH']}")
    return env


class Sandbox(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = pathlib.Path(tmp.name)
        (self.home / "bin").mkdir()
        (self.home / "run").mkdir(mode=0o700)
        self.executable = harness.install_beam(self.home / "install" / "beam")
        self.env = sandbox_env(self.home)
        patcher = mock.patch.dict(os.environ, self.env, clear=True)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.log = self.home / "state" / "beam" / "beam.log"

    def lines(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def beam(self, *args, input=None, **env):
        return subprocess.run([str(self.executable), *args], capture_output=True, text=True, timeout=120,
                              env={**self.env, **env}, input=input, check=False)

    def redact(self, text):
        component = f"case{len(self.lines())}"
        p = self.beam("log", component, "INFO", "--stdin", input=text + "\n")
        self.assertEqual(p.returncode, 0, p.stderr)
        (line,) = [line for line in self.lines() if f" {component} INFO [" in line]
        return line.split("] ", 1)[1]

    def bundle(self, path, keep_ips=False):
        p = self.beam("logs", "--bundle", str(path), *(["--keep-ips"] if keep_ips else []))
        self.assertEqual(p.returncode, 0, p.stderr)
        return path

    def config(self, text):
        p = self.home / "config" / "beam" / "config"
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)

    def stub(self, name, body):
        p = self.home / "bin" / name
        p.write_text(f"#!{sys.executable}\n{body}")
        p.chmod(0o755)


class BeamLogTests(Sandbox):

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



class SpeakerTextStaysOut(Sandbox):
    """What a speaker says (a HEOS refusal's text, its players' names, a broken reply that an
    error quotes) is the device's, and may hold a terminal's escapes: with DEBUG lines on, none
    of it reaches the log, raw or at all. The speakers are the simulators (tests/sim/heos_sim.py,
    musiccast_sim.py, sonos_sim.py) on 127.0.0.1. Here the bash beam keeps the command
    (BEAM_NO_CORE=1) and runs beam-core speaker for the speaker's half; beam-core is beside a
    copy of beam, as an install has it."""

    @classmethod
    def setUpClass(cls):
        import speaker_harness
        harness.beam_binary()
        cls.sims = []
        cls.install = pathlib.Path(tempfile.mkdtemp(prefix="beam-core-log-"))
        try:
            cls.beam_path = harness.install_beam(cls.install / "bin" / "beam")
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
        shutil.rmtree(cls.install, ignore_errors=True)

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

    def test_broken_replies_an_error_quotes(self):
        # the error for a status line that isn't one quotes what the device sent, cleaned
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


CORPUS = json.loads((ROOT / "tests" / "redact_corpus.json").read_text(encoding="utf-8"))["cases"]


class RedactorTests(Sandbox):
    """The one redactor's table (tests/redact_corpus.json): the Python and bash ones here, the
    Go one in beamlog_test.go, the Swift one in macos/Tests/ShellTests (CI's macOS job)."""


    def test_corpus_cli(self, **env):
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

    def test_corpus_cli_in_a_c_locale(self):
        self.test_corpus_cli(LC_ALL="C", LANG="C")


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
                self.assertEqual(self.redact(text), out)
                self.assertEqual(self.redact(out), out)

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
                self.assertEqual(self.redact(text), out)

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
        self.assertEqual(self.redact(f"token {SAMSUNG_TOKEN} and 99999999"), "token a key and 99999999")

    def test_a_unicode_digit_isnt_a_neighbour(self):
        """Digits are ASCII ones, as in Go: an Arabic-Indic digit next to the token is no part of it."""
        (self.keys() / "samsung.samsung-token").write_text(SAMSUNG_TOKEN)
        self.assertEqual(self.redact(f"\u0663{SAMSUNG_TOKEN}\u0663"), "\u0663a key\u0663")

    def test_a_token_being_paired_into_and_a_new_one_are_known(self):
        staged = self.keys() / "samsung.samsung-token.x1.new"   # the file a pairing fills
        staged.write_text("")
        self.assertEqual(self.redact("token 24681357 issued"), "token 24681357 issued")
        staged.write_text("24681357")
        self.assertEqual(self.redact("token 24681357 issued"), "token a key issued")
        staged.unlink()
        (self.keys() / "override-192.0.2.9.token").write_text("1357924680")
        self.assertEqual(self.redact("token 24681357 and 1357924680"), "token 24681357 and a key")

    def test_certificates_and_short_or_empty_files_are_not_looked_for(self):
        k = self.keys()
        (k / "androidtv-cert.pem").write_text("BEGINCERT")
        (k / "tiny.samsung-token").write_text("12345")
        (k / "empty.samsung-token").write_text("")
        (k / "big.lg-client-key").write_text("9" * 600)
        text = "BEGINCERT 12345 and 99999999"
        self.assertEqual(self.redact(text), text)

    def test_beam_log_drops_any_token_value(self):
        """What the plugin and the Mac app send (bash's redactor): a token= value goes."""
        self.beam("log", "plugin", "WARN", f"pairing failed: name=QmVhbQ==&token={SAMSUNG_TOKEN} {SAMSUNG_URL}")
        text = self.log.read_text()
        self.assertRegex(text, r" plugin WARN \[\d+\] pairing failed: name=QmVhbQ==&token=… the link\n")
        self.assertNotIn(SAMSUNG_TOKEN, text)


class MoreLogTests(Sandbox):
    def test_the_same_line_again_within_a_minute_is_left_out(self):
        for i in range(5):
            self.beam("log", "plugin", "WARN", f"beam cast watch: exit 1 in 0.0{i}s: no service")
        self.beam("log", "plugin", "WARN", "something else")
        self.beam("log", "plugin", "ERROR", "something else")      # another level: another line
        self.assertEqual(len(self.lines()), 3)
        # Long after, it's written again
        old = self.lines()
        rest = old[-1].split(" ", 1)[1]
        self.log.write_text("".join(ln + "\n" for ln in old[:-1]) + f"2000-01-01T00:00:00.000+0000 {rest}\n")
        self.beam("log", "plugin", "ERROR", "something else")
        self.assertEqual(len(self.lines()), 4)


    def test_a_rotated_log_stays_private_under_any_umask(self):
        self.log.parent.mkdir(parents=True)
        self.log.write_text("x" * 5000)
        r = subprocess.run(["bash", "-c", f'umask 022; "{self.executable}" log plugin WARN after'],
                           env={**self.env, "BEAM_LOG_MAX": "4000"}, capture_output=True, text=True, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(stat.S_IMODE(self.log.stat().st_mode), 0o600)
        self.assertEqual(len(self.lines()), 1)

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
        out = self.bundle(self.home / "b.txt")
        text = out.read_text()
        for leak in (SECRET, str(self.home), "10.0.0", "fe80", "2001:db8", "lgwebostv", "home.arpa", "a1b2c3",
                     "aa-bb", " den "):
            self.assertNotIn(leak, text)
        if len(user) > 1:
            self.assertNotIn(f" {user} ", text)
        self.assertIn("tv1 at ip1 ipv6-1 ipv6-2 host1 host2 mac the MAC the MAC", text)
        self.assertIn("POST /api/key 200 in 0.01s from ip2", text)
        kept = self.bundle(self.home / "b2.txt", keep_ips=True).read_text()
        self.assertIn("tv1 at 10.0.0.7", kept)

    def test_bundle_keeps_times_and_only_the_webs_own_paths(self):
        self.log.parent.mkdir(parents=True)
        self.log.write_text(
            "2026-12-11T10:00:00.000+0000 cast INFO [1] resumed at 12:30:45 of 1:02:03\n"
            "2026-12-11T10:00:01.000+0000 web WARN [1] GET /Movies/x 404 in 0.01s from 10.0.0.9\n"
            "2026-12-11T10:00:02.000+0000 web INFO [1] POST /api/volume 200 in 0.01s from 10.0.0.9\n")
        text = self.bundle(self.home / "b.txt").read_text()
        self.assertIn("resumed at 12:30:45 of 1:02:03", text)
        self.assertIn("GET a file 404", text)
        self.assertIn("POST /api/volume 200 in 0.01s", text)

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




if __name__ == "__main__":
    unittest.main()
