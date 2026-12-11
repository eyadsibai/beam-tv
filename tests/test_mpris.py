"""The MPRIS bridge's decisions (what to show, when to be on the bus). No D-Bus needed."""
import asyncio
import contextlib
import io
import os
import pathlib
import signal
import sys
import tempfile
import time
import unittest
from unittest import mock

sys.dont_write_bytecode = True
# Never read or migrate the real settings
_SANDBOX = tempfile.mkdtemp(prefix="beam-tests-")
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / ".local" / "share" / "beam"))

import mpris  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

TV_NETFLIX = {"reachable": True, "on": True, "app": "netflix", "name": "Living room", "volume": 20, "muted": False}


def casting(state="playing", **kw):
    cs = {"state": state, "index": 0, "title": "Movie", "src": "/v/My Movie.mkv", "position": 60, "duration": 5400,
          "queue": [{"src": "/v/My Movie.mkv"}, {"src": "/v/Next.mkv"}]}
    cs.update(kw)
    return cs


class ParseTvStatus(unittest.TestCase):
    def test_lg_on(self):
        tv = mpris.parse_tv_status("power:   Active\napp:     netflix\nvolume:  12 (muted)\n", 0)
        self.assertEqual(tv, {"reachable": True, "on": True, "app": "netflix", "name": "", "volume": 12, "muted": True})

    def test_quick_start_standby_answers_but_is_off(self):
        for power in ("Active Standby", "Suspend", "Power Off"):
            self.assertFalse(mpris.parse_tv_status(f"power: {power}\napp: ?\n", 0)["on"], power)

    def test_screen_off_is_on(self):
        # The panel is dark but the sound plays (#131)
        self.assertTrue(mpris.parse_tv_status("power: Screen Off\napp: netflix\n", 0)["on"])

    def test_unreachable(self):
        tv = mpris.parse_tv_status("", 1)
        self.assertFalse(tv["reachable"])
        self.assertFalse(tv["on"])
        self.assertIsNone(tv["volume"])

    def test_samsung_has_no_app(self):
        tv = mpris.parse_tv_status("tv:      Samsung Q80 QE55\npower:   on\nvolume:  8\n", 0)
        self.assertTrue(tv["on"])
        self.assertEqual(tv["name"], "Samsung Q80 QE55")
        self.assertEqual(tv["app"], "")


class Apps(unittest.TestCase):
    def test_pretty_names(self):
        self.assertEqual(mpris.pretty_app("youtube.leanback.v4"), "YouTube")
        self.assertEqual(mpris.pretty_app("com.webos.app.hdmi2"), "HDMI 2")
        self.assertEqual(mpris.pretty_app("com.example.coolStream"), "CoolStream")
        self.assertEqual(mpris.pretty_app("?"), "")

    def test_media_apps(self):
        self.assertTrue(mpris.is_media_app("netflix"))
        self.assertTrue(mpris.is_media_app(""))  # Samsung: unknown, the TV is on
        for app in ("com.webos.app.home", "com.webos.app.hdmi1", "com.limelight.webos", "com.webos.app.externalinput.av1"):
            self.assertFalse(mpris.is_media_app(app), app)


class Decide(unittest.TestCase):
    def test_nothing_to_control_means_off_the_bus(self):
        self.assertIsNone(mpris.decide({}, {}))
        self.assertIsNone(mpris.decide({"state": "idle"}, dict(TV_NETFLIX, on=False)))
        self.assertIsNone(mpris.decide({"state": "stopped"}, dict(TV_NETFLIX, app="com.limelight.webos")))

    def test_dlna_backend_is_cast_only(self):
        self.assertIsNone(mpris.decide({}, TV_NETFLIX, backend="dlna"))
        self.assertEqual(mpris.decide(casting(), {}, backend="dlna")["source"], "cast")

    def test_cast_wins_over_the_tv(self):
        view = mpris.decide(casting(), TV_NETFLIX)
        self.assertEqual(view["source"], "cast")
        self.assertEqual(view["status"], "Playing")
        self.assertEqual(view["title"], "Movie")
        self.assertEqual(view["artist"], "Living room")
        self.assertEqual(view["length"], 5400 * 1_000_000)
        self.assertEqual(view["position"], 60 * 1_000_000)
        self.assertEqual(view["url"], "file:///v/My%20Movie.mkv")
        self.assertTrue(view["can_seek"])
        self.assertTrue(view["can_next"])
        self.assertTrue(view["can_prev"])  # past 10s, previous restarts the video
        self.assertIsNone(view["volume"])

    def test_cast_states(self):
        self.assertEqual(mpris.decide(casting("paused"), {})["status"], "Paused")
        starting = mpris.decide(casting("starting", position=0, duration=0), {})
        self.assertEqual(starting["status"], "Playing")
        self.assertFalse(starting["can_seek"])
        last = mpris.decide(casting(index=1, src="https://example.com/x"), {})
        self.assertFalse(last["can_next"])
        self.assertEqual(last["url"], "https://example.com/x")
        self.assertEqual(last["track"], "/org/beam_tv/cast/1")

    def test_tv_view(self):
        view = mpris.decide({}, TV_NETFLIX, assumed="Paused")
        self.assertEqual(view["source"], "tv")
        self.assertEqual(view["status"], "Paused")
        self.assertEqual(view["title"], "Netflix")
        self.assertFalse(view["can_seek"])
        self.assertEqual(view["volume"], 0.2)

    def test_no_volume_with_sonos_or_unknown(self):
        self.assertIsNone(mpris.decide({}, TV_NETFLIX, sonos=True)["volume"])
        self.assertIsNone(mpris.decide({}, dict(TV_NETFLIX, volume=None))["volume"])

    def test_metadata(self):
        fields = {k: (sig, v) for k, sig, v in mpris.metadata_fields(mpris.decide(casting(), {}))}
        self.assertEqual(fields["mpris:length"], ("x", 5400 * 1_000_000))
        self.assertEqual(fields["xesam:artist"], ("as", ["TV"]))
        tv_fields = {k for k, _, _ in mpris.metadata_fields(mpris.decide({}, TV_NETFLIX))}
        self.assertNotIn("mpris:length", tv_fields)


class Commands(unittest.TestCase):
    def test_tv_play_pause_follows_what_it_assumes(self):
        self.assertEqual(mpris.tv_command("PlayPause", "Playing"), ("pause", "Paused"))
        self.assertEqual(mpris.tv_command("PlayPause", "Paused"), ("play", "Playing"))
        self.assertEqual(mpris.tv_command("Stop", "Playing"), ("stop", "Stopped"))
        self.assertEqual(mpris.tv_command("Next", "Paused"), ("ff", "Paused"))
        self.assertEqual(mpris.tv_command("Previous", "Playing"), ("rew", "Playing"))

    def test_cast(self):
        self.assertEqual(mpris.cast_command("PlayPause"), "toggle")
        self.assertEqual(mpris.cast_command("Play"), "resume")
        self.assertEqual(mpris.cast_command("Previous"), "prev")


class BackoffTest(unittest.TestCase):
    def test_doubles_to_the_cap_and_resets(self):
        b = mpris.Backoff(15, 120)
        self.assertEqual([b.next() for _ in range(6)], [15, 30, 60, 120, 120, 120])
        b.reset()
        self.assertEqual(b.next(), 15)


def quiet(coro):
    """Run a coroutine, returning (its result, what it logged)."""
    err = io.StringIO()
    with contextlib.redirect_stderr(err):
        return asyncio.run(coro), err.getvalue()


class Communicate(unittest.TestCase):
    """A `beam tv ...` that hangs is killed, not left to pile up."""

    async def start(self):
        return await asyncio.create_subprocess_exec(sys.executable, "-c", "import time; time.sleep(60)",
                                                    stdout=asyncio.subprocess.DEVNULL)

    def test_timeout_kills_the_child(self):
        async def go():
            p = await self.start()
            with self.assertRaises(TimeoutError):
                await mpris.communicate(p, 0.2)
            return p.returncode
        self.assertIsNotNone(asyncio.run(go()))  # reaped, so it has an exit status

    def test_cancelling_the_caller_kills_the_child(self):
        async def go():
            p = await self.start()
            t = asyncio.create_task(mpris.communicate(p, 30))
            await asyncio.sleep(0.2)
            t.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await t
            return p.returncode
        self.assertIsNotNone(asyncio.run(go()))

    def test_child_that_already_ended(self):
        async def go():
            p = await self.start()
            p.kill()
            await p.wait()
            p.kill = lambda: (_ for _ in ()).throw(ProcessLookupError())
            p.communicate = lambda: asyncio.sleep(1)
            with self.assertRaises(TimeoutError):
                await mpris.communicate(p, 0.05)
        asyncio.run(go())

    def test_timeout_kills_children_that_hold_the_pipe(self):
        """A shell whose child keeps stdout open: killing only the shell would never end the wait."""
        async def go():
            p = await mpris.start("sh", "-c", "sleep 60 & echo $!; wait", stdout=asyncio.subprocess.PIPE)
            pid = int((await p.stdout.readline()).decode())
            t0 = asyncio.get_running_loop().time()
            with self.assertRaises(TimeoutError):
                await mpris.communicate(p, 0.2)
            return pid, asyncio.get_running_loop().time() - t0
        pid, took = asyncio.run(go())
        self.assertLess(took, 5)
        with self.assertRaises(ProcessLookupError):
            for _ in range(50):  # the kill lands at once; give the reaper a moment
                os.kill(pid, 0)
                time.sleep(0.05)

    def test_timeout_gives_up_on_a_child_that_left_the_group(self):
        """A child in a session of its own can keep the pipe open: don't wait for it forever."""
        script = ("import os, subprocess, sys, time\n"
                  "c = subprocess.Popen(['sleep', '60'], start_new_session=True)\n"
                  "print(c.pid, flush=True)\n"
                  "time.sleep(60)\n")

        async def go():
            p = await mpris.start(sys.executable, "-c", script, stdout=asyncio.subprocess.PIPE)
            pid = int((await p.stdout.readline()).decode())
            t0 = asyncio.get_running_loop().time()
            try:
                with mock.patch.object(mpris, "REAP_WAIT", 0.3), self.assertRaises(TimeoutError):
                    await mpris.communicate(p, 0.2)
                return asyncio.get_running_loop().time() - t0
            finally:
                os.kill(pid, signal.SIGKILL)
        self.assertLess(asyncio.run(go()), 5)

    def test_quick_child(self):
        async def go():
            p = await asyncio.create_subprocess_exec(sys.executable, "-c", "print('hi')", stdout=asyncio.subprocess.PIPE)
            return (await mpris.communicate(p, 30))[0]
        self.assertEqual(asyncio.run(go()).strip(), b"hi")


class Supervise(unittest.TestCase):
    async def forever(self):
        await asyncio.Event().wait()

    def test_stop_is_a_clean_exit(self):
        async def go():
            stop = asyncio.Event()
            workers = [asyncio.create_task(self.forever())]
            asyncio.get_running_loop().call_later(0.05, stop.set)
            rc = await mpris.supervise(stop, workers)
            workers[0].cancel()
            return rc
        self.assertEqual(quiet(go())[0], 0)

    def test_bus_gone_is_a_clean_exit(self):
        async def go():
            workers = [asyncio.create_task(self.forever())]
            rc = await mpris.supervise(asyncio.Event(), workers, asyncio.create_task(asyncio.sleep(0.05)))
            workers[0].cancel()
            return rc
        self.assertEqual(quiet(go())[0], 0)

    def test_a_worker_that_dies_fails_the_bridge(self):
        async def crash():
            raise RuntimeError("boom")

        async def go():
            workers = [asyncio.create_task(self.forever()), asyncio.create_task(crash(), name="watch_tv")]
            rc = await mpris.supervise(asyncio.Event(), workers, asyncio.create_task(self.forever()))
            for t in workers:
                t.cancel()
            return rc
        rc, err = quiet(go())
        self.assertEqual(rc, 1)
        self.assertIn("watch_tv", err)
        self.assertIn("boom", err)

    def test_a_worker_that_returns_fails_the_bridge(self):
        async def go():
            return await mpris.supervise(asyncio.Event(), [asyncio.create_task(asyncio.sleep(0.01))])
        self.assertEqual(quiet(go())[0], 1)


class BusNameTest(unittest.TestCase):
    def setUp(self):
        self.now = 0.0
        self.free = False
        self.requests = self.releases = 0

    async def request(self):
        self.requests += 1
        return self.free

    async def release(self):
        self.releases += 1

    def name(self):
        return mpris.BusName(self.request, self.release, retry=(30, 600), clock=lambda: self.now)

    def test_owns_and_releases(self):
        self.free = True
        n = self.name()

        async def go():
            await n.want(True)
            await n.want(True)
            await n.want(False)
        quiet(go())
        self.assertEqual((self.requests, self.releases), (1, 1))

    def test_taken_name_is_logged_once_and_retried_with_backoff(self):
        n = self.name()

        async def updates(times):
            for _ in range(times):
                await n.want(True, "org.example")
        _, err = quiet(updates(20))
        self.assertEqual(self.requests, 1)  # not on every update
        self.assertEqual(err.count("org.example is taken"), 1)
        self.now = 31
        _, err = quiet(updates(5))
        self.assertEqual(self.requests, 2)
        self.assertEqual(err, "")  # said once already
        self.now = 31 + 59  # the next wait is 60s
        quiet(updates(1))
        self.assertEqual(self.requests, 2)
        self.free, self.now = True, 31 + 61
        quiet(updates(1))
        self.assertEqual(self.requests, 3)
        self.assertTrue(n.owned)
        self.assertIsNone(n.retry_at)

    def test_release_while_the_request_is_pending(self):
        self.free = True
        answer = None

        events = []

        async def slow_request():
            self.requests += 1
            await answer.wait()
            events.append("granted")
            return True

        async def release():
            self.releases += 1
            events.append("released")

        n = mpris.BusName(slow_request, release, retry=(30, 600), clock=lambda: self.now)

        async def go():
            nonlocal answer
            answer = asyncio.Event()
            first = asyncio.create_task(n.want(True))
            await asyncio.sleep(0)  # the request is out
            second = asyncio.create_task(n.want(False))
            await asyncio.sleep(0)
            answer.set()
            await asyncio.gather(first, second)
        quiet(go())
        self.assertEqual(events, ["granted", "released"])  # not released before it was ours
        self.assertFalse(n.owned)

    def test_a_request_that_raises_is_not_owned_and_backs_off(self):
        async def broken():
            self.requests += 1
            raise OSError("bus gone")

        n = mpris.BusName(broken, self.release, retry=(30, 600), clock=lambda: self.now)

        async def go(times):
            for _ in range(times):
                await n.want(True, "org.example")
        _, err = quiet(go(5))
        self.assertFalse(n.owned)
        self.assertEqual(self.requests, 1)
        self.assertIn("org.example couldn't be requested (bus gone)", err)
        self.now = 31
        self.free = True
        n.request = self.request
        quiet(go(1))
        self.assertTrue(n.owned)

    def test_a_taken_name_is_asked_for_again_without_another_update(self):
        """A paused cast sends nothing new: the retry can't wait for the next update."""
        slept = []

        async def sleep(delay):
            slept.append(delay)
            self.now += delay
            self.free = len(slept) >= 2  # free by the second retry

        n = mpris.BusName(self.request, self.release, retry=(30, 600), clock=lambda: self.now, sleep=sleep)

        async def go():
            await n.want(True, "org.example")
            for _ in range(10):
                await asyncio.sleep(0)
            return n.retry_task
        task, _ = quiet(go())
        self.assertEqual(slept, [30, 60])
        self.assertEqual(self.requests, 3)
        self.assertTrue(n.owned)
        self.assertIsNone(task)

    def test_close_cancels_the_pending_retry(self):
        n = self.name()

        async def go():
            await n.want(True, "org.example")
            t = n.retry_task
            n.close()
            await asyncio.sleep(0)
            return t
        t, _ = quiet(go())
        self.assertTrue(t.cancelled())
        self.assertIsNone(n.retry_task)
        self.assertEqual(self.requests, 1)

    def test_release_that_raises_is_logged(self):
        self.free = True

        async def broken():
            raise OSError("bus gone")

        n = mpris.BusName(self.request, broken, clock=lambda: self.now)

        async def go():
            await n.want(True)
            await n.want(False)
        _, err = quiet(go())
        self.assertFalse(n.owned)
        self.assertIn("couldn't release", err)


if __name__ == "__main__":
    unittest.main()
