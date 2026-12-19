"""Checks on the Omarchy bar plugin and the remote app it opens (apps/linux) that don't need
Quickshell: their translation catalogs, and the rules `omarchy plugin validate` enforces on the
plugin's folder. tests/test_linux_app.py loads the app itself."""

import json
import os
import pathlib
import re
import shutil
import signal
import subprocess
import tempfile
import unittest
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
PLUGIN = ROOT / ".config" / "omarchy" / "plugins" / "eyad.beam"
I18N = PLUGIN / "i18n"
# The remote and the caster: the remote app's, each folder with its own catalogs
APP = ROOT / "apps" / "linux"
FOLDERS = ((PLUGIN, I18N), (APP, APP / "i18n"))
# Keys are "<file>.<name>": panel, service, remote, cast. One ending in a dot is the start of
# a key made at run time ("service.app." + the name beam gives; core/internal/shared/apps checks those).
KEY = re.compile(r'"((?:panel|service|remote|cast)\.[A-Za-z0-9_.]*[A-Za-z0-9_])"')
PLACEHOLDER = re.compile(r"%\d")
# Plural forms each language needs (CLDR); English needs one and other.
PLURALS = {"en": {"one", "other"}, "ar": {"zero", "one", "two", "few", "many", "other"}}


def catalog(lang, i18n=I18N):
    return json.loads((i18n / f"{lang}.json").read_text(encoding="utf-8"))


def placeholders(text):
    return set(PLACEHOLDER.findall(text))


def english_placeholders(value):
    return placeholders(value["other"] if isinstance(value, dict) else value)


class TranslationTest(unittest.TestCase):
    def test_every_key_the_qml_uses_is_in_english(self):
        for folder, i18n in FOLDERS:
            en = catalog("en", i18n)
            for qml in folder.glob("*.qml"):
                for key in KEY.findall(qml.read_text(encoding="utf-8")):
                    with self.subTest(file=str(qml.relative_to(ROOT)), key=key):
                        self.assertIn(key, en)

    def test_translations_match_english(self):
        for _, i18n in FOLDERS:
            self.match_english(i18n)

    def match_english(self, i18n):
        en = catalog("en", i18n)
        for path in i18n.glob("*.json"):
            lang = path.stem
            if lang == "en":
                continue
            other = catalog(lang, i18n)
            with self.subTest(lang=lang):
                self.assertEqual(set(other) - set(en), set(), "keys English doesn't have")
            for key, value in other.items():
                if key not in en:
                    continue
                with self.subTest(lang=lang, key=key):
                    want = english_placeholders(en[key])
                    self.assertEqual(isinstance(value, dict), isinstance(en[key], dict))
                    if isinstance(value, dict):
                        if lang in PLURALS:
                            self.assertEqual(set(value), PLURALS[lang])
                        # A form for one or two may spell the number out; "other" can't
                        self.assertEqual(placeholders(value["other"]), want)
                        for form in value.values():
                            self.assertLessEqual(placeholders(form), want)
                    else:
                        # The same %1, %2 ... as English, so .arg() fills them all
                        self.assertEqual(placeholders(value), want)

    def test_the_remote_wakes_the_tv_only_from_the_switch_or_once_on_opening(self):
        # Waking on every "off" report turned the TV back on when it was switched off
        # with the remote open, and kept waking an unplugged TV.
        qml = (APP / "RemoteWindow.qml").read_text(encoding="utf-8")
        callers = [line.strip() for line in qml.splitlines()
                   if "wakeTv()" in line and "function wakeTv" not in line]
        self.assertEqual(len(callers), 2, callers)
        self.assertTrue(any("function togglePower" in c for c in callers), callers)
        self.assertTrue(any("needed && !waking" in c for c in callers), callers)

    def test_search_on_the_tv_sends_the_search_on_stdin_for_an_lg_tv_only(self):
        # Shift+Enter or the button: beam youtube search --on-tv, the search on its stdin
        # (never its arguments, which any program here can read), and only for an LG TV
        qml = (APP / "RemoteWindow.qml").read_text(encoding="utf-8")
        self.assertIn('readonly property bool searchesOnTv: svc.tv.backend === "lg"', qml)
        self.assertIn("readonly property bool canSearchOnTv: searchesOnTv && ", qml)
        body = qml[qml.index("function searchOnTv()"):]
        body = body[:body.index("\n  }")]
        self.assertIn("if (!canSearchOnTv) return", body)
        self.assertIn('restartProc(ytTv, ["beam", "youtube", "search", "--on-tv", "--stdin"], q)', body)
        self.assertIn("leaveTextBox()", body)   # the arrows go to the TV, to pick a result
        self.assertIn("Qt.ShiftModifier) && win.canSearchOnTv", qml)
        self.assertEqual(qml.count("win.searchOnTv()"), 2)   # Shift+Enter and the button

    def test_search_on_the_tv_shows_how_it_went(self):
        # beam-core's last line tells shown, left and unsure apart; the remote, the Mac app
        # and beam web match these words in it, so they must stay in its lines
        go = (ROOT / "core" / "internal" / "drivers" / "lg" / "youtube.go").read_text(encoding="utf-8")
        lines = dict(re.findall(r'(?m)^\t(ytShown|ytLeft|ytUnsure) += "([^"]*)"', go))
        self.assertIn("wasn't sent again", lines["ytLeft"])
        self.assertIn("didn't say what's on screen", lines["ytUnsure"])
        for word in ("wasn't sent again", "didn't say what's on screen"):
            self.assertNotIn(word, lines["ytShown"])
        qml = (APP / "RemoteWindow.qml").read_text(encoding="utf-8")
        mac = (ROOT / "macos" / "Sources" / "Beam" / "RemoteSession.swift").read_text(encoding="utf-8")
        web = (ROOT / "core" / "internal" / "web" / "actions.go").read_text(encoding="utf-8")
        self.assertIn("/wasn't sent again/.test(ytTv.outcome)", qml)
        self.assertIn("/didn't say what's on screen/.test(ytTv.outcome)", qml)
        for src in (mac, web):
            self.assertIn("wasn't sent again", src)
            self.assertIn("didn't say what's on screen", src)

    def test_toggle_headless_decides_before_changing_state(self):
        qml = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        body = qml[qml.index("function toggleHeadless()"):]
        body = body[:body.index("\n  }")]
        after = body[body.index("_screenActive ="):]
        self.assertNotIn("screenActive ?", after.replace("_screenActive", ""))

    def test_the_tvs_title_carries_no_markup(self):
        # Any app on the TV sets it, and it reaches the bar's tooltip, which reads rich text
        qml = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        line = next(ln for ln in qml.splitlines() if "property string nowTitle" in ln)
        self.assertIn('.replace(/</g, "‹").replace(/>/g, "›")', line)
    def test_optimistic_state_waits_for_the_action_to_start(self):
        # run() turns an action away while another runs; state set before it would
        # show, say, an active screen for the settle time with no command run
        qml = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        run = qml[qml.index("function run(args"):]
        run = run[:run.index("\n  }")]
        self.assertIn("return false", run)
        self.assertIn("return true", run)
        for name in ("setTvPower", "setScreen", "setScreenLayout", "toggleHeadless", "cancelSleep"):
            with self.subTest(name):
                body = qml[qml.index(f"function {name}("):]
                body = body[:body.index("\n  }")]
                call = re.search(r"if \(!?run\(", body)
                self.assertIsNotNone(call, "run() must be checked")
                for state in ("_screenActive =", "_tvPower =", "sleepEnd =", "Settle.restart()"):
                    if state in body:
                        self.assertGreater(body.index(state), call.start(), state)

    def test_english_plurals_have_one_and_other(self):
        for _, i18n in FOLDERS:
            for key, value in catalog("en", i18n).items():
                if isinstance(value, dict):
                    with self.subTest(key=key):
                        self.assertEqual(set(value), PLURALS["en"])


class LogTest(unittest.TestCase):
    """The plugin's lines in beam's log (beam logs)."""

    def test_every_process_logs_how_it_failed(self):
        for qml in [*PLUGIN.glob("*.qml"), *APP.glob("*.qml")]:
            text = qml.read_text(encoding="utf-8")
            for m in re.finditer(r"(?m)^\s*onExited: (.*)", text):
                # a Timer's, not a process's; beam log's own, which mustn't log itself; and a probe
                # whose non-zero exit is its answer
                if any(w in m.group(1) for w in ("primed = false", "never logged itself", "not a failure")):
                    continue
                handler = text[m.start():m.start() + 400]
                with self.subTest(file=qml.name, at=m.start()):
                    self.assertRegex(handler, r"logFailure\((command|\[\"beam\"[^]]*\]), code")

    def test_a_failing_watcher_backs_off_and_repeats_are_counted(self):
        for name, timer in (("Service.qml", "castWatchRestart"), ("CastWindow.qml", "restartWatch")):
            text = (APP / name).read_text(encoding="utf-8")
            with self.subTest(file=name):
                self.assertIn(f"Math.min({timer}.interval * 2, 60000)", text)
        for folder in (PLUGIN, APP):
            service = (folder / "Service.qml").read_text(encoding="utf-8")
            log = service[service.index("function log(level, message)"):service.index("function sendLog")]
            self.assertIn("key === lastLogged && now - lastLoggedAt < 60000", log)
            self.assertIn("repeated", log)

    def test_a_line_goes_through_beam_log_on_stdin(self):
        for folder in (PLUGIN, APP):
            service = (folder / "Service.qml").read_text(encoding="utf-8")
            self.assertIn('command: ["beam", "log", "plugin", level, "--stdin"]', service)
            words = service[service.index("function commandWords"):]
            self.assertIn("break", words[:words.index("\n  }")])   # stops at the first word that isn't a command's

    @unittest.skipUnless(shutil.which("qs"), "needs Quickshell")
    def test_a_blocked_log_never_piles_up_processes(self):
        """Ten failures at once against a `beam log` that hangs: two run at a time, each is
        stopped after 5 s, the rest are counted into the next line, and none is left running."""
        for folder in (PLUGIN, APP):   # the bar widget's copy and the remote app's
            with self.subTest(folder=folder.name):
                self.check_a_blocked_log(folder / "Service.qml")

    def check_a_blocked_log(self, path):
        service = path.read_text(encoding="utf-8")
        start = service.index("  property string lastLogged")
        end = service.index("\n  }\n", service.index("  Component {\n    id: logJob", start)) + len("\n  }\n")
        block = service[start:end]
        with tempfile.TemporaryDirectory() as d:
            root = pathlib.Path(d)
            (root / "bin").mkdir()
            calls = root / "calls"
            beam = root / "bin" / "beam"
            beam.write_text(f'#!/bin/sh\necho "start $$" >>"{calls}"\ncat >>"{calls}"\nexec sleep 60\n')
            beam.chmod(0o755)
            (root / "shell.qml").write_text(
                "import QtQuick\nimport Quickshell\nimport Quickshell.Io\nShellRoot {\n  id: root\n" + block + """
  property int peak: 0
  Timer { interval: 50; repeat: true; running: true; onTriggered: root.peak = Math.max(root.peak, root.logJobs) }
  Component.onCompleted: { for (let i = 0; i < 10; i++) root.log("WARN", "failure " + i) }
  Timer { interval: 6500; running: true; onTriggered: { console.log("PEAK " + root.peak); root.log("WARN", "after") } }
  Timer { interval: 7500; running: true; onTriggered: Qt.quit() }
}
""")
            env = {"PATH": f"{root / 'bin'}:/usr/bin:/bin", "HOME": str(root), "QT_QPA_PLATFORM": "offscreen",
                   "XDG_RUNTIME_DIR": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                   "XDG_STATE_HOME": str(root / "state"), "XDG_CACHE_HOME": str(root / "cache")}
            r = subprocess.run(["qs", "-p", str(root / "shell.qml")], env=env, capture_output=True,
                               text=True, timeout=60, check=False)
            out = r.stdout + r.stderr
            lines = calls.read_text().splitlines() if calls.exists() else []
            pids = [int(line.split()[1]) for line in lines if line.startswith("start ")]
            alive = []
            for n, pid in enumerate(pids):
                try:
                    os.kill(pid, 0)
                except ProcessLookupError:
                    continue
                alive.append(n)
                os.kill(pid, signal.SIGTERM)
            self.assertIn("PEAK 2", out, out)
            self.assertEqual(len(pids), 3, lines)
            self.assertIn("(8 earlier lines weren't logged: the log was busy) after", lines)
            # the first two ran past their 5 s and were stopped; the third was still within its
            # 5 s when this test's shell quit, so it's only cleaned up here
            self.assertNotIn(0, alive)
            self.assertNotIn(1, alive)

    def test_the_bars_command_words_are_beams(self):
        import sys
        sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent / "contract"))
        import harness
        for directory in (PLUGIN, APP):
            service = (directory / "Service.qml").read_text(encoding="utf-8")
            listed = service[service.index("property var knownWords: ["):]
            known = set(re.findall(r'"([^"]+)"', listed[:listed.index("]")]))
            self.assertLessEqual(harness.command_words() - {""}, known)


def install_command():
    """Panel.qml's installCommand, the JS string concatenation joined back into one line."""
    qml = (PLUGIN / "Panel.qml").read_text(encoding="utf-8")
    expr = qml[qml.index("property string installCommand:"):]
    expr = expr[expr.index(":") + 1:expr.index("\n  function runInstall")]
    return "".join(json.loads(part) for part in re.findall(r'"(?:[^"\\]|\\.)*"', expr))


class InstallBeamTest(unittest.TestCase):
    """The widget added before Beam: Install Beam runs the right install in a terminal."""

    def run_install(self, tools, code=0):
        with tempfile.TemporaryDirectory() as d:
            root = pathlib.Path(d)
            fake, log = root / "bin", root / "calls"
            fake.mkdir()
            for tool in tools:
                (fake / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{log}"\n')
                (fake / tool).chmod(0o755)
            env = {"PATH": str(fake), "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                   "XDG_STATE_HOME": str(root / "state"), "XDG_DATA_HOME": str(root / "data"),
                   "XDG_CACHE_HOME": str(root / "cache"), "XDG_RUNTIME_DIR": str(root / "run"),
                   "BEAM_NO_DISCOVERY": "1"}
            r = subprocess.run([shutil.which("bash") or "/bin/bash", "-c", install_command()], env=env,
                               capture_output=True, text=True, timeout=30, check=False)
            self.assertEqual(r.returncode, code, r.stderr)
            return (log.read_text().splitlines() if log.exists() else []), r.stdout

    def test_arch_takes_the_aur_package(self):
        self.assertEqual(self.run_install(["pacman", "yay", "paru"])[0], ["yay -S --needed beam-tv-bin"])
        self.assertEqual(self.run_install(["pacman", "paru", "nix"])[0], ["paru -S --needed beam-tv-bin"])
        calls, out = self.run_install(["pacman", "nix"], code=1)
        self.assertEqual(calls, [])
        self.assertIn("aur.archlinux.org/packages/beam-tv-bin", out)

    def test_elsewhere_nix_then_homebrew_then_the_guide(self):
        self.assertEqual(self.run_install(["nix", "brew"])[0], ["nix profile install github:eyadsibai/beam-tv"])
        self.assertEqual(self.run_install(["brew"])[0], ["brew install eyadsibai/tap/beam-tv"])
        calls, out = self.run_install([], code=1)
        self.assertEqual(calls, [])
        self.assertIn("https://github.com/eyadsibai/beam-tv#install", out)

    def test_the_panel_installs_instead_of_linking(self):
        qml = (PLUGIN / "Panel.qml").read_text(encoding="utf-8")
        self.assertNotIn("openUrlExternally", qml)
        self.assertIn('Quickshell.execDetached(["omarchy-launch-floating-terminal-with-presentation", root.installCommand])', qml)
        self.assertIn("if (media.missingCli) root.runInstall()", qml)   # Enter
        row = qml[qml.index('label: strings.t("panel.install")'):]
        self.assertIn("onActivated: root.runInstall()", row[:row.index("}")])


    def test_it_keeps_looking_for_beam_without_flipping_the_panel(self):
        # As long as beam is missing (not only for a while after Install Beam), and with a
        # side process: recheck() clears missingCli, which would flash the panel each time
        qml = (PLUGIN / "Panel.qml").read_text(encoding="utf-8")
        timer = qml[qml.index("id: installDone"):]
        timer = timer[:timer.index("\n  }")]
        self.assertIn("running: media.missingCli", timer)
        self.assertIn("interval: fastTries > 0 ? 20000 : 120000", timer)
        self.assertNotIn("recheck", timer)
        probe = qml[qml.index("id: beamProbe"):]
        probe = probe[:probe.index("\n  }")]
        self.assertIn('command: ["sh", "-c", "command -v beam >/dev/null"]', probe)
        self.assertIn("if (code === 0 && media.missingCli) media.recheck()", probe)
        self.assertNotRegex(qml, r"missingCli\s*=[^=]")
        # An install over IPC while beam is there mustn't start the timer for good
        run = qml[qml.index("function runInstall()"):]
        run = run[:run.index("\n  }")]
        self.assertIn("if (media.missingCli) installDone.restart()", run)


class TidyTest(unittest.TestCase):
    def test_commons_is_imported_and_used_one_way(self):
        # Every file imports qs.Commons as Commons and reaches Color, I18n and Translations
        # through it; Style, as in Omarchy's own plugins, unqualified (with import qs.Commons)
        for qml in PLUGIN.glob("*.qml"):
            text = qml.read_text(encoding="utf-8")
            with self.subTest(file=qml.name):
                self.assertIn("\nimport qs.Commons as Commons\n", text)
                self.assertIsNone(re.search(r"(?<![\w.])(Color|I18n|Translations)\b(?=[.\s{])", text))
                if re.search(r"(?<![\w.])Style\.", text):
                    self.assertIn("\nimport qs.Commons\n", text)

    def test_the_bar_icon_takes_the_bars_foreground(self):
        # barForeground, so the icon reads on a transparent bar; the panel keeps the popups' colours
        qml = (PLUGIN / "Panel.qml").read_text(encoding="utf-8")
        button = qml[qml.index("  BarIconButton {"):]
        button = button[:button.index("\n  }")]
        self.assertIn("foreground: root.barForeground", button)

    def test_the_bar_icon_fits_a_vertical_bar(self):
        # One glyph and no label or fixed size: BarIconButton sizes it from bar.vertical
        qml = (PLUGIN / "Panel.qml").read_text(encoding="utf-8")
        button = qml[qml.index("  BarIconButton {"):]
        button = button[:button.index("\n  }")]
        for prop in ("labelText:", "fixedWidth:", "fixedHeight:", "width:", "height:"):
            self.assertNotRegex(button, rf"\n    {prop}")
        self.assertIn("implicitWidth: button.implicitWidth\n  implicitHeight: button.implicitHeight", qml)

    @unittest.skipUnless(os.path.isfile("/usr/lib/qt6/bin/qmllint")
                         and os.path.isfile(os.path.join(os.environ.get("OMARCHY_PATH", "/usr/share/omarchy"), "shell/Commons/qmldir")),
                         "needs qmllint and Omarchy's shell")
    def test_qmllint(self):
        # Only what qmllint can't see is left: outer ids and model roles in delegates (Omarchy's
        # plugins don't bind components either) and Omarchy's untyped bar and Style members
        shell = pathlib.Path(os.environ.get("OMARCHY_PATH", "/usr/share/omarchy")) / "shell"
        with tempfile.TemporaryDirectory() as d:
            (pathlib.Path(d) / "qs").mkdir()
            for module in ("Commons", "Ui"):
                (pathlib.Path(d) / "qs" / module).symlink_to(shell / module)
            r = subprocess.run(["/usr/lib/qt6/bin/qmllint", "-I", d, "-I", "/usr/lib/qt6/qml",
                                *sorted(str(p) for p in PLUGIN.glob("*.qml"))],
                               capture_output=True, text=True, timeout=120, check=False)
        left = [ln for ln in (r.stdout + r.stderr).splitlines()
                if ln.startswith(("Warning", "Error")) and not ln.endswith(("[unqualified]", "[missing-property]"))]
        self.assertEqual(left, [])


class LinkTest(unittest.TestCase):
    """A link pasted into the remote: either of its boxes plays it, never searches for it."""

    qml = (APP / "RemoteWindow.qml").read_text(encoding="utf-8")

    def body(self, name, qml=None):
        qml = qml or self.qml
        start = qml.index(f"function {name}(")
        return qml[start:qml.index("\n  }", start) + 4]

    # Whether a box holds a link, and what kind: Service.linkKind, run on the shared cases in
    # tests/test_links.py

    def test_the_cast_search_plays_a_link(self):
        # It only matched video names, so a pasted link found nothing and Enter did nothing
        box = self.qml[self.qml.index("id: videoSearch"):]
        accepted = box[box.index("onAccepted"):box.index("\n          }")]
        self.assertIn("win.playCastLink(false)", accepted)
        self.assertIn('if (castLink !== "") return []', self.qml)

    def test_a_link_is_never_searched_for_or_typed(self):
        self.assertIn('if (linkKind(q) !== "") { playLinkText(', self.body("searchYouTube"))
        self.assertIn("now = \"\"", self.body("syncText"))
        type_box = self.qml[self.qml.index("id: typeBox"):]
        accepted = type_box[type_box.index("onAccepted"):]
        self.assertLess(accepted.index("win.typedIsLink"), accepted.index("win.searchYouTube"))

    def test_a_youtube_video_opens_the_app_and_a_link_with_none_says_so(self):
        play = self.body("playLinkText")
        self.assertIn('kind === "youtubeNoVideo"', play)
        self.assertIn("svc.youTubeNoVideoMessage(link)", play)
        self.assertIn('startYouTube(link', play)
        self.assertIn('svc.castInput([add ? "add" : "play"], [link])', play)

    def test_a_failure_stays_long_enough_to_read(self):
        timer = next(ln for ln in self.qml.splitlines() if "id: ytStatusClear" in ln)
        self.assertIn("win.ytFailed ? 60000", timer)

    def test_the_caster_opens_a_youtube_video_in_the_app(self):
        qml = (APP / "CastWindow.qml").read_text(encoding="utf-8")
        play = self.body("playLink", qml)
        self.assertIn("if (!svc.playYouTubeLink(query)) return", play)   # one starting: the box keeps it
        self.assertIn("if (!queryHasVideo) return", play)
        service = (APP / "Service.qml").read_text(encoding="utf-8")
        self.assertIn('command: ["beam", "tv", "youtube", "--stdin"]', service)

    def test_the_casters_youtube_run_has_its_own_status(self):
        service = (APP / "Service.qml").read_text(encoding="utf-8")
        play = self.body("playYouTubeLink", service)
        self.assertNotIn("actionStatus", play)
        self.assertNotIn("runningLabel", play)
        self.assertIn('youtubeStatus = strings.t("service.youtube.busy")', play)
        proc = service[service.index("id: youtubeProcess"):]
        proc = proc[:proc.index("\n  }\n")]
        self.assertNotIn("actionStatus", proc)
        self.assertIn("remote.yt.waking", proc)
        self.assertIn("remote.yt.pickAccount", proc)
        self.assertIn("svc.youtubeStatus", (APP / "CastWindow.qml").read_text(encoding="utf-8"))

    def test_every_no_video_reason_has_a_message(self):
        for lang in ("en", "ar"):
            for reason in ("playlist", "channel", "cut", "page", "other"):
                with self.subTest(lang=lang, reason=reason):
                    self.assertIn(f"remote.link.noVideo.{reason}", catalog(lang, APP / "i18n"))


class ActionErrorTest(unittest.TestCase):
    """Why an action failed (an app that didn't open, #303) stays said until the next action or for
    8 s: the status that the action's end asks for doesn't clear it. Quickshell isn't here to run
    Service.qml, so this reads it."""

    def setUp(self):
        self.qml = (PLUGIN / "Service.qml").read_text(encoding="utf-8")

    def body(self, start):
        """The lines from `start` to the next line at its indent."""
        i = self.qml.index(start)
        indent = len(start) - len(start.lstrip())
        lines = self.qml[i:].split("\n")
        end = next(n for n, line in enumerate(lines[1:], 1) if line.strip() and len(line) - len(line.lstrip()) <= indent)
        return "\n".join(lines[:end])

    def test_the_status_leaves_an_actions_error_be(self):
        status = self.body("  function applyStatus(text) {")
        for line in status.splitlines():
            if re.search(r'\blastError = ""', line):
                self.assertIn("!errorHold.running", line)

    def test_an_actions_failure_is_held_for_8_seconds(self):
        self.assertRegex(self.qml, r"Timer \{ id: errorHold; interval: 8000;")
        self.assertIn("errorHold.restart()", self.body("  function holdError(text) {"))

    def test_a_held_errors_timer_leaves_a_newer_error_be(self):
        # An app fails at 0 s, the status fails at 4 s: at 8 s the app's timer clears only its own
        self.assertRegex(self.body("  function holdError(text) {"), r"\bheldError = text\b")
        self.assertRegex(self.qml, r"Timer \{ id: errorHold; interval: 8000; onTriggered: if "
                                   r"\(!actionProcess\.running && root\.lastError === root\.heldError\) "
                                   r'root\.lastError = "" \}')
        for process in ("actionProcess", "youtubeProcess", "volumeProcess"):
            with self.subTest(process=process):
                exited = self.body(f"  Process {{\n    id: {process}\n").split("onExited", 1)[1]
                self.assertNotRegex(exited, r"root\.lastError =")
                self.assertIn("root.holdError(", exited)

    def test_the_next_action_clears_it(self):
        # the volume and mute keys and casting too, which run what they run without run()
        for start in ("  function run(args, label, kind) {", "  function playYouTubeLink(link) {",
                      "  function runVolume(args) {", "  function castInput(args, targets) {"):
            with self.subTest(start=start.strip()):
                body = self.body(start)
                self.assertIn("errorHold.stop()", body)
                self.assertRegex(body, r'\blastError = ""')

    def test_cast_input_holds_the_line_break_error(self):
        cast = self.body("  function castInput(args, targets) {")
        self.assertRegex(cast, r'root\.holdError\(strings\.t\("service\.castLineBreak"\)\)\s*\n\s*return')

    def test_macos_remote_actions_clear_the_previous_error(self):
        sources = ROOT / "macos" / "Sources" / "Beam"
        for name, actions in {
            "RemoteSession": ("send", "searchYouTube", "searchYouTubeOnTV", "startYouTube", "playLink"),
            "Caster": ("command", "cast", "playYouTube"),
        }.items():
            swift = (sources / f"{name}.swift").read_text()
            for action in actions:
                with self.subTest(source=name, action=action):
                    body = re.search(rf"(?ms)^    (?:private )?func {action}\(.*?(?=^    (?:private )?func |^}})", swift)
                    self.assertIsNotNone(body)
                    self.assertRegex(body[0], r"store\??\.newAction\(\)")
        remote = (sources / "RemoteView.swift").read_text()
        self.assertIn("session.store = store", remote)
        self.assertRegex(remote, r'store\.newAction\(\)\s+Shell\.fire\("beam", \["tv", "peek"\]')
        self.assertIn("Caster(store: store)", (sources / "BeamApp.swift").read_text())


class ManifestTest(unittest.TestCase):
    """What omarchy-plugin-validate checks, for CI where Omarchy isn't installed."""

    def setUp(self):
        self.manifest = json.loads((PLUGIN / "manifest.json").read_text())

    def test_required_fields(self):
        m = self.manifest
        self.assertEqual(m["schemaVersion"], 1)
        self.assertEqual(m["id"], PLUGIN.name)
        for field in ("name", "version", "kinds", "entryPoints"):
            self.assertIn(field, m)

    def test_entry_points_exist_and_stay_inside(self):
        for kind, entry in self.manifest["entryPoints"].items():
            with self.subTest(kind=kind):
                self.assertFalse(entry.startswith("/") or ".." in entry.split("/"))
                self.assertTrue((PLUGIN / entry).is_file())

    def test_no_symlinks(self):
        self.assertEqual([p for p in PLUGIN.rglob("*") if p.is_symlink()], [])


if __name__ == "__main__":
    unittest.main()
