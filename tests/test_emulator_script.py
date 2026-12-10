"""scripts/android-tv-emulator, the parts that run without an emulator."""
import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).resolve().parent.parent / "scripts" / "android-tv-emulator"


@unittest.skipUnless(shutil.which("bash"), "needs bash")
class ChecksumTests(unittest.TestCase):
    def sha1(self, tools, stubs=()):
        """`_sha1` of a file, with only `tools` (from this machine) and `stubs` on PATH."""
        with tempfile.TemporaryDirectory() as d:
            bin_ = pathlib.Path(d, "bin")
            bin_.mkdir()
            for t in ("uname", "dirname", "cut", *tools):
                os.symlink(shutil.which(t), bin_ / t)
            for name, body in stubs:
                (bin_ / name).write_text(f"#!{shutil.which('bash')}\n{body}\n")
                (bin_ / name).chmod(0o755)
            f = pathlib.Path(d, "f")
            f.write_text("beam\n")
            return subprocess.run([shutil.which("bash"), str(SCRIPT), "_sha1", str(f)], capture_output=True,
                                  text=True, env={"PATH": str(bin_), "HOME": d}, check=False)

    @unittest.skipUnless(shutil.which("sha1sum"), "needs sha1sum")
    def test_sha1sum(self):
        want = subprocess.run(["sha1sum"], input="beam\n", capture_output=True, text=True, check=True).stdout.split()[0]
        self.assertEqual(self.sha1(["sha1sum"]).stdout.strip(), want)

    def test_shasum_where_there_is_no_sha1sum(self):
        # macOS has shasum, not sha1sum
        r = self.sha1([], [("shasum", '[ "$1 $2" = "-a 1" ] && echo "abc123  $3"')])
        self.assertEqual((r.returncode, r.stdout.strip()), (0, "abc123"), r.stderr)

    def test_neither(self):
        r = self.sha1([])
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("no sha1sum or shasum", r.stderr)


@unittest.skipUnless(shutil.which("bash"), "needs bash")
class HelpTests(unittest.TestCase):
    def test_help_lists_the_commands_and_the_settings(self):
        out = subprocess.run([shutil.which("bash"), str(SCRIPT), "--help"], capture_output=True, text=True,
                             check=True, env={**os.environ, "HOME": tempfile.gettempdir()}).stdout
        self.assertIn("android-tv-emulator pair-code", out)
        names = [ln.split("=")[0].strip("# ") for ln in SCRIPT.read_text().splitlines()
                 if ln.startswith("#   BEAM_ATV_")]
        self.assertGreater(len(names), 5)
        for name in names:
            self.assertIn(name, out)
        self.assertNotIn("set -euo", out)

    def test_ports_out_of_range_are_refused(self):
        def config(**env):
            return subprocess.run([shutil.which("bash"), str(SCRIPT), "config"], capture_output=True, text=True,
                                  check=False, env={**os.environ, "HOME": tempfile.gettempdir(), **env})
        for bad in ("0", "65536", "99999999999999999999", "x"):
            r = config(BEAM_ATV_API_PORT=bad)
            self.assertNotEqual(r.returncode, 0, bad)
            self.assertEqual(r.stdout, "", bad)
        r = config(BEAM_ATV_API_PORT="09000", BEAM_ATV_PAIR_PORT="6467")
        self.assertEqual(r.stdout.strip(), 'BEAM_TV_emulator="androidtv 127.0.0.1 api_port=9000"')


if __name__ == "__main__":
    unittest.main()
