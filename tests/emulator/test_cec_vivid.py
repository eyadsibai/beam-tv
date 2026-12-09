"""cectv against a virtual HDMI-CEC bus: the Linux kernel's vivid driver, in CI only.

vivid creates a CEC adapter for its HDMI input (the TV's side) and one for its HDMI
output (this computer's), joined by a virtual bus. cec-follower (v4l-utils) answers on
the input as a TV, as a real one would: power status, standby, wake. cectv drives the
output with libcec's cec-client, which must be built with HAVE_LINUX_API (nixpkgs's is;
Ubuntu 24.04's isn't).

Loading vivid needs root, so this never runs on a desktop: the CI job loads it and sets
BEAM_CEC_VIVID=1 and CECTV_ADAPTER (the output's /dev/cecN). It also needs cectv, which
comes with the HDMI-CEC pull request; until then it skips.
"""
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import livingroom as lr  # noqa: E402


@lr.mark
class CecVividTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if os.environ.get("BEAM_CEC_VIVID") != "1" or not os.environ.get("CECTV_ADAPTER"):
            raise unittest.SkipTest("runs in CI with vivid loaded (see .github/workflows/emulators.yml)")
        if not (lr.BIN / "cectv").exists():
            raise unittest.SkipTest("needs cectv")
        cls.home = lr.Home()
        cls.home.add_tv("tv", "cec", os.environ["CECTV_ADAPTER"])

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def cectv(self, *args):
        return self.home.run("cectv", *args, timeout=90, check=True).stdout

    def test_find_lists_the_adapter(self):
        self.assertIn(os.environ["CECTV_ADAPTER"], self.cectv("find"))

    def test_standby_and_on(self):
        self.cectv("on")
        lr.wait_for(lambda: "power:   on" in self.cectv("status"), timeout=60, what="the TV to be on")
        self.cectv("off")
        lr.wait_for(lambda: "standby" in self.cectv("status"), timeout=60, what="the TV to be in standby")
        self.cectv("on")
        lr.wait_for(lambda: "power:   on" in self.cectv("status"), timeout=60, what="the TV to wake")

    def test_input_makes_this_computer_the_source(self):
        self.assertIn("showing this computer", self.cectv("input"))


if __name__ == "__main__":
    unittest.main()
