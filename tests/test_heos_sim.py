"""The HEOS simulator (tests/sim/heos_sim.py) checked on its own, over its CLI on 127.0.0.1:
the players /_sim/set gives it are the ones that answer, removed or added."""
import json
import os
import pathlib
import socket
import sys
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent / "contract"))
import speaker_harness  # noqa: E402


class HeosSimPlayers(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.sim = speaker_harness.HeosSim()

    @classmethod
    def tearDownClass(cls):
        cls.sim.stop()

    def setUp(self):
        self.sim.reset()

    def ask(self, command):
        """One CLI command; its answer's heos part and payload."""
        with socket.create_connection((self.sim.host, self.sim.port), timeout=5) as s:
            s.sendall(f"heos://{command}\r\n".encode())
            buf = b""
            while b"\r\n" not in buf:
                chunk = s.recv(65536)
                if not chunk:
                    break
                buf += chunk
        reply = json.loads(buf.split(b"\r\n", 1)[0])
        return reply["heos"], reply.get("payload")

    def test_a_removed_player_is_refused_and_loses_its_state(self):
        self.assertEqual(self.ask("player/get_volume?pid=77")[0]["message"], "pid=77&level=10")
        self.sim.set(players=[{"name": "Den", "pid": -1234, "ip": "127.0.0.1"}])
        head, _ = self.ask("player/get_volume?pid=77")
        self.assertEqual((head["result"], head["message"]), ("fail", "eid=2&text=ID Not Valid&pid=77"))
        self.assertEqual(self.ask("player/set_mute?pid=77&state=on")[0]["result"], "fail")
        st = self.sim.state()
        self.assertEqual((st["volume"], st["muted"]), ({"-1234": 30}, {"-1234": False}))
        self.assertEqual([p["pid"] for p in self.ask("player/get_players")[1]], [-1234])

    def test_an_added_player_answers(self):
        self.sim.set(players=[*self.sim.state()["players"], {"name": "Study", "pid": 5, "ip": "192.0.2.5"}])
        self.assertEqual(self.ask("player/get_volume?pid=5")[0]["message"], "pid=5&level=20")
        self.assertEqual(self.ask("player/set_volume?pid=5&level=44")[0]["result"], "success")
        self.assertEqual(self.ask("player/get_mute?pid=5")[0]["message"], "pid=5&state=off")
        self.assertEqual(self.sim.state()["volume"], {"-1234": 30, "77": 10, "5": 44})
        self.sim.set(volume={"5": 7}, muted={"5": True})   # and /_sim/set reaches it
        self.assertEqual(self.ask("player/get_mute?pid=5")[0]["message"], "pid=5&state=on")

    def test_state_for_a_player_not_there_is_refused(self):
        status, body = self.sim.request("POST", "/_sim/set", json.dumps({"volume": {"99": 5}}).encode())
        self.assertEqual(status, 400, body)
        self.assertNotIn("99", self.sim.state()["volume"])


if __name__ == "__main__":
    unittest.main()
