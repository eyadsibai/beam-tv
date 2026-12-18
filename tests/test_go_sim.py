"""The development simulator resolver must use explicit binaries or offline builds."""

import os
import pathlib
import stat
import sys
import tempfile
import unittest
from unittest.mock import patch

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from sim import go_sim  # noqa: E402


class GoSimBinaryTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.bin = pathlib.Path(self.temp.name)
        self.env = patch.dict(os.environ, {"BEAM_SIM_DIR": str(self.bin)})
        self.env.start()
        self.addCleanup(self.env.stop)

    @staticmethod
    def native(path):
        # Only the file validation is exercised here. The simulator journeys
        # execute the real compiled programs and check their readiness.
        path.write_bytes(b"\x7fELF" + b"\x00" * 64)
        path.chmod(stat.S_IRUSR | stat.S_IWUSR | stat.S_IXUSR)
        return path

    def test_explicit_executable_is_absolute(self):
        executable = self.native(self.bin / "lg-sim")
        with patch.object(go_sim.subprocess, "run") as build:
            self.assertEqual(go_sim.sim_binary("lg-sim"), str(executable.resolve()))
            build.assert_not_called()

    def test_explicit_missing_or_bad_artifact_does_not_build(self):
        executable = self.bin / "lg-sim"
        with patch.object(go_sim.subprocess, "run") as build:
            for contents, mode in ((None, None), (b"\x7fELF", 0o600), (b"#!/bin/sh\n", 0o700),
                                   (b"not a binary", 0o700)):
                if contents is not None:
                    executable.write_bytes(contents)
                    executable.chmod(mode)
                with self.subTest(contents=contents), self.assertRaises(go_sim.SimBinaryError) as err:
                    go_sim.sim_binary("lg-sim")
                self.assertTrue(err.exception.explicit)
            build.assert_not_called()

    def test_unknown_name_is_refused(self):
        with self.assertRaises(go_sim.SimBinaryError):
            go_sim.sim_binary("../lg-sim")

    def test_offline_build_is_cached_in_private_directory(self):
        def build(argv, **kwargs):
            self.assertEqual(argv[0], "/bin/go")
            self.assertEqual(argv[-1], "./cmd/lg-sim")
            self.assertEqual(kwargs["env"]["GOPROXY"], "off")
            self.assertEqual(kwargs["env"]["GONOPROXY"], "none")
            self.assertEqual(kwargs["env"]["GOTOOLCHAIN"], "local")
            self.assertEqual(kwargs["env"]["GOSUMDB"], "off")
            self.assertEqual(kwargs["env"]["CGO_ENABLED"], "0")
            self.native(pathlib.Path(argv[argv.index("-o") + 1]))

        with patch.dict(os.environ, {"BEAM_SIM_DIR": ""}), \
                patch.object(go_sim, "_build_dir", None), \
                patch.object(go_sim.shutil, "which", return_value="/bin/go"), \
                patch.object(go_sim.subprocess, "run", side_effect=build) as run:
            first = go_sim.sim_binary("lg-sim")
            self.assertEqual(first, go_sim.sim_binary("lg-sim"))
            self.assertEqual(run.call_count, 1)
            directory = pathlib.Path(first).parent
            self.addCleanup(go_sim.shutil.rmtree, directory, ignore_errors=True)
            self.assertEqual(stat.S_IMODE(directory.stat().st_mode), 0o700)

    def test_failed_build_is_not_cached(self):
        def build(argv, **kwargs):
            path = pathlib.Path(argv[argv.index("-o") + 1])
            if path.exists():
                self.fail("a failed build's partial artifact was kept")
            if run.call_count == 1:
                path.write_bytes(b"partial build")
                raise go_sim.subprocess.CalledProcessError(1, argv)
            self.native(path)

        with patch.dict(os.environ, {"BEAM_SIM_DIR": ""}), \
                patch.object(go_sim, "_build_dir", None), \
                patch.object(go_sim.shutil, "which", return_value="/bin/go"), \
                patch.object(go_sim.subprocess, "run", side_effect=build) as run:
            with self.assertRaises(go_sim.SimBinaryError) as err:
                go_sim.sim_binary("lg-sim")
            self.assertFalse(err.exception.explicit)
            self.addCleanup(go_sim.shutil.rmtree, go_sim._build_dir, ignore_errors=True)
            self.assertTrue(pathlib.Path(go_sim.sim_binary("lg-sim")).is_file())
            self.assertEqual(run.call_count, 2)

    def test_missing_compiler_reports_fallback_failure(self):
        with patch.dict(os.environ, {"BEAM_SIM_DIR": ""}), \
                patch.object(go_sim, "_build_dir", None), \
                patch.object(go_sim.shutil, "which", return_value=None):
            with self.assertRaises(go_sim.SimBinaryError) as err:
                go_sim.sim_binary("lg-sim")
        self.assertFalse(err.exception.explicit)


if __name__ == "__main__":
    unittest.main()
