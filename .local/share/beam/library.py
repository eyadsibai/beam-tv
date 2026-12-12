"""Jellyfin and Plex libraries for the caster: set them up, browse and search them, and
hand their videos to `cast`.

  beam library add jellyfin URL [--name NAME] [--user USER] [--api-key]
                                 sign in once (the password is asked without echo and never
                                 saved), or paste an API key; Beam keeps only the token
  beam library add plex URL [--name NAME]
                                 paste a Plex token (asked without echo)
  beam library list [--json]     the libraries set up
  beam library remove NAME       forget one, and its token
  beam library search [--json] [--library NAME] [--limit N] [--] QUERY | --stdin
  beam library recent [--json] [--library NAME] [--limit N]
                                 videos to cast: movies and episodes (a matching show brings
                                 its episodes), newest first for recent; after --, the
                                 query is all words, even ones that start with -

A library is a line in ~/.config/beam/config, `BEAM_LIBRARY_<name>="<kind> <url> [user=<id>] [server=<id>]"`;
its token is in ~/.config/beam/keys/library/<name>.token, readable only by you. Items are
named `<library>:<id>`; `beam cast --library <library>:<id>` (or `beam cast library:<library>:<id>`)
plays one. A URL that carries the token goes only to the TV: Beam never prints it.
"""
import concurrent.futures
import contextlib
import datetime
import getpass
import hashlib
import http.client
import json
import os
import re
import socket
import sys
import threading
import urllib.error
import urllib.parse
import urllib.request

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.realpath(__file__)))
import tvcommon  # noqa: E402

PREFIX = "BEAM_LIBRARY_"
KINDS = ("jellyfin", "plex")
SRC_PREFIX = "library:"
ITEM_ID_RE = re.compile(r"[A-Za-z0-9_-]{1,64}")
TIMEOUT = 10          # seconds for each request to a server
THUMBS_WAIT = 15      # seconds browse waits for thumbnails, all told
THUMB_WIDTH = 320
RESUME_MIN, RESUME_TAIL = 30, 60   # as cast: resume only past 30s and more than 60s before the end
MAX_SHOWS = 5         # shows a search opens up into their episodes
CLIENT = "Beam"
VERSION = "1"


class LibraryError(Exception):
    """Something to tell the user; never holds a token. `status` is the HTTP status, if any.
    `log_message` is what beam's log says instead, when the message names an item (a title
    is never logged); without one the log has the message redacted."""

    def __init__(self, message, status=None, log_message=None):
        super().__init__(message)
        self.status = status
        self.log_message = log_message


# ---------- settings ----------

def libraries(s=None):
    """{name: {"name", "kind", "url", "user"}} in the order they were added."""
    s = tvcommon.settings() if s is None else s
    out = {}
    for key, value in s.items():
        name = key[len(PREFIX):]
        if not key.startswith(PREFIX) or not tvcommon.NAME_RE.fullmatch(name):
            continue
        words = value.split()
        if len(words) < 2 or words[0] not in KINDS:
            continue
        lib = {"name": name, "kind": words[0], "url": words[1].rstrip("/"), "user": "", "server": ""}
        for w in words[2:]:
            k, eq, v = w.partition("=")
            if eq and k in ("user", "server"):
                lib[k] = v
        out[name] = lib
    return out


def token_file(name):
    """Not beside the TVs' keys: `beam forget NAME` removes keys/NAME.*, and a TV and a
    library may share a name."""
    return tvcommon.secret_file(os.path.join("library", f"{name}.token"))


def save_token(name, url, token, session=False):
    """The token, with the address it's for: written as one file, so a reader never pairs
    one server's address with another's token while a library is replaced. `session`: Beam
    signed in with a password to get it, so removing the library may end that session (an
    API key or a pasted token is the user's own, and Beam never revokes it)."""
    saved = {"url": url, "token": token} | ({"session": True} if session else {})
    tvcommon.write_private(token_file(name), json.dumps(saved) + "\n")


def signed_in_session(name):
    """Did Beam's own password sign-in make this library's token?"""
    try:
        saved = json.loads(token_file(name).read_text())
    except (OSError, ValueError):
        return False
    return isinstance(saved, dict) and saved.get("session") is True


def read_token(name, url):
    """The library's token, if it was saved for `url`; "" otherwise."""
    try:
        saved = json.loads(token_file(name).read_text())
    except (OSError, ValueError):
        return ""
    if not isinstance(saved, dict) or saved.get("url") != url:
        return ""
    return str(saved.get("token") or "")


def identity(lib):
    """What tells this library's server from another one later given the same name: the
    server's own id, or its address for a library saved without one."""
    return lib.get("server") or lib["url"]


def same_server(lib, recorded):
    """Is `recorded` (an identity() from before) still this library's server? One recorded
    as an address, before the id was known, matches that address."""
    return recorded in {identity(lib), lib["url"]}


def forget_positions(name):
    """Drop the places cast remembers for this library's items: its name now means another server."""
    path = positions_file()
    data = tvcommon.read_json(path, {})
    keep = {k: v for k, v in data.items() if not k.startswith(f"{SRC_PREFIX}{name}:")}
    if keep != data:
        tvcommon.write_private(path, json.dumps(keep))   # as cast writes it: 0600, links may hold tokens


def pick(want=None):
    """The library called `want` (a unique prefix works), else the only one there is."""
    libs = libraries()
    if not libs:
        raise LibraryError("no library set up; add one: beam library add jellyfin|plex URL")
    if not want:
        if len(libs) == 1:
            return next(iter(libs.values()))
        raise LibraryError(f"which library? --library NAME ({', '.join(libs)})")
    try:
        return libs[tvcommon._pick(want, list(libs), "library")]
    except LookupError as e:
        raise LibraryError(str(e).strip("'")) from None


def check_url(url):
    """A server's address: http(s)://host[:port][/path], no credentials, query or fragment."""
    try:
        u = urllib.parse.urlsplit((url or "").strip())
        host = u.hostname
    except ValueError:  # e.g. an unclosed [ of an IPv6 address
        raise LibraryError("not a server address (like http://192.168.1.10:8096)") from None
    if u.scheme not in ("http", "https") or not host:
        raise LibraryError(f"not a server address: {url!r} (like http://192.168.1.10:8096)")
    if u.username or u.password or u.query or u.fragment:
        raise LibraryError("give the server's address alone, without a user, password or ?query")
    try:
        u.port  # noqa: B018 - raises on a bad port
    except ValueError:
        raise LibraryError(f"not a server address: {url!r}") from None
    return urllib.parse.urlunsplit((u.scheme, u.netloc, u.path.rstrip("/"), "", ""))


def redact(text, *secrets):
    """`text` with every secret replaced, for messages that might quote a server's reply."""
    text = str(text)
    for s in secrets:
        if s:
            text = text.replace(s, "***")
            text = text.replace(urllib.parse.quote(s, safe=""), "***")
    return text


# ---------- HTTP ----------

SECRET_HEADERS = {"authorization", "x-plex-token", "x-emby-token", "x-mediabrowser-token", "cookie"}
# A token in an address: Jellyfin's (both spellings) and Plex's
SECRET_PARAMS = {"apikey", "api_key", "x-plex-token", "x-emby-token", "x-mediabrowser-token"}


def same_origin(frm, to):
    """Whether a request to address `to` may carry the secrets meant for address `frm`: the
    same host and port, and the same scheme (or http going up to https), never another."""
    try:
        old, new = urllib.parse.urlsplit(frm), urllib.parse.urlsplit(to)
        ports = old.port, new.port
    except ValueError:
        return False
    upgrade = old.scheme == "http" and new.scheme == "https"
    default = {"http": 80, "https": 443}
    # An explicit default port is the same server as none: https://h and https://h:443
    same_port = ports[0] == ports[1] or (ports[0] or default.get(old.scheme)) == (ports[1] or default.get(new.scheme))
    return (bool(old.hostname) and old.hostname == new.hostname and same_port
            and (old.username, old.password) == (new.username, new.password)
            and (old.scheme == new.scheme or upgrade))


def without_secrets(headers):
    """`headers` without the token, the cookies and any Authorization (SECRET_HEADERS)."""
    return {k: v for k, v in headers.items() if k.lower() not in SECRET_HEADERS}


def without_secret_params(url):
    """`url` without a token in its query (SECRET_PARAMS); the rest of it as it was."""
    u = urllib.parse.urlsplit(url)
    if not u.query:
        return url
    keep = [p for p in u.query.split("&")
            if urllib.parse.unquote_plus(p.split("=", 1)[0]).lower() not in SECRET_PARAMS]
    return urllib.parse.urlunsplit(u._replace(query="&".join(keep)))


class KeepSecretsHome(urllib.request.HTTPRedirectHandler):
    """Follows redirects, but sends the token (and cookies) on only to the same server: a
    redirect to another host or port, or from https down to http, goes without them. The
    usual handler copies every header to wherever the redirect points."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        new = super().redirect_request(req, fp, code, msg, headers, newurl)
        if new is None:
            return None
        if req.get_method() == "HEAD":  # urllib turns a redirected HEAD into a GET
            new.method = "HEAD"
        if not same_origin(req.full_url, new.full_url):
            for k in [k for k in new.headers if k.lower() in SECRET_HEADERS]:
                del new.headers[k]
            for k in [k for k in new.unredirected_hdrs if k.lower() in SECRET_HEADERS]:
                del new.unredirected_hdrs[k]
        return new


_OPENER = urllib.request.build_opener(KeepSecretsHome)


def urlopen(req, timeout):
    """urllib's urlopen, with redirects that keep the token to its own server (KeepSecretsHome)."""
    return _OPENER.open(req, timeout=timeout)


def request(url, headers=None, data=None, method=None, timeout=None, raw=False):
    """GET (or POST `data`, a dict sent as JSON) and parse the JSON reply. Errors become
    LibraryError with the server's address, never the query or headers (they hold the token)."""
    body = json.dumps(data).encode() if isinstance(data, dict) else data
    hdrs = {"Accept": "application/json", **(headers or {})}
    if isinstance(data, dict):
        hdrs["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=body, headers=hdrs, method=method)
    u = urllib.parse.urlsplit(url)
    where = f"{u.scheme}://{u.netloc}"
    t = timeout or TIMEOUT
    try:
        with urlopen(req, timeout=t) as r:
            payload = r.read()
    except urllib.error.HTTPError as e:
        if e.code in (401, 403):
            raise LibraryError(f"{where} refused Beam's sign-in (HTTP {e.code}); "
                               "set the library up again: beam library add ...", e.code) from None
        if e.code == 404:
            raise LibraryError(f"{where} has nothing at that address (HTTP 404); is the address right, "
                               "and is it that kind of server?", 404) from None
        raise LibraryError(f"{where} answered HTTP {e.code}", e.code) from None
    except TimeoutError:
        raise LibraryError(f"{where} didn't answer within {t:g}s") from None
    except urllib.error.URLError as e:
        reason = e.reason
        if isinstance(reason, TimeoutError):
            raise LibraryError(f"{where} didn't answer within {t:g}s") from None
        raise LibraryError(f"can't reach {where} ({getattr(reason, 'strerror', None) or reason})") from None
    except OSError as e:
        raise LibraryError(f"can't reach {where} ({e.strerror or e})") from None
    except http.client.HTTPException as e:  # a cut-off reply, or one that isn't HTTP
        raise LibraryError(f"{where} sent a broken reply ({type(e).__name__})") from None
    if raw:
        return payload
    if not payload.strip():
        return {}
    try:
        return json.loads(payload)
    except ValueError:
        raise LibraryError(f"{where} didn't answer like a media server (no JSON); is the address right?") from None


def device_id():
    """A stable, anonymous id for this machine, which servers list as Beam's device."""
    return hashlib.sha256(f"beam\0{socket.gethostname()}".encode()).hexdigest()[:32]


def mime_for(container):
    c = (container or "").split(",")[0].lower()
    return {"mkv": "video/x-matroska", "matroska": "video/x-matroska", "webm": "video/webm",
            "mp4": "video/mp4", "m4v": "video/mp4", "mov": "video/quicktime", "ts": "video/mp2t",
            "mpegts": "video/mp2t", "avi": "video/x-msvideo"}.get(c, "video/mp4")


def format_name(container):
    """A server's container name as ffprobe names it, for cast's check of what the TV plays."""
    c = (container or "").split(",")[0].lower()
    return {"mkv": "matroska,webm", "matroska": "matroska,webm", "webm": "matroska,webm",
            "mp4": "mov,mp4,m4a", "m4v": "mov,mp4,m4a", "mov": "mov,mp4,m4a",
            "ts": "mpegts", "mpegts": "mpegts", "m2ts": "mpegts"}.get(c, c)


AUDIO_NAMES = {"dca": "dts"}  # Plex's name for DTS


def thumb_cache(key):
    base = os.environ.get("XDG_CACHE_HOME") or os.path.expanduser("~/.cache")
    return os.path.join(base, "beam", "thumbs", "lib-" + hashlib.sha1(key.encode()).hexdigest() + ".jpg")


def positions_file():
    """Where cast remembers how far each video got (cast's POSITIONS)."""
    return os.path.join(os.environ.get("XDG_STATE_HOME") or os.path.expanduser("~/.local/state"),
                        "cast", "positions.json")


def local_position(src):
    """What cast remembers for this item, by its rules; None if it remembers nothing."""
    data = tvcommon.read_json(positions_file(), {})
    p = data.get(src) if isinstance(data, dict) else None
    if not isinstance(p, dict):
        return None
    pos, dur = p.get("pos", 0), p.get("dur", 0)
    if not isinstance(pos, (int, float)) or not isinstance(dur, (int, float)):
        return None  # not one cast wrote
    return pos if pos >= RESUME_MIN and (not dur or pos < dur - RESUME_TAIL) else 0


def iso_seconds(text):
    """Jellyfin's "2024-05-01T12:34:56.1234567Z" as Unix seconds; 0 if it isn't one."""
    try:
        t = datetime.datetime.fromisoformat((text or "")[:19])
    except ValueError:
        return 0
    return int(t.replace(tzinfo=datetime.UTC).timestamp())


def resume_at(pos, dur):
    return int(pos) if pos and pos >= RESUME_MIN and (not dur or pos < dur - RESUME_TAIL) else 0


# ---------- the servers ----------

class Server:
    kind = ""

    def __init__(self, lib, token=None):
        self.name, self.url, self.user = lib["name"], lib["url"], lib.get("user", "")
        self.token = read_token(self.name, self.url) if token is None else token
        self.server_id = lib.get("server", "")
        if not self.token:
            raise LibraryError(f"no token for the library {self.name}; add it again: beam library add {lib['kind']} {self.url}")

    def get(self, path, params=None, **kw):
        q = "?" + urllib.parse.urlencode(params) if params else ""
        return request(self.url + path + q, headers=self.headers(), **kw)

    def item(self, raw, **extra):
        """The common shape of a row: what `--json` prints and the windows read."""
        row = {"id": f"{self.name}:{raw['id']}", "src": f"{SRC_PREFIX}{self.name}:{raw['id']}",
               "library": self.name, "server": self.kind, "type": raw.get("type", "video"),
               "title": raw.get("title") or "", "year": raw.get("year"), "show": raw.get("show") or "",
               "season": raw.get("season"), "episode": raw.get("episode"),
               "duration": int(raw.get("duration") or 0), "subtitles": bool(raw.get("subtitles")),
               "stream": raw.get("stream") or "", "thumb": "", "added": raw.get("added") or 0}
        local = local_position(row["src"])
        row["position"] = local if local is not None else resume_at(raw.get("position"), row["duration"])
        row["_thumb"] = raw.get("thumb")  # (url path, cache key), fetched later
        return row | extra

    def fetch_thumbs(self, rows):
        """Download the missing thumbnails, a few at a time, into the cache; set row["thumb"]."""
        want = []
        for row in rows:
            t = row.pop("_thumb", None)
            if not t:
                continue
            path = thumb_cache(f"{self.kind}\0{self.url}\0{t[1]}")
            if os.path.exists(path):
                row["thumb"] = path
            else:
                want.append((row, t[0], path))

        def one(job):
            row, url_path, path = job
            try:
                data = self.get(url_path, raw=True)
            except LibraryError:
                return None
            if not data:
                return None
            tmp = f"{path}.{os.getpid()}.{threading.get_ident()}.tmp"
            try:  # a thumbnail that can't be saved is a row without one
                os.makedirs(os.path.dirname(path), exist_ok=True)
                with open(tmp, "wb") as f:
                    f.write(data)
                os.replace(tmp, path)
            except OSError:
                with contextlib.suppress(OSError):
                    os.unlink(tmp)
                return None
            return path

        if want:  # artwork mustn't hold the rows up: what isn't in by THUMBS_WAIT comes next time
            pool = concurrent.futures.ThreadPoolExecutor(max_workers=8)
            jobs = {pool.submit(one, job): job[0] for job in want}
            done, _ = concurrent.futures.wait(jobs, timeout=THUMBS_WAIT)
            pool.shutdown(wait=False, cancel_futures=True)
            for f in done:
                if f.result():
                    jobs[f]["thumb"] = f.result()
        return rows


class Jellyfin(Server):
    kind = "jellyfin"
    TYPES = "Movie,Episode,Video,MusicVideo"
    FIELDS = "MediaSources,ProductionYear,ParentId,DateCreated"

    @staticmethod
    def auth(token=None):
        parts = [f'Client="{CLIENT}"', f'Device="{CLIENT}"', f'DeviceId="{device_id()}"', f'Version="{VERSION}"']
        if token:
            parts.append(f'Token="{token}"')
        return "MediaBrowser " + ", ".join(parts)

    def headers(self):
        return {"Authorization": self.auth(self.token)}

    @classmethod
    def sign_in(cls, url, username, password):
        """User and password -> (token, user id). The password goes to the server only."""
        r = request(url + "/Users/AuthenticateByName", data={"Username": username, "Pw": password},
                    headers={"Authorization": cls.auth()})
        token, user = r.get("AccessToken"), (r.get("User") or {}).get("Id")
        if not token:
            raise LibraryError("the server didn't hand out a token")
        return token, user or ""

    def check(self, username=None):
        """The server's name; with `username`, that user's id (for an API key)."""
        info = self.get("/System/Info")
        user = ""
        if username:
            users = self.get("/Users")
            user = next((u.get("Id") for u in users if str(u.get("Name", "")).lower() == username.lower()), "")
            if not user:
                raise LibraryError(f"no user called {username!r} on that server")
        self.server_id = str(info.get("Id") or "")
        return info.get("ServerName") or "Jellyfin", user

    def logout(self):
        self.get("/Sessions/Logout", method="POST", data=b"", timeout=5)

    def params(self, **kw):
        p = {"Recursive": "true", "IncludeItemTypes": self.TYPES, "Fields": self.FIELDS,
             "EnableImageTypes": "Primary,Thumb", "ImageTypeLimit": "1"}
        if self.user:
            p["userId"] = self.user
        p |= kw
        return {k: v for k, v in p.items() if v is not None}

    def items(self, **kw):
        return self.get("/Items", self.params(**kw)).get("Items") or []

    def search(self, query, limit):
        hits = self.items(searchTerm=query, Limit=str(limit), IncludeItemTypes=self.TYPES + ",Series")
        out, shows, seen = [], 0, set()
        for it in hits:
            if it.get("Type") == "Series":  # a show: its episodes, in order
                shows += 1
                if shows > MAX_SHOWS:
                    continue
                out += self.items(ParentId=it["Id"], IncludeItemTypes="Episode",
                                  SortBy="ParentIndexNumber,IndexNumber,SortName", Limit=str(limit))
            else:
                out.append(it)
        # An episode can come both by name and with its show
        out = [it for it in out if not (it["Id"] in seen or seen.add(it["Id"]))]
        return [self.row(it) for it in out[:limit]]

    def recent(self, limit):
        return [self.row(it) for it in self.items(SortBy="DateCreated,SortName", SortOrder="Descending",
                                                  IsFolder="false", Limit=str(limit))]

    def season(self, item_id):
        """This episode and the rest of its season, in order (just the item for a movie)."""
        it = self.lookup(item_id)
        parent = it.get("SeasonId") or (it.get("ParentId") if it.get("Type") == "Episode" else None)
        if not parent:
            return [self.row(it)]
        eps = self.items(ParentId=parent, IncludeItemTypes="Episode", SortBy="ParentIndexNumber,IndexNumber,SortName")
        ids = [e["Id"] for e in eps]
        return [self.row(e) for e in eps[ids.index(item_id):]] if item_id in ids else [self.row(it)]

    def lookup(self, item_id):
        hits = self.get("/Items", self.params(Ids=item_id, IncludeItemTypes=None, Recursive=None)).get("Items") or []
        if not hits:
            raise LibraryError(f"{self.name} has no item {item_id}")
        return hits[0]

    @staticmethod
    def source(it):
        return (it.get("MediaSources") or [{}])[0]

    def stream_path(self, it):
        src = self.source(it)
        container = (src.get("Container") or it.get("Container") or "").split(",")[0]
        ext = f".{container}" if re.fullmatch(r"[a-z0-9]{2,8}", container or "") else ""
        q = {"static": "true"}
        if src.get("Id"):
            q["mediaSourceId"] = src["Id"]
        return f"/Videos/{it['Id']}/stream{ext}?" + urllib.parse.urlencode(q)

    def row(self, it):
        src = self.source(it)
        streams = src.get("MediaStreams") or it.get("MediaStreams") or []
        img = (it.get("ImageTags") or {}).get("Primary")
        thumb = (f"/Items/{it['Id']}/Images/Primary?maxWidth={THUMB_WIDTH}&tag={img}", f"{it['Id']}\0{img}") if img else None
        ticks = (it.get("UserData") or {}).get("PlaybackPositionTicks") or 0
        typ = {"Movie": "movie", "Episode": "episode"}.get(it.get("Type"), "video")
        return self.item({"id": it["Id"], "type": typ, "title": it.get("Name"), "year": it.get("ProductionYear"),
                          "show": it.get("SeriesName") if typ == "episode" else "",
                          "season": it.get("ParentIndexNumber") if typ == "episode" else None,
                          "episode": it.get("IndexNumber") if typ == "episode" else None,
                          "duration": (it.get("RunTimeTicks") or 0) / 1e7, "position": ticks / 1e7,
                          "subtitles": any(s.get("Type") == "Subtitle" and s.get("IsTextSubtitleStream", True)
                                           for s in streams),
                          "stream": self.url + self.stream_path(it), "thumb": thumb,
                          "added": iso_seconds(it.get("DateCreated"))})

    def playable(self, item_id):
        it = self.lookup(item_id)
        src = self.source(it)
        streams = src.get("MediaStreams") or []
        v = next((s for s in streams if s.get("Type") == "Video"), {})
        a = next((s for s in streams if s.get("Type") == "Audio" and s.get("IsDefault")), None) or \
            next((s for s in streams if s.get("Type") == "Audio"), None)
        bits = v.get("BitDepth") or (10 if "10" in (v.get("PixelFormat") or "") else 8)
        subs = [s for s in streams if s.get("Type") == "Subtitle" and s.get("IsTextSubtitleStream")]
        subs.sort(key=lambda s: (not s.get("IsExternal"), not s.get("IsDefault"), s.get("Index", 0)))
        sub = None
        if subs and src.get("Id"):
            # Jellyfin converts any text subtitle to SRT on the way out
            sub = {"url": f"{self.url}/Videos/{it['Id']}/{src['Id']}/Subtitles/{subs[0]['Index']}/0/Stream.srt",
                   "headers": self.headers(), "format": "srt"}
        path = self.stream_path(it)
        row = self.row(it)
        return {
            "title": label(row), "duration": row["duration"],
            "position": resume_at((it.get("UserData") or {}).get("PlaybackPositionTicks", 0) / 1e7, row["duration"]),
            # ApiKey is today's name; api_key is what servers before 10.9 read (and later ones with legacy auth on)
            "tv_url": f"{self.url}{path}&ApiKey={urllib.parse.quote(self.token)}&api_key={urllib.parse.quote(self.token)}",
            "url": self.url + path, "headers": self.headers(),
            "mime": mime_for(src.get("Container")),
            "info": probe_like(src.get("Container"), v.get("Codec"),
                               v.get("PixelFormat") or ("yuv420p10le" if bits and bits > 8 else "yuv420p"),
                               (a or {}).get("Codec"), v.get("Width"), v.get("Height"),
                               v.get("AverageFrameRate") or v.get("RealFrameRate")) if v else None,
            "subs": sub,
        }


class Plex(Server):
    kind = "plex"

    def headers(self):
        return {"X-Plex-Token": self.token, "X-Plex-Client-Identifier": device_id(), "X-Plex-Product": CLIENT,
                "X-Plex-Version": VERSION}

    def check(self, username=None):
        r = self.get("/").get("MediaContainer") or {}
        self.get("/library/sections")  # the token must reach the libraries, not just the server
        self.server_id = str(r.get("machineIdentifier") or "")
        return r.get("friendlyName") or "Plex", ""

    def logout(self):
        pass  # a pasted token is the user's to revoke (plex.tv, Authorized Devices)

    @staticmethod
    def rating_key(m):
        """A show's or season's id: its ratingKey, or else the one in its key
        (/library/metadata/<id>/children)."""
        if re.fullmatch(r"[0-9]+", str(m.get("ratingKey") or "")):
            return str(m["ratingKey"])
        hit = re.match(r"/library/metadata/([0-9]+)(?:/|$)", m.get("key") or "")
        return hit.group(1) if hit else None

    def metadata(self, path, params=None):
        return (self.get(path, params).get("MediaContainer") or {}).get("Metadata") or []

    def search(self, query, limit):
        hubs = (self.get("/hubs/search", {"query": query, "limit": str(limit), "includeCollections": "0"})
                .get("MediaContainer") or {}).get("Hub") or []
        out, shows = [], 0
        for hub in hubs:
            # Shows can come as Directory entries, not just Metadata
            for m in (hub.get("Metadata") or []) + (hub.get("Directory") or []):
                if m.get("type") in ("movie", "episode", "clip"):
                    out.append(m)
                elif m.get("type") in ("show", "season"):  # its episodes, in order
                    key = self.rating_key(m)
                    shows += 1
                    if key and shows <= MAX_SHOWS:
                        leaves = "allLeaves" if m["type"] == "show" else "children"
                        out += self.metadata(f"/library/metadata/{key}/{leaves}",
                                             {"X-Plex-Container-Start": "0", "X-Plex-Container-Size": str(limit)})
        seen, rows = set(), []
        for m in out:
            if len(rows) >= limit:
                break
            if m.get("ratingKey") not in seen:
                seen.add(m.get("ratingKey"))
                rows.append(self.row(m))
        return rows

    def recent(self, limit):
        sections = (self.get("/library/sections").get("MediaContainer") or {}).get("Directory") or []
        out = []
        for s in sections:
            kind = {"movie": "1", "show": "4"}.get(s.get("type"))
            if kind:
                out += self.metadata(f"/library/sections/{s['key']}/all",
                                     {"type": kind, "sort": "addedAt:desc", "X-Plex-Container-Start": "0",
                                      "X-Plex-Container-Size": str(limit)})
        out.sort(key=lambda m: m.get("addedAt") or 0, reverse=True)
        return [self.row(m) for m in out[:limit]]

    def lookup(self, item_id):
        try:
            hits = self.metadata(f"/library/metadata/{item_id}")
        except LibraryError as e:
            if e.status != 404:
                raise
            hits = []
        if not hits:
            raise LibraryError(f"{self.name} has no item {item_id}")
        return hits[0]

    def season(self, item_id):
        m = self.lookup(item_id)
        if m.get("type") != "episode" or not m.get("parentRatingKey"):
            return [self.row(m)]
        eps = self.metadata(f"/library/metadata/{m['parentRatingKey']}/children")
        keys = [e.get("ratingKey") for e in eps]
        return [self.row(e) for e in eps[keys.index(item_id):]] if item_id in keys else [self.row(m)]

    @staticmethod
    def part(m):
        media = (m.get("Media") or [{}])[0]
        return media, (media.get("Part") or [{}])[0]

    def row(self, m):
        media, part = self.part(m)
        typ = {"movie": "movie", "episode": "episode"}.get(m.get("type"), "video")
        thumb = None
        if m.get("thumb"):
            q = urllib.parse.urlencode({"width": THUMB_WIDTH, "height": THUMB_WIDTH * 9 // 16, "minSize": "1",
                                        "upscale": "1", "url": m["thumb"]})
            thumb = (f"/photo/:/transcode?{q}", m["thumb"])
        streams = part.get("Stream") or []
        return self.item({"id": m["ratingKey"], "type": typ, "title": m.get("title"), "year": m.get("year"),
                          "show": m.get("grandparentTitle") if typ == "episode" else "",
                          "season": m.get("parentIndex") if typ == "episode" else None,
                          "episode": m.get("index") if typ == "episode" else None,
                          "duration": (m.get("duration") or 0) / 1000, "position": (m.get("viewOffset") or 0) / 1000,
                          "subtitles": any(s.get("streamType") == 3 for s in streams),
                          "stream": self.url + part["key"] if part.get("key") else "", "thumb": thumb,
                          "added": int(m.get("addedAt") or 0)})

    def playable(self, item_id):
        m = self.lookup(item_id)
        media, part = self.part(m)
        if not part.get("key"):
            raise LibraryError(f"{self.name} has no file for {m.get('title') or item_id}",
                               log_message="library: the server has no file for the item")
        if len(media.get("Part") or []) > 1:
            raise LibraryError(f"{m.get('title') or item_id} is split into {len(media['Part'])} files on "
                               f"{self.name}; Beam plays videos that are one file",
                               log_message=f"library: the item is split into {len(media['Part'])} files")
        streams = part.get("Stream") or []
        v = next((s for s in streams if s.get("streamType") == 1), {})
        subs = [s for s in streams if s.get("streamType") == 3 and s.get("key")
                and (s.get("codec") or "").lower() in ("srt", "ass", "ssa", "vtt", "webvtt", "subrip")]
        subs.sort(key=lambda s: (not s.get("selected"), not s.get("default")))
        sub = None
        if subs:
            fmt = {"subrip": "srt", "webvtt": "vtt"}.get(subs[0]["codec"].lower(), subs[0]["codec"].lower())
            sub = {"url": self.url + subs[0]["key"], "headers": self.headers(), "format": fmt}
        row = self.row(m)
        bits = v.get("bitDepth") or 8
        audio = AUDIO_NAMES.get(media.get("audioCodec"), media.get("audioCodec"))
        return {
            "title": label(row), "duration": row["duration"],
            "position": resume_at((m.get("viewOffset") or 0) / 1000, row["duration"]),
            "tv_url": f"{self.url}{part['key']}?X-Plex-Token={urllib.parse.quote(self.token)}",
            "url": self.url + part["key"], "headers": self.headers(),
            "mime": mime_for(media.get("container")),
            "info": probe_like(media.get("container"), media.get("videoCodec"),
                               "yuv420p10le" if bits > 8 else "yuv420p", audio, media.get("width"),
                               media.get("height"), v.get("frameRate")) if media.get("videoCodec") else None,
            "subs": sub,
        }


SERVERS = {"jellyfin": Jellyfin, "plex": Plex}


def probe_like(container, vcodec, pix_fmt, acodec, width=None, height=None, fps=None):
    """What the server says about a file, shaped like ffprobe's answer for cast.direct_ok (and,
    with its size and frame rate, for what a Google Cast device can take)."""
    streams = [{"index": 0, "codec_type": "video", "codec_name": (vcodec or "").lower(), "pix_fmt": pix_fmt,
                "width": width, "height": height, "fps": fps}]
    if acodec:
        streams.append({"index": 1, "codec_type": "audio", "codec_name": acodec.lower()})
    return {"format": {"format_name": format_name(container)}, "streams": streams}


def label(row):
    """How an item reads in a queue: "Show · S1E2 · Title", or "Title (2021)"."""
    if row.get("type") == "episode" and row.get("show"):
        se = f"S{row['season']}E{row['episode']}" if row.get("season") is not None and row.get("episode") is not None else ""
        return " · ".join(b for b in (row["show"], se, row["title"]) if b)
    return f"{row['title']} ({row['year']})" if row.get("year") else row["title"]


def server(lib):
    return SERVERS[lib["kind"]](lib)


# ---------- items, for cast ----------

def parse_src(src):
    """"library:NAME:ID" or "NAME:ID" (or a bare ID with one library) -> (library, item id).
    "library:ID" is NAME:ID for a library called library."""
    s = src[len(SRC_PREFIX):] if src.startswith(SRC_PREFIX) and ":" in src[len(SRC_PREFIX):] else src
    name, sep, item = s.rpartition(":")
    lib = pick(name if sep else None)
    if not ITEM_ID_RE.fullmatch(item):
        raise LibraryError(f"not a library item: {src!r} (see: beam library search)")
    return lib, item


def to_src(ref):
    lib, item = parse_src(ref)
    return f"{SRC_PREFIX}{lib['name']}:{item}"


def playable(src):
    """Everything cast needs to play an item. tv_url and headers hold the token: they go to
    the TV and ffmpeg only, never to the screen, a log or the saved queue."""
    lib, item = parse_src(src)
    return server(lib).playable(item)


def describe(srcs, folder=False):
    """[(src, title)] for the items, in order; with folder, an episode brings the rest of its season."""
    def one(src):
        lib, item = parse_src(src)
        srv = server(lib)
        rows = srv.season(item) if folder else [srv.row(srv.lookup(item))]
        for r in rows:
            r.pop("_thumb", None)
        return [(r["src"], label(r)) for r in rows]

    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
        return [pair for rows in pool.map(one, srcs) for pair in rows]


def fetch_subs(sub, out_dir):
    """Download a subtitle file; its path (SRT, or the format the server gave) or None."""
    if not sub:
        return None
    try:
        data = request(sub["url"], headers=sub["headers"], raw=True)
    except LibraryError:
        return None
    if not data.strip():
        return None
    path = os.path.join(out_dir, "library-subs." + re.sub(r"[^a-z0-9]", "", sub.get("format") or "srt"))
    with open(path, "wb") as f:
        f.write(data)
    return path


# ---------- the command ----------

def ask_secret(prompt, exact=False):
    """A password or token: typed without echo, or read from stdin when it isn't a terminal.
    A token loses the spaces a paste brings; with `exact` (a password), only the line's end goes."""
    if sys.stdin.isatty():
        try:
            text = getpass.getpass(prompt)
        except (EOFError, KeyboardInterrupt):
            raise LibraryError("cancelled") from None
    else:
        text = sys.stdin.readline()
    text = text.rstrip("\r\n")
    return text if exact else text.strip()


def ask_line(prompt):
    if sys.stdin.isatty():
        try:
            return input(prompt).strip()
        except (EOFError, KeyboardInterrupt):
            raise LibraryError("cancelled") from None
    return sys.stdin.readline().strip()


def cmd_add(args):
    if len(args) < 2 or args[0] not in KINDS:
        raise LibraryError("usage: beam library add jellyfin|plex URL [--name NAME] [--user USER] [--api-key]")
    kind, url, rest = args[0], check_url(args[1]), args[2:]
    name, user, api_key = kind, None, False
    while rest:
        flag = rest.pop(0)
        if flag in ("--name", "--user") and rest:
            if flag == "--name":
                name = rest.pop(0)
            else:
                user = rest.pop(0)
        elif flag == "--api-key" and kind == "jellyfin":
            api_key = True
        else:
            raise LibraryError(f"unknown option {flag!r} (beam library --help)")
    if not tvcommon.NAME_RE.fullmatch(name):
        raise LibraryError(f"a library's name is lowercase letters, digits and _, not {name!r}")
    tvcommon._require_editable(PREFIX + name)  # before asking for anything
    user_id = ""
    if kind == "plex":
        print("Plex token (Plex Web: a video's ... menu, Get Info, View XML; the X-Plex-Token= part of the address).",
              file=sys.stderr)
        token = ask_secret("Plex token: ")
        if not token:
            raise LibraryError("no token given")
        srv = Plex({"name": name, "url": url}, token=token)
        srv_name, _ = srv.check()
    elif api_key:
        print("A Jellyfin API key (Dashboard, API Keys, +).", file=sys.stderr)
        token = ask_secret("API key: ")
        if not token:
            raise LibraryError("no API key given")
        srv = Jellyfin({"name": name, "url": url}, token=token)
        srv_name, user_id = srv.check(user)
    else:
        user = user or ask_line("Jellyfin user: ")
        if not user:
            raise LibraryError("no user given")
        password = ask_secret(f"Password for {user}: ", exact=True)
        token, user_id = Jellyfin.sign_in(url, user, password)
        del password
        srv = Jellyfin({"name": name, "url": url, "user": user_id}, token=token)
        srv_name, _ = srv.check()
    old = libraries().get(name)
    try:
        old_saved = token_file(name).read_text()
    except OSError:
        old_saved = None
    save_token(name, url, token, session=kind == "jellyfin" and not api_key)
    value = f"{kind} {url}" + (f" user={user_id}" if user_id else "") + (f" server={srv.server_id}" if srv.server_id else "")
    try:
        where = tvcommon.save_setting(PREFIX + name, value)
    except (OSError, tvcommon.ReadOnlyConfig) as e:
        if old_saved is not None:  # the library as it was: its own token back
            tvcommon.write_private(token_file(name), old_saved)
        else:
            with contextlib.suppress(OSError):
                token_file(name).unlink()
        raise LibraryError(f"couldn't save the library: {e}") from None
    if old and not same_server({"server": srv.server_id, "url": url}, identity(old)):
        forget_positions(name)  # places in the old server's videos, by ids that mean others here
    print(f"added {srv_name} as the library {name} (saved in {where}); try: beam library recent")


def cmd_list(args):
    rows = [{"name": lib["name"], "kind": lib["kind"], "url": lib["url"], "signed_in": bool(read_token(lib["name"], lib["url"]))}
            for lib in libraries().values()]
    if args == ["--json"]:
        print(json.dumps(rows))
        return
    if args:
        raise LibraryError("usage: beam library list [--json]")
    if not rows:
        print("no library set up; add one: beam library add jellyfin|plex URL")
    for r in rows:
        print(f"  {r['name']:<14} {r['kind']:<9} {r['url']}{'' if r['signed_in'] else '  (no token: add it again)'}")


def cmd_remove(args):
    if len(args) != 1:
        raise LibraryError("usage: beam library remove NAME")
    lib = pick(args[0])
    key = PREFIX + lib["name"]
    tvcommon._require_editable(key)
    srv = None
    if lib["kind"] == "jellyfin" and signed_in_session(lib["name"]):
        # a password sign-in made this token: end the session on the server too, once it's
        # forgotten here (never an API key: that's the user's, and other apps may use it)
        with contextlib.suppress(LibraryError):
            srv = server(lib)
    # The token first: if it can't go, the library stays, so remove can be run again
    try:
        saved = token_file(lib["name"]).read_text()
        token_file(lib["name"]).unlink()
    except FileNotFoundError:
        saved = None
    except OSError as e:
        raise LibraryError(f"couldn't remove its token ({token_file(lib['name'])}): {e.strerror}") from None
    try:
        tvcommon.save_setting(key, None)
        # Added while the config was read-only, it's in the learned file, which save_setting
        # doesn't touch once the config is writable again
        if key in tvcommon.read_settings(tvcommon.learned_file()):
            tvcommon._write_setting(tvcommon.learned_file(), key, None)
    except (OSError, tvcommon.ReadOnlyConfig) as e:
        if saved is not None:  # still set up, so still signed in: remove can be run again
            with contextlib.suppress(OSError):
                tvcommon.write_private(token_file(lib["name"]), saved)
        raise LibraryError(f"couldn't remove the library: {e}") from None
    print(f"removed the library {lib['name']}")
    if srv:
        try:
            srv.logout()
        except LibraryError as e:
            print(f"beam: couldn't sign Beam out of {lib['url']} ({e}); its session stays until you "
                  "end it there: Dashboard > Devices", file=sys.stderr)


def browse(cmd, args):
    as_json, want, limit, words, from_stdin = False, None, 50, [], False
    while args:
        a = args.pop(0)
        if a == "--":  # the rest is the query, even words that start with -
            words += args
            break
        if a == "--json":
            as_json = True
        elif a == "--stdin" and cmd == "search":  # the query on stdin, kept out of the process list
            from_stdin = True
        elif a == "--library" and args:
            want = args.pop(0)
        elif a == "--limit" and args:
            try:
                limit = max(1, min(200, int(args.pop(0))))
            except ValueError:
                raise LibraryError("--limit takes a number") from None
        elif a.startswith("--"):
            raise LibraryError(f"unknown option {a!r} (beam library --help)")
        else:
            words.append(a)
    usage = "usage: beam library search [--json] [--library NAME] [--] QUERY | --stdin"
    if from_stdin:
        if words:
            raise LibraryError(usage)
        try:
            words = [tvcommon.stdin_line()]
        except ValueError as e:
            raise LibraryError(str(e)) from None
    query = " ".join(words).strip()
    if cmd == "search" and not query:
        raise LibraryError(usage)
    every = libraries()
    libs = [pick(want)] if want or len(every) <= 1 else list(every.values())  # pick says when there's none
    rows, errors = [], []
    for lib in libs:
        try:
            srv = server(lib)
            found = srv.search(query, limit) if cmd == "search" else srv.recent(limit)
            rows += srv.fetch_thumbs(found)
        except LibraryError as e:
            errors.append(f"{lib['name']}: {e}")
    if cmd == "recent" and len(libs) > 1:  # newest first across the libraries too
        rows = sorted(rows, key=lambda r: r["added"], reverse=True)[:limit]
    for e in errors:
        print(f"beam: {e}", file=sys.stderr)
    if errors and not rows:
        return 1
    if as_json:
        print(json.dumps(rows, ensure_ascii=False))
        return 0
    if not rows:
        print("nothing found")
    for r in rows:
        dur = f"{int(r['duration']) // 60} min" if r["duration"] else ""
        print(f"{r['id']:<24} {label(r)}" + (f"  ({dur})" if dur else ""))
    return 0


def main(argv):
    cmd, args = (argv[0], argv[1:]) if argv else ("", [])
    try:
        if cmd in ("", "-h", "--help", "help"):
            print(__doc__.split("\n\n", 1)[1].split("\nA library is", 1)[0].rstrip())
            return 0
        if cmd == "add":
            cmd_add(args)
        elif cmd == "list":
            cmd_list(args)
        elif cmd in ("remove", "forget"):
            cmd_remove(args)
        elif cmd in ("search", "recent"):
            return browse(cmd, list(args))
        else:
            raise LibraryError(f"unknown command {cmd!r} (beam library --help)")
    except (LibraryError, tvcommon.ReadOnlyConfig) as e:
        print(f"beam: {e}", file=sys.stderr)
        # log_message when the message names an item; either way redacted
        tvcommon.log_error("library", getattr(e, "log_message", None) or str(e))
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(tvcommon.run_logged("library", main, sys.argv[1:]))
