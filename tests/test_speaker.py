"""Speakers other than Sonos: Denon/Marantz (HEOS) and Yamaha (MusicCast).

speaker.py is checked against a fake HEOS CLI (TCP) and a fake MusicCast (HTTP) on
127.0.0.1; beam itself against the same fakes, and against a stub `sonos` for the old
BEAM_SONOS config, so nothing here reaches a real speaker."""

import http.server
import io
import json
import os
import pathlib
import shutil
import socket
import socketserver
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.parse
from unittest import mock

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
SHARE = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE))
_SANDBOX = tempfile.mkdtemp(prefix="beam-speaker-tests-")
# Never read the real settings
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")

import discover  # noqa: E402
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from test_sonos import FakeSonos  # noqa: E402 - the Sonos stand-in sonos.py talks to
import speaker  # noqa: E402
import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG, Samsung or Android TV: here, a stand-in that runs
# the lgtv, samsungtv or androidtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


# ---------- a fake HEOS speaker ----------

class FakeHeos:
    """The HEOS CLI on 127.0.0.1: one JSON line per command, as the spec shows them (with
    its padded " player/ get_volume " command names). `mode` makes it misbehave."""

    def __init__(self, players=None):
        self.players = players if players is not None else [
            {"name": "Den", "pid": "-1234", "model": "HEOS 1", "ip": "127.0.0.1"},
            {"name": "Kitchen", "pid": "77", "model": "HEOS 3", "ip": "192.0.2.77"}]
        self.level, self.mute, self.state = {"-1234": 30, "77": 10}, {"-1234": "off", "77": "off"}, "play"
        self.calls, self.mode = [], "ok"
        fake = self

        class Handler(socketserver.StreamRequestHandler):
            def handle(self):
                for raw in self.rfile:
                    line = raw.decode().strip()
                    fake.calls.append(line)
                    out = fake.answer(line)
                    if out is None:
                        time.sleep(2)  # never answers in time
                        return
                    self.wfile.write(out)

        self.server = socketserver.ThreadingTCPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    def answer(self, line):
        url = urllib.parse.urlsplit(line)
        name = url.netloc + url.path
        q = dict(urllib.parse.parse_qsl(url.query))
        if self.mode == "silent":
            return None
        if self.mode == "garbage":
            return b"<html>not heos</html>\r\n"
        if self.mode == "not-an-object":
            return b"[1, 2]\r\n"
        if self.mode == "huge":
            return b"{" + b" " * (speaker.MAX_REPLY + 10)
        pad = " " + name.replace("/", "/ ") + " "

        def reply(message="", payload=None, result="success", command=pad):
            r = {"heos": {"command": command, "result": result, "message": message}}
            if payload is not None:
                r["payload"] = payload
            return (json.dumps(r) + "\r\n").encode()

        pre = b""
        if self.mode == "chatty":  # an event and a "command under process" first
            pre = reply("pid=1&level=5", command="event/player_volume_changed") + reply("command under process")
        if name == "player/get_players":
            return pre + reply(payload=self.players)
        pid = q.get("pid", "")
        if pid not in self.level:
            if self.mode == "nasty-refusal":  # escape codes and a newline in the device's text
                return pre + reply("eid=2&text=Bad\x1b]0;pwned\x07 ID\nNot Valid" + "x" * 500, result="fail")
            return pre + reply("eid=2&text=ID Not Valid&pid=" + pid, result="fail")
        if name == "player/get_volume":
            return pre + reply(f"pid={pid}&level={'loud' if self.mode == 'bad-level' else self.level[pid]}")
        if name == "player/set_volume":
            self.level[pid] = int(q["level"])
            return pre + reply(f"pid={pid}&level={q['level']}")
        if name in ("player/volume_up", "player/volume_down"):
            step = int(q.get("step", 5))
            self.level[pid] = max(0, min(100, self.level[pid] + (step if name.endswith("up") else -step)))
            return pre + reply(f"pid={pid}&step={step}")
        if name == "player/get_mute":
            return pre + reply(f"pid={pid}" if self.mode == "no-mute" else f"pid={pid}&state={self.mute[pid]}")
        if name == "player/set_mute":
            self.mute[pid] = q["state"]
            return pre + reply(f"pid={pid}&state={q['state']}")
        if name == "player/get_play_state":
            return pre + reply(f"pid={pid}&state={self.state}")
        return reply("eid=1&text=Unrecognized Command", result="fail")


class HeosTests(unittest.TestCase):
    def setUp(self):
        self.fake = FakeHeos()
        self.addCleanup(self.fake.close)

    def run_heos(self, cmd, *args, pid=None, timeout=2):
        return speaker.heos("127.0.0.1", cmd, list(args), pid=pid, port=self.fake.port, timeout=timeout)

    def test_volume_get_set_up_down(self):
        self.assertEqual(self.run_heos("volume"), 30)  # the player whose ip this is
        self.run_heos("volume", "45")
        self.assertEqual(self.fake.level["-1234"], 45)
        self.run_heos("up")
        self.assertEqual(self.fake.level["-1234"], 50)
        self.run_heos("down", "2")
        self.assertEqual(self.fake.level["-1234"], 48)
        self.run_heos("up", "30")  # past volume_up's 1-10: set to the sum instead
        self.assertEqual(self.fake.level["-1234"], 78)
        self.run_heos("down", "90")
        self.assertEqual(self.fake.level["-1234"], 0)
        self.assertIn("heos://player/volume_up?pid=-1234&step=5", self.fake.calls)
        self.assertIn("heos://player/set_volume?pid=-1234&level=0", self.fake.calls)

    def test_mute_playback_and_status(self):
        self.assertEqual(self.run_heos("mute"), "off")
        self.run_heos("mute", "on")
        self.assertEqual(self.fake.mute["-1234"], "on")
        self.assertEqual(self.run_heos("playback"), "PLAYING")
        self.fake.state = "pause"
        self.assertEqual(self.run_heos("status"), {"volume": 30, "muted": True, "playback": "PAUSED_PLAYBACK"})

    def test_a_given_pid_skips_the_lookup(self):
        self.assertEqual(self.run_heos("volume", pid="77"), 10)
        self.assertFalse(any("get_players" in c for c in self.fake.calls))

    def test_the_only_player_is_used_and_several_others_need_a_pid(self):
        self.fake.players = [{"name": "Den", "pid": "-1234"}]  # an older CLI without ip
        self.assertEqual(self.run_heos("volume"), 30)
        self.fake.players = [{"name": "A\x1b[2J", "pid": "-1234", "ip": "192.0.2.1"},
                             {"name": "B", "pid": "77", "ip": "192.0.2.2"}]
        with self.assertRaises(speaker.SpeakerError) as e:
            self.run_heos("volume")
        self.assertIn("pid=", str(e.exception))
        self.assertTrue(str(e.exception).isprintable())

    def test_a_host_name_finds_the_player_at_the_address_it_reached(self):
        # get_players lists addresses; the config may name the speaker (den.local, say)
        self.assertEqual(speaker.heos("localhost", "volume", [], port=self.fake.port, timeout=2), 30)
        self.fake.players[0]["ip"] = "192.0.2.9"  # neither the name nor the address: ask for a pid
        with self.assertRaises(speaker.SpeakerError) as e:
            speaker.heos("localhost", "volume", [], port=self.fake.port, timeout=2)
        self.assertIn("pid=", str(e.exception))

    def test_a_player_list_with_odd_addresses_is_not_a_crash(self):
        # ip as a list or an object can't be looked up in a set: it just doesn't match
        self.fake.players = [{"name": "A", "pid": "-1234", "ip": ["127.0.0.1"]},
                             {"name": "B", "pid": "77", "ip": {"a": 1}}]
        with self.assertRaises(speaker.SpeakerError) as e:
            self.run_heos("volume")
        self.assertIn("pid=", str(e.exception))

    def test_status_without_a_mute_state_is_malformed(self):
        self.fake.mode = "no-mute"
        for cmd in ("mute", "status"):
            with self.subTest(cmd=cmd), self.assertRaises(speaker.SpeakerError):
                self.run_heos(cmd)

    def test_events_and_command_under_process_are_skipped(self):
        self.fake.mode = "chatty"
        self.assertEqual(self.run_heos("volume"), 30)

    def test_a_refusal_says_why(self):
        with self.assertRaises(speaker.SpeakerError) as e:
            self.run_heos("volume", pid="5")
        self.assertIn("ID Not Valid", str(e.exception))

    def test_a_refusal_shows_only_printable_text(self):
        self.fake.mode = "nasty-refusal"
        with self.assertRaises(speaker.SpeakerError) as e:
            self.run_heos("volume", pid="5")
        text = str(e.exception)
        self.assertTrue(text.isprintable(), repr(text))
        self.assertIn("ID Not Valid", text)
        self.assertLess(len(text), 300)

    def test_malformed_replies(self):
        for mode in ("garbage", "not-an-object", "bad-level", "huge"):
            with self.subTest(mode=mode):
                self.fake.mode = mode
                with self.assertRaises(speaker.SpeakerError):
                    self.run_heos("volume", pid="-1234")

    def test_no_answer_times_out(self):
        self.fake.mode = "silent"
        start = time.monotonic()
        with self.assertRaises(speaker.SpeakerError) as e:
            self.run_heos("volume", pid="-1234", timeout=0.5)
        self.assertLess(time.monotonic() - start, 1.5)
        self.assertIn("in time", str(e.exception))

    def test_nobody_listening(self):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        with self.assertRaises(speaker.SpeakerError):
            speaker.heos("127.0.0.1", "volume", [], port=port, timeout=1)

    def test_values_are_encoded_as_the_spec_says(self):
        self.assertEqual(speaker._heos_quote("a&b=c%"), "a%26b%3Dc%25")
        self.assertEqual(speaker._heos_fields("pid=1&text=x%26y"), {"pid": "1", "text": "x&y"})


# ---------- a fake MusicCast speaker ----------

class FakeMusicCast:
    """Yamaha Extended Control on 127.0.0.1, volume 0-160 as on many receivers."""

    def __init__(self):
        self.volume, self.mute, self.mode, self.paths = 80, False, "ok", []
        fake = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_GET(self):
                fake.paths.append(self.path)
                if fake.mode == "drip":  # a reply a byte at a time, each well within the timeout
                    body = json.dumps({"response_code": 0, "volume": 80, "mute": False, "pad": "x" * 30}).encode()
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    try:
                        for i in range(len(body)):
                            self.wfile.write(body[i:i + 1])
                            time.sleep(0.05)
                    except OSError:
                        pass
                    return
                code, body, headers = fake.answer(self.path)
                self.send_response(code)
                for k, v in headers.items():
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    def answer(self, path):
        u = urllib.parse.urlsplit(path)
        q = dict(urllib.parse.parse_qsl(u.query))
        ok = lambda d=None: (200, json.dumps({"response_code": 0, **(d or {})}).encode(), {})  # noqa: E731
        if self.mode == "redirect":
            return 302, b"", {"Location": "http://192.0.2.1/elsewhere"}
        if self.mode == "slow":
            time.sleep(2)
        if self.mode == "each-slow":  # every request in time, the command as a whole not
            time.sleep(0.3)
        if self.mode == "garbage":
            return 200, b"<html>", {}
        if self.mode == "huge":
            return 200, b'{"response_code": 0, "x": "' + b"a" * speaker.MAX_REPLY + b'"}', {}
        if self.mode == "refuse":
            return 200, b'{"response_code": 5}', {}
        if self.mode == "no-code":
            return 200, b'{"volume": 3}', {}
        base = "/YamahaExtendedControl/v1/"
        if u.path == base + "system/getFeatures":
            if self.mode == "no-features":
                return ok({"zone": []})
            if self.mode == "zone-not-a-list":
                return ok({"zone": 1})
            if self.mode == "infinite-range":  # json reads 1e400 as inf, which int() can't take
                return 200, b'{"response_code": 0, "zone": [{"id": "main", "range_step": [{"id": "volume", "max": 1e400}]}]}', {}
            if self.mode == "range-not-a-list":
                return ok({"zone": [{"id": "main", "range_step": 1}]})
            return ok({"zone": [{"id": "main", "range_step": [{"id": "volume", "min": 0, "max": 160, "step": 1}]}]})
        if u.path == base + "main/getStatus":
            status = {"power": "on", "volume": self.volume, "mute": self.mute, "max_volume": 160}
            if self.mode == "no-mute":
                del status["mute"]
            return ok(status)
        if u.path == base + "main/setVolume":
            self.volume = int(q["volume"])
            return ok()
        if u.path == base + "main/setMute":
            self.mute = q["enable"] == "true"
            return ok()
        return 404, b"", {}


class MusicCastTests(unittest.TestCase):
    def setUp(self):
        self.fake = FakeMusicCast()
        self.addCleanup(self.fake.close)

    def run_mc(self, cmd, *args, timeout=2, zone="main"):
        return speaker.musiccast("127.0.0.1", cmd, list(args), zone=zone, port=self.fake.port, timeout=timeout)

    def test_volume_is_a_percentage_of_the_devices_range(self):
        self.assertEqual(self.run_mc("volume"), 50)  # 80 of 0-160
        self.run_mc("volume", "25")
        self.assertEqual(self.fake.volume, 40)
        self.run_mc("up")
        self.assertEqual(self.fake.volume, 48)  # 30%
        self.run_mc("down", "10")
        self.assertEqual(self.fake.volume, 32)
        self.run_mc("down", "50")
        self.assertEqual(self.fake.volume, 0)
        self.assertIn("/YamahaExtendedControl/v1/main/setVolume?volume=40", self.fake.paths)

    def test_a_broken_reply_never_puts_escapes_on_the_terminal(self):
        # http.client's BadStatusLine quotes the line the device sent, escapes and all
        srv = socket.socket()
        srv.bind(("127.0.0.1", 0))
        srv.listen(1)
        self.addCleanup(srv.close)

        def answer():
            conn, _ = srv.accept()
            with conn:
                conn.recv(65536)
                conn.sendall(b"\x1b[2J\x1b]0;owned\x07\x9b6n nonsense\r\n\r\n")

        threading.Thread(target=answer, daemon=True).start()
        err = io.StringIO()
        with mock.patch.object(sys, "stderr", err):
            rc = speaker.main(["musiccast", "127.0.0.1", f"port={srv.getsockname()[1]}", "volume"])
        self.assertEqual(rc, 1)
        self.assertIn("can't reach 127.0.0.1 (MusicCast)", err.getvalue())
        self.assertTrue(all(c.isprintable() for c in err.getvalue().rstrip("\n")), repr(err.getvalue()))
        # and what main prints itself, whatever a command returns
        out = io.StringIO()
        with mock.patch.object(speaker, "run", return_value="PLAY\x1b]0;owned\x07ING"), mock.patch.object(sys, "stdout", out):
            speaker.main(["musiccast", "127.0.0.1", "playback"])
        self.assertEqual(out.getvalue(), "PLAY]0;ownedING\n")

    def test_without_features_the_max_volume_is_the_scale(self):
        self.fake.mode = "no-features"
        self.assertEqual(self.run_mc("volume"), 50)

    def test_mute_and_status(self):
        self.assertEqual(self.run_mc("mute"), "off")
        self.run_mc("mute", "on")
        self.assertTrue(self.fake.mute)
        self.assertIn("/YamahaExtendedControl/v1/main/setMute?enable=true", self.fake.paths)
        self.assertEqual(self.run_mc("status"), {"volume": 50, "muted": True, "playback": ""})
        self.run_mc("mute", "off")
        self.assertFalse(self.fake.mute)

    def test_status_without_a_mute_is_malformed(self):
        self.fake.mode = "no-mute"
        self.assertEqual(self.run_mc("volume"), 50)  # the volume doesn't need it
        for cmd in ("mute", "status"):
            with self.subTest(cmd=cmd), self.assertRaises(speaker.SpeakerError):
                self.run_mc(cmd)

    def test_features_that_arent_lists_are_malformed(self):
        for mode in ("zone-not-a-list", "range-not-a-list"):
            with self.subTest(mode=mode):
                self.fake.mode = mode
                with self.assertRaises(speaker.SpeakerError) as e:
                    self.run_mc("volume")
                self.assertIn("isn't a list", str(e.exception))

    def test_an_infinite_range_falls_back_to_the_max_volume(self):
        self.fake.mode = "infinite-range"
        self.assertEqual(self.run_mc("volume"), 50)  # 80 of getStatus's max_volume 160

    def test_bad_zone_is_refused_before_asking(self):
        with self.assertRaises(speaker.SpeakerError):
            self.run_mc("volume", zone="main/../system")
        self.assertEqual(self.fake.paths, [])

    def test_malformed_and_refused_replies(self):
        for mode in ("garbage", "huge", "refuse", "no-code", "redirect"):
            with self.subTest(mode=mode):
                self.fake.mode = mode
                with self.assertRaises(speaker.SpeakerError):
                    self.run_mc("volume")

    def test_redirects_are_not_followed(self):
        self.fake.mode = "redirect"
        with mock.patch.object(speaker.urllib.request, "urlopen") as urlopen, self.assertRaises(speaker.SpeakerError):
            self.run_mc("volume")
        urlopen.assert_not_called()
        self.assertTrue(all(p.startswith("/YamahaExtendedControl/") for p in self.fake.paths))

    def test_a_proxy_in_the_environment_is_not_used(self):
        # A proxy that would refuse everything: the request must still go straight to the speaker
        env = {**os.environ, "http_proxy": "http://127.0.0.1:9", "HTTP_PROXY": "http://127.0.0.1:9"}
        env.pop("no_proxy", None)
        env.pop("NO_PROXY", None)
        r = subprocess.run([sys.executable, "-B", str(SHARE / "speaker.py"), "musiccast", "127.0.0.1",
                            f"port={self.fake.port}", "volume"], capture_output=True, text=True, env=env, timeout=30,
                           check=False)
        self.assertEqual((r.returncode, r.stdout), (0, "50\n"), r.stderr)

    def test_no_answer_times_out(self):
        self.fake.mode = "slow"
        start = time.monotonic()
        with self.assertRaises(speaker.SpeakerError):
            self.run_mc("volume", timeout=0.5)
        self.assertLess(time.monotonic() - start, 1.5)

    def test_one_deadline_for_the_whole_command(self):
        for mode in ("drip", "each-slow"):  # 2 s of trickle; two requests of 0.3 s each
            with self.subTest(mode=mode):
                self.fake.mode = mode
                start = time.monotonic()
                with self.assertRaises(speaker.SpeakerError) as e:
                    self.run_mc("volume", timeout=0.5)
                self.assertLess(time.monotonic() - start, 0.9)
                self.assertIn("in time", str(e.exception))


class SpeakerCliTests(unittest.TestCase):
    def test_help_shows_the_command_syntax(self):
        for argv in ([], ["--help"], ["heos", "192.0.2.5"], ["heos", "192.0.2.5", "zone=main"]):
            with self.subTest(argv=argv), mock.patch("sys.stderr", new_callable=io.StringIO) as err:
                self.assertEqual(speaker.main(argv), 2)
                self.assertIn("python3 speaker.py KIND HOST", err.getvalue())
                self.assertIn("mute [on|off]", err.getvalue())

    def test_bad_input_is_refused_before_any_connection(self):
        with mock.patch.object(speaker.socket, "create_connection") as connect, \
                mock.patch.object(speaker.http.client, "HTTPConnection") as fetch, mock.patch("sys.stderr"):
            for argv in (["heos", "192.0.2.5", "volume", "101"], ["heos", "192.0.2.5", "volume", "-1"],
                         ["heos", "192.0.2.5", "mute", "maybe"], ["heos", "192.0.2.5", "up", "0"],
                         ["musiccast", "192.0.2.5", "down", "101"], ["heos", "192.0.2.5", "pid=x", "volume"],
                         ["heos", "192.0.2.5", "dance"], ["sonos", "192.0.2.5", "volume"],
                         ["musiccast", "192.0.2.5", "port=99999", "volume"], ["heos", "192.0.2.5"]):
                with self.subTest(argv=argv):
                    self.assertEqual(speaker.main(argv), 2)
            for host in ("192.0.2.5/x", "a b", "-oProxy", "host?x", "evil.com@192.0.2.5"):
                with self.subTest(host=host):
                    self.assertEqual(speaker.main(["musiccast", host, "volume"]), 1)
        connect.assert_not_called()
        fetch.assert_not_called()


# ---------- discovery ----------

class DiscoverSpeakerTests(unittest.TestCase):
    def test_classify(self):
        heos = {"st": {"urn:schemas-denon-com:device:ACT-Denon:1"}}
        # A Denon receiver is a MediaRenderer, which used to make it a TV to cast to
        avr = {"manufacturer": "Denon", "av_transport": True}
        self.assertEqual(discover.classify("a", heos, set(), avr), "heos")
        self.assertEqual(discover.classify("a", {}, set(), {"manufacturer": "Marantz", "heos": True}), "heos")
        yamaha = {"manufacturer": "Yamaha Corporation", "av_transport": True, "musiccast": True}
        self.assertEqual(discover.classify("a", {}, set(), yamaha), "musiccast")
        # A Yamaha renderer without the Extended Control block stays what it was
        self.assertEqual(discover.classify("a", {}, set(), {**yamaha, "musiccast": False}), "dlna")
        self.assertEqual(discover.classify("a", {}, set(), {"manufacturer": "Sonos, Inc."}), "sonos")
        self.assertIn("urn:schemas-denon-com:device:ACT-Denon:1", discover.SEARCH_TARGETS)

    def test_describe_spots_heos_and_musiccast(self):
        yamaha = ("<root xmlns:yamaha=\"urn:schemas-yamaha-com:device-1-0\"><device><friendlyName>Study</friendlyName>"
                  "<manufacturer>Yamaha Corporation</manufacturer><serviceList><service>AVTransport</service></serviceList>"
                  "</device><yamaha:X_device><yamaha:X_URLBase>http://192.0.2.5:80/</yamaha:X_URLBase>"
                  "<yamaha:X_serviceList><yamaha:X_service><yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/"
                  "</yamaha:X_yxcControlURL></yamaha:X_service></yamaha:X_serviceList></yamaha:X_device></root>")
        denon = ("<root><device><deviceType>urn:schemas-denon-com:device:ACT-Denon:1</deviceType>"
                 "<friendlyName>Den</friendlyName><manufacturer>Denon</manufacturer></device></root>")
        r = lambda body: mock.MagicMock(**{"__enter__.return_value.read.return_value": body.encode()})  # noqa: E731
        with mock.patch.object(discover._opener, "open", side_effect=[r(yamaha), r(denon)]):
            y = discover.describe("http://192.0.2.5/d.xml", "192.0.2.5")
            d = discover.describe("http://192.0.2.6/d.xml", "192.0.2.6")
        self.assertEqual((y["name"], y["musiccast"], y["heos"]), ("Study", True, False))
        self.assertEqual((d["name"], d["musiccast"], d["heos"]), ("Den", False, True))
        self.assertEqual(discover.classify("192.0.2.5", {}, set(), y), "musiccast")

    def test_discover_lists_speakers_after_tvs(self):
        import ipaddress
        nets = [(ipaddress.ip_network("192.168.8.0/24"), "192.168.8.194")]
        ssdp = {"192.168.8.40": {"location": "http://d", "server": "", "st": {"urn:schemas-denon-com:device:ACT-Denon:1"}},
                "192.168.8.41": {"location": "http://y", "server": "", "st": set()},
                "192.168.8.30": {"location": "http://t", "server": "", "st": set()}}
        descs = {"http://d": {"name": "Den", "manufacturer": "Denon", "av_transport": True},
                 "http://y": {"name": "Study", "manufacturer": "Yamaha Corporation", "av_transport": True, "musiccast": True},
                 "http://t": {"name": "Bravia", "manufacturer": "Sony", "av_transport": True}}
        with mock.patch.object(discover, "local_networks", return_value=nets), \
                mock.patch.object(discover, "ssdp_sweep", return_value=ssdp), \
                mock.patch.object(discover, "port_sweep", return_value={}), \
                mock.patch.object(discover, "describe", side_effect=lambda loc, ip: descs[loc]):
            found = discover.discover()
        self.assertEqual([(d["ip"], d["kind"]) for d in found],
                         [("192.168.8.30", "dlna"), ("192.168.8.40", "heos"), ("192.168.8.41", "musiccast")])
        self.assertFalse(found[1]["can_control"])  # not a TV to control


# ---------- settings ----------

class SpeakerSettingsTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        self.cfg = root / "config"
        self.env = mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": str(self.cfg), "XDG_STATE_HOME": str(root / "state")})
        self.env.start()
        for k in ("BEAM_TV", "BEAM_SONOS", "BEAM_SPEAKER"):
            os.environ.pop(k, None)
        (self.cfg / "beam").mkdir(parents=True)

    def tearDown(self):
        self.env.stop()
        self.tmp.cleanup()

    def write(self, text):
        (self.cfg / "beam" / "config").write_text(text)

    def test_every_kind_of_speaker(self):
        self.write('BEAM_TV=living\nBEAM_TV_living="lg 10.0.0.2 sonos=arc"\nBEAM_TV_den="lg 10.0.0.3 speaker=den"\n'
                   'BEAM_SONOS_arc=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n'
                   'BEAM_SPEAKER_study="yamaha 10.0.0.12 zone=zone2"\nBEAM_SPEAKER_kitchen="sonos 10.0.0.13"\n')
        spk = tvcommon.all_speakers()
        self.assertEqual(spk["arc"], {"name": "arc", "kind": "sonos", "host": "10.0.0.9"})
        self.assertEqual(spk["den"], {"name": "den", "kind": "heos", "host": "10.0.0.11"})
        self.assertEqual(spk["study"], {"name": "study", "kind": "musiccast", "host": "10.0.0.12", "zone": "zone2"})
        self.assertEqual(spk["kitchen"]["kind"], "sonos")
        # The old interface: {name: address}, every kind
        self.assertEqual(tvcommon.speakers(), {"arc": "10.0.0.9", "den": "10.0.0.11", "study": "10.0.0.12",
                                               "kitchen": "10.0.0.13"})
        # The old Sonos config still routes to the Sonos
        self.assertEqual(tvcommon.resolve_speaker(tv=tvcommon.resolve_tv())["kind"], "sonos")
        self.assertEqual(tvcommon.resolve_sonos(tv=tvcommon.resolve_tv()), ("arc", "10.0.0.9"))
        self.assertEqual(tvcommon.resolve_speaker(tv=tvcommon.resolve_tv("den"))["kind"], "heos")
        self.assertEqual(tvcommon.resolve_speaker("stu")["zone"], "zone2")
        self.assertEqual(tvcommon.resolve_speaker("10.0.0.11")["name"], "den")
        self.assertEqual(tvcommon.resolve_speaker("heos:10.0.0.50"), {"name": None, "kind": "heos", "host": "10.0.0.50"})
        self.assertEqual(tvcommon.resolve_speaker("10.0.0.50")["kind"], "sonos")  # an unknown address: a Sonos, as before
        with mock.patch.dict(os.environ, {"BEAM_SPEAKER": "den"}):
            self.assertEqual(tvcommon.resolve_speaker()["name"], "den")
        with mock.patch.dict(os.environ, {"BEAM_SONOS": "study"}):
            self.assertEqual(tvcommon.resolve_speaker()["name"], "study")
        with self.assertRaises(LookupError):
            tvcommon.resolve_speaker("garage")

    def test_a_kind_takes_any_host_name(self):
        self.write("")
        self.assertEqual(tvcommon.resolve_speaker("musiccast:receiver"),
                         {"name": None, "kind": "musiccast", "host": "receiver"})
        self.assertEqual(tvcommon.resolve_speaker("heos:fe80::1")["host"], "fe80::1")
        for bad in ("heos:a b", "heos:-x", "heos:a..b", "heos:"):
            with self.subTest(bad=bad), self.assertRaises(LookupError):
                tvcommon.resolve_speaker(bad)
        # the kinds' other names, in any case, as in BEAM_SPEAKER_ lines
        self.assertEqual(tvcommon.resolve_speaker("Denon:192.0.2.7")["kind"], "heos")
        self.assertEqual(tvcommon.resolve_speaker("yamaha:receiver")["kind"], "musiccast")
        with self.assertRaises(LookupError):  # without a kind, a plain word is still a name
            tvcommon.resolve_speaker("receiver")

    def test_a_name_wins_over_an_address(self):
        self.write("")
        tvcommon.add_speaker("100", "heos", "192.0.2.41")
        self.assertEqual(tvcommon.resolve_speaker("100"), {"name": "100", "kind": "heos", "host": "192.0.2.41"})
        self.assertEqual(tvcommon.resolve_speaker("192.0.2.50"), {"name": None, "kind": "sonos", "host": "192.0.2.50"})

    def test_a_link_the_read_only_config_would_override_is_refused(self):
        self.write('BEAM_TV_living="lg 10.0.0.2 speaker=den"\nBEAM_TV_bed="lg 10.0.0.3"\n'
                   'BEAM_SONOS_arc=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n')
        learned = pathlib.Path(self.tmp.name) / "state" / "beam" / "learned"
        with mock.patch.object(tvcommon, "config_writable", return_value=False):
            for want in ("arc", None):
                with self.subTest(want=want), self.assertRaises(tvcommon.ReadOnlyConfig):
                    tvcommon.link_speaker("living", want)
            self.assertFalse(learned.exists() and "living" in learned.read_text())
            tvcommon.link_speaker("living", "den")  # what the config says already: fine
            tvcommon.link_speaker("bed", "arc")  # the config doesn't link it: the learned file does
            self.assertEqual(tvcommon.linked_speaker(tvcommon.tvs()["bed"]), "arc")

    def test_the_configs_link_wins_whichever_way_either_is_written(self):
        # Linked to a HEOS speaker with the config read-only: the learned file says speaker=den
        self.write('BEAM_TV_living="lg 10.0.0.2"\nBEAM_SONOS_arc=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n')
        with mock.patch.object(tvcommon, "config_writable", return_value=False):
            tvcommon.link_speaker("living", "den")
        self.assertEqual(tvcommon.linked_speaker(tvcommon.tvs()["living"]), "den")
        # Then the config links the Sonos, written sonos=: that wins, and the learned mac stays
        learned = pathlib.Path(self.tmp.name) / "state" / "beam" / "learned"
        learned.write_text(learned.read_text().replace("speaker=den", "speaker=den mac=aa:bb:cc:dd:ee:ff"))
        self.write('BEAM_TV_living="lg 10.0.0.2 sonos=arc"\nBEAM_SONOS_arc=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n')
        tv = tvcommon.tvs()["living"]
        self.assertEqual(tvcommon.linked_speaker(tv), "arc")
        self.assertNotIn("speaker", tv)
        self.assertEqual(tv["mac"], "aa:bb:cc:dd:ee:ff")
        # and the other way round: a learned sonos= loses to the config's speaker=
        self.assertEqual(tvcommon.merge_tv({"sonos": "arc", "mac": "m"}, {"speaker": "den"}), {"mac": "m", "speaker": "den"})
        self.assertEqual(tvcommon.merge_tv({"sonos": "arc"}, {"host": "h"}), {"sonos": "arc", "host": "h"})
        with mock.patch.object(tvcommon, "config_writable", return_value=False), self.assertRaises(tvcommon.ReadOnlyConfig):
            tvcommon.link_speaker("living", "den")  # the config's sonos=arc would win

    def test_a_kind_without_an_address_is_not_an_address(self):
        self.write("BEAM_SPEAKER_den=heos\nBEAM_SPEAKER_arc=10.0.0.9\n")
        self.assertEqual(tvcommon.all_speakers(), {"den": {"name": "den", "kind": "heos"},
                                                   "arc": {"name": "arc", "kind": "sonos", "host": "10.0.0.9"}})

    def test_a_speaker_line_wins_over_a_sonos_line_of_the_same_name(self):
        self.write('BEAM_SONOS_den=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n')
        self.assertEqual(tvcommon.all_speakers(), {"den": {"name": "den", "kind": "heos", "host": "10.0.0.11"}})

    def test_add_and_link_write_the_old_form_for_a_sonos(self):
        self.write("")
        tvcommon.add_tv("living", "lg", "10.0.0.2")
        tvcommon.add_speaker("arc", "sonos", "10.0.0.9")
        tvcommon.add_speaker("den", "denon", "10.0.0.11")
        tvcommon.link_speaker("living", "arc")
        text = (self.cfg / "beam" / "config").read_text()
        self.assertIn("BEAM_SONOS_arc=10.0.0.9\n", text)
        self.assertIn("BEAM_SPEAKER_den='heos 10.0.0.11'\n", text)
        self.assertIn("BEAM_TV_living='lg 10.0.0.2 sonos=arc'\n", text)
        tvcommon.link_speaker("living", "den")
        self.assertEqual(tvcommon.tvs()["living"], {"name": "living", "kind": "lg", "host": "10.0.0.2", "speaker": "den"})
        tvcommon.add_tv("living", "lg", "10.0.0.5")  # a new address keeps the speaker
        self.assertEqual(tvcommon.tvs()["living"]["speaker"], "den")
        tvcommon.link_speaker("living", None)
        self.assertEqual(tvcommon.tvs()["living"], {"name": "living", "kind": "lg", "host": "10.0.0.5"})
        for bad in (("Den", "heos", "10.0.0.1"), ("x", "bose", "10.0.0.1"), ("x", "heos", "10.0.0.1; rm"), ("x", "heos", "")):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                tvcommon.add_speaker(*bad)

    def test_env_for_the_shell(self):
        self.write('BEAM_TV=living\nBEAM_TV_living="lg 10.0.0.2 speaker=study"\n'
                   'BEAM_SPEAKER_study="musiccast 10.0.0.12 zone=zone2"\n')
        out = subprocess.run([sys.executable, "-B", str(SHARE / "tvcommon.py"), "env"], capture_output=True, text=True,
                             check=True).stdout
        self.assertIn("BEAM_SONOS_NAME=study\nBEAM_SONOS_HOST=10.0.0.12\nBEAM_SPEAKER_KIND=musiccast\nBEAM_SPEAKER_OPTS=zone=zone2\n", out)


# ---------- beam ----------

class BeamSpeakerTests(unittest.TestCase):
    """beam vol, mute and status --json against the fakes, with every TV tool a stub."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.tmp.name)
        stubs = self.root / "stubs"
        stubs.mkdir()
        self.log = self.root / "calls"
        for tool in ("lgtv", "samsungtv", "androidtv", "cast", "dlna", "tv-screen", "sonos"):
            (stubs / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{self.log}"\n'
                                      + ("exit 1\n" if tool in ("lgtv", "tv-screen") else "exit 0\n"))
            (stubs / tool).chmod(0o755)
        self.conf = self.root / "config" / "beam" / "config"
        self.conf.parent.mkdir(parents=True)
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(self.root), "XDG_CONFIG_HOME": str(self.root / "config"),
                    "XDG_STATE_HOME": str(self.root / "state"), "PATH": f"{stubs}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_SPEAKER", "BEAM_PYTHON"):
            self.env.pop(var, None)
        self.heos, self.mc, self.sonos = FakeHeos(), FakeMusicCast(), FakeSonos()
        self.addCleanup(self.heos.close)
        self.addCleanup(self.mc.close)
        self.addCleanup(self.sonos.close)
        self.env["BEAM_SONOS_PORT"] = str(self.sonos.port)  # where sonos.py finds the Sonos
        self.conf.write_text(
            'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20 sonos=arc"\n'
            'BEAM_TV_den="lg 192.0.2.21 speaker=den"\nBEAM_TV_study="lg 192.0.2.22 speaker=study"\n'
            'BEAM_TV_desk="cec auto speaker=den"\n'
            "BEAM_SONOS_arc=127.0.0.1\n"
            f'BEAM_SPEAKER_den="heos 127.0.0.1 port={self.heos.port}"\n'
            f'BEAM_SPEAKER_study="musiccast 127.0.0.1 port={self.mc.port}"\n')

    def tearDown(self):
        self.tmp.cleanup()

    def beam(self, *args, ok=True):
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(BIN / "beam"), *args], capture_output=True, text=True, env=self.env, timeout=60,
                           check=False)
        if ok:
            self.assertEqual(r.returncode, 0, r.stderr)
        return r

    def calls(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def test_the_old_sonos_config_still_goes_to_sonos(self):
        # through Beam's own sonos.py (no soco-cli), to the Sonos the TV's sonos= names
        for args, want in [(["vol", "30"], ("SetVolume", {"DesiredVolume": "30"})),
                           (["vol", "up"], ("SetRelativeVolume", {"Adjustment": "5"})),
                           (["vol", "down"], ("SetRelativeVolume", {"Adjustment": "-5"})),
                           (["mute"], ("SetMute", {"DesiredMute": "1"})), (["unmute"], ("SetMute", {"DesiredMute": "0"})),
                           (["sonos", "playback"], ("GetTransportInfo", {})), (["--sonos", "arc", "vol"], ("GetVolume", {}))]:
            with self.subTest(args=args):
                self.sonos.calls.clear()
                self.beam(*args)
                self.assertEqual(self.calls(), [])
                action, got = self.sonos.calls[-1][1:]
                self.assertEqual((action, {k: got.get(k) for k in want[1]}), want)
        self.assertEqual(self.heos.calls, [])

    def setup_with(self, found, *args):
        """beam setup in a copy of the tree whose network discovery finds only `found`."""
        tree = self.root / "tree"
        if not tree.exists():
            (tree / "bin").mkdir(parents=True)
            shutil.copytree(SHARE, tree / "share" / "beam", ignore=shutil.ignore_patterns("__pycache__"))
            shutil.copy2(BIN / "beam", tree / "bin" / "beam")
        (tree / "share" / "beam" / "discover.py").write_text(f"print({json.dumps(json.dumps(found))})\n")
        env = {**self.env, "PATH": f"{tree / 'bin'}{os.pathsep}{self.env['PATH']}"}
        env["PATH"] = os.pathsep.join(p for p in env["PATH"].split(os.pathsep) if not (pathlib.Path(p) / "cec-client").exists())
        return subprocess.run([str(tree / "bin" / "beam"), "setup", *args], capture_output=True, text=True, env=env,
                              stdin=subprocess.DEVNULL, timeout=60, check=False)

    def test_setup_saves_speakers_when_no_tv_answers(self):
        self.conf.write_text('BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\n')
        found = [{"ip": "192.0.2.50", "kind": "heos", "name": "Den"},
                 {"ip": "192.0.2.51", "kind": "musiccast", "name": "Study"}]
        r = self.setup_with(found, "192.0.2.50")  # a speaker's address
        self.assertEqual(r.returncode, 0, r.stderr)
        conf = tvcommon.parse_settings(self.conf.read_text())
        self.assertEqual(conf.get("BEAM_SPEAKER_den"), "heos 192.0.2.50")
        self.assertNotIn("BEAM_SPEAKER_study", conf)
        # the TV already set up gets the link (the only speaker; ask's default is yes)
        self.assertEqual(conf["BEAM_TV_living"], "lg 192.0.2.20 speaker=den")
        # the TV off, only the speakers answer: the new one is saved too
        r = self.setup_with(found)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(tvcommon.parse_settings(self.conf.read_text()).get("BEAM_SPEAKER_study"), "musiccast 192.0.2.51")
        # no speaker and no TV answers: still an error
        r = self.setup_with([])
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("no TV found", r.stderr)

    def test_setup_with_speakers_and_no_tv_set_up(self):
        self.conf.write_text("")
        r = self.setup_with([{"ip": "192.0.2.50", "kind": "heos", "name": "Den"}])
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(tvcommon.parse_settings(self.conf.read_text()).get("BEAM_SPEAKER_den"), "heos 192.0.2.50")
        self.assertIn("No TV is set up yet", r.stdout)

    def test_what_soco_cli_prints_reaches_the_terminal_without_escapes(self):
        # beam sonos passes a command sonos.py doesn't know on to soco-cli, when it's installed
        stub = pathlib.Path(self.env["PATH"].split(os.pathsep)[0]) / "sonos"
        stub.write_text('#!/bin/sh\nprintf \'PLAY\\033]0;owned\\007ING\\n\'\nprintf \'oops\\033[2J\\n\' >&2\nexit 3\n')
        r = self.beam("sonos", "list_queue", ok=False)
        self.assertNotIn("\x1b", r.stdout + r.stderr)
        self.assertEqual(r.returncode, 3)  # soco-cli's status still comes through
        self.assertEqual(r.stdout, "PLAY]0;ownedING\n")
        self.assertEqual(r.stderr, "oops[2J\n")

    def test_soco_cli_runs_unbuffered_so_a_following_command_streams(self):
        # Through sanitize's pipe Python would buffer stdout (track_follow prints for minutes)
        stub = pathlib.Path(self.env["PATH"].split(os.pathsep)[0]) / "sonos"
        stub.write_text('#!/bin/sh\necho "unbuffered=$PYTHONUNBUFFERED"\n')
        env = {k: v for k, v in self.env.items() if k != "PYTHONUNBUFFERED"}
        r = subprocess.run([str(BIN / "beam"), "sonos", "track_follow"], capture_output=True, text=True, env=env,
                           timeout=60, check=False)
        self.assertEqual(r.stdout, "unbuffered=1\n", r.stderr)

    def test_heos_volume_and_mute(self):
        self.assertEqual(self.beam("-t", "den", "vol").stdout, "30\n")
        self.beam("-t", "den", "vol", "42")
        self.assertEqual(self.heos.level["-1234"], 42)
        self.beam("-t", "den", "vol", "up")
        self.assertEqual(self.heos.level["-1234"], 47)
        self.beam("-t", "den", "mute")
        self.assertEqual(self.heos.mute["-1234"], "on")
        self.beam("-s", "den", "unmute")  # -s picks the speaker whatever the TV's link
        self.assertEqual(self.heos.mute["-1234"], "off")
        self.assertEqual(self.calls(), [])  # no Sonos, no TV volume
        r = self.beam("-t", "den", "sonos", "volume", ok=False)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("not a Sonos", r.stderr)

    def test_musiccast_volume_and_mute(self):
        self.assertEqual(self.beam("--speaker", "study", "vol").stdout, "50\n")
        self.beam("-t", "study", "vol", "down")
        self.assertEqual(self.mc.volume, 72)
        self.beam("-t", "study", "mute")
        self.assertTrue(self.mc.mute)

    def test_status_json_reports_the_speaker_under_both_names(self):
        st = json.loads(self.beam("-t", "den", "status", "--json").stdout)
        self.assertEqual(st["speaker"], {"id": "den", "kind": "heos", "host": "127.0.0.1", "reachable": True,
                                         "volume": 30, "muted": False, "playback": "PLAYING"})
        self.assertEqual(st["sonos"], st["speaker"])
        self.assertEqual({s["id"]: s["kind"] for s in st["speakers"]}, {"arc": "sonos", "den": "heos", "study": "musiccast"})
        self.assertEqual({t["id"]: t["speaker"] for t in st["tvs"]},
                         {"living": "arc", "den": "den", "study": "study", "desk": "den"})
        self.assertIn("sleep_in", st["tv"])  # the sleep timer's fields stay
        self.assertTrue(all("sleep_at" in t for t in st["tvs"]))
        st = json.loads(self.beam("status", "--json").stdout)  # the Sonos, through sonos.py
        self.assertEqual((st["sonos"]["kind"], st["sonos"]["volume"]), ("sonos", 30))
        self.heos.mode = "silent"
        st = json.loads(self.beam("-t", "den", "status", "--json").stdout)
        self.assertEqual((st["speaker"]["reachable"], st["speaker"]["volume"]), (False, None))

    def test_a_tv_over_hdmi_cec_can_link_a_speaker(self):
        self.beam("-t", "desk", "vol", "12")
        self.assertEqual(self.heos.level["-1234"], 12)
        self.assertEqual(self.calls(), [])  # not the TV's own volume over CEC
        st = json.loads(self.beam("-t", "desk", "status", "--json").stdout)
        self.assertEqual((st["tv"]["backend"], st["speaker"]["id"], st["speaker"]["volume"]), ("cec", "den", 12))

    def test_a_speaker_that_doesnt_answer_fails_cleanly(self):
        self.mc.mode = "garbage"
        r = self.beam("-t", "study", "vol", "10", ok=False)
        self.assertEqual(r.returncode, 1)
        self.assertIn("isn't MusicCast", r.stderr)

    def test_speakers_lists_the_kinds(self):
        out = self.beam("speakers").stdout
        self.assertRegex(out, r"den\s+heos\s+127\.0\.0\.1")
        self.assertRegex(out, r"arc\s+sonos\s+127\.0\.0\.1")


if __name__ == "__main__":
    unittest.main()
