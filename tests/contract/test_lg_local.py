"""An LG TV's commands (beam tv), part 3: the commands that don't hold an SSAP connection.
Help and usage, host, YouTube links and search, cast, and Developer Mode. See test_lg.py for
how these run.

Not covered, because they leave this computer: playing a YouTube video (DIAL on the TV's
port 36866, then YouTube's lounge servers). Developer Mode's check and renewal at
developer.lge.com go to a dead proxy here ("couldn't reach"), or, with LGTV_DEVMODE_URL, to
the simulator's stand-in for LG's server. `devmode
fetch` reads the token over ssh from the TV's Developer Mode, which the simulator doesn't
run: its setup errors are pinned, and the ssh it runs is a stub that notes its options.
"""
import json
import os
import re
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import lg_harness as lg  # noqa: E402

# Every command the Python lgtv's help named: beam tv's help names each
COMMANDS = ("app apps cast close devmode foreground gridtype host input key mute notify on open pair peek pipe "
            "play remote screen shot status type vol youtube ytsearch").split()
VIDEO = "dQw4w9WgXcQ"
NO_TOKEN = (b"lgtv: no Developer Mode token saved; run `beam tv devmode fetch` (after adding the TV in "
            b"`beam tv devmode gui`) or `beam tv devmode set <token>`\n")
UNREACHABLE_LG = re.compile(rb"lgtv: couldn't reach developer\.lge\.com \(.+\)\n\Z")


class Help(lg.LGTestCase):
    def test_help(self):
        for args in ((), ("--help",), ("-h",), ("help",)):
            with self.subTest(args=args):
                p = self.lgtv(*args)
                self.assertEqual((p.returncode, p.stderr), (0, b""))
                self.assertTrue(p.stdout.startswith(b"beam tv "), p.stdout[:80])
                for cmd in COMMANDS:
                    self.assertIn(b"  beam tv " + cmd.encode(), p.stdout, cmd)

    def test_unknown_command(self):
        self.fails("frob", err=b"lgtv: unknown command 'frob'; " + lg.SEE_HELP + b"\n")
        self.fails("--json", err=b"lgtv: unknown command '--json'; " + lg.SEE_HELP + b"\n")

    def test_host(self):
        self.ok("host", out=f"{self.sim.host}\n".encode())
        self.ok("host", out=b"127.0.0.9\n", env={"LGTV_HOST": "127.0.0.9"})

    def test_host_of_a_tv_that_is_off_is_its_saved_address(self):
        self.sim.set(power="off")
        self.ok("host", out=f"{self.sim.host}\n".encode())


class YouTube(lg.LGTestCase):
    def test_usage(self):
        for cmd in ("youtube", "yt"):
            with self.subTest(cmd=cmd):
                usage = b"lgtv: usage: beam tv youtube <url|id> | --stdin\n"
                self.fails(cmd, err=usage)
                self.fails(cmd, VIDEO, VIDEO, err=usage)
                self.fails(cmd, "--stdin", VIDEO, err=usage, input=b"")

    def test_not_a_youtube_link(self):
        # Never echoed: a pasted link may carry a token
        err = b"lgtv: can't find a YouTube video id in the link\n"
        self.fails("youtube", "https://example.com/secret?token=abc", err=err)
        self.fails("youtube", "--stdin", err=err, input=b"https://example.com/secret?token=abc\n")
        self.fails("youtube", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"")

    def test_the_tv_off(self):
        # With no MAC saved there's no waking it
        self.sim.set(power="off")
        for args, stdin in (((f"https://youtu.be/{VIDEO}",), None), ((VIDEO,), None),
                            (("--stdin",), f"https://www.youtube.com/watch?v={VIDEO}&t=1\n".encode())):
            with self.subTest(args=args):
                self.fails("youtube", *args, err=b"lgtv: the TV doesn't answer; is it on?\n", input=stdin)

    def test_search(self):
        seen = self.home.root / "yt-dlp.json"
        ytdlp = lg.stub(self.home.bin / "yt-dlp", f"""
import json, sys
json.dump({{"argv": sys.argv[1:], "stdin": sys.stdin.read()}}, open({str(seen)!r}, "w"))
print(json.dumps({{"entries": [
    {{"id": "aaaaaaaaaaa", "title": "Cats", "channel": "Chan", "duration": 61, "live_status": "not_live",
      "view_count": 10}},
    {{"id": "bbbbbbbbbbb", "title": "Café live", "channel": None, "duration": None, "live_status": "is_live"}},
    {{"title": "no id"}}]}}))
""")
        self.addCleanup(ytdlp.unlink)
        out = ('{"id": "aaaaaaaaaaa", "title": "Cats", "channel": "Chan", "duration": 61, "live": false, "views": 10}\n'
               '{"id": "bbbbbbbbbbb", "title": "Café live", "channel": "", "duration": null, "live": true, '
               '"views": null}\n').encode()
        self.ok("ytsearch", "cats", "and   dogs", out=out)
        # The search goes to yt-dlp on stdin, never on its command line
        self.assertEqual(json.loads(seen.read_text()),
                         {"argv": ["--flat-playlist", "-J", "--no-warnings", "--config-locations", "-"],
                          "stdin": "'ytsearch15:cats and dogs'\n"})
        self.ok("ytsearch", "--stdin", out=out, input=b"cats #shorts\n")
        self.assertEqual(json.loads(seen.read_text())["stdin"], "'ytsearch15:cats #shorts'\n")

    def test_search_failing(self):
        ytdlp = lg.stub(self.home.bin / "yt-dlp", """
import sys
sys.stdin.read()
print("WARNING: something", file=sys.stderr)
print("ERROR: no results for cats at https://www.youtube.com/results?q=cats", file=sys.stderr)
sys.exit(1)
""")
        self.addCleanup(ytdlp.unlink)
        self.fails("ytsearch", "cats", err=b"lgtv: ERROR: no results for the search at the link\n")

    def test_search_failing_leaves_none_of_a_link_or_the_search(self):
        # the search inside a link (the whole link goes), and a link inside the search (its words go)
        ytdlp = lg.stub(self.home.bin / "yt-dlp", """
import sys
sys.stdin.read()
print("ERROR: no results for Cats https://example.test/?t=SeCrEt9 at "
      "https://www.youtube.com/results?search_query=cats&sp=SeCrEt9", file=sys.stderr)
sys.exit(1)
""")
        self.addCleanup(ytdlp.unlink)
        self.fails("ytsearch", "cats https://example.test/?t=SeCrEt9",
                   err=b"lgtv: ERROR: no results for the search at the link\n")
        self.fails("ytsearch", "cats", err=b"lgtv: ERROR: no results for the search the link at the link\n")
        # a search that is a link's scheme, and one of a single letter
        self.fails("ytsearch", "https", err=b"lgtv: ERROR: no results for Cats the link at the link\n")
        self.fails("ytsearch", "a", err=b"lgtv: ERROR: no results for Cats the link at the link\n")

    def test_search_needs_yt_dlp(self):
        p = self.lgtv("ytsearch", "cats")
        self.assertEqual((p.returncode, p.stdout), (1, b""))
        self.assertRegex(p.stderr, rb"\Algtv: YouTube search needs yt-dlp \([^\n]+yt-dlp[^\n]*\)\n\Z")

    def test_search_usage(self):
        self.fails("ytsearch", err=b"lgtv: usage: beam tv ytsearch [--on-tv] <query> | --stdin\n")
        self.fails("ytsearch", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"\n")


class Cast(lg.LGTestCase):
    def test_cast_hands_the_videos_to_cast(self):
        cast = lg.stub(self.home.bin / "cast", "import sys; print(sys.argv[1:]); sys.exit(3)\n")
        self.addCleanup(cast.unlink)
        p = self.lgtv("cast", "a.mp4", "https://example.com/b.mkv")
        self.assertEqual((p.returncode, p.stdout, p.stderr), (3, b"['play', 'a.mp4', 'https://example.com/b.mkv']\n", b""))

    def test_cast_usage(self):
        self.fails("cast", err=b"lgtv: usage: beam tv cast <file|dir|url>...   (see: cast --help)\n")

    def test_cast_missing(self):
        self.fails("cast", "a.mp4", err=b"lgtv: can't run cast, Beam's player (No such file or directory); "
                                        b"is Beam installed? (see: beam doctor)\n")


class DevMode(lg.LGTestCase):
    TOKEN = "abcdEFGH1234_-"

    @property
    def token_file(self):
        return self.home.config.parent / "keys" / "living.lg-devmode-token"

    def setUp(self):
        super().setUp()
        self.token_file.unlink(missing_ok=True)

    def test_no_token(self):
        for args in ((), ("renew",), ("status",)):
            with self.subTest(args=args):
                self.fails("devmode", *args, err=NO_TOKEN)

    def test_quiet_without_a_token(self):
        # The weekly timer runs renew --quiet: with no token set up, nothing to say
        self.ok("devmode", "--quiet")
        self.ok("devmode", "renew", "--quiet")

    def test_set_saves_the_token_then_renews(self):
        p = self.lgtv("devmode", "set", self.TOKEN)
        self.assertEqual((p.returncode, p.stdout), (1, b""))
        self.assertRegex(p.stderr, UNREACHABLE_LG)
        self.assertEqual(self.token_file.read_text(), self.TOKEN + "\n")
        self.assertEqual(self.token_file.stat().st_mode & 0o777, 0o600)
        p = self.lgtv("devmode", "status")   # the saved token is used
        self.assertEqual((p.returncode, p.stdout), (1, b""))
        self.assertRegex(p.stderr, UNREACHABLE_LG)

    def test_token_from_the_environment(self):
        p = self.lgtv("devmode", "status", env={"LGTV_DEVMODE_TOKEN": self.TOKEN})
        self.assertEqual((p.returncode, p.stdout), (1, b""))
        self.assertRegex(p.stderr, UNREACHABLE_LG)

    def test_lgtv_devmode_url_points_at_a_stand_in(self):
        # The simulator stands in for developer.lge.com: status only checks, renew resets then checks
        url = {"LGTV_DEVMODE_URL": f"http://{self.sim.host}:1817"}
        self.sim.set(devmode_token=self.TOKEN)
        self.ok("devmode", "status", env={**url, "LGTV_DEVMODE_TOKEN": self.TOKEN},
                out=b"Developer Mode session: 512:00:00 remaining\n")
        self.assertEqual(self.sim.state()["devmode"], {"checks": 1, "resets": 0})
        self.ok("devmode", "renew", env={**url, "LGTV_DEVMODE_TOKEN": self.TOKEN},
                out=b"Developer Mode session renewed (512:00:00 remaining)\n")
        self.assertEqual(self.sim.state()["devmode"], {"checks": 2, "resets": 1})
        self.fails("devmode", "status", env={**url, "LGTV_DEVMODE_TOKEN": "otherToken123"},
                   err=b"lgtv: LG refused the Developer Mode token (Invalid session token)\n")

    def test_bad_tokens(self):
        for tok in ("short", "has space in it", "semi;colon;s"):
            with self.subTest(tok=tok):
                self.fails("devmode", "set", tok, err=b"lgtv: that doesn't look like an LG Developer Mode sessionToken\n")
        self.fails("devmode", "set", err=b"lgtv: usage: beam tv devmode set <sessionToken>\n")
        self.fails("devmode", "set", "a" * 10, "b" * 10, err=b"lgtv: usage: beam tv devmode set <sessionToken>\n")
        self.assertFalse(self.token_file.exists())

    def test_usage(self):
        self.fails("devmode", "frob", err=b"lgtv: usage: beam tv devmode [renew [--quiet] | status | fetch | set <token> | gui]\n")

    def test_gui_needs_webos_dev_manager(self):
        self.fails("devmode", "gui", err=b"lgtv: webos-dev-manager isn't installed. Download and open the app "
                   b"from https://github.com/webosbrew/dev-manager-desktop/releases/latest. "
                   b"To launch it with Beam, put webos-dev-manager or dev-manager-desktop on your PATH\n")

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
        key = self.home.root / ".ssh" / "tv_key"
        self.fails("devmode", "fetch", err=f"lgtv: SSH key {key} not found\n".encode())

    def test_fetch_reads_the_token_over_ssh_that_older_openssh_takes(self):
        # webOS's Dropbear wants legacy ssh-rsa; OpenSSH 8.x refuses options it doesn't know,
        # so IgnoreUnknown must name them, and come before them
        nova = self.home.root / ".webos" / "ose" / "novacom-devices.json"
        self.addCleanup(lambda: nova.unlink(missing_ok=True))
        nova.parent.mkdir(parents=True, exist_ok=True)
        key = self.home.root / "tv_key"
        key.write_text("KEY")
        nova.write_text(json.dumps([{"name": "tv", "host": self.sim.host, "privateKey": {"openSsh": str(key)}}]))
        argv = self.home.root / "ssh-argv"
        ssh = lg.stub(self.home.bin / "ssh", f"import json, sys\nopen({str(argv)!r}, 'w').write(json.dumps(sys.argv[1:]))\n"
                                             f"print({self.TOKEN!r})\n")
        self.addCleanup(ssh.unlink)
        p = self.lgtv("devmode", "fetch")
        self.assertEqual(self.token_file.read_text(), self.TOKEN + "\n", p.stderr)
        self.assertRegex(p.stderr, UNREACHABLE_LG)   # then it renews, at developer.lge.com: a dead proxy here
        args = json.loads(argv.read_text())
        opts = [args[i + 1] for i, a in enumerate(args) if a == "-o"]
        ignore = next(i for i, o in enumerate(opts) if o.startswith("IgnoreUnknown="))
        for name in ("RequiredRSASize", "PubkeyAcceptedAlgorithms", "PubkeyAcceptedKeyTypes"):
            self.assertIn(name, opts[ignore].split("=", 1)[1].split(","))
            self.assertGreater(next(i for i, o in enumerate(opts) if o.startswith(name + "=")), ignore)
        self.assertIn("PubkeyAcceptedKeyTypes=+ssh-rsa", opts)
        self.assertEqual(args[-2:], [f"prisoner@{self.sim.host}", "cat /var/luna/preferences/devmode_enabled"])


if __name__ == "__main__":
    unittest.main()
