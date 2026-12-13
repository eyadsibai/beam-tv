"""beam tv (beam-core's LG commands) and beam against the LG webOS simulator (tests/sim/lgtv_sim.py).

The simulator speaks the server side of SSAP as the public client libraries implement
it, so this tests Beam's side of the protocol end to end: pairing, requests and
subscriptions, the pointer socket, Wake-on-LAN. It doesn't test LG's firmware.
Opt-in: see livingroom.py.
"""
import base64
import json
import os
import struct
import socket
import subprocess
import sys
import time
import unittest
import urllib.error
import urllib.request
import zlib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import livingroom as lr  # noqa: E402

PORT = 1817  # the simulator's description and /_sim/ endpoints
MAC = "02:00:00:00:00:20"
SCREEN = [24, 32, 48]  # the simulator's default screenshot colour


def state():
    return lr.sim_state(lr.LG, PORT)


def sim(**changes):
    return lr.sim_set(lr.LG, PORT, **changes)


def png_info(data):
    """(width, height, (r, g, b) of the top-left pixel) of an 8-bit RGB or RGBA PNG, with the
    standard library: the first pixel of the first row is stored as it is whatever the filter."""
    assert data.startswith(b"\x89PNG\r\n\x1a\n"), data[:8]
    pos, idat, size = 8, b"", None
    while pos < len(data):
        n, kind = struct.unpack(">I4s", data[pos:pos + 8])
        body = data[pos + 8:pos + 8 + n]
        if kind == b"IHDR":
            w, h, depth, color = struct.unpack(">IIBB", body[:10])
            assert depth == 8 and color in (2, 6), (depth, color)
            size = (w, h)
        elif kind == b"IDAT":
            idat += body
        pos += 12 + n
    raw = zlib.decompress(idat)
    return (*size, tuple(raw[1:4]))


def solid_png(w, h, rgb):
    """A PNG of one colour, with the standard library."""
    def chunk(kind, body):
        return struct.pack(">I", len(body)) + kind + body + struct.pack(">I", zlib.crc32(kind + body))
    rows = (b"\0" + bytes(rgb) * w) * h
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


class Ssap:
    """A bare SSAP client on the simulator's plain port 3000, with the standard library, for
    the calls beam-core doesn't make: registers (the simulator accepts), then request() replies."""

    def __init__(self):
        self.sock = socket.create_connection((lr.LG, 3000), timeout=10)
        key = base64.b64encode(os.urandom(16)).decode()
        self.sock.sendall((f"GET / HTTP/1.1\r\nHost: {lr.LG}:3000\r\nUpgrade: websocket\r\n"
                           f"Connection: Upgrade\r\nSec-WebSocket-Key: {key}\r\n"
                           "Sec-WebSocket-Version: 13\r\n\r\n").encode())
        head = b""
        while b"\r\n\r\n" not in head:
            head += self.read(1)  # raises when the simulator hangs up, instead of spinning
        assert head.startswith(b"HTTP/1.1 101"), head
        self.n = 0
        self.send({"type": "register", "id": "reg", "payload": {"pairingType": "PROMPT"}})
        while self.recv()["type"] != "registered":
            pass

    def send(self, msg):
        data = json.dumps(msg).encode()
        mask = os.urandom(4)
        n = len(data)
        head = bytes([0x81]) + (bytes([0x80 | n]) if n < 126 else bytes([0x80 | 126]) + struct.pack(">H", n))
        self.sock.sendall(head + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

    def read(self, n):
        out = b""
        while len(out) < n:
            chunk = self.sock.recv(n - len(out))
            if not chunk:
                raise ConnectionError("the simulator hung up")
            out += chunk
        return out

    def recv(self):
        b0, b1 = self.read(2)
        n = b1 & 0x7F
        if n == 126:
            n = struct.unpack(">H", self.read(2))[0]
        elif n == 127:
            n = struct.unpack(">Q", self.read(8))[0]
        data = self.read(n)
        return json.loads(data) if b0 & 0x0F == 1 else self.recv()

    def request(self, uri, payload=None):
        self.n += 1
        mid = f"req{self.n}"
        self.send({"type": "request", "id": mid, "uri": uri, **({"payload": payload} if payload else {})})
        while (msg := self.recv()).get("id") != mid:
            pass
        return msg

    def close(self):
        self.sock.close()


@lr.mark
class LGSimTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        lr.need(lr.LG)
        cls.home = lr.Home()
        cls.home.add_tv("living", "lg", lr.LG, f"mac={MAC}")

    @classmethod
    def tearDownClass(cls):
        sim(pairing="accept", power="on", keyboard=False)
        cls.home.cleanup()

    def setUp(self):
        sim(clear=True, pairing="accept", power="on", keyboard=False, text="", app="com.webos.app.livetv",
            screenshot=SCREEN, sound_output="tv_speaker", stall_handshakes=0)

    def lgtv(self, *args, **kw):
        return self.home.run("beam", "tv", *args, **kw)   # beam-core's, beside beam

    def test_setup_pairs_once_and_keeps_the_key_private(self):
        home = lr.Home()
        try:
            prompts = state()["prompts"]
            p = home.beam("setup", lr.LG, check=True, timeout=120)
            self.assertIn("LG webOS: full control", p.stdout)
            self.assertEqual(state()["prompts"], prompts + 1)
            key = home.config / "beam" / "keys" / "lg.lg-client-key"
            self.assertEqual(key.stat().st_mode & 0o777, 0o600)
            secret = key.read_text().strip()
            self.assertNotIn(secret, p.stdout + p.stderr)
            # The saved key gets in without asking again
            home.beam("status", check=True)
            self.assertEqual(state()["prompts"], prompts + 1)
        finally:
            home.cleanup()

    def test_refused_pairing_says_so(self):
        home = lr.Home()
        try:
            home.add_tv("tv", "lg", lr.LG)
            sim(pairing="deny")
            p = home.run("beam", "tv", "status")
            self.assertNotEqual(p.returncode, 0)
            self.assertIn("pairing refused: 403 User denied access", p.stderr)
            self.assertFalse((home.config / "beam" / "keys" / "tv.lg-client-key").exists())
        finally:
            home.cleanup()

    def test_status_volume_and_mute(self):
        self.lgtv("vol", "33", check=True)
        self.lgtv("vol", "up", check=True)
        self.assertEqual(state()["volume"], 34)
        self.lgtv("mute", check=True)
        out = self.lgtv("status", check=True).stdout
        self.assertIn("power:   Active", out)
        self.assertIn("app:     com.webos.app.livetv", out)
        self.assertIn("volume:  34 (muted)", out)
        self.lgtv("unmute", check=True)
        self.assertFalse(state()["muted"])
        tv = json.loads(self.home.beam("status", "--json", check=True).stdout)["tv"]
        self.assertEqual((tv["backend"], tv["reachable"], tv["on"], tv["volume"]), ("lg", True, True, 34))

    def test_apps_launch_with_params_and_close(self):
        apps = self.lgtv("apps", check=True).stdout
        self.assertIn("youtube.leanback.v4", apps)
        self.lgtv("app", "netflix", check=True)
        self.assertEqual(self.lgtv("foreground", check=True).stdout.strip(), "netflix")
        self.lgtv("app", "plex", "--params", '{"contentTarget": "x"}', check=True)
        self.assertEqual(state()["launches"][-1], {"id": "cdp-30", "params": {"contentTarget": "x"}})
        # webOS itself shows Home; Beam opened Plex over Netflix, so beam tv close goes back there
        self.assertIn("back to Netflix", self.lgtv("close", "plex", check=True).stdout)
        self.assertEqual(state()["app"], "netflix")
        self.lgtv("app", "plex", check=True)
        self.lgtv("close", "--home", "plex", check=True)
        self.assertEqual(state()["app"], "com.webos.app.home")   # --home: what webOS does
        bad = self.lgtv("app", "com.example.nothere")
        self.assertNotEqual(bad.returncode, 0)
        self.assertIn("app failed", bad.stderr)

    def test_system_apps_launch_by_id_but_arent_launch_points(self):
        # As on a real TV: Home, Live TV and the inputs aren't in the launch points, so a
        # name doesn't find them (beam tv app hdmi 1 fails today, see #91), but their ids launch
        apps = self.lgtv("apps", check=True).stdout
        for system in ("com.webos.app.home", "com.webos.app.livetv", "com.webos.app.hdmi1"):
            self.assertNotIn(system, apps)
        for name in (("home",), ("hdmi", "1")):
            p = self.lgtv("app", *name)
            self.assertNotEqual(p.returncode, 0)
            self.assertIn("no app matching", p.stderr)
        self.lgtv("app", "com.webos.app.hdmi1", check=True)
        self.assertEqual(state()["app"], "com.webos.app.hdmi1")

    def test_inputs(self):
        listed = dict(line.split(None, 1) for line in self.lgtv("input", check=True).stdout.splitlines())
        self.assertIn("(nothing connected)", listed["HDMI_3"])
        self.assertNotIn("(nothing connected)", listed["HDMI_2"])
        # Plugged in but connected: false, as real firmware reports an input in use: something
        # is there (hdmiPlugIn), so beam tv doesn't say nothing is (#92)
        self.assertIn("Game Console", listed["HDMI_1"])
        self.assertNotIn("(nothing connected)", listed["HDMI_1"])
        try:
            sim(inputs={"HDMI_1": {"hdmiPlugIn": False}})  # unplugged
            listed = self.lgtv("input", check=True).stdout
            self.assertIn("(nothing connected)", next(x for x in listed.splitlines() if x.startswith("HDMI_1")))
        finally:
            sim(inputs={"HDMI_1": {"hdmiPlugIn": True}})
        self.assertIn("switched to HDMI_2 (PC)", self.lgtv("input", "2", check=True).stdout)
        self.assertEqual(state()["app"], "com.webos.app.hdmi2")

    def test_keys_go_through_the_pointer_socket(self):
        self.home.beam("tv", "key", "home", "UP", "ENTER", check=True)
        self.assertEqual(state()["keys"], ["HOME", "UP", "ENTER"])
        self.assertEqual(state()["app"], "com.webos.app.home")

    def test_typing_warns_when_the_keyboard_is_closed(self):
        p = self.lgtv("type", "hello", check=True)
        self.assertIn("system keyboard isn't open", p.stderr)
        sim(keyboard=True)
        p = self.lgtv("type", "--enter", " world", check=True)
        self.assertEqual(p.stderr, "")
        self.assertEqual(state()["text"], "hello world")
        self.assertIn("ENTER", state()["keys"])

    def test_toast_media_and_screen(self):
        self.lgtv("notify", "dinner", "is", "ready", check=True)
        self.lgtv("pause", check=True)
        self.lgtv("ff", check=True)
        self.lgtv("screen", "off", check=True)
        s = state()
        self.assertEqual(s["toasts"], ["dinner is ready"])
        self.assertEqual(s["media"], ["pause", "fastForward"])
        self.assertEqual(s["power"], "Screen Off")
        self.lgtv("screen", "on", check=True)
        self.assertEqual(state()["power"], "Active")

    def test_off_then_wake_on_lan(self):
        self.lgtv("off", check=True)
        lr.wait_for(lambda: state()["power"] == "off", what="the TV to turn off")
        down = self.lgtv("status")
        self.assertNotEqual(down.returncode, 0)
        self.assertIn("not reachable", down.stderr)
        self.assertIn("wake packet sent", self.home.beam("tv", "on", check=True).stdout)
        lr.wait_for(lambda: state()["power"] == "Active", what="Wake-on-LAN to wake it")
        lr.wait_for(lambda: self.home.beam("wait-tv", "10").returncode == 0, what="beam wait-tv")
        self.lgtv("status", check=True)

    def test_shot_saves_the_screen(self):
        sim(screenshot=[200, 30, 30])
        out = self.home.dir / "tv.png"
        p = self.lgtv("shot", out, check=True)
        self.assertEqual(p.stdout.strip(), str(out))
        self.assertEqual(p.stderr, "")
        w, h, rgb = png_info(out.read_bytes())
        self.assertEqual((w, h), (960, 540))
        for got, want in zip(rgb, (200, 30, 30), strict=True):
            self.assertLessEqual(abs(got - want), 2, rgb)
        self.assertEqual((state()["shots"], state()["fetches"]), (1, 1))
        # Protected video comes back black, and beam tv says why
        sim(screenshot=[0, 0, 0])
        p = self.lgtv("shot", out, check=True)
        self.assertIn("the screenshot is black", p.stderr)
        self.assertEqual(png_info(out.read_bytes())[2], (0, 0, 0))
        # An image of the test's own, served as it is
        sim(screenshot=base64.b64encode(solid_png(4, 2, (1, 2, 3))).decode())
        self.lgtv("shot", out, check=True)
        self.assertEqual(png_info(out.read_bytes()), (4, 2, (1, 2, 3)))
        with self.assertRaises(urllib.error.HTTPError) as bad:
            sim(screenshot="not an image")
        bad.exception.close()
        self.assertEqual(bad.exception.code, 400)

    def test_settings_the_sim_cant_take_get_a_400(self):
        # A body that isn't an object, and inputs of the wrong shape, are refused whole
        # (1e309 parses as infinity, which no count or colour can be)
        for body in ("[]", '"on"', '{"inputs": true}', '{"inputs": {"HDMI_1": true}}',
                     '{"stall_handshakes": 1e309}', '{"screenshot": [1e309, 0, 0]}'):
            with self.subTest(body=body):
                req = urllib.request.Request(f"http://{lr.LG}:{PORT}/_sim/set", data=body.encode(),
                                             headers={"Content-Type": "application/json"})
                with self.assertRaises(urllib.error.HTTPError) as bad:
                    urllib.request.urlopen(req, timeout=5).close()
                bad.exception.close()
                self.assertEqual(bad.exception.code, 400)

    def test_a_screenshot_keeps_the_screen_it_captured(self):
        # Capture red, then set the screen to blue: the first imageUri is still red
        sim(screenshot=[255, 0, 0])
        tv = Ssap()
        try:
            uri = tv.request("ssap://tv/executeOneShot")["payload"]["imageUri"]
        finally:
            tv.close()
        sim(screenshot=[0, 0, 255])
        with urllib.request.urlopen(uri, timeout=5) as r:
            red = r.read()
        sim(screenshot=[255, 0, 0])
        tv = Ssap()
        try:
            again = tv.request("ssap://tv/executeOneShot")["payload"]["imageUri"]
        finally:
            tv.close()
        with urllib.request.urlopen(again, timeout=5) as r:
            self.assertEqual(r.read(), red)

    def test_grid_typing_reads_the_screenshot(self):
        # Plex on screen, but no letter grid in its screenshot: beam-core fetches and reads the
        # image, finds no grid, and says so without pressing anything
        sim(app="cdp-30")
        p = self.lgtv("gridtype", "abc")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("open Plex's search first", p.stderr)
        s = state()
        self.assertGreaterEqual(s["fetches"], 1)
        self.assertEqual(s["fetches"], s["shots"])
        self.assertEqual(s["keys"], [])

    def test_a_dropped_handshake_costs_the_stagger_not_a_timeout(self):
        # A real TV now and then takes a connection and never answers its handshake (#96):
        # beam-core races a second attempt after 1.5 s instead of waiting out a 6 s timeout
        sim(stall_handshakes=1)
        t = time.monotonic()
        p = self.lgtv("status", env={"LGTV_DEBUG": "1"}, check=True)
        took = time.monotonic() - t
        self.assertIn("power:   Active", p.stdout)
        self.assertIn("attempt 2 of 2 won", p.stderr)
        self.assertLess(took, 4.5, p.stderr)  # 1.5 s stagger, uv and pairing included; 6+ without it
        s = state()
        self.assertEqual((s["stalled"], s["stall_handshakes"]), (1, 0))

    def test_the_real_tvs_read_only_calls(self):
        tv = Ssap()
        try:
            def ok(uri):
                msg = tv.request(uri)
                self.assertEqual(msg["type"], "response", msg)
                self.assertTrue(msg["payload"]["returnValue"], msg)
                return msg["payload"]

            self.lgtv("vol", "20", check=True)
            self.lgtv("mute", check=True)
            st = ok("ssap://audio/getStatus")  # both shapes at once, and mute (not muted) on top
            self.assertEqual((st["volume"], st["mute"]), (20, True))
            self.assertEqual((st["volumeStatus"]["volume"], st["volumeStatus"]["muteStatus"]), (20, True))
            self.lgtv("unmute", check=True)
            self.assertEqual(ok("ssap://com.webos.service.apiadapter/audio/getSoundOutput")["soundOutput"],
                             "tv_speaker")
            sim(sound_output="external_arc")
            self.assertEqual(ok("ssap://com.webos.service.apiadapter/audio/getSoundOutput")["soundOutput"],
                             "external_arc")
            self.assertEqual(ok("ssap://audio/getVolume")["volumeStatus"]["soundOutput"], "external_arc")
            info = ok("ssap://system/getSystemInfo")
            self.assertEqual(info["modelName"], "OLED55C1PVA")
            self.assertEqual(set(info), {"returnValue", "features", "receiverType", "modelName",
                                         "serialNumber", "programMode"})
            services = ok("ssap://api/getServiceList")["services"]
            self.assertEqual(len(services), 15)
            self.assertIn({"name": "system.launcher", "version": 1}, services)
            apps = {a["id"]: a for a in ok("ssap://com.webos.applicationManager/listApps")["apps"]}
            self.assertFalse(apps["com.webos.app.home"]["visible"])
            self.assertTrue(apps["netflix"]["visible"])
            lps = ok("ssap://com.webos.applicationManager/listLaunchPoints")
            self.assertEqual(lps["caseDetail"], {"change": []})
            lp = next(x for x in lps["launchPoints"] if x["id"] == "netflix")
            for field in ("systemApp", "relaunch", "unmovable", "icon", "largeIcon", "bgColor", "lptype",
                          "params", "bgImages", "installTime", "tileSize"):
                self.assertIn(field, lp)
            # Refused, as on current firmware, whatever the manifest asks for
            sw = tv.request("ssap://com.webos.service.update/getCurrentSWInformation")
            self.assertEqual((sw["type"], sw["error"], sw["payload"]), ("error", "401 insufficient permissions", {}))
            self.assertIn("404", tv.request("ssap://com.example/nothing")["error"])
        finally:
            tv.close()

    def test_turning_off_says_so_to_subscribers(self):
        p = subprocess.Popen(["beam", "tv", "pipe"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                             text=True, env=self.home.env, cwd=self.home.dir)
        try:
            lines = lr.Lines(p.stdout)
            self.assertIsNotNone(lines.until(lambda raw: json.loads(raw).get("ready"), 20), lines.seen)
            self.lgtv("off", check=True)
            standby = lines.until(lambda raw: json.loads(raw).get("power") == "Active Standby", 20)
            self.assertIsNotNone(standby, lines.seen)
        finally:
            p.kill()
            p.wait()
            p.stdin.close()
            p.stdout.close()
            p.stderr.close()
            sim(power="on")
            lr.wait_for(lambda: state()["power"] == "Active", what="the TV to come back")

    def test_description_is_xml_whatever_the_name(self):
        import urllib.request
        import xml.etree.ElementTree as ET
        try:
            sim(name="Tom & Jerry's <Den> TV", model="OLED<55>&C1")
            with urllib.request.urlopen(f"http://{lr.LG}:{PORT}/description.xml", timeout=5) as r:
                root = ET.fromstring(r.read())
            ns = {"u": "urn:schemas-upnp-org:device-1-0"}
            self.assertEqual(root.find("u:device/u:friendlyName", ns).text, "Tom & Jerry's <Den> TV")
            self.assertEqual(root.find("u:device/u:modelName", ns).text, "OLED<55>&C1")
            found = json.loads(self.home.beam("discover", "--json", check=True).stdout)
            self.assertIn("Tom & Jerry's <Den> TV", [d["name"] for d in found if d["ip"] == lr.LG])
        finally:
            sim(name="[LG] webOS TV OLED55C1PVA", model="OLED55C1PVA")

    def test_pipe_follows_the_tv_and_sends_input(self):
        p = subprocess.Popen(["beam", "tv", "pipe"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                             text=True, env=self.home.env, cwd=self.home.dir)
        try:
            lines = lr.Lines(p.stdout)

            def until(pred):
                line = lines.until(lambda raw: pred(json.loads(raw)), 20)
                if line is None:
                    raise AssertionError(f"pipe said only {lines.seen} (exit status {p.poll()})")
                return json.loads(line)

            until(lambda m: m.get("ready"))
            until(lambda m: m.get("app") == "com.webos.app.livetv")
            sim(app="youtube.leanback.v4")
            until(lambda m: m.get("app") == "youtube.leanback.v4")
            sim(keyboard=True)
            until(lambda m: m.get("keyboard") is True)
            def send(*lines):
                p.stdin.write("".join(line + "\n" for line in lines))
                p.stdin.flush()

            # The pointer socket and SSAP are separate connections: wait for each in turn
            send("key down", "move 5 -3", "click", "scroll 2")
            lr.wait_for(lambda: "DOWN" in state()["keys"] and len(state()["pointer"]) == 3,
                        what="the pointer commands to arrive")
            send("text abc", "del 1", "enter")
            lr.wait_for(lambda: "ENTER" in state()["keys"], what="the typing to arrive")
            s = state()
            self.assertEqual(s["keys"], ["DOWN", "ENTER"])
            self.assertEqual([e["type"] for e in s["pointer"]], ["move", "click", "scroll"])
            self.assertEqual((s["pointer"][0]["dx"], s["pointer"][0]["dy"]), ("5", "-3"))
            self.assertEqual(s["text"], "ab")
        finally:
            p.stdin.close()
            try:
                p.wait(timeout=20)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()
            p.stdout.close()
            p.stderr.close()


if __name__ == "__main__":
    unittest.main()
