"""The Python external emulator clients' collection, scratch home and line reader.

The shell launcher's guards and failure paths are tested in Go under
core/internal/contract/emulatorscript/.
"""
import os
import pathlib
import shutil
import subprocess
import sys
import time
import unittest
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]


class TvEmulatorCollectionTest(unittest.TestCase):
    def test_emulator_suites_can_be_collected_without_a_network(self):
        # Discover the same modules CI loads, without running the device tests.
        collect = """
import sys
import unittest

sys.path.insert(0, 'tests/emulator')
loader = unittest.TestLoader()
for module in ('test_dlna_renderer',):
    suite = loader.loadTestsFromName(module)
    assert not loader.errors, '\\n'.join(loader.errors)
    assert suite.countTestCases() > 0, module
"""
        p = subprocess.run(
            [sys.executable, "-B", "-c", collect],
            cwd=ROOT, capture_output=True, text=True, timeout=30, check=False,
        )
        self.assertEqual(p.returncode, 0, p.stderr)


class LivingRoomTest(unittest.TestCase):
    """The emulator tests' scratch home and device checks."""

    def setUp(self):
        sys.path.insert(0, str(ROOT / "tests" / "emulator"))
        import livingroom
        self.lr = livingroom

    def test_home_drops_tv_choices_from_the_shell(self):
        from unittest import mock
        leftover = {"LGTV_HOST": "192.0.2.99", "SAMSUNGTV_HOST": "192.0.2.98", "BEAM_TV": "den",
                    "BEAM_TV_HOST": "192.0.2.97", "BEAM_SONOS_HOST": "192.0.2.96", "CECTV_ADAPTER": "/dev/cec9"}
        with mock.patch.dict(os.environ, leftover):
            home = self.lr.Home()
        self.addCleanup(shutil.rmtree, home.dir, True)
        for k in ("LGTV_HOST", "SAMSUNGTV_HOST", "BEAM_TV", "BEAM_TV_HOST", "BEAM_SONOS_HOST"):
            self.assertNotIn(k, home.env)
        self.assertEqual(home.env["CECTV_ADAPTER"], "/dev/cec9")
        p = home.run(sys.executable, "-c", "import os; print(os.environ.get('LGTV_HOST'))",
                     env={"LGTV_HOST": "192.0.2.20"})
        self.assertEqual(p.stdout.strip(), "192.0.2.20")  # on purpose still works

    def test_a_required_device_that_is_down_fails_instead_of_skipping(self):
        from unittest import mock
        with mock.patch.multiple(self.lr, INSIDE=True, why_not_sealed=lambda: None, answers=lambda *a: False):
            with mock.patch.object(self.lr, "REQUIRED", False), self.assertRaises(unittest.SkipTest):
                self.lr.need(self.lr.SAMSUNG)
            with mock.patch.object(self.lr, "REQUIRED", True), self.assertRaises(AssertionError):
                self.lr.need(self.lr.SAMSUNG)


class LinesTest(unittest.TestCase):
    """The emulator tests' line reader keeps its deadline, whatever the child does."""

    def setUp(self):
        sys.path.insert(0, str(ROOT / "tests" / "emulator"))
        import livingroom
        self.Lines = livingroom.Lines

    def child(self, script):
        p = subprocess.Popen([sys.executable, "-c", script], stdout=subprocess.PIPE, text=True)
        self.addCleanup(p.stdout.close)  # cleanups run last first: kill, wait, then close
        self.addCleanup(p.wait)
        self.addCleanup(p.kill)
        return p

    def test_a_quiet_child_doesnt_block_past_the_deadline(self):
        lines = self.Lines(self.child("import time; print('hello', flush=True); time.sleep(60)").stdout)
        start = time.monotonic()
        self.assertIsNone(lines.until(lambda line: line.startswith("never"), 1))
        self.assertLess(time.monotonic() - start, 5)
        self.assertEqual(lines.seen, ["hello\n"])

    def test_eof_ends_the_wait_at_once(self):
        lines = self.Lines(self.child("print('a'); print('b')").stdout)
        start = time.monotonic()
        self.assertIsNone(lines.until(lambda line: False, 30))
        self.assertLess(time.monotonic() - start, 10)
        self.assertEqual(lines.seen, ["a\n", "b\n"])
        self.assertIsNone(lines.until(lambda line: True, 1))  # still at its end

    def test_finds_the_line(self):
        lines = self.Lines(self.child("print('x'); print('position 3')").stdout)
        self.assertEqual(lines.until(lambda line: line.startswith("position"), 10), "position 3\n")


if __name__ == "__main__":
    unittest.main()
