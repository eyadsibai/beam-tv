"""The search for Google Cast devices by mDNS, against devices on a network of its own
(discovery_lab.py): discover.py's mdns_sweep, and with BEAM_IMPL=go core's shared/discover,
which beam discover will use (#103, part A3). Part 5 of #101.

Until then nothing but this runs `beam-core cast-search`, which prints what mdns_sweep returns.

As in test_beam_discover.py, discovery is on (BEAM_NO_DISCOVERY empty) only inside the lab:
loopback and dummy interfaces on TEST-NET-1, which can't reach anything. Linux only.
"""
import json
import os
import pathlib
import subprocess
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import GO  # noqa: E402
from discovery_lab import DEVICES, OWN  # noqa: E402
from test_beam_discover import CAST_ID, CAST_QUESTION, cast_answer, lab  # noqa: E402

TESTS = pathlib.Path(__file__).resolve().parents[1]
SHARE = TESTS.parent / ".local" / "share" / "beam"
# As discover() does: with no network to search, nothing is asked
SEARCH = "import json, discover as d; nets = d.local_networks(); print(json.dumps(d.mdns_sweep(nets) if nets else {}))"
# A network, sealed as the lab's is, with nobody on it
NOBODY = """
ip link set lo up
ip link add lan0 type dummy
ip addr add 192.0.2.1/24 dev lan0
ip link set lan0 up arp on multicast on
for d in /run/avahi-daemon /run/dbus /run/systemd/resolve /run/nscd /run/mdnsd; do
  if [ -d "$d" ]; then mount -t tmpfs tmpfs "$d"
  elif [ -e "$d" ]; then mount --bind /dev/null "$d"
  fi
done
exec "$@"
"""
# Runs a search there, and prints how many UDP packets went out
COUNT = """if 1:
    import os, subprocess, sys
    sys.path.insert(0, sys.argv[1])
    from sealed_network import why_not_sealed
    if why_not_sealed():
        sys.exit(f"not sealed: {why_not_sealed()}")
    def sent():
        with open("/proc/net/snmp") as f:
            return int([line for line in f if line.startswith("Udp:")][1].split()[4])
    before = sent()
    subprocess.run(sys.argv[2:], env={**os.environ, "BEAM_NO_DISCOVERY": ""}, check=True)
    print(sent() - before)
"""
DEN = {"id": CAST_ID, "name": "Den TV", "model": "Chromecast", "video": True}
SPEAKER = {"id": CAST_ID, "name": "Kitchen", "model": "Google Home", "video": False}
A, B, C = "192.0.2.14", "192.0.2.15", "192.0.2.16"


class CastSearchCase(unittest.TestCase):
    maxDiff = None

    @classmethod
    def setUpClass(cls):
        cls.lab = lab()
        cls.argv = [harness.core(), "cast-search"] if GO else [sys.executable, "-B", "-c", SEARCH]

    def search(self, *devices, discovery=""):
        """({address: what was found there}, what each device heard)."""
        env = {"PATH": os.environ["PATH"], "PYTHONPATH": str(SHARE), "BEAM_NO_DISCOVERY": discovery}
        p, heard = self.lab.run(self.argv, env, devices)
        self.assertEqual((p.returncode, p.stderr), (0, ""))
        return json.loads(p.stdout), {ip: h["mdns"] for ip, h in heard.items()}


class Search(CastSearchCase):
    def test_devices(self):
        got, heard = self.search(
            {"ip": A, "mdns": cast_answer()},
            {"ip": B, "mdns": cast_answer(name="Kitchen", model="Google Home", caps="2052")},
            {"ip": C, "mdns": cast_answer(model="Google Cast Group", port=32187)},
            {"ip": "192.0.2.17", "mdns": "0000840000000001"},
            {"ip": "192.0.2.18", "mdns": [cast_answer(name="Kitchen", model="Google Home", caps="2052"), cast_answer()]},
            {"ip": "192.0.2.34", "mdns": cast_answer(uid="no-id")})   # on the second network
        self.assertEqual(got, {A: DEN, B: SPEAKER, "192.0.2.18": DEN, "192.0.2.34": {**DEN, "id": ""}})
        for ip, asked in heard.items():
            ways = {how for how, _ in asked}
            self.assertLessEqual({"unicast"} if ip == "192.0.2.34" else {"multicast", "unicast"}, ways, ip)
            self.assertEqual({question for _, question in asked}, {CAST_QUESTION.hex()}, ip)

    def test_names_are_cleaned(self):
        got, _ = self.search({"ip": A, "mdns": cast_answer(name="\x1b[2JDen\n TV\x07", model="\x1b]0;x\x07TV")},
                             {"ip": B, "mdns": cast_answer(name="\x1b[2J" + "n" * 200)})
        self.assertEqual(got, {A: {**DEN, "name": "[2JDen TV", "model": "]0;xTV"}, B: {**DEN, "name": "[2J" + "n" * 125}})

    def test_only_this_computers_own_networks(self):
        away = [ip for net, ips in DEVICES.items() if net not in ("lan0", "lan1") for ip in ips]
        got, heard = self.search(*({"ip": ip, "mdns": cast_answer()} for ip in away))
        self.assertEqual((got, heard), ({}, {ip: [] for ip in away}))

    def test_this_computer_isnt_asked_by_address(self):
        _, heard = self.search({"ip": OWN, "mdns": cast_answer(), "multicast": False})
        self.assertEqual(heard, {OWN: []})

    def test_the_switch_keeps_every_packet_home(self):
        got, heard = self.search({"ip": A, "mdns": cast_answer()}, discovery="1")
        self.assertEqual((got, heard), ({}, {A: []}))

    def test_heard_only_one_way(self):
        for way in ("multicast", "unicast"):
            with self.subTest(deaf_to=way):
                self.assertEqual(self.search({"ip": A, "mdns": cast_answer(), way: False})[0], {A: DEN})

    def test_a_late_answer(self):
        self.assertEqual(self.search({"ip": A, "mdns": cast_answer(), "late": 1.5})[0], {A: DEN})


@unittest.skipUnless(GO, "discover.py asks once, reads only afterwards and stops after 2.5 s: for the Go search (#186)")
class AsksAgain(CastSearchCase):
    """What discover.py gets wrong; as test_beam_discover.py's GoOnly, for this search alone."""

    DEAF = 0.15   # seconds after the first request of a kind: what's sent with it is lost too

    def test_three_times_each_way(self):
        _, heard = self.search({"ip": A, "mdns": cast_answer()}, {"ip": "192.0.2.34", "mdns": cast_answer()})
        for ip, asked in heard.items():
            ways = [how for how, _ in asked]
            self.assertEqual((ways.count("multicast"), ways.count("unicast")), (3, 3), ip)

    def test_the_first_lost(self):
        for more in ({}, {"multicast": False}, {"unicast": False}, {"late": 1.5}):
            with self.subTest(more):
                got, heard = self.search({"ip": A, "mdns": cast_answer(), "deaf": self.DEAF, **more})
                self.assertEqual(got, {A: DEN})
                self.assertIn("lost", {how.split()[0] for how, _ in heard[A]})

    def test_an_answer_later_than_discover_py_waits(self):
        self.assertEqual(self.search({"ip": A, "mdns": cast_answer(), "late": 2.8})[0], {A: DEN})

    def test_it_reads_while_it_still_sends(self):
        # A's answers fill the socket's buffer at once; B answers just after, and only the first time
        got, _ = self.search({"ip": A, "mdns": cast_answer(caps="2052"), "copies": "fill", "once": True},
                             {"ip": B, "mdns": cast_answer(), "late": 0.15, "once": True})
        self.assertEqual(got, {A: {**DEN, "video": False}, B: DEN})

    def test_every_address_of_a_network_where_nobody_answers(self):
        # What's sent to an address nobody has stays in the socket's buffer while the system asks
        # who has it, so one socket can't ask a whole network. The lab's interfaces don't ask
        # (a dummy sends everything at once), so this is a network of its own, whose does
        p = subprocess.run(["unshare", "--user", "--map-root-user", "--net", "--mount", "--", "sh", "-euc", NOBODY, "sh",
                            sys.executable, "-B", "-c", COUNT, str(TESTS), *self.argv],
                           env={"PATH": os.environ["PATH"], "BEAM_NO_DISCOVERY": "1"}, capture_output=True, text=True,
                           timeout=60, check=False)
        self.assertEqual((p.returncode, p.stderr), (0, ""))
        found, sent = p.stdout.split()
        self.assertEqual(found, "{}")
        self.assertEqual(int(sent), 3 * (253 + 1))   # every address but this computer's own, and the multicast


if __name__ == "__main__":
    unittest.main()
