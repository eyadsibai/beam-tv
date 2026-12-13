"""beam log and beam logs. Part A1 of Go core phase 8 (#103), for part A2; see
beam_harness.py.

The Omarchy plugin and the Mac app write to Beam's log through `beam log <part> <level>
--stdin`, and people read it with `beam logs`; its line format is what doctor and the bundle
read. What is redacted, and how, is the corpus's (tests/redact_corpus.json), which
tests/test_log.py holds every implementation to; here a few of each kind go the whole way.
"""
import os
import pathlib
import re
import subprocess
import sys
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import BeamTestCase  # noqa: E402

LOG_USAGE = "beam: usage: beam log COMPONENT DEBUG|INFO|WARN|ERROR --stdin | MESSAGE...\n"
LOGS_USAGE = ("usage: beam logs [-n N] [-f] [--component NAME] [--level DEBUG|INFO|WARN|ERROR] | "
              "--bundle [FILE] [--keep-ips] | --debug-on | --debug-off | --path\n")
LINE = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+0000 (\S+ \S+) \[\d+\] (.*)$")


def entry(n, part="cast", level="INFO", text=None):
    return f"2026-12-11T10:{n // 60:02}:{n % 60:02}.000+0000 {part} {level} [7] {text or f'line {n}'}\n"


class LogsTestCase(BeamTestCase):
    part = "logs"

    def put(self, *lines, older=None):
        self.home.state.mkdir(parents=True, exist_ok=True)
        self.home.log.write_text("".join(lines))
        if older is not None:
            self.home.log.with_name("beam.log.1").write_text("".join(older))

    def written(self):
        """The log's lines as "<part> <LEVEL> <message>"."""
        out = []
        for line in self.home.ran(self.home.log):
            m = LINE.match(line)
            self.assertTrue(m, line)
            out.append(f"{m.group(1)} {m.group(2)}")
        return out


class Write(LogsTestCase):
    def test_a_line_from_the_bar_or_the_mac_app(self):
        self.ok("log", "plugin", "WARN", "--stdin", input=b"beam vol: exit 1\n")
        self.ok("log", "mac", "INFO", "started", "in", "2", "s")
        self.ok("log", "plugin", "ERROR", "--stdin", input=b"no newline at the end")
        self.ok("log", "plugin", "INFO", "--stdin", input=b"the first line\nand not the second\n")
        self.assertEqual(self.written(), ["plugin WARN beam vol: exit 1", "mac INFO started in 2 s",
                                          "plugin ERROR no newline at the end", "plugin INFO the first line"])
        self.assertEqual(self.home.log.stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.home.state.stat().st_mode & 0o777, 0o700)

    def test_what_is_private_stays_out(self):
        for said, kept in (("no answer for https://example.com/v?token=abc123", "no answer for the link"),
                           ("can't play /home/me/Videos/Film.mkv: no such codec", "can't play …: no such codec"),
                           ("no app called 'Secret Show'", "no app called '…'"),
                           ("TV aa:bb:cc:dd:ee:ff at 192.0.2.20", "TV the MAC at 192.0.2.20"),
                           ("refused with token=abc123 in it", "refused with token=… in it"),
                           (f"the key {'xK9' * 8} isn't known", "the key a key isn't known"),
                           ("word " * 99 + "0123456789", "word " * 99 + "01234…"),      # 500 characters
                           # Only the first 4000 are looked at: this quote has no end there
                           ("'" + "word " * 810 + "' end", ("'" + "word " * 100)[:500] + "…")):
            with self.subTest(said=said):
                self.home.log.unlink(missing_ok=True)
                self.ok("log", "plugin", "WARN", "--stdin", input=said.encode() + b"\n")
                self.assertEqual(self.written(), [f"plugin WARN {kept}"])

    def test_the_same_line_again_is_left_out(self):
        for text in ("the TV went away", "the TV went away", "it's back", "the TV went away"):
            self.ok("log", "plugin", "WARN", text)
        self.assertEqual(self.written(), ["plugin WARN the TV went away", "plugin WARN it's back",
                                          "plugin WARN the TV went away"])

    def test_a_minute_later_the_same_line_is_kept(self):
        for ago, kept in ((40, 1), (80, 2)):
            with self.subTest(seconds_ago=ago):
                at = time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(time.time() - ago))
                self.put(f"{at}.000+0000 plugin WARN [7] the TV went away\n")
                self.ok("log", "plugin", "WARN", "the TV went away")
                self.assertEqual(self.written(), ["plugin WARN the TV went away"] * kept)

    def test_debug_lines_are_kept_only_when_asked_for(self):
        self.ok("log", "plugin", "DEBUG", "one")
        self.assertEqual(self.written(), [])
        self.ok("log", "plugin", "DEBUG", "two", env={"BEAM_DEBUG": "1"})
        self.write("export BEAM_LOG_DEBUG=1  # for a while\n")
        self.ok("log", "plugin", "DEBUG", "three")
        self.ok("log", "plugin", "DEBUG", "four", env={"BEAM_LOG_DEBUG": "0"})   # the environment wins
        self.assertEqual(self.written(), ["plugin DEBUG two", "plugin DEBUG three"])

    def test_whats_refused(self):
        for args in ((), ("plugin",), ("plugin", "WARN"), ("Plugin", "WARN", "x"), ("plugin", "LOUD", "x"),
                     ("plugin", "warn", "x"), ("p" * 25, "WARN", "x"), ("plugin", "WARN", "--stdin", "x")):
            with self.subTest(args=args):
                self.fails("log", *args, err=LOG_USAGE, input=b"y\n")
        self.fails("log", "plugin", "WARN", "--stdin", input=b"", err="beam: nothing came on stdin\n")

    def test_a_full_log_moves_aside_and_one_is_kept(self):
        self.put(entry(1), older=[entry(0)])
        self.ok("log", "plugin", "WARN", "after", env={"BEAM_LOG_MAX": "10"})
        self.assertEqual(self.written(), ["plugin WARN after"])
        self.assertEqual(self.home.log.with_name("beam.log.1").read_text(), entry(1))
        self.assertEqual(sorted(f.name for f in self.home.state.iterdir()), ["beam.log", "beam.log.1"])


class Read(LogsTestCase):
    def test_the_end_of_both_files(self):
        old, new = [entry(n) for n in range(30)], [entry(n) for n in range(30, 70)]
        self.put(*new, older=old)
        every = old + new
        self.ok("logs", out="".join(every[-50:]))
        for args, n in ((("-n", "3"), 3), (("-n3",), 3), (("-n", "500"), 70), (("-n", "0"), 0)):
            with self.subTest(args=args):
                self.ok("logs", *args, out="".join(every[len(every) - n:]))

    def test_one_part_or_from_a_level_up(self):
        a, b, c, d = (entry(1, "cast", "ERROR"), entry(2, "plugin", "WARN"), entry(3, "cast", "INFO"),
                      entry(4, "cast", "DEBUG", "a message that says plugin WARN itself"))
        self.put(a, b, c, d)
        for args, lines in ((("--component", "cast"), (a, c, d)), (("-c", "plugin"), (b,)), (("--component=mpris",), ()),
                            (("--level", "ERROR"), (a,)), (("--level=WARN",), (a, b)), (("-l", "info"), (a, b, c)),
                            (("-l", "warning"), (a, b)), (("--level", "DEBUG"), (a, b, c, d)),
                            (("-c", "cast", "-l", "INFO", "-n", "1"), (c,))):
            with self.subTest(args=args):
                self.ok("logs", *args, out="".join(lines))

    def test_nothing_logged_yet(self):
        self.ok("logs", out=f"nothing logged yet ({self.home.log})\n")
        self.ok("logs", "--path", out=f"{self.home.log}\n")
        self.ok("logs", "--help", out=f"{LOGS_USAGE}the log: {self.home.log} (and beam.log.1, the one before)\n")

    def test_whats_refused(self):
        self.put(entry(1))
        for args in (("-n",), ("-n", "x"), ("-nx",), ("--component", "A b"), ("--component=",), ("--level", "LOUD"),
                     ("--level",), ("--lines", "3"), ("cast",)):
            with self.subTest(args=args):
                self.fails("logs", *args, err=f"beam: {LOGS_USAGE}")

    def test_reading_the_log_adds_nothing_to_it(self):
        self.put(entry(1))
        self.home.beam("logs")
        self.home.beam("logs", "--lines")
        self.home.beam("logs", "--level", "ERROR")
        self.assertEqual(self.home.log.read_text(), entry(1))

    def test_a_config_that_stops_every_other_command_doesnt_stop_it(self):
        self.put(entry(1))
        self.write('BEAM_TV=garage\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_VIDEO_DIRS="unfinished\n')
        self.ok("logs", out=entry(1))
        self.ok("-t", "nobody", "logs", out=entry(1))
        self.ok("log", "plugin", "INFO", "still here")


class Follow(LogsTestCase):
    def follow(self, *args):
        p = subprocess.Popen(self.home.argv("logs", "-f", *args), env=self.home.environ(), cwd=self.home.root,
                             stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                             start_new_session=True)
        harness.reap_on_exit(p)

        def end():
            harness.stop_group(p)
            p.stdout.close()
            p.stderr.close()
        self.addCleanup(end)
        os.set_blocking(p.stdout.fileno(), False)
        return p

    def read_until(self, p, want, timeout=20):
        got, end = b"", time.monotonic() + timeout
        while want not in got and time.monotonic() < end:
            got += p.stdout.read() or b""
            time.sleep(0.05)
        self.assertIn(want, got, "beam logs -f didn't show it")
        return got.decode()

    def append(self, *lines):
        with open(self.home.log, "a") as f:
            f.write("".join(lines))

    def test_new_lines_as_they_come(self):
        self.put(entry(1), entry(2), entry(3))
        p = self.follow("-n", "2")
        self.assertEqual(self.read_until(p, entry(3).encode()), entry(2) + entry(3))
        self.append(entry(4))
        self.assertEqual(self.read_until(p, entry(4).encode()), entry(4))
        # The log moves aside when it's full, and it goes on with the new one
        self.home.log.rename(self.home.log.with_name("beam.log.1"))
        self.append(entry(5))
        self.assertEqual(self.read_until(p, entry(5).encode()), entry(5))
        self.assertIsNone(p.poll())

    def test_one_parts_new_lines_only(self):
        self.put(entry(1, "plugin"), entry(2, "cast"))
        p = self.follow("--component", "plugin")
        self.assertEqual(self.read_until(p, entry(1, "plugin").encode()), entry(1, "plugin"))
        # It says nothing when it's listening, so ours go on until one shows. They're all plugin's
        # but the first of each pair
        shown, n = "", 10
        end = time.monotonic() + 20
        while not shown and time.monotonic() < end:
            self.append(entry(n, "cast"), entry(n + 1, "plugin"))
            n += 2
            time.sleep(0.2)
            shown = (p.stdout.read() or b"").decode()
        self.assertTrue(shown, "beam logs -f didn't show a new line")
        self.assertEqual({line.split(" ")[1] for line in shown.splitlines()}, {"plugin"})

    def test_before_anything_is_logged(self):
        p = self.follow()
        end = time.monotonic() + 20
        while not self.home.log.exists() and time.monotonic() < end:
            time.sleep(0.05)
        self.assertEqual(self.home.log.stat().st_mode & 0o777, 0o600)
        self.append(entry(1))
        self.assertEqual(self.read_until(p, entry(1).encode()), entry(1))


class Debug(LogsTestCase):
    def test_on_and_off_are_kept_in_the_config(self):
        self.write("# mine\nDLNA_PORT=8765\n")
        where = f"(BEAM_LOG_DEBUG in {self.home.config})\n"
        self.ok("logs", "--debug-on", out=f"DEBUG lines are now on {where}")
        self.assertEqual(self.conf(), "# mine\nDLNA_PORT=8765\nBEAM_LOG_DEBUG=1\n")
        self.ok("logs", "--debug-off", out=f"DEBUG lines are now off {where}")
        self.assertEqual(self.conf(), "# mine\nDLNA_PORT=8765\nBEAM_LOG_DEBUG=0\n")

    def test_a_read_only_config_says_where_to_set_it(self):
        real = self.read_only("DLNA_PORT=8765\n")
        for flag, n in (("--debug-on", 1), ("--debug-off", 0)):
            with self.subTest(flag=flag):
                self.fails("logs", flag, err=f"beam: the config is read-only: set BEAM_LOG_DEBUG={n} in "
                                             f"{self.home.config} (or where it comes from) yourself\n")
        self.assertEqual(real.read_text(), "DLNA_PORT=8765\n")
        self.assertFalse(self.home.learned.exists())


class Bundle(LogsTestCase):
    # The head's second line names the system and what made the bundle (Python's version today)
    HEAD = (r"# Beam log bundle, \d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+0000\n"
            r"# (Linux|Darwin) \S+, (Python|Go|Beam) \S+\n"
            r"# Messages redacted again; the home folder is ~; your user name, %s, host names and TV and speaker "
            r"names are replaced%s\.\n")

    def setUp(self):
        super().setUp()
        self.write('BEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_den="lg Receiver"\nBEAM_SONOS_arc=192.0.2.40\n')
        self.put(entry(2, "beam", "ERROR", "living at 192.0.2.20 doesn't answer"),
                 entry(3, "cast", "INFO", f"crashed in {self.home.root}/Videos at 12:30:45"),
                 entry(4, "web", "INFO", "POST /api/key 200 in 0.01s from 192.0.2.9"),
                 entry(5, "cast", "WARN", "receiver, tv.lan and fe80::1c2b; aa:bb:cc:dd:ee:ff"),
                 older=[entry(1, "beam", "INFO", "arc at 192.0.2.40")])

    def test_names_and_addresses_are_replaced(self):
        out = self.home.root / "b.txt"
        out.write_text("what was there")
        out.chmod(0o644)
        self.ok("logs", "--bundle", out, out=f"wrote {out}: look it over, then attach it\n")
        self.assertEqual(out.stat().st_mode & 0o777, 0o600)
        text = out.read_text()
        self.assertRegex(text, r"\A" + self.HEAD % ("IP addresses", ""))
        self.assertEqual("".join(text.splitlines(True)[3:]),
                         entry(1, "beam", "INFO", "speaker1 at ip1")
                         + entry(2, "beam", "ERROR", "tv1 at ip2 doesn't answer")
                         + entry(3, "cast", "INFO", "crashed in a file at 12:30:45")
                         + entry(4, "web", "INFO", "POST /api/key 200 in 0.01s from ip3")
                         + entry(5, "cast", "WARN", "tvhost1, host1 and ipv6-1; the MAC"))

    def test_keeping_the_addresses(self):
        out = self.home.root / "b.txt"
        self.ok("logs", "--bundle", out, "--keep-ips", out=re.compile(r"^wrote .*\n$"))
        text = out.read_text()
        self.assertRegex(text, r"\A" + self.HEAD % ("IPv6 addresses", r" \(IPv4 addresses kept: --keep-ips\)"))
        self.assertIn("] tv1 at 192.0.2.20 doesn't answer\n", text)
        self.assertIn("] tvhost1, host1 and ipv6-1; the MAC\n", text)

    def test_without_a_name_it_goes_home(self):
        p = self.ok("logs", "--bundle", out=re.compile(r"^wrote .*/beam-log-\d{8}-\d{6}\.txt: look it over, then attach it\n$"))
        (made,) = self.home.root.glob("beam-log-*.txt")
        self.assertIn(f"wrote {made}:", p.stdout.decode())

    def test_whats_refused(self):
        log, older = self.home.log.read_text(), self.home.log.with_name("beam.log.1")
        before = older.read_text()
        for where, why in ((self.home.root, f"{self.home.root} is a folder; give a file name"),
                           ("/missing/dir/x", "no folder /missing/dir to write the bundle in"),
                           *((f, f"{f} is Beam's own log; give another file for the bundle")
                             for f in (self.home.log, older))):
            with self.subTest(where=where):
                self.fails("logs", "--bundle", where, code=2, err=f"beam: {why}\n")
        self.assertTrue(self.home.log.read_text().startswith(log))
        self.assertEqual(older.read_text(), before)

    def test_a_tilde_the_shell_left_and_settings_from_before_beam(self):
        # It reads the settings for their names, and is no reason to bring old ones over
        old = self.home.config.parent.parent / "media" / "config"
        old.parent.mkdir()
        old.write_text("MEDIA_SONOS=192.0.2.40\n")
        made = self.home.root / "b.txt"
        self.ok("logs", "--bundle", "~/b.txt", out=f"wrote {made}: look it over, then attach it\n")
        self.assertTrue(made.is_file())
        self.assertFalse(self.home.learned.exists())

    def test_your_name_and_names_in_other_words(self):
        # A name is replaced where it's a word of its own: "den" in "identity" tells nobody anything
        self.put(entry(1, "cast", "INFO", "pat and patio"), entry(2, "cast", "INFO", "den, identity, garden and den-2"),
                 entry(3, "cast", "INFO", "Den in arc's search"), "Traceback: https://example.com/v\n")
        out = self.home.root / "b.txt"
        self.ok("logs", "--bundle", out, env={"LOGNAME": "pat", "USER": "pat"}, out=re.compile(r"^wrote .*\n$"))
        self.assertEqual("".join(out.read_text().splitlines(True)[4:]),   # past the head and beam.log.1's line
                         entry(1, "cast", "INFO", "user and patio") + entry(2, "cast", "INFO", "tv2, identity, garden and den-2")
                         + entry(3, "cast", "INFO", "Den in speaker1's search") + "Traceback: the link\n")


class HandedBack(LogsTestCase):
    """Until beam-core has them, the bash beam does these, beam-core beside it or not."""

    hands_back = True

    def test_the_bash_beam_does_them(self):
        self.put(entry(1), entry(2, "plugin", "ERROR"))
        for args in (("logs",), ("logs", "-n", "1"), ("logs", "--level", "ERROR"), ("logs", "--path"),
                     ("logs", "--lines"), ("log", "plugin", "LOUD", "x"), ("log", "plugin", "INFO", "hello")):
            with self.subTest(args=args):
                self.same_both_ways(*args)


if __name__ == "__main__":
    unittest.main()
