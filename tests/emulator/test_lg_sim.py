"""lgtv and beam against the LG webOS simulator (tests/sim/lgtv_sim.py).

The simulator speaks the server side of SSAP as the public client libraries implement
it, so this tests Beam's side of the protocol end to end: pairing, requests and
subscriptions, the pointer socket, Wake-on-LAN. It doesn't test LG's firmware.
Opt-in: see livingroom.py.
"""
import json
import os
import subprocess
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import livingroom as lr  # noqa: E402

PORT = 1817  # the simulator's description and /_sim/ endpoints
MAC = "02:00:00:00:00:20"


def state():
    return lr.sim_state(lr.LG, PORT)


def sim(**changes):
    return lr.sim_set(lr.LG, PORT, **changes)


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
        sim(clear=True, pairing="accept", power="on", keyboard=False, text="", app="com.webos.app.livetv")

    def lgtv(self, *args, **kw):
        return self.home.run("lgtv", *args, **kw)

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
            p = home.run("lgtv", "status")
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
        self.lgtv("close", "plex", check=True)
        self.assertEqual(state()["app"], "netflix")
        bad = self.lgtv("app", "com.example.nothere")
        self.assertNotEqual(bad.returncode, 0)
        self.assertIn("app failed", bad.stderr)

    def test_inputs(self):
        listed = self.lgtv("input", check=True).stdout
        self.assertIn("HDMI_3", listed)
        self.assertIn("(nothing connected)", listed)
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
        p = subprocess.Popen(["lgtv", "pipe"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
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
            for line in ("key down", "move 5 -3", "click", "scroll 2", "text abc", "del 1", "enter"):
                p.stdin.write(line + "\n")
            p.stdin.flush()
            lr.wait_for(lambda: "ENTER" in state()["keys"], what="the pipe's commands to arrive")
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
