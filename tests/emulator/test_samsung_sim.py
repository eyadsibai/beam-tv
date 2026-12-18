"""beam against the Samsung Tizen simulator (tests/sim/samsungtv_sim.py).

The simulator speaks the server side of the remote control WebSocket and REST API as
samsungtvws implements it, plus the DLNA RenderingControl Samsung TVs use for volume,
so this tests Beam's side end to end: pairing and the token, keys, apps, standby and
Wake-on-LAN. It doesn't test Samsung's firmware. Opt-in: see livingroom.py.
"""
import json
import os
import re
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import livingroom as lr  # noqa: E402

PORT = 9197  # the simulator's DLNA and /_sim/ endpoints


def state():
    return lr.sim_state(lr.SAMSUNG, PORT)


def sim(**changes):
    return lr.sim_set(lr.SAMSUNG, PORT, **changes)


@lr.mark
class SamsungSimTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        lr.need(lr.SAMSUNG)
        cls.home = lr.Home()
        cls.home.beam("setup", lr.SAMSUNG, check=True, timeout=120)

    @classmethod
    def tearDownClass(cls):
        sim(pairing="accept", power="on", list_apps=True)
        cls.home.cleanup()

    def setUp(self):
        sim(clear=True, pairing="accept", power="on", list_apps=True, app="")

    def tv(self, *args, **kw):
        return self.home.beam("tv", *args, **kw)

    def test_setup_paired_with_a_private_token(self):
        token = self.home.config / "beam" / "keys" / "samsung.samsung-token"
        self.assertEqual(token.stat().st_mode & 0o777, 0o600)
        self.assertRegex(token.read_text(), r"^\d{8}$")
        conf = (self.home.config / "beam" / "config").read_text()
        self.assertIn(f"samsung {lr.SAMSUNG} mac=02:00:00:00:00:30", conf)  # the wifiMac, for Wake-on-LAN
        # The token gets in without asking again
        prompts = state()["prompts"]
        self.tv("key", "UP", check=True)
        self.assertEqual(state()["prompts"], prompts)

    def test_refused_pairing_keeps_the_old_token(self):
        token = self.home.config / "beam" / "keys" / "samsung.samsung-token"
        before = token.read_text()
        sim(pairing="deny")
        p = self.tv("pair")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("pairing failed", p.stderr)
        self.assertEqual(token.read_text(), before)

    def test_status_and_volume(self):
        self.tv("vol", "27", check=True)
        self.tv("vol", "up", check=True)
        out = self.tv("status", check=True).stdout
        self.assertIn("[TV] Samsung Q60 Series (55) QE55Q60AAUXXU", out)
        self.assertIn("power:   on", out)
        self.assertIn("volume: 28", out)
        self.tv("mute", check=True)
        self.assertTrue(state()["muted"])
        self.tv("unmute", check=True)
        self.assertFalse(state()["muted"])
        tv = json.loads(self.home.beam("status", "--json", check=True).stdout)["tv"]
        self.assertEqual((tv["backend"], tv["on"], tv["volume"]), ("samsung", True, 28))

    def test_keys_and_inputs(self):
        self.home.beam("tv", "key", "up", "back", "volumeup", check=True)
        self.tv("input", "2", check=True)
        self.tv("pause", check=True)
        self.assertEqual(state()["keys"], ["KEY_UP", "KEY_RETURN", "KEY_VOLUP", "KEY_HDMI2", "KEY_PAUSE"])
        self.assertEqual(state()["source"], "HDMI2")

    def test_apps(self):
        self.assertIn("Prime Video", self.tv("apps", check=True).stdout)
        p = self.tv("app", "netflix", check=True)
        self.assertIn("launched Netflix", p.stdout)
        self.assertEqual(p.stderr, "")  # nothing about unverified HTTPS: TVs' certificates are self-signed
        self.assertEqual(state()["launches"][-1], {"appId": "3201907018807", "via": "rest"})
        self.tv("youtube", "https://youtu.be/dQw4w9WgXcQ", check=True)
        self.assertEqual(state()["launches"][-1],
                         {"appId": "111299001912", "action_type": "DEEP_LINK", "metaTag": "v=dQw4w9WgXcQ"})
        self.tv("open", "https://example.com/", check=True)
        self.assertEqual(state()["launches"][-1],
                         {"appId": "org.tizen.browser", "action_type": "NATIVE_LAUNCH", "metaTag": "https://example.com/"})

    def test_apps_when_the_tv_wont_list_them(self):
        sim(list_apps=False)
        out = self.tv("apps", check=True, timeout=60).stdout
        # The IDs Beam knows (core/internal/shared/apps), not the TV's: Spotify isn't installed on the simulator
        self.assertIn("org.tizen.browser", out)
        self.assertIn("Spotify", out)

    def test_standby_and_wake_on_lan(self):
        self.tv("off", check=True)
        self.assertEqual(state()["power"], "standby")
        self.assertIn("already off", self.tv("off", check=True).stdout)  # KEY_POWER is a toggle: not sent again
        self.assertEqual(state()["keys"].count("KEY_POWER"), 1)
        down = self.tv("status")
        self.assertEqual(down.returncode, 1)
        self.assertIn("power:   standby", down.stdout)
        self.assertIn("wake packet sent", self.tv("on", check=True).stdout)
        lr.wait_for(lambda: state()["power"] == "on", what="Wake-on-LAN to wake it")
        self.assertIn("already on", self.tv("on", check=True).stdout)

    def test_find(self):
        out = self.tv("find", check=True, timeout=120).stdout   # as beam discover
        # One line has all three; "(set up as samsung)" follows them, as setUpClass set it up
        self.assertRegex(out, rf"(?m)^{re.escape(lr.SAMSUNG)} +samsung .*\bQE55Q60AAUXXU\b")


if __name__ == "__main__":
    unittest.main()
