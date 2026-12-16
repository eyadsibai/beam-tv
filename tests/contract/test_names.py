"""A device set up by something only the system's resolver takes, for each driver and for dlna.

A release of beam-core is built with CGO_ENABLED=0, so on Linux Go itself knows /etc/hosts
and DNS, no more; core/internal/shared/netdial asks getent for the rest. harness.core() and
CI build it that way, and test_local_name checks it was.

  a number    127.0.0.1 written 2130706433, which the C library reads as that address. It
              needs no mDNS, so it runs against the Python tools too, and everywhere
  den.local   with a getent on the PATH that knows it, as avahi's library would: the Go beam
              on Linux only (Python asks the C library itself, and so does macOS's Go)

What a driver says and sends must be what it does with the address itself.

A number for an LG, a Samsung, an Android TV and a Sonos is in their Go suites now
(core/internal/contract/lg, samsung and androidtv: TestNames_*). What's left here waits for Go
simulators (Google Cast, HEOS, MusicCast, a DLNA renderer), and den.local for every kind: the
Go suites' seal takes no name a local network's resolver would answer.
"""
import ipaddress
import pathlib
import shutil
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import androidtv_harness  # noqa: E402
import cast_harness  # noqa: E402
import dlna_stub  # noqa: E402
import harness  # noqa: E402
import lg_harness  # noqa: E402
import samsung_harness  # noqa: E402
import speaker_harness  # noqa: E402
from lg_harness import skip_or_fail  # noqa: E402

GO = harness.IMPL == "go"


def number(host):
    return str(int(ipaddress.IPv4Address(host)))


class Names:
    """Each test is in a driver's class: `results(host)` is what the commands say and the
    device was sent, with the device set up as host."""

    def setUp(self):
        super().setUp()
        for name in ("no_proxy", "NO_PROXY"):   # whatever a test writes for the device goes straight to it
            was = self.home.env.get(name)
            self.home.env[name] = ",".join(filter(None, (was, number(self.address()), "den.local", "gone.local")))
        getent = shutil.which("getent")
        self.getent = self.home.bin / "getent"
        self.getent.unlink(missing_ok=True)
        if getent:
            self.getent.symlink_to(getent)

    def same(self, host):
        want = self.results(self.address())
        got = self.results(host)
        self.assertTrue(all(code == 0 for code, *_ in want[0]), want)
        self.assertEqual(got, want)

    @unittest.skipUnless(GO and sys.platform.startswith("linux"), "the Go beam's own lookup, on Linux")
    def test_local_name(self):
        if b"CGO_ENABLED=0" not in pathlib.Path(harness.core()).read_bytes():
            skip_or_fail("beam-core isn't built as the releases are: CGO_ENABLED=0 go build")
        self.getent.unlink(missing_ok=True)
        log = self.home.root / "getent-runs"
        self.getent.write_text(f'#!/bin/sh\necho "$*" >> "{log}"\n[ "$*" = "ahosts -- den.local" ] || exit 2\n'
                               f'printf "{self.address()} STREAM den.local\\n{self.address()} DGRAM\\n"\n')
        self.getent.chmod(0o755)
        self.same("den.local")
        self.assertEqual(set(log.read_text().splitlines()), {"ahosts -- den.local"})


class Number:
    """A number, for the kinds the Go suites don't have yet."""

    def test_number(self):
        self.same(number(self.address()))


def ran(p):
    return p.returncode, p.stdout, p.stderr


class LG(Names, lg_harness.LGTestCase):
    """Its WebSocket, and (shot) a picture fetched from a link the TV sends."""

    @classmethod
    def setUpClass(cls):
        samsung_harness.release_sim()   # off Linux it has 127.0.0.1's port 1900, which the LG one needs
        super().setUpClass()

    def address(self):
        return self.sim.host

    def results(self, host):
        self.sim.reset()
        self.home.tv(host)
        return ([ran(self.lgtv("vol", "7")), ran(self.lgtv("vol")), ran(self.lgtv("shot", "-"))],
                self.sim.state()["volume"])


class Samsung(Names, samsung_harness.BeamTestCase):
    """status asks its REST API, key its WebSocket, vol its DLNA service."""

    def address(self):
        return self.sim.host

    def results(self, host):
        self.sim.reset()
        self.home.tv(host)
        return ([ran(self.beam("key", "UP")), ran(self.beam("vol", "7")), ran(self.beam("vol")),
                 ran(self.beam("status"))], self.sim.state()["volume"])


class AndroidTV(Names, androidtv_harness.BeamTestCase):
    """The remote protocol, over TLS."""

    def address(self):
        return self.sim.host

    def results(self, host):
        self.sim.reset()
        self.home.tv(host=host)
        return [ran(self.beam("vol", "27")), ran(self.beam("vol")), ran(self.beam("key", "up"))], self.sim.keys()


class Cast(Number, Names, cast_harness.CastTestCase):
    """status asks the device its name over HTTPS, the rest is the Cast protocol."""

    def address(self):
        return self.sim.host

    def results(self, host):
        self.sim.reset()
        self.home.tv(host)
        return [ran(self.beam("vol", "7")), ran(self.beam("vol")), ran(self.beam("status"))], self.sim.types("receiver")


class Sonos(Names, speaker_harness.SpeakerTestCase):
    line = "BEAM_SPEAKER_room=\"sonos {host}\"\n"

    @classmethod
    def setUpClass(cls):
        samsung_harness.release_sim()   # off Linux it has 127.0.0.1's port 1900, which the LG one needs
        super().setUpClass()

    def address(self):
        return speaker_harness.LOOPBACK

    def results(self, host):
        self.sonos.reset()
        self.heos.reset()
        self.mc.reset()
        self.config(link="room", spelling="speaker",
                    speakers=self.line.format(host=host, heos=self.heos.port, mc=self.mc.port))
        return [ran(self.beam("vol", "7")), ran(self.beam("vol")), ran(self.beam("mute"))], \
            self.sonos.actions(), self.heos.calls(), self.mc.paths()


class Heos(Number, Sonos):
    line = "BEAM_SPEAKER_room=\"heos {host} port={heos}\"\n"


class MusicCast(Number, Sonos):
    line = "BEAM_SPEAKER_room=\"musiccast {host} port={mc}\"\n"


class Dlna(Number, Names, unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        samsung_harness.release_sim()   # off Linux each has 127.0.0.1's port 1900
        lg_harness.release_sim()
        try:
            cls.tv = dlna_stub.Renderer()
        except dlna_stub.NoSSDPPort as e:
            skip_or_fail(str(e))
        cls.home = harness.Home()
        cls.home.env["PATH"] = f"{cls.home.bin}:{cls.home.env['PATH']}"

    @classmethod
    def tearDownClass(cls):
        cls.tv.close()
        cls.home.cleanup()

    def address(self):
        return self.tv.host

    def results(self, host):
        self.tv.reset()
        env = {"DLNA_PORT": str(harness.free_port())}
        return ([ran(self.home.run("dlna", *args, env=env, timeout=60)) for args in
                 (("volume", host, "7"), ("volume", host), ("state", host))],)


if __name__ == "__main__":
    unittest.main()
