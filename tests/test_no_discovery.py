"""Keep the remaining Python test harnesses sealed.

Go CLI no-discovery, refused mDNS lookup and Wake-on-LAN packet coverage is in
core/internal/contract/discover. These checks remain for the Python E2E and
emulator harnesses and the namespace helper they use.
"""

import os
import pathlib
import re
import socket
import sys
import tempfile
import unittest
from unittest import mock

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]


class SealedNetwork(unittest.TestCase):
    """tests/sealed_network.py: what the e2e and emulator namespaces must be before
    discovery comes back on there."""

    def why(self, links, sockets=()):
        sys.path.insert(0, str(ROOT / "tests"))
        import sealed_network  # noqa: PLC0415
        with mock.patch.object(sealed_network, "links", return_value=links), \
                mock.patch.object(sealed_network, "HOST_SOCKETS", sockets):
            return sealed_network.why_not_sealed()

    LO = {"ifname": "lo", "link_type": "loopback", "addr_info": [{"local": "127.0.0.1"}, {"local": "::1"}]}

    def dummy(self, *addrs):
        return {"ifname": "lan0", "link_type": "ether", "linkinfo": {"info_kind": "dummy"},
                "addr_info": [{"local": a} for a in addrs]}

    def test_loopback_and_test_net_dummies_are_sealed(self):
        self.assertIsNone(self.why([self.LO, self.dummy("192.0.2.1", "fe80::1")]))

    def test_anything_else_is_not(self):
        wifi = {"ifname": "wlan0", "link_type": "ether", "addr_info": [{"local": "192.0.2.5"}]}
        self.assertIn("wlan0 isn't loopback or a dummy", self.why([self.LO, wifi]))
        self.assertIn("192.168.1.2", self.why([self.LO, self.dummy("192.168.1.2")]))
        self.assertIn("2001:db8::1", self.why([self.LO, self.dummy("2001:db8::1")]))
        self.assertIsNotNone(self.why(None))

    def test_a_host_name_service_socket_that_answers_is_not(self):
        path = os.path.join(tempfile.mkdtemp(dir=self.enterContext(tempfile.TemporaryDirectory())), "s")
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as srv:
            srv.bind(path)
            srv.listen()
            self.assertIn("answers", self.why([self.LO], sockets=(path,)))
        self.assertIsNone(self.why([self.LO], sockets=(path + "-gone",)))


class EveryTestSetsIt(unittest.TestCase):
    # The assignment itself, at the top of a module, and each harness's own way of setting it
    ASSIGNMENT = re.compile(r'^os\.environ\["BEAM_NO_DISCOVERY"\] = "1"', re.M)
    HARNESSES = {
        "tests/contract/harness.py": re.compile(r'BEAM_NO_DISCOVERY="1"'),
        "tests/e2e/e2e.py": re.compile(r'self\.env\["BEAM_NO_DISCOVERY"\] = "1"'),
        "tests/emulator/livingroom.py": re.compile(r'"BEAM_NO_DISCOVERY": "" if INSIDE and why_not_sealed\(\) is None else "1"'),
    }
    # A test module that imports one of them runs every tool through it
    USES_HARNESS = re.compile(r"^(import (harness|lg_harness|e2e|livingroom)\b|from (harness|lg_harness|e2e|livingroom) import )", re.M)

    def test_every_harness_sets_the_switch(self):
        for path, pattern in self.HARNESSES.items():
            self.assertRegex((ROOT / path).read_text(), pattern, path)
        self.assertRegex((ROOT / "tests" / "contract" / "lg_harness.py").read_text(), r"import harness\b")

    def test_every_test_module_sets_the_switch_or_uses_a_harness(self):
        missing = []
        for f in sorted((ROOT / "tests").rglob("test_*.py")):
            text = f.read_text()
            if not (self.ASSIGNMENT.search(text) or self.USES_HARNESS.search(text)):
                missing.append(str(f.relative_to(ROOT)))
        self.assertEqual(missing, [], 'each sets os.environ["BEAM_NO_DISCOVERY"] = "1" at the top '
                                      "or runs its tools through a harness that does (CONTRIBUTING.md, Tests)")

if __name__ == "__main__":
    unittest.main()
