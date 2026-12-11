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
from http.client import HTTPException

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


# The webOS apps DIAL knows, by their DIAL name: what it launched, SSAP can't close (#147)
DIAL_APPS = {YOUTUBE_APP: "YouTube"}
DIAL_WAIT = 45  # seconds youtube_screen takes at most, all its DIAL requests included
REATTACH = 10   # seconds for a running app launched over DIAL again to name its screen
SETTLE = 5      # seconds a just-started app gets to reach YouTube before it's told what to play
_launched = {}  # host -> when this process last launched YouTube there over DIAL


def dial_url(host, name="YouTube"):
    return f"http://{host}:{DIAL_PORT}/apps/{name}"


def dial_youtube(host, timeout=5):
    """The YouTube app's DIAL state ("running", "stopped", ...) and its lounge screen id."""
    xml = http(dial_url(host), headers=YT_ORIGIN, timeout=timeout)
    m = re.search(r"<screenId>([^<]+)</screenId>", xml)
    return re.search(r"<state>([^<]*)</state>", xml).group(1), m and m.group(1)


def dial_stop(host, name="YouTube", timeout=5):
    """Stop an app over DIAL (DELETE its run link). Raises OSError (or an HTTPException,
    for a reply that isn't HTTP) if the TV won't."""
    req = urllib.request.Request(f"{dial_url(host, name)}/run", headers=YT_ORIGIN, method="DELETE")
    with urllib.request.urlopen(req, timeout=timeout) as r:
        r.read()


def youtube_screen(host, wait=DIAL_WAIT):
    """Start the YouTube app if needed; return its lounge screen id. Gives up after about
    `wait` seconds in all, the requests' own timeouts included.

    A YouTube started on the TV (its launcher, lgtv app) and then left in the background
    says "running" over DIAL without a screen id. Launched over DIAL again it re-attaches
    and names one; if it still doesn't within REATTACH seconds, it's stopped over DIAL and
    started afresh (#148). Only one that was running before: never one this process
    launched over DIAL moments ago, which may only be starting."""
    deadline = time.monotonic() + wait

    def left():
        return deadline - time.monotonic()

    def timeout():
        return max(0.5, min(5.0, left()))

    def launch():
        http(dial_url(host), b"", headers=YT_ORIGIN, timeout=timeout())
        _launched[host] = time.monotonic()

    def poll(until):
        """The screen id once the app runs with one; None at `until`."""
        while time.monotonic() < until:
            time.sleep(max(0.0, min(1.0, until - time.monotonic())))
            st, screen = dial_youtube(host, timeout())
            if st == "running" and screen:
                return screen
        return None

    try:
        st, screen = dial_youtube(host, timeout())
        if st != "running" or not screen:
            stoppable = st == "running" and time.monotonic() - _launched.get(host, float("-inf")) > DIAL_WAIT
            launch()
            screen = poll(min(deadline, time.monotonic() + REATTACH) if stoppable else deadline)
            if not screen and stoppable and left() > 0:
                try:
                    dial_stop(host, timeout=timeout())
                except (OSError, HTTPException) as e:   # the TV answers DIAL, but won't stop it
                    raise YouTubeError(f"couldn't stop the TV's YouTube app over DIAL to start it again ({e})") from e
                while left() > 0 and dial_youtube(host, timeout())[0] == "running":
                    time.sleep(max(0.0, min(1.0, left())))
                if left() > 0:
                    launch()
                    screen = poll(deadline)
            if screen:
                time.sleep(SETTLE)
    except (OSError, AttributeError, HTTPException) as e:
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


# ---------- playing a video, and seeing that it plays ----------
# Telling the app once isn't enough. Just after it starts, or while it asks
# "who's watching?", it takes the video into its queue and plays nothing; or it
# goes on with what it was playing. So say it again until the app itself reports
# this video playing.

RESEND = 10   # seconds without our video playing before saying it again
PLAYING = {"1", "1081"}  # playing, or an ad before it


def play_video(host, vid, wait=90, say=lambda msg: None, start=0, dial_wait=DIAL_WAIT):
    """Play vid on the TV's YouTube app, from `start` seconds in, and wait until the app says it plays.
    say(msg) hears what's taking long. Raises YouTubeError if it never does."""
    deadline = time.monotonic() + wait
    asked = False

    def slow():
        nonlocal asked
        if not asked:
            asked = True
            say("waiting for the TV's YouTube app; if it asks who's watching, pick an account")

    while time.monotonic() < deadline:
        screen = youtube_screen(host, dial_wait)
        try:
            if _play_on(screen, vid, deadline, slow, start):
                return
        except (OSError, KeyError, IndexError, ValueError, AttributeError, TypeError):
            pass
        time.sleep(2)  # the link ended (the app restarting after an account is picked, say): link again
    raise YouTubeError("the TV's YouTube app didn't start the video; if it asks who's watching, "
                       "pick an account and try again")


def _play_on(screen, vid, deadline, slow, start=0):
    """One link's worth of play_video: True once vid plays, False when the link ends."""
    q, events = lounge_bind(screen, "que,dsdtr,atp")
    sent, aid = 0, 0
    now = {"id": "", "state": ""}

    def playing():
        return now["id"] == vid and now["state"] in PLAYING

    def take(evs):
        """Note what the app says it plays; True as soon as it's vid."""
        nonlocal aid
        for n, name, data in evs:
            aid = n
            if name in ("nowPlaying", "onStateChange") and isinstance(data, dict):
                if name == "nowPlaying" or data.get("videoId"):
                    now["id"] = data.get("videoId", "")
                now["state"] = data.get("state", "")
                if playing():
                    return True
        return False

    def tell():
        nonlocal sent
        lounge_send(q, sent, aid, "setPlaylist", videoId=vid, currentTime=str(int(start)), currentIndex="0",
                    videoIds=vid, listId="", audioOnly="false")
        sent += 1
        return time.monotonic()

    take(events)
    told = tell()
    while time.monotonic() < deadline:
        if time.monotonic() - told > RESEND:
            slow()
            told = tell()
        began = time.monotonic()
        url = f"{LOUNGE}/bc/bind?" + urllib.parse.urlencode(
            {**q, "RID": "rpc", "AID": str(aid), "CI": "0", "TYPE": "xmlhttp"})
        try:
            with urllib.request.urlopen(url, timeout=3) as r:
                lines = (line.decode(errors="ignore") for line in r)
                if take(lounge_events(lines)):
                    return True
        except TimeoutError:
            continue  # nothing new for a moment: see whether to say it again
        if time.monotonic() - began < 1:
            return False  # the link is gone
    return False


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
            with self.lock:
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
            q = self.q
            if not q:
                return False
            try:
                lounge_send(q, self.sent, self.aid, command, **args)
            except OSError:
                return False
            self.sent += 1
            return True
