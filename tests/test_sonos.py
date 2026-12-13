"""Beam's own Sonos client (sonos.py, which replaced soco-cli), against a stand-in speaker
on 127.0.0.1 that answers its UPnP actions as a Sonos does, and `beam vol`, `mute`,
`status` and `sonos` driving it."""
import http.server
import json
import os
import pathlib
import re
import socket
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / ".local" / "share" / "beam"))
import sonos  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG, Samsung or Android TV: here, a stand-in that runs
# the lgtv, samsungtv or androidtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")

BEAM = ROOT / ".local" / "bin" / "beam"


class FakeSonos:
    """Answers RenderingControl and AVTransport on 127.0.0.1, recording each action."""

    def __init__(self):
        self.volume, self.mute, self.state = 30, False, "PLAYING"
        self.calls, self.fail = [], set()
        fake = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_POST(self):
                body = self.rfile.read(int(self.headers["Content-Length"])).decode()
                action = re.search(r'#(\w+)"', self.headers["SOAPACTION"])[1]
                args = dict(re.findall(r"<(\w+)>([^<]*)</\1>", body))
                fake.calls.append((self.path, action, args))
                if action in fake.fail:
                    return self.reply(500, "<s:Fault><detail><UPnPError><errorCode>701</errorCode></UPnPError></detail></s:Fault>")
                out = fake.answer(action, args)
                self.reply(200, f"<u:{action}Response>{out}</u:{action}Response>")

            def reply(self, code, inner):
                data = f'<?xml version="1.0"?><s:Envelope><s:Body>{inner}</s:Body></s:Envelope>'.encode()
                self.send_response(code)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def answer(self, action, args):
        if action == "GetVolume":
            return f"<CurrentVolume>{self.volume}</CurrentVolume>"
        if action == "SetVolume":
            self.volume = int(args["DesiredVolume"])
        elif action == "SetRelativeVolume":
            self.volume = max(0, min(100, self.volume + int(args["Adjustment"])))
            return f"<NewVolume>{self.volume}</NewVolume>"
        elif action == "GetMute":
            return f"<CurrentMute>{int(self.mute)}</CurrentMute>"
        elif action == "SetMute":
            self.mute = args["DesiredMute"] == "1"
        elif action == "GetTransportInfo":
            return (f"<CurrentTransportState>{self.state}</CurrentTransportState>"
                    "<CurrentTransportStatus>OK</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed>")
        return ""

    def close(self):
        self.server.shutdown()
        self.server.server_close()


class SonosClientTests(unittest.TestCase):
    def setUp(self):
        self.fake = FakeSonos()
        patcher = mock.patch.object(sonos, "PORT", self.fake.port)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.addCleanup(self.fake.close)

    def run_cli(self, *args):
        return sonos.run("127.0.0.1", args[0], list(args[1:]))

    def test_volume(self):
        self.assertEqual(self.run_cli("volume"), 30)
        self.assertIsNone(self.run_cli("volume", "45"))
        self.assertEqual(self.fake.volume, 45)
        self.run_cli("volume", "250")  # held to 0-100, as the speaker would
        self.assertEqual(self.fake.volume, 100)
        path, action, args = self.fake.calls[-1]
        self.assertEqual((path, action), ("/MediaRenderer/RenderingControl/Control", "SetVolume"))
        self.assertEqual(args["Channel"], "Master")

    def test_relative_volume_mute_and_playback(self):
        self.run_cli("relative_volume", "-5")
        self.assertEqual(self.fake.volume, 25)
        self.run_cli("relative_volume", "+5")
        self.assertEqual(self.fake.volume, 30)
        self.assertEqual(self.run_cli("mute"), "off")
        self.run_cli("mute", "on")
        self.assertTrue(self.fake.mute)
        self.assertEqual(self.run_cli("mute"), "on")
        self.fake.state = "PAUSED_PLAYBACK"
        self.assertEqual(self.run_cli("playback"), "PAUSED_PLAYBACK")
        self.assertEqual(self.fake.calls[-1][0], "/MediaRenderer/AVTransport/Control")

    def test_status_leaves_out_what_failed(self):
        self.assertEqual(self.run_cli("status"), "volume 30\nmute off\nplayback PLAYING")
        self.fake.fail = {"GetTransportInfo"}
        self.assertEqual(self.run_cli("status"), "volume 30\nmute off")

    def test_errors_and_usage(self):
        self.fake.fail = {"GetVolume"}
        with self.assertRaises(sonos.SonosError) as cm:
            self.run_cli("volume")
        self.assertIn("UPnP error 701", str(cm.exception))
        # volume takes a level, not a step: -5 isn't 0, +5 isn't 5
        for bad in (("volume", "loud"), ("volume", "-5"), ("volume", "+5"), ("mute", "maybe"),
                    ("relative_volume",), ("relative_volume", "x"), ("playback", "x")):
            with self.subTest(args=bad), self.assertRaises(SystemExit):
                self.run_cli(*bad)
        self.assertEqual(sonos.main(["127.0.0.1", "party"]), 2)

    def test_an_odd_reply_is_an_error(self):
        self.fake.answer = lambda action, args: "<CurrentVolume>loud</CurrentVolume>"
        with self.assertRaises(sonos.SonosError):
            sonos.volume("127.0.0.1")
        self.assertIsNone(sonos.run("127.0.0.1", "status", []))  # nothing it could read

    def test_what_the_speaker_says_reaches_the_terminal_without_escapes(self):
        self.fake.state = "PLAY\x1b]0;owned\x07ING"
        self.assertEqual(self.run_cli("playback"), "PLAY]0;ownedING")
        # A reply with a broken status line: http.client's error quotes it, escapes and all
        srv = socket.socket()
        srv.bind(("127.0.0.1", 0))
        srv.listen(1)
        self.addCleanup(srv.close)

        def answer():
            conn, _ = srv.accept()
            with conn:
                conn.recv(65536)
                conn.sendall(b"\x1b[2J\x1b]0;owned\x07 nonsense\r\n\r\n")

        threading.Thread(target=answer, daemon=True).start()
        with mock.patch.object(sonos, "PORT", srv.getsockname()[1]), self.assertRaises(sonos.SonosError) as cm:
            sonos.volume("127.0.0.1")
        self.assertIn("no answer", str(cm.exception))
        self.assertFalse(any(not c.isprintable() for c in str(cm.exception)), str(cm.exception))

    def test_no_speaker_is_an_error_not_a_hang(self):
        self.fake.close()
        with self.assertRaises(sonos.SonosError) as cm:
            sonos.volume("127.0.0.1")
        self.assertIn("no answer", str(cm.exception))


class BeamSonosTests(unittest.TestCase):
    """beam's Sonos commands go to sonos.py; only soco-cli's other commands reach a soco-cli
    `sonos` (here a stub that records what it's asked)."""

    def setUp(self):
        self.fake = FakeSonos()
        self.addCleanup(self.fake.close)
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        root = pathlib.Path(self.tmp.name)
        stubs = root / "bin"
        stubs.mkdir()
        for tool in ("lgtv", "tv-screen"):
            (stubs / tool).write_text("#!/bin/sh\nexit 1\n")
            (stubs / tool).chmod(0o755)
        self.soco = root / "soco-calls"
        (stubs / "sonos").write_text(f'#!/bin/sh\necho "$*" >>"{self.soco}"\n')
        (stubs / "sonos").chmod(0o755)
        (root / "config" / "beam").mkdir(parents=True)
        (root / "config" / "beam" / "config").write_text(
            'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20 sonos=arc"\nBEAM_SONOS_arc=127.0.0.1\n')
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "XDG_RUNTIME_DIR": str(root / "run"),
                    "PATH": f"{stubs}{os.pathsep}{os.environ['PATH']}", "BEAM_SONOS_PORT": str(self.fake.port)}
        for var in ("BEAM_TV", "BEAM_SONOS"):
            self.env.pop(var, None)

    def tearDown(self):
        if self._testMethodName != "test_beam_sonos":
            self.assertFalse(self.soco.exists(), "soco-cli was run")

    def beam(self, *args):
        return subprocess.run([str(BEAM), *args], capture_output=True, text=True, env=self.env,
                              timeout=60, check=False)

    def test_vol_and_mute_go_to_the_linked_sonos(self):
        r = self.beam("vol")
        self.assertEqual((r.returncode, r.stdout.strip()), (0, "30"), r.stderr)
        self.beam("vol", "up")
        self.assertEqual(self.fake.volume, 35)
        self.beam("vol", "12")
        self.assertEqual(self.fake.volume, 12)
        self.beam("mute")
        self.assertTrue(self.fake.mute)
        self.beam("unmute")
        self.assertFalse(self.fake.mute)

    def test_status_json_reads_the_speaker_once_for_all_three(self):
        self.fake.mute, self.fake.state = True, "PAUSED_PLAYBACK"
        r = self.beam("status", "--json")
        self.assertEqual(r.returncode, 0, r.stderr)
        got = json.loads(r.stdout)["sonos"]
        self.assertEqual(got, {"id": "arc", "kind": "sonos", "host": "127.0.0.1", "reachable": True, "volume": 30,
                               "muted": True, "playback": "PAUSED_PLAYBACK"})

    def test_status_json_with_the_speaker_away(self):
        self.fake.close()
        r = self.beam("status", "--json")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(json.loads(r.stdout)["sonos"]["reachable"], False)

    def test_status_text_asks_once(self):
        r = self.beam("status")
        self.assertIn("sonos:   volume 30, PLAYING", r.stdout)
        self.fake.mute = True   # muted, it says so, as for a HEOS or MusicCast speaker
        self.assertIn("sonos:   volume 30, muted, PLAYING", self.beam("status").stdout)
        self.fake.close()
        r = self.beam("status")
        self.assertIn("sonos:   volume ?, ?", r.stdout)

    def test_beam_sonos(self):
        r = self.beam("sonos", "playback")
        self.assertEqual((r.returncode, r.stdout.strip()), (0, "PLAYING"), r.stderr)
        self.assertFalse(self.soco.exists())
        r = self.beam("sonos", "party_mode")  # one of soco-cli's other commands: passed on to it
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.soco.read_text(), "127.0.0.1 party_mode\n")
        r = self.beam("sonos")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("usage: beam sonos", r.stderr)


if __name__ == "__main__":
    unittest.main()
