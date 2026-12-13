"""beam screen setup and beam screen pair: the checks with every tool faked, and pairing
against a fake Sunshine (HTTPS on 127.0.0.1, with a certificate made here). No real
Sunshine, TV or network: the tools beam screen setup would run are stubbed."""

import base64
import http.server
import json
import os
import pathlib
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
SHARE = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE))
import doctor  # noqa: E402
import screensetup  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

CONFIG = """BEAM_TV=living_room
BEAM_TV_living_room="lg 192.0.2.10 mac=aa:bb:cc:dd:ee:ff"
BEAM_TV_bedroom="androidtv 192.0.2.11"
BEAM_TV_box="dlna 192.0.2.12"
"""
USER, PASSWORD, PIN = "eve", "s3cr3t-Pa55word", "7294"


def no_host(text):
    """`text` without this computer's name, which pairing prints: a CI runner's random
    name can hold the PIN's digits (one did: ...A60A7A729420). An empty name changes
    nothing, so it can't switch the check off."""
    name = screensetup.this_computer()
    return text.replace(name, "<this computer>") if name else text


OPENSSL = shutil.which("openssl")


class FakeTerm:
    """Scripted answers; what's said is kept."""

    def __init__(self, answers=(), interactive=True):
        self.answers, self.interactive, self.out, self.asked = list(answers), interactive, [], []

    def say(self, text=""):
        self.out.append(text)

    def ask(self, prompt):
        self.asked.append(prompt)
        if not self.answers:
            raise EOFError
        return self.answers.pop(0)

    secret = ask

    def yes(self, prompt, default=True):
        if not self.interactive:
            return False
        reply = self.ask(prompt)
        return default if not reply else reply.lower().startswith("y")

    @property
    def text(self):
        return "\n".join(self.out)


class Home(unittest.TestCase):
    """A temporary config: Beam's, and Sunshine's folder."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        d = pathlib.Path(self.tmp.name)
        self.beam = d / "config" / "beam"
        (self.beam / "keys").mkdir(parents=True)
        (self.beam / "config").write_text(CONFIG)
        self.sun = d / "config" / "sunshine"
        self.sun.mkdir(parents=True)
        env = {"XDG_CONFIG_HOME": str(d / "config"), "XDG_STATE_HOME": str(d / "state"),
               "XDG_RUNTIME_DIR": str(d / "run")}
        p = mock.patch.dict(os.environ, env)
        p.start()
        self.addCleanup(p.stop)
        for name in ("BEAM_TV", "BEAM_SONOS"):
            os.environ.pop(name, None)

    def state(self, login=True, clients=()):
        data = {"root": {"uniqueid": "ABC", "named_devices": [{"name": c, "cert": "x", "uuid": "u"} for c in clients]
                         if clients else ""}}
        if login:
            data |= {"username": USER, "salt": "s", "password": "HASH"}
        (self.sun / "sunshine_state.json").write_text(json.dumps(data))


# ---------- the setup's checks ----------

class SetupTests(Home):
    def setUp(self):
        super().setUp()
        self.tools = {"hyprctl", "sunshine", "beam", "androidtv", "systemctl", "tv-screen"}
        self.calls, self.ran, self.tool_rc = [], [], {}
        self.answers = {
            ("beam", "tv", "devmode", "status"): (0, "Developer Mode session: 900:00:00 remaining"),
            ("beam", "tv", "apps", "--json"): (0, json.dumps([{"id": "netflix", "name": "Netflix"},
                                                        {"id": "com.limelight.webos", "name": "Moonlight"}])),
            ("androidtv", "apps", "--json"): (0, json.dumps([{"id": "com.limelight", "name": "Moonlight"}])),
            ("systemctl", "--user", "is-enabled", screensetup.RENEW_TIMER): (0, "enabled"),
            ("systemctl", "--user", "is-active", "-q", screensetup.RENEW_TIMER): (0, ""),
            ("systemctl", "--user", "start", screensetup.RENEW_TIMER): (0, ""),
            ("systemctl", "--user", "enable", "--now", screensetup.RENEW_TIMER): (0, ""),
        }
        for p in (mock.patch.object(doctor, "which", lambda n: f"/usr/bin/{n}" if n in self.tools else None),
                  mock.patch.object(doctor, "run", self.fake_run),
                  mock.patch.object(doctor, "is_linux", lambda: True),
                  # a beam-core there (none is built in Nix's check, say): the session check asks beam
                  mock.patch.object(doctor, "core_state", lambda: ("/b/beam-core", doctor.wanted_api(), "")),
                  mock.patch.object(screensetup, "tool", self.fake_tool),
                  mock.patch.object(screensetup, "os_release", lambda: {"ID": "arch"})):
            p.start()
            self.addCleanup(p.stop)
        self.state(login=True, clients=["living_room"])
        (self.beam / "keys" / "living_room.lg-devmode-token").write_text("t")

    def fake_run(self, argv, timeout=10, env=None):
        self.calls.append((tuple(argv), env))
        return self.answers.get(tuple(argv), (1, "not faked"))

    def fake_tool(self, argv, env=None):
        self.ran.append(argv)
        return self.tool_rc.get(argv[-1], 0)

    def checks(self, term=None, pair_fn=None):
        term = term or FakeTerm(interactive=False)
        st_holder = {}
        real = screensetup.Steps

        def keep(t):
            st_holder["st"] = real(t)
            return st_holder["st"]
        with mock.patch.object(screensetup, "Steps", keep):
            rc = screensetup.setup(term, pair_fn)
        last = {}
        for c in st_holder["st"].report.checks:
            last[c["title"]] = c
        return rc, last, term

    def test_all_good_on_lg(self):
        rc, c, term = self.checks()
        self.assertEqual(rc, 0, term.text)
        for title in ("linux", "hyprland", "sunshine", "sunshine login", "tv", "developer mode on living_room",
                      "moonlight on the TV", "renewal timer", "paired"):
            self.assertEqual(c[title]["status"], "ok", (title, term.text))
        self.assertIn("all set", term.text)
        self.assertIn("✓ paired: Sunshine knows the TV as living_room", term.text)
        # Without a terminal it asks nothing and does nothing
        self.assertEqual(self.ran, [])
        self.assertEqual(self.calls[1], (("beam", "tv", "apps", "--json"), {"BEAM_TV": "living_room"}))

    def test_rerun_everything_done_asks_only_for_the_test(self):
        term = FakeTerm(["n"])
        rc, c, _ = self.checks(term)
        self.assertEqual(rc, 0)
        self.assertEqual(len(term.asked), 1)
        self.assertIn("try it", term.asked[0])
        self.assertEqual(self.ran, [])

    def test_offers_the_test_on_then_off(self):
        term = FakeTerm(["y", ""])
        rc, _, _ = self.checks(term)
        self.assertEqual(rc, 0)
        self.assertEqual(self.ran, [["tv-screen", "on"], ["tv-screen", "off"]])

    def test_a_failed_test_isnt_all_set(self):
        self.tool_rc["on"] = 1
        rc, c, term = self.checks(FakeTerm(["y"]))
        self.assertEqual(rc, 1)
        self.assertEqual(c["test"]["status"], "fail")
        self.assertEqual(self.ran, [["tv-screen", "on"], ["tv-screen", "off"]])   # off all the same
        self.assertNotIn("all set", term.text)

    def test_ctrl_c_in_the_test_still_turns_it_off(self):
        term = FakeTerm(["y"])
        term.ask_real = term.ask

        def ask(prompt):
            if "press Enter" in prompt:
                raise KeyboardInterrupt
            return term.ask_real(prompt)
        term.ask = ask
        with self.assertRaises(KeyboardInterrupt):
            self.checks(term)
        self.assertEqual(self.ran, [["tv-screen", "on"], ["tv-screen", "off"]])

    def test_enabled_but_stopped_timer(self):
        self.answers[("systemctl", "--user", "is-active", "-q", screensetup.RENEW_TIMER)] = (3, "")
        rc, c, _ = self.checks()
        self.assertEqual(c["renewal timer"]["status"], "warn")
        self.assertIn("systemctl --user start", c["renewal timer"]["fix"])
        rc, c, _ = self.checks(FakeTerm(["y", "n"]))
        self.assertEqual(c["renewal timer"]["status"], "ok")
        self.assertIn(("systemctl", "--user", "start", screensetup.RENEW_TIMER), [a for a, _ in self.calls])

    def test_not_linux_stops_there(self):
        with mock.patch.object(doctor, "is_linux", lambda: False):
            rc, c, term = self.checks()
        self.assertEqual(rc, 1)
        self.assertEqual(list(c), ["linux"])

    def test_nothing_installed(self):
        self.tools = {"beam", "systemctl"}
        rc, c, term = self.checks()
        self.assertEqual(rc, 1)
        self.assertEqual(c["hyprland"]["status"], "fail")
        self.assertEqual(c["sunshine"]["status"], "fail")
        self.assertIn("pacman -S sunshine", c["sunshine"]["fix"])
        self.assertNotIn("paired", c)   # nothing to pair with
        self.assertIn("2 to fix", term.text)

    def test_install_hints(self):
        for rel, want in (({"ID": "ubuntu", "ID_LIKE": "debian"}, "apt install ./sunshine"),
                          ({"ID": "fedora"}, "dnf copr enable lizardbyte/stable"),
                          ({"ID": "nixos"}, "services.sunshine.enable"),
                          ({"ID": "endeavouros", "ID_LIKE": "arch"}, "yay -S sunshine"),
                          ({"ID": "gentoo"}, "docs.lizardbyte.dev")):
            with mock.patch.object(screensetup, "os_release", lambda r=rel: r):
                self.assertIn(want, screensetup.install_hint(), rel)

    def test_no_login_yet(self):
        self.state(login=False, clients=["living_room"])
        rc, c, _ = self.checks()
        self.assertEqual(c["sunshine login"]["status"], "fail")
        self.assertIn("beam screen pair", c["sunshine login"]["fix"])

    def test_a_tv_that_cant_stream(self):
        os.environ["BEAM_TV"] = "box"
        rc, c, _ = self.checks()
        self.assertEqual(rc, 1)
        self.assertEqual(c["tv"]["status"], "fail")
        self.assertIn("LG or Android TV", c["tv"]["detail"])
        self.assertNotIn("moonlight on the TV", c)

    def test_lg_without_moonlight(self):
        self.answers[("beam", "tv", "apps", "--json")] = (0, "[]")
        rc, c, _ = self.checks()
        self.assertEqual(c["moonlight on the TV"]["status"], "fail")
        self.assertIn("repo.webosbrew.org", c["moonlight on the TV"]["fix"])

    def test_lg_off(self):
        self.answers[("beam", "tv", "apps", "--json")] = (1, "lgtv: TV didn't answer")
        rc, c, _ = self.checks()
        self.assertEqual(c["moonlight on the TV"]["status"], "warn")
        self.assertIn("didn't answer", c["moonlight on the TV"]["detail"])

    def test_android_without_network_debugging(self):
        os.environ["BEAM_TV"] = "bedroom"
        self.state(clients=["bedroom"])
        rc, c, _ = self.checks()
        self.assertEqual(rc, 0)
        self.assertEqual(c["moonlight on the TV"]["status"], "warn")
        self.assertIn("Google Play", c["moonlight on the TV"]["fix"])
        self.assertNotIn("renewal timer", c)
        self.assertNotIn("developer mode on bedroom", c)
        self.assertFalse(any(a[0] == "androidtv" for a, _ in self.calls))

    def test_android_with_network_debugging(self):
        (self.beam / "config").write_text(CONFIG.replace('"androidtv 192.0.2.11"', '"androidtv 192.0.2.11 adb=1"'))
        os.environ["BEAM_TV"] = "bedroom"
        rc, c, _ = self.checks()
        self.assertEqual(c["moonlight on the TV"]["status"], "ok")
        self.answers[("androidtv", "apps", "--json")] = (0, "[]")
        rc, c, _ = self.checks()
        self.assertEqual(c["moonlight on the TV"]["status"], "fail")
        self.assertIn("Google Play", c["moonlight on the TV"]["fix"])

    def test_turns_on_the_renewal_timer_after_a_yes(self):
        self.answers[("systemctl", "--user", "is-enabled", screensetup.RENEW_TIMER)] = (1, "disabled")
        term = FakeTerm(["y", "n"])
        rc, c, _ = self.checks(term)
        self.assertEqual(c["renewal timer"]["status"], "ok")
        self.assertIn(("systemctl", "--user", "enable", "--now", screensetup.RENEW_TIMER), [a for a, _ in self.calls])
        self.assertIn("disable --now", c["renewal timer"]["detail"])

    def test_renewal_timer_left_alone_on_a_no(self):
        self.answers[("systemctl", "--user", "is-enabled", screensetup.RENEW_TIMER)] = (1, "disabled")
        rc, c, _ = self.checks(FakeTerm(["n", "n"]))
        self.assertEqual(c["renewal timer"]["status"], "warn")
        self.assertNotIn("enable", [a[2] for a, _ in self.calls if a[0] == "systemctl"])

    def test_renewal_timer_not_installed(self):
        self.answers[("systemctl", "--user", "is-enabled", screensetup.RENEW_TIMER)] = (4, "not-found")
        rc, c, _ = self.checks()
        self.assertEqual(c["renewal timer"]["status"], "warn")
        self.assertIn("lgtv-devmode-renew.*", c["renewal timer"]["fix"])
        self.assertIn(str(ROOT / "examples" / "systemd"), c["renewal timer"]["fix"])

    def test_renewal_timer_without_a_token(self):
        (self.beam / "keys" / "living_room.lg-devmode-token").unlink()
        self.answers[("systemctl", "--user", "is-enabled", screensetup.RENEW_TIMER)] = (1, "disabled")
        rc, c, _ = self.checks(FakeTerm(["n"]))
        self.assertEqual(c["developer mode on living_room"]["status"], "warn")
        self.assertIn("devmode fetch", c["renewal timer"]["fix"])

    def test_not_paired_pairs_after_a_yes(self):
        self.state(login=True)
        paired = []

        def fake_pair(term, tv):
            paired.append(tv["name"])
            self.state(login=True, clients=[tv["name"]])
            return 0
        rc, c, term = self.checks(FakeTerm(["y", "n"]), pair_fn=fake_pair)
        self.assertEqual(paired, ["living_room"])
        self.assertEqual(c["paired"]["status"], "ok")
        self.assertEqual(rc, 0, term.text)

    def test_pair_also_makes_the_login(self):
        self.state(login=False)

        def fake_pair(term, tv):
            self.state(login=True, clients=[tv["name"]])
            return 0
        rc, c, term = self.checks(FakeTerm(["y", "n"]), pair_fn=fake_pair)
        self.assertEqual(c["sunshine login"]["status"], "ok")
        self.assertEqual(rc, 0, term.text)

    def test_not_paired_and_no_terminal(self):
        self.state(login=True)
        rc, c, term = self.checks()
        self.assertEqual(rc, 1)
        self.assertEqual(c["paired"]["status"], "fail")
        self.assertEqual(c["paired"]["fix"], "beam screen pair")

    def test_pairing_waits_for_moonlight(self):
        self.state(login=True)
        self.answers[("beam", "tv", "apps", "--json")] = (0, "[]")
        rc, c, term = self.checks(FakeTerm(["n"]))
        self.assertIn("pair once the steps above are done", term.text)
        self.assertNotIn("pair now", " ".join(term.asked))

    def test_other_clients_count_as_paired(self):
        self.state(clients=["Steam Deck"])
        rc, c, _ = self.checks()
        self.assertEqual(c["paired"]["status"], "ok")
        self.assertIn("Steam Deck", c["paired"]["detail"])


class SunshineFilesTests(Home):
    def test_paired_clients(self):
        self.assertEqual(screensetup.paired_clients({}), [])   # no state file yet
        self.state(clients=["living_room", "phone"])
        self.assertEqual(screensetup.paired_clients({}), ["living_room", "phone"])
        self.state(clients=())
        self.assertEqual(screensetup.paired_clients({}), [])
        (self.sun / "sunshine_state.json").write_text(json.dumps(
            {"root": {"devices": [{"uniqueid": "0123456789ABCDEF", "certs": ["a", "b"]}]}}))
        self.assertEqual(screensetup.paired_clients({}), ["unnamed", "unnamed"])
        (self.sun / "sunshine_state.json").write_text("{not json")
        self.assertIsNone(screensetup.paired_clients({}))

    def test_conf_and_files(self):
        (self.sun / "sunshine.conf").write_text("# port = 1\nport = 50000\nfile_state = /x/state.json\n"
                                                "cert = mine/cert.pem\n")
        conf = screensetup.sunshine_conf()
        self.assertEqual(screensetup.web_port(conf), 50001)
        self.assertEqual(screensetup.state_file(conf), pathlib.Path("/x/state.json"))
        self.assertEqual(screensetup.creds_file(conf), pathlib.Path("/x/state.json"))
        self.assertEqual(screensetup.cert_file(conf), self.sun / "mine" / "cert.pem")
        self.assertEqual(screensetup.web_port({}), 47990)
        self.assertEqual(screensetup.web_port({"port": "nope"}), 47990)

    def test_login_set_reads_no_secret(self):
        self.assertFalse(screensetup.login_set({}))
        self.state(login=True)
        self.assertTrue(screensetup.login_set({}))


# ---------- pairing, against a fake Sunshine ----------

class FakeSunshine:
    """Sunshine's web API, as much as pairing uses: basic auth, /welcome without a login,
    /api/clients/list, /api/password, and /api/pin (with the list of waiting pairings, or
    the older API without it)."""

    def __init__(self, cert, key, new_api=True):
        self.login = (USER, PASSWORD)
        self.new_api = new_api
        self.pending = [{"id": "0123456789abcdef0123456789abcdef", "name": "", "address": "::ffff:192.0.2.10"}]
        self.pin = PIN
        self.tv_id = self.pending[0]["id"]   # the TV's pairing: the one Moonlight on the TV asked for
        self.pin_delay = 0
        self.boost = False   # older Sunshine: every value a string ("true"), as Boost writes JSON
        self.requests = []
        self.client_pid = None
        self.cmdlines = []
        fake = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def reply(self, code, body=None, headers=()):
                data = json.dumps(body if body is not None else {}).encode()
                self.send_response(code)
                for k, v in headers:
                    self.send_header(k, v)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                try:
                    self.wfile.write(data)
                except OSError:   # the client gave up waiting (the timeout test)
                    pass

            def handle_one(self, method):
                n = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(n)) if n else None
                fake.requests.append((method, self.path, self.headers.get("Authorization"), body))
                if fake.client_pid and sys.platform.startswith("linux"):
                    try:
                        fake.cmdlines.append(pathlib.Path(f"/proc/{fake.client_pid}/cmdline").read_bytes())
                    except OSError:
                        pass
                if method == "POST" and self.path == "/api/password":
                    if fake.login:
                        return self.reply(401, {"status": False})
                    fake.login = (body["newUsername"], body["newPassword"])
                    return self.reply(200, {"status": "true" if fake.boost else True})
                if not fake.login:
                    return self.reply(307, headers=[("Location", "/welcome")])
                want = "Basic " + base64.b64encode(f"{fake.login[0]}:{fake.login[1]}".encode()).decode()
                if self.headers.get("Authorization") != want:
                    return self.reply(401, {"status": False, "error": "Unauthorized"})
                if method == "GET" and self.path == "/api/clients/list":
                    return self.reply(200, {"named_certs": [], "status": True})
                if self.path == "/api/pin":
                    if not fake.new_api and method == "GET":
                        return self.reply(404, {"status": False, "error": "Not Found"})
                    if method == "GET":
                        return self.reply(200, {"pairings": fake.pending})
                    time.sleep(fake.pin_delay)
                    ok = body.get("pin") == fake.pin and (not fake.new_api or body.get("pairing_id") == fake.tv_id)
                    return self.reply(200, {"status": (str(ok).lower() if fake.boost else ok)})
                return self.reply(404)

            def do_GET(self):
                self.handle_one("GET")

            def do_POST(self):
                self.handle_one("POST")

        class Server(http.server.ThreadingHTTPServer):
            def handle_error(self, request, client_address):
                pass   # a client that hangs up (the certificate and timeout tests) isn't news

        self.server = Server(("127.0.0.1", 0), Handler)
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain(cert, key)
        self.server.socket = ctx.wrap_socket(self.server.socket, server_side=True)
        self.port = self.server.server_address[1]
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()


def make_cert(d, name):
    cert, key = d / f"{name}.pem", d / f"{name}.key"
    subprocess.run([OPENSSL, "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=Sunshine Gamestream Host",
                    "-keyout", str(key), "-out", str(cert)], check=True, capture_output=True, timeout=60)
    return cert, key


@unittest.skipUnless(OPENSSL, "needs openssl to make a certificate")
class PairTests(Home):
    @classmethod
    def setUpClass(cls):
        cls.certs = tempfile.TemporaryDirectory()
        d = pathlib.Path(cls.certs.name)
        cls.cert, cls.key = make_cert(d, "sunshine")
        cls.other_cert, _ = make_cert(d, "other")

    @classmethod
    def tearDownClass(cls):
        cls.certs.cleanup()

    def setUp(self):
        super().setUp()
        self.fake = self.serve()
        (self.sun / "credentials").mkdir()
        shutil.copy(self.cert, self.sun / "credentials" / "cacert.pem")
        self.ran = []
        for p in (mock.patch.object(screensetup, "tool", lambda argv, env=None: self.ran.append(argv) or 0),
                  mock.patch.object(screensetup, "START_WAIT", 1)):
            p.start()
            self.addCleanup(p.stop)

    def serve(self, new_api=True):
        fake = FakeSunshine(self.cert, self.key, new_api)
        self.addCleanup(fake.close)
        (self.sun / "sunshine.conf").write_text(f"port = {fake.port - 1}\n")
        return fake

    def pair(self, answers, **kw):
        term = FakeTerm(answers)
        rc = screensetup.pair(term, **kw)
        return rc, term

    def pins(self):
        return [r for r in self.fake.requests if r[0] == "POST" and r[1] == "/api/pin"]

    def test_pairs(self):
        rc, term = self.pair([USER, PASSWORD, PIN])
        self.assertEqual(rc, 0, term.text)
        self.assertEqual(self.ran, [["tv-screen", "on"]])   # opened Moonlight the way beam screen on does
        method, path, auth, body = self.pins()[0]
        self.assertEqual(body, {"pin": PIN, "name": "living_room", "pairing_id": self.fake.pending[0]["id"]})
        self.assertEqual(auth, "Basic " + base64.b64encode(f"{USER}:{PASSWORD}".encode()).decode())
        self.assertIn("paired", term.text)
        self.assertNotIn(PASSWORD, term.text)
        self.assertNotIn(PIN, no_host(term.text))
        self.assertIn("type the PIN shown on the TV: ", term.asked)

    def test_pairs_with_an_older_sunshine(self):
        self.fake = self.serve(new_api=False)
        rc, term = self.pair([USER, PASSWORD, PIN])
        self.assertEqual(rc, 0, term.text)
        self.assertEqual(self.pins()[0][3], {"pin": PIN, "name": "living_room"})

    def test_an_older_sunshines_string_status_is_read(self):
        self.fake = self.serve(new_api=False)
        self.fake.boost = True
        rc, term = self.pair([USER, PASSWORD, "1111", PIN])   # "false", then "true"
        self.assertEqual(rc, 0, term.text)
        self.assertIn("the PIN was wrong", term.text)
        self.assertEqual(len(self.pins()), 2)

    def test_asks_again_for_a_pin_that_isnt_one(self):
        rc, term = self.pair([USER, PASSWORD, "12", "abcd", PIN])
        self.assertEqual(rc, 0)
        self.assertEqual(len(self.pins()), 1)

    def test_wrong_login(self):
        with self.assertRaises(screensetup.BadLogin) as e:
            self.pair([USER, "nope"] * 3)
        self.assertIn("sunshine --creds", str(e.exception))
        self.assertEqual(self.pins(), [])

    def test_wrong_login_then_right(self):
        rc, term = self.pair([USER, "nope", USER, PASSWORD, PIN])
        self.assertEqual(rc, 0)
        self.assertIn("turned those down", term.text)

    def test_wrong_pin(self):
        rc, term = self.pair([USER, PASSWORD, "1111", "2222", "3333"])
        self.assertEqual(rc, 1)
        self.assertEqual(len(self.pins()), 3)
        self.assertIn("the PIN was wrong, or Moonlight stopped waiting", term.text)
        self.assertIn("not paired", term.text)

    def test_nothing_waiting(self):
        self.fake.pending = []
        rc, term = self.pair([USER, PASSWORD, PIN, PIN, PIN])
        self.assertEqual(rc, 1)
        self.assertEqual(self.pins(), [])
        self.assertIn("no pairing waiting", term.text)

    def test_picks_the_tv_among_several(self):
        self.fake.pending = [{"id": "f" * 32, "name": "", "address": "192.0.2.99"}, self.fake.pending[0]]
        rc, term = self.pair([USER, PASSWORD, PIN])
        self.assertEqual(rc, 0, term.text)
        self.assertEqual(self.pins()[0][3]["pairing_id"], "0123456789abcdef0123456789abcdef")

    def test_makes_a_login_when_sunshine_has_none(self):
        self.fake.login = None
        rc, term = self.pair(["y", "", PASSWORD, PASSWORD, PIN])
        self.assertEqual(rc, 0, term.text)
        made = [r for r in self.fake.requests if r[1] == "/api/password"]
        self.assertEqual(len(made), 1)
        self.assertIsNone(made[0][2])   # no Authorization: there was no login
        self.assertEqual(made[0][3]["newPassword"], PASSWORD)
        self.assertNotIn(PASSWORD, term.text)

    def test_no_login_and_no(self):
        self.fake.login = None
        with self.assertRaises(screensetup.NoLogin):
            self.pair(["n"])
        self.assertFalse(any(r[1] == "/api/password" for r in self.fake.requests))

    def test_sunshine_not_running(self):
        self.fake.close()
        with self.assertRaises(screensetup.NotRunning) as e:
            self.pair([USER, PASSWORD, PIN])
        self.assertIn("journalctl --user -u tv-sunshine", str(e.exception))

    def test_refused_connection(self):
        # Listening when checked, gone by the call
        api = screensetup.Sunshine(self.fake.port, self.sun / "credentials" / "cacert.pem")
        self.fake.close()
        with self.assertRaises(screensetup.NotRunning):
            api.clients()

    def test_timeout(self):
        self.fake.pin_delay = 2
        with mock.patch.object(screensetup, "PIN_TIMEOUT", 0.5):
            with self.assertRaises(screensetup.SunshineError) as e:
                self.pair([USER, PASSWORD, PIN])
        self.assertIn("didn't answer in time", str(e.exception))

    def test_sends_nothing_to_something_else(self):
        """Something other than Sunshine on the port (another certificate) gets nothing."""
        shutil.copy(self.other_cert, self.sun / "credentials" / "cacert.pem")
        with self.assertRaises(screensetup.SunshineError) as e:
            self.pair([USER, PASSWORD, PIN])
        self.assertIn("isn't this Sunshine", str(e.exception))
        self.assertEqual(self.fake.requests, [])

    def test_no_certificate_to_check(self):
        (self.sun / "credentials" / "cacert.pem").unlink()
        with self.assertRaises(screensetup.SunshineError) as e:
            self.pair([USER, PASSWORD, PIN])
        self.assertIn("can't read Sunshine's certificate", str(e.exception))
        self.assertEqual(self.fake.requests, [])

    def test_only_localhost(self):
        conns = []
        real = socket.create_connection

        def spy(address, *a, **kw):
            conns.append(address[0])
            return real(address, *a, **kw)
        with mock.patch.object(socket, "create_connection", spy):
            rc, _ = self.pair([USER, PASSWORD, PIN])
        self.assertEqual(rc, 0)
        self.assertEqual(set(conns), {"127.0.0.1"})

    def test_command_line_end_to_end(self):
        """beam screen pair as run: the PIN and password come on stdin, and appear in no
        command line (its own, or tv-screen's) and nowhere in what it prints."""
        stubs = pathlib.Path(self.tmp.name) / "bin"
        stubs.mkdir()
        log = pathlib.Path(self.tmp.name) / "argv.log"
        for name in ("tv-screen", "sunshine", "beam", "androidtv", "systemctl"):
            f = stubs / name
            f.write_text(f"#!/bin/sh\nprintf '%s\\n' \"$0 $*\" >> '{log}'\n")
            f.chmod(0o755)
        env = os.environ | {"PATH": f"{stubs}:/usr/bin:/bin"}
        p = subprocess.Popen([sys.executable, "-B", str(SHARE / "screensetup.py"), "pair"], env=env,
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        self.fake.client_pid = p.pid
        out, _ = p.communicate(f"{USER}\n{PASSWORD}\n{PIN}\n", timeout=60)
        self.assertEqual(p.returncode, 0, out)
        self.assertIn("paired", out)
        self.assertEqual(log.read_text().split(), [str(stubs / "tv-screen"), "on"])
        for secret in (PASSWORD, PIN):
            self.assertNotIn(secret, no_host(out))
            self.assertNotIn(secret, log.read_text())
            for cmdline in self.fake.cmdlines:
                self.assertNotIn(secret.encode(), cmdline)
        if sys.platform.startswith("linux"):
            self.assertTrue(self.fake.cmdlines, "the client's command line wasn't seen")


class UsageTests(unittest.TestCase):
    def test_usage(self):
        with mock.patch("sys.stderr"):
            self.assertEqual(screensetup.main([]), 2)
            self.assertEqual(screensetup.main(["pair", "1234"]), 2)

    def test_port_closed_between_checks(self):
        s = socket.socket()
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
        s.close()
        with mock.patch.object(screensetup, "START_WAIT", 0):
            self.assertFalse(screensetup.wait_listening(port, 0))


if __name__ == "__main__":
    unittest.main()
