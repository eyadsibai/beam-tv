"""The agent skill (skills/beam/SKILL.md) only tells agents to run commands that exist:
every `beam X`, `beam tv X`, `beam cast X`, `cast X` and `tv-screen X` in it is one the tools'
--help lists.
The plugin manifests that install it are valid JSON and name the skill's folder."""

import json
import os
import pathlib
import re
import tempfile
import unittest

from test_completions import (android_subcommands, cec_subcommands, harness, help_subcommands, lg_subcommands,
                              samsung_subcommands)
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
SKILL = ROOT / "skills" / "beam" / "SKILL.md"
TV_TOOLS = ["dlna"]


class Skill(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        home = pathlib.Path(cls.tmp.name)
        binary = harness.install_beam(home / "bin" / "beam")
        for tool in ("cast", "dlna", "tv-screen"):
            (binary.parent / tool).symlink_to(binary)
        env = {**os.environ, "HOME": str(home), "XDG_CONFIG_HOME": str(home / "config"),
               "XDG_STATE_HOME": str(home / "state"), "PATH": f"{binary.parent}{os.pathsep}{os.environ['PATH']}"}
        env.pop("BEAM_TV", None)
        cls.subs = {t: help_subcommands(t, env) for t in ["beam", "cast", "tv-screen", *TV_TOOLS]}
        cls.subs["tv"] = set().union(lg_subcommands(), samsung_subcommands(), android_subcommands(), cec_subcommands(),
                                     *(cls.subs[t] for t in TV_TOOLS))
        # what beam cast passes on to cast (the rest of cast is for the caster window)
        cls.subs["beam cast"] = cls.subs["cast"] - {"watch", "videos", "thumbs"}
        cls.text = SKILL.read_text(encoding="utf-8")

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def test_front_matter(self):
        m = re.match(r"---\n(.*?)\n---\n", self.text, re.S)
        self.assertIsNotNone(m, "SKILL.md starts with YAML front matter")
        fields = dict(line.split(": ", 1) for line in m.group(1).splitlines())
        self.assertEqual(fields.get("name"), "beam")
        self.assertGreater(len(fields.get("description", "")), 50)
        self.assertLessEqual(len(fields["description"]), 1024)

    def commands(self):
        """(tool, subcommand, the code span) for each command in the skill's code spans and blocks."""
        spans = re.findall(r"`([^`\n]+)`", self.text)
        spans += [ln for block in re.findall(r"```sh\n(.*?)```", self.text, re.S) for ln in block.splitlines()]
        for span in spans:
            for part in re.split(r"\s*(?:,|/|\bthen\b)\s*(?=beam |cast |tv-screen )", span.split("#")[0].strip()):
                words = part.split()
                if not words or words[0] not in ("beam", "cast", "tv-screen") or len(words) < 2:
                    continue
                tool, rest = words[0], words[1:]
                while tool == "beam" and rest and rest[0] in ("-t", "-s"):
                    rest = rest[2:]
                if tool == "beam" and rest[:1] == ["tv"] and len(rest) > 1:
                    tool, rest = "tv", rest[1:]
                # beam cast pause, next, ... are cast's own; a file, folder or link plays
                if tool == "beam" and rest[:1] == ["cast"] and len(rest) > 1 and re.fullmatch(r"[a-z|]+", rest[1]):
                    tool, rest = "beam cast", rest[1:]
                if rest and not rest[0].startswith(("<", "-", "NAME")):
                    yield tool, rest[0], span

    def test_commands_exist(self):
        seen, tools = 0, set()
        for tool, sub, span in self.commands():
            seen += 1
            tools.add(tool)
            for word in sub.split("|"):
                with self.subTest(span=span):
                    self.assertIn(word, self.subs[tool], f"{tool} {word} is not in its --help")
        self.assertGreater(seen, 30)
        self.assertIn("beam cast", tools)

    def test_plugin_manifests(self):
        plugin = json.loads((ROOT / ".claude-plugin" / "plugin.json").read_text(encoding="utf-8"))
        market = json.loads((ROOT / ".claude-plugin" / "marketplace.json").read_text(encoding="utf-8"))
        self.assertEqual(plugin["name"], "beam")
        self.assertEqual([p["name"] for p in market["plugins"]], ["beam"])
        self.assertTrue((ROOT / market["plugins"][0]["source"] / "skills" / "beam" / "SKILL.md").is_file())


if __name__ == "__main__":
    unittest.main()
