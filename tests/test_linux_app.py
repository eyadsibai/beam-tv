"""The remote app for Linux (apps/linux): the remote and the caster, a Quickshell app that
`beam remote --window` and `beam cast --window` open, and the Omarchy bar plugin's buttons run.

The smoke tests load it with Quickshell's offscreen platform (no display, nothing shown) and a
stand-in `beam` and `cast` on PATH that answer with canned lines, so nothing reaches a device.
They need Quickshell (qs); CI's linux-app job runs them on Arch."""

import json
import os
import pathlib
import re
import shutil
import subprocess
import tempfile
import textwrap
import time
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
APP = ROOT / "apps" / "linux"
PLUGIN = ROOT / ".config" / "omarchy" / "plugins" / "eyad.beam"
BEAM = ROOT / ".local" / "bin" / "beam"
QS = shutil.which("qs") or shutil.which("quickshell")
BASH = shutil.which("bash")   # this PATH's (bash 4+ on a Mac too), not the sandbox's

# What a stand-in beam answers: a TV that's on and reachable, its pipe ready
STATUS = {
    "tv": {"id": "living_room", "backend": "lg", "reachable": True, "on": True, "volume": 12,
           "app": "com.webos.app.home", "app_builtin": "home"},
    "speaker": {}, "screen": {}, "setup": {"configured": True},
    "scenes": [{"name": "movie", "description": "Lights down"}],
    "tvs": [{"id": "living_room", "kind": "lg", "host": "127.250.250.250"}],
}
FAKE_BEAM = """#!/bin/sh
printf '%s\\n' "beam $*" >> "$FAKE_LOG"
case "$*" in
  "status --json") cat "$FAKE_STATUS" ;;
  *"apps --json"*) echo '{"apps":[{"id":"netflix","label":"Netflix","available":true}],"checked":true}' ;;
  "tv pipe")
    echo '{"ready":true,"pad":"pointer"}'
    echo '{"power":"Active"}'
    while IFS= read -r line; do printf 'pipe< %s\\n' "$line" >> "$FAKE_LOG"; done ;;
  "library list --json") echo '[]' ;;
  log*) cat >/dev/null ;;
esac
exit 0
"""
FAKE_CAST = """#!/bin/sh
printf '%s\\n' "cast $*" >> "$FAKE_LOG"
case "$1" in
  watch) echo '{"state":"idle","queue":[],"index":-1,"position":0,"duration":0}'; exec sleep 600 ;;
  videos) echo '[{"path":"/videos/Holiday.mkv","name":"Holiday.mkv","folder":"Videos","size":1048576,"mtime":0}]' ;;
  thumbs) cat >/dev/null ;;
esac
exit 0
"""
# What Quickshell says on any headless load, a .arg() on an Arabic plural form that spells
# its number out, and a distribution's Qt updated ahead of its Quickshell build (Arch, at
# times): none of it is the app's QML going wrong
EXPECTED = ("QFSFileEngine::open: No file name specified", "config watching disabled",
            "does not support setting window masks", "QString::arg: Argument missing",
            "Detected locale", "Quickshell was built against Qt")


def write_exe(path, text):
    path.write_text(text)
    path.chmod(0o755)


class Sandbox:
    """A home, XDG folders and a PATH whose beam and cast are stand-ins."""

    def __init__(self):
        self.dir = pathlib.Path(tempfile.mkdtemp(prefix="beam-linux-app-"))
        self.home = self.dir / "home"
        self.bin = self.dir / "bin"
        self.log = self.dir / "calls.log"
        for d in (self.home, self.bin, self.dir / "config", self.dir / "state", self.dir / "cache", self.dir / "data"):
            d.mkdir()
        run = self.dir / "run"
        run.mkdir(mode=0o700)
        write_exe(self.bin / "beam", FAKE_BEAM)
        write_exe(self.bin / "cast", FAKE_CAST)
        (self.dir / "status.json").write_text(json.dumps(STATUS))
        self.log.touch()
        self.env = {
            # The stand-ins first; then this PATH, for sh, readlink and the rest (Nix has no /usr/bin)
            "HOME": str(self.home), "PATH": f"{self.bin}:{os.environ.get('PATH', '/usr/bin:/bin')}",
            "XDG_CONFIG_HOME": str(self.dir / "config"), "XDG_STATE_HOME": str(self.dir / "state"),
            "XDG_CACHE_HOME": str(self.dir / "cache"), "XDG_DATA_HOME": str(self.dir / "data"),
            "XDG_RUNTIME_DIR": str(run), "QT_QPA_PLATFORM": "offscreen", "LANG": "C.UTF-8",
            "FAKE_LOG": str(self.log), "FAKE_STATUS": str(self.dir / "status.json"),
            "BEAM_NO_DISCOVERY": "1", "OMARCHY_PATH": str(self.dir / "no-omarchy"),
            "LGTV_HOST": "127.250.250.250", "SAMSUNGTV_HOST": "127.250.250.250",
            "CAST_HOST": "127.250.250.250", "ROKU_HOST": "127.250.250.250",
            "NO_COLOR": "1",
        }

    def calls(self):
        return self.log.read_text().splitlines()

    def cleanup(self):
        shutil.rmtree(self.dir, ignore_errors=True)


@unittest.skipUnless(QS, "needs Quickshell (qs)")
class SmokeTest(unittest.TestCase):
    """The app loads offscreen, opens its windows, reaches the (stand-in) TV and quits."""

    def setUp(self):
        self.box = Sandbox()
        self.addCleanup(self.box.cleanup)
        self.proc = None

    def tearDown(self):
        if self.proc and self.proc.poll() is None:
            self.proc.kill()
            self.proc.wait(10)

    def start(self, window="remote", **env):
        self.out = open(self.box.dir / "qs.log", "w")
        self.addCleanup(self.out.close)
        self.proc = subprocess.Popen([QS, "-p", str(APP)], env={**self.box.env, "BEAM_WINDOW": window, **env},
                                     stdout=self.out, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)

    def ipc(self, *args):
        r = subprocess.run([QS, "-p", str(APP), "ipc", "call", "beam", *args], env=self.box.env,
                           capture_output=True, text=True, timeout=30, check=False)
        return r.returncode, r.stdout.strip()

    def wait_for(self, check, what, timeout=30):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            self.assertIsNone(self.proc.poll(), f"qs quit while waiting for {what}:\n{self.log()}")
            code, out = self.ipc("state")
            if code == 0 and out:
                state = json.loads(out)
                if check(state):
                    return state
            time.sleep(0.3)
        self.fail(f"no {what} in {timeout}s; last state {out!r}\n{self.log()}")

    def log(self):
        return (self.box.dir / "qs.log").read_text(errors="replace")

    def quit(self):
        self.assertEqual(self.ipc("close")[0], 0)
        self.assertEqual(self.proc.wait(20), 0, self.log())
        unexpected = [ln for ln in self.log().splitlines()
                      if re.search(r"\b(WARN|ERROR|FATAL)\b", ln) and not any(e in ln for e in EXPECTED)]
        self.assertEqual(unexpected, [], self.log())

    def test_the_remote_reaches_the_tv_then_opens_the_caster(self):
        self.start("remote")
        state = self.wait_for(lambda s: s["connected"], "connection to the TV")
        self.assertEqual(state["windows"], ["remote"])
        self.assertEqual(state["titles"], ["TV remote"])
        self.assertEqual(state["tv"], "living_room")
        self.assertFalse(state["rightToLeft"])
        calls = self.box.calls()
        for call in ("beam status --json", "beam tv pipe", "cast watch"):
            self.assertIn(call, calls)
        # the remote's app buttons, for the TV the status named
        self.assertIn("beam -t living_room apps --json", calls)

        self.assertEqual(self.ipc("open", "cast")[0], 0)
        state = self.wait_for(lambda s: s["windows"] == ["remote", "cast"], "the caster")
        self.assertEqual(state["titles"], ["TV remote", "Cast"])
        end = time.monotonic() + 10
        while "beam library list --json" not in self.box.calls() and time.monotonic() < end:
            time.sleep(0.2)
        self.assertIn("cast videos", self.box.calls())
        self.assertIn("beam library list --json", self.box.calls())
        self.quit()

    def test_closing_the_last_window_quits(self):
        self.start("cast")
        self.wait_for(lambda s: s["windows"] == ["cast"], "the caster")
        self.assertNotIn("beam tv pipe", self.box.calls())   # no remote, no pipe to the TV
        self.assertEqual(self.ipc("toggle", "cast")[0], 0)
        self.assertEqual(self.proc.wait(20), 0, self.log())

    def test_arabic_runs_right_to_left(self):
        title = json.loads((APP / "i18n" / "ar.json").read_text(encoding="utf-8"))["remote.windowTitle"]
        self.start("remote", LANGUAGE="ar")
        state = self.wait_for(lambda s: s["connected"], "connection to the TV")
        self.assertEqual(state["language"], "ar")
        self.assertTrue(state["rightToLeft"])
        self.assertEqual(state["titles"], [title])
        self.quit()

    def test_omarchys_language_wins_over_the_locale(self):
        (self.box.dir / "config" / "omarchy").mkdir()
        (self.box.dir / "config" / "omarchy" / "language").write_text("ar\n")
        self.start("remote", LANGUAGE="en")
        state = self.wait_for(lambda s: s["connected"], "connection to the TV")
        self.assertEqual((state["language"], state["rightToLeft"]), ("ar", True))
        self.quit()

    def test_it_follows_the_omarchy_theme_and_has_its_own_look_without(self):
        self.start("remote")
        state = self.wait_for(lambda s: s["connected"], "connection to the TV")
        self.assertEqual((state["omarchyTheme"], state["background"]), (False, "#0e0c09"))   # Beam's own
        self.quit()

        theme = self.box.home / ".local" / "state" / "omarchy" / "current" / "theme"
        theme.mkdir(parents=True)
        (theme / "colors.toml").write_text('foreground = "#c0caf5"\nbackground = "#1a1b26"\naccent = "#7aa2f7"\n')
        self.start("remote")
        state = self.wait_for(lambda s: s["connected"], "connection to the TV")
        self.assertEqual((state["omarchyTheme"], state["background"]), (True, "#1a1b26"))
        self.quit()


class OpenWindowTest(unittest.TestCase):
    """apps/linux/open-window: show the window in a running copy, or start one."""

    def setUp(self):
        self.box = Sandbox()
        self.addCleanup(self.box.cleanup)
        # Only what open-window needs: a stand-in qs, and no real one
        self.tools = self.box.dir / "tools"
        self.tools.mkdir()
        for tool in ("dirname", "readlink"):
            (self.tools / tool).symlink_to(shutil.which(tool))

    def fake_qs(self, running):
        write_exe(self.tools / "qs", textwrap.dedent(f"""\
            #!/bin/sh
            printf '%s|%s\\n' "${{BEAM_WINDOW:-}}" "$*" >> "$FAKE_LOG"
            case "$*" in *" ipc call "*) exit {0 if running else 255} ;; esac
            exit 0
            """))

    def open(self, *args):
        return subprocess.run(["/bin/sh", str(APP / "open-window"), *args], capture_output=True, text=True,
                              env={**self.box.env, "PATH": str(self.tools)}, timeout=30, check=False)

    def test_a_running_copy_shows_it(self):
        self.fake_qs(running=True)
        self.assertEqual(self.open("cast").returncode, 0)
        self.assertEqual(self.box.calls(), [f"|-p {APP} ipc call beam open cast"])

    def test_with_none_running_a_copy_starts(self):
        self.fake_qs(running=False)
        self.assertEqual(self.open("remote", "--toggle").returncode, 0)
        self.assertEqual(self.box.calls(), [f"|-p {APP} ipc call beam toggle remote",
                                            f"remote|--no-duplicate --daemonize -p {APP}"])

    def test_without_quickshell_it_says_so(self):
        r = self.open("remote")
        self.assertEqual(r.returncode, 1)
        self.assertIn("needs Quickshell", r.stderr)

    def test_it_takes_remote_or_cast(self):
        self.fake_qs(running=True)
        self.assertEqual(self.open("tv").returncode, 2)
        self.assertEqual(self.box.calls(), [])


class BeamWindowTest(unittest.TestCase):
    """beam remote --window, beam cast --window and beam gui run the app's open-window."""

    def setUp(self):
        self.box = Sandbox()
        self.addCleanup(self.box.cleanup)

    def app(self, folder):
        folder.mkdir(parents=True)
        write_exe(folder / "open-window", '#!/bin/sh\nprintf \'%s\\n\' "$0 $*" >> "$FAKE_LOG"\n')
        return folder

    def beam(self, *args, path=BEAM, **env):
        return subprocess.run([BASH, str(path), *args], capture_output=True, text=True,
                              env={**self.box.env, **env}, timeout=30, check=False)

    def test_it_runs_the_apps_open_window(self):
        app = self.app(self.box.dir / "app")
        for args, want in ((["remote", "--window"], "remote"), (["cast", "--window", "--toggle"], "cast --toggle"),
                           (["gui"], "cast")):
            with self.subTest(args=args):
                self.box.log.write_text("")
                r = self.beam(*args, BEAM_APP_DIR=str(app))
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertEqual(self.box.calls(), [f"{app}/open-window {want}"])

    def test_a_package_finds_it_in_share(self):
        # /usr/lib/beam-tv/bin/beam (AUR) or $out/lib/beam-tv/bin/beam (Nix): share/beam-tv/apps/linux
        prefix = self.box.dir / "usr"
        (prefix / "lib" / "beam-tv" / "bin").mkdir(parents=True)
        beam = prefix / "lib" / "beam-tv" / "bin" / "beam"
        shutil.copy(BEAM, beam)
        app = self.app(prefix / "share" / "beam-tv" / "apps" / "linux")
        r = self.beam("remote", "--window", path=beam)
        self.assertEqual(r.returncode, 0, r.stderr)
        [call] = self.box.calls()
        script, window = call.split(" ")
        self.assertEqual((pathlib.Path(script).resolve(), window), ((app / "open-window").resolve(), "remote"))

    def test_a_checkout_finds_apps_linux(self):
        self.assertTrue(os.access(APP / "open-window", os.X_OK))
        self.assertTrue((BEAM.parent / ".." / ".." / "apps" / "linux" / "shell.qml").resolve().is_file())

    def test_without_the_app_it_says_so(self):
        lone = self.box.dir / "bin2" / "beam"
        lone.parent.mkdir()
        shutil.copy(BEAM, lone)
        r = self.beam("remote", "--window", path=lone)
        self.assertEqual(r.returncode, 1)
        self.assertIn("remote app isn't installed", r.stderr)


class SourceTest(unittest.TestCase):
    """What the app and the plugin are made of, read from their files."""

    def test_the_app_stands_alone(self):
        # Beam's own Style and widgets: nothing from Omarchy's shell (qs.Commons, qs.Ui)
        for qml in [*APP.glob("*.qml"), *(APP / "Beam").glob("*.qml")]:
            text = qml.read_text(encoding="utf-8")
            with self.subTest(file=qml.name):
                self.assertNotRegex(text, r"import qs\.(Commons|Ui)\b")
                self.assertNotIn("Commons.", text)

    def test_the_shapes_stay(self):
        # A round d-pad and round keys, and pills for the key groups
        remote = (APP / "RemoteWindow.qml").read_text(encoding="utf-8")
        key = remote[remote.index("component RoundKey"):]
        self.assertIn("radius: width / 2", key[:key.index("component KeyGroup")])
        group = remote[remote.index("component KeyGroup"):]
        self.assertIn("radius: height / 2", group)

    def test_the_plugin_opens_the_app_through_beam(self):
        panel = (PLUGIN / "Panel.qml").read_text(encoding="utf-8")
        self.assertIn('Quickshell.execDetached(["beam", window, "--window"]', panel)
        for name in ("RemoteWindow.qml", "CastWindow.qml"):
            self.assertFalse((PLUGIN / name).exists(), name)
        self.assertNotRegex(panel, r"\b(RemoteWindow|CastWindow|LazyLoader)\b")

    @unittest.skipUnless(os.path.isfile("/usr/lib/qt6/bin/qmllint") and os.path.isdir("/usr/lib/qt6/qml/Quickshell"),
                         "needs qmllint and Quickshell's QML modules")
    def test_qmllint(self):
        # Quickshell makes qs.Beam from the Beam folder at run time; qmllint needs a qmldir for it.
        # Only what qmllint can't see is left: outer ids and model roles in delegates.
        with tempfile.TemporaryDirectory() as d:
            beam = pathlib.Path(d) / "qs" / "Beam"
            beam.mkdir(parents=True)
            lines = ["module qs.Beam"]
            for f in sorted((APP / "Beam").iterdir()):
                (beam / f.name).symlink_to(f)
                if f.suffix == ".qml":
                    single = f.read_text(encoding="utf-8").startswith("pragma Singleton")
                    lines.append(f"{'singleton ' if single else ''}{f.stem} 1.0 {f.name}")
            (beam / "qmldir").write_text("\n".join(lines) + "\n")
            r = subprocess.run(["/usr/lib/qt6/bin/qmllint", "-I", d, "-I", "/usr/lib/qt6/qml",
                                *sorted(str(p) for p in APP.glob("*.qml")), *sorted(str(p) for p in beam.glob("*.qml"))],
                               capture_output=True, text=True, timeout=120, check=False)
        left = [ln for ln in (r.stdout + r.stderr).splitlines()
                if ln.startswith(("Warning", "Error")) and not ln.endswith(("[unqualified]", "[missing-property]"))]
        self.assertEqual(left, [])

    def test_every_dynamic_key_has_its_strings(self):
        # Keys made at run time: the caster's TV states and the remote's no-video reasons
        for lang in ("en", "ar"):
            strings = json.loads((APP / "i18n" / f"{lang}.json").read_text(encoding="utf-8"))
            cast = (APP / "CastWindow.qml").read_text(encoding="utf-8")
            self.assertIn('strings.t("cast.tv." + modelData.state)', cast)
            self.assertTrue(any(k.startswith("cast.tv.") for k in strings), lang)


if __name__ == "__main__":
    unittest.main()
