"""The Roku simulator (tests/sim/roku_sim.py) in scripts/tv-emulator's network, at
192.0.2.40: discovery over SSDP multicast, as `beam setup` and `rokutv find` will search,
and ECP from this computer's address there. tests/test_roku_sim.py covers the endpoints
on 127.0.0.1; this covers what only a network shows. Once rokutv exists (in beam-core),
its `find` and `beam setup` tests join these. Opt-in: see livingroom.py.
"""
import os
import shutil
import socket
import sys
import time
import unittest
import urllib.request
import xml.etree.ElementTree as ET

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import livingroom as lr  # noqa: E402

PORT = 8060  # ECP, and the simulator's /_sim/ endpoints


def state():
    return lr.sim_state(lr.ROKU, PORT)


def sim(**changes):
    return lr.sim_set(lr.ROKU, PORT, **changes)


def msearch(st, dest=("239.255.255.250", 1900), wait=2.5):
    """Every answer to one M-SEARCH sent from this computer's address: [(ip, {header: value})]."""
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(lr.COMPUTER))
        s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_TTL, 2)
        s.bind((lr.COMPUTER, 0))
        s.sendto((f'M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: "ssdp:discover"\r\n'
                  f"MX: 1\r\nST: {st}\r\n\r\n").encode(), dest)
        s.settimeout(0.2)
        out, end = [], time.monotonic() + wait
        while time.monotonic() < end:
            try:
                data, (ip, _) = s.recvfrom(4096)
            except TimeoutError:
                continue
            lines = data.decode(errors="replace").split("\r\n")
            out.append((ip, {k.strip().lower(): v.strip() for k, _, v in (x.partition(":") for x in lines[1:] if x)}))
        return out


@lr.mark
class RokuSimTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        lr.need(lr.ROKU)

    @classmethod
    def tearDownClass(cls):
        sim(kind="tv", control="enabled", power="PowerOn", ssdp=True)

    def setUp(self):
        sim(clear=True, kind="tv", control="enabled", power="PowerOn", ssdp=True, app="", text="")

    def test_multicast_search_finds_it_and_only_it_answers_roku_ecp(self):
        found = msearch("roku:ecp")
        self.assertEqual([ip for ip, _ in found], [lr.ROKU], found)
        headers = found[0][1]
        self.assertEqual(headers["location"], f"http://{lr.ROKU}:{PORT}/")
        self.assertEqual(headers["usn"], "uuid:roku:ecp:X00000SIM001")
        self.assertEqual(headers["st"], "roku:ecp")

    def test_unicast_search_and_ssdp_all(self):
        self.assertEqual([ip for ip, _ in msearch("roku:ecp", dest=(lr.ROKU, 1900))], [lr.ROKU])
        self.assertIn(lr.ROKU, [ip for ip, _ in msearch("ssdp:all")])

    def test_it_still_answers_discovery_in_standby_and_when_control_is_disabled(self):
        sim(power="DisplayOff", control="disabled")
        self.assertEqual([ip for ip, _ in msearch("roku:ecp")], [lr.ROKU])
        sim(ssdp=False)
        self.assertEqual(msearch("roku:ecp", wait=1), [])

    def test_ecp_from_this_computer(self):
        with urllib.request.urlopen(f"http://{lr.ROKU}:{PORT}/query/device-info", timeout=5) as r:
            info = {e.tag: e.text for e in ET.fromstring(r.read())}
        self.assertEqual((info["is-tv"], info["power-mode"]), ("true", "PowerOn"))
        req = urllib.request.Request(f"http://{lr.ROKU}:{PORT}/launch/837?contentId=dQw4w9WgXcQ&mediaType=live",
                                     data=b"", method="POST")
        with urllib.request.urlopen(req, timeout=5) as r:
            self.assertEqual(r.status, 200)
        self.assertEqual(state()["app"], "837")
        self.assertEqual(state()["requests"][-1], "POST /launch/837?contentId=dQw4w9WgXcQ&mediaType=live")

    @unittest.skipUnless(shutil.which("rokutv", path=str(lr.BIN)), "no rokutv yet (issue #13)")
    def test_rokutv_find(self):
        home = lr.Home()
        try:
            p = home.run("rokutv", "find", check=True, timeout=60)
            self.assertIn(lr.ROKU, p.stdout)
            self.assertIn("Roku TV", p.stdout)
        finally:
            home.cleanup()


if __name__ == "__main__":
    unittest.main()
