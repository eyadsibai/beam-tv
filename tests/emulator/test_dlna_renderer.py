"""Beam against a real UPnP MediaRenderer: gmrender-resurrect, run by scripts/tv-emulator.

The renderer is real software playing into GStreamer fakesinks at real speed, so this
covers what Beam does on the wire to any DLNA TV: discovery by SSDP and the device
description, AVTransport (set the video, play, pause, seek, stop, follow the position,
the queue moving on) and RenderingControl (volume, mute). Opt-in: see livingroom.py.
"""
import os
import signal
import socket
import subprocess
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import livingroom as lr  # noqa: E402

AVT = "urn:schemas-upnp-org:service:AVTransport:1"
RC = "urn:schemas-upnp-org:service:RenderingControl:1"


@lr.mark
class DLNARendererTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        lr.need(lr.DLNA)
        cls.home = lr.Home()
        cls.long = lr.make_clip(cls.home.dir / "long clip.mp4", 40)
        cls.short = lr.make_clip(cls.home.dir / "short.mp4", 6, tone=660)
        cls.avt = lr.upnp_control(lr.DLNA, AVT)
        cls.rc = lr.upnp_control(lr.DLNA, RC)

    @classmethod
    def tearDownClass(cls):
        cls.home.cleanup()

    def setUp(self):
        lr.soap(self.avt, AVT, "Stop", {"InstanceID": 0}, soft=True)

    # ----- what the renderer says, asked directly -----

    def renderer_state(self):
        return lr.upnp_value(lr.soap(self.avt, AVT, "GetTransportInfo", {"InstanceID": 0}, soft=True),
                             "CurrentTransportState") or "?"

    def renderer_position(self):
        return lr.seconds(lr.upnp_value(lr.soap(self.avt, AVT, "GetPositionInfo", {"InstanceID": 0}, soft=True),
                                        "RelTime")) or 0

    def renderer_uri(self):
        return lr.upnp_value(lr.soap(self.avt, AVT, "GetMediaInfo", {"InstanceID": 0}, soft=True), "CurrentURI")

    def renderer_mute(self):
        xml = lr.soap(self.rc, RC, "GetMute", {"InstanceID": 0, "Channel": "Master"})
        return "<CurrentMute>1</CurrentMute>" in xml or "<CurrentMute>true</CurrentMute>" in xml

    # ----- tv-emulator itself -----

    def test_pid_files_name_the_devices_in_here(self):
        """tv-emulator status and stop find a device by its pid file: it must name the
        device's own process, in this network, not a wrapper left outside it."""
        state_dir = os.environ.get("BEAM_EMULATOR_DIR")
        if not state_dir:
            self.skipTest("BEAM_EMULATOR_DIR isn't set")
        here = os.readlink("/proc/self/ns/net")
        for kind in ("dlna", "lg", "samsung", "roku"):
            path = os.path.join(state_dir, f"{kind}.pid")
            if not os.path.exists(path):
                continue
            with open(path) as f:
                pid = f.read().split()[0]  # "PID START NETNS"
            self.assertEqual(os.readlink(f"/proc/{pid}/ns/net"), here, f"{kind}'s pid {pid} isn't in here")

    def test_running_devices_dont_hold_the_lifecycle_lock(self):
        """start holds a lock while it works; the devices it leaves running mustn't keep it,
        or the next start or stop would wait for them."""
        import fcntl
        state_dir = os.environ.get("BEAM_EMULATOR_DIR")
        if not state_dir or not os.path.exists(os.path.join(state_dir, "lock")):
            self.skipTest("no tv-emulator lock file")
        with open(os.path.join(state_dir, "lock"), "a") as f:
            fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)  # BlockingIOError if a device holds it
            fcntl.flock(f, fcntl.LOCK_UN)

    # ----- discovery and setup -----

    def test_it_answers_a_search_from_its_own_address(self):
        # As a TV on a network does: Beam takes an answer as being from who sent it. (The
        # renderer now and then leaves a request unanswered, so it's asked a few times.)
        request = (b'M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: "ssdp:discover"\r\nMX: 1\r\n'
                   b"ST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n\r\n")
        for to in (lr.DLNA, "239.255.255.250"):
            with self.subTest(to=to), socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
                s.bind((lr.COMPUTER, 0))
                s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(lr.COMPUTER))
                s.settimeout(1)
                senders = set()
                for _ in range(5):
                    s.sendto(request, (to, 1900))
                    try:
                        while True:
                            data, (sender, _) = s.recvfrom(4096)
                            if f"http://{lr.DLNA}:".encode() in data:
                                senders.add(sender)
                    except TimeoutError:
                        if senders:
                            break
                self.assertEqual(senders, {lr.DLNA})

    def test_discover_finds_the_renderer(self):
        import json
        p = self.home.beam("discover", "--json", check=True)
        found = {d["ip"]: d for d in json.loads(p.stdout)}
        self.assertIn(lr.DLNA, found, p.stdout)
        self.assertEqual(found[lr.DLNA]["kind"], "dlna")
        self.assertEqual(found[lr.DLNA]["name"], "Beam Test Renderer")
        self.assertTrue(found[lr.DLNA]["can_cast"])
        self.assertFalse(found[lr.DLNA]["can_control"])

    def test_setup_saves_it_for_casting(self):
        home = lr.Home()
        try:
            p = home.beam("setup", lr.DLNA, check=True)
            self.assertIn("casting only", p.stdout)
            self.assertIn(f"BEAM_TV_dlna='dlna {lr.DLNA}'", (home.config / "beam" / "config").read_text())
        finally:
            home.cleanup()

    # ----- the dlna tool -----

    def test_state_volume_and_mute(self):
        self.assertIn(self.home.run("dlna", "state", lr.DLNA, check=True).stdout.strip(),
                      ("STOPPED", "NO_MEDIA_PRESENT"))
        self.home.run("dlna", "volume", lr.DLNA, "37", check=True)
        self.assertEqual(self.home.run("dlna", "volume", lr.DLNA, check=True).stdout.strip(), "37")
        self.home.run("dlna", "mute", lr.DLNA, "on", check=True)
        self.assertTrue(self.renderer_mute())
        self.home.run("dlna", "mute", lr.DLNA, "off", check=True)
        self.assertFalse(self.renderer_mute())

    def test_dlna_cast_plays_seeks_and_stops(self):
        p = subprocess.Popen(["dlna", "cast", lr.DLNA, str(self.long)], stdout=subprocess.PIPE,
                             stderr=subprocess.STDOUT, text=True, env=self.home.env, cwd=self.home.dir)
        try:
            lines = lr.Lines(p.stdout)
            lines.until(lambda line: line.startswith("position ") and int(line.split()[1]) >= 2, 30)
            out = "".join(lines.seen)
            self.assertIn("playing on the TV.", out)
            self.assertRegex(out, r"position \d+ 40 PLAYING")
            self.assertEqual(self.renderer_state(), "PLAYING")
            self.assertIn("long%20clip.mp4", self.renderer_uri())  # the name, quoted for the URL

            self.home.run("dlna", "seek", lr.DLNA, "0:00:25", check=True)
            lr.wait_for(lambda: self.renderer_position() >= 25, what="the renderer to be past 0:25")
        finally:
            p.send_signal(signal.SIGINT)
            try:
                p.wait(timeout=20)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()
        lines.until(lambda line: line.startswith("stopped."), 5)
        self.assertIn("stopped.", "".join(lines.seen))
        lr.wait_for(lambda: self.renderer_state() == "STOPPED", what="the renderer to stop")

    def test_dlna_cast_ends_with_the_video(self):
        p = self.home.run("dlna", "cast", lr.DLNA, self.short, timeout=60)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn("playing on the TV.", p.stdout)
        self.assertIn("finished.", p.stdout)

    # ----- beam, with the renderer set up as a casting-only TV -----

    def test_beam_status_volume_and_mute(self):
        home = lr.Home()
        try:
            home.add_tv("box", "dlna", lr.DLNA)
            home.beam("vol", "21", check=True)
            st = home.beam("status", check=True).stdout
            self.assertIn("power:   Active", st)
            self.assertIn("volume:  21", st)
            home.beam("mute", check=True)
            self.assertTrue(self.renderer_mute())
            home.beam("unmute", check=True)
            self.assertFalse(self.renderer_mute())
            import json
            tv = json.loads(home.beam("status", "--json", check=True).stdout)["tv"]
            self.assertEqual((tv["backend"], tv["reachable"], tv["volume"]), ("dlna", True, 21))
            refused = home.beam("tv", "apps")
            self.assertNotEqual(refused.returncode, 0)
            self.assertIn("casting only", refused.stderr)
        finally:
            home.cleanup()

    def test_cast_queue_pause_seek_next_stop(self):
        import json
        home = lr.Home()
        try:
            home.add_tv("box", "dlna", lr.DLNA)

            def status():
                return json.loads(home.beam("cast", "status", "--json", check=True).stdout)

            home.beam("cast", self.long, self.short, check=True)
            lr.wait_for(lambda: status()["state"] == "playing", timeout=45, what="the cast to play")
            self.assertEqual(self.renderer_state(), "PLAYING")
            self.assertEqual([q["title"] for q in status()["queue"]], ["long clip.mp4", "short.mp4"])

            home.beam("cast", "pause", check=True)
            lr.wait_for(lambda: self.renderer_state() == "PAUSED_PLAYBACK", what="the renderer to pause")
            lr.wait_for(lambda: status()["state"] == "paused", what="cast to see the pause")
            home.beam("cast", "resume", check=True)
            lr.wait_for(lambda: self.renderer_state() == "PLAYING", what="the renderer to play again")

            home.beam("seek", "30", check=True)
            lr.wait_for(lambda: self.renderer_position() >= 30, what="the renderer to be past 0:30")
            lr.wait_for(lambda: status()["position"] >= 30, what="cast to follow the position")

            home.beam("cast", "next", check=True)
            lr.wait_for(lambda: status()["index"] == 1 and status()["state"] == "playing", timeout=45,
                        what="the second video to play")
            self.assertIn("/file/", self.renderer_uri())

            # The second video runs to its end, and the queue with it
            lr.wait_for(lambda: status()["state"] == "idle", timeout=45, what="the queue to finish")
            self.assertEqual(status()["message"], "Finished")

            home.beam("cast", "restart", check=True)
            lr.wait_for(lambda: self.renderer_state() == "PLAYING", timeout=45, what="the restart")
            home.beam("cast", "stop", check=True)
            lr.wait_for(lambda: self.renderer_state() in ("STOPPED", "NO_MEDIA_PRESENT"), what="the stop")
        finally:
            home.cleanup()


if __name__ == "__main__":
    unittest.main()
