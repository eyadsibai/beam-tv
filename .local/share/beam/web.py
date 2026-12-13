#!/usr/bin/env python3
"""beam web: a remote page for phones and tablets on the home network.

`beam web` runs this. It serves one page (web.html) and a small JSON API; every API call
runs a fixed `beam` (or `cast`) command, built from a whitelist, never through a shell.

Only someone with the link can use it: the link carries a token, the page swaps it for a
cookie, and every other request without that token gets 403. The token is kept in
~/.local/state/beam/web-token (readable only by you) so a phone that saved the page keeps
working; `beam web --new-token` makes a new one, which signs every phone out. A server
that's already running notices the new file and takes only the new token from then on.

The browser extension (extension/ in the repo) and the bookmarklet send pages to the TV
through POST /cast, and list the TVs with GET /tvs. The extension posts from its own origin
and sends the token in the X-Beam-Token header; CORS lets only extension origins read the
answers, and never with cookies, and any other site's request is refused. The bookmarklet
opens /send, a page served here, which uses the cookie like the remote page. A link travels
only in a JSON body, never in the address.
"""
import argparse
import hmac
import http.client
import http.server
import json
import os
import pathlib
import re
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import threading
import time
import urllib.parse

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tvcommon  # noqa: E402  (beside this file: its log, what a link is, beam's command words)

HERE = pathlib.Path(__file__).resolve().parent
PAGE = HERE / "web.html"
SEND_PAGE = HERE / "send.html"
STATE = pathlib.Path(os.environ.get("XDG_STATE_HOME") or pathlib.Path.home() / ".local" / "state") / "beam"
SCENES = pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or pathlib.Path.home() / ".config") / "beam" / "scenes"
COOKIE = "beam_web"
DEFAULT_PORT = 8770

# The app buttons are your favourites the TV can open (`beam apps`), as on the bar and the
# Mac. They're asked again this often, and at once when the TV changes.
APPS_EVERY = 60
KEYS = {"up": "UP", "down": "DOWN", "left": "LEFT", "right": "RIGHT", "ok": "ENTER",
        "back": "BACK", "home": "HOME", "menu": "MENU", "info": "INFO"}
MEDIA = ("play", "pause", "stop", "ff", "rew")
CAST = ("pause", "resume", "toggle", "next", "prev", "stop", "resync")
# beam's own commands: a scene can't be called one of these (beam would run the command).
BUILTINS = tvcommon.COMMAND_WORDS
NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
YT_ID = re.compile(r"^[A-Za-z0-9_-]{11}$")
YOUTUBE_TIMEOUT = 180   # beam tv youtube: an off TV wakes (60 s), then the app is waited for (90 s)
PIPE_KINDS = ("lg", "androidtv", "cec")   # tools with `pipe`: one open connection, so keys are quick
PIPE_IDLE = 60                     # seconds before an unused pipe is closed
# What may post to /cast and read /tvs from another origin: a browser extension (Chromium's
# and Firefox's), never a web page. A page served here is the same origin and needs no CORS.
EXTENSION_ORIGIN = re.compile(r"^(chrome-extension|moz-extension)://[A-Za-z0-9-]{1,64}$")
SEND_PATHS = ("/cast", "/tvs")
YOUTUBE_LINK = re.compile(r"(?i)^https?://([\w-]+\.)*(youtube\.com|youtu\.be)/")
LINK_MAX = 2000
START_MAX = 24 * 3600   # a start position past a day is a mistake, not a video


class BadRequest(Exception):
    pass


def text_arg(value, limit=300):
    """Text from the page, for typing or a search: one line, no control characters."""
    if not isinstance(value, str) or not value.strip() or len(value) > limit:
        raise BadRequest(f"text must be 1 to {limit} characters")
    if any(ord(c) < 32 or ord(c) == 127 for c in value):
        raise BadRequest("text can't contain control characters")
    return value


# A quote the redactor would take for one that opens (not after a letter or digit, as in
# "isn't"), and a whole quoted span: the span is matched first wherever both could be.
_OPEN_QUOTE = re.compile(f"{tvcommon._R_QUOTED.pattern}|(?<![A-Za-z0-9])['\"\u201c\u2018\u00ab]")


def page_error(msg):
    """An error from the page, before it's redacted: a quote left open (the page cuts what it
    sends short, which may cut off the closing quote) runs to the end, so it is left out whole,
    as a quoted span is."""
    for m in _OPEN_QUOTE.finditer(msg):
        if len(m.group(0)) == 1:
            return msg[:m.start()] + m.group(0) + "…"
    return msg


def field(body, name):
    """A string field from the page's JSON, or None (a list or number never reaches a lookup)."""
    v = body.get(name)
    return v if isinstance(v, str) else None


def web_link(value):
    """A link to send to the TV: http or https, with a host, one piece of text, no spaces."""
    if not isinstance(value, str) or not value:
        raise BadRequest("url must be a web link")
    if len(value) > LINK_MAX:
        raise BadRequest(f"the link is longer than {LINK_MAX} characters")
    # Not even a Unicode line break: cast splits what comes on stdin into lines
    if any(c.isspace() or not c.isprintable() for c in value):
        raise BadRequest("the link can't contain spaces or control characters")
    try:
        parts = urllib.parse.urlsplit(value)
        ok = parts.scheme.lower() in ("http", "https") and bool(parts.hostname)
    except ValueError:   # a broken address, such as http://[::1
        ok = False
    if not ok:
        raise BadRequest("only http and https links can be sent to the TV")
    return value


def with_start(url, start):
    """The YouTube link with t= set to start (seconds): cast starts a YouTube link there."""
    if start is None:
        return url
    if isinstance(start, bool) or not isinstance(start, int) or not 0 <= start <= START_MAX:
        raise BadRequest(f"start must be whole seconds, 0 to {START_MAX}")
    if not YOUTUBE_LINK.match(url):
        raise BadRequest("start is only for YouTube links")
    parts = urllib.parse.urlsplit(url)
    # Only t= and start= go; the rest of the query stays exactly as it came
    keep = [q for q in parts.query.split("&") if q and q.split("=", 1)[0] not in ("t", "start")]
    if start:
        keep.append(f"t={start}")
    return urllib.parse.urlunsplit(parts._replace(query="&".join(keep)))


def read_token(path):
    try:
        token = path.read_text().strip()
    except OSError:
        return None
    return token if len(token) >= 20 else None


def load_token(new=False):
    path = STATE / "web-token"
    token = None if new else read_token(path)
    if token:
        return token
    token = secrets.token_urlsafe(24)
    STATE.mkdir(parents=True, exist_ok=True)
    # Written beside it, then renamed over it: a running server never reads half a file.
    tmp = path.with_name(f".web-token.{os.getpid()}")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(token + "\n")
    os.chmod(tmp, 0o600)
    os.replace(tmp, path)
    return token


class Token:
    """The token a running server checks against. `beam web --new-token` replaces the file,
    and the next request here reads the new one, so phones with the old link are signed out."""

    def __init__(self, value, path=None):
        self.path = path   # None: a fixed token
        self.value, self.seen = value, self.stamp()
        self.lock = threading.Lock()

    def stamp(self):
        if self.path is None:
            return None
        try:
            st = os.stat(self.path)
            return st.st_ino, st.st_mtime_ns, st.st_size
        except OSError:
            return None

    def get(self):
        stamp = self.stamp()
        with self.lock:
            if stamp and stamp != self.seen:
                new = read_token(self.path)
                if new:   # a missing or broken file keeps the token this server has
                    self.value, self.seen = new, stamp
            return self.value


def lan_address():
    """The address other devices on the network reach this machine at."""
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        try:
            s.connect(("192.0.2.1", 9))   # TEST-NET: nothing is sent, it only picks a route
            return s.getsockname()[0]
        except OSError:
            return "127.0.0.1"


def broadcast(body):
    """Whether a request asks for every TV at once ("all": true); "all" is a boolean, and
    never comes with "tv"."""
    everywhere = body.get("all", False)
    if not isinstance(everywhere, bool):
        raise BadRequest("all must be true or false")
    if everywhere and body.get("tv") not in (None, ""):
        raise BadRequest("all or tv, not both")
    return everywhere

def run_in_session(argv, *, timeout=None, input=None, capture_output=False, **kw):
    """subprocess.run, with the command in a session of its own: on a timeout all of it is
    killed (beam, and the tool it runs; killing beam alone would leave the tool running)."""
    if capture_output:
        kw.update(stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if input is not None:
        kw["stdin"] = subprocess.PIPE
    with subprocess.Popen(argv, start_new_session=True, **kw) as p:
        try:
            out, err = p.communicate(input, timeout=timeout)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(p.pid, signal.SIGKILL)   # only p leads a group with its pid
            except (ProcessLookupError, PermissionError):
                p.kill()
            p.communicate()
            raise
    return subprocess.CompletedProcess(argv, p.returncode, out, err)


class Beam:
    """Runs beam and cast for the page. tv/sonos pin a TV or speaker (beam -t / -s);
    otherwise commands follow the current TV, so switching TVs from the page works."""

    def __init__(self, tv="", sonos="", run=None, popen=subprocess.Popen):
        self.tv, self.sonos = tv, sonos
        self.run_, self.popen = run or run_in_session, popen
        self.lock = threading.Lock()
        self.status_cache, self.status_at = None, 0.0
        self.kind, self.tv_id = "", ""   # the TV the last status was about
        self.apps, self.apps_for, self.apps_at, self.apps_loading = [], None, 0.0, False
        self.apps_gen = 0   # bumped when the TV changes; only that lookup's answer is kept
        self.apps_checked = False     # the list came from the TV's own (beam apps' "checked")
        self.apps_reachable = False   # the TV answered the status the list was asked for
        self.pipe, self.pipe_used = None, 0.0
        env = {k: v for k, v in os.environ.items()
               if k not in ("BEAM_TV", "BEAM_TV_KIND", "BEAM_TV_HOST", "BEAM_SONOS", "BEAM_SONOS_HOST",
                            "BEAM_SPEAKER", "BEAM_SPEAKER_KIND", "BEAM_SPEAKER_OPTS")}
        if tv:
            env["BEAM_TV"] = tv
        self.env = env

    def beam_argv(self, *args, tv=""):
        tv = tv or self.tv
        pin = (["-t", tv] if tv else []) + (["-s", self.sonos] if self.sonos else [])
        return ["beam", *pin, *args]

    def call(self, argv, timeout=30, input=None):
        """Runs argv; `input` (a link or a search) goes on its stdin, never in argv, which any
        program on this computer can read."""
        stdin = {"input": input} if input is not None else {"stdin": subprocess.DEVNULL}
        try:
            r = self.run_(argv, capture_output=True, text=True, timeout=timeout, env=self.env, **stdin)
        except subprocess.TimeoutExpired:
            return False, "the TV took too long to answer"
        except OSError as e:
            return False, str(e)
        out = (r.stdout or "").strip()
        err = (r.stderr or "").strip().splitlines()
        return r.returncode == 0, out if r.returncode == 0 else (err[-1] if err else f"exit {r.returncode}")

    def beam(self, *args, timeout=30, input=None):
        return self.call(self.beam_argv(*args), timeout, input=input)

    # ---- state ----
    def status(self):
        with self.lock:
            if self.status_cache and time.monotonic() - self.status_at < 2:
                return self.status_cache
        ok, out = self.beam("status", "--json", timeout=20)
        try:
            state = json.loads(out) if ok else {"error": out}
        except ValueError:
            state = None
        if not isinstance(state, dict):
            state = {"error": "beam status didn't return its usual JSON"}
        ok, out = self.call(["cast", "status", "--json"], timeout=10)
        try:
            state["cast"] = json.loads(out) if ok else {}
        except ValueError:
            state["cast"] = {}
        state["pinned"] = bool(self.tv)
        tv = state.get("tv") if isinstance(state.get("tv"), dict) else {}
        kind, tv_id = tv.get("backend") or "", tv.get("id") or ""
        # A scene called like one of beam's commands can't run (the command wins): no button for it
        if isinstance(state.get("scenes"), list):
            state["scenes"] = [s for s in state["scenes"]
                               if not (isinstance(s, dict) and isinstance(s.get("name"), str) and s["name"] in BUILTINS)]
        # The favourites this TV can open (a cec TV has none: CEC can't open apps)
        state["apps"] = [{"id": a["id"], "label": a["label"]} for a in self.app_buttons((kind, tv_id), tv.get("reachable") is not False)]
        with self.lock:
            # A different TV (switched here, on the bar or with beam use): the pipe still
            # talks to the old one, even when both are LGs, so open a new one on the next key.
            if (kind, tv_id) != (self.kind, self.tv_id):
                self.close_pipe_locked()
                self.kind, self.tv_id = kind, tv_id
            self.status_cache, self.status_at = state, time.monotonic()
        return state

    def app_buttons(self, tv, reachable=True):
        """The favourites the TV (kind, id) can open, asked of `beam apps` in the background
        (the TV can take a while to list its apps) while the last answer is shown: at once
        for another TV, once a minute after that, and when a TV that wasn't answering when
        its list was made answers again. A cec TV has none: HDMI-CEC can't open apps."""
        with self.lock:
            if self.apps_for != tv:
                # Another TV: a lookup still running for the one before mustn't land here
                self.apps_gen += 1
                self.apps, self.apps_for, self.apps_at, self.apps_loading = [], tv, 0.0, False
                self.apps_checked, self.apps_reachable = False, False
            if tv[0] == "cec" or self.apps_loading:
                return self.apps
            due = (not self.apps_at or time.monotonic() - self.apps_at >= APPS_EVERY
                   or (reachable and not self.apps_checked and not self.apps_reachable))
            if not due:
                return self.apps
            self.apps_loading, gen = True, self.apps_gen
        try:
            self.spawn(self.load_apps, tv, gen, reachable)
        except Exception:   # no thread to be had: try again on a later status
            with self.lock:
                if gen == self.apps_gen:
                    self.apps_loading = False
        return self.apps

    @staticmethod
    def spawn(fn, *args):
        threading.Thread(target=fn, args=args, daemon=True).start()

    def load_apps(self, tv, gen, reachable=True):
        """Ask `beam apps` about the TV the status named (pinned with -t, so a switch in the
        meantime can't give another TV's apps), and keep the answer if it's still wanted."""
        rows, checked = None, False
        try:
            argv = ["beam", "-t", tv[1]] if tv[1] else ["beam"]
            argv += ["-s", self.sonos] if self.sonos else []
            ok, out = self.call([*argv, "apps", "--json"], timeout=40)
            data = json.loads(out) if ok else None
            if isinstance(data, dict) and data.get("tv", tv[1]) == tv[1] and isinstance(data.get("apps"), list):
                rows, checked = data["apps"], data.get("checked") is True
        except Exception:   # whatever went wrong, the lookup is over: a later status asks again
            rows = None
        apps = [{"id": str(a["id"]), "label": str(a.get("label") or a.get("name") or a["id"])}
                for a in rows or [] if isinstance(a, dict) and a.get("available") and a.get("id")]
        with self.lock:
            if gen != self.apps_gen:   # the TV changed while this ran: these are for no TV shown
                return []
            if rows is not None or not self.apps_at:   # a failed refresh keeps the last list
                self.apps, self.apps_checked = apps, checked
            self.apps_reachable = reachable
            self.apps_at, self.apps_loading = time.monotonic(), False
            return self.apps

    def forget_status(self):
        with self.lock:
            self.status_cache = None

    def forget_tv(self):
        """After switching TVs: close the pipe to the old one, and use plain commands
        until the next status says which TV (and kind) is current."""
        with self.lock:
            self.status_cache = None
            self.close_pipe_locked()
            self.kind = self.tv_id = ""

    def tv_list(self):
        """The TVs set up, for the extension's TV picker: name, kind, and which is current."""
        ok, out = self.call(self.beam_argv("tvs", "--json"), timeout=10)
        if not ok:
            return False, out, None
        try:
            rows = json.loads(out)
            tvs = [{"name": t["name"], "kind": str(t.get("kind") or ""), "current": t.get("current") is True}
                   for t in rows if isinstance(t, dict) and isinstance(t.get("name"), str)]
        except (ValueError, TypeError):
            return False, "beam tvs didn't return its usual JSON", None
        return True, "", {"tvs": tvs, "pinned": self.tv}

    def send(self, body):
        """POST /cast: play a link now or add it to the queue, on the TV asked for or the
        current one. The link goes to cast on stdin, never in argv."""
        url = with_start(web_link(body.get("url")), body.get("start"))
        mode = body.get("mode", "now")
        if mode not in ("now", "queue"):
            raise BadRequest("mode must be now or queue")
        if broadcast(body):  # on every TV at once
            if mode != "now":
                raise BadRequest("a broadcast plays now; it has no queue")
            if self.tv:
                raise BadRequest(f"this beam web is pinned to {self.tv} (beam -t)")
            self.forget_status()
            ok, msg = self.call(self.beam_argv("cast", "play", "--all", "--stdin"), timeout=60, input=url + "\n")
            return ok, msg, {"tv": None, "all": True, "mode": mode}
        tv = body.get("tv")
        tv = "" if tv is None else tv
        if not isinstance(tv, str):
            raise BadRequest("tv must be the name of a TV")
        if tv and self.tv and tv != self.tv:
            raise BadRequest(f"this beam web is pinned to {self.tv} (beam -t)")
        if tv and (not NAME.match(tv) or tv not in self.tv_ids()):
            raise BadRequest("unknown TV")
        self.forget_status()
        ok, msg = self.call(self.beam_argv("cast", "play" if mode == "now" else "add", "--stdin", tv=tv),
                            timeout=60, input=url + "\n")
        return ok, msg, {"tv": tv or self.tv or None, "mode": mode}

    def tv_ids(self):
        ok, out = self.call(self.beam_argv("tvs", "--json"), timeout=10)
        try:
            return {t.get("name") for t in json.loads(out)} if ok else set()
        except (ValueError, AttributeError):
            return set()

    # ---- the pipe: one connection to the TV for keys and typing ----
    def close_pipe_locked(self):
        if self.pipe:
            try:
                self.pipe.stdin.close()
                self.pipe.terminate()
            except (OSError, ValueError):
                pass
            self.pipe = None

    def send_pipe(self, line):
        """Write a line to `beam tv pipe`; False when this TV has no pipe or it's gone."""
        with self.lock:
            if self.kind not in PIPE_KINDS:
                return False
            if self.pipe and self.pipe.poll() is not None:
                self.pipe = None
            if not self.pipe:
                try:
                    self.pipe = self.popen(self.beam_argv("tv", "pipe"), stdin=subprocess.PIPE,
                                           stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                           text=True, env=self.env)
                except OSError:
                    return False
                threading.Thread(target=self.drain, args=(self.pipe,), daemon=True).start()
            try:
                self.pipe.stdin.write(line + "\n")
                self.pipe.stdin.flush()
            except (OSError, ValueError):
                self.close_pipe_locked()
                return False
            self.pipe_used = time.monotonic()
            return True

    @staticmethod
    def drain(proc):
        for _ in proc.stdout:   # what the TV reports; the page asks for status instead
            pass

    def reap_idle_pipe(self):
        with self.lock:
            if self.pipe and time.monotonic() - self.pipe_used > PIPE_IDLE:
                self.close_pipe_locked()

    # ---- actions ----
    def act(self, action, body):
        """Run one action from the page. Returns (ok, message, data)."""
        fn = getattr(self, "do_" + action, None) if re.fullmatch(r"[a-z]+", action or "") else None
        if not fn:
            raise BadRequest(f"unknown action {action!r}")
        return fn(body)

    def do_status(self, body):
        return True, "", self.status()

    def do_power(self, body):
        on = body.get("on")
        if not isinstance(on, bool):
            raise BadRequest("power needs on: true or false")
        self.forget_status()
        ok, msg = self.beam("tv", "on" if on else "off", timeout=60)
        return ok, msg, None

    def do_sleep(self, body):
        """The sleep timer: the page shows it and can cancel it (beam tv off --cancel)."""
        if body.get("cancel") is not True:
            raise BadRequest("sleep takes cancel: true")
        self.forget_status()
        ok, msg = self.beam("tv", "off", "--cancel")
        return ok, msg, None

    def do_key(self, body):
        key = KEYS.get(field(body, "key"))
        if not key:
            raise BadRequest("unknown key")
        if self.send_pipe(f"key {key}"):
            return True, "", None
        ok, msg = self.beam("tv", "key", key)
        return ok, msg, None

    def do_media(self, body):
        cmd = field(body, "cmd")
        if cmd not in MEDIA:
            raise BadRequest("unknown media command")
        ok, msg = self.beam("tv", cmd)
        return ok, msg, None

    def do_volume(self, body):
        if "mute" in body:
            if not isinstance(body["mute"], bool):
                raise BadRequest("mute must be true or false")
            args = ["mute" if body["mute"] else "unmute"]
        elif field(body, "step") in ("up", "down"):
            args = ["vol", body["step"]]
        else:
            raise BadRequest("volume needs step: up|down or mute: true|false")
        self.forget_status()
        ok, msg = self.beam(*args)
        return ok, msg, None

    def do_app(self, body):
        want = field(body, "app")
        with self.lock:
            app = next((a["id"] for a in self.apps if a["id"] == want), None)
        if not app:
            raise BadRequest("unknown app")
        ok, msg = self.beam("tv", "app", app)
        return ok, msg, None

    def do_scene(self, body):
        name = body.get("name")
        if not isinstance(name, str) or not NAME.match(name) or name in BUILTINS \
                or not (SCENES / name).is_file():
            raise BadRequest("unknown scene")
        self.forget_status()
        ok, msg = self.beam(name, timeout=120)
        return ok, msg, None

    def do_use(self, body):
        if self.tv:
            raise BadRequest(f"this page is pinned to {self.tv} (beam -t)")
        tv = body.get("tv")
        if not isinstance(tv, str) or not NAME.match(tv) or tv not in self.tv_ids():
            raise BadRequest("unknown TV")
        self.forget_tv()
        ok, msg = self.beam("use", tv)
        return ok, msg, None

    def do_type(self, body):
        text = text_arg(body.get("text"))
        enter = body.get("enter") is True
        if tvcommon.LINK_RE.fullmatch(text.strip()):
            # A link typed into the TV's keyboard ends up in its search history: it plays instead
            raise BadRequest("that's a link: play it with Play link")
        # Through the pipe, text also reaches Plex's, Prime Video's and Shahid's letter grids.
        if self.send_pipe(f"text {text}"):
            if not enter or self.send_pipe("enter"):
                return True, "", None
            # The text is on the TV already: only the Enter is left, never the text again.
            ok, msg = self.beam("tv", "key", "ENTER")
            return ok, msg, None
        # On stdin, never on a command line any program on this computer can read
        ok, msg = self.beam("tv", "type", *(["--enter"] if enter else []), "--stdin", input=text + "\n")
        return ok, msg, None

    def do_search(self, body):
        q = text_arg(body.get("q"), 120)
        if tvcommon.LINK_RE.fullmatch(q.strip()):
            # A link searched for finds junk: it plays instead, as Cast link would
            ok, msg, _ = self.do_link({"url": q.strip()})
            return ok, msg, [] if ok else None
        ok, out = self.beam("tv", "ytsearch", "--stdin", timeout=40, input=q + "\n")
        if not ok:
            return False, out, None
        results = []
        for line in out.splitlines():
            try:
                v = json.loads(line)
            except ValueError:
                continue
            if isinstance(v, dict) and YT_ID.match(str(v.get("id", ""))):
                results.append({k: v.get(k) for k in ("id", "title", "channel", "duration")})
            if len(results) >= 12:
                break
        return True, "", results

    def do_tvsearch(self, body):
        """The search in the TV's own YouTube app, its results on the TV (LG only: beam says
        so for the others)."""
        q = text_arg(body.get("q"), 120)
        if tvcommon.LINK_RE.fullmatch(q.strip()):
            # A link isn't words to search for: it plays, as Play link would
            ok, msg, _ = self.do_link({"url": q.strip()})
            return ok, msg, None
        # Up to about 140 s: waking the TV (60), connecting, YouTube starting (20) and settling (8)
        ok, msg = self.beam("youtube", "search", "--on-tv", "--stdin", timeout=180, input=q + "\n")
        if not ok:
            return False, msg, None
        # Its last line says how it went (beam-core's ytShown, ytLeft, ytUnsure)
        said = msg.splitlines()[-1] if msg else ""
        outcome = "left" if "wasn't sent again" in said else "unsure" if "didn't say what's on screen" in said else "shown"
        return True, "", {"outcome": outcome}

    def do_youtube(self, body):
        vid = body.get("id")
        if not isinstance(vid, str) or not YT_ID.match(vid):
            raise BadRequest("not a YouTube video id")
        ok, msg = self.beam("tv", "youtube", "--stdin", timeout=YOUTUBE_TIMEOUT, input=vid + "\n")
        return ok, msg, None

    def do_link(self, body):
        url = body.get("url")
        url = url.strip() if isinstance(url, str) else url
        if not isinstance(url, str) or len(url) > 2000 or not tvcommon.LINK_RE.fullmatch(url):
            raise BadRequest("not a web link")
        # A YouTube video plays in the TV's YouTube app, as from the bar's remote; a TV that
        # only takes casting (or has no network) gets it cast, as any other link. A YouTube
        # link with no video (a playlist, a channel) says so on every TV, never quoting it.
        kind = tvcommon.link_kind(url)
        if kind == "youtubeNoVideo":
            return False, tvcommon.youtube_no_video(url), None
        if broadcast(body):  # on every TV at once: each TV's own YouTube app, or a cast
            if self.tv:
                raise BadRequest(f"this beam web is pinned to {self.tv} (beam -t)")
            ok, msg = self.beam("cast", "--all", "--stdin", timeout=YOUTUBE_TIMEOUT, input=url + "\n")
            return ok, msg, None
        if kind == "youtube":
            if not self.kind:
                self.status()
            if self.kind not in ("dlna", "cec"):
                # The whole link, so its start time (t=) comes along. Waking an off TV (60 s)
                # then waiting for the app (90 s) can take 150 s: the timeout is past that
                ok, msg = self.beam("tv", "youtube", "--stdin", timeout=YOUTUBE_TIMEOUT, input=url + "\n")
                return ok, msg, None
        ok, msg = self.beam("cast", "--stdin", timeout=60, input=url + "\n")
        return ok, msg, None

    def do_cast(self, body):
        cmd = field(body, "cmd")
        if cmd not in CAST:
            raise BadRequest("unknown cast command")
        self.forget_status()
        ok, msg = self.call(["cast", cmd])
        return ok, msg, None


def manifest(token=""):
    # A home-screen app on an iPhone keeps its own cookies, apart from Safari's, so the
    # saved app starts from the link itself; it signs in once, then the cookie is used.
    start = f"/?t={token}" if token else "/"
    return {"name": "Beam", "short_name": "Beam", "start_url": start, "display": "standalone",
            "background_color": "#080b17", "theme_color": "#080b17",
            "icons": [{"src": "/icon.svg", "sizes": "any", "type": "image/svg+xml"}]}


ICON = """<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="14"
fill="#080b17"/><rect x="10" y="14" width="44" height="28" rx="4" fill="none" stroke="#a78bfa" stroke-width="4"/>
<path d="M24 50h16" stroke="#22d3ee" stroke-width="4" stroke-linecap="round"/></svg>"""


# The paths the web answers (tvcommon.WEB_ROUTES, which the log bundle keeps too): only these
# are named in beam's log, "(a path)" for any other
ROUTES = tvcommon.WEB_ROUTES


def make_handler(beam, token):
    if isinstance(token, str):
        token = Token(token)

    broken_logged = {}   # status -> when a broken request with it was last logged

    class Handler(http.server.BaseHTTPRequestHandler):
        server_version = "beam-web"
        sys_version = ""
        # An answer always has its status line and headers, even to a request too broken to
        # say its version: older Pythons (3.12) answer an unsupported version (505) as HTTP/0.9,
        # a bare body. Nothing that speaks HTTP/0.9 talks to beam web.
        default_request_version = "HTTP/1.0"
        # A connection that sends nothing, or less than it said, is dropped after this
        # many seconds instead of holding a thread forever.
        timeout = 10

        def log_message(self, fmt, *args):
            pass

        def handle_one_request(self):
            self.began = time.monotonic()
            super().handle_one_request()

        def log_request(self, code="-", size="-"):
            """A line in beam's log for each request: its method, its path without the query (a
            sign-in link carries the token there), the status and the time. The page asks for
            the status every few seconds: those, and the page's files, only with DEBUG on. A
            request too broken to have a method or a path (400, 414, 505) has neither: "-".
            Its line is Beam's own words, from a fixed set (a path that isn't plain is "(a
            path)"); the same line again within a minute is left out (tvcommon.log_write)."""
            try:
                method = getattr(self, "command", None) or "-"
                method = method if re.fullmatch(r"[A-Z]{1,10}", method) else "-"
                path = urllib.parse.urlsplit(getattr(self, "path", "") or "").path
                path = path if path in ROUTES else "(a path)" if path else ""
                code = int(code) if str(code).isdigit() else 0
                if method == "-":
                    # A broken request (a scanner, say): one line a minute for each status
                    now = time.monotonic()
                    if now - broken_logged.get(code, -3600.0) < 60:
                        return
                    broken_logged[code] = now
                level = ("ERROR" if code >= 500 and code != 505 else "WARN" if code >= 400 and code not in (403, 404)
                         else "DEBUG" if path in ("/api/status", "/", "/manifest.webmanifest", "/icon.svg")
                         or method == "GET" else "INFO")
                took = time.monotonic() - getattr(self, "began", time.monotonic())
                tvcommon.log("web", level, safe=f"{method} {path or '-'} {code} in {took:.2f}s "
                                                f"from {self.client_address[0]}")
            except Exception:   # noqa: BLE001 - the log never stops an answer being sent
                pass

        def send(self, code, body=b"", ctype="text/plain; charset=utf-8", headers=()):
            if isinstance(body, str):
                body = body.encode()
            self.send_response(code)
            self.send_header("Content-Type", ctype)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Cache-Control", "no-store")
            self.send_header("X-Content-Type-Options", "nosniff")
            self.send_header("Referrer-Policy", "no-referrer")
            self.send_header("X-Frame-Options", "DENY")
            for k, v in headers:
                self.send_header(k, v)
            self.end_headers()
            self.wfile.write(body)

        def json(self, code, obj, headers=()):
            self.send(code, json.dumps(obj), "application/json", headers=headers)

        def authorized(self):
            sent = self.headers.get("X-Beam-Token", "")
            if not sent:
                for part in self.headers.get("Cookie", "").split(";"):
                    k, _, v = part.strip().partition("=")
                    if k == COOKIE:
                        sent = v
            return hmac.compare_digest(sent.encode(), token.get().encode())

        # ---- /cast and /tvs: for the browser extension and the bookmarklet's /send page ----
        def extension(self):
            """The extension's origin, when the request comes from one; else ""."""
            origin = self.headers.get("Origin", "")
            return origin if EXTENSION_ORIGIN.match(origin) else ""

        def cors(self):
            """An extension may read the answer; a web page may not. No Allow-Credentials: the
            extension sends the token in a header, and the browser never adds a cookie."""
            ext = self.extension()
            return (("Access-Control-Allow-Origin", ext), ("Vary", "Origin")) if ext else (("Vary", "Origin"),)

        def send_api(self, url):
            """Who may use /cast and /tvs: None when allowed, else the error already sent."""
            cors = self.cors()
            origin = self.headers.get("Origin")
            # A browser names the page a request comes from. Only an extension or a page
            # served here (same origin: the /send page) may; any other site is refused,
            # whatever it sends. Requests with no Origin come from outside a browser.
            if origin is not None and not self.extension() and origin != f"http://{self.headers.get('Host', '')}":
                self.json(403, {"ok": False, "error": "only the Beam extension or this server's own pages can send"},
                          headers=cors)
                return False
            # The link goes in the JSON body; a query string would put it in logs and history
            if url.query:
                self.json(400, {"ok": False, "error": "send the link in the JSON body, not in the address"},
                          headers=cors)
                return False
            # From an extension, only the X-Beam-Token header counts (it never has the cookie)
            sent = self.headers.get("X-Beam-Token", "")
            ok = hmac.compare_digest(sent.encode(), token.get().encode()) if self.extension() else self.authorized()
            if not ok:
                self.json(403, {"ok": False, "error": "pairing rejected: the key is wrong or out of date"},
                          headers=cors)
                return False
            return True

        def do_OPTIONS(self):
            """The CORS preflight: only for an extension, on /cast and /tvs."""
            url = urllib.parse.urlsplit(self.path)
            ext = self.extension()
            if url.path not in SEND_PATHS or not ext:
                return self.send(403, "", headers=(("Vary", "Origin"),))
            headers = [("Access-Control-Allow-Origin", ext), ("Vary", "Origin"),
                       ("Access-Control-Allow-Methods", "GET, POST"),
                       ("Access-Control-Allow-Headers", "Content-Type, X-Beam-Token"),
                       ("Access-Control-Max-Age", "600")]
            # Chromium asks before a request reaches a private address (Private Network Access)
            if self.headers.get("Access-Control-Request-Private-Network") == "true":
                headers.append(("Access-Control-Allow-Private-Network", "true"))
            self.send(204, headers=headers)

        def do_GET(self):
            url = urllib.parse.urlsplit(self.path)
            if url.path == "/tvs":
                if not self.send_api(url):
                    return
                ok, msg, data = beam.tv_list()
                return self.json(200, {"ok": ok, "error": "" if ok else msg, "data": data}, headers=self.cors())
            if url.path == "/send":
                # The bookmarklet's page: public, like the icon. It sends nothing until you click,
                # and only with the cookie this browser got from the link.
                return self.send(200, SEND_PAGE.read_bytes(), "text/html; charset=utf-8",
                                 headers=(("Content-Security-Policy",
                                           "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; "
                                           "connect-src 'self'; img-src 'self'"),))
            if url.path == "/manifest.webmanifest":
                # Only a phone that's signed in gets the link in it; anyone else gets "/".
                start = token.get() if self.authorized() else ""
                return self.send(200, json.dumps(manifest(start)), "application/manifest+json")
            if url.path == "/icon.svg":
                return self.send(200, ICON, "image/svg+xml")
            if url.path != "/":
                return self.send(404, "not found")
            given = urllib.parse.parse_qs(url.query).get("t", [""])[0]
            if given:
                current = token.get()
                if not hmac.compare_digest(given.encode(), current.encode()):
                    return self.send(403, "That link is out of date. Run beam web and open the new one.")
                # Swap the token for a cookie and drop it from the address bar and history.
                cookie = f"{COOKIE}={current}; Path=/; Max-Age=31536000; HttpOnly; SameSite=Strict"
                return self.send(303, "", headers=(("Location", "/"), ("Set-Cookie", cookie)))
            if not self.authorized():
                return self.send(403, "Open the link that beam web printed (or scan its QR code).")
            self.send(200, PAGE.read_bytes(), "text/html; charset=utf-8",
                      headers=(("Content-Security-Policy",
                                "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; "
                                "connect-src 'self'; img-src 'self' https://i.ytimg.com; manifest-src 'self'"),))

        def do_POST(self):
            url = urllib.parse.urlsplit(self.path)
            cast = url.path == "/cast"
            if cast:
                if not self.send_api(url):
                    return
            elif not url.path.startswith("/api/"):
                return self.send(404, "not found")
            elif not self.authorized():
                return self.json(403, {"ok": False, "error": "not signed in"})
            cors = self.cors() if cast else ()
            # Only the page itself: a JSON body (so another site's form can't post here).
            if self.headers.get("Content-Type", "").split(";")[0].strip() != "application/json":
                return self.json(415, {"ok": False, "error": "send JSON"}, headers=cors)
            try:
                length = int(self.headers.get("Content-Length") or 0)
            except ValueError:
                length = -1
            if not 0 <= length <= 8192:
                return self.json(413, {"ok": False, "error": "too large"}, headers=cors)
            try:
                body = json.loads(self.rfile.read(length) or b"{}")
                if not isinstance(body, dict):
                    raise ValueError
            except ValueError:
                return self.json(400, {"ok": False, "error": "bad JSON"}, headers=cors)
            if url.path == "/api/log":
                # An error in the page (signed in only): logged, made private, then cut short
                msg = body.get("message")
                if isinstance(msg, str) and msg.strip():
                    tvcommon.log("web-page", "WARN", tvcommon.redact(page_error(msg))[:300])
                return self.json(200, {"ok": True, "error": "", "data": None})
            try:
                ok, msg, data = beam.send(body) if cast else beam.act(url.path[len("/api/"):], body)
            except BadRequest as e:
                return self.json(400, {"ok": False, "error": str(e)}, headers=cors)
            self.json(200, {"ok": ok, "error": "" if ok else msg, "data": data}, headers=cors)

    return Handler


def firewall_hint(port):
    if sys.platform != "linux" or not shutil.which("ufw"):
        return ""
    if subprocess.run(["systemctl", "is-active", "-q", "ufw"], check=False).returncode != 0:
        return ""
    return (f"The firewall (ufw) is on. If the phone can't open the page, allow your network, e.g.\n"
            f"  sudo ufw allow from 192.168.1.0/24 to any port {port} proto tcp")


WILDCARDS = ("0.0.0.0", "::")


def make_server(host, port, handler):
    """An HTTP server on host; an IPv6 address (with a colon) gets an IPv6 socket."""
    cls = type("BeamHTTPServer", (http.server.ThreadingHTTPServer,), {"handle_error": log_request_error})
    if ":" in host:
        cls = type("ThreadingHTTPServer6", (cls,), {"address_family": socket.AF_INET6})
    server = cls((host, port), handler)
    server.daemon_threads = True
    return server


def log_request_error(server, request, client_address):
    """A request that crashed its handler: its traceback goes to beam's log (`beam logs`) as
    well as to stderr. Not the request itself: its address may carry the sign-in token."""
    exc = sys.exception()
    if exc is not None and not isinstance(exc, (ConnectionError, TimeoutError)):
        tvcommon.log_traceback("web", exc)
    http.server.ThreadingHTTPServer.handle_error(server, request, client_address)


def link_for(host, port, token):
    """The link a phone opens: a wildcard address (every interface) becomes the LAN address."""
    if host in WILDCARDS:
        host = lan_address()
    shown = f"[{host}]" if ":" in host else host
    return f"http://{shown}:{port}/?t={token}"


def running_there(host, port):
    """Whether a beam web answers at host:port (the one holding the port)."""
    if host in WILDCARDS:
        host = "::1" if ":" in host else "127.0.0.1"
    try:
        c = http.client.HTTPConnection(host, port, timeout=3)
        c.request("GET", "/icon.svg")
        found = (c.getresponse().getheader("Server") or "").startswith("beam-web")
        c.close()
        return found
    except (OSError, http.client.HTTPException):
        return False


def show_link(link, serving=True):
    print(f"\nOpen this on your phone (on the same Wi-Fi):\n\n  {link}\n", flush=True)
    if shutil.which("qrencode"):
        subprocess.run(["qrencode", "-t", "ANSIUTF8", "-m", "2", link], check=False)
    print("Keep the link to yourself: it's the key to the remote. On the phone, add the page to")
    print("the home screen. To send pages from a browser, paste it into the Send to TV extension.")
    print("`beam web --new-token` signs every phone and browser out." +
          (" Ctrl+C stops it.\n" if serving else "\n"))


def main(argv=None):
    p = argparse.ArgumentParser(
        prog="beam web", description="A remote for phones and tablets on your network.",
        epilog="The Send to TV browser extension and bookmarklet pair with the link this prints, and send "
               "the page you're on to the TV through it (extension/README.md in the repo).")
    p.add_argument("--host", default="", help="address to listen on (default: this machine's LAN address)")
    p.add_argument("--port", type=int, default=int(os.environ.get("BEAM_WEB_PORT") or DEFAULT_PORT))
    p.add_argument("--new-token", action="store_true", help="make a new link; phones must open it again")
    p.add_argument("--tv", default="", help=argparse.SUPPRESS)      # from beam -t
    p.add_argument("--sonos", default="", help=argparse.SUPPRESS)   # from beam -s
    a = p.parse_args(argv)
    host = a.host or lan_address()
    token = load_token(new=a.new_token)
    beam = Beam(tv=a.tv, sonos=a.sonos)
    try:
        server = make_server(host, a.port, make_handler(beam, Token(token, STATE / "web-token")))
    except OSError as e:
        if running_there(host, a.port):
            # The running server reads the token file on its next request, so a new token
            # already signed the phones out.
            print("beam web is already running" +
                  (": it takes only this new link now, and every phone is signed out." if a.new_token else "."))
            show_link(link_for(host, a.port, token), serving=False)
            return
        sys.exit(f"beam web: can't listen on {host}:{a.port} ({e.strerror}); try --port")

    def reaper():
        while True:
            time.sleep(10)
            beam.reap_idle_pipe()
    threading.Thread(target=reaper, daemon=True).start()

    show_link(link_for(host, a.port, token))
    hint = firewall_hint(a.port)
    if hint:
        print(hint + "\n")
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        with beam.lock:
            beam.close_pipe_locked()


if __name__ == "__main__":
    tvcommon.run_logged("web", main)
