"""How CI installs Ubuntu packages (.github/apt-install.sh): from Ubuntu alone, again when the
network fails, and never going on without one. apt itself is a stand-in here."""

import os
import pathlib
import re
import subprocess
import sys
import tempfile
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # these tests never look for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parent.parent
SCRIPT = ROOT / ".github" / "apt-install.sh"

UBUNTU = {  # as Ubuntu and GitHub's runners write theirs, in both formats
    "ubuntu.sources": "Types: deb\nURIs: http://archive.ubuntu.com/ubuntu/\nSuites: noble\n",
    "runner.sources": "Types: deb\nURIs: mirror+file:/etc/apt/apt-mirrors.txt\nSuites: noble\n",
    "ports.list": "deb [arch=arm64] http://ports.ubuntu.com noble main\n",
}
OTHERS = {
    "microsoft-prod.list": "deb [arch=amd64] https://packages.microsoft.com/ubuntu/24.04/prod noble main\n",
    "a-ppa.sources": "# not http://archive.ubuntu.com/ubuntu\nURIs: https://ppa.launchpadcontent.net/x/ppa/ubuntu/\n",
}


@unittest.skipUnless(sys.platform.startswith("linux"), "apt is Linux's")
@unittest.skipUnless(SCRIPT.exists(), "a package's source without .github")
class AptInstall(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self.sources, self.bin, self.log = self.root / "sources.list.d", self.root / "bin", self.root / "log"
        self.sources.mkdir()
        self.bin.mkdir()
        self.stub("sudo", 'exec "$@"')
        self.stub("dpkg-query", f'for p; do :; done; [ -e "{self.root}/has-$p" ] && echo installed')
        self.apt()

    def stub(self, name, script):
        (self.bin / name).write_text(f"#!/bin/sh\n{script}\n")
        (self.bin / name).chmod(0o755)

    def apt(self, fails=0, lacks=""):
        """An apt-get whose first `fails` runs fail, and which fails to install `lacks`."""
        self.stub("apt-get", f'''echo "$*" >> "{self.log}"
[ "$(wc -l < "{self.log}")" -gt {fails} ] || exit 100
case "$*" in *" install "*) for p; do [ "$p" = "{lacks}" ] && exit 100; : > "{self.root}/has-${{p##*/}}"; done ;; esac''')

    def install(self, *args):
        """(its exit code, its output, what apt-get was asked)"""
        self.log.write_text("")
        r = subprocess.run([str(SCRIPT), *args], text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False,
                           env={"PATH": f"{self.bin}:{os.environ['PATH']}", "APT_SOURCES_DIR": str(self.sources), "APT_PAUSES": "0 0"})
        return r.returncode, r.stdout, [re.search(r"(update|install).*", line)[0] for line in self.log.read_text().splitlines()]

    def test_from_ubuntu_alone(self):
        for name, text in (UBUNTU | OTHERS).items():
            (self.sources / name).write_text(text)
        code, out, asked = self.install("--no-install-recommends", "ffmpeg", "yt-dlp")
        self.assertEqual((code, asked), (0, ["update", "install -y --no-install-recommends ffmpeg yt-dlp"]), out)
        self.assertEqual({f.name for f in self.sources.iterdir()}, {*UBUNTU, *(f"{n}.disabled" for n in OTHERS)})

    def test_without_other_sources(self):
        self.assertEqual(self.install("zsh")[0], 0)   # an empty folder
        self.sources.rmdir()
        self.assertEqual(self.install("zsh")[0], 0)   # and none, as in a container

    def test_it_tries_again(self):
        self.apt(fails=2)
        self.assertEqual(self.install("zsh")[::2], (0, ["update"] * 3 + ["install -y zsh"]))
        self.apt(fails=9)
        code, out, asked = self.install("zsh")
        self.assertEqual((code, asked), (1, ["update"] * 3))
        self.assertIn("::error::apt-get update failed\n", out)

    def test_a_package_that_isnt_installed_fails_by_name(self):
        self.apt(lacks="ffmpeg")
        code, out, _ = self.install("zsh", "ffmpeg")
        self.assertEqual(code, 1)
        self.assertIn("::error::not installed: ffmpeg\n", out)

    def test_the_lists_alone(self):
        self.assertEqual(self.install()[::2], (0, ["update"]))

    def test_the_workflows_use_it(self):
        # In `a && b` that isn't the last command, bash -e goes on when a fails: a job once ran
        # its tests without ffmpeg so. (The container that installs git has no checkout yet.)
        for workflow in (ROOT / ".github" / "workflows").glob("*.yml"):
            for line in workflow.read_text().splitlines():
                if "apt-install.sh" in line and "shellcheck" not in line:
                    self.assertNotRegex(line, r"&&|\|", workflow.name)
                if re.search(r"\bapt(-get)?\b.* install\b", line):
                    self.assertIn("command -v apt-get", line, workflow.name)


if __name__ == "__main__":
    unittest.main()
