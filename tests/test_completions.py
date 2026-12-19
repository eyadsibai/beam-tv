"""The shell completions offer every subcommand each command's --help lists, the TV,
speaker and scene names beam knows, and for `beam tv` the commands of the TV it would
talk to. bash is checked by running its completion function, fish with `complete -C`,
and zsh by driving its line editor on a pty (tests/zsh_complete.zsh), when installed."""

import contextlib
import os
import pathlib
import re
import shutil
import subprocess
import tempfile
import sys
import unittest
from unittest import mock
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "tests" / "contract"))
import harness  # noqa: E402
BASH = ROOT / ".local" / "share" / "bash-completion" / "completions"
FISH = ROOT / ".config" / "fish" / "completions"
ZSH = ROOT / ".local" / "share" / "zsh" / "site-functions"
TOOLS = ["beam", "cast", "tv-screen", "dlna"]
# An LG TV's commands are beam-core's (beam tv <command>): its help text, in Go
TV_GO = ROOT / "core" / "internal" / "cli" / "tv.go"
LG = "beam -t living_room tv"
SAMSUNG = "beam -t office tv"
# ...and an Android TV's and one's over HDMI-CEC, with help texts of their own
VOICE_GO = ROOT / "core" / "internal" / "cli" / "voice.go"
ANDROID = "beam -t bedroom tv"
CEC = "beam -t desk tv"
# bedroom is the current TV (an Android TV, by an alias), living_room an LG, box casting
# only, kitchen a Chromecast, desk one over HDMI-CEC (by an alias), and office a Samsung that
# only the learned file knows
PLAIN = """BEAM_TV=bedroom
BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
export BEAM_TV_bedroom="android 192.168.1.31"
BEAM_TV_box="other 192.168.1.40"
BEAM_TV_kitchen="chromecast 192.168.1.45"
BEAM_TV_desk="hdmi auto"
BEAM_SONOS_arc=192.168.1.50
BEAM_SPEAKER_den="heos 192.168.1.51"
BEAM_LIBRARY_home="jellyfin http://192.168.1.70:8096 user=u1"
BEAM_LIBRARY_old=""   # switched off: beam library ignores it, so completion does too
"""
# A line that runs when the config is sourced: completion never does. beam refuses settings
# like it (they aren't plain), so beam --help is read with PLAIN alone.
CONFIG = PLAIN + 'echo "* ran      lg"; touch "$HOME/ran"\n'
LEARNED = 'BEAM_TV_office="tizen 192.168.1.60"\nexport BEAM_LIBRARY_plex="plex http://192.168.1.71:32400"\n'
TVS = {"living_room", "bedroom", "box", "kitchen", "desk", "office"}
# beam tv on a Chromecast: beam's own wrapper
CHROMECAST = {"status", "host", "on", "vol", "volume", "mute", "unmute", "play", "pause", "stop", "youtube", "cast"}
# Where `beam tv <Tab>` lands: a command only that kind of TV has
ONLY = {"lg": "notify", "samsung": "find", "androidtv": "next", "dlna": "volume"}
ZSH_BIN = shutil.which("zsh")
# What cast does that `beam cast` doesn't pass on: for the window, not for people
CAST_INTERNAL = {"watch", "videos", "thumbs"}


def tv_subcommands(const):
    """The commands beam tv's help (the constant in core/internal/cli/tv.go) lists."""
    go, start = TV_GO.read_text(encoding="utf-8"), f"const {const} = `"
    text = go[go.index(start) + len(start):]
    return parse_help(text[:text.index("`")], "beam tv")


def lg_subcommands():
    return tv_subcommands("tvHelpText")


def samsung_subcommands():
    return tv_subcommands("samsungHelp")


def cec_subcommands():
    """The commands beam tv's help lists for a TV over HDMI-CEC (cecHelp in voice.go)."""
    go = VOICE_GO.read_text(encoding="utf-8")
    text = go[go.index("const cecHelp = `") + len("const cecHelp = `"):]
    return parse_help(text[:text.index("`")], "beam tv")


def android_subcommands():
    """The commands beam tv's help lists for an Android TV (androidtvHelp in voice.go)."""
    go, start = VOICE_GO.read_text(encoding="utf-8"), "const androidtvHelp = `"
    # (a ` in it is written ` + "`" + `, which isn't its end)
    text = go[go.index(start) + len(start):].replace('` + "`" + `', "'")
    return parse_help(text[:text.index("`")], "beam tv")


def help_subcommands(tool, env):
    """The subcommands a tool's --help lists: `  samsungtv on | off`, `  cast play|pause|stop`,
    `  cast remove <n> | move <n> <m> | clear`, ..."""
    if tool == "tv-screen" and sys.platform != "linux":
        # Its executable correctly refuses every command off Linux, but its
        # completion definitions still need to match the Linux command's help.
        text = (ROOT / "core/internal/screen/help.txt").read_text()
    else:
        out = subprocess.run([tool, "--help"], capture_output=True, text=True, timeout=60, check=False, env=env)
        text = out.stdout + out.stderr
    return parse_help(text, tool)


def parse_help(text, tool):
    """The subcommands in help text whose lines start `  <tool> <subcommand>`."""
    found = set()
    n = len(tool.split())
    for line in text.splitlines():
        words = line.split()[n - 1:]
        if not line.startswith(f"  {tool} ") or len(words) < 2 or words[1][0] in "[<-":
            continue
        found.update(words[1].split("|"))
        for bar, word in zip(words[2:], words[3:], strict=False):  # ... | speakers, ... | clear
            if bar == "|" and word[0] not in "[<-":
                found.add(word)
    return found


class HelpSourceTests(unittest.TestCase):
    def test_linux_only_screen_completion_help_on_darwin(self):
        with mock.patch.object(sys, "platform", "darwin"), mock.patch.object(
            subprocess, "run", side_effect=AssertionError("the Linux-only tool cannot print help on Darwin")
        ):
            self.assertLessEqual({"extend", "off", "status", "toggle", "headless"}, help_subcommands("tv-screen", {}))


class Completions(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        home = pathlib.Path(cls.tmp.name)
        conf, state = home / "config" / "beam", home / "state" / "beam"
        (conf / "scenes").mkdir(parents=True)
        state.mkdir(parents=True)
        (conf / "config").write_text(PLAIN)
        (state / "learned").write_text(LEARNED)
        (conf / "scenes" / "movie night").write_text("tv on\n")
        (conf / "scenes" / "morning").write_text("tv on\n")
        (home / "videos").mkdir()
        (home / "videos" / "movie.mkv").write_text("")
        (home / "videos" / "status").write_text("")
        cls.videos = home / "videos"
        binary = harness.install_beam(home / "bin" / "beam")
        for tool in ("cast", "dlna", "tv-screen"):
            (binary.parent / tool).symlink_to(binary)
        cls.env = {**os.environ, "HOME": str(home), "XDG_CONFIG_HOME": str(home / "config"),
                   "XDG_STATE_HOME": str(home / "state"), "PATH": f"{binary.parent}{os.pathsep}{os.environ['PATH']}"}
        cls.env.pop("BEAM_TV", None)
        cls.env.pop("BEAM_PYTHON", None)
        cls.env.pop("BEAM_SONOS", None)
        cls.subs = {t: help_subcommands(t, cls.env) for t in TOOLS}
        (conf / "config").write_text(CONFIG)
        cls.subs[LG], cls.subs[SAMSUNG] = lg_subcommands(), samsung_subcommands()
        cls.subs[ANDROID], cls.subs[CEC] = android_subcommands(), cec_subcommands()

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def test_help_is_parsed(self):
        for tool in [*TOOLS, LG, SAMSUNG, ANDROID, CEC]:
            self.assertGreaterEqual(len(self.subs[tool]), 5, tool)
        self.assertIn("speakers", self.subs["beam"])
        self.assertIn("rew", self.subs[LG])
        self.assertIn("pair", self.subs[SAMSUNG])
        self.assertLessEqual({"find", "host", "on", "off", "prev"}, self.subs[CEC])
        self.assertLessEqual({"adb", "pair", "playing", "seek"}, self.subs[ANDROID])
        self.assertLessEqual({"move", "clear", "prev", "jump"}, self.subs["cast"])
        self.assertLessEqual(CAST_INTERNAL, self.subs["cast"])

    def check_shell(self, complete):
        """The checks every shell passes. complete("beam -t ", env=None) -> the set of matches."""
        home = pathlib.Path(self.tmp.name)
        (home / "ran").unlink(missing_ok=True)   # (beam never runs the config: none yet)
        self.addCleanup(lambda: self.assertFalse((home / "ran").exists(), "a completion ran the config"))
        log = home / "state" / "beam" / "beam.log"
        lines = log.read_text() if log.exists() else ""
        self.addCleanup(lambda: self.assertEqual(log.read_text() if log.exists() else "", lines, "a completion logged"))
        for tool in [*TOOLS, LG, SAMSUNG, ANDROID, CEC]:
            with self.subTest(tool=tool):
                self.assertLessEqual(self.subs[tool], complete(f"{tool} "))
        self.assertEqual(complete("beam -t "), TVS)
        self.assertEqual(complete("beam --tv "), TVS)
        self.assertEqual(complete("beam link "), {"arc", "den", "none"})
        self.assertEqual(complete("beam --speaker "), {"arc", "den"})
        # bash and zsh complete what follows the =; fish completes the whole word
        self.assertEqual({w.rsplit("=", 1)[-1] for w in complete("beam --tv=of")}, {"office"})
        # After the subcommand, -t is the tool's own (beam tv type -t would be text), not a TV
        self.assertFalse(complete("beam tv type -t ") & TVS)
        self.assertIn("morning", complete("beam mo"))
        # beam tv follows the TV beam would pick: by name, prefix, kind or alias, the
        # learned file, the last -t, --tv and --tv=
        for line, kind in [("beam tv ", "androidtv"), ("beam -t living_room tv ", "lg"),
                           ("beam -t liv tv ", "lg"), ("beam -t samsung tv ", "samsung"),
                           ("beam --tv office tv ", "samsung"), ("beam --tv=office tv ", "samsung"),
                           ("beam -t box tv ", "dlna"), ("beam -t office -t bed tv ", "androidtv")]:
            with self.subTest(line=line):
                got = complete(line)
                self.assertIn(ONLY[kind], got)
                self.assertFalse(got & (set(ONLY.values()) - {ONLY[kind]}), got)
        self.assertEqual(complete("beam -t kitchen tv "), CHROMECAST)
        self.assertEqual(complete("beam -t kitchen tv vol "), {"up", "down"})
        self.assertLessEqual({"VOLUMEUP", "VOLUMEDOWN"}, complete("beam tv key VOL"))
        # The sleep timer: beam tv off --in <time> | --cancel, on a TV beam can turn off
        self.assertEqual(complete("beam tv off --"), {"--in", "--cancel"})
        self.assertEqual(complete("beam -t living_room tv off --"), {"--in", "--cancel"})
        self.assertLessEqual({"45m", "1h30m"}, complete("beam tv off --in "))
        self.assertFalse(complete("beam -t box tv off --"))
        self.assertFalse(complete("beam -t kitchen tv off --"))  # a Chromecast can't be turned off either
        # Over HDMI-CEC: its commands and keys, and no apps
        got = complete("beam -t desk tv ")
        self.assertFalse(got & {"app", "notify", "youtube", "type"}, got)
        self.assertLessEqual({"PLAYPAUSE", "GUIDE"}, complete("beam -t desk tv key "))
        self.assertEqual(complete(f"{CEC} find --"), {"--json"})
        self.assertEqual(complete("beam adapters --"), {"--json"})
        self.assertEqual(complete(f"{SAMSUNG} find --"), set())   # beam tv find has no --json on a Samsung TV
        self.assertLessEqual({"SOURCE", "RETURN", "CHUP"}, complete(f"{SAMSUNG} key "))
        self.assertEqual(complete(f"{SAMSUNG} vol "), {"up", "down"})
        self.assertEqual(complete("beam screen audio "), {"tv", "local", "toggle"})
        self.assertEqual(complete("cast play --"), {"--transcode", "--no-subs", "--folder", "--library", "--stdin", "--to", "--all"})
        # beam cast offers cast's queue commands and files, and completes a queue command as cast does
        self.assertLessEqual(self.subs["cast"] - CAST_INTERNAL, complete("beam cast "))
        self.assertFalse(CAST_INTERNAL & complete("beam cast "))
        self.assertIn("movie.mkv", {pathlib.Path(w).name for w in complete(f"beam cast {self.videos}/mo")})
        self.assertEqual(complete("beam cast --"), {"--transcode", "--no-subs", "--folder", "--library", "--stdin", "--to", "--all",
                                                    "--window"})
        # The remote and the caster in a window (Linux): --window, then --toggle or --check
        self.assertEqual(complete("beam remote --"), {"--window"})
        self.assertEqual(complete("beam remote --window --"), {"--toggle", "--check"})
        self.assertEqual(complete("beam -t box cast --window --"), {"--toggle", "--check"})
        self.assertEqual(complete("beam cast play --"), {"--transcode", "--no-subs", "--folder", "--library", "--stdin", "--to", "--all"})
        self.assertEqual(complete("beam -t box cast status --"), {"--json"})
        # beam library: its commands, the server kinds, and the libraries set up (config and learned)
        self.assertEqual(complete("beam library "), {"add", "list", "remove", "search", "recent"})
        self.assertEqual(complete("beam library add "), {"jellyfin", "plex"})
        self.assertEqual(complete("beam library add jellyfin http://jf:8096 --"), {"--name", "--user", "--api-key"})
        self.assertEqual(complete("beam library add plex http://px:32400 --"), {"--name"})  # the rest are Jellyfin's
        self.assertEqual(complete("beam library remove "), {"home", "plex"})
        self.assertEqual(complete("beam library search news --library "), {"home", "plex"})
        self.assertEqual(complete("beam library recent --"), {"--json", "--library", "--limit"})
        self.assertEqual(complete("beam library search --"), {"--json", "--library", "--limit", "--stdin"})
        # A file named like a queue command doesn't change that: beam runs the command
        with contextlib.chdir(self.videos):
            self.assertEqual(complete("beam -t box cast status --"), {"--json"})
        self.assertEqual(complete("beam apps --"), {"--json", "--refresh", "--all"})
        self.assertEqual(complete("beam -t box apps --r"), {"--refresh"})
        self.assertEqual(complete(f"{LG} vol "), {"up", "down"})
        # A link or a search may come on stdin instead
        for line in (f"{LG} youtube --", f"{ANDROID} open --", f"{ANDROID} ytsearch --", f"{SAMSUNG} youtube --",
                     "beam tv youtube --", "beam youtube --"):
            self.assertEqual(complete(line), {"--stdin"}, line)
        # ...and an LG TV's YouTube app shows a search's results itself
        self.assertEqual(complete(f"{LG} ytsearch --"), {"--stdin", "--on-tv"})
        self.assertEqual(complete("beam youtube search --"), {"--stdin", "--on-tv"})
        self.assertEqual(complete("beam youtube "), {"search"})
        self.assertEqual(complete(f"{CEC} youtube --"), set())
        self.assertEqual(complete(f"{LG} gridtype --"), {"--replace"})
        self.assertFalse(complete(f"{LG} gridtype hello --"))
        self.assertEqual(complete("dlna mute tv "), {"on", "off"})
        self.assertLessEqual({"--mirror", "--mode"}, complete("tv-screen toggle --m"))  # toggle can mean on
        self.assertEqual(complete("tv-screen headless --mode 1920x1080@60 "), {"on", "off", "toggle"})
        self.assertEqual(complete("tv-screen headless --mode "), {"3840x2160@60", "2560x1440@60", "1920x1080@60"})
        self.assertEqual(complete("beam headless --"), {"--mode", "--pos", "--scale"})
        self.assertEqual(complete("beam headless on --mode 1920x1080@60 --s"), {"--scale"})
        self.assertEqual(complete("beam headless "), {"on", "off", "toggle"})
        # A BEAM_TV or BEAM_SONOS naming something that's gone doesn't hide the rest
        stale = {"BEAM_TV": "removed", "BEAM_SONOS": "missing"}
        self.assertEqual(complete("beam -t ", stale), TVS)
        for line in ("beam -s arc -t living_room tv ", "beam --speaker den -t living_room tv "):
            got = complete(line, stale)
            self.assertIn(ONLY["lg"], got)
            self.assertNotIn(ONLY["androidtv"], got)

    # bash

    def bash(self, line, env=None):
        # The words bash's line editor makes: = and : are words of their own (COMP_WORDBREAKS)
        words = [w for w in re.split(r"([=:])| ", line) if w is not None]
        words = [w for i, w in enumerate(words) if w or i == len(words) - 1]
        if line.endswith("="):  # the cursor right after "=": that's the word being completed
            words.pop()
        script = (f'source "{BASH / "beam"}"; COMP_WORDS=("$@"); COMP_CWORD=$((${{#COMP_WORDS[@]}} - 1)); '
                  '_beam; printf "%s\\n" "${COMPREPLY[@]}"')
        out = subprocess.run(["bash", "-c", script, "_", *words], capture_output=True, text=True,
                             env={**self.env, **(env or {})}, check=True)
        return set(out.stdout.split("\n")) - {""}

    def test_bash(self):
        self.check_shell(self.bash)
        self.assertIn("movie\\ night", self.bash("beam mov"))  # a scene with a space, escaped
        self.assertEqual(self.bash("beam --tv="), TVS)
        self.assertEqual(self.bash("beam --tv=of"), {"office"})

    def test_bash_each_command_has_a_file(self):
        for tool in TOOLS:
            self.assertTrue((BASH / tool).resolve() == (BASH / "beam").resolve(), tool)

    # fish

    def fish(self, line, env=None):
        # Sourced rather than autoloaded: older fish doesn't autoload under --no-config
        # The folder and the line come in as arguments, so spaces in either are safe
        cmd = 'for f in "$argv[1]"/*.fish; source $f; end; complete -C "$argv[2]"'
        out = subprocess.run(["fish", "--no-config", "-c", cmd, str(FISH), line], capture_output=True, text=True,
                             env={**self.env, **(env or {})}, check=True)
        return {row.split("\t")[0] for row in out.stdout.splitlines()}

    @unittest.skipUnless(shutil.which("fish"), "fish isn't installed")
    def test_fish(self):
        for tool in TOOLS:
            self.assertTrue((FISH / f"{tool}.fish").is_file(), tool)
        self.check_shell(self.fish)
        self.assertIn("movie night", self.fish("beam mov"))
        self.assertFalse({"on", "extend"} & self.fish("tv-screen --audio "))  # options mean "on"
        # beam shot: a file to save it in, or - for stdout
        self.assertIn("movie.mkv", {pathlib.Path(w).name for w in self.fish(f"beam shot {self.videos}/mo")})
        self.assertIn("-", self.fish("beam shot "))

    # zsh

    def zsh(self, line, env=None):
        out = subprocess.run([ZSH_BIN, "-f", str(ROOT / "tests" / "zsh_complete.zsh"), str(ZSH), line],
                             capture_output=True, text=True, env={**self.env, **(env or {})}, timeout=60, check=True)
        return set(out.stdout.splitlines()) - {""}

    @unittest.skipUnless(ZSH_BIN, "zsh isn't installed")
    def test_zsh(self):
        subprocess.run([ZSH_BIN, "-n", str(ZSH / "_beam")], check=True)
        self.check_shell(self.zsh)
        self.assertIn("movie\\ night", self.zsh("beam mov"))


if __name__ == "__main__":
    unittest.main()
