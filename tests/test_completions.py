"""The shell completions offer every subcommand each command's --help lists, and the TV
and speaker names from the config. bash is checked by running its completion function;
fish and zsh when they're installed."""

import ast
import os
import pathlib
import re
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
BASH = ROOT / ".local" / "share" / "bash-completion" / "completions"
FISH = ROOT / ".config" / "fish" / "completions"
ZSH = ROOT / ".local" / "share" / "zsh" / "site-functions"
TOOLS = ["beam", "lgtv", "samsungtv", "androidtv", "cast", "tv-screen", "dlna"]
CONFIG = """BEAM_TV=bedroom
BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
export BEAM_TV_bedroom="androidtv 192.168.1.31"
BEAM_SONOS_arc=192.168.1.40
"""


def help_subcommands(tool):
    """The subcommands a tool's --help lists: `  lgtv on | off`, `  lgtv play|pause|stop`, ..."""
    source = (BIN / tool).read_text(encoding="utf-8")
    if source.startswith("#!/usr/bin/env bash"):
        # check=False: the help may come on stderr with a non-zero status
        out = subprocess.run([str(BIN / tool), "--help"], capture_output=True, text=True, timeout=60, check=False)
        text = out.stdout + out.stderr
    else:  # the Python tools' help is their docstring; running them would need uv and their libraries
        text = ast.get_docstring(ast.parse(source))
    found = set()
    for line in text.splitlines():
        words = line.split()
        if not line.startswith(f"  {tool} ") or len(words) < 2 or words[1][0] in "[<-":
            continue
        found.update(words[1].split("|"))
        rest = words[2:]
        while len(rest) >= 2 and rest[0] == "|":  # beam tvs | speakers
            found.add(rest[1])
            rest = rest[2:]
    return found


class Completions(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.subs = {t: help_subcommands(t) for t in TOOLS}
        cls.tmp = tempfile.TemporaryDirectory()
        conf = pathlib.Path(cls.tmp.name) / "beam"
        (conf / "scenes").mkdir(parents=True)
        (conf / "config").write_text(CONFIG)
        (conf / "scenes" / "movie").write_text("tv on\n")
        cls.env = {**os.environ, "XDG_CONFIG_HOME": cls.tmp.name}
        cls.env.pop("BEAM_TV", None)

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def test_help_is_parsed(self):
        for tool in TOOLS:
            self.assertGreaterEqual(len(self.subs[tool]), 5, tool)
        self.assertIn("speakers", self.subs["beam"])
        self.assertIn("rew", self.subs["lgtv"])

    # bash

    def bash(self, *words):
        script = (f'source "{BASH / "beam"}"; COMP_WORDS=("$@"); COMP_CWORD=$((${{#COMP_WORDS[@]}} - 1)); '
                  '_beam; printf "%s\\n" "${COMPREPLY[@]}"')
        out = subprocess.run(["bash", "-c", script, "_", *words], capture_output=True, text=True,
                             env=self.env, check=True)
        return set(out.stdout.split())

    def test_bash_subcommands(self):
        for tool in TOOLS:
            with self.subTest(tool=tool):
                self.assertLessEqual(self.subs[tool], self.bash(tool, ""))

    def test_bash_each_command_has_a_file(self):
        for tool in TOOLS:
            self.assertTrue((BASH / tool).resolve() == (BASH / "beam").resolve(), tool)

    def test_bash_names_and_scenes(self):
        self.assertEqual(self.bash("beam", "-t", ""), {"living_room", "bedroom"})
        self.assertEqual(self.bash("beam", "link", ""), {"arc", "none"})
        self.assertIn("movie", self.bash("beam", ""))

    def test_bash_tv_follows_the_kind(self):
        # bedroom (the current TV) is an Android TV, living_room an LG
        self.assertIn("next", self.bash("beam", "tv", ""))
        self.assertNotIn("notify", self.bash("beam", "tv", ""))
        self.assertIn("notify", self.bash("beam", "-t", "living_room", "tv", ""))
        self.assertIn("VOLUMEUP", self.bash("beam", "tv", "key", "V"))

    def test_bash_arguments(self):
        self.assertEqual(self.bash("cast", "play", "--"), {"--transcode", "--no-subs", "--folder"})
        self.assertEqual(self.bash("beam", "screen", "audio", ""), {"tv", "local", "toggle"})
        self.assertEqual(self.bash("lgtv", "vol", ""), {"up", "down"})

    # fish

    def fish(self, line):
        # Sourced rather than autoloaded: older fish doesn't autoload under --no-config
        cmd = f"for f in {FISH}/*.fish; source $f; end; complete -C {shlex_fish(line)}"
        out = subprocess.run(["fish", "--no-config", "-c", cmd], capture_output=True, text=True,
                             env=self.env, check=True)
        return {row.split("\t")[0] for row in out.stdout.splitlines()}

    @unittest.skipUnless(shutil.which("fish"), "fish isn't installed")
    def test_fish(self):
        for tool in TOOLS:
            with self.subTest(tool=tool):
                self.assertTrue((FISH / f"{tool}.fish").is_file())
                self.assertLessEqual(self.subs[tool], self.fish(f"{tool} "))
        self.assertEqual(self.fish("beam -t "), {"living_room", "bedroom"})
        self.assertIn("next", self.fish("beam tv "))
        self.assertIn("notify", self.fish("beam -t living_room tv "))
        self.assertEqual(self.fish("beam screen audio "), {"tv", "local", "toggle"})

    # zsh: it can't complete outside its line editor, so check that every subcommand is in
    # _beam and that compinit picks the file up for all the commands.

    @unittest.skipUnless(shutil.which("zsh"), "zsh isn't installed")
    def test_zsh(self):
        f = ZSH / "_beam"
        subprocess.run(["zsh", "-n", str(f)], check=True)
        text = f.read_text()
        tools = text[text.index("\n_beam_tool() {"):]  # each tool's own block in _beam_tool's case
        for tool in TOOLS:
            with self.subTest(tool=tool):
                block = (re.search(r"\n_beam_main\(\) \{.*?cmds=\((.*?)\)\n", text, re.S) if tool == "beam"
                         else re.search(rf"\n    {re.escape(tool)}\)(.*?);;", tools, re.S)).group(1)
                if tool in ("lgtv", "samsungtv", "androidtv"):
                    block += " play pause stop ff rew "  # from $media
                for sub in self.subs[tool]:
                    self.assertRegex(block, rf"['\"(\s]{re.escape(sub)}[:'\s)]", f"{tool} {sub}")
        load = (f"fpath=({ZSH} $fpath); autoload -Uz compinit; compinit -u -d {self.tmp.name}/zcomp; "
                f"print -l {' '.join(f'$_comps[{t}]' for t in TOOLS)}")
        out = subprocess.run(["zsh", "-f", "-c", load], capture_output=True, text=True, check=True)
        self.assertEqual(out.stdout.split(), ["_beam"] * len(TOOLS))


def shlex_fish(s):
    return "'" + s.replace("\\", "\\\\").replace("'", "\\'") + "'"


if __name__ == "__main__":
    unittest.main()
