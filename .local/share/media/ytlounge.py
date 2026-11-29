"""Driving the YouTube app on a TV the way a phone's cast button does: DIAL + YouTube's lounge API.

Imported by `lgtv`. Stdlib only.
"""
import json
import re
import socket
import threading
import time
import urllib.parse
import urllib.request
import uuid

from tvcommon import http


class YouTubeError(Exception):
    """The TV's YouTube app can't be reached or started."""


# The YouTube app ignores video ids passed at launch now, so play the way a
# phone's cast button does: DIAL (the TV's port 36866) starts the app and names
# its screen, and YouTube's lounge service tells that screen what to play.
DIAL_PORT = 36866
YT_ORIGIN = {"Origin": "https://www.youtube.com"}
LOUNGE = "https://www.youtube.com/api/lounge"
YOUTUBE_APP = "youtube.leanback.v4"


def dial_youtube(host):
    """The YouTube app's DIAL state ("running", "stopped", ...) and its lounge screen id."""
    xml = http(f"http://{host}:{DIAL_PORT}/apps/YouTube", headers=YT_ORIGIN, timeout=5)
    m = re.search(r"<screenId>([^<]+)</screenId>", xml)
    return re.search(r"<state>([^<]*)</state>", xml).group(1), m and m.group(1)


def youtube_screen(host):
    """Start the YouTube app if needed; return its lounge screen id."""
    try:
        st, screen = dial_youtube(host)
        if st != "running":
            http(f"http://{host}:{DIAL_PORT}/apps/YouTube", b"", headers=YT_ORIGIN, timeout=5)
            for _ in range(30):
                time.sleep(1)
                st, screen = dial_youtube(host)
                if st == "running" and screen:
                    break
            time.sleep(5)  # let the app reach YouTube before it's told what to play
    except (OSError, AttributeError) as e:
        raise YouTubeError(f"can't reach the TV's YouTube app over DIAL ({e}); is the TV on?") from e
    if not screen:
        raise YouTubeError("the TV's YouTube app didn't give a screen id")
    return screen


def lounge_events(lines):
    """The events in a lounge reply, as (number, name, data). A reply is pieces of
    "<length>\\n<json list>", a list spread over several lines; a piece is taken as
    whole once it parses, so it doesn't matter how the length counts non-ASCII text."""
    piece = None
    for line in lines:
        line = line.rstrip("\r\n")
        if piece is None:
            if line.isdigit():
                piece = []
            continue
        piece.append(line)
        if not line.endswith("]"):
            continue
        try:
            events = json.loads("\n".join(piece))
        except ValueError:
            continue
        piece = None
        for n, ev in events:
            yield n, ev[0], ev[1] if len(ev) > 1 else None


def lounge_bind(screen, capabilities, device=None):
    """Link to a YouTube screen as a remote control. Returns the parameters every
    request on the link carries, and the events it opens with."""
    tok = json.loads(http(f"{LOUNGE}/pairing/get_lounge_token_batch", {"screen_ids": screen}))
    q = {"device": "REMOTE_CONTROL", "id": device or str(uuid.uuid4()), "name": "lgtv", "app": "youtube-desktop",
         "mdx-version": "3", "loungeIdToken": tok["screens"][0]["loungeToken"], "VER": "8", "v": "2",
         "theme": "cl", "capabilities": capabilities, "ui": "", "TYPE": "", "CVER": "1", "zx": "x", "t": "1"}
    raw = http(f"{LOUNGE}/bc/bind?" + urllib.parse.urlencode({**q, "RID": "1"}), {"count": "0"})
    events = list(lounge_events(raw.splitlines()))
    ids = {name: data for _, name, data in events}
    q.update(SID=ids["c"], gsessionid=ids["S"])
    return q, events


def lounge_send(q, n, aid, command, **args):
    """Send a link's nth command (from 0); aid is the last event received on it."""
    http(f"{LOUNGE}/bc/bind?" + urllib.parse.urlencode({**q, "RID": str(n + 2), "AID": str(aid)}),
         {"count": "1", "ofs": str(n), "req0__sc": command, **{f"req0_{k}": v for k, v in args.items()}})


# ---------- what the YouTube app is playing ----------
# The TV doesn't say how far into a video an app is. YouTube's lounge does, to
# anything linked as a remote: the video, its length, and the position at each
# play, pause and seek. It takes seeks back, too.

YT_STATES = {"1": "playing", "2": "paused", "3": "buffering", "1081": "ad"}


def youtube_title(vid):
    """A video's title and channel, from YouTube's oEmbed; empty when it won't say."""
    try:
        d = json.loads(http("https://www.youtube.com/oembed?" + urllib.parse.urlencode(
            {"format": "json", "url": f"https://www.youtube.com/watch?v={vid}"}), timeout=8))
        return str(d.get("title") or "").strip(), str(d.get("author_name") or "").strip()
    except (OSError, ValueError, AttributeError):
        return "", ""


class YouTubeLink(threading.Thread):
    """A standing link to the TV's YouTube app that only watches and seeks. A thread,
    since the lounge's event stream is one long blocking read; each event goes to
    on_event(link, name, data).

    It claims no capabilities. A remote that says it handles autoplay ("atp", as the
    one playing a video does) takes autoplay over from the TV for as long as it's
    linked; to this one the TV reports autoplay as none of its business.
    """

    def __init__(self, host, on_event):
        super().__init__(daemon=True)
        self.host, self.on_event = host, on_event
        # One id per machine, so linking again replaces the last link instead of
        # leaving the TV with another remote.
        self.device = str(uuid.uuid5(uuid.NAMESPACE_DNS, socket.gethostname() + ".lgtv"))
        self.gone = False  # set to stop following
        self.q = None      # the link's request parameters, while there is one
        self.aid = 0       # the last event received
        self.sent = 0      # commands sent on this link
        self.lock = threading.Lock()

    def run(self):
        wait = 5
        while not self.gone:
            began = time.monotonic()
            try:
                self.follow()
            except (OSError, ValueError, KeyError, IndexError, AttributeError, TypeError):
                pass
            self.q = None
            # The app may still be starting, or YouTube dropped the link. Each new link
            # shows a notice on the TV, so one that keeps failing is retried ever less often.
            if time.monotonic() - began > 60:
                wait = 5
            time.sleep(wait)
            wait = min(wait * 2, 300)

    def follow(self):
        st, screen = dial_youtube(self.host)
        if st != "running" or not screen:
            return
        q, events = lounge_bind(screen, "", self.device)
        with self.lock:
            self.q, self.sent = q, 0

        def take(events):
            for n, name, data in events:
                self.aid = n
                if not self.gone:
                    self.on_event(self, name, data)

        take(events)
        while not self.gone:
            began = time.monotonic()
            url = f"{LOUNGE}/bc/bind?" + urllib.parse.urlencode(
                {**q, "RID": "rpc", "AID": str(self.aid), "CI": "0", "TYPE": "xmlhttp"})
            try:
                with urllib.request.urlopen(url, timeout=120) as r:
                    take(lounge_events(line.decode(errors="ignore") for line in r))
            except TimeoutError:
                continue  # nothing for two minutes (a paused video): listen again
            # YouTube ends a stream every so often, and the next picks up where it
            # stopped. One that ends at once means the link itself is gone.
            if time.monotonic() - began < 2:
                return

    def send(self, command, **args):
        """Send the app a command; False if there's no link or YouTube refused it."""
        with self.lock:  # one at a time: each command says which one of the link's it is
            if not self.q:
                return False
            try:
                lounge_send(self.q, self.sent, self.aid, command, **args)
            except OSError:
                return False
            self.sent += 1
            return True
