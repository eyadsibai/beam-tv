"""scripts/distro-check: CI's install on fresh Ubuntu, Debian and Fedora containers.

The check runs docs/install.md's own commands, so these make sure it finds them (and
that they still clone Beam and run install.sh), and that it refuses to run anywhere but
a container: it adds a user and installs packages. Nothing here installs anything.
"""
import os
import pathlib
import subprocess
import unittest
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "distro-check"


def run(*args):
    # through bash, not the #!/usr/bin/env line, which a Nix build sandbox has no env for
    return subprocess.run(["bash", str(SCRIPT), *args], capture_output=True, text=True, timeout=30, check=False)


class DistroCheckTest(unittest.TestCase):
    def test_finds_the_guides_commands(self):
        for pm, install in (("apt", "sudo apt install "), ("dnf", "sudo dnf install ")):
            with self.subTest(pm=pm):
                p = run("--print", pm)
                self.assertEqual(p.returncode, 0, p.stderr)
                lines = p.stdout.splitlines()
                commands = [line for line in lines if line.startswith(install)]
                self.assertTrue(commands, lines)
                packages = set(" ".join(commands).split())
                self.assertFalse(packages & {"python", "python3", "jq", "uv", "yt-dlp", "iproute", "iproute2"}, lines)
                self.assertTrue(packages & {"ffmpeg", "ffmpeg-free"}, lines)
                self.assertNotIn("uv tool install", p.stdout)
                # The clone is of this checkout, and beam setup (which asks questions) is left out
                self.assertIn(f"git clone {ROOT} ~/dev/beam-tv", lines)
                self.assertEqual(lines[-2:], ["~/dev/beam-tv/install.sh", 'export PATH="$HOME/.local/bin:$PATH"'])
                self.assertNotIn("github.com", p.stdout)

    def test_every_marked_block_is_one_the_check_runs(self):
        doc = (ROOT / "docs" / "install.md").read_text()
        marks = [line for line in doc.splitlines() if line.startswith("<!-- distro-check:")]
        self.assertEqual(marks, ["<!-- distro-check: apt -->", "<!-- distro-check: dnf -->"])

    def test_unknown_package_manager_says_so(self):
        p = run("--print", "zypper")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("no '<!-- distro-check: zypper -->'", p.stderr)

    @unittest.skipIf(os.path.exists("/.dockerenv") or os.path.exists("/run/.containerenv"),
                     "inside a container, where it would really run")
    def test_refuses_outside_a_container(self):
        p = run()
        self.assertEqual(p.returncode, 2)
        self.assertIn("only inside a throwaway container", p.stderr)


if __name__ == "__main__":
    unittest.main()
