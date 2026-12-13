"""beam's contract with a speaker: vol, mute, unmute and status (text and --json) through a
Sonos, a HEOS (Denon/Marantz) or a MusicCast (Yamaha) speaker linked to the TV or picked
with -s; beam sonos and its passthrough to soco-cli; and which speaker a command goes to.

Each test runs the real `beam` in a scratch home whose TV is the LG simulator, against the
speaker simulators (tests/sim/sonos_sim.py, heos_sim.py, musiccast_sim.py), and checks
stdout and stderr byte for byte, the exit code, and what the simulators received (so that
the TV was left alone is checked too). Messages that carry the operating system's or a
library's words (a refused connection, a timeout) are pinned by their shape. The same tests
run both ways (speaker_harness.py says how):

  BEAM_IMPL=python (the default)  the bash beam alone, which runs sonos.py and speaker.py
  BEAM_IMPL=go                    the bash beam with beam-core beside it, which does it all;
                                  BashsOwn has what the bash beam does itself (status on a TV
                                  it keeps), through beam-core speaker

Today's differences between the kinds are pinned as they are (Go core phase 4, #99, keeps
them byte for byte, and a later PR words them alike): a Sonos's errors say "sonos:" and a
bad volume exits 1, the others' say "speaker:" and a bad volume exits 2 before anything is
asked; a Sonos clamps vol 150 to 100, the others refuse it; and the three status lines have
shapes of their own. Nothing here reaches past loopback.
"""
import errno
import json
import os
import re
import select
import shutil
import signal
import socket
import socketserver
import subprocess
import sys
import threading
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
import speaker_harness as sh  # noqa: E402
from lg_harness import LIVETV  # noqa: E402
from speaker_harness import GO, LOOPBACK, SpeakerTestCase, go_needs  # noqa: E402

sys.path.insert(0, str(harness.SHARE))
import tvapps  # noqa: E402

TV_STATUS = b"power:   Active\napp:     com.webos.app.livetv\nvolume:  12 \n"
NOT_SONOS = b"beam: den is a heos speaker, not a Sonos; beam vol and beam mute work on it\n"
BAD_VOLUME = b"speaker: the volume is a number from 0 to 100\n"
SONOS_USAGE = b"beam: usage: beam sonos volume [N] | relative_volume N | mute [on|off] | playback\n"


def jq(obj):
    """obj as jq prints it (which for these values is json.dumps with an indent of 2)."""
    return (json.dumps(obj, indent=2, ensure_ascii=False) + "\n").encode()


def sonos_unreachable(host=LOOPBACK):
    return re.compile(rb"sonos: no answer from the Sonos at " + re.escape(host.encode()) + rb" \(.+\)\n\Z")


def heos_unreachable(port):
    return re.compile(rb"speaker: can't reach 127\.0\.0\.1 \(HEOS, port " + str(port).encode() + rb"\): .+\n\Z")


MUSICCAST_UNREACHABLE = re.compile(rb"speaker: can't reach 127\.0\.0\.1 \(MusicCast\): .+\n\Z")


class Case(SpeakerTestCase):
    def status_json(self, speaker, link=None, tv_speaker=None):
        """beam status --json with the TV as the simulator leaves it and `speaker` (the
        "speaker" object, or its id/kind/host and what it says) as the speaker."""
        link = self.link if link is None else link
        name = tvapps.screen_name(LIVETV)
        ids = [("arc", "sonos"), ("den", "heos"), ("study", "musiccast"), ("upstairs", "musiccast")]
        return {
            "tv": {"id": "living", "backend": "lg", "reachable": True, "power": "Active", "app": LIVETV, "name": "",
                   "app_name": name["name"], "app_builtin": name["builtin"], "on": True, "screen_off": False,
                   "volume": 12, "muted": False, "sleep_at": None, "sleep_in": None, "playing": None},
            "speaker": speaker, "screen": {}, "setup": {"configured": True},
            "tvs": [{"id": "living", "kind": "lg", "host": self.tv.host, "speaker": tv_speaker or link,
                     "sonos": tv_speaker or link, "current": True, "sleep_at": None, "sleep_in": None}],
            "speakers": [{"id": i, "kind": k, "host": LOOPBACK, "current": i == speaker["id"]} for i, k in ids],
            "scenes": [], "sonos": speaker}

    @staticmethod
    def speaker(id, kind, volume=None, muted=False, playback=""):
        return {"id": id, "kind": kind, "host": LOOPBACK, "reachable": volume is not None, "volume": volume,
                "muted": muted, "playback": playback}


# ---------- Sonos ----------

class SonosVolume(Case):
    """A Sonos linked the old way (sonos=arc, BEAM_SONOS_arc=): beam vol, mute and unmute."""
    needs = ("sonos",)

    def test_beam_tv_vol_is_the_tvs(self):
        # beam vol is the Sonos's, beam tv vol the LG TV's own, whatever speaker is linked
        self.ok("vol", "30")
        self.assertEqual((self.sonos.state()["volume"], self.tv.state()["volume"]), (30, 12))
        self.sonos.set(clear=True)
        for args, out in ((("tv", "vol"), b"volume:  12 \n"), (("tv", "vol", "20"), re.compile(rb"")),
                          (("living", "tv", "vol"), b"volume:  20 \n"), (("tv", "mute"), re.compile(rb""))):
            with self.subTest(args=args):
                self.ok(*args, out=out)
        self.assertEqual((self.tv.state()["volume"], self.tv.state()["muted"]), (20, True))
        self.ok("tv", "unmute", out=re.compile(rb""))
        self.assertFalse(self.tv.state()["muted"])
        self.assertEqual(self.sonos.actions(), [])

    def test_beam_tv_by_lgs_other_names(self):
        # BEAM_TV_<name>="webos ...": straight to beam-core too (check: the bash beam doesn't run)
        for kind in ("lgtv", "webos", "LG"):
            with self.subTest(kind=kind):
                self.home.write(f'BEAM_TV=living\nBEAM_TV_living="{kind} {self.tv.host}"\n')
                self.ok("tv", "vol", out=b"volume:  12 \n")

    def test_vol(self):
        for args in (["vol"], ["volume"]):
            with self.subTest(args=args):
                self.sonos.set(clear=True)
                self.ok(*args, out=b"25\n")
                self.assertEqual(self.sonos.actions(), [("GetVolume", {})])
        self.tv_untouched()

    def test_set(self):
        for n in ("30", "0", "100"):
            with self.subTest(n=n):
                self.sonos.set(clear=True)
                self.ok("vol", n)
                self.assertEqual(self.sonos.actions(), [("SetVolume", {"DesiredVolume": n})])
                self.assertEqual(self.sonos.state()["volume"], int(n))
        self.tv_untouched()

    def test_set_past_100_is_held_to_100(self):
        self.ok("vol", "150")
        self.assertEqual(self.sonos.actions(), [("SetVolume", {"DesiredVolume": "100"})])

    def test_a_volume_that_isnt_a_number(self):
        for n in ("-5", "abc", "1.5"):
            with self.subTest(n=n):
                self.fails("vol", n, err=b"sonos: usage: volume [0-100]\n")
        self.assertEqual(self.sonos.actions(), [])
        self.tv_untouched()

    def test_up_and_down(self):
        self.ok("vol", "up")
        self.assertEqual(self.sonos.state()["volume"], 30)
        self.ok("vol", "down")
        self.ok("vol", "down")
        self.assertEqual(self.sonos.actions(), [("SetRelativeVolume", {"Adjustment": "5"}),
                                                ("SetRelativeVolume", {"Adjustment": "-5"}),
                                                ("SetRelativeVolume", {"Adjustment": "-5"})])
        self.assertEqual(self.sonos.state()["volume"], 20)
        self.tv_untouched()

    def test_up_and_down_at_the_ends(self):
        self.sonos.set(volume=98)
        self.ok("vol", "up")
        self.assertEqual(self.sonos.state()["volume"], 100)
        self.sonos.set(volume=3)
        self.ok("vol", "down")
        self.assertEqual(self.sonos.state()["volume"], 0)

    def test_mute_and_unmute(self):
        self.ok("mute")
        self.assertTrue(self.sonos.state()["muted"])
        self.ok("unmute")
        self.assertFalse(self.sonos.state()["muted"])
        self.assertEqual(self.sonos.actions(), [("SetMute", {"DesiredMute": "1"}), ("SetMute", {"DesiredMute": "0"})])
        self.tv_untouched()

    def test_the_speaker_refuses(self):
        self.sonos.set(errors={"GetVolume": 501, "SetVolume": 402, "SetRelativeVolume": 701, "SetMute": 800})
        self.fails("vol", err=b"sonos: the speaker refused GetVolume (UPnP error 501)\n")
        self.fails("vol", "30", err=b"sonos: the speaker refused SetVolume (UPnP error 402)\n")
        self.fails("vol", "up", err=b"sonos: the speaker refused SetRelativeVolume (UPnP error 701)\n")
        self.fails("mute", err=b"sonos: the speaker refused SetMute (UPnP error 800)\n")
        self.fails("unmute", err=b"sonos: the speaker refused SetMute (UPnP error 800)\n")
        self.tv_untouched()

    def test_an_http_error_without_a_upnp_fault(self):
        self.sonos.set(garbled={"GetVolume": "http503", "SetMute": "http503"})
        self.fails("vol", err=b"sonos: the speaker refused GetVolume (HTTP 503)\n")
        self.fails("mute", err=b"sonos: the speaker refused SetMute (HTTP 503)\n")

    def test_a_reply_that_isnt_soap(self):
        self.sonos.set(garbled={"GetVolume": "junk", "SetRelativeVolume": "junk"})
        self.fails("vol", err=b"sonos: the speaker's reply had no CurrentVolume\n")
        self.fails("vol", "up", err=b"sonos: the speaker's reply had no NewVolume\n")

    def test_an_oversized_reply_is_cut_off(self):
        # The answer comes after 128 KiB of padding; no more than 64 KiB of a reply is read
        self.sonos.set(garbled={"GetVolume": "huge"})
        self.fails("vol", err=b"sonos: the speaker's reply had no CurrentVolume\n")

    def test_a_reply_that_isnt_http(self):
        # Python's words for it quote the line; what reaches the terminal is printable
        self.sonos.set(garbled={"GetVolume": "badstatus"})
        p = self.fails("vol", err=sonos_unreachable())
        self.assertNotIn(b"\x1b", p.stderr)

    def test_a_status_line_thats_not_a_status(self):
        # http.client's BadStatusLine: the line itself
        self.sonos.set(garbled={"GetVolume": "badversion"})
        self.fails("vol", err=b"sonos: no answer from the Sonos at 127.0.0.1 (HTTP/1.1 abc OK)\n")

    def test_silence(self):
        # the request was sent: http.client's words, which urllib doesn't wrap in "<urlopen error ...>"
        self.sonos.set(silent=["GetVolume"])
        start = time.monotonic()
        self.fails("vol", err=b"sonos: no answer from the Sonos at 127.0.0.1 (timed out)\n")
        self.assertLess(time.monotonic() - start, 30)

    def test_hanging_up(self):
        self.sonos.set(garbled={"GetVolume": "hangup"})
        self.fails("vol", err=b"sonos: no answer from the Sonos at 127.0.0.1 (Remote end closed connection without response)\n")

    def test_nothing_at_the_address(self):
        why = f"[Errno {errno.ECONNREFUSED}] {os.strerror(errno.ECONNREFUSED)}".encode()
        refused = b"sonos: no answer from the Sonos at 127.0.0.1 (<urlopen error " + why + b">)\n"
        self.fails("vol", err=refused, env={"BEAM_SONOS_PORT": str(sh.closed_port())})
        self.fails("mute", err=refused, env={"BEAM_SONOS_PORT": str(sh.closed_port())})
        self.tv_untouched()


class SonosStatus(Case):
    needs = ("sonos", "status")

    def test_status(self):
        self.ok("status", out=TV_STATUS + b"sonos:   volume 25, PLAYING\n")

    def test_muted_and_paused(self):
        self.sonos.set(muted=True, playback="PAUSED_PLAYBACK")
        self.ok("status", out=TV_STATUS + b"sonos:   volume 25, muted, PAUSED_PLAYBACK\n")
        self.sonos.set(muted=False, playback="STOPPED")
        self.ok("status", out=TV_STATUS + b"sonos:   volume 25, STOPPED\n")

    def test_asks_the_three_parts(self):
        self.ok("status", out=TV_STATUS + b"sonos:   volume 25, PLAYING\n")
        self.assertEqual(sorted(a for a, _ in self.sonos.actions()), ["GetMute", "GetTransportInfo", "GetVolume"])

    def test_a_part_that_fails_is_left_out(self):
        # (muted, each time: a mute that can't be asked isn't said)
        for errors, line in ((["GetTransportInfo"], b"volume 25, muted, ?"),
                             (["GetVolume"], b"volume ?, muted, PLAYING"),
                             (["GetMute"], b"volume 25, PLAYING"),
                             (["GetVolume", "GetTransportInfo"], b"volume ?, muted, ?"),
                             (["GetVolume", "GetMute", "GetTransportInfo"], b"volume ?, ?")):
            with self.subTest(errors=errors):
                self.sonos.set(errors={a: 501 for a in errors}, muted=True)
                self.ok("status", out=TV_STATUS + b"sonos:   " + line + b"\n")

    def test_unreachable(self):
        self.ok("status", out=TV_STATUS + b"sonos:   volume ?, ?\n", env={"BEAM_SONOS_PORT": str(sh.closed_port())})

    def test_json(self):
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("arc", "sonos", 25, playback="PLAYING"))))

    def test_json_muted(self):
        self.sonos.set(muted=True, playback="PAUSED_PLAYBACK")
        self.ok("status", "--json",
                out=jq(self.status_json(self.speaker("arc", "sonos", 25, muted=True, playback="PAUSED_PLAYBACK"))))

    def test_json_with_a_part_failing(self):
        self.sonos.set(errors={"GetTransportInfo": 501})
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("arc", "sonos", 25))))
        self.sonos.set(errors={"GetVolume": 501}, muted=True)
        want = self.speaker("arc", "sonos", None, muted=True, playback="PLAYING")
        self.ok("status", "--json", out=jq(self.status_json(want)))

    def test_json_unreachable(self):
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("arc", "sonos"))),
                env={"BEAM_SONOS_PORT": str(sh.closed_port())})


class SonosOnAnInterface(Case):
    """A Sonos at an IPv6 address with its interface (a link-local one needs it): here ::1%1,
    with the simulator behind it."""
    needs = ("sonos",)

    def setUp(self):
        super().setUp()
        sim = (LOOPBACK, self.sonos.port)
        self.hosts = hosts = set()

        class Relay(socketserver.BaseRequestHandler):
            def handle(self):
                with socket.create_connection(sim, 5) as out:
                    request = b""
                    while b"</s:Envelope>" not in request:
                        request += self.request.recv(65536)
                    hosts.update(re.findall(rb"(?mi)^Host: (.*?)\r$", request))
                    out.sendall(request)
                    while reply := out.recv(65536):
                        self.request.sendall(reply)

        class Server(socketserver.ThreadingTCPServer):
            address_family, daemon_threads, allow_reuse_address = socket.AF_INET6, True, True

        try:
            server = Server(("::1", self.sonos.port), Relay)
        except OSError as e:
            self.skipTest(f"no ::1 here: {e}")
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        threading.Thread(target=server.serve_forever, daemon=True).start()

    def speaker_lines(self):
        return super().speaker_lines().replace("BEAM_SONOS_arc=127.0.0.1", "BEAM_SONOS_arc=::1%1")

    def test_vol(self):
        self.ok("vol", "30")
        self.ok("vol", out=b"30\n")
        self.ok("sonos", "volume", out=b"30\n")
        self.assertEqual(self.sonos.state()["volume"], 30)
        # the interface is this computer's, and Go keeps it to itself (RFC 6874); sonos.py sends it
        self.assertEqual(self.hosts, {f"{'[::1]' if GO else '[::1%1]'}:{self.sonos.port}".encode()})


class SonosLinkedTheNewWay(Case):
    """speaker=arc on the TV's line, and BEAM_SPEAKER_arc="sonos <address>"."""
    needs = ("sonos",)
    link, spelling = "arc", "speaker"

    def speaker_lines(self):
        return super().speaker_lines().replace("BEAM_SONOS_arc=127.0.0.1", 'BEAM_SPEAKER_arc="sonos 127.0.0.1"')

    def test_vol_and_mute(self):
        self.ok("vol", out=b"25\n")
        self.ok("vol", "40")
        self.ok("mute")
        self.assertEqual((self.sonos.state()["volume"], self.sonos.state()["muted"]), (40, True))

    @go_needs("status")
    def test_status(self):
        self.sonos.set(volume=40, muted=True)
        self.ok("status", out=TV_STATUS + b"sonos:   volume 40, muted, PLAYING\n")
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("arc", "sonos", 40, True, "PLAYING"))))


class SonosCommand(Case):
    """beam sonos: Beam's own volume, relative_volume, mute and playback, and soco-cli for the rest."""
    needs = ("sonos",)

    def test_volume(self):
        self.ok("sonos", "volume", out=b"25\n")
        self.ok("sonos", "volume", "40")
        self.ok("sonos", "volume", "150")
        self.assertEqual(self.sonos.actions(), [("GetVolume", {}), ("SetVolume", {"DesiredVolume": "40"}),
                                                ("SetVolume", {"DesiredVolume": "100"})])

    def test_relative_volume(self):
        self.ok("sonos", "relative_volume", "-3")
        self.ok("sonos", "relative_volume", "+10")
        self.assertEqual(self.sonos.actions(), [("SetRelativeVolume", {"Adjustment": "-3"}),
                                                ("SetRelativeVolume", {"Adjustment": "10"})])
        self.assertEqual(self.sonos.state()["volume"], 32)

    def test_a_huge_step(self):
        # sent as it is: the speaker holds it to 0-100 (or refuses it)
        self.ok("sonos", "relative_volume", "99999999999")
        self.assertEqual(self.sonos.actions(), [("SetRelativeVolume", {"Adjustment": "99999999999"})])
        self.assertEqual(self.sonos.state()["volume"], 100)

    def test_mute(self):
        self.ok("sonos", "mute", out=b"off\n")
        self.ok("sonos", "mute", "on")
        self.ok("sonos", "mute", out=b"on\n")
        self.ok("sonos", "mute", "off")
        self.assertFalse(self.sonos.state()["muted"])

    def test_playback(self):
        for state in ("PLAYING", "PAUSED_PLAYBACK", "STOPPED", "TRANSITIONING"):
            with self.subTest(state=state):
                self.sonos.set(playback=state)
                self.ok("sonos", "playback", out=state.encode() + b"\n")

    def test_usage(self):
        self.fails("sonos", err=SONOS_USAGE)
        for args, err in ((["volume", "abc"], b"sonos: usage: volume [0-100]\n"),
                          (["volume", "-5"], b"sonos: usage: volume [0-100]\n"),
                          (["relative_volume", "x"], b"sonos: usage: relative_volume <+/-N>\n"),
                          (["relative_volume"], b"sonos: usage: sonos.py HOST relative_volume ... (see sonos.py --help)\n"),
                          (["mute", "maybe"], b"sonos: usage: sonos.py HOST mute ... (see sonos.py --help)\n"),
                          (["playback", "now"], b"sonos: usage: sonos.py HOST playback ... (see sonos.py --help)\n"),
                          (["volume", "1", "2"], b"sonos: usage: sonos.py HOST volume ... (see sonos.py --help)\n")):
            with self.subTest(args=args):
                self.fails("sonos", *args, err=err)
        self.assertEqual(self.sonos.actions(), [])

    def test_refused(self):
        self.sonos.set(errors={"GetTransportInfo": 501})
        self.fails("sonos", "playback", err=b"sonos: the speaker refused GetTransportInfo (UPnP error 501)\n")

    @go_needs("passthrough")
    def test_without_soco_cli(self):
        for cmd in ("play", "list_queue"):
            with self.subTest(cmd=cmd):
                self.fails("sonos", cmd, "x", err=b"beam: beam sonos knows volume, relative_volume, mute and playback; "
                                                  b"for '" + cmd.encode() + b"', install soco-cli\n")

    def test_not_a_sonos(self):
        self.config(link="den", spelling="speaker")
        for args in (["volume"], ["playback"], ["play"], []):
            with self.subTest(args=args):
                self.fails("sonos", *args, err=NOT_SONOS)
        self.assertEqual(self.heos.calls(), [])

    def test_the_only_speaker_set_up(self):
        self.config(link="", speakers="BEAM_SONOS_arc=127.0.0.1\n")
        self.ok("sonos", "volume", out=b"25\n")

    def test_one_with_no_address(self):
        self.home.write('BEAM_SPEAKER_den="sonos"\n')
        path = sh.stub(self.home.bin / "sonos", "print('ran')\n")
        self.addCleanup(path.unlink)
        for args in (["pause"], ["volume"], []):
            with self.subTest(args=args):
                self.fails("sonos", *args, err=b"beam: the Sonos has no address; give its BEAM_SPEAKER_ line one "
                                               b"(\"sonos <address>\")\n")

    def test_none_set_up(self):
        self.config(link="", speakers="")
        self.fails("sonos", "volume", err=b"beam: no speaker set up (beam setup finds them)\n")
        self.fails("sonos", err=b"beam: no speaker set up (beam setup finds them)\n")

    def test_which_speaker(self):
        self.config(link="")
        self.fails("sonos", "volume", err=b"beam: which speaker? beam -s <name> ... (arc, den, study, upstairs)\n")
        self.ok("-s", "arc", "sonos", "volume", out=b"25\n")


class SonosPassthrough(Case):
    """beam sonos <anything else> runs soco-cli's `sonos HOST ...`: here a stub."""
    needs = ("sonos", "passthrough")

    def soco(self, script):
        path = sh.stub(self.home.bin / "sonos", script)
        self.addCleanup(path.unlink)

    def test_its_output_without_control_characters_and_its_exit_status(self):
        self.soco("import os, sys\n"
                  "print(' '.join(sys.argv[1:]), 'unbuffered=' + os.environ.get('PYTHONUNBUFFERED', ''))\n"
                  "sys.stdout.write('PLAY\\x1b]0;owned\\x07ING\\ttab\\n')\n"
                  "sys.stderr.write('oops\\x1b[2J\\x7f\\n')\n"
                  "sys.exit(3)\n")
        self.fails("sonos", "list_queue", "--x", code=3,
                   out=b"127.0.0.1 list_queue --x unbuffered=1\nPLAY]0;ownedING\ttab\n", err=b"oops[2J\n")
        self.assertEqual(self.sonos.actions(), [])

    def test_stdin_goes_through(self):
        self.soco("import sys\nprint('got', sys.stdin.readline().strip())\n")
        self.ok("sonos", "queue_search", input=b"cats\n", out=b"got cats\n")

    def test_it_streams(self):
        # A command that keeps printing (track_follow) shows each line as it comes. Through a
        # terminal, as it's used: today's bash filter (tr) holds back what goes into a pipe.
        go_on = self.home.root / "go-on"
        self.soco("import os, sys, time\n"
                  "print('first', flush=True)\n"
                  "end = time.monotonic() + 20\n"
                  f"while not os.path.exists({str(go_on)!r}) and time.monotonic() < end:\n"
                  "    time.sleep(0.05)\n"
                  "print('second', flush=True)\n")
        master, slave = os.openpty()
        self.home.bash_log.unlink(missing_ok=True)
        try:
            p = self.home.popen("sonos", "track_follow", stdin=subprocess.DEVNULL, stdout=slave,
                                stderr=subprocess.DEVNULL)
        finally:
            os.close(slave)
        seen = bytearray()

        def until(want, timeout=15):
            end = time.monotonic() + timeout
            while want not in seen and time.monotonic() < end:
                if select.select([master], [], [], 0.1)[0]:
                    try:
                        chunk = os.read(master, 4096)
                    except OSError:   # the other end closed (Linux says EIO)
                        break
                    if not chunk:
                        break
                    seen.extend(chunk)
            return bytes(seen)

        try:
            self.assertIn(b"first", until(b"first"))
            self.assertNotIn(b"second", seen)
            go_on.touch()
            self.assertEqual(until(b"second\r\n").replace(b"\r\n", b"\n"), b"first\nsecond\n")
            self.assertEqual(p.wait(15), 0)
            if GO:
                self.assertEqual(self.home.bash_runs(), [], "beam sonos track_follow was done by the bash beam")
        finally:
            if p.poll() is None:
                p.kill()
                p.wait()
            os.close(master)


# Runs its arguments in a terminal of their own (fd 0's, which becomes their controlling one),
# where a Ctrl-C reaches them all, and says how they ended. It stays until that's been read:
# on macOS the terminal goes when its session's leader does, with what's still unread.
IN_A_TERMINAL = """import fcntl, os, signal, subprocess, sys, termios
pid = os.fork()
if pid:
    sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]))
os.setsid()
fcntl.ioctl(0, termios.TIOCSCTTY, 0)
signal.signal(signal.SIGINT, signal.SIG_IGN)
p = subprocess.Popen(sys.argv[1:], preexec_fn=lambda: signal.signal(signal.SIGINT, signal.SIG_DFL))
print("ended", p.wait(), flush=True)
termios.tcdrain(1)
"""


class SonosPassthroughSignals(Case):
    """beam sonos <a soco-cli command>, stopped: soco-cli exits 0 at a Ctrl-C (its own handler),
    and beam ends by the signal all the same, so whatever runs beam stops too."""
    needs = ("sonos", "passthrough")

    def setUp(self):
        super().setUp()
        self.told = self.home.root / "told"     # the signals soco-cli got, a line each
        self.ready = self.home.root / "ready"
        self.go_on = self.home.root / "go-on"
        for f in (self.told, self.ready, self.go_on):
            f.unlink(missing_ok=True)

    def soco(self, handled, seconds):
        """A soco-cli that exits 0 half a second after the first of the signals handled, which
        it notes, or when go-on is there, or after `seconds`."""
        path = sh.stub(self.home.bin / "sonos", "import os, signal, sys, time\n"
                       "told = []\n"
                       "def got(sig, frame):\n"
                       "    told.append(sig)\n"
                       f"    with open({str(self.told)!r}, 'a') as f:\n"
                       "        f.write(signal.Signals(sig).name + '\\n')\n"
                       f"for name in {handled!r}:\n"
                       "    signal.signal(getattr(signal, name), got)\n"
                       "print('started', flush=True)\n"
                       f"open({str(self.ready)!r}, 'w').close()\n"
                       f"end = time.monotonic() + {seconds}\n"
                       f"while not told and time.monotonic() < end and not os.path.exists({str(self.go_on)!r}):\n"
                       "    time.sleep(0.02)\n"
                       "if told:\n"
                       "    end = time.monotonic() + 0.5\n"
                       "    while time.monotonic() < end:\n"
                       "        time.sleep(0.02)\n"
                       "os._exit(0)\n")
        self.addCleanup(path.unlink, missing_ok=True)

    def wait_ready(self):
        lg.wait_for(self.ready.exists, timeout=30, what="soco-cli's stand-in to start")

    def script(self, text):
        """bash running text in a terminal of its own, $beam being beam."""
        env = {**self.home.env, "beam": str(self.home.beam_path)}
        if not GO:
            env["BEAM_NO_CORE"] = "1"
        return harness.Terminal(self, [sys.executable, "-c", IN_A_TERMINAL, shutil.which("bash"), "-c", text],
                                env, self.home.root)

    def test_ctrl_c_stops_what_runs_beam(self):
        log = self.home.state / "beam.log"
        for what, text in (("&&", '"$beam" sonos play_file x && echo went on'),
                           (";", '"$beam" sonos play_file x; echo went on'),
                           ("a loop", 'for i in 1 2 3; do "$beam" sonos play_file x; done; echo went on')):
            with self.subTest(what):
                self.soco(["SIGINT"], 20)
                for f in (self.told, self.ready, log):
                    f.unlink(missing_ok=True)
                term = self.script(text)
                self.wait_ready()
                term.wait_for(b"started")
                term.write(b"\x03")
                self.assertEqual(term.wait(), 0)
                self.assertIn(b"ended -2\r\n", term.out)   # bash itself: beam died of the signal
                self.assertNotIn(b"went on", term.out)
                self.assertEqual(term.out.count(b"started"), 1, bytes(term.out))
                # once: the terminal told it, so beam mustn't tell it again
                self.assertEqual(self.told.read_text(), "SIGINT\n")
                self.assertRegex(log.read_text(), r" ERROR \[\d+\] sonos: exit 130 in ")

    def test_a_signal_for_beam_alone(self):
        def defaults():   # not ignored, even where these tests run in a script's background
            for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
                signal.signal(sig, signal.SIG_DFL)
        for name in ("SIGINT", "SIGTERM", "SIGHUP"):
            with self.subTest(name):
                self.soco(["SIGINT", "SIGTERM", "SIGHUP"], 2)
                self.ready.unlink(missing_ok=True)
                p = self.home.popen("sonos", "track_follow", stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                    stderr=subprocess.DEVNULL, start_new_session=True, preexec_fn=defaults)
                harness.reap_on_exit(p)
                self.wait_ready()
                p.send_signal(getattr(signal, name))
                self.assertEqual(p.wait(30), -getattr(signal, name))

    @unittest.skipUnless(GO, "the bash beam doesn't tell soco-cli: it waits for its end")
    def test_one_in_the_background_is_told(self):
        # A job of its own in the terminal: a SIGINT for it isn't the terminal's Ctrl-C
        self.soco(["SIGINT"], 20)
        term = self.script(f'set -m; "$beam" sonos track_follow & until [ -e "{self.ready}" ]; do sleep 0.05; done; '
                           'kill -INT $!; wait $!; echo "beam: $?"')
        self.assertEqual(term.wait(), 0)
        self.assertIn(b"beam: 130\r\n", term.out)
        self.assertEqual(self.told.read_text(), "SIGINT\n")

    def test_ignored_signals_stay_ignored(self):
        # as nohup ignores SIGHUP, and a script SIGINT for what it runs in the background
        self.soco([], 20)
        env = dict(self.home.env)
        if not GO:
            env["BEAM_NO_CORE"] = "1"
        p = subprocess.Popen([shutil.which("bash"), "-c", "trap '' HUP INT; exec \"$0\" sonos track_follow",
                              str(self.home.beam_path)], env=env, cwd=self.home.root, stdin=subprocess.DEVNULL,
                             stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
        harness.reap_on_exit(p)
        self.addCleanup(harness.stop_group, p)
        self.wait_ready()
        for sig in (signal.SIGHUP, signal.SIGINT):
            os.killpg(p.pid, sig)
        time.sleep(0.5)
        self.assertIsNone(p.poll(), "it ended by a signal that was ignored")
        self.go_on.touch()
        out, err = p.communicate(timeout=30)
        self.assertEqual((p.returncode, out, err), (0, b"started\n", b""))


class SonosPicked(Case):
    """-s, --speaker, --sonos, BEAM_SPEAKER and BEAM_SONOS pick the speaker, whatever the TV's link."""
    needs = ("sonos",)
    link = ""

    def test_without_a_link_vol_is_the_tvs(self):
        # (the TV's own volume: lgtv's, which says it this way)
        self.ok("vol", out=b"volume:  12 \n")
        self.assertEqual(self.sonos.actions(), [])

    def test_by_name_prefix_and_address(self):
        for args in (["-s", "arc"], ["-s", "ar"], ["--speaker", "arc"], ["--speaker=arc"], ["--sonos", "arc"],
                     ["--sonos=arc"], ["-s", "127.0.0.1"], ["-s", "sonos:127.0.0.1"]):
            with self.subTest(args=args):
                self.sonos.set(clear=True)
                self.ok(*args, "vol", out=b"25\n")
                self.assertEqual(self.sonos.actions(), [("GetVolume", {})])
        self.tv_untouched()

    def test_from_the_environment(self):
        for var in ("BEAM_SPEAKER", "BEAM_SONOS"):
            with self.subTest(var=var):
                self.ok("vol", "33", env={var: "arc"})
                self.assertEqual(self.sonos.state()["volume"], 33)
        self.tv_untouched()

    def test_from_the_config(self):
        self.config(extra="BEAM_SPEAKER=arc\n")
        self.ok("vol", out=b"25\n")
        self.config(extra="BEAM_SONOS=arc\n")
        self.ok("mute")
        self.assertTrue(self.sonos.state()["muted"])

    def test_s_beats_the_link(self):
        self.config(link="den", spelling="speaker")
        self.ok("-s", "arc", "vol", out=b"25\n")
        self.assertEqual(self.heos.calls(), [])

    @go_needs("heos")
    def test_without_s_the_link(self):
        self.config(link="den", spelling="speaker")
        self.ok("vol", out=b"30\n")   # den's

    def test_an_address_not_set_up_is_a_sonos(self):
        self.config(link="", speakers="")
        self.ok("-s", "127.0.0.1", "vol", out=b"25\n")

    @go_needs("status")
    def test_its_status_line_too(self):
        self.config(link="", speakers="")
        self.ok("-s", "127.0.0.1", "status", out=TV_STATUS + b"sonos:   volume 25, PLAYING\n")

    def test_no_such_speaker(self):
        self.fails("-s", "nosuch", "vol", code=2, err=b"beam: no speaker called 'nosuch' (known: arc, den, study, upstairs)\n")
        self.fails("-s", "nosuch", "status", code=2,
                   err=b"beam: no speaker called 'nosuch' (known: arc, den, study, upstairs)\n")
        self.tv_untouched()

    @go_needs("status")
    def test_a_status_line_for_the_picked_speaker(self):
        self.ok("-s", "arc", "status", out=TV_STATUS + b"sonos:   volume 25, PLAYING\n")
        self.ok("status", out=TV_STATUS)


class SecondSonos(Case):
    """Two Sonos speakers: arc on 127.0.0.1 and kitchen on an address of its own, the same port."""
    needs = ("sonos",)
    link = "arc"

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        try:   # (off Linux a plain skip, even under strict: no second address to have)
            cls.kitchen = sh.shared("kitchen")
            cls.hosts.append(cls.kitchen.host)
            cls.set_proxy_env()
        except BaseException:   # unittest doesn't run tearDownClass when setUpClass fails
            cls.tearDownClass()
            raise

    def setUp(self):
        super().setUp()
        self.kitchen.reset(volume=40)

    def speaker_lines(self):
        return super().speaker_lines() + f"BEAM_SONOS_kitchen={self.kitchen.host}\n"

    def test_s_picks_the_other(self):
        for args in (["-s", "kitchen"], ["-s", "kit"], ["-s", self.kitchen.host]):
            with self.subTest(args=args):
                self.ok(*args, "vol", out=b"40\n")
        self.ok("-s", "kitchen", "vol", "50")
        self.ok("-s", "kitchen", "mute")
        self.assertEqual((self.kitchen.state()["volume"], self.kitchen.state()["muted"]), (50, True))
        self.assertEqual(self.sonos.actions(), [])
        self.ok("-s", "kitchen", "sonos", "playback", out=b"PLAYING\n")
        self.ok("vol", out=b"25\n")   # the link's

    @go_needs("status")
    def test_status_says_which(self):
        self.kitchen.set(volume=50, muted=True)
        self.ok("-s", "kitchen", "status", out=TV_STATUS + b"sonos:   volume 50, muted, PLAYING\n")

    @go_needs("status")
    def test_json_says_which(self):
        want = self.status_json(self.speaker("kitchen", "sonos", 40, playback="PLAYING"))
        want["speaker"]["host"] = want["sonos"]["host"] = self.kitchen.host
        # (the BEAM_SONOS_ lines first)
        want["speakers"].insert(1, {"id": "kitchen", "kind": "sonos", "host": self.kitchen.host, "current": True})
        self.ok("-s", "kitchen", "status", "--json", out=jq(want))


# ---------- a TV of another kind, or none ----------

class OtherTVs(Case):
    """The speaker needs no TV of Go's kind, nor any TV: vol, mute and unmute through a
    speaker linked to a Samsung TV (a stand-in samsungtv, which mustn't run), or picked with
    -s when no TV is set up; beam sonos with no TV."""
    needs = ("sonos",)

    def setUp(self):
        super().setUp()
        self.samsung_log = self.home.root / "samsungtv-runs"
        self.samsung_log.unlink(missing_ok=True)
        path = sh.stub(self.home.bin / "samsungtv", "import sys\n"
                       f"open({str(self.samsung_log)!r}, 'a').write(' '.join(sys.argv[1:]) + '\\n')\n"
                       "sys.exit(1)\n")
        self.addCleanup(path.unlink)

    @go_needs("heos")
    def test_a_samsung_tv(self):
        self.home.write('BEAM_TV=living\nBEAM_TV_living="samsung 127.0.0.9 speaker=den"\n' + self.speaker_lines())
        self.ok("vol", out=b"30\n")
        self.ok("vol", "20")
        self.ok("vol", "up")
        self.ok("mute")
        self.assertEqual((self.heos.state()["volume"]["-1234"], self.heos.state()["muted"]["-1234"]), (25, True))
        self.ok("unmute")
        self.assertFalse(self.heos.state()["muted"]["-1234"])
        self.assertEqual(self.home.runs(self.samsung_log), [])
        self.tv_untouched()

    def test_a_samsung_tv_and_a_sonos(self):
        self.home.write('BEAM_TV=living\nBEAM_TV_living="samsung 127.0.0.9 sonos=arc"\n' + self.speaker_lines())
        self.ok("vol", "40")
        self.ok("vol", out=b"40\n")
        self.ok("vol", "up")
        self.ok("mute")
        self.assertEqual((self.sonos.state()["volume"], self.sonos.state()["muted"]), (45, True))
        self.ok("unmute")
        self.ok("sonos", "volume", out=b"45\n")
        self.assertFalse(self.sonos.state()["muted"])
        self.assertEqual(self.home.runs(self.samsung_log), [])
        self.tv_untouched()

    @go_needs("heos", "musiccast")
    def test_no_tv_set_up(self):
        self.home.write(self.speaker_lines())
        self.ok("-s", "den", "vol", out=b"30\n")
        self.ok("-s", "den", "vol", "20")
        self.ok("-s", "den", "mute")
        self.ok("--speaker", "study", "vol", out=b"50\n")
        self.assertEqual((self.heos.state()["volume"]["-1234"], self.heos.state()["muted"]["-1234"]), (20, True))
        self.tv_untouched()

    def test_no_tv_set_up_and_a_sonos(self):
        self.home.write(self.speaker_lines())
        self.sonos.set(muted=True)
        self.ok("-s", "arc", "unmute")
        self.ok("-s", "arc", "sonos", "volume", out=b"25\n")
        self.ok("vol", "35", env={"BEAM_SPEAKER": "arc"})
        self.ok("-s", "127.0.0.1", "vol", out=b"35\n")
        self.assertEqual((self.sonos.state()["volume"], self.sonos.state()["muted"]), (35, False))
        self.tv_untouched()

    def test_beam_sonos_with_no_tv(self):
        self.home.write("BEAM_SONOS_arc=127.0.0.1\n")
        self.ok("sonos", "volume", out=b"25\n")
        self.ok("sonos", "mute", "on")
        self.assertTrue(self.sonos.state()["muted"])
        self.fails("sonos", err=SONOS_USAGE)
        self.home.write("")
        self.fails("sonos", "volume", err=b"beam: no speaker set up (beam setup finds them)\n")
        self.tv_untouched()


# ---------- HEOS ----------

class HeosVolume(Case):
    needs = ("heos",)
    link, spelling = "den", "speaker"

    def test_vol(self):
        self.ok("vol", out=b"30\n")
        self.assertEqual(self.heos.calls(), ["heos://player/get_players", "heos://player/get_volume?pid=-1234"])
        self.tv_untouched()

    def test_set(self):
        for n in ("42", "0", "100"):
            with self.subTest(n=n):
                self.heos.set(clear=True)
                self.ok("vol", n)
                self.assertEqual(self.heos.calls(), ["heos://player/get_players",
                                                     f"heos://player/set_volume?pid=-1234&level={n}"])
        self.assertEqual(self.heos.state()["volume"]["-1234"], 100)
        self.tv_untouched()

    def test_a_volume_out_of_range_is_refused_before_asking(self):
        for n in ("150", "101", "-5", "abc", "1.5", "0100"):
            with self.subTest(n=n):
                self.fails("vol", n, code=2, err=BAD_VOLUME)
        self.assertEqual(self.heos.calls(), [])
        self.tv_untouched()

    def test_up_and_down(self):
        self.ok("vol", "up")
        self.ok("vol", "down")
        self.ok("vol", "down")
        self.assertEqual([c for c in self.heos.calls() if "get_players" not in c],
                         ["heos://player/volume_up?pid=-1234&step=5", "heos://player/volume_down?pid=-1234&step=5",
                          "heos://player/volume_down?pid=-1234&step=5"])
        self.assertEqual(self.heos.state()["volume"]["-1234"], 25)

    def test_mute_and_unmute(self):
        self.ok("mute")
        self.assertTrue(self.heos.state()["muted"]["-1234"])
        self.ok("unmute")
        self.assertFalse(self.heos.state()["muted"]["-1234"])
        self.assertEqual([c for c in self.heos.calls() if "get_players" not in c],
                         ["heos://player/set_mute?pid=-1234&state=on", "heos://player/set_mute?pid=-1234&state=off"])
        self.tv_untouched()

    def test_a_pid_in_the_config_skips_the_lookup(self):
        self.config(speakers=f'BEAM_SPEAKER_den="heos 127.0.0.1 pid=77 port={self.heos.port}"\n')
        self.ok("vol", out=b"10\n")
        self.assertEqual(self.heos.calls(), ["heos://player/get_volume?pid=77"])

    def test_the_only_player_without_an_address(self):
        self.heos.set(players=[{"name": "Den", "pid": -1234, "model": "HEOS 1"}])
        self.ok("vol", out=b"30\n")

    def test_several_players_and_none_here(self):
        self.heos.set(players=[{"name": "A\x1b[2J room", "pid": -1234, "ip": "192.0.2.1"},
                               {"name": "Kitchen", "pid": 77, "ip": "192.0.2.2"}])
        err = (b"speaker: several HEOS players and none at 127.0.0.1: A[2J room (pid=-1234), Kitchen (pid=77); "
               b"add pid=<id> to its BEAM_SPEAKER_ line\n")
        self.fails("vol", err=err)
        self.fails("mute", err=err)
        self.assertEqual(self.heos.calls(), ["heos://player/get_players"] * 2)

    def test_player_ids_as_strings(self):
        # (a real one sends numbers; some firmware strings)
        self.heos.set(string_pids=True)
        self.ok("vol", out=b"30\n")
        self.ok("mute")
        self.assertTrue(self.heos.state()["muted"]["-1234"])

    def test_replies_as_real_firmware_sends_them(self):
        # Command names unpadded, and an event with no "result" before each answer
        self.heos.set(mode="terse")
        self.ok("vol", out=b"30\n")
        self.ok("vol", "up")
        self.ok("unmute")
        self.assertEqual(self.heos.state()["volume"]["-1234"], 35)

    def test_events_in_between(self):
        self.heos.set(mode="chatty")
        self.ok("vol", out=b"30\n")
        self.ok("vol", "up")
        self.assertEqual(self.heos.state()["volume"]["-1234"], 35)

    def test_the_speaker_refuses(self):
        self.heos.set(refuse={"eid": 2, "text": "ID Not Valid"})
        self.fails("vol", err=b"speaker: 127.0.0.1 refused player/get_volume: ID Not Valid\n")
        self.fails("vol", "20", err=b"speaker: 127.0.0.1 refused player/set_volume: ID Not Valid\n")
        self.fails("vol", "up", err=b"speaker: 127.0.0.1 refused player/volume_up: ID Not Valid\n")
        self.fails("mute", err=b"speaker: 127.0.0.1 refused player/set_mute: ID Not Valid\n")
        self.heos.set(refuse={"eid": 12})
        self.fails("unmute", err=b"speaker: 127.0.0.1 refused player/set_mute: error 12\n")
        self.tv_untouched()

    def test_a_refusal_holding_control_characters(self):
        self.heos.set(refuse={"eid": 2, "text": "Bad\x1b]0;pwned\x07 ID\nNot\tValid\x9b" + "x" * 300})
        said = b"Bad]0;pwned ID Not Valid"   # on one line, without the control characters, 200 at most
        err = b"speaker: 127.0.0.1 refused player/get_volume: " + said + b"x" * (200 - len(said)) + b"\n"
        self.fails("vol", err=err)

    def test_replies_that_arent_heos(self):
        for mode in ("garbled", "not-an-object"):
            with self.subTest(mode=mode):
                self.heos.set(mode=mode)
                self.fails("vol", err=b"speaker: 127.0.0.1 answered something that isn't HEOS\n")

    def test_an_oversized_reply(self):
        self.heos.set(mode="huge")
        self.fails("vol", err=b"speaker: 127.0.0.1 sent an answer that's too long (HEOS)\n")

    def test_silence(self):
        self.heos.set(mode="silent")
        start = time.monotonic()
        self.fails("vol", err=b"speaker: 127.0.0.1 didn't answer in time (HEOS)\n")
        self.assertLess(time.monotonic() - start, 30)

    def test_nothing_at_the_address(self):
        port = sh.closed_port()
        self.config(speakers=f'BEAM_SPEAKER_den="heos 127.0.0.1 port={port}"\n')
        self.fails("vol", err=heos_unreachable(port))
        self.fails("mute", err=heos_unreachable(port))
        self.tv_untouched()

    def test_hanging_up(self):
        self.heos.set(mode="hangup")
        self.fails("vol", err=b"speaker: 127.0.0.1 closed the connection (HEOS)\n")
        self.fails("mute", err=b"speaker: 127.0.0.1 closed the connection (HEOS)\n")

    def test_volume_0(self):
        # speaker.py printed an empty line for it
        self.heos.set(volume={"-1234": 0})
        self.ok("vol", out=b"0\n" if GO else b"\n")

    def test_a_reply_only_python_reads_as_json(self):
        self.heos.set(mode="nan")
        if GO:
            self.fails("vol", err=b"speaker: 127.0.0.1 answered something that isn't HEOS\n")
        else:
            self.ok("vol", out=b"30\n")

    def test_a_speaker_line_that_cant_be_used(self):
        # A volume that isn't one is said first, then what's wrong with the line; a bad
        # address is found out when it's used, so it's a failure (exit 1), not bad usage
        for line, code, err in (("127.0.0.1 port=x", 2, b"speaker: not a port: 'x'\n"),
                                ("127.0.0.1 port=0 pid=x", 2, b"speaker: not a port: '0'\n"),
                                ("127.0.0.1 port=70000", 2, b"speaker: not a port: '70000'\n"),
                                (f"127.0.0.1 port={self.heos.port} pid=x", 2, b"speaker: not a HEOS player id: 'x'\n"),
                                ("a..b", 1, b"speaker: not a host name or IP address: 'a..b'\n"),
                                ("-x", 1, b"speaker: not a host name or IP address: '-x'\n")):
            with self.subTest(line=line):
                self.config(speakers=f'BEAM_SPEAKER_den="heos {line}"\n')
                for args in (["vol"], ["vol", "20"], ["vol", "up"], ["mute"], ["unmute"]):
                    self.fails(*args, code=code, err=err)
                self.fails("vol", "abc", code=2, err=BAD_VOLUME)
        self.assertEqual(self.heos.calls(), [])
        self.tv_untouched()

    def test_a_proxy_in_the_environment_isnt_used(self):
        proxy = {k: sh.DEAD_PROXY for k in ("http_proxy", "HTTP_PROXY", "all_proxy", "ALL_PROXY")}
        self.ok("vol", out=b"30\n", env={**proxy, "no_proxy": "", "NO_PROXY": ""})


class HeosStatus(Case):
    needs = ("heos", "status")
    link, spelling = "den", "speaker"

    def test_status(self):
        self.ok("status", out=TV_STATUS + b"heos:    volume 30, PLAYING\n")

    def test_muted_and_each_play_state(self):
        self.heos.set(muted={"-1234": True})
        for play, said in (("play", b", PLAYING"), ("pause", b", PAUSED_PLAYBACK"), ("stop", b", STOPPED")):
            with self.subTest(play=play):
                self.heos.set(play=play)
                self.ok("status", out=TV_STATUS + b"heos:    volume 30, muted" + said + b"\n")

    def test_replies_as_real_firmware_sends_them(self):
        self.heos.set(mode="terse", volume={"-1234": 35})
        self.ok("status", out=TV_STATUS + b"heos:    volume 35, PLAYING\n")

    def test_one_connection_for_all_three(self):
        self.ok("status", out=TV_STATUS + b"heos:    volume 30, PLAYING\n")
        self.assertEqual(self.heos.calls(), ["heos://player/get_players", "heos://player/get_volume?pid=-1234",
                                             "heos://player/get_mute?pid=-1234", "heos://player/get_play_state?pid=-1234"])

    def test_unreachable_or_broken(self):
        for mode in ("garbled", "silent"):
            with self.subTest(mode=mode):
                self.heos.set(mode=mode)
                self.ok("status", out=TV_STATUS + b"heos:    volume ?\n")
        self.heos.set(mode="ok", refuse={"eid": 2, "text": "ID Not Valid"})
        self.ok("status", out=TV_STATUS + b"heos:    volume ?\n")

    def test_json(self):
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("den", "heos", 30, playback="PLAYING"))))
        self.heos.set(muted={"-1234": True}, play="stop")
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("den", "heos", 30, True, "STOPPED"))))

    def test_json_unreachable(self):
        self.heos.set(mode="garbled")
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("den", "heos"))))


class HeosPicked(Case):
    needs = ("sonos",)
    link = ""

    @go_needs("heos")
    def test_by_name_and_kind_and_address(self):
        # heos:<address> finds the speaker set up there (and so its port=)
        for args in (["-s", "den"], ["-s", "de"], ["--speaker", "den"], ["-s", "heos:127.0.0.1"]):
            with self.subTest(args=args):
                self.ok(*args, "vol", out=b"30\n")
        self.ok("vol", "44", env={"BEAM_SPEAKER": "den"})
        self.assertEqual(self.heos.state()["volume"]["-1234"], 44)

    @go_needs("heos", "status")
    def test_its_status(self):
        self.ok("-s", "den", "status", out=TV_STATUS + b"heos:    volume 30, PLAYING\n")

    def test_beam_sonos_on_a_heos_speaker(self):
        self.fails("-s", "den", "sonos", "volume", err=NOT_SONOS)
        self.assertEqual(self.heos.calls(), [])


# ---------- MusicCast ----------

class MusicCastVolume(Case):
    """study: the main zone, volume 80 of 0-161; upstairs: zone2, 30 of 0-60 in steps of 2."""
    needs = ("musiccast",)
    link, spelling = "study", "speaker"

    def zone(self, name="main"):
        return self.mc.state()["zones"][name]

    def test_vol_is_a_percentage_of_the_zones_range(self):
        self.ok("vol", out=b"50\n")
        self.assertEqual(self.mc.paths(), ["main/getStatus", "system/getFeatures"])
        self.tv_untouched()

    def test_set(self):
        for n, raw in (("25", 40), ("0", 0), ("100", 161), ("33", 53)):
            with self.subTest(n=n):
                self.mc.set(clear=True)
                self.ok("vol", n)
                self.assertEqual(self.mc.paths(), ["main/getStatus", "system/getFeatures",
                                                   f"main/setVolume?volume={raw}"])
        self.tv_untouched()

    def test_a_volume_out_of_range_is_refused_before_asking(self):
        for n in ("150", "-5", "abc"):
            with self.subTest(n=n):
                self.fails("vol", n, code=2, err=BAD_VOLUME)
        self.assertEqual(self.mc.paths(), [])

    def test_up_and_down(self):
        self.ok("vol", "up")     # 50% -> 55%: 88.55 of 161
        self.assertEqual(self.zone()["volume"], 89)
        self.ok("vol", "down")   # 55% -> 50%
        self.ok("vol", "down")   # -> 45%: 72.45
        self.assertEqual(self.zone()["volume"], 72)
        self.assertEqual([p for p in self.mc.paths() if "setVolume" in p],
                         ["main/setVolume?volume=89", "main/setVolume?volume=80", "main/setVolume?volume=72"])

    def test_mute_and_unmute(self):
        self.ok("mute")
        self.assertTrue(self.zone()["mute"])
        self.ok("unmute")
        self.assertFalse(self.zone()["mute"])
        self.assertEqual(self.mc.paths(), ["main/setMute?enable=true", "main/setMute?enable=false"])
        self.tv_untouched()

    def test_zone2_rounds_to_its_step(self):
        self.config(link="upstairs")
        self.ok("vol", out=b"50\n")
        self.ok("vol", "25")    # 7.5 steps of 2: rounded half to even, 8
        self.assertEqual(self.zone("zone2")["volume"], 16)
        self.ok("vol", "up")    # 27% -> 32%: 9.6 steps, 10
        self.assertEqual(self.zone("zone2")["volume"], 20)
        self.zone_set(volume=30)
        self.ok("vol", "up")    # 50% -> 55%: 16.5 steps, rounded half to even, 16
        self.assertEqual(self.zone("zone2")["volume"], 32)
        self.ok("mute")
        self.assertEqual((self.zone("zone2")["mute"], self.zone()["mute"]), (True, False))
        self.assertIn("zone2/setMute?enable=true", self.mc.paths())

    def zone_set(self, name="zone2", **z):
        self.mc.set(zones={name: z})

    def test_without_a_range_the_max_volume(self):
        self.mc.set(no_range=True)
        self.config(link="upstairs")
        self.ok("vol", out=b"50\n")
        self.ok("vol", "25")    # 0-60 in steps of 1
        self.assertEqual(self.zone("zone2")["volume"], 15)

    def test_a_zone_that_isnt_one(self):
        self.config(speakers=f'BEAM_SPEAKER_study="musiccast 127.0.0.1 zone=zone9 port={self.mc.port}"\n')
        self.fails("vol", err=b"speaker: not a MusicCast zone: 'zone9' (main, zone2, zone3 or zone4)\n")
        self.fails("mute", err=b"speaker: not a MusicCast zone: 'zone9' (main, zone2, zone3 or zone4)\n")
        self.assertEqual(self.mc.paths(), [])

    def test_a_speaker_line_that_cant_be_used(self):
        for line, code, err in (("127.0.0.1 port=x", 2, b"speaker: not a port: 'x'\n"),
                                ("127.0.0.1 zone=zone9 port=-1", 2, b"speaker: not a port: '-1'\n"),
                                ("a..b zone=zone9", 1, b"speaker: not a MusicCast zone: 'zone9' (main, zone2, zone3 or zone4)\n"),
                                ("a..b", 1, b"speaker: not a host name or IP address: 'a..b'\n")):
            with self.subTest(line=line):
                self.config(speakers=f'BEAM_SPEAKER_study="musiccast {line}"\n')
                for args in (["vol"], ["vol", "20"], ["vol", "up"], ["mute"], ["unmute"]):
                    self.fails(*args, code=code, err=err)
                self.fails("vol", "abc", code=2, err=BAD_VOLUME)
        self.assertEqual(self.mc.paths(), [])
        self.tv_untouched()

    def test_a_zone_the_device_hasnt(self):
        self.config(speakers=f'BEAM_SPEAKER_study="musiccast 127.0.0.1 zone=zone3 port={self.mc.port}"\n')
        self.fails("vol", err=b"speaker: 127.0.0.1 refused zone3/getStatus (MusicCast response_code 3)\n")
        self.fails("mute", err=b"speaker: 127.0.0.1 refused zone3/setMute (MusicCast response_code 3)\n")

    def test_the_device_refuses(self):
        self.mc.set(code=5)
        self.fails("vol", err=b"speaker: 127.0.0.1 refused main/getStatus (MusicCast response_code 5)\n")
        self.fails("vol", "20", err=b"speaker: 127.0.0.1 refused main/getStatus (MusicCast response_code 5)\n")
        self.fails("mute", err=b"speaker: 127.0.0.1 refused main/setMute (MusicCast response_code 5)\n")
        self.tv_untouched()

    def test_an_http_error(self):
        self.mc.set(mode="http500")
        self.fails("vol", err=b"speaker: 127.0.0.1 answered HTTP 500 (MusicCast)\n")

    def test_a_redirect_isnt_followed(self):
        self.mc.set(mode="redirect")
        self.fails("vol", err=b"speaker: 127.0.0.1 answered HTTP 302 (MusicCast)\n")
        self.fails("unmute", err=b"speaker: 127.0.0.1 answered HTTP 302 (MusicCast)\n")
        self.assertEqual(self.mc.state()["redirected"], 0)

    def test_a_reply_that_isnt_musiccast(self):
        self.mc.set(mode="not-json")
        self.fails("vol", err=b"speaker: 127.0.0.1 answered something that isn't MusicCast\n")

    def test_hanging_up(self):
        self.mc.set(mode="hangup")
        err = b"speaker: can't reach 127.0.0.1 (MusicCast): Remote end closed connection without response\n"
        self.fails("vol", err=err)
        self.fails("mute", err=err)

    def test_a_reply_shorter_than_it_said(self):
        self.mc.set(mode="short")
        self.ok("vol", out=b"50\n")

    def test_volume_0(self):
        # speaker.py printed an empty line for it
        self.mc.set(zones={"main": {"volume": 0}})
        self.ok("vol", out=b"0\n" if GO else b"\n")

    def test_replies_only_python_reads(self):
        # A header line that isn't one, and NaN, which isn't JSON: http.client and json.loads
        # read on past them
        for mode in ("bad-header", "nan"):
            with self.subTest(mode=mode):
                self.mc.set(mode=mode)
                if GO:
                    self.fails("vol", err=b"speaker: 127.0.0.1 answered something that isn't MusicCast\n")
                else:
                    self.ok("vol", out=b"50\n")

    def test_more_headers_than_python_takes(self):
        self.mc.set(mode="many-headers")
        if GO:
            self.ok("vol", out=b"50\n")
        else:
            self.fails("vol", err=b"speaker: can't reach 127.0.0.1 (MusicCast): got more than 100 headers\n")

    def test_a_chunk_cut_short(self):
        self.mc.set(mode="cut-chunk")
        self.fails("mute", err=b"speaker: 127.0.0.1 answered something that isn't MusicCast\n" if GO else
                   re.compile(rb"speaker: can't reach 127\.0\.0\.1 \(MusicCast\): IncompleteRead\(.*\)\n\Z"))

    def test_numbers_past_any_volume(self):
        # speaker.py's arithmetic is in floats, and setting a volume crashed on a number none can hold
        self.mc.set(zones={"main": {"max": 10 ** 400}}, no_range=True)
        if GO:
            self.fails("vol", "20", err=b"speaker: 127.0.0.1 didn't say its volume range (MusicCast)\n")
        else:
            self.fails("vol", "20", err=re.compile(rb"(?s)Traceback .*OverflowError: .+\n\Z"))

    def test_an_oversized_reply(self):
        self.mc.set(mode="huge")
        self.fails("vol", err=b"speaker: 127.0.0.1 sent an answer that's too long (MusicCast)\n")

    def test_a_reply_that_drips_in(self):
        # Each byte in time, the whole reply not: one deadline covers the whole command
        self.mc.set(mode="drip")
        start = time.monotonic()
        self.fails("vol", err=b"speaker: 127.0.0.1 didn't answer in time (MusicCast)\n")
        self.assertLess(time.monotonic() - start, 15)

    def test_a_reply_that_isnt_http(self):
        self.mc.set(mode="bad-status")
        p = self.fails("vol", err=MUSICCAST_UNREACHABLE)
        self.assertTrue(all(32 <= c < 127 for c in p.stderr.rstrip(b"\n")), p.stderr)

    def test_silence(self):
        self.mc.set(mode="silent")
        self.fails("vol", err=b"speaker: 127.0.0.1 didn't answer in time (MusicCast)\n")

    def test_nothing_at_the_address(self):
        self.config(speakers=f'BEAM_SPEAKER_study="musiccast 127.0.0.1 port={sh.closed_port()}"\n')
        self.fails("vol", err=MUSICCAST_UNREACHABLE)
        self.fails("mute", err=MUSICCAST_UNREACHABLE)
        self.tv_untouched()

    def test_a_proxy_in_the_environment_isnt_used(self):
        proxy = {k: sh.DEAD_PROXY for k in ("http_proxy", "HTTP_PROXY", "all_proxy", "ALL_PROXY")}
        self.ok("vol", out=b"50\n", env={**proxy, "no_proxy": "", "NO_PROXY": ""})
        self.ok("mute", env={**proxy, "no_proxy": "", "NO_PROXY": ""})
        self.assertTrue(self.zone()["mute"])


class MusicCastStatus(Case):
    needs = ("musiccast", "status")
    link, spelling = "study", "speaker"

    def test_status(self):
        self.ok("status", out=TV_STATUS + b"musiccast: volume 50\n")
        self.mc.set(zones={"main": {"mute": True}})
        self.ok("status", out=TV_STATUS + b"musiccast: volume 50, muted\n")

    def test_unreachable_or_broken(self):
        for mode in ("not-json", "http500"):
            with self.subTest(mode=mode):
                self.mc.set(mode=mode)
                self.ok("status", out=TV_STATUS + b"musiccast: volume ?\n")

    def test_json(self):
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("study", "musiccast", 50))))
        self.mc.set(zones={"main": {"mute": True, "volume": 161}})
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("study", "musiccast", 100, True))))

    def test_json_unreachable(self):
        self.mc.set(mode="http500")
        self.ok("status", "--json", out=jq(self.status_json(self.speaker("study", "musiccast"))))


class MusicCastPicked(Case):
    needs = ("musiccast",)
    link = ""

    def test_by_name_and_kind_and_address(self):
        # musiccast:127.0.0.1 is the first set up there: study
        for args in (["-s", "study"], ["-s", "musiccast:127.0.0.1"], ["--speaker=study"]):
            with self.subTest(args=args):
                self.ok(*args, "vol", out=b"50\n")
        self.ok("-s", "upstairs", "vol", out=b"50\n")
        self.ok("-s", "up", "vol", "100")
        self.assertEqual(self.mc.state()["zones"]["zone2"]["volume"], 60)

    @go_needs("status")
    def test_its_status(self):
        self.ok("-s", "upstairs", "status", out=TV_STATUS + b"musiccast: volume 50\n")


# ---------- speaker.py and sonos.py themselves ----------

class Tools(unittest.TestCase):
    """The tools' own command lines, which bash's sonos_cmd and speaker() run: sonos.py and
    speaker.py, or beam-core speaker (BEAM_IMPL=go). What beam never asks, such as a HEOS step
    past volume_up's 1-10."""

    @classmethod
    def setUpClass(cls):
        cls.sonos, cls.heos, cls.mc = sh.shared("sonos"), sh.shared("heos"), sh.shared("musiccast")
        cls.home = harness.Home()

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def setUp(self):
        for sim in (self.sonos, self.heos, self.mc):
            sim.reset()

    def run_tool(self, tool, *args):
        env = {**self.home.env, "BEAM_SONOS_PORT": str(self.sonos.port), "NO_PROXY": LOOPBACK, "no_proxy": LOOPBACK}
        argv = [sys.executable, "-B", str(harness.SHARE / f"{tool}.py")]
        if GO:   # sonos.py HOST is beam-core speaker sonos HOST; speaker.py KIND HOST, the same without speaker.py
            argv = [harness.core(), "speaker"] + (["sonos"] if tool == "sonos" else [])
        p = subprocess.run([*argv, *map(str, args)],
                           capture_output=True, env=env, timeout=60, cwd=self.home.root, check=False)
        return p.returncode, p.stdout, p.stderr

    def heos_cmd(self, *args):
        return self.run_tool("speaker", "heos", LOOPBACK, f"port={self.heos.port}", *args)

    def test_heos_steps_past_10_get_then_set(self):
        self.assertEqual(self.heos_cmd("up", "30"), (0, b"", b""))
        self.assertEqual(self.heos_cmd("down", "2"), (0, b"", b""))
        self.assertEqual(self.heos_cmd("down", "90"), (0, b"", b""))
        self.assertEqual([c for c in self.heos.calls() if "get_players" not in c],
                         ["heos://player/get_volume?pid=-1234", "heos://player/set_volume?pid=-1234&level=60",
                          "heos://player/volume_down?pid=-1234&step=2",
                          "heos://player/get_volume?pid=-1234", "heos://player/set_volume?pid=-1234&level=0"])

    def test_heos_status_and_playback(self):
        self.heos.set(play="pause")
        self.assertEqual(self.heos_cmd("status"), (0, b'{"volume": 30, "muted": false, "playback": "PAUSED_PLAYBACK"}\n',
                                                   b""))
        self.assertEqual(self.heos_cmd("playback"), (0, b"PAUSED_PLAYBACK\n", b""))
        self.assertEqual(self.heos_cmd("mute"), (0, b"off\n", b""))

    def test_musiccast_status(self):
        self.assertEqual(self.run_tool("speaker", "musiccast", LOOPBACK, f"port={self.mc.port}", "status"),
                         (0, b'{"volume": 50, "muted": false, "playback": ""}\n', b""))
        self.assertEqual(self.run_tool("speaker", "musiccast", LOOPBACK, f"port={self.mc.port}", "playback"),
                         (0, b"", b""))

    def test_bad_input_exits_2_before_any_connection(self):
        for args, err in ((["up", "0"], b"speaker: up takes a step from 1 to 100\n"),
                          (["mute", "loud"], b"speaker: mute takes on or off\n"),
                          (["status", "x"], b"speaker: status takes nothing more\n"),
                          (["dance"], b"speaker: unknown command 'dance'\n"),
                          (["pid=x", "volume"], b"speaker: not a HEOS player id: 'x'\n")):
            with self.subTest(args=args):
                self.assertEqual(self.heos_cmd(*args), (2, b"", err))
        self.assertEqual(self.run_tool("speaker", "zigbee", LOOPBACK, "volume"),
                         (2, b"", b"speaker: unknown speaker kind 'zigbee' (heos or musiccast)\n"))
        self.assertEqual(self.heos.calls(), [])

    def test_sonos_status(self):
        self.sonos.set(muted=True)
        self.assertEqual(self.run_tool("sonos", LOOPBACK, "status"), (0, b"volume 25\nmute on\nplayback PLAYING\n", b""))
        self.sonos.set(errors={"GetVolume": 501, "GetMute": 501, "GetTransportInfo": 501})
        self.assertEqual(self.run_tool("sonos", LOOPBACK, "status"), (0, b"", b""))

    def test_sonos_unknown_command(self):
        self.assertEqual(self.run_tool("sonos", LOOPBACK, "dance"),
                         (2, b"", b"sonos: unknown command 'dance'; it knows volume, relative_volume, mute, playback, "
                                  b"status\n"))


# ---------- what the bash beam still does with a speaker ----------

class BashsOwn(Case):
    """beam status on a TV of a kind beam-core hands back (dlna): the bash beam asks the
    speaker through beam-core speaker, not the Python tools, with the same output."""

    hands_back = True

    def test_status(self):
        for speaker in ("arc", "den", "study", "upstairs"):
            self.home.write(f'BEAM_TV=box\nBEAM_TV_box="dlna 127.0.0.9 speaker={speaker}"\n' + self.speaker_lines())
            for args in (["status"], ["status", "--json"]):
                with self.subTest(speaker=speaker, args=args):
                    go = self.same_both_ways(*args)
                    self.assertIn(b"volume 25" if speaker == "arc" and args == ["status"] else b"volume", go.stdout)

    def test_a_speaker_that_doesnt_answer(self):
        self.home.write('BEAM_TV=box\nBEAM_TV_box="dlna 127.0.0.9 speaker=den"\n' + self.speaker_lines())
        self.heos.set(mode="hangup")
        for args in (["status"], ["status", "--json"]):
            with self.subTest(args=args):
                self.same_both_ways(*args)


def tearDownModule():
    """The LG simulator goes with this module, on every platform, and its ports with it. Off
    Linux it's on 127.0.0.1, where its SSDP port (1900) is the one test_dlna's stub needs:
    left running, it fails that suite. A port still held after it stopped fails here."""
    sim = lg._sim
    if sim is None:
        return
    lg.release_sim()
    lg.wait_for(lambda: lg.ports_free(sim.host), timeout=10,
                what=f"the LG simulator's ports on {sim.host} (1900 among them) to be free")


if __name__ == "__main__":
    unittest.main()
