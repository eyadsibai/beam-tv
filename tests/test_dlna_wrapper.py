"""Hosted checkout installation round trips through the Go installer bootstrap."""
import os
import pathlib
import shlex
import shutil
import subprocess
import sys
import tempfile
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"

ROOT = pathlib.Path(__file__).resolve().parents[1]
BASH = shutil.which("bash")


class InstallerTests(unittest.TestCase):
    """Install from an isolated archive copy, using a built binary instead of compiling again.

    Only CI runs the installer round-trip. None of the stubs can reach a user's
    desktop or devices, and no build writes into the source checkout.
    """

    def setUp(self):
        real = [name for name in ("omarchy", "omarchy-shell", "omarchy-restart-shell")
                if shutil.which(name, path=os.environ.get("PATH", ""))]
        if real or os.environ.get("OMARCHY_PATH"):
            self.skipTest(f"Omarchy is installed here ({', '.join(real) or 'OMARCHY_PATH'})")
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = pathlib.Path(tmp.name).resolve()
        self.src = root / "checkout"
        self.home = root / "home"
        self.stubs = self.home / "stubs"
        self.stubs.mkdir(parents=True)
        for name in ("omarchy", "omarchy-shell", "omarchy-restart-shell", "sudo", "notify-send"):
            path = self.stubs / name
            # The restart is a successful no-op unless a test replaces the stub.
            code = 0 if name == "omarchy-restart-shell" else 1
            path.write_text(f"#!/bin/sh\nexit {code}\n")
            path.chmod(0o755)
        self.src.mkdir()
        def ignored(directory, names):
            skip = shutil.ignore_patterns("__pycache__", "*.pyc")(directory, names)
            # CI may already have a built binary. The fixture builds its own.
            if pathlib.Path(directory) == ROOT / ".local/bin":
                skip.update(("beam", "beam.new", ".beam-installer-v1"))
            return skip

        for name in (".local", ".config"):
            shutil.copytree(ROOT / name, self.src / name, symlinks=True, ignore=ignored)
        (self.src / "core").mkdir()
        shutil.copy2(ROOT / "install.sh", self.src / "install.sh")
        sys.path.insert(0, str(ROOT / "tests/contract"))
        try:
            import harness
            binary = harness.beam_binary()
        finally:
            sys.path.pop(0)
        go = self.stubs / "go"
        go.write_text('#!/bin/sh\n[ "$1" = build ] && [ "$3" = -o ] && [ "$5" = ./cmd/beam ] || exit 64\n'
                      f'exec cp {shlex.quote(str(binary))} "$4"\n')
        go.chmod(0o755)
        self.env = {"HOME": str(self.home), "PATH": f"{self.stubs}{os.pathsep}{os.environ['PATH']}",
                    "XDG_CONFIG_HOME": str(self.home / ".config"),
                    "XDG_STATE_HOME": str(self.home / ".local/state"),
                    "XDG_CACHE_HOME": str(self.home / ".cache"),
                    "BEAM_NO_DISCOVERY": "1"}

    def run_install(self, *args):
        return subprocess.run([BASH, str(self.src / "install.sh"), *args], capture_output=True,
                              text=True, timeout=120, env=self.env, check=False)

    def test_install_and_uninstall_prune_our_folders(self):
        rmdir = self.stubs / "rmdir"
        rmdir.write_text(f'#!/bin/sh\n[ "$1" = -- ] || exit 64\nexec {shlex.quote(shutil.which("rmdir"))} "$@"\n')
        rmdir.chmod(0o755)
        share = self.home / ".local/share/beam"
        share.mkdir(parents=True)
        (share / "tvcommon.py").symlink_to(self.src / ".local/share/beam/tvcommon.py")
        out = self.run_install()
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertFalse(share.exists())
        for name in ("beam", "beam-core", "cast", "dlna", "tv-screen"):
            path = self.home / ".local/bin" / name
            self.assertTrue(path.is_symlink())
            self.assertEqual(path.resolve(), self.src / ".local/bin/beam")
        # The generated native installer must still uninstall after Go is removed.
        go = self.stubs / "go"
        compiler = go.read_text()
        self.use_installer_tools()
        go.unlink()
        out = self.run_install("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertFalse((self.home / ".config/omarchy/plugins/eyad.beam").exists())
        self.assertFalse((self.home / ".local/bin/beam").is_symlink())
        go.write_text(compiler)
        go.chmod(0o755)
        self.assertEqual(self.run_install().returncode, 0)
        share.mkdir(parents=True)
        (share / "mine.txt").write_text("keep")
        (share / "tvcommon.py").symlink_to(self.src / ".local/share/beam/tvcommon.py")
        out = self.run_install("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(os.listdir(share), ["mine.txt"])

    def test_install_removes_the_links_of_a_tool_that_is_gone(self):
        stale = [
            ".local/bin/lgtv", ".local/share/bash-completion/completions/lgtv",
            ".local/bin/androidtv", ".local/bin/androidtv.lock", ".local/share/beam/atvadb.py",
            ".local/share/beam/tvcommon.py", ".local/share/beam/tvapps.py",
            ".local/share/bash-completion/completions/androidtv", ".config/fish/completions/androidtv.fish",
        ]
        for name in stale:
            link = self.home / name
            link.parent.mkdir(parents=True, exist_ok=True)
            target = self.src / name
            self.assertFalse(target.exists(), target)
            link.symlink_to(target)
        mine = self.home / ".local/bin/mine"
        mine.symlink_to(self.home / "nowhere")
        out = self.run_install()
        self.assertEqual(out.returncode, 0, out.stderr)
        for name in stale:
            self.assertFalse((self.home / name).is_symlink(), name)
            self.assertIn(f"removed {name}", out.stdout)
        self.assertTrue(mine.is_symlink())

    def test_build_only_touches_nothing_in_home(self):
        (self.stubs / "omarchy-restart-shell").write_text("#!/bin/sh\nexit 1\n")
        out = self.run_install("--build-only")
        self.assertEqual((out.returncode, out.stdout), (0, "built beam\n"), out.stderr)
        self.assertEqual([path.name for path in self.home.iterdir()], ["stubs"])
        self.assertTrue(os.access(self.src / ".local/bin/beam", os.X_OK))
        self.assertIn("--build-only", self.run_install("--help").stdout)

    def test_install_without_omarchy_adds_no_menu_and_restarts_nothing(self):
        for name in ("omarchy", "omarchy-shell", "omarchy-restart-shell"):
            (self.stubs / name).unlink()
        menu = self.home / ".config/omarchy/extensions/omarchy-menu.jsonc"
        for _ in range(2):
            out = self.run_install()
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertIn("Installed Beam", out.stdout)
            self.assertNotIn("Omarchy menu", out.stdout + out.stderr)
            self.assertNotIn("omarchy plugin enable", out.stdout)
            self.assertFalse(menu.exists())
        self.assertTrue((self.home / ".local/bin/beam").is_symlink())
        out = self.run_install("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertNotIn("Omarchy menu", out.stdout + out.stderr)

    def use_installer_tools(self):
        # Give the installer only its shell and file tools. No jq, Python, uv
        # or downloader is on PATH even on a development machine.
        tools = self.src.parent / "tools"
        tools.mkdir(exist_ok=True)
        for name in ("bash", "env", "git", "find", "sort", "grep", "sed", "mkdir", "cp",
                     "chmod", "mktemp", "mv", "rm", "dirname", "readlink", "tr", "rmdir", "ln", "touch"):
            target = shutil.which(name)
            self.assertTrue(target, name)
            path = tools / name
            if not path.is_symlink():
                path.symlink_to(target)
        self.env["PATH"] = f"{self.stubs}{os.pathsep}{tools}"

    def test_install_on_omarchy_adds_the_menu_and_restarts_the_bar(self):
        self.use_installer_tools()
        (self.stubs / "omarchy").unlink()
        (self.home / ".config/omarchy/themes").mkdir(parents=True)
        restarted = self.home / "restarted"
        (self.stubs / "omarchy-restart-shell").write_text(f"#!/bin/sh\ntouch {shlex.quote(str(restarted))}\n")
        menu = self.home / ".config/omarchy/extensions/omarchy-menu.jsonc"
        out = self.run_install()
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertIn("beam-tv", menu.read_text())
        self.assertTrue(restarted.exists())
        out = self.run_install("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertNotIn("beam-tv", menu.read_text())

    def test_widget_hint_only_when_known_disabled(self):
        self.use_installer_tools()
        omarchy = self.stubs / "omarchy"
        for answer, code, want_hint in (
            ('[{"id":"eyad.beam","enabled":true}]', 0, False),
            ('[{"id":"eyad.beam","state":"enabled"}]', 0, False),
            ('[{"id":"eyad.beam","enabled":false}]', 0, True),
            ('[]', 0, True),
            ('not JSON', 0, False),
            ('[]', 1, False),
        ):
            with self.subTest(answer=answer, code=code):
                omarchy.write_text("#!/bin/sh\n"
                                  '[ "$*" = "plugin list --json" ] || exit 64\n'
                                  f"printf '%s\\n' {shlex.quote(answer)}\nexit {code}\n")
                out = self.run_install()
                self.assertEqual(out.returncode, 0, out.stderr)
                hint = "Put the remote on the bar: omarchy plugin enable eyad.beam"
                self.assertEqual(out.stdout.count(hint), int(want_hint), out.stdout)
