"""beam library: Jellyfin and Plex set up, listed, searched and removed, against a server of
each kind on 127.0.0.1 (library_stub.py). Part B2 of Go core phase 8 (#103); see
beam_harness.py.

What playing an item needs (cast asks library.py for it) isn't a command's output: that is
the corpus's (tests/library_corpus.json), which tests/test_library.py holds library.py to.

After each test the token, the password, the titles and the searches are looked for where
they mustn't be: the token and the password in anything beam printed or saved (but the
token's own file), all four in Beam's log.
"""
import hashlib
import json
import os
import pathlib
import re
import signal
import socket
import sys
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
import library_stub as stub  # noqa: E402
from beam_harness import BeamTestCase  # noqa: E402

NONE_SET_UP = "beam: no library set up; add one: beam library add jellyfin|plex URL\n"
ADD_USAGE = "beam: usage: beam library add jellyfin|plex URL [--name NAME] [--user USER] [--api-key]\n"
SEARCH_USAGE = "beam: usage: beam library search [--json] [--library NAME] [--] QUERY | --stdin\n"
PLEX_ASKS = "Plex token (Plex Web: a video's ... menu, Get Info, View XML; the X-Plex-Token= part of the address).\n"
KEY_ASKS = "A Jellyfin API key (Dashboard, API Keys, +).\n"
SIGN_IN = f"{stub.USER}\n{stub.PASSWORD}\n".encode()
PASTE = f"{stub.TOKEN}\n".encode()
PRIVATE = ("Arrival", "Severance", "Dune", "The Bear", "Chapter", "zanzibar")   # titles, and a search


class LibraryTestCase(BeamTestCase):
    part = "library"

    def setUp(self):
        super().setUp()
        self.shown = []
        self.jf, self.px = stub.Jellyfin(), stub.Plex()
        for s in (self.jf, self.px):
            self.addCleanup(s.close)
        self.secrets = [stub.TOKEN, stub.PASSWORD]
        self.keys = self.home.keys / "library"
        self.positions = self.home.root / "state" / "cast" / "positions.json"
        run = self.home.beam

        def beam(*args, **kw):
            p = run(*args, **kw)
            self.shown.append(p.stdout.decode() + p.stderr.decode())
            return p
        self.home.beam = beam
        self.addCleanup(self.nothing_leaked)   # before the home goes

    def nothing_leaked(self):
        for text in self.shown:
            for secret in self.secrets:
                self.assertNotIn(secret, text, "printed")
        for path in self.home.root.rglob("*"):
            if path.is_symlink() or not path.is_file() or path.parent == self.keys:
                continue
            text = path.read_bytes().decode(errors="replace")
            for secret in self.secrets:
                self.assertNotIn(secret, text, f"saved in {path}")
            if path.name.startswith("beam.log"):
                for word in PRIVATE:
                    self.assertNotIn(word, text, "in the log")
        for path in self.keys.glob("*"):
            self.assertNotIn(stub.PASSWORD, path.read_text())

    def add(self, *which):
        """The libraries jf (a password sign-in) and px, or the ones named."""
        if "jf" in (which or ("jf",)):
            self.ok("library", "add", "jellyfin", self.jf.url, "--name", "jf", input=SIGN_IN, out=re.compile("^added"))
        if "px" in (which or ("px",)):
            self.ok("library", "add", "plex", self.px.url, "--name", "px", input=PASTE, out=re.compile("^added"),
                    err=PLEX_ASKS)

    def put(self, *which, token=stub.TOKEN):
        """The same two as add() leaves them, written rather than asked for."""
        lines = {"jf": f"BEAM_LIBRARY_jf='jellyfin {self.jf.url} user=u1 server=jf-1'\n",
                 "px": f"BEAM_LIBRARY_px='plex {self.px.url} server=px-1'\n"}
        self.write("".join(lines[n] for n in which or lines))
        self.keys.mkdir(parents=True, mode=0o700, exist_ok=True)
        for n in which or lines:
            url = {"jf": self.jf, "px": self.px}[n].url
            (self.keys / f"{n}.token").write_text(json.dumps({"url": url, "token": token}) + "\n")

    def rows(self, *args, err="", **kw):
        return json.loads(self.ok("library", *args, "--json", out=re.compile(r"^\[.*\]\n$"), err=err, **kw).stdout)

    def ids(self, *args, **kw):
        return [r["id"] for r in self.rows(*args, **kw)]

    def saved_token(self, name):
        return json.loads((self.keys / f"{name}.token").read_text())

    def log(self):
        return self.home.log.read_text()


class Add(LibraryTestCase):
    def test_jellyfin_with_a_password(self):
        self.ok("library", "add", "jellyfin", self.jf.url, input=SIGN_IN,
                out=f"added Home as the library jellyfin (saved in {self.home.config}); try: beam library recent\n")
        self.assertEqual(self.conf(), f"BEAM_LIBRARY_jellyfin='jellyfin {self.jf.url} user=u1 server=jf-1'\n")
        f = self.keys / "jellyfin.token"
        # session: Beam made this token, so removing the library may end it
        self.assertEqual(f.read_text(), json.dumps({"url": self.jf.url, "token": stub.TOKEN, "session": True}) + "\n")
        self.assertEqual((f.stat().st_mode & 0o777, f.parent.stat().st_mode & 0o777), (0o600, 0o700))
        sign_in, check = self.jf.asked
        self.assertEqual((sign_in.method, sign_in.address), ("POST", "/Users/AuthenticateByName"))
        self.assertEqual(json.loads(sign_in.body), {"Username": stub.USER, "Pw": stub.PASSWORD})
        self.assertEqual(sign_in.headers["content-type"], "application/json")
        # How the server lists Beam among its devices: the same id from every version of Beam
        device = hashlib.sha256(f"beam\0{socket.gethostname()}".encode()).hexdigest()[:32]
        who = f'MediaBrowser Client="Beam", Device="Beam", DeviceId="{device}", Version="1"'
        self.assertEqual(sign_in.headers["authorization"], who)
        self.assertEqual((check.method, check.address), ("GET", "/System/Info"))
        self.assertEqual(check.headers["authorization"], f'{who}, Token="{stub.TOKEN}"')
        self.assertEqual(check.headers["accept"], "application/json")
        self.assertRegex(self.log(), r"(?m) beam INFO \[\d+\] library add: exit 0 in ")

    def test_a_password_is_sent_as_typed(self):
        # With its spaces; a user's name and a token lose the ones around them
        self.fails("library", "add", "jellyfin", self.jf.url, input=f"  {stub.USER}  \n  {stub.PASSWORD} \r\n".encode(),
                   err=f"beam: {self.jf.url} refused Beam's sign-in (HTTP 401); "
                       "set the library up again: beam library add ...\n")
        self.assertEqual(json.loads(self.jf.asked[0].body), {"Username": stub.USER, "Pw": f"  {stub.PASSWORD} "})
        self.ok("library", "add", "plex", self.px.url, input=f"  {stub.TOKEN} \n".encode(), err=PLEX_ASKS,
                out=re.compile("^added Plexy as the library plex "))
        self.assertEqual(self.saved_token("plex"), {"url": self.px.url, "token": stub.TOKEN})

    def test_jellyfin_with_the_user_given(self):
        self.ok("library", "add", "jellyfin", self.jf.url + "/", "--user", stub.USER, "--name", "films",
                input=f"{stub.PASSWORD}\n".encode(),
                out=f"added Home as the library films (saved in {self.home.config}); try: beam library recent\n")
        self.assertEqual(self.conf(), f"BEAM_LIBRARY_films='jellyfin {self.jf.url} user=u1 server=jf-1'\n")

    def test_jellyfin_with_an_api_key(self):
        self.ok("library", "add", "jellyfin", self.jf.url, "--api-key", input=PASTE, err=KEY_ASKS,
                out=re.compile("^added Home as the library jellyfin "))
        self.assertEqual(self.conf(), f"BEAM_LIBRARY_jellyfin='jellyfin {self.jf.url} server=jf-1'\n")
        self.assertEqual(self.saved_token("jellyfin"), {"url": self.jf.url, "token": stub.TOKEN})   # the user's own
        self.assertEqual(self.jf.paths(), ["/System/Info"])
        # for one user of the server, whatever the case of its name
        self.ok("library", "add", "jellyfin", self.jf.url, "--api-key", "--user", "ALICE", input=PASTE, err=KEY_ASKS,
                out=re.compile("^added"))
        self.assertEqual(self.conf(), f"BEAM_LIBRARY_jellyfin='jellyfin {self.jf.url} user=u1 server=jf-1'\n")
        self.fails("library", "add", "jellyfin", self.jf.url, "--api-key", "--user", "carol", input=PASTE,
                   err=KEY_ASKS + "beam: no user called 'carol' on that server\n")

    def test_plex(self):
        self.ok("library", "add", "plex", self.px.url + "/", input=PASTE, err=PLEX_ASKS,
                out=f"added Plexy as the library plex (saved in {self.home.config}); try: beam library recent\n")
        self.assertEqual(self.conf(), f"BEAM_LIBRARY_plex='plex {self.px.url} server=px-1'\n")
        self.assertEqual([a.address for a in self.px.asked], ["/", "/library/sections"])   # the token reaches both
        device = hashlib.sha256(f"beam\0{socket.gethostname()}".encode()).hexdigest()[:32]
        got = self.px.asked[0].headers
        self.assertEqual({k: v for k, v in got.items() if k.startswith("x-plex")},
                         {"x-plex-token": stub.TOKEN, "x-plex-client-identifier": device, "x-plex-product": "Beam",
                          "x-plex-version": "1"})

    def test_a_server_under_a_path_with_no_name_or_id(self):
        self.jf.name = self.jf.id = None
        self.jf.say("/jelly/System/Info", reply={})
        self.jf.say("/jelly/Users/AuthenticateByName", reply={"AccessToken": stub.TOKEN})
        real = self.jf.answer
        self.jf.answer = lambda a: (200, {}) if a.path.startswith("/jelly/") else real(a)
        self.ok("library", "add", "jellyfin", self.jf.url + "/jelly/", input=SIGN_IN,
                out=re.compile("^added Jellyfin as the library jellyfin "))
        self.assertEqual(self.conf(), f"BEAM_LIBRARY_jellyfin='jellyfin {self.jf.url}/jelly'\n")

    def test_what_the_server_refuses_saves_nothing(self):
        refused = " refused Beam's sign-in (HTTP {}); set the library up again: beam library add ...\n"
        for args, typed, asks, code in ((("jellyfin", self.jf.url), b"alice\nnope\n", "", 401),
                                        (("jellyfin", self.jf.url, "--api-key"), b"nope\n", KEY_ASKS, 401),
                                        (("plex", self.px.url), b"nope\n", PLEX_ASKS, 401)):
            with self.subTest(args=args):
                self.fails("library", "add", *args, input=typed, err=f"{asks}beam: {args[1]}{refused.format(code)}")
        self.px.say("/library/sections", 403)   # a token for the server, but not for its libraries
        self.fails("library", "add", "plex", self.px.url, input=PASTE,
                   err=f"{PLEX_ASKS}beam: {self.px.url}{refused.format(403)}")
        self.jf.say("/Users/AuthenticateByName", reply={"User": {"Id": "u1"}})
        self.fails("library", "add", "jellyfin", self.jf.url, input=SIGN_IN,
                   err="beam: the server didn't hand out a token\n")
        self.assertFalse(self.home.config.exists())
        self.assertFalse(self.keys.exists())

    def test_a_redirected_sign_in_isnt_sent_on(self):
        # 307 and 308 ask for the same request again, the password in it, wherever the server says
        other = stub.Jellyfin()
        self.addCleanup(other.close)
        signin = "/Users/AuthenticateByName"
        for code in (307, 308):
            for to in (other.url + signin, "/elsewhere"):
                with self.subTest(code=code, to=to):
                    self.jf.asked.clear()
                    self.jf.say(signin, redirect=to, code=code)
                    self.fails("library", "add", "jellyfin", self.jf.url, input=SIGN_IN,
                               err=f"beam: {self.jf.url} answered HTTP {code}\n")
                    self.assertEqual((self.jf.paths(), other.asked), ([signin], []))
        self.assertFalse(self.keys.exists())

    def test_nothing_typed(self):
        for args, typed, err in ((("jellyfin", self.jf.url), b"", "beam: no user given\n"),
                                 (("jellyfin", self.jf.url), b"  \npw\n", "beam: no user given\n"),
                                 (("jellyfin", self.jf.url, "--api-key"), b"\n", f"{KEY_ASKS}beam: no API key given\n"),
                                 (("plex", self.px.url), b"", f"{PLEX_ASKS}beam: no token given\n")):
            with self.subTest(args=args, typed=typed):
                self.fails("library", "add", *args, input=typed, err=err)
        self.assertEqual(self.jf.asked + self.px.asked, [])

    def test_whats_refused_before_anything_is_asked(self):
        url = self.px.url
        for args, err in (((), ADD_USAGE), (("plex",), ADD_USAGE), (("emby", url), ADD_USAGE),
                          (("plex", "ftp://h"), "beam: not a server address: 'ftp://h' (like http://192.168.1.10:8096)\n"),
                          (("plex", "myserver"), "beam: not a server address: 'myserver' (like http://192.168.1.10:8096)\n"),
                          (("plex", "http://"), "beam: not a server address: 'http://' (like http://192.168.1.10:8096)\n"),
                          (("plex", "http://["), "beam: not a server address (like http://192.168.1.10:8096)\n"),
                          (("plex", "http://h:99999"), "beam: not a server address: 'http://h:99999'\n"),
                          (("plex", "http://h:x"), "beam: not a server address: 'http://h:x'\n"),
                          (("plex", "http://me:pw@h"),
                           "beam: give the server's address alone, without a user, password or ?query\n"),
                          (("plex", "http://h/?X-Plex-Token=1"),
                           "beam: give the server's address alone, without a user, password or ?query\n"),
                          (("plex", "http://h/#x"),
                           "beam: give the server's address alone, without a user, password or ?query\n"),
                          (("plex", url, "--api-key"), "beam: unknown option '--api-key' (beam library --help)\n"),
                          (("plex", url, "--name"), "beam: unknown option '--name' (beam library --help)\n"),
                          (("plex", url, "more"), "beam: unknown option 'more' (beam library --help)\n"),
                          (("plex", url, "--name", "My Films"),
                           "beam: a library's name is lowercase letters, digits and _, not 'My Films'\n"),
                          (("plex", url, "--name", ""),
                           "beam: a library's name is lowercase letters, digits and _, not ''\n")):
            with self.subTest(args=args):
                self.fails("library", "add", *args, input=PASTE, err=err)
        self.assertEqual(self.px.asked, [])
        self.assertFalse(self.home.config.exists())

    def test_again_for_the_same_server_keeps_its_places(self):
        self.put("px")
        self.positions.parent.mkdir(parents=True)
        mine, other = {"library:px:32": {"pos": 900, "dur": 1800}}, {"/v/a.mkv": {"pos": 60, "dur": 0},
                                                                     "library:pxx:1": {"pos": 60, "dur": 0}}
        self.positions.write_text(json.dumps(mine | other))
        self.add("px")
        self.assertEqual(json.loads(self.positions.read_text()), mine | other)
        # One set up before Beam knew servers' ids is the same one at the same address
        self.write(f"BEAM_LIBRARY_px='plex {self.px.url}'\n")
        self.add("px")
        self.assertEqual(json.loads(self.positions.read_text()), mine | other)
        # Another server under that name: its ids mean other videos
        self.px.id = "px-2"
        self.add("px")
        self.assertEqual(json.loads(self.positions.read_text()), other)
        self.assertEqual(self.positions.stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.conf(), f"BEAM_LIBRARY_px='plex {self.px.url} server=px-2'\n")

    def test_a_read_only_config_that_sets_it(self):
        line = f"BEAM_LIBRARY_px='plex {self.px.url} server=px-1'\n"
        self.read_only(line)
        err = (f"beam: your config ({self.home.config}) is read-only (e.g. managed by home-manager) and sets this; "
               "edit it there\n")
        self.fails("library", "add", "plex", self.px.url, "--name", "px", input=PASTE, err=err)
        self.fails("library", "remove", "px", err=err)
        self.assertEqual(self.px.asked, [])
        # Another one goes to the learned file, and can go again
        self.ok("library", "add", "plex", self.px.url, "--name", "two", input=PASTE, err=PLEX_ASKS,
                out=f"added Plexy as the library two (saved in {self.home.learned}); try: beam library recent\n")
        self.assertEqual(self.home.learned.read_text(), f"BEAM_LIBRARY_two='plex {self.px.url} server=px-1'\n")
        self.ok("library", "remove", "two", out="removed the library two\n")
        self.assertEqual(self.home.learned.read_text().strip(), "")
        self.assertEqual(self.conf(), line)

    def test_a_config_that_cant_be_saved_leaves_the_library_as_it_was(self):
        self.put("px", token="the-old-one")
        before = (self.keys / "px.token").read_text()
        self.home.config.unlink()
        self.home.config.mkdir()   # a folder where the config should be
        # Beam's own error names the file; what comes after it is the system's
        for name in ("px", "new"):
            p = self.home.beam("library", "add", "plex", self.px.url, "--name", name, input=PASTE)
            self.assertEqual((p.returncode != 0, p.stdout), (True, b""), p.stderr)
        self.assertEqual((self.keys / "px.token").read_text(), before)
        self.assertFalse((self.keys / "new.token").exists())


class OnATerminal(LibraryTestCase):
    """add asks on the terminal, and what is secret isn't shown."""

    def run_on_terminal(self, *args):
        t = harness.Terminal(self, self.home.argv("library", "add", *args), self.home.environ({"TERM": "xterm"}),
                             self.home.root)
        self.addCleanup(lambda: self.shown.append(bytes(t.out).decode(errors="replace")))
        return t

    def test_the_user_and_the_password(self):
        t = self.run_on_terminal("jellyfin", self.jf.url)
        t.wait_for(b"Jellyfin user: ")
        t.write(f"{stub.USER}\n".encode())
        t.wait_for(f"Password for {stub.USER}: ".encode())
        t.write(f"{stub.PASSWORD}\n".encode())
        self.assertEqual(t.wait(), 0, bytes(t.out))
        self.assertIn(b"added Home as the library jellyfin", t.out)
        self.assertTrue(t.restored())
        self.assertEqual(self.saved_token("jellyfin")["token"], stub.TOKEN)

    def test_a_token(self):
        t = self.run_on_terminal("plex", self.px.url)
        t.wait_for(b"Plex token: ")
        t.write(PASTE)
        self.assertEqual(t.wait(), 0, bytes(t.out))
        self.assertTrue(t.restored())

    def test_the_end_of_input_cancels(self):
        for asks in (b"Jellyfin user: ", b"API key: "):
            with self.subTest(asks=asks):
                t = self.run_on_terminal("jellyfin", self.jf.url, *(["--api-key"] if b"key" in asks else []))
                t.wait_for(asks)
                t.write(b"\x04")
                self.assertEqual(t.wait(), 1)
                self.assertIn(b"beam: cancelled", t.out)
                self.assertTrue(t.restored())
        self.assertEqual(self.jf.asked, [])

    def test_ctrl_c_puts_the_terminal_back(self):
        t = self.run_on_terminal("plex", self.px.url)
        t.wait_for(b"Plex token: ")
        os.killpg(t.p.pid, signal.SIGINT)   # as the terminal sends it: to beam and all it runs
        self.assertEqual(t.wait(), -signal.SIGINT)
        self.assertIn(b"beam: cancelled", t.out)
        self.assertTrue(t.restored())
        self.assertEqual(self.px.asked, [])


class ListAndRemove(LibraryTestCase):
    def test_list(self):
        self.ok("library", "list", out="no library set up; add one: beam library add jellyfin|plex URL\n")
        self.ok("library", "list", "--json", out="[]\n")
        self.put()
        (self.keys / "px.token").write_text(json.dumps({"url": "http://192.0.2.9:32400", "token": "x"}))
        self.ok("library", "list", out=f"  jf             jellyfin  {self.jf.url}\n"
                                       f"  px             plex      {self.px.url}  (no token: add it again)\n")
        self.ok("library", "list", "--json", out=json.dumps([
            {"name": "jf", "kind": "jellyfin", "url": self.jf.url, "signed_in": True},
            {"name": "px", "kind": "plex", "url": self.px.url, "signed_in": False}]) + "\n")
        self.fails("library", "list", "all", err="beam: usage: beam library list [--json]\n")
        self.assertEqual(self.jf.asked + self.px.asked, [])

    def test_which_lines_are_libraries(self):
        self.write("BEAM_LIBRARY_a='plex http://h:1/ server=s  user=u other=1'\nBEAM_LIBRARY_b='emby http://h'\n"
                   "BEAM_LIBRARY_c=plex\nBEAM_LIBRARY_D='plex http://h'\nBEAM_LIBRARY_=''\n"
                   "export BEAM_LIBRARY_e=\"jellyfin http://j/path/\"\n",
                   learned="BEAM_LIBRARY_f='plex http://l'\nBEAM_LIBRARY_a='plex http://old'\n")
        rows = json.loads(self.ok("library", "list", "--json", out=re.compile("^")).stdout)
        self.assertEqual(sorted((r["name"], r["kind"], r["url"]) for r in rows),
                         [("a", "plex", "http://h:1"), ("e", "jellyfin", "http://j/path"), ("f", "plex", "http://l")])

    def test_a_token_file_that_isnt_one(self):
        self.put("px")
        for text in ("", "{", "[]", '"x"', json.dumps({"url": self.px.url}), '{"token": "t"}'):
            with self.subTest(text=text):
                (self.keys / "px.token").write_text(text)
                self.ok("library", "list", out=re.compile(r"\(no token: add it again\)\n$"))
        self.fails("library", "recent", err=f"beam: px: no token for the library px; add it again: "
                                            f"beam library add plex {self.px.url}\n")
        self.assertEqual(self.px.asked, [])

    def test_remove_ends_beams_own_session(self):
        self.add()
        self.jf.asked.clear()
        self.ok("library", "remove", "jf", out="removed the library jf\n")
        out, = self.jf.asked
        self.assertEqual((out.method, out.address, out.body), ("POST", "/Sessions/Logout", b""))
        self.assertIn(f'Token="{stub.TOKEN}"', out.headers["authorization"])
        self.assertFalse((self.keys / "jf.token").exists())
        self.assertEqual(self.conf(), f"BEAM_LIBRARY_px='plex {self.px.url} server=px-1'\n")
        self.px.asked.clear()
        self.ok("library", "forget", "p", out="removed the library px\n")   # the start of its name does
        self.assertEqual((self.px.asked, self.conf().strip()), ([], ""))    # a pasted token is the user's to revoke

    def test_remove_leaves_an_api_key_alone(self):
        self.ok("library", "add", "jellyfin", self.jf.url, "--api-key", input=PASTE, err=KEY_ASKS, out=re.compile("^added"))
        self.jf.asked.clear()
        self.ok("library", "remove", "jellyfin", out="removed the library jellyfin\n")
        self.assertEqual(self.jf.asked, [])

    def test_remove_when_the_server_doesnt_sign_out(self):
        self.add("jf")
        self.jf.say("/Sessions/Logout", 500)
        self.ok("library", "remove", "jf", out="removed the library jf\n",
                err=f"beam: couldn't sign Beam out of {self.jf.url} ({self.jf.url} answered HTTP 500); its session stays "
                    "until you end it there: Dashboard > Devices\n")
        self.assertFalse((self.keys / "jf.token").exists())

    @unittest.skipIf(os.geteuid() == 0, "root can remove a file from a read-only folder")
    def test_remove_keeps_a_library_whose_token_cant_go(self):
        self.put("px")
        self.keys.chmod(0o500)
        self.addCleanup(self.keys.chmod, 0o700)
        self.fails("library", "remove", "px",
                   err=f"beam: couldn't remove its token ({self.keys / 'px.token'}): Permission denied\n")
        self.keys.chmod(0o700)
        self.assertIn("BEAM_LIBRARY_px=", self.conf())
        self.ok("library", "remove", "px", out="removed the library px\n")

    def test_remove_takes_one_saved_while_the_config_was_read_only(self):
        self.put("px")
        self.home.learned.parent.mkdir(parents=True, exist_ok=True)
        self.home.learned.write_text(self.conf())
        self.ok("library", "remove", "px", out="removed the library px\n")
        self.assertEqual((self.conf().strip(), self.home.learned.read_text().strip()), ("", ""))
        self.fails("library", "remove", "px", err=NONE_SET_UP)

    def test_remove_whats_refused(self):
        self.fails("library", "remove", "x", err=NONE_SET_UP)
        self.put()
        usage = "beam: usage: beam library remove NAME\n"
        self.fails("library", "remove", err=usage)
        self.fails("library", "remove", "jf", "px", err=usage)
        self.fails("library", "remove", "tv", err="beam: no library called 'tv' (known: jf, px)\n")
        self.assertEqual(len(self.conf().splitlines()), 2)

    def test_a_tvs_name_is_not_a_librarys(self):
        self.put("px")
        self.home.config.write_text(self.conf() + "BEAM_TV_px='dlna 192.0.2.7'\n")
        self.assertEqual(self.home.beam("forget", "px").returncode, 0)
        self.assertEqual(self.saved_token("px")["token"], stub.TOKEN)
        self.assertNotIn("BEAM_TV_px", self.conf())


class TheConfigsOwnSettings(LibraryTestCase):
    """What the config sets besides the library's line counts, as when bash ran it: a proxy."""

    runs_bash = True   # the bash beam's library.py, with BEAM_NO_CORE=1

    def does(self, *args, code=0, **kw):
        p = self.home.beam("library", *args, **kw)
        self.assertEqual(p.returncode, code, p.stderr)
        return p.stdout.decode()

    def by_go(self):
        """A config anyone can read needs no bash."""
        if harness.IMPL == "go":
            self.no_bash_ran("a plain config's library")

    def by_variable(self, config):
        """The two libraries at $MEDIA, which `config` sets."""
        self.put()
        lines = self.conf().replace("'", '"').replace("127.0.0.1", "$MEDIA")
        self.write(config + lines)

    def test_settings_that_arent_plain(self):
        # Settings are plain values (part A6): a variable or shell in them stops the command
        if harness.IMPL != "go":
            self.skipTest("the bash beam's library.py sources the config until PR B")
        for config, line in (("MEDIA=127.0.0.1\n", 2), ("if true; then MEDIA=127.0.0.1; fi\n", 1)):
            with self.subTest(config=config):
                self.by_variable(config)
                for args in (("list",), ("recent",), ("search", "x"), ("remove", "jf")):
                    p = self.home.beam("library", *args)
                    self.assertEqual((p.returncode, p.stdout), (2, b""), p.stderr)
                    self.assertRegex(p.stderr.decode(), rf"^beam: {re.escape(str(self.home.config.resolve()))}:{line}: settings are plain ")
                self.assertTrue((self.keys / "jf.token").exists())

    def test_the_caches_place(self):
        # The environment's, as it always was; a line in the settings for it is refused
        self.put("jf")
        cache = self.home.root / "elsewhere"
        thumb = json.loads(self.does("recent", "--json", env={"XDG_CACHE_HOME": str(cache)}))[0]["thumb"]
        self.assertEqual(pathlib.Path(thumb).parent, cache / "beam" / "thumbs")
        if harness.IMPL != "go":
            return   # the bash beam's library.py sources the config until PR B
        self.write(self.conf() + f"XDG_CACHE_HOME={cache}\n")
        p = self.home.beam("library", "recent")
        self.assertEqual(p.returncode, 2, p.stderr)
        self.assertIn(b"XDG_CACHE_HOME is the environment's, not a setting; set it there instead\n", p.stderr)

    def test_a_proxy(self):
        self.put("jf")
        away = "http://192.0.2.10:8096"   # reached through the stand-in, as a proxy
        token = self.keys / "jf.token"
        token.write_text(token.read_text().replace(self.jf.url, away))
        self.write(self.conf().replace(self.jf.url, away) +
                   f"HTTP_PROXY={self.jf.url}\nNO_PROXY=\n")
        self.assertEqual(len(json.loads(self.does("recent", "--json"))), 2)
        self.assertTrue(self.jf.asked[0].address.startswith(away + "/Items?"), self.jf.asked[0])
        self.by_go()

    def test_one_that_cant_be_read(self):
        if os.geteuid() == 0:
            self.skipTest("root can read any file")
        self.put("px")
        self.home.config.chmod(0)
        self.addCleanup(self.home.config.chmod, 0o600)
        for args in (("list",), ("recent",), ("search", "x"), ("remove", "px")):
            with self.subTest(args=args):
                p = self.home.beam("library", *args)
                self.assertEqual((p.returncode, p.stdout), (1, b""), p.stderr)
                self.assertRegex(p.stderr.decode(), "(?i)permission denied")
                if harness.IMPL == "go":
                    self.assertEqual(p.stderr.decode(), f"beam: can't read {self.home.config}: permission denied\n")
        self.home.config.chmod(0o600)
        self.assertEqual(self.saved_token("px")["token"], stub.TOKEN)


class Browse(LibraryTestCase):
    def test_a_row(self):
        self.put("jf")
        thumb = self.home.root / "cache" / "beam" / "thumbs" / (
            "lib-" + hashlib.sha1(f"jellyfin\0{self.jf.url}\0m1\0tag1".encode()).hexdigest() + ".jpg")
        # What the caster's window and beam web read
        self.ok("library", "recent", "--json", "--limit", "1", out=(
            '[{"id": "jf:m1", "src": "library:jf:m1", "library": "jf", "server": "jellyfin", "type": "movie", '
            '"title": "Arrival", "year": 2016, "show": "", "season": null, "episode": null, "duration": 6960, '
            f'"subtitles": true, "stream": "{self.jf.url}/Videos/m1/stream.mkv?static=true&mediaSourceId=srcm1", '
            f'"thumb": "{thumb}", "added": 1714566896, "position": 600}}]\n'))
        self.assertEqual(thumb.read_bytes(), stub.JPEG)
        ask, picture = self.jf.asked
        self.assertEqual((ask.path, ask.query), ("/Items", {
            "Recursive": "true", "IncludeItemTypes": "Movie,Episode,Video,MusicVideo",
            "Fields": "MediaSources,ProductionYear,ParentId,DateCreated", "EnableImageTypes": "Primary,Thumb",
            "ImageTypeLimit": "1", "userId": "u1", "SortBy": "DateCreated,SortName", "SortOrder": "Descending",
            "IsFolder": "false", "Limit": "1"}))
        self.assertEqual((picture.path, picture.query), ("/Items/m1/Images/Primary", {"maxWidth": "320", "tag": "tag1"}))

    def test_plexs_rows(self):
        self.put("px")
        dune, bear = [r for r in self.rows("recent") if r["id"] in ("px:100", "px:31")][::-1]
        self.assertEqual(dune | {"thumb": ""}, {
            "id": "px:100", "src": "library:px:100", "library": "px", "server": "plex", "type": "movie", "title": "Dune",
            "year": 2021, "show": "", "season": None, "episode": None, "duration": 9300, "subtitles": False,
            "stream": self.px.url + "/library/parts/77/16/file.mkv", "thumb": "", "added": 1714566000, "position": 120})
        self.assertEqual(pathlib.Path(dune["thumb"]).name, "lib-" + hashlib.sha1(
            f"plex\0{self.px.url}\0/library/metadata/100/thumb/165".encode()).hexdigest() + ".jpg")
        self.assertEqual((bear["type"], bear["show"], bear["season"], bear["episode"], bear["year"], bear["thumb"],
                          bear["subtitles"], bear["position"]), ("episode", "The Bear", 2, 1, None, "", False, 0))
        sections = [a for a in self.px.asked if a.path.endswith("/all")]
        self.assertEqual([(a.path, a.query) for a in sections], [
            (f"/library/sections/{n}/all", {"type": t, "sort": "addedAt:desc", "X-Plex-Container-Start": "0",
                                            "X-Plex-Container-Size": "50"}) for n, t in ((1, "1"), (2, "4"))])
        self.assertEqual(self.px.last("/photo/:/transcode").query, {
            "width": "320", "height": "180", "minSize": "1", "upscale": "1", "url": "/library/metadata/100/thumb/165"})

    def test_recent_is_newest_first_across_libraries(self):
        self.put()
        every = ["px:32", "px:31", "jf:m1", "px:100", "jf:e3"]
        self.assertEqual(self.ids("recent"), every)
        self.assertEqual(self.ids("recent", "--limit", "2"), every[:2])
        self.assertEqual(self.ids("recent", "--library", "px"), ["px:32", "px:31", "px:100"])
        self.ok("library", "recent", out="px:32                    The Bear · S2E2 · Chapter 2  (30 min)\n"
                                         "px:31                    The Bear · S2E1 · Chapter 1  (30 min)\n"
                                         "jf:m1                    Arrival (2016)  (116 min)\n"
                                         "px:100                   Dune (2021)  (155 min)\n"
                                         "jf:e3                    Severance · S1E3 · Episode 3  (50 min)\n")

    def test_search_jellyfin(self):
        self.put("jf")
        # A show brings its episodes, in order, and none of them twice
        self.assertEqual(self.ids("search", "zanzibar", "two"), ["jf:m1", "jf:e1", "jf:e2", "jf:e3"])
        found, show = [a for a in self.jf.asked if a.path == "/Items"]
        same = {"Recursive": "true", "Fields": "MediaSources,ProductionYear,ParentId,DateCreated",
                "EnableImageTypes": "Primary,Thumb", "ImageTypeLimit": "1", "userId": "u1", "Limit": "50"}
        self.assertEqual(found.query, same | {"searchTerm": "zanzibar two",
                                              "IncludeItemTypes": "Movie,Episode,Video,MusicVideo,Series"})
        self.assertEqual(show.query, same | {"ParentId": "series1", "IncludeItemTypes": "Episode",
                                             "SortBy": "ParentIndexNumber,IndexNumber,SortName"})
        self.assertEqual(self.ids("search", "--limit", "2", "zanzibar"), ["jf:m1", "jf:e1"])

    def test_search_plex(self):
        self.put("px")
        self.assertEqual(self.ids("search", "zanzibar"), ["px:100", "px:31", "px:32"])
        self.assertEqual(self.px.last("/hubs/search").query, {"query": "zanzibar", "limit": "50", "includeCollections": "0"})
        self.assertEqual(self.px.last("/library/metadata/10/allLeaves").query,
                         {"X-Plex-Container-Start": "0", "X-Plex-Container-Size": "50"})
        self.assertEqual(self.ids("search", "--limit", "2", "zanzibar"), ["px:100", "px:31"])
        # A show as a Directory entry, known by its key alone, and a season
        self.px.hubs = [{"type": "show", "Directory": [{"type": "show", "key": "/library/metadata/10/children"}]},
                        {"type": "season", "Metadata": [{"type": "season", "ratingKey": "20"}]},
                        {"type": "show", "Metadata": [{"type": "show", "ratingKey": "x", "key": "/elsewhere"}]}]
        self.assertEqual(self.ids("search", "zanzibar"), ["px:31", "px:32", "px:33"])

    def test_search_opens_five_shows_at_most(self):
        self.put()
        self.jf.found = [{"Id": f"s{n}", "Type": "Series"} for n in range(7)]
        self.jf.episodes = {f"s{n}": [stub.episode(f"e{n}", n)] for n in range(7)}
        self.assertEqual(self.ids("search", "zanzibar", "--library", "jf"), [f"jf:e{n}" for n in range(5)])
        self.px.hubs = [{"type": "show", "Metadata": [{"ratingKey": str(n), "type": "show"} for n in range(7)]}]
        self.px.metadata = {f"/library/metadata/{n}/allLeaves": [stub.plex_episode(f"5{n}", n)] for n in range(7)}
        self.assertEqual(self.ids("search", "zanzibar", "--library", "px"), [f"px:5{n}" for n in range(5)])

    def test_search_every_library_in_the_configs_order(self):
        self.put()
        self.assertEqual(self.ids("search", "zanzibar"),
                         ["jf:m1", "jf:e1", "jf:e2", "jf:e3", "px:100", "px:31", "px:32"])
        # The limit is each library's own, where recent's is for all of them
        self.assertEqual(self.ids("search", "zanzibar", "--limit", "2"), ["jf:m1", "jf:e1", "px:100", "px:31"])

    def test_the_limit_counts_an_episode_once(self):
        self.put("jf")   # found by its own name, and with its show
        self.jf.found = [stub.episode("e1", 1), {"Id": "series1", "Name": "Severance", "Type": "Series"}]
        self.assertEqual(self.ids("search", "--limit", "2", "zanzibar"), ["jf:e1", "jf:e2"])

    def test_recent_of_one_library_is_in_its_servers_order(self):
        self.put()
        self.jf.recent.reverse()   # the episode, of no known date, before the movie
        self.assertEqual(self.ids("recent", "--library", "jf"), ["jf:e3", "jf:m1"])

    def test_season_0_and_other_alphabets(self):
        self.put("jf")
        self.jf.recent = [stub.episode("e1", 1, show="Les Aventuriers d’été") | {"ParentIndexNumber": 0, "Name": "映画"}]
        p = self.ok("library", "recent", "--json", out=re.compile("映画"))   # as it is, not \\u6620
        self.assertIn("Les Aventuriers d’été", p.stdout.decode())
        self.ok("library", "recent", out="jf:e1                    Les Aventuriers d’été · S0E1 · 映画  (50 min)\n")

    def test_the_query(self):
        self.put("jf")
        self.jf.found = []
        for args, typed, query in ((("a", "b  c"), None, "a b  c"), (("-30-",), None, "-30-"),
                                   (("--", "--json", "--limit"), None, "--json --limit"),
                                   (("--", "rock & roll ü/%"), None, "rock & roll ü/%"),
                                   (("--stdin",), " dune 2 \nmore\n", "dune 2")):
            with self.subTest(args=args):
                self.ok("library", "search", *args, input=typed and typed.encode(), out="nothing found\n")
                self.assertEqual(self.jf.last("/Items").query["searchTerm"], query)

    def test_positions(self):
        self.put("jf")
        self.positions.parent.mkdir(parents=True)

        def at(remembered, ticks=600 * 10**7):
            self.jf.recent = [stub.movie(UserData={"PlaybackPositionTicks": ticks})]
            self.positions.write_text(json.dumps(remembered))
            return self.rows("recent")[0]["position"]
        item = "library:jf:m1"
        # What cast remembers here comes before the server's, even that it starts over
        for remembered, want in (({item: {"pos": 1234, "dur": 6960}}, 1234), ({item: {"pos": 1234.5, "dur": 0}}, 1234.5),
                                 ({item: {"pos": 29, "dur": 6960}}, 0), ({item: {"pos": 6901, "dur": 6960}}, 0),
                                 ({}, 600), ({item: 5}, 600), ({item: {"pos": "x"}}, 600), ([item], 600)):
            with self.subTest(remembered=remembered):
                self.assertEqual(at(remembered), want)
        for seconds, want in ((29, 0), (30, 30), (6899, 6899), (6900, 0)):   # the server's, by the same rules
            with self.subTest(seconds=seconds):
                self.assertEqual(at({}, seconds * 10**7), want)

    def test_whats_refused(self):
        for args in (("search", "x"), ("recent",)):
            self.fails("library", *args, err=NONE_SET_UP)
        self.fails("library", "search", err=SEARCH_USAGE)
        self.put()
        for args, err in ((("search",), SEARCH_USAGE), (("search", " "), SEARCH_USAGE),
                          (("search", "--stdin", "x"), SEARCH_USAGE),
                          (("search", "--wide", "x"), "beam: unknown option '--wide' (beam library --help)\n"),
                          (("search", "x", "--library"), "beam: unknown option '--library' (beam library --help)\n"),
                          (("recent", "--stdin"), "beam: unknown option '--stdin' (beam library --help)\n"),
                          (("recent", "--limit", "few"), "beam: --limit takes a number\n"),
                          (("recent", "--library", "tv"), "beam: no library called 'tv' (known: jf, px)\n")):
            with self.subTest(args=args):
                self.fails("library", *args, err=err, input=b"y\n")
        self.fails("library", "search", "--stdin", input=b"", err="beam: nothing came on stdin\n")
        self.fails("library", "search", "--stdin", input=b"\xff\n", err="beam: what came on stdin isn't UTF-8 text\n")
        self.assertEqual(self.jf.asked + self.px.asked, [])

    def test_the_limits_limits(self):
        self.put("jf")
        for given, sent in (("0", "1"), ("-5", "1"), ("7", "7"), ("5000", "200")):
            with self.subTest(given=given):
                self.ids("recent", "--limit", given)
                self.assertEqual(self.jf.last("/Items").query["Limit"], sent)

    def test_an_item_with_next_to_nothing(self):
        self.put()
        self.jf.recent = [{"Id": "b1"}]
        self.px.sections = [{"key": "1", "type": "movie"}]
        self.px.metadata = {"/library/sections/1/all": [{"ratingKey": "7", "type": "clip"}]}
        bare = {"type": "video", "title": "", "year": None, "show": "", "season": None, "episode": None, "duration": 0,
                "subtitles": False, "thumb": "", "added": 0, "position": 0}
        rows = self.rows("recent")
        self.assertEqual([{k: r[k] for k in bare} for r in rows], [bare, bare])
        self.assertEqual([r["stream"] for r in rows], [f"{self.jf.url}/Videos/b1/stream?static=true", ""])


class Thumbnails(LibraryTestCase):
    def test_one_already_here_isnt_fetched_again(self):
        self.put()
        first = self.rows("recent")
        self.jf.asked.clear()
        self.px.asked.clear()
        self.assertEqual(self.rows("recent"), first)
        self.assertEqual([p for p in self.jf.paths() + self.px.paths() if "Images" in p or "photo" in p], [])

    def test_a_row_without_one(self):
        self.put()
        for how in ({"status": 404}, {"reply": b""}, {"cut": True}):
            with self.subTest(how=how):
                self.jf.say("/Items/m1/Images/Primary", **how)
                self.px.say("/photo/:/transcode", **how)
                self.assertEqual({r["thumb"] for r in self.rows("recent")}, {""})
        thumbs = self.home.root / "cache" / "beam" / "thumbs"
        self.assertEqual(list(thumbs.iterdir()) if thumbs.exists() else [], [])   # nor half a one

    def test_the_cache_cant_be_written(self):
        self.put("jf")
        (self.home.root / "cache").write_text("a file")
        self.assertEqual({r["thumb"] for r in self.rows("recent")}, {""})


class Trouble(LibraryTestCase):
    """What a server that doesn't answer as it should comes out as."""

    def both(self, path_jf, path_px, says, **how):
        for s, path, name in ((self.jf, path_jf, "jf"), (self.px, path_px, "px")):
            s.told.clear()
            s.say(path, **how)
            with self.subTest(library=name, how=how):
                self.fails("library", "recent", "--library", name, err=f"beam: {name}: {s.url} {says}\n")

    def test_errors(self):
        self.put()
        signin = "refused Beam's sign-in (HTTP {}); set the library up again: beam library add ..."
        for how, says in (({"status": 401}, signin.format(401)), ({"status": 403}, signin.format(403)),
                          ({"status": 404}, "has nothing at that address (HTTP 404); is the address right, "
                                            "and is it that kind of server?"),
                          ({"status": 500}, "answered HTTP 500"),
                          ({"reply": b"<html>hi</html>"},
                           "didn't answer like a media server (no JSON); is the address right?"),
                          ({"cut": True}, "sent a broken reply (IncompleteRead)")):
            self.both("/Items", "/library/sections", says, **how)
        self.assertRegex(self.log(), r"(?m) beam ERROR \[\d+\] library recent: exit 1 in ")

    def test_nothing_at_all_is_nothing_found(self):
        self.put("jf")
        self.jf.say("/Items", reply=b" \n")
        self.ok("library", "recent", out="nothing found\n")
        self.ok("library", "recent", "--json", out="[]\n")

    def test_one_library_down_still_lists_the_other(self):
        self.put()
        self.px.close()
        down = f"beam: px: can't reach {self.px.url} (Connection refused)\n"
        self.assertEqual(self.ids("recent", err=down), ["jf:m1", "jf:e3"])
        self.jf.recent = []
        self.fails("library", "recent", "--json", err=down)   # nothing from any, and one that failed

    def test_a_server_that_doesnt_answer(self):
        self.put("jf")
        self.jf.say("/Items", hold=True)
        start = time.monotonic()
        self.fails("library", "recent", err=f"beam: jf: {self.jf.url} didn't answer within 10s\n")
        self.assertLess(time.monotonic() - start, 20)

    def test_a_redirect_keeps_the_token_to_its_own_server(self):
        self.put("jf")
        other = stub.Jellyfin()
        self.addCleanup(other.close)
        self.jf.say("/Items", redirect=other.url + "/Items")
        self.fails("library", "recent", err=f"beam: jf: {self.jf.url} refused Beam's sign-in (HTTP 401); "
                                            "set the library up again: beam library add ...\n")
        asked, = other.asked
        self.assertNotIn("authorization", asked.headers)
        self.assertNotIn(stub.TOKEN, repr(asked) + str(asked.headers))
        # The same server's own redirect carries it on
        self.jf.say("/Items", redirect="/Items/m1/Images/Primary")
        self.jf.say("/Items/m1/Images/Primary", reply={"Items": [stub.episode("e1", 1)]})
        self.assertEqual(self.ids("recent"), ["jf:e1"])

    def test_a_redirect_keeps_plexs_token_too(self):
        self.put("px")
        other = stub.Plex()
        self.addCleanup(other.close)
        port = self.px.url.rsplit(":", 1)[1]
        # To another port of the same host, and to another host (by its name) at the same port
        for to, server in ((other.url, other), (f"http://localhost:{port}", self.px)):
            with self.subTest(to=to):
                self.px.asked.clear()
                self.px.say("/library/sections", redirect=to + "/elsewhere")
                self.fails("library", "recent", err=f"beam: px: {self.px.url} refused Beam's sign-in (HTTP 401); "
                                                    "set the library up again: beam library add ...\n")
                asked, = [a for a in server.asked if a.path == "/elsewhere"]
                self.assertNotIn("x-plex-token", asked.headers)
                self.assertNotIn(stub.TOKEN, repr(asked) + str(asked.headers))

    def test_a_search_that_fails_isnt_in_the_log(self):
        self.put()
        for s, path in ((self.jf, "/Items"), (self.px, "/hubs/search")):
            for how in ({"status": 500}, {"status": 404}, {"reply": b"zanzibar"}, {"cut": True}):
                s.say(path, **how)
                self.fails("library", "search", "zanzibar", "--library", "jf" if s is self.jf else "px",
                           err=re.compile(f"^beam: ..: {re.escape(s.url)} "))
        self.assertIn("library search: exit 1 in ", self.log())   # (once: the same line again is left out)
        self.assertNotIn("zanzibar", self.log())

    def test_another_servers_token_is_never_sent(self):
        # The token file holds the address it's for: one for another address isn't this library's
        self.put("px")
        (self.keys / "px.token").write_text(json.dumps({"url": self.jf.url, "token": stub.TOKEN}))
        self.fails("library", "recent", err=f"beam: px: no token for the library px; add it again: "
                                            f"beam library add plex {self.px.url}\n")
        self.assertEqual(self.px.asked, [])


class Words(LibraryTestCase):
    def test_help(self):
        p = self.ok("library", "--help", out=re.compile(
            r"\A  beam library add jellyfin URL \[--name NAME\] \[--user USER\] \[--api-key\]\n"))
        for args in (("library",), ("library", "-h"), ("library", "help")):
            self.ok(*args, out=p.stdout.decode())
        for part in ("add plex URL [--name NAME]", "list [--json]", "remove NAME",
                     "search [--json] [--library NAME] [--limit N] [--] QUERY | --stdin",
                     "recent [--json] [--library NAME] [--limit N]"):
            self.assertIn(f"  beam library {part}", p.stdout.decode())

    def test_an_unknown_command(self):
        self.fails("library", "zanzibar", err="beam: unknown command 'zanzibar' (beam library --help)\n")


@unittest.skipUnless(harness.IMPL == "go", "what Go does otherwise, on purpose (docs/go-redesign.md)")
class GoOnly(LibraryTestCase):
    def test_a_current_tv_thats_gone_is_no_matter(self):
        self.put("px")
        listed = f"  px             plex      {self.px.url}\n"
        self.ok("library", "list", env={"BEAM_TV": "nope"}, out=listed)
        self.ok("-s", "nope", "library", "list", out=listed)

    def test_the_log_says_why_without_a_librarys_name(self):
        self.write("BEAM_LIBRARY_kids_films='plex http://127.0.0.1:1'\n")
        self.fails("library", "recent", err=re.compile("no token for the library kids_films"))
        self.fails("library", "recent", "--library", "x", err="beam: no library called 'x' (known: kids_films)\n")
        self.put("px")
        self.px.say("/library/sections", 500)
        self.fails("library", "recent", err=f"beam: px: {self.px.url} answered HTTP 500\n")
        why = re.findall(r"library recent: exit 1 in [0-9.]+s: (.*)", self.log())
        self.assertEqual(why, ["no token for the library", "no such library", "the link answered HTTP 500"])
        self.assertNotIn("kids_films", self.log())

    def test_remove_says_when_a_session_stays(self):
        self.put("jf")
        away = {"url": "http://192.0.2.9:8096", "token": stub.TOKEN, "session": True}
        (self.keys / "jf.token").write_text(json.dumps(away))
        self.ok("library", "remove", "jf", out="removed the library jf\n",
                err=f"beam: couldn't sign Beam out of {self.jf.url} (its token is for another address); its session "
                    "stays until you end it there: Dashboard > Devices\n")
        self.assertEqual(self.jf.asked, [])

    def test_a_token_of_any_letters(self):
        self.px.token = "tök"   # http.server reads headers as Latin-1
        self.fails("library", "add", "plex", self.px.url, input="tök\n".encode(), err=re.compile(r"refused Beam's sign-in"))

    def test_pictures_that_dont_come_hold_the_rows_up_15_s_at_most(self):
        self.put("jf")
        self.jf.recent = [stub.movie(f"m{n}") for n in range(20)]
        for n in range(20):
            self.jf.say(f"/Items/m{n}/Images/Primary", hold=True)
        start = time.monotonic()
        self.assertEqual({r["thumb"] for r in self.rows("recent")}, {""})
        self.assertLess(time.monotonic() - start, 19)


class HandedBack(LibraryTestCase):
    """Until beam-core has it, the bash beam runs library.py under the Go beam too."""

    hands_back = True

    def test_the_bash_beam_does_it(self):
        self.put()
        for args in (("--help",), ("list",), ("list", "--json"), ("recent",), ("search", "--json", "zanzibar"),
                     ("remove", "nope"), ("zanzibar",)):
            with self.subTest(args=args):
                self.same_both_ways("library", *args)


if __name__ == "__main__":
    unittest.main()
