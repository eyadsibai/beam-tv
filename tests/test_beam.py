"""CLI contracts for the installed Beam executable, including device-free settings,
cast dispatch through stand-ins and scene/menu files."""

import os
import pathlib
import stat
import subprocess
import sys
import tempfile
import unittest

MEDIA_ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(MEDIA_ROOT / "tests" / "contract"))
import harness  # noqa: E402

os.environ["BEAM_NO_DISCOVERY"] = "1"

class ExampleTests(unittest.TestCase):
    def test_example_scenes_use_only_beam_commands(self):
        commands = harness.command_words()
        self.assertIn("tv", commands)
        for scene in (MEDIA_ROOT / "examples" / "scenes").iterdir():
            for n, line in enumerate(scene.read_text().splitlines(), 1):
                line = line.split("#", 1)[0].strip()
                if line:
                    self.assertIn(line.split()[0], commands, f"{scene.name}:{n}: {line!r}")


class BeamUseTests(unittest.TestCase):
    """beam use and beam forget with a name: a unique prefix picks a TV, and a name that's
    not there (or the prefix of several) is refused, as -t refuses it, without a change."""

    CONFIG = ('BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_bedroom="lg 192.0.2.30"\n'
              'BEAM_TV_bed2="lg 192.0.2.31"\n')

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.executable = harness.install_beam(pathlib.Path(self.tmp.name) / "install" / "beam")
        root = pathlib.Path(self.tmp.name)
        self.conf = root / "config" / "beam" / "config"
        self.conf.parent.mkdir(parents=True)
        self.conf.write_text(self.CONFIG)
        self.env = {**os.environ,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "XDG_DATA_HOME": str(root / "data"),
                    "XDG_CACHE_HOME": str(root / "cache"), "XDG_RUNTIME_DIR": str(root / "run")}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_SPEAKER", "CAST_HOST", "LGTV_HOST"):
            self.env.pop(var, None)

    def tearDown(self):
        self.tmp.cleanup()

    def beam(self, *args):
        return subprocess.run([str(self.executable), *args], capture_output=True, text=True, env=self.env,
                              timeout=60, check=False)

    def test_a_unique_prefix_picks_the_tv(self):
        r = self.beam("use", "bedr")
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, "commands now go to bedroom\n", ""))
        self.assertIn("BEAM_TV=bedroom\n", self.conf.read_text())

    def test_an_unknown_tv_is_refused(self):
        for cmd in ("use", "forget"):
            with self.subTest(cmd=cmd):
                r = self.beam(cmd, "kitchen")
                self.assertEqual((r.returncode, r.stdout, r.stderr),
                                 (2, "", "beam: no TV called 'kitchen' (known: living, bedroom, bed2)\n"))
                self.assertEqual(self.conf.read_text(), self.CONFIG)

    def test_forget_takes_a_unique_prefix(self):
        keys = self.conf.parent / "keys"
        keys.mkdir()
        (keys / "bedroom.lg-key").write_text("k")
        r = self.beam("forget", "bedr")
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, "forgot bedroom\n", ""))
        self.assertNotIn("bedroom", self.conf.read_text())
        self.assertFalse((keys / "bedroom.lg-key").exists())

    def test_a_refused_forget_keeps_the_keys(self):
        keys = self.conf.parent / "keys"
        keys.mkdir()
        for name in ("bedroom", "bed2"):
            (keys / f"{name}.lg-key").write_text("k")
        for word in ("kitchen", "be"):
            with self.subTest(word=word):
                self.assertEqual(self.beam("forget", word).returncode, 2)
                self.assertEqual(sorted(p.name for p in keys.iterdir()), ["bed2.lg-key", "bedroom.lg-key"])

    def test_no_tvs_at_all(self):
        self.conf.write_text("")
        for cmd in ("use", "forget"):
            with self.subTest(cmd=cmd):
                r = self.beam(cmd, "living")
                self.assertEqual((r.returncode, r.stdout, r.stderr),
                                 (2, "", "beam: no TV called 'living' (known: none yet; run: beam setup)\n"))

    def test_they_put_right_a_current_tv_thats_gone(self):
        # The config's BEAM_TV (or -t, or BEAM_TV in the environment) names a TV that's gone:
        # every other command refuses, but use and forget still run, to put it right
        self.conf.write_text(self.CONFIG.replace("BEAM_TV=living", "BEAM_TV=attic"))
        r = self.beam("vol", "20")
        self.assertEqual((r.returncode, r.stderr), (2, "beam: no TV called 'attic' (known: living, bedroom, bed2)\n"))
        r = self.beam("forget", "bed2")
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, "forgot bed2\n", ""))
        r = self.beam("-t", "garage", "use", "living")
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, "commands now go to living\n", ""))
        self.assertIn("BEAM_TV=living\n", self.conf.read_text())

    def test_the_prefix_of_several_is_refused(self):
        for cmd in ("use", "forget"):
            with self.subTest(cmd=cmd):
                r = self.beam(cmd, "be")
                self.assertEqual((r.returncode, r.stdout, r.stderr), (2, "", "beam: no TV called 'be' (several match: bedroom, bed2)\n"))
                self.assertEqual(self.conf.read_text(), self.CONFIG)


class BeamCastTests(unittest.TestCase):
    """beam cast FILE... plays; beam cast pause, next, ... go to cast as they are. Run with a
    fake cast (and TV tools) on PATH that only records what it was asked."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.executable = harness.install_beam(pathlib.Path(self.tmp.name) / "install" / "beam")
        root = pathlib.Path(self.tmp.name)
        fake = root / "bin"
        fake.mkdir()
        self.log = root / "calls"
        for tool in ("cast", "lgtv", "samsungtv", "androidtv", "dlna", "tv-screen", "sonos"):
            (fake / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{self.log}"\n')
            (fake / tool).chmod(0o755)
        (root / "config" / "beam").mkdir(parents=True)
        (root / "config" / "beam" / "config").write_text(
            'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_bedroom="lg 192.0.2.30"\n'
            'BEAM_TV_box="dlna 192.0.2.40"\n')
        self.fake = fake
        self.cwd = root / "videos"
        self.cwd.mkdir()
        self.env = {**os.environ,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "PATH": f"{fake}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "CAST_HOST", "LGTV_HOST"):
            self.env.pop(var, None)

    def tearDown(self):
        self.tmp.cleanup()

    def beam(self, *args):
        """What `beam ARGS` ran, one line per command: 'cast play movie.mkv'."""
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(self.executable), *args], capture_output=True, text=True, env=self.env,
                           cwd=self.cwd, timeout=60, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        return self.log.read_text().splitlines() if self.log.exists() else []

    def test_files_and_links_play(self):
        self.assertEqual(self.beam("cast", "movie.mkv", "https://example.com/v"),
                         ["cast play movie.mkv https://example.com/v"])
        self.assertEqual(self.beam("cast", "--transcode", "movie.mkv"), ["cast play --transcode movie.mkv"])

    def test_queue_commands_go_to_cast(self):
        for args in (["pause"], ["resume"], ["toggle"], ["next"], ["prev"], ["jump", "3"], ["restart"],
                     ["remove", "2"], ["move", "2", "1"], ["clear"], ["stop"], ["status", "--json"],
                     ["quit"], ["add", "b.mkv"], ["seek", "+30"], ["--help"]):
            with self.subTest(args=args):
                self.assertEqual(self.beam("cast", *args), ["cast " + " ".join(args)])

    def test_a_command_wins_over_a_file_of_its_name(self):
        (self.cwd / "pause").write_text("")
        self.assertEqual(self.beam("cast", "pause"), ["cast pause"])
        self.assertEqual(self.beam("cast", "./pause"), ["cast play ./pause"])
        self.assertEqual(self.beam("cast", "prev"), ["cast prev"])

    def test_internal_commands_are_not_passed_on(self):
        self.assertEqual(self.beam("cast", "watch"), ["cast play watch"])

    def test_no_arguments_is_usage(self):
        r = subprocess.run([str(self.executable), "cast"], capture_output=True, text=True, env=self.env,
                           cwd=self.cwd, timeout=60, check=False)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("usage: beam cast", r.stderr)

    def test_casting_only_tv(self):
        self.assertEqual(self.beam("-t", "box", "cast", "pause"), ["cast pause"])
        self.assertEqual(self.beam("-t", "box", "tv", "cast", "next"), ["cast next"])
        self.assertEqual(self.beam("-t", "box", "tv", "cast", "movie.mkv"), ["cast play movie.mkv"])

    def test_a_named_tv_reaches_the_queue_commands(self):
        # `beam -t NAME cast next` must reach the queue on NAME, not the current TV: cast reads BEAM_TV.
        (self.fake / "cast").write_text(f'#!/bin/sh\necho "cast [$BEAM_TV] $*" >>"{self.log}"\n')
        for args in (["next"], ["prev"], ["pause"], ["resume"], ["jump", "2"], ["restart"], ["status"],
                     ["movie.mkv"]):
            with self.subTest(args=args):
                want = "cast [bedroom] " + " ".join(["play", *args] if args == ["movie.mkv"] else args)
                self.assertEqual(self.beam("-t", "bedroom", "cast", *args), [want])
        self.assertEqual(self.beam("cast", "next"), ["cast [living] next"])
        self.assertEqual(self.beam("-t", "box", "cast", "next"), ["cast [box] next"])


class BeamShellTests(unittest.TestCase):
    """Runs Beam scene and menu commands with private settings and desktop stand-ins."""

    STUBS = ["lgtv", "samsungtv", "androidtv", "cec-client", "cast", "dlna", "tv-screen", "sonos", "sudo",
             "omarchy", "omarchy-shell", "omarchy-restart-shell", "notify-send"]

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.executable = harness.install_beam(pathlib.Path(self.tmp.name) / "install" / "beam")
        self.home = pathlib.Path(self.tmp.name)
        stubs = self.home / "stubs"
        stubs.mkdir()
        for name in self.STUBS:
            (stubs / name).write_text(f"#!/bin/sh\nexit {int(name != 'omarchy-restart-shell')}\n")
            (stubs / name).chmod(0o755)
        self.stubs = stubs
        self.env = {**os.environ, "HOME": str(self.home), "XDG_CONFIG_HOME": str(self.home / ".config"),
                    "XDG_STATE_HOME": str(self.home / ".local" / "state"),
                    "PATH": f"{stubs}{os.pathsep}{os.environ['PATH']}",
                    "BEAM_NO_DISCOVERY": "1"}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_PYTHON", "BEAM_VIDEO_DIRS", "OMARCHY_PATH"):
            self.env.pop(var, None)

    def tearDown(self):
        self.tmp.cleanup()

    def run_beam(self, *args, **env):
        return subprocess.run([str(self.executable), *args], capture_output=True, text=True, timeout=60,
                              env={**self.env, **env}, check=False)

    def test_scene_skips_blank_and_comment_lines_and_keeps_a_hash_inside_a_word(self):
        scenes = self.home / ".config" / "beam" / "scenes"
        scenes.mkdir(parents=True)
        (scenes / "night").write_text("# a comment\n\t\n  \t# an indented comment\n"
                                      "scenes   # which ones\nuse living#room\n")
        out = self.run_beam("night")
        lines = out.stdout.splitlines()
        self.assertEqual([x.rstrip() for x in lines if x.startswith("> beam")], ["> beam scenes", "> beam use living#room"])
        self.assertIn("night", lines)
        self.assertIn("living#room", out.stderr)

    def test_menu_writes_through_a_link_and_keeps_its_mode(self):
        dotfiles = self.home / "dotfiles"
        dotfiles.mkdir()
        real = dotfiles / "omarchy-menu.jsonc"
        real.write_text("{\n}\n")
        real.chmod(0o644)
        link = self.home / ".config" / "omarchy" / "extensions" / "omarchy-menu.jsonc"
        link.parent.mkdir(parents=True)
        link.symlink_to(real)
        for action, present in [("install", True), ("remove", False)]:
            out = self.run_beam("menu", action)
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertTrue(link.is_symlink())
            self.assertEqual(stat.S_IMODE(real.stat().st_mode), 0o644)
            self.assertEqual("beam-tv" in real.read_text(), present)
        self.assertEqual(real.read_text(), "{\n}\n")
        self.assertEqual(sorted(p.name for p in dotfiles.iterdir()), ["omarchy-menu.jsonc"])




if __name__ == "__main__":
    unittest.main()
