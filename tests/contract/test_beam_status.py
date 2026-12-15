"""The sleep timer with a config only a shell reads: the one case of beam's status and sleep
timer contract the Go suite (core/internal/contract/status) can't hold, as its seal takes no
$ in a TV's host, and this one's host comes from the shell. The timer reads the config again,
as bash does, when it goes off. See beam_harness.py.
"""
import pathlib
import re
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402,F401  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import LGTestCase  # noqa: E402

OTHERS = ('BEAM_TV_box="dlna 192.0.2.40"\nBEAM_TV_kitchen="chromecast 192.0.2.45"\n'
          'BEAM_SONOS_arc=192.0.2.50\nBEAM_SPEAKER_den="heos 192.0.2.51 pid=5"\n')


class Sleep(LGTestCase):
    """beam tv off --in. systemd-run is a stub: what the timer runs is run by the test."""

    part = "sleep"

    def setUp(self):
        super().setUp()
        self.home.stub("tv-screen", "echo '{}'")
        self.units = self.home.root / "units"
        self.units.mkdir()
        # One file a unit, named after it, holding what it was given, a line each
        self.home.stub("systemd-run", f'for a; do case "$a" in --unit=*) u="${{a#--unit=}}" ;; esac; done\n'
                                      f'printf "%s\\n" "$@" > "{self.units}/$u"')
        self.home.stub("systemctl", "exit 0")

    def fire(self):
        """Does what systemd does when the time comes."""
        (f,) = self.units.iterdir()
        args = f.read_text().splitlines()
        f.unlink()
        env = dict(a.removeprefix("--setenv=").split("=", 1) for a in args if a.startswith("--setenv="))
        return self.home.run_as_systemd(args[args.index("--") + 1:], env)

    def test_a_config_only_a_shell_reads(self):
        # It's bash's to read, and the timer reads it again when it goes off
        self.write(f'WHERE=$(echo {self.tv.host})\nBEAM_TV_living="lg $WHERE"\n{OTHERS}')
        self.ok("-t", "living", "tv", "off", "--in", "30m", out=re.compile("^living turns off"))
        self.assertEqual(self.fire().returncode, 0)
        self.lg.wait_for(lambda: self.tv.state()["power"] == "off", what="the TV to turn off")


if __name__ == "__main__":
    unittest.main()
