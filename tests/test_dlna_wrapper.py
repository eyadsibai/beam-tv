"""Checkout installation and the atomic build of Beam."""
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


class BuildBeam(unittest.TestCase):
    """install.sh's build_beam, alone: its lines are read out of install.sh and run in bash
    with a stand-in `go` and a scratch checkout. install.sh itself isn't run."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self.src = self.root / "src"
        (self.src / "core").mkdir(parents=True)
        (self.src / ".local" / "bin").mkdir(parents=True)
        self.beam = self.src / ".local" / "bin" / "beam"
        self.stubs = self.root / "stubs"
        self.stubs.mkdir()
        # the commands build_beam and all_files use, and no go (Nix has no /usr/bin)
        self.tools = self.root / "tools"
        self.tools.mkdir()
        for tool in ("rm", "mv", "find", "sort", "git", "grep"):
            if shutil.which(tool):
                os.symlink(shutil.which(tool), self.tools / tool)
        text = (ROOT / "install.sh").read_text()
        start = text.index('BEAM="$src/.local/bin/beam"\n')
        self.func = text[start:text.index("\n}\n", start) + 3]

    def go(self, script):
        go = self.stubs / "go"
        go.write_text("#!/bin/sh\n" + script)
        go.chmod(0o755)

    def build(self):
        env = {"PATH": f"{self.stubs}{os.pathsep}{self.tools}", "src": str(self.src)}
        return subprocess.run([BASH, "-c", self.func + "build_beam"], capture_output=True, text=True, env=env,
                              timeout=30, check=False)

    def test_a_build_replaces_the_old_one(self):
        self.beam.write_text("old")
        self.go('[ "$1" = build ] && [ "$3" = -o ] && [ "$5" = ./cmd/beam ] && echo new > "$4"\n')
        p = self.build()
        self.assertEqual((p.returncode, p.stdout, p.stderr), (0, "built beam\n", ""))
        self.assertEqual(self.beam.read_text(), "new\n")
        self.assertFalse(self.beam.with_name("beam.new").exists())

    def test_a_failed_build_keeps_the_old_one_and_stops(self):
        # A failed update never replaces the working executable.
        self.beam.write_text("old")
        self.beam.chmod(0o755)
        self.go('echo half > "$4"; exit 1\n')
        p = self.build()
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertEqual(p.stderr, "install.sh: couldn't build Beam (go's errors are above), so this update "
                                   "wasn't applied: the binary and the install from before stay; Beam needs "
                                   "Go 1.24 or newer\n")
        self.assertEqual(self.beam.read_text(), "old")
        self.assertFalse(self.beam.with_name("beam.new").exists())

    def test_a_failed_first_build_installs_nothing(self):
        self.go('echo half > "$4"; exit 1\n')
        p = self.build()
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertEqual(p.stderr, "install.sh: couldn't build Beam (go's errors are above), so nothing was "
                                   "installed; Beam needs Go 1.24 or newer\n")
        self.assertFalse(self.beam.exists())
        self.assertFalse(self.beam.with_name("beam.new").exists())

    def test_without_go_it_stops_and_says_to_install_go(self):
        self.beam.write_text("#!/bin/sh\n")
        self.beam.chmod(0o755)
        p = subprocess.run([BASH, "-c", self.func + "build_beam; echo went on"], capture_output=True, text=True,
                           timeout=30, env={"PATH": str(self.tools), "src": str(self.src)}, check=False)
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertIn("Beam needs Go 1.24 or newer to build Beam", p.stderr)
        self.assertIn("Install Go (https://go.dev/dl/, or your distribution's golang package), then run "
                      "./install.sh again. Nothing was installed.", p.stderr)
        self.assertTrue(self.beam.exists())

    def test_old_beam_no_core_flag_does_not_suppress_the_build(self):
        self.go('echo new > "$4"\n')
        env = {"PATH": f"{self.stubs}{os.pathsep}{self.tools}", "src": str(self.src), "BEAM_NO_CORE": "1"}
        p = subprocess.run([BASH, "-c", self.func + "build_beam"], capture_output=True, text=True,
                           env=env, timeout=30, check=False)
        self.assertEqual((p.returncode, p.stdout, p.stderr), (0, "built beam\n", ""))
        self.assertEqual(self.beam.read_text(), "new\n")

    def test_a_copy_without_git_links_beam_once_and_its_aliases(self):
        # install.sh links what all_files lists; in a copy without .git that's what find sees
        (self.src / ".local" / "bin" / "dlna").symlink_to("beam")
        (self.src / ".local" / "bin" / "beam-core").symlink_to("beam")
        (self.src / ".config").mkdir()
        self.beam.write_text("built")
        self.beam.with_name("beam.new").write_text("half built")
        text = (ROOT / "install.sh").read_text()
        start = text.index("all_files() {\n")
        func = text[start:text.index("\n}\n", start) + 3]
        p = subprocess.run([BASH, "-c", func + "all_files"], capture_output=True, text=True, timeout=30,
                           env={"PATH": str(self.tools), "src": str(self.src)}, check=False)
        self.assertEqual((p.stdout, p.stderr), (".local/bin/beam\n.local/bin/beam-core\n.local/bin/dlna\n", ""))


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
                skip.update(("beam", "beam.new"))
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
        out = self.run_install("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertFalse((self.home / ".config/omarchy/plugins/eyad.beam").exists())
        self.assertFalse((self.home / ".local/bin/beam").is_symlink())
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
