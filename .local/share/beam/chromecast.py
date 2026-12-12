#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["pychromecast>=14,<15"]
# ///
"""chromecast.py — talk to a Google Cast device: a Chromecast, a Google TV or Android TV with
Chromecast built-in, a Nest display. Used by `cast` (the queue's player) and `beam` (kind chromecast).

  chromecast.py status <host> [--json]  the device's name, the app on it, its volume
  chromecast.py volume <host> [N|up|down]
  chromecast.py mute <host> on|off
  chromecast.py play|pause|stop <host>  control what's playing on it (from any app)
  chromecast.py youtube <host> <url|id> play a video in its YouTube app (--stdin: the link on stdin)
  chromecast.py pipe <host>             one connection driven by JSON lines on stdin (for cast):
      {"id": 1, "cmd": "load", "url": ..., "mime": ..., "title": ..., "subs": <vtt url>, "start": secs}
      {"id": 2, "cmd": "status"}  -> {"id": 2, "ok": true, "state": "PLAYING", "position": ..., ...}
      play · pause · stop · seek {"t": secs} · volume {"level": 0-100} · mute {"on": bool} · youtube {"video": id}
    It prints {"ready": true, "name": ...} once connected, one reply line per command, and exits
    when stdin closes.

Media is sent to the Default Media Receiver (CC1AD845), which plays MP4 (H.264, AAC), WebM and
HLS; `cast` converts anything else. A uv script: uv fetches pychromecast the first time it runs.
"""
import json
import logging
import os
import sys
import threading
import time

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.realpath(__file__)))
import tvcommon  # noqa: E402 - beside this file

MEDIA_RECEIVER = "CC1AD845"  # Google's Default Media Receiver
YOUTUBE_APP = "233637DE"
IDLE_APPS = {None, "", "E8C28D3C"}  # nothing, or the backdrop
PORT = 8009
# Replies that mean the device didn't do it (the media namespace's error messages)
REFUSALS = {"LOAD_FAILED", "LOAD_CANCELLED", "INVALID_REQUEST", "INVALID_PLAYER_STATE"}
DEVICE_INFO_TIMEOUT = 4
CONNECT_TIMEOUT = 10
REQUEST_TIMEOUT = 15
# The Cast player's states, as the DLNA ones `cast` already follows
STATES = {"PLAYING": "PLAYING", "PAUSED": "PAUSED_PLAYBACK", "BUFFERING": "TRANSITIONING", "IDLE": "STOPPED"}

_pychromecast = None  # the module, imported on first use (tests put a fake here)


def youtube_controller(timeout):
    from pychromecast.controllers.youtube import YouTubeController  # noqa: PLC0415

    return YouTubeController(timeout=timeout)


class CastError(Exception):
    """Something the device didn't do; the message says what, for the person casting."""


def pychromecast():
    global _pychromecast
    if _pychromecast is None:
        import pychromecast as module  # noqa: PLC0415 - only when a device is used
        _pychromecast = module
    return _pychromecast


def connect(host, timeout=CONNECT_TIMEOUT):
    """A connected Chromecast object for the device at `host`; CastError when it doesn't answer."""
    pc = pychromecast()
    if not os.environ.get("CAST_DEBUG"):  # its warnings would land in `beam tv status`; we say what failed
        logging.getLogger("pychromecast").setLevel(logging.CRITICAL)
    model, name = device_info(pc, host)
    try:
        cc = pc.get_chromecast_from_host((host, PORT, None, model, name), tries=1, retry_wait=1, timeout=timeout)
        with _quiet():  # starts its connection; waited for below
            cc.wait(timeout=0.2)
        end = time.monotonic() + timeout
        # Until the device's first status, or its connection gives up (refused: at once)
        while not cc.status_event.is_set() and cc.socket_client.is_alive() and time.monotonic() < end:
            cc.status_event.wait(0.2)
    except Exception as e:  # noqa: BLE001 - pychromecast raises many kinds; all mean "not reachable"
        raise CastError(f"can't reach the Cast device at {host} ({e or type(e).__name__})") from None
    if not cc.status_event.is_set() or not cc.socket_client.is_connected or cc.status is None:
        with _quiet():
            cc.disconnect(timeout=2)
        raise CastError(f"can't reach the Cast device at {host}")
    return cc


def device_info(pc, host):
    """(model, name) from the device's own description, or (None, None): pychromecast takes them
    from discovery, which a connection by address skips, and doesn't ask for them itself."""
    try:
        info = pc.dial.get_device_info(host, timeout=DEVICE_INFO_TIMEOUT)
    except Exception:  # noqa: BLE001 - only for showing, and for what the device can play
        info = None
    model = getattr(info, "model_name", None)
    return (None if model == "Unknown model name" else model), getattr(info, "friendly_name", None)


class _quiet:
    """Ignore errors on the way out (disconnecting from a device that's gone)."""

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return True


def _wait(send, what, timeout=None):
    """Run send(callback) and wait for the device's answer; CastError when it refuses or is silent."""
    timeout = timeout or REQUEST_TIMEOUT
    done, result = threading.Event(), {}

    def callback(ok, response=None):
        result["ok"], result["response"] = ok, response
        done.set()

    try:
        send(callback)
    except Exception as e:  # noqa: BLE001 - not connected (reconnecting), the controller gone, ...
        raise CastError(f"the Cast device didn't take {what} ({e or type(e).__name__})") from None
    if not done.wait(timeout):
        raise CastError(f"the Cast device didn't answer {what} in {timeout}s")
    resp = result.get("response") or {}
    # pychromecast answers True for any reply to the request, a LOAD_FAILED one too
    if not result["ok"] or (isinstance(resp, dict) and resp.get("type") in REFUSALS):
        reason = (resp.get("reason") or resp.get("type") or "refused") if isinstance(resp, dict) else "refused"
        raise CastError(f"the Cast device refused {what} ({reason})")
    return resp


class Session:
    """One device, for the life of a pipe (or a single command). Every method returns a dict
    for the reply and raises CastError when the device doesn't do it."""

    def __init__(self, cc):
        self.cc = cc
        self.mc = cc.media_controller
        self.expected = None   # what we loaded: another sender's media isn't ours to follow
        self.app = None        # the app we started (the receiver, or YouTube)
        self.last_refresh = 0.0
        self.yt = None         # the YouTube app's controller, registered once

    # ----- state -----

    def status(self):
        cc, mc = self.cc, self.mc
        connected = bool(cc.socket_client.is_connected)
        st = cc.status
        out = {"connected": connected, "app": getattr(st, "display_name", None) or "",
               "app_id": getattr(st, "app_id", None) or "",
               "volume": round((getattr(st, "volume_level", None) or 0) * 100),
               "muted": bool(getattr(st, "volume_muted", False)),
               "name": getattr(cc.cast_info, "friendly_name", None) or ""}
        if not connected:
            return out | {"state": "?", "position": 0, "duration": 0, "idle_reason": None}
        now = time.monotonic()
        if now - self.last_refresh > 5:  # the device pushes changes; ask now and then all the same
            self.last_refresh = now
            with _quiet():
                mc.update_status()
        ms = mc.status
        player = getattr(ms, "player_state", "UNKNOWN") or "UNKNOWN"
        state = STATES.get(player)
        app_id = out["app_id"]
        if state is None:  # no media session (yet)
            ours = self.app is not None and app_id == self.app
            state = "TRANSITIONING" if ours else "STOPPED"
        foreign = False
        if self.app and app_id and app_id != self.app:
            state, foreign = "STOPPED", True  # another app took over the device
        elif self.expected and ms.content_id and ms.content_id != self.expected:
            state, foreign = "STOPPED", True  # another sender cast something else
        pos = ms.adjusted_current_time if state == "PLAYING" else ms.current_time
        # Why it stopped, only for what we loaded: someone else's video finishing isn't ours finishing
        # (pychromecast keeps the content id when an idle update leaves it out, so ours stays ours)
        return out | {"state": state, "position": round(pos or 0, 1), "duration": round(ms.duration or 0, 1),
                      "idle_reason": ms.idle_reason if state == "STOPPED" and not foreign else None,
                      "content": ms.content_id or "",
                      # another app (not the backdrop) took over: not our video ending
                      "other_app": foreign and app_id not in IDLE_APPS}

    # ----- playing -----

    def load(self, url, mime, title="", subs=None, start=0, live=False):
        """Play `url` on the Default Media Receiver, with WebVTT subtitles at `subs`."""
        if not isinstance(url, str) or not url.startswith("http://"):
            raise CastError("only http:// links from this machine are sent")
        if self.cc.app_id != MEDIA_RECEIVER:
            try:
                self.cc.start_app(MEDIA_RECEIVER, timeout=REQUEST_TIMEOUT)
            except Exception as e:  # noqa: BLE001
                raise CastError(f"the Cast device didn't open its media player ({e or type(e).__name__})") from None
        self.app, self.expected = MEDIA_RECEIVER, url
        if self.yt is not None:  # the YouTube app is gone now: the next YouTube link starts it again
            with _quiet():
                self.cc.unregister_handler(self.yt)
            self.yt = None
        kw = {"title": title or None, "stream_type": "LIVE" if live else "BUFFERED", "autoplay": True}
        if start:
            kw["current_time"] = float(start)
        if subs:
            kw.update(subtitles=subs, subtitles_lang="en", subtitles_mime="text/vtt", subtitle_id=1)
        _wait(lambda cb: self.mc.play_media(url, mime, callback_function=cb, **kw), "the video")
        return {}

    def youtube(self, video):
        """Play a YouTube video in the device's own YouTube app."""
        try:
            if self.yt is None:  # one per connection: each registered one would follow the app
                self.yt = youtube_controller(REQUEST_TIMEOUT)
                self.cc.register_handler(self.yt)
            self.yt.play_video(video)
        except Exception as e:  # noqa: BLE001 - the YouTube app's own protocol changes now and then
            raise CastError(f"the YouTube app didn't take the video ({e or type(e).__name__})") from None
        self.app, self.expected = YOUTUBE_APP, None
        return {}

    def _refresh_session(self):
        """Ask for the media status when there's no session yet: connecting waits for the device's
        status, not its media's, so a session that's playing may not be known yet."""
        if self.mc.status is None or self.mc.status.media_session_id is None:
            with _quiet():
                self.mc.update_status()
                self.mc.block_until_active(timeout=3)

    def _media(self, what, call):
        self._refresh_session()
        try:
            call()
        except Exception as e:  # noqa: BLE001 - a RequestTimeout or a lost session
            raise CastError(f"the Cast device didn't {what} ({e or type(e).__name__})") from None
        return {}

    def play(self):
        return self._media("play", lambda: self.mc.play(timeout=REQUEST_TIMEOUT))

    def pause(self):
        return self._media("pause", lambda: self.mc.pause(timeout=REQUEST_TIMEOUT))

    def stop(self):
        self._refresh_session()
        if self.mc.status is None or self.mc.status.media_session_id is None:
            return {}  # nothing to stop, now that we've asked
        return self._media("stop", lambda: self.mc.stop(timeout=REQUEST_TIMEOUT))

    def seek(self, t):
        return self._media("seek", lambda: self.mc.seek(max(0.0, float(t)), timeout=REQUEST_TIMEOUT))

    def volume(self, level=None):
        if level is not None:
            try:
                self.cc.set_volume(max(0, min(100, int(level))) / 100, timeout=REQUEST_TIMEOUT)
            except Exception as e:  # noqa: BLE001
                raise CastError(f"the Cast device didn't change its volume ({e or type(e).__name__})") from None
        st = self.cc.status
        return {"volume": round((st.volume_level or 0) * 100), "muted": bool(st.volume_muted)}

    def mute(self, on):
        try:
            self.cc.set_volume_muted(bool(on), timeout=REQUEST_TIMEOUT)
        except Exception as e:  # noqa: BLE001
            raise CastError(f"the Cast device didn't {'mute' if on else 'unmute'} ({e or type(e).__name__})") from None
        return {}


def handle(session, req):
    """One pipe request -> its reply."""
    cmd = req.get("cmd")
    try:
        if cmd == "status":
            out = session.status()
        elif cmd == "load":
            out = session.load(req["url"], req.get("mime") or "video/mp4", req.get("title") or "", req.get("subs"),
                               req.get("start") or 0, bool(req.get("live")))
        elif cmd == "youtube":
            out = session.youtube(str(req["video"]))
        elif cmd in ("play", "pause", "stop"):
            out = getattr(session, cmd)()
        elif cmd == "seek":
            out = session.seek(req["t"])
        elif cmd == "volume":
            out = session.volume(req.get("level"))
        elif cmd == "mute":
            out = session.mute(req.get("on", True))
        else:
            raise CastError(f"unknown command {cmd!r}")
    except (KeyError, TypeError, ValueError) as e:
        out = {"error": f"bad request ({e})"}
    except CastError as e:
        out = {"error": str(e)}
    except Exception as e:  # noqa: BLE001 - pychromecast's own errors: answered, so the pipe lives on
        out = {"error": f"the Cast device didn't {cmd} ({e or type(e).__name__})"}
    return {"id": req.get("id"), **({"ok": True} | out if "error" not in out else out)}


def pipe(host, stdin=None, stdout=None, connect_fn=None):
    stdin, stdout = stdin or sys.stdin, stdout or sys.stdout

    def say(obj):
        stdout.write(json.dumps(obj) + "\n")
        stdout.flush()

    try:
        cc = (connect_fn or connect)(host)
    except CastError as e:
        say({"ready": False, "error": str(e)})
        return 1
    session = Session(cc)
    say({"ready": True, "name": getattr(cc.cast_info, "friendly_name", None) or "",
         "model": getattr(cc.cast_info, "model_name", None) or ""})
    try:
        for line in stdin:
            if not line.strip():
                continue
            try:
                req = json.loads(line)
                if not isinstance(req, dict):
                    raise ValueError
            except ValueError:
                say({"error": "bad request"})
                continue
            say(handle(session, req))
    except (BrokenPipeError, KeyboardInterrupt):
        pass
    finally:
        with _quiet():
            cc.disconnect(timeout=2)
    return 0


def one(host, fn, connect_fn=None):
    """Connect, run fn(session) and disconnect, for the single commands."""
    cc = (connect_fn or connect)(host)
    try:
        return fn(Session(cc))
    finally:
        with _quiet():
            cc.disconnect(timeout=2)


def main(argv=None, connect_fn=None):
    a = sys.argv[1:] if argv is None else argv
    if not a or a[0] in ("-h", "--help", "help") or len(a) < 2:
        print(__doc__.strip())
        return 0 if a[:1] in (["-h"], ["--help"], ["help"]) else 2
    cmd, host, rest = a[0], a[1], a[2:]
    try:
        if cmd == "pipe" and not rest:
            return pipe(host, connect_fn=connect_fn)
        if cmd == "status" and rest in ([], ["--json"]):
            st = one(host, lambda s: s.status(), connect_fn)
            if rest:
                print(json.dumps(st))
            else:
                print("tv:     ", st["name"] or host)
                print("power:  ", "Active")
                print("app:    ", st["app"] or "idle")
                print("volume: ", f"{st['volume']}{' (muted)' if st['muted'] else ''}")
            return 0
        if cmd in ("volume", "vol") and len(rest) <= 1:
            want = rest[0] if rest else None

            def vol(s):
                if want in ("up", "down"):
                    return s.volume(s.volume()["volume"] + (5 if want == "up" else -5))
                if want is not None and not want.isdigit():
                    raise ValueError(want)
                return s.volume(want)
            try:
                print(one(host, vol, connect_fn)["volume"])
            except ValueError:
                print("chromecast: the volume is a number from 0 to 100, up or down", file=sys.stderr)
                return 2
            return 0
        if cmd == "mute" and rest in (["on"], ["off"]):
            one(host, lambda s: s.mute(rest[0] == "on"), connect_fn)
            return 0
        if cmd in ("play", "pause", "stop") and not rest:
            one(host, lambda s: getattr(s, cmd)(), connect_fn)
            return 0
        if cmd == "youtube" and len(rest) == 1:
            try:  # --stdin: the link on stdin, never in this command line (see tvcommon)
                video = tvcommon.parse_youtube_id(
                    tvcommon.arg_or_stdin(rest, "usage: chromecast.py youtube <host> <url|id|--stdin>"))
            except ValueError as e:
                print(f"chromecast: {e}", file=sys.stderr)
                return 2
            one(host, lambda s: s.youtube(video), connect_fn)
            return 0
    except CastError as e:
        print(f"chromecast: {e}", file=sys.stderr)
        return 1
    print(__doc__.strip(), file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(tvcommon.run_logged("chromecast", main))
