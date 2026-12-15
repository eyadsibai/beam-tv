"""End-to-end journeys through `beam`, on the LG simulator or a real LG TV (see e2e.py).

Each journey is what a user does at the terminal, start to finish, checked by what they'd
see: beam's output, and the TV (the simulator's state; on a real TV, what beam status says).
Every journey runs twice, with the Go beam beside beam (GoJourneys), and with BEAM_NO_CORE=1
(BashJourneys: the bash beam keeps each command, beam-core tv does the TV's part). Commands
the Go beam doesn't have take the same path both
times: casting goes through the Python `cast` and its in-process Python DLNA client either way,
so the Go DLNA client isn't reached here (tests/contract/test_dlna.py covers it). `beam screen`
isn't here: it changes this computer's desktop.
"""
import http.client
import http.server
import json
import os
import pathlib
import pty
import re
import select
import shutil
import struct
import subprocess
import sys
import threading
import time
import unittest
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import e2e  # noqa: E402
from e2e import REAL, NETNS, wait_for  # noqa: E402

EXT = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"   # the Send to TV extension's origin
YOUTUBE = "youtube.leanback.v4"
YOUTUBE_VIDEO = "jNQXAC9IVRw"   # "Me at the zoo": public, 19 seconds
BROWSER = "com.webos.app.browser"


def setUpModule():
    e2e.session()   # shared with test_speaker_journeys.py; ended (and a real TV put back) at exit


_video = None


def test_video():
    """A 6-second H.264/AAC MP4, made once with ffmpeg (the tests' own, nothing downloaded)."""
    global _video
    if _video:
        return _video
    if not (shutil.which("ffmpeg") and shutil.which("ffprobe")):
        e2e.lg.skip_or_fail("casting needs ffmpeg and ffprobe")
    inst, _ = e2e.session()
    d = inst.root / "Videos"
    d.mkdir(exist_ok=True)
    out = d / "beam-e2e-clip.mp4"
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=duration=6:size=320x240:rate=25",
                    "-f", "lavfi", "-i", "sine=frequency=440:duration=6", "-c:v", "libx264", "-pix_fmt", "yuv420p",
                    "-c:a", "aac", "-shortest", "-movflags", "+faststart", str(out)],
                   check=True, capture_output=True, timeout=120)
    _video = out
    return out


class Files(http.server.ThreadingHTTPServer):
    """The test's clip over HTTP on 127.0.0.1: a link to cast, without the internet."""

    def __init__(self, folder):
        handler = type("H", (http.server.SimpleHTTPRequestHandler,), {
            "log_message": lambda *a: None,
            "__init__": lambda self, *a, **kw: http.server.SimpleHTTPRequestHandler.__init__(
                self, *a, directory=str(folder), **kw)})
        super().__init__(("127.0.0.1", 0), handler)
        self.daemon_threads = True
        threading.Thread(target=self.serve_forever, daemon=True).start()

    def url(self, name):
        return f"http://127.0.0.1:{self.server_address[1]}/{name}"

    def stop(self):
        self.shutdown()
        self.server_close()


def png_size(path):
    data = pathlib.Path(path).read_bytes()
    if data[:8] != b"\x89PNG\r\n\x1a\n" or data[12:16] != b"IHDR":
        raise AssertionError(f"{path} isn't a PNG")
    return struct.unpack(">II", data[16:24])


class Journeys:
    impl = None

    @classmethod
    def setUpClass(cls):
        if not e2e.beam_core():   # the bash beam has it do an LG TV's part too
            if e2e.STRICT:
                raise AssertionError("the journeys need beam-core (Go, or BEAM_CORE=)")
            raise unittest.SkipTest("the journeys need beam-core: Go isn't installed (or set BEAM_CORE=)")
        cls.inst, cls.tv = e2e.session()

    def setUp(self):
        self.real = self.tv.real
        self.tv.write_config()
        if not self.real:
            self.tv.reset()
            self.sim = self.tv.sim
            shutil.rmtree(self.inst.state, ignore_errors=True)
        # Four cleanups, each run (and its error reported) whatever the others do; last added runs
        # first. So the tripwire's check is first here, to see what the others ran too
        self.inst.lgtv_log.unlink(missing_ok=True)
        self.addCleanup(self.inst.assert_no_lgtv)
        if self.real:
            self.addCleanup(self.tv.restore_some)
        self.addCleanup(self.tv.write_config)
        self.addCleanup(self.inst.run, "tv", "off", "--cancel", impl="bash")   # a sleep timer a failed test left

    # -- running beam --

    def beam(self, *args, **kw):
        kw.setdefault("impl", self.impl)
        return self.inst.run(*args, **kw)

    def ok(self, *args, **kw):
        p = self.beam(*args, **kw)
        self.assertEqual(p.returncode, 0, f"beam {' '.join(map(str, args))} ({self.impl}): "
                                          f"{p.stdout!r} {p.stderr!r}")
        return p

    def status(self):
        return self.inst.status(self.impl)

    def state(self):
        """The TV's power, volume, mute and app: the simulator's, or beam status's on a real TV."""
        return self.tv.state()

    def wait_state(self, what, timeout=20, **want):
        return wait_for(lambda: all(self.state().get(k) == v for k, v in want.items()) and self.state(),
                        timeout=timeout, what=what)

    def sim_only(self, why):
        if self.real:
            self.skipTest(f"not on a real TV: {why}")

    def real_only(self, why):
        if not self.real:
            self.skipTest(f"not on the simulator: {why}")

    # ---------- power ----------

    def turn_off_and_see_it_off(self):
        """beam off; then beam status, status --json and the bar's pipe say it's off. A TV
        with Quick Start+ still answers then, in standby: that's off too."""
        self.ok("off")
        self.wait_state("the TV to turn off", timeout=30, on=False)
        tv = self.status()
        self.assertFalse(tv["on"], tv)
        p = self.beam("status")
        self.assertEqual(p.returncode, 0, p.stderr)   # it exits 0 either way (the bar runs it)
        if not tv["reachable"]:
            self.assertIn("not reachable", p.stderr)
            self.assertIn("Is it on?", p.stderr)
            self.assertEqual(tv["volume"], None)
        else:
            self.assertRegex(tv["power"], e2e.STANDBY)
            self.assertIn(f"power:   {tv['power']}\n", p.stdout)
        # the bar's pipe says so first: {"power": "off"} at once when it doesn't answer (#117),
        # the standby state when it does
        pipe = self.inst.popen("tv", "pipe", impl=self.impl, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                               stderr=subprocess.DEVNULL, text=True)
        try:
            lines = e2e.lg.Lines(pipe.stdout)
            if not tv["reachable"]:
                first = lines.next(timeout=5)
                self.assertEqual(first and json.loads(first), {"power": "off"})
            else:
                power = wait_for(lambda: next((json.loads(line)["power"] for line in iter(lambda: lines.next(0.2), None)
                                               if "power" in json.loads(line)), None), timeout=15,
                                 what="the pipe's power line")
                self.assertRegex(power, e2e.STANDBY)
        finally:
            pipe.stdin.close()
            pipe.terminate()
            pipe.wait(10)
            pipe.stdout.close()

    def wake_and_see_it_on(self):
        p = self.ok("on")
        self.assertIn("wake packet sent", p.stdout)
        p = self.ok("wait-tv", "40", timeout=60)
        self.assertIn("waiting for the TV", p.stdout)
        self.wait_state("the TV to come on", timeout=40, on=True)
        tv = self.status()
        self.assertEqual((tv["reachable"], tv["on"], tv["power"]), (True, True, "Active"))
        p = self.ok("status")
        self.assertIn("power:   Active", p.stdout)

    def no_power_with_a_real_speaker(self):
        """With BEAM_E2E_SPEAKER, the TV is never turned off or woken: over HDMI-CEC that
        reaches a soundbar on its eARC too (its source, its music, its standby)."""
        if self.real and self.tv.speaker_name:
            self.skipTest("real-Sonos mode: turning the TV off and waking it would reach the soundbar over HDMI-CEC")

    def test_power_off_then_status_and_pipe_say_off(self):
        self.no_power_with_a_real_speaker()
        if self.real and not self.tv.info["mac"]:
            self.skipTest("the TV's MAC isn't saved, so it couldn't be woken again")
        self.turn_off_and_see_it_off()
        if self.real:
            self.wake_and_see_it_on()
        else:
            self.assertEqual(self.sim.state()["power"], "off")
            self.sim.set(power="on")   # Wake-on-LAN is its own journey (it needs the namespace)

    def test_power_off_with_quick_start_is_standby(self):
        self.sim_only("whether a real TV has Quick Start+ on is its own setting")
        self.sim.set(quick_start=True)
        self.turn_off_and_see_it_off()
        self.assertEqual(self.sim.state()["power"], "Active Standby")
        self.assertTrue(self.status()["reachable"])
        if NETNS:
            self.wake_and_see_it_on()
        else:
            self.sim.set(power="Active")

    def test_power_on_with_wake_on_lan(self):
        if not self.real and not NETNS:
            self.skipTest("Wake-on-LAN is a broadcast: on the simulator it runs only inside tests/e2e/run's "
                          "network namespace, where it can't reach a real network")
        self.no_power_with_a_real_speaker()
        if self.real and not self.tv.info["mac"]:
            self.skipTest("the TV's MAC isn't saved, so it can't be woken")
        self.turn_off_and_see_it_off()
        self.wake_and_see_it_on()

    # ---------- sound ----------

    def test_volume_up_down_set(self):
        self.inst.lgtv_log.unlink(missing_ok=True)
        v0 = self.state()["volume"]
        self.assertIsInstance(v0, int)
        base = min(max(v0, 2), 98)
        if base != v0:
            self.ok("vol", base)
        self.ok("vol", "up")
        self.wait_state("the volume to go up", volume=base + 1)
        self.ok("vol", "down")
        self.wait_state("the volume to go down", volume=base)
        self.ok("vol", base + 2)
        self.wait_state("the volume to be set", volume=base + 2)
        self.assertEqual(self.ok("vol").stdout.split()[:2], ["volume:", str(base + 2)])
        self.assertEqual(self.status()["volume"], base + 2)
        self.ok("vol", v0)
        self.wait_state("the volume to be back", volume=v0)
        # The Go beam did all of that itself; the bash beam had beam-core do the TV's part
        # (beam-core tv); the Python lgtv never ran
        self.assertEqual(self.inst.lgtv_runs(), [])
        if self.impl != "go":
            self.assertIn(f"tv vol {base + 2}", self.inst.core_runs())

    def test_mute_and_unmute(self):
        muted = self.state()["muted"]
        self.ok("mute")
        self.wait_state("mute", muted=True)
        self.assertIn("(muted)", self.ok("vol").stdout)
        self.assertTrue(self.status()["muted"])
        self.ok("unmute")
        self.wait_state("unmute", muted=False)
        self.assertNotIn("muted", self.ok("vol").stdout)
        if muted:
            self.ok("mute")

    # ---------- the sleep timer ----------

    def test_sleep_timer_set_and_cancel(self):
        if self.real:
            # Not set on a real TV: a run killed outright (SIGKILL) would leave it to fire
            p = self.ok("tv", "off", "--cancel")
            self.assertEqual(p.stdout, f"{e2e.TV_NAME} has no sleep timer\n")
            self.assertIsNone(self.status()["sleep_in"])
            return
        p = self.ok("tv", "off", "--in", "45m")
        self.assertRegex(p.stdout, rf"^{e2e.TV_NAME} turns off in 45 min")
        self.assertRegex(self.ok("status").stdout, r"\nsleep: +off in 4[45] min\n")
        self.assertIn(self.status()["sleep_in"], range(2600, 2701))
        p = self.ok("tv", "off", "--cancel")
        self.assertEqual(p.stdout, f"cancelled {e2e.TV_NAME}'s sleep timer\n")
        self.assertNotIn("sleep:", self.ok("status").stdout)
        self.assertIsNone(self.status()["sleep_in"])
        self.assertTrue(self.state()["on"])

    def test_sleep_timer_turns_the_tv_off(self):
        self.sim_only("this one lets the timer fire")
        self.ok("tv", "off", "--in", "2s")
        self.wait_state("the sleep timer to turn the TV off", timeout=30, on=False)
        wait_for(lambda: self.status()["sleep_in"] is None, what="the timer's record to go")
        self.sim.set(power="on")

    # ---------- inputs and apps ----------

    def test_inputs_list_switch_and_back(self):
        before = self.state()["app"]
        p = self.ok("tv", "input")
        inputs = re.findall(r"^(HDMI_\d)\b", p.stdout, re.M)
        self.assertTrue(inputs, p.stdout)
        if not self.real:
            self.assertEqual(inputs, ["HDMI_1", "HDMI_2", "HDMI_3", "HDMI_4"])
            self.assertIn("HDMI_3       HDMI 3   (nothing connected)", p.stdout)
        plugged = re.findall(r"^(HDMI_\d)\b(?!.*nothing connected).*$", p.stdout, re.M)
        others = [i for i in plugged + inputs if f"com.webos.app.{i.lower().replace('_', '')}" != before]
        target = others[0]
        n = target.split("_")[1]
        p = self.ok("tv", "input", n)
        self.assertTrue(p.stdout.startswith(f"switched to {target}"), p.stdout)
        self.wait_state(f"{target} on screen", app=f"com.webos.app.hdmi{n}")
        self.assertEqual(self.status()["app"], f"com.webos.app.hdmi{n}")
        # and back to what was on
        if before.startswith("com.webos.app.hdmi"):
            self.ok("tv", "input", before.removeprefix("com.webos.app.hdmi"))
        else:
            self.ok("tv", "app", before)
        self.wait_state("what was on before", app=before)

    def test_apps_list_open_and_close(self):
        before = self.state()["app"]
        p = self.ok("tv", "apps", "--json")
        apps = {a["id"]: a["name"] for a in json.loads(p.stdout)}
        if not self.real:
            self.assertIn(YOUTUBE, apps)
        elif BROWSER not in apps:
            self.skipTest("this TV has no Web Browser app (the built-in app these tests open and close)")
        elif before == BROWSER:
            # lgtv app wouldn't note what was on before it, so close couldn't go back anywhere
            self.skipTest("the TV's Web Browser is already on screen; open something else, then run this again")
        self.assertIn(apps[BROWSER], self.ok("tv", "apps").stdout)
        self.ok("apps")   # the favourites, and which this TV opens
        p = self.ok("tv", "app", BROWSER)
        self.assertEqual(p.stdout, f"launched {apps[BROWSER]}\n")
        self.wait_state("the browser on screen", app=BROWSER)
        self.assertEqual(self.status()["app"], BROWSER)
        if not self.real:
            self.assertEqual(self.sim.state()["launches"][-1]["id"], BROWSER)
        p = self.ok("tv", "close", BROWSER)
        self.assertTrue(p.stdout.startswith(f"closed {apps[BROWSER]}\n"), p.stdout)
        # lgtv app opened it over what was on: closing it goes back there
        self.wait_state("what was on before", app=before)

    # ---------- the remote ----------

    def test_key_presses(self):
        self.ok("tv", "key", "RIGHT", "LEFT", "UP", "DOWN")
        if not self.real:
            wait_for(lambda: self.sim.state()["keys"] == ["RIGHT", "LEFT", "UP", "DOWN"], what="the arrows")
        self.ok("tv", "key", "HOME")
        if not self.real:
            self.wait_state("the launcher", app=e2e.lg.HOME_APP)
        self.ok("tv", "key", "BACK")
        if not self.real:
            wait_for(lambda: self.sim.state()["keys"][-2:] == ["HOME", "BACK"], what="HOME and BACK")

    def test_remote_in_a_terminal(self):
        p = self.beam("tv", "remote", input="")
        self.assertEqual(p.returncode, 1)
        self.assertIn("remote needs a terminal", p.stderr)
        master, slave = pty.openpty()
        proc = self.inst.popen("tv", "remote", impl=self.impl, stdin=slave, stdout=slave, stderr=slave,
                               start_new_session=True)
        os.close(slave)
        out = bytearray()

        def read(secs):
            end = time.monotonic() + secs
            while time.monotonic() < end:
                r, _, _ = select.select([master], [], [], 0.1)
                if r:
                    try:
                        chunk = os.read(master, 4096)
                    except OSError:
                        return
                    if not chunk:
                        return
                    out.extend(chunk)

        try:
            wait_for(lambda: read(0.2) or b"remote keys" in out, timeout=30, what="the remote to start")
            sent = []
            for key, name in (("\x1b[C", "RIGHT"), ("\x1b[D", "LEFT"), ("\x1b[A", "UP"), ("\x1b[B", "DOWN")):
                os.write(master, key.encode())
                sent.append(name)
                if self.real:
                    read(0.6)
                else:   # one key at a time: keys that arrive together are read as one
                    wait_for(lambda: read(0.05) or self.sim.state()["keys"] == sent, what=f"{name} pressed")
            os.write(master, b"q")
            wait_for(lambda: read(0.05) or proc.poll() is not None, timeout=15, what="the remote to quit on q")
            self.assertEqual(proc.returncode, 0, out.decode(errors="replace"))
            self.assertIn(b"q quit", out)
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait(10)
            os.close(master)

    def test_type_into_a_text_field(self):
        self.sim_only("typing needs a text field open on the TV, which these tests won't go looking for")
        p = self.beam("tv", "type", "x")
        self.assertIn("warning", p.stderr)   # no keyboard open: it says so
        self.sim.set(keyboard=True, text="")
        self.ok("tv", "type", "hello e2e")
        wait_for(lambda: self.sim.state()["text"] == "hello e2e", what="the text on the TV")
        self.ok("tv", "type", "--enter", "!")
        wait_for(lambda: self.sim.state()["text"] == "hello e2e!" and self.sim.state()["keys"][-1:] == ["ENTER"],
                 what="the text and Enter")

    def test_notify(self):
        self.ok("tv", "notify", "beam e2e test")
        if not self.real:
            self.assertEqual(self.sim.state()["toasts"], ["beam e2e test"])

    def test_screenshot(self):
        path = self.inst.root / "shot.png"
        path.unlink(missing_ok=True)
        p = self.ok("tv", "shot", path)
        self.assertIn(str(path), p.stdout)
        w, h = png_size(path)
        if not self.real:
            self.assertEqual((w, h), (960, 540))
            self.assertEqual(self.sim.state()["shots"], 1)
        else:
            self.assertGreater(w * h, 0)
        # with no file named, it goes to the pictures folder
        p = self.ok("tv", "shot")
        saved = pathlib.Path(p.stdout.strip().splitlines()[-1])
        self.assertTrue(saved.is_relative_to(self.inst.pictures), saved)
        png_size(saved)

    # ---------- casting ----------

    def cast_needs(self):
        if not e2e.beam_core():
            e2e.lg.skip_or_fail("casting is beam-core's, and there's no Go here to build it")
        video = test_video()
        if self.real and not self.tv.cast_port_free:
            self.skipTest("port 8765 (the one beam firewall opens for casting) is taken, probably by your "
                          "own cast service: run beam cast quit, then these tests")
        self.addCleanup(self.inst.run, "cast", "quit", impl="bash", timeout=30)
        return video

    def cast_status(self):
        p = self.ok("cast", "status", "--json")
        return json.loads(p.stdout)

    def see_it_play_then_stop(self, title=None):
        wait_for(lambda: self.cast_status()["state"] == "playing", timeout=60, what="beam cast status: playing")
        if not self.real:
            d = wait_for(lambda: (s := self.sim.state()["dlna"])["state"] == "PLAYING" and s["fetches"] and s,
                         timeout=30, what="the TV to play it")
            self.assertTrue(set(d["fetches"]) <= {200, 206}, d)
            self.assertIn("SetAVTransportURI", d["actions"])
        if title:
            self.assertIn(title, self.cast_status()["title"])
        self.ok("cast", "stop")
        wait_for(lambda: self.cast_status()["state"] in ("stopped", "idle"), timeout=30, what="cast stopped")
        if not self.real:
            wait_for(lambda: self.sim.state()["dlna"]["state"] == "STOPPED", what="the TV to stop")

    def test_cast_a_file_and_stop(self):
        video = self.cast_needs()
        self.ok("cast", video, timeout=120)
        self.see_it_play_then_stop("beam-e2e-clip")
        self.assertEqual(self.cast_status()["queue"][0]["src"], str(video))

    def test_cast_a_link_and_stop(self):
        video = self.cast_needs()
        if not shutil.which("yt-dlp"):
            e2e.lg.skip_or_fail("casting a link needs yt-dlp")
        files = Files(video.parent)
        self.addCleanup(files.stop)
        self.ok("cast", files.url(video.name), timeout=120)
        self.see_it_play_then_stop()

    def test_youtube(self):
        self.real_only("beam tv youtube goes through DIAL and YouTube's own servers on the internet; "
                       "the simulator has neither, and these tests don't reach the internet")
        before = self.state()["app"]
        self.ok("tv", "youtube", YOUTUBE_VIDEO, timeout=120)
        self.wait_state("YouTube on screen", timeout=30, app=YOUTUBE)
        self.ok("tv", "close", "youtube")
        self.wait_state("what was on before", timeout=30, app=before)

    def test_close_youtube_a_phone_cast_to(self):
        self.sim_only("the phone's cast is the test sending DIAL's launch to the simulator")
        before = self.state()["app"]
        self.ok("tv", "app", "youtube")
        self.wait_state("YouTube on screen", app=YOUTUBE)
        # A phone's cast button launches it over DIAL: the TV won't let SSAP close it then (#147)
        req = urllib.request.Request(f"http://{self.sim.host}:36866/apps/YouTube", data=b"", method="POST")
        with e2e.lg.DIRECT.open(req, timeout=10) as r:
            self.assertEqual(r.status, 201)
        p = self.ok("tv", "close", "youtube")
        self.assertEqual(p.stdout, f"closed YouTube\nback to {'Live TV' if before == e2e.lg.LIVETV else before}\n")
        self.wait_state("what was on before", app=before)
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST", "DELETE"])

    # ---------- beam web ----------

    def start_web(self):
        port = e2e.harness.free_port()
        proc = self.inst.popen("web", "--host", "127.0.0.1", "--port", port, impl=self.impl,
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)

        def stop():
            proc.terminate()
            try:
                proc.wait(10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
            proc.stderr.close()
        self.addCleanup(stop)
        token = self.inst.state / "web-token"

        def up():
            if proc.poll() is not None:
                raise AssertionError("beam web exited: " + proc.stderr.read().decode(errors="replace"))
            try:
                r = self.req(port, "GET", "/icon.svg")[0]
                return token.exists() and r.status == 200
            except OSError:
                return False
        wait_for(up, timeout=30, what="beam web to answer")
        return port, token.read_text().strip()

    @staticmethod
    def req(port, method, path, body=None, headers=None):
        c = http.client.HTTPConnection("127.0.0.1", port, timeout=90)
        try:
            c.request(method, path, body=body, headers=headers or {})
            r = c.getresponse()
            data = r.read()
        finally:
            c.close()
        return r, (json.loads(data) if r.getheader("Content-Type") == "application/json" else data)

    def test_web_tvs_needs_the_token(self):
        port, token = self.start_web()
        r, _ = self.req(port, "GET", "/tvs", headers={"Origin": EXT})
        self.assertEqual(r.status, 403)
        r, j = self.req(port, "GET", "/tvs", headers={"Origin": EXT, "X-Beam-Token": token})
        self.assertEqual(r.status, 200)
        self.assertEqual(j["data"]["tvs"], [{"name": e2e.TV_NAME, "kind": "lg", "current": True}])
        r, j = self.req(port, "POST", "/cast", json.dumps({"url": "https://example.com/v.mp4"}),
                        {"Origin": EXT, "Content-Type": "application/json", "X-Beam-Token": "wrong-key-wrong-key-x"})
        self.assertEqual((r.status, j["ok"]), (403, False))

    def test_web_cast_with_the_token(self):
        video = self.cast_needs()
        if not shutil.which("yt-dlp"):
            e2e.lg.skip_or_fail("casting a link needs yt-dlp")
        files = Files(video.parent)
        self.addCleanup(files.stop)
        port, token = self.start_web()
        r, j = self.req(port, "POST", "/cast", json.dumps({"url": files.url(video.name)}),
                        {"Origin": EXT, "Content-Type": "application/json", "X-Beam-Token": token})
        self.assertEqual((r.status, j), (200, {"ok": True, "error": "", "data": {"tv": None, "mode": "now"}}))
        self.see_it_play_then_stop()

    # ---------- which TV ----------

    def test_device_first_t_beam_tv_and_use(self):
        if self.real:
            return self.one_tv_by_name()
        if not sys.platform.startswith("linux"):
            self.skipTest("a second simulator needs a second loopback address (Linux)")
        bed = self.tv.start_second()
        self.tv.write_config(f'BEAM_TV_bedroom="lg {bed.host}"\n')
        self.addCleanup(self.tv.write_config)
        self.inst.check_sandbox()
        if not (self.inst.keys / "bedroom.lg-client-key").exists():
            p = self.beam("-t", "bedroom", "tv", "pair", impl="bash")
            self.assertEqual(p.returncode, 0, p.stderr)

        def vols():
            return [self.sim.state()["volume"], bed.state()["volume"]]
        self.ok("bedroom", "vol", 20)
        self.assertEqual(vols(), [12, 20])
        self.ok("bed", "vol", 21)                          # the start of its name
        self.assertEqual(vols(), [12, 21])
        self.ok("-t", "bedroom", "vol", 22)
        self.assertEqual(vols(), [12, 22])
        self.ok("vol", 23, env={"BEAM_TV": "bedroom"})
        self.assertEqual(vols(), [12, 23])
        self.ok("bed", "mute")
        self.assertEqual([self.sim.state()["muted"], bed.state()["muted"]], [False, True])
        self.assertIn("volume:  23 (muted)", self.ok("bedroom", "status").stdout)
        self.assertEqual(self.ok("use", "bedroom").stdout, "commands now go to bedroom\n")
        self.ok("vol", 24)
        self.assertEqual(vols(), [12, 24])
        self.assertIn("* bedroom", self.ok("tvs").stdout.replace("*  ", "* "))
        self.assertEqual(self.ok("use", "living").stdout, "commands now go to living\n")
        self.ok("vol", 13)
        self.assertEqual(vols(), [13, 24])
        p = self.beam("-t", "kitchen", "vol")
        self.assertEqual(p.returncode, 2)
        self.assertIn("no TV called 'kitchen'", p.stderr)

    def one_tv_by_name(self):
        """On a real TV (one TV): its name first, the start of it, -t, BEAM_TV and beam use."""
        name = e2e.TV_NAME
        v0 = self.state()["volume"]
        base = min(max(v0, 2), 98)
        self.assertIn("power:", self.ok(name, "status").stdout)
        prefix = name[:-1] if len(name) > 1 and name[:-1] not in e2e.beam_commands() else name
        for args, env, v in (((prefix, "vol", base + 1), None, base + 1), (("-t", name, "vol", base - 1), None, base - 1),
                             (("vol", base + 2), {"BEAM_TV": name}, base + 2)):
            with self.subTest(args=args, env=env):
                self.ok(*args, env=env)
                self.wait_state(f"volume {v}", volume=v)
        self.assertEqual(self.ok("use", name).stdout, f"commands now go to {name}\n")
        self.ok("vol", v0)
        self.wait_state("volume back", volume=v0)

    # ---------- Developer Mode ----------

    def test_devmode_status_is_read_only(self):
        token = self.inst.keys / f"{e2e.TV_NAME}.lg-devmode-token"
        if not self.real:
            token.unlink(missing_ok=True)
            p = self.beam("devmode", "status")
            self.assertEqual(p.returncode, 1)
            self.assertIn("no Developer Mode token saved", p.stderr)
            # a token, which the simulator's stand-in for developer.lge.com knows
            token.write_text("e2eSessionToken0123\n")
            token.chmod(0o600)
            self.addCleanup(token.unlink, missing_ok=True)
            self.sim.set(devmode_token="e2eSessionToken0123")
        elif not token.exists():
            self.skipTest("no Developer Mode token saved for this TV")
        before = token.read_bytes()
        p = self.ok("devmode", "status", timeout=60)
        self.assertRegex(p.stdout, r"^Developer Mode session: .* remaining\n")
        self.assertEqual(token.read_bytes(), before)
        if not self.real:
            self.assertEqual(p.stdout, "Developer Mode session: 512:00:00 remaining\n")
            self.assertEqual(self.sim.state()["devmode"], {"checks": 1, "resets": 0})   # checked, not renewed


class RealTV(unittest.TestCase):
    def test_real_tv_mode(self):
        """Says, in every run, whether the journeys went to a real TV."""
        if not REAL:
            self.skipTest("real-TV mode is off: it runs only with BEAM_E2E_REAL=1 and BEAM_E2E_HOST=<the TV's "
                          "address> both set (never in CI); these runs used the simulator")
        inst, tv = e2e.session()
        self.assertEqual(tv.host, e2e.REAL_HOST)


class GoJourneys(Journeys, unittest.TestCase):
    """beam with beam-core beside it: the Go beam does what it has and hands the rest back."""
    impl = "go"


class BashJourneys(Journeys, unittest.TestCase):
    """beam with BEAM_NO_CORE=1: the bash beam and the Python tools alone."""
    impl = "bash"


if __name__ == "__main__":
    unittest.main()
