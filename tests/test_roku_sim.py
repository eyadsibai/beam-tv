"""The Roku simulator (tests/sim/roku_sim.py) checked on its own, over plain HTTP and
unicast SSDP on 127.0.0.1: what it answers is what the rokutv contract tests
(tests/contract/test_roku.py) and the Go port will rely on, so it's pinned here.

These run in the ordinary suite: the simulator is standard library only, picks free ports,
and listens only on 127.0.0.1, so nothing reaches a network.
"""
import os
import socket
import sys
import unittest
import xml.etree.ElementTree as ET

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "sim"))
from simproc import SimProcess  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN


def xml(body):
    return ET.fromstring(body)


class RokuSimTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.sim = SimProcess("roku_sim.py")

    @classmethod
    def tearDownClass(cls):
        cls.sim.stop()

    def setUp(self):
        self.sim.set(clear=True, kind="tv", power="PowerOn", control="enabled", app="", text="", muted=False,
                     volume=20, screensaver=False, apps=None, name=None, ssdp=True,
                     limited_allow=["/", "/query/device-info"])

    def get(self, path):
        return self.sim.request("GET", path)

    def post(self, path):
        return self.sim.request("POST", path, b"")

    def info(self):
        status, headers, body = self.get("/query/device-info")
        self.assertEqual(status, 200)
        self.assertTrue(headers["Content-Type"].startswith("text/xml"))
        return {e.tag: (e.text or "") for e in xml(body)}

    # ----- discovery -----

    def search(self, st, mx=2, wait=3.0):
        """The answer to a unicast M-SEARCH, as {header: value}, or None after `wait` seconds."""
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            s.settimeout(wait)
            msg = (f'M-SEARCH * HTTP/1.1\r\nHost: 239.255.255.250:1900\r\nMan: "ssdp:discover"\r\n'
                   f"ST: {st}\r\nMX: {mx}\r\n\r\n")
            s.sendto(msg.encode(), ("127.0.0.1", self.sim.ssdp_port))
            try:
                data, addr = s.recvfrom(2048)
            except TimeoutError:
                return None
        head = data.decode().split("\r\n")
        self.assertEqual(head[0], "HTTP/1.1 200 OK")
        self.assertEqual(addr[0], "127.0.0.1")
        return {k.strip().lower(): v.strip() for k, _, v in (h.partition(":") for h in head[1:] if h)}

    def test_ssdp_answers_roku_ecp_with_its_ecp_address(self):
        r = self.search("roku:ecp")
        self.assertEqual(r["st"], "roku:ecp")
        self.assertEqual(r["location"], f"http://127.0.0.1:{self.sim.port}/")
        self.assertEqual(r["usn"], "uuid:roku:ecp:X00000SIM001")
        self.assertIn("Roku/", r["server"])
        self.assertIsNotNone(self.search("ssdp:all"))
        self.assertIsNone(self.search("urn:schemas-upnp-org:device:MediaRenderer:1", wait=0.5))
        self.sim.set(ssdp=False)
        self.assertIsNone(self.search("roku:ecp", wait=0.5))

    def test_description(self):
        status, _, body = self.get("/")
        self.assertEqual(status, 200)
        ns = {"u": "urn:schemas-upnp-org:device-1-0"}
        dev = xml(body).find("u:device", ns)
        self.assertEqual(dev.findtext("u:deviceType", namespaces=ns), "urn:roku-com:device:player:1-0")
        self.assertEqual(dev.findtext("u:manufacturer", namespaces=ns), "Roku")
        self.assertEqual(dev.findtext("u:serialNumber", namespaces=ns), "X00000SIM001")

    # ----- device-info -----

    def test_device_info_tv_and_stick(self):
        d = self.info()
        self.assertEqual((d["vendor-name"], d["model-name"], d["is-tv"], d["is-stick"]),
                         ("Roku", "Roku TV", "true", "false"))
        self.assertEqual(d["power-mode"], "PowerOn")
        self.assertEqual(d["user-device-name"], "Living Room Roku TV")
        self.assertEqual(d["serial-number"], "X00000SIM001")
        self.assertIn("tuner-type", d)
        self.sim.set(kind="stick", name="Den")
        d = self.info()
        self.assertEqual((d["model-name"], d["is-tv"], d["is-stick"]), ("Roku Streaming Stick 4K", "false", "true"))
        self.assertEqual(d["user-device-name"], "Den")
        self.assertNotIn("tuner-type", d)

    # ----- apps -----

    def test_apps_active_app_and_icons(self):
        status, _, body = self.get("/query/apps")
        self.assertEqual(status, 200)
        apps = {a.get("id"): (a.text, a.get("type")) for a in xml(body)}
        self.assertEqual(apps["837"], ("YouTube", "appl"))
        self.assertEqual(apps["tvinput.hdmi1"], ("HDMI 1", "tvin"))
        # The home screen: <app>Roku</app> with no id
        app = xml(self.get("/query/active-app")[2]).find("app")
        self.assertEqual((app.text, app.get("id")), ("Roku", None))
        self.sim.set(screensaver=True)
        self.assertIsNotNone(xml(self.get("/query/active-app")[2]).find("screensaver"))
        status, headers, body = self.get("/query/icon/12")
        self.assertEqual((status, headers["Content-Type"]), (200, "image/png"))
        self.assertTrue(body.startswith(b"\x89PNG\r\n\x1a\n"))
        self.assertEqual(self.get("/query/icon/99999")[0], 404)
        # A stick has no inputs; a custom list replaces the apps
        self.sim.set(kind="stick", apps=[{"id": "555", "name": "Test Channel"}])
        apps = {a.get("id"): a.text for a in xml(self.get("/query/apps")[2])}
        self.assertEqual(apps, {"555": "Test Channel"})

    def test_launch_and_youtube_deep_link(self):
        self.assertEqual(self.post("/launch/12")[0], 200)
        app = xml(self.get("/query/active-app")[2]).find("app")
        self.assertEqual((app.get("id"), app.text), ("12", "Netflix"))
        self.assertEqual(xml(self.get("/query/media-player")[2]).get("state"), "close")
        self.assertEqual(self.post("/launch/837?contentId=dQw4w9WgXcQ&mediaType=live")[0], 200)
        self.assertEqual(self.sim.state()["launches"][-1],
                         {"id": "837", "params": {"contentId": "dQw4w9WgXcQ", "mediaType": "live"}})
        player = xml(self.get("/query/media-player")[2])
        self.assertEqual((player.get("state"), player.find("plugin").get("id")), ("play", "837"))
        self.post("/keypress/Play")
        self.assertEqual(xml(self.get("/query/media-player")[2]).get("state"), "pause")
        self.assertEqual(self.post("/launch/424242")[0], 404)
        self.assertEqual(self.get("/launch/12")[0], 405)

    # ----- keys -----

    def test_keys_are_logged_and_move_the_state(self):
        for key in ("Up", "Select", "Back", "Rev", "Fwd", "InstantReplay", "Info"):
            self.assertEqual(self.post(f"/keypress/{key}")[0], 200, key)
        self.post("/keydown/Right")
        self.post("/keyup/Right")
        self.assertEqual(self.sim.state()["keys"],
                         ["Up", "Select", "Back", "Rev", "Fwd", "InstantReplay", "Info", "down:Right", "up:Right"])
        self.assertEqual(self.post("/keypress/NoSuchKey")[0], 400)
        self.assertEqual(self.get("/keypress/Home")[0], 405)
        self.post("/launch/13")
        self.post("/keypress/Home")
        self.assertEqual(self.sim.state()["app"], "")

    def test_volume_has_no_level_over_ecp(self):
        for key in ("VolumeUp", "VolumeUp", "VolumeDown", "VolumeMute"):
            self.post(f"/keypress/{key}")
        st = self.sim.state()
        self.assertEqual((st["volume"], st["muted"]), (21, True))
        self.assertNotIn(b"volume", self.get("/query/device-info")[2].lower())

    def test_typing_with_lit_keys(self):
        for ch in ("h", "%C3%A9", "%20", "x"):
            self.post(f"/keypress/Lit_{ch}")
        self.post("/keypress/Backspace")
        self.assertEqual(self.sim.state()["text"], "hé ")
        self.assertEqual(self.post("/input?query=hello&kind=test")[0], 200)
        self.assertEqual(self.sim.state()["inputs"], [{"query": "hello", "kind": "test"}])

    def test_tv_power_and_inputs(self):
        self.post("/keypress/PowerOff")
        self.assertEqual(self.info()["power-mode"], "DisplayOff")
        self.post("/keypress/Up")   # nothing happens with the screen off, but ECP still answers
        self.post("/keypress/Power")
        self.assertEqual(self.info()["power-mode"], "PowerOn")
        self.post("/keypress/Power")
        self.assertEqual(self.info()["power-mode"], "DisplayOff")
        self.post("/keypress/PowerOn")
        self.assertEqual(self.info()["power-mode"], "PowerOn")
        self.post("/keypress/InputHDMI2")
        app = xml(self.get("/query/active-app")[2]).find("app")
        self.assertEqual((app.get("id"), app.get("type")), ("tvinput.hdmi2", "tvin"))
        self.assertEqual(self.sim.state()["input"], "hdmi2")
        self.post("/keypress/InputTuner")
        self.assertEqual(self.sim.state()["app"], "tvinput.dtv")
        self.post("/keypress/PowerOff")
        self.post("/launch/12")     # launching wakes a Roku TV
        self.assertEqual(self.info()["power-mode"], "PowerOn")

    def test_a_stick_has_no_power_or_inputs(self):
        self.sim.set(kind="stick")
        self.post("/keypress/PowerOff")
        self.post("/keypress/InputHDMI1")
        st = self.sim.state()
        self.assertEqual((st["power"], st["app"]), ("PowerOn", ""))
        self.assertEqual(st["keys"], ["PowerOff", "InputHDMI1"])
        self.assertEqual(self.post("/launch/tvinput.hdmi1")[0], 404)
        status, _, body = self.sim.request("POST", "/_sim/set", b'{"power": "Asleep"}')
        self.assertEqual(status, 400)

    # ----- Control by mobile apps -----

    def test_limited_mode_refuses_control(self):
        self.sim.set(control="limited")
        self.assertEqual(self.info()["power-mode"], "PowerOn")
        for method, path in (("POST", "/keypress/Home"), ("POST", "/launch/12"), ("POST", "/input?a=1"),
                             ("GET", "/query/apps"), ("GET", "/query/active-app"), ("GET", "/query/icon/12")):
            status, _, body = self.sim.request(method, path, b"" if method == "POST" else None)
            self.assertEqual((status, body), (403, b"ECP command not allowed in limited mode."), path)
        st = self.sim.state()
        self.assertEqual((st["keys"], st["launches"], st["forbidden"]), ([], [], 6))
        self.sim.set(limited_allow=["/", "/query/device-info", "/query/active-app"])
        self.assertEqual(self.get("/query/active-app")[0], 200)

    def test_disabled_refuses_everything_but_discovery(self):
        self.sim.set(control="disabled")
        self.assertEqual(self.get("/query/device-info")[0], 403)
        self.assertEqual(self.get("/")[0], 403)
        self.assertEqual(self.post("/keypress/Home")[0], 403)
        self.assertIsNotNone(self.search("roku:ecp"))
        self.assertEqual(self.sim.state()["control"], "disabled")  # the /_sim/ knobs still answer

    def test_requests_are_logged(self):
        self.get("/query/device-info")
        self.post("/keypress/Home")
        self.assertEqual(self.sim.state()["requests"], ["GET /query/device-info", "POST /keypress/Home"])
        self.assertEqual(self.sim.request("POST", "/_sim/set", b"[1]")[0], 400)
        for bad in ('{"kind": []}', '{"volume": "x"}', '{"volume": 1e999}', '{"apps": [1]}', '{"app": 5}',
                    '{"muted": "yes"}', '{"limited_allow": "/"}', "{bad json"):
            self.assertEqual(self.sim.request("POST", "/_sim/set", bad.encode())[0], 400, bad)
        self.assertEqual(self.sim.state()["volume"], 20)   # nothing changed


if __name__ == "__main__":
    unittest.main()
